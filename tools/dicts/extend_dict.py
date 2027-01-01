#!/usr/bin/env python3
"""Extend a public IMCD v2 from a UTF-8 word/pinyin/source TSV.

Run from the repository with Python 3.10+ and Go. The TSV has a header,
space-separated lowercase syllables and a public evidence ID per reading.
Only the lexical data goes into IMCD. Keep the TSV for attribution.
"""

import argparse
import csv
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

if __package__:
    from .build_dicts import BASE_SYLLABLES, fnv64a_bytes
    from .entry_filter import reason
else:
    from build_dicts import BASE_SYLLABLES, fnv64a_bytes
    from entry_filter import reason

ROOT = Path(__file__).resolve().parents[2]
# The public seed's most common multi-syllable cost is 1627. A small penalty
# keeps new readings outside the runtime's hot prefix index (cutoff 1600).
DEFAULT_RAW_COST = 1667


def _decode_reading(data, pos, length, syllables):
    # Singletons carry the syllable ID inline. Other rows point into the
    # shared byte stream, where 254 and 255 introduce larger IDs.
    if length == 1:
        return (syllables[pos],)
    reading = []
    for _ in range(length):
        sid = data[pos]
        pos += 1
        if sid == 254:
            sid = 254 + data[pos]
            pos += 1
        elif sid == 255:
            sid = data[pos] | (data[pos + 1] << 8)
            pos += 2
        reading.append(syllables[sid])
    return tuple(reading)


def read_v2(path):
    """Yield (word, syllable tuple, raw cost, bigram ID) for each lexical row."""
    data = Path(path).read_bytes()
    if len(data) < 320 or struct.unpack_from("<4sIIIQ", data) != (
        b"IMCD",
        2,
        0,
        320,
        len(data),
    ):
        raise ValueError("expected an IMCD v2 file with a complete header")
    ns, n, nw, longest, max_id, sections, checksum, reserved = struct.unpack_from(
        "<6IQQ", data, 24
    )
    if sections != 13 or reserved or fnv64a_bytes(data[:48] + data[64:320]) != checksum:
        raise ValueError(
            "invalid IMCD section count, reserved field or header checksum"
        )
    if not (1 <= ns <= 4096 and 1 <= nw <= n and 1 <= longest <= 32):
        raise ValueError("invalid IMCD counts")
    desc = list(struct.iter_unpack("<QII", data[64:320]))
    end = 320
    for i, (start, size, count) in enumerate(desc):
        if not (start or size or count):
            continue
        if (
            i >= sections
            or start < end
            or start % 64
            or not size
            or start + size > len(data)
        ):
            raise ValueError(f"invalid IMCD section {i}")
        end = start + size
    if desc[0][2] != ns or desc[3][1:] != (n * 12, n):
        raise ValueError("inconsistent IMCD syllable or entry count")
    table, words, packed, entries = (
        memoryview(data)[start : start + size] for start, size, _ in desc[:4]
    )
    syllables = []
    pos = 0
    while pos < len(table):
        size = table[pos]
        pos += 1
        syl = bytes(table[pos : pos + size]).decode("ascii")
        if len(syl) != size or syl not in BASE_SYLLABLES or syl in syllables:
            raise ValueError(f"invalid or duplicate IMCD syllable {syl!r}")
        syllables.append(syl)
        pos += size
    if len(syllables) != ns:
        raise ValueError("incorrect syllable table length")

    ids = {}
    max_length = 0
    for i, (a, b, c) in enumerate(struct.iter_unpack("<III", entries)):
        start, size = a & 0x07FFFFFF, b >> 24
        length, offset = (a >> 27) + 1, b & 0x00FFFFFF
        cost, bid = c >> 20, c & 0x000FFFFF
        if not size or start + size > len(words) or not cost:
            raise ValueError(f"invalid IMCD word span or cost at row {i}")
        word = bytes(words[start : start + size]).decode("utf-8")
        if ids.setdefault(word, bid) != bid:
            raise ValueError(f"conflicting bigram IDs for {word!r}")
        try:
            reading = _decode_reading(packed, offset, length, syllables)
        except IndexError as exc:
            raise ValueError(f"invalid IMCD reading at row {i}") from exc
        max_length = max(max_length, length)
        yield word, reading, cost, bid
    if (len(ids), max_length, max(ids.values())) != (nw, longest, max_id):
        raise ValueError(
            "IMCD word count, longest reading or maximum bigram ID mismatch"
        )


def read_additions(path):
    keys = set()
    with path.open(encoding="utf-8-sig", newline="") as f:
        rows = csv.reader(f, delimiter="\t", quoting=csv.QUOTE_NONE)
        if next(rows, None) != ["word", "pinyin", "source"]:
            raise ValueError("expected TSV columns word, pinyin, source")
        for line, fields in enumerate(rows, 2):
            if len(fields) != 3 or any(
                not s or s.strip() != s or not s.isprintable() for s in fields
            ):
                raise ValueError(f"invalid TSV fields on line {line}")
            word, pinyin, _source = fields
            reading = tuple(pinyin.split(" "))
            if (
                len(word.encode()) > 255
                or len(reading) > 32
                or not BASE_SYLLABLES.issuperset(reading)
            ):
                raise ValueError(f"invalid word length or pinyin on line {line}")
            issue = reason(word, reading)
            if issue:
                raise ValueError(f"rejected addition on line {line}: {issue}")
            key = word, reading
            if key in keys:
                raise ValueError(f"duplicate reading on line {line}")
            keys.add(key)
    if not keys:
        raise ValueError("no additions")
    return keys


def _write_v1(path, entries):
    ids = {s: i for i, s in enumerate(sorted(BASE_SYLLABLES))}
    with path.open("xb") as f:
        f.write(struct.pack("<4sIII", b"IMCD", 1, len(ids), len(entries)))
        for s in ids:
            f.write(bytes([len(s)]) + s.encode("ascii"))
        for (word, reading), (cost, bid) in entries.items():
            raw = word.encode()
            syllables = [ids[s] for s in reading]
            f.write(bytes([len(raw)]) + raw + bytes([len(reading)]))
            f.write(struct.pack(f"<{len(reading)}HHI", *syllables, cost, bid))


def extend(base, additions, out, raw_cost=DEFAULT_RAW_COST):
    """Compile to a fresh path and check every original and added tuple."""
    base, additions, out = map(Path, (base, additions, out))
    if out.exists() or out.is_symlink():
        raise FileExistsError(out)
    if type(raw_cost) is not int or not 1 <= raw_cost <= 2046:
        raise ValueError("raw_cost must be in 1..2046")
    new = read_additions(additions)
    inherited = {w: 0 for w, _ in new}
    entries = {}
    for word, reading, cost, bid in read_v2(base):
        key = word, reading
        if key in entries or key in new:
            raise ValueError(f"duplicate of base reading {key!r}")
        entries[key] = cost, bid
        if word in inherited:
            inherited[word] = bid
    for key in sorted(new):
        entries[key] = raw_cost, inherited[key[0]]

    count = len(entries)
    digest = compile_checked(entries, out)
    return {
        "base_entries": count - len(new),
        "added_entries": len(new),
        "entries": count,
        "raw_cost": raw_cost,
        "sha256": digest,
    }


def compile_checked(entries, out):
    """Compile a lexical map and consume it while checking the round trip."""
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=out.parent.resolve()) as tmp:
        v1, v2 = Path(tmp) / "seed.bin", Path(tmp) / "compiled.bin"
        _write_v1(v1, entries)
        subprocess.run(
            [
                "go",
                "run",
                "./cmd/dicts-compile",
                "-in",
                str(v1),
                "-out",
                str(v2),
                "-verify",
            ],
            cwd=ROOT,
            check=True,
            stdout=sys.stderr,
        )
        for word, reading, cost, bid in read_v2(v2):
            if entries.pop((word, reading), None) != (cost, bid):
                raise ValueError(
                    f"unexpected or changed compiled entry: {word!r} {reading!r}"
                )
        if entries:
            raise ValueError(f"compiler dropped {len(entries)} entries")
        digest = hashlib.sha256(v2.read_bytes()).hexdigest()
        # Publish the verified file without replacing any existing path.
        os.link(v2, out)
    return digest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, type=Path)
    parser.add_argument("--additions", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument(
        "--raw-cost",
        type=int,
        default=DEFAULT_RAW_COST,
        help="uniform cost for added readings only (default: %(default)s)",
    )
    print(json.dumps(extend(**vars(parser.parse_args())), sort_keys=True))


if __name__ == "__main__":
    main()
