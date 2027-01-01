"""Apply reviewed clean-room edits and prune their IMCB and IMCA references."""

import argparse
import csv
from dataclasses import dataclass
import json
from pathlib import Path
import struct

if __package__:
    from . import build_dicts as base, extend_dict
else:
    import build_dicts as base
    import extend_dict

DEFAULT_EDITS = Path(__file__).with_name("cleanup.tsv")
LEX, BI, ASSOC = ("imecore_dict.bin", "imecore_bigram.bin", "imecore_assoc.bin")


@dataclass(frozen=True)
class Edit:
    reading: tuple[str, ...] | None
    keep_original: bool
    reason: str


def blocked_joins(edits, removed):
    # A truncated entry like 出现了一 can be a legitimate sequence of tokens.
    # Only filter across word boundaries for reviewed spam or explicit abuse.
    return {
        w
        for (w, _), edit in edits.items()
        if w in removed
        and edit.reason
        in {
            "character_run",
            "phrase_loop",
            "particle_run",
            "abuse",
            "porn",
            "gambling",
            "promotion",
        }
    }


def read_edits(path=DEFAULT_EDITS):
    """A dash drops a key. A leading plus adds a reading and keeps the old one."""
    edits = {}
    with Path(path).open(encoding="utf-8-sig", newline="") as f:
        rows = csv.reader(f, delimiter="\t", quoting=csv.QUOTE_NONE)
        if next(rows, None) != ["word", "pinyin", "replacement", "reason"]:
            raise ValueError("invalid edit list header")
        for n, (word, old, new, why) in enumerate(rows, 2):
            key = word, tuple(old.split(" "))
            repl = None if new == "-" else tuple(new.removeprefix("+").split(" "))
            if (
                not base.is_cjk_word(word)
                or len(word) < 2
                or not why.strip()
                or key in edits
                or key[1] == repl
                or any(
                    len(s) != len(word) or not base.BASE_SYLLABLES.issuperset(s)
                    for s in (key[1], repl)
                    if s is not None
                )
            ):
                raise ValueError(f"invalid edit at line {n}")
            edits[key] = Edit(repl, new.startswith("+"), why)
    if not edits or any((w, e.reading) in edits for (w, _), e in edits.items()):
        raise ValueError("empty or chained edit list")
    return edits


def apply_edits(entries, edits, *, strict):
    """Works on both (cost, ID) and source frequency maps. A known reading wins."""
    if strict:
        missing = edits.keys() - entries.keys()
        if missing:
            raise ValueError(f"edits missing from input: {sorted(missing)[:3]}")
    affected = set()
    for key, edit in edits.items():
        if key not in entries:
            continue
        value = entries[key] if edit.keep_original else entries.pop(key)
        affected.add(key[0])
        if edit.reading:
            entries.setdefault((key[0], edit.reading), value)
    affected.difference_update(w for w, _ in entries)
    return affected


def prune_bigram(source, out, ids, removed, blocked):
    """Keep retained IDs, costs and row order. IMCB supports empty ID slots."""
    data = source.read_bytes()
    magic, ver, limit, count, fallback, _, _ = struct.unpack_from("<4sIIIHhI", data)
    if (magic, ver) != (b"IMCB", 2) or limit != max(ids):
        raise ValueError("unexpected bigram file or vocabulary size")
    fmt = f"<{limit + 2}I"
    offsets = struct.unpack_from(fmt, data, 24)
    start = 24 + struct.calcsize(fmt)
    end = start + count * 6
    table, _ = base.pack_imcb_v2_vocab(limit, {i: w.encode() for i, w in ids.items()})
    if data[(end + 3) & ~3 :] != table or offsets[:2] != (0, 0) or offsets[-1] != count:
        raise ValueError("inconsistent IMCB and IMCD inputs")
    keep = {i: w for i, w in ids.items() if w not in removed}
    pos = [0, 0]
    edges = bytearray()
    minimum = fallback
    for i in range(1, limit + 1):
        lo, hi = offsets[i : i + 2]
        if hi < lo or hi > count:
            raise ValueError("bad bigram offsets")
        if i in keep:
            for j, cost in struct.iter_unpack(
                "<Ih", data[start + lo * 6 : start + hi * 6]
            ):
                if j not in ids:
                    raise ValueError("unknown bigram destination")
                if j in keep and keep[i] + keep[j] not in blocked:
                    edges.extend(struct.pack("<Ih", j, cost))
                    minimum = min(minimum, cost)
        pos.append(len(edges) // 6)
    base.write_imcb_v2(
        out,
        limit,
        pos[-1],
        fallback,
        minimum,
        struct.pack(fmt, *pos),
        edges,
        {i: w.encode() for i, w in keep.items()},
    )
    return {"vocabulary": len(keep), "edges": pos[-1], "removed_edges": count - pos[-1]}


def prune_assoc_scores(bi, tri, removed, blocked):
    """Also catch rejected forms split across adjacent prediction tokens."""
    for scores in (bi, tri):
        for key in list(scores):
            prefix = (key,) if isinstance(key, str) else key
            if any(w in removed for w in prefix) or "".join(prefix) in blocked:
                del scores[key]
                continue
            for nxt in list(scores[key]):
                if (
                    nxt in removed
                    or prefix[-1] + nxt in blocked
                    or "".join(prefix) + nxt in blocked
                ):
                    del scores[key][nxt]
            if not scores[key]:
                del scores[key]


def prune_assoc(source, out, removed, blocked):
    if __package__:
        from . import build_assoc as assoc
    else:
        import build_assoc as assoc
    words, old_bi, old_tri = assoc.read_imca_raw(source)
    bi = {k: dict(v) for k, v in old_bi.items()}
    tri = {k: dict(v) for k, v in old_tri.items()}
    prune_assoc_scores(bi, tri, removed, blocked)
    kept = [w for w in words[1:] if w not in removed]
    ids = {w: i for i, w in enumerate(kept, 1)}

    def encode(row):
        return [(ids[w], score) for w, score in row.items()]

    assoc.write_imca_v2(
        out,
        kept,
        sorted((ids[w], encode(v)) for w, v in bi.items()),
        sorted((ids[a], ids[b], encode(v)) for (a, b), v in tri.items()),
    )
    after, bi2, tri2 = assoc.read_imca_raw(out)
    for expected, actual in ((bi, bi2), (tri, tri2)):
        if expected.keys() != actual.keys() or any(
            list(row.items()) != actual[k] for k, row in expected.items()
        ):
            raise ValueError("changed association score or order")
    if after[1:] != kept:
        raise ValueError("changed association vocabulary")
    return {
        "vocabulary": len(kept),
        "edges": sum(map(len, bi.values())),
        "trigram_keys": len(tri),
        "trigram_edges": sum(map(len, tri.values())),
    }


def clean(base_dir, out_dir, edits_path):
    edits = read_edits(edits_path)
    entries, ids = {}, {}
    for word, reading, cost, bid in extend_dict.read_v2(base_dir / LEX):
        if (word, reading) in entries or (bid and ids.setdefault(bid, word) != word):
            raise ValueError("duplicate input reading or inconsistent vocabulary")
        entries[word, reading] = cost, bid
    size = len(entries)
    removed = apply_edits(entries, edits, strict=True)
    blocked = blocked_joins(edits, removed)
    out_dir.mkdir(parents=True, exist_ok=False)
    report = {
        "base_entries": size,
        "edited_readings": len(edits),
        "removed_words": len(removed),
        "entries": len(entries),
        "unique_words": len({w for w, _ in entries}),
        "sha256": extend_dict.compile_checked(entries, out_dir / LEX),
        "bigram": prune_bigram(base_dir / BI, out_dir / BI, ids, removed, blocked),
        "association": prune_assoc(base_dir / ASSOC, out_dir / ASSOC, removed, blocked),
    }
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-dir", type=Path, required=True)
    parser.add_argument("--out-dir", type=Path, required=True)
    parser.add_argument("--edits", type=Path, default=DEFAULT_EDITS)
    args = parser.parse_args()
    print(json.dumps(clean(args.base_dir, args.out_dir, args.edits), indent=2))
