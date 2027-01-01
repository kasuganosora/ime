"""Reproduce the word, reading and provenance of the reviewed coverage TSV."""

import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
import csv
import hashlib
import json
from pathlib import Path
import re
from urllib.parse import quote
from urllib.request import urlopen

if __package__:
    from . import build_dicts as base
else:
    import build_dicts as base

HERE = Path(__file__).resolve().parent
REGISTRY = HERE / "coverage_sources.json"
REVIEWED = HERE.parents[1] / "dicts" / "coverage.tsv"
TABLES = json.loads(REGISTRY.read_text(encoding="utf-8"))


def check_sources(root, fetch=False):
    """Read only the named files at pinned revisions. Check all bytes first."""

    def check(row):
        folder, item, rel, digest = row
        path = root / folder / rel
        if fetch and not path.exists():
            url = f"https://raw.githubusercontent.com/{item['repo']}/{item['commit']}/{quote(rel)}"
            with urlopen(url, timeout=90) as inp:
                data = inp.read()
            if hashlib.sha256(data).hexdigest() != digest:
                raise ValueError(f"unexpected upstream bytes for {path}")
            path.parent.mkdir(parents=True, exist_ok=True)
            with path.open("xb") as out:
                out.write(data)
        if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
            raise ValueError(f"source digest mismatch for {path}")

    rows = [(k, v, p, sha) for k, v in TABLES.items() for p, sha in v["files"].items()]
    with ThreadPoolExecutor(4) as executor:
        list(executor.map(check, rows))


def _lines(path):
    with path.open(encoding="utf-8-sig") as handle:
        for i, line in enumerate(handle, 1):
            yield i, line.rstrip("\r\n")


def _ngrams(path):
    for i, line in _lines(path):
        parts = line.split()
        if len(parts) != 2 or not parts[1].isdigit() or parts[0].count("@") != 1:
            continue
        left, right = parts[0].split("@")
        if base.is_bmp_cjk_word(left) and base.is_bmp_cjk_word(right):
            yield i, left, right, int(parts[1])


def _tags(root):
    tags = {}
    for _, line in _lines(root / "jieba/jieba/dict.txt"):
        parts = line.split()
        if len(parts) == 3:
            tags[parts[0]] = parts[2]
    for _, line in _lines(root / "HanLP/data/dictionary/CoreNatureDictionary.txt"):
        fields = line.split()
        if len(fields) < 3:
            continue
        candidates = (
            (fields[i - 1], int(fields[i]))
            for i in range(2, len(fields), 2)
            if fields[i].isdigit()
        )
        tags[fields[0]] = max(candidates, key=lambda item: item[1], default=("", 0))[0]
    return tags


def _collocations(path, wanted, tags):
    # A bigram records adjacent tokens. Require two substantial constituents,
    # 18 occurrences and at least seven bits of pointwise mutual information.
    left, right = Counter(), Counter()
    seen = {}
    for i, a, b, count in _ngrams(path):
        left[a] += count
        right[b] += count
        word = a + b
        if (
            word in wanted
            and len(word) <= 6
            and min(len(a), len(b)) >= 2
            and count >= 18
        ):
            if count > seen.get(word, (0,))[0]:
                seen[word] = count, i, a, b
    total = sum(left.values())
    for w, (count, i, a, b) in seen.items():
        # Avoid slicing text at a conjunction or leaving a dangling verb.
        if (
            tags.get(a) in {"n", "v", "vn", "a", "an", "b", "nz"}
            and tags.get(b) in {"n", "vn", "nz", "ng"}
            and count * total >= 128 * left[a] * right[b]
        ):
            yield w, i, a, b


def _phrase_rows(root):
    # Same precedence as build_dicts.load_clean_phrase_pinyin, highest first.
    for src in (
        "phrase-pinyin-data/overwrite.txt",
        "phrase-pinyin-data/di.txt",
        "HanLP/data/dictionary/pinyin/pinyin.txt",
        "phrase-pinyin-data/pinyin.txt",
    ):
        for i, line in _lines(root / src):
            line = line.partition("#")[0]
            if src.startswith("HanLP/"):
                word, _, text = line.partition("=")
                py = tuple(
                    base.norm_syl(re.sub(r"[0-9]+$", "", s.strip()))
                    for s in text.split(",")
                )
            else:
                word, _, text = line.partition(":")
                py = tuple(base.strip_pinyin_tones(text))
            word = word.strip()
            if (
                len(word) >= 2
                and len(py) == len(word)
                and base.BASE_SYLLABLES.issuperset(py)
            ):
                yield word, py, f"{src}:{i}"


def _words(root, wanted):
    t2s = base.load_opencc_t2s(root / "OpenCC/data/dictionary")
    for name in ("HanLP", "THUOCL", "jieba", "OpenCC"):
        for rel in TABLES[name]["files"]:
            if rel.endswith(("ngram.txt", "pinyin.txt", "TSCharacters.txt")):
                continue
            for i, line in _lines(root / name / rel):
                fields = line.split()
                if not fields or fields[0].startswith("#"):
                    continue
                w = fields[0]
                if rel.endswith(".big"):
                    w = w.translate(t2s)
                if w in wanted:
                    yield w, f"{name}/{rel}:{i}"


def annotated(word, phrases, primary, standard):
    """Resolve whole phrases first. Do not guess a polyphonic standard character."""
    i = 0
    result = []
    while i < len(word):
        for size in range(min(4, len(word) - i), 1, -1):
            part = word[i : i + size]
            if part in phrases:
                result.extend(phrases[part])
                i += size
                break
        else:
            ch = word[i]
            if (
                ch not in primary
                or len(standard.get(ch, ())) != 1
                or primary[ch] not in standard[ch]
            ):
                return None
            result.append(primary[ch])
            i += 1
    return tuple(result)


def evidence(root, wanted):
    """Return independently reconstructed keys and their public source lines."""
    standard_chars, primary, _, tables = base.load_clean_pinyin_data(
        root / "pinyin-data"
    )
    standard = tables["kTGHZ2013.txt"]
    phrases = base.load_clean_phrase_pinyin(
        root / "phrase-pinyin-data", root / "HanLP/data/dictionary"
    )
    found = {}
    for word, py, src in _phrase_rows(root):
        if word in wanted and phrases.get(word) == py:
            found.setdefault(word, (py, src))
    for word, py in (
        ("男的", ("nan", "de")),
        ("好嘞", ("hao", "lei")),
        ("打款", ("da", "kuan")),
        ("新冠", ("xin", "guan")),
    ):
        if word in wanted and base.IME_PINYIN_PREFER.get("".join(py)) == word:
            found.setdefault(word, (py, "build_dicts.py:IME_PINYIN_PREFER"))
    remaining = wanted - found.keys()
    for word, src in _words(root, remaining):
        if (
            word not in found
            and 2 <= len(word) <= 16
            and all(c in standard_chars for c in word)
        ):
            py = annotated(word, phrases, primary, standard)
            if py:
                found[word] = py, src
    path = "HanLP/data/dictionary/CoreNatureDictionary.ngram.txt"
    for word, i, a, b in _collocations(root / path, wanted - found.keys(), _tags(root)):
        if not base.is_clean_fill_word(word, standard_chars, 4, 6):
            continue
        py = annotated(word, phrases, primary, standard)
        # A greedy match for 强烈地 or 真实地 absorbs the first character
        # of a noun. Trust the attested noun at these reviewed boundaries.
        left = annotated(a, phrases, primary, standard)
        right = annotated(b, phrases, primary, standard)
        if not left or not right:
            continue
        if (a, b) in {("强烈", "地震"), ("真实", "地址")}:
            if phrases.get(b) != right or right[0] != "di":
                continue
        elif py != left + right:
            continue
        found[word] = left + right, f"{path}:{i}"
    return found


def verify(path, root):
    if __package__:
        from .entry_filter import reason
    else:
        from entry_filter import reason
    with path.open(encoding="utf-8", newline="") as stream:
        reader = csv.reader(stream, delimiter="\t", quoting=csv.QUOTE_NONE)
        if next(reader, None) != ["word", "pinyin", "source"]:
            raise ValueError("invalid coverage header")
        rows = list(reader)
    words = {row[0] for row in rows}
    if not rows or len(words) != len(rows) or rows != sorted(rows):
        raise ValueError("expected a sorted, unique, nonempty list of words")
    proof = evidence(root, words)
    for w, p, source in rows:
        py = tuple(p.split(" "))
        if reason(w, py) or proof.get(w) != (py, source):
            raise ValueError(f"unverified entry {w!r} {p!r} at {source}")
    return len(rows)


def verify_edits(path, root):
    """Check the cited source line for each changed syllable, including aliases."""
    if __package__:
        from .clean_dicts import read_edits
    else:
        from clean_dicts import read_edits
    codes = {
        "phrase-pinyin-data/pinyin.txt": "PP",
        "phrase-pinyin-data/di.txt": "DI",
        "phrase-pinyin-data/overwrite.txt": "OW",
        "HanLP/data/dictionary/pinyin/pinyin.txt": "HL",
    }
    phrases = {}
    for w, py, source in _phrase_rows(root):
        file, _, line = source.rpartition(":")
        phrases[codes[file] + ":" + line] = w, py
    standard = base._parse_unihan_pinyin_file(root / "pinyin-data/kTGHZ2013.txt")
    characters = {
        f"TG:{i}": chr(int(line.partition(":")[0][2:], 16))
        for i, line in _lines(root / "pinyin-data/kTGHZ2013.txt")
        if line.startswith("U+")
    }
    checked = 0
    for (w, old), edit in read_edits(path).items():
        new = edit.reading
        if not new:
            continue
        covered = set()
        for ref in re.findall(r"(?:PP|DI|OW|HL|TG):\d+", edit.reason):
            if ref in characters:
                c = characters[ref]
                covered.update(
                    i for i, ch in enumerate(w) if ch == c and new[i] in standard[c]
                )
            else:
                part, py = phrases[ref]
                for i in range(len(w) - len(part) + 1):
                    if w.startswith(part, i) and new[i : i + len(part)] == py:
                        covered.update(range(i, i + len(part)))
        if any(
            i not in covered
            for i, pair in enumerate(zip(old, new))
            if pair[0] != pair[1]
        ):
            raise ValueError(f"unsupported reading edit: {w} {new}")
        checked += 1
    return checked


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sources", type=Path, required=True)
    parser.add_argument(
        "--fetch", action="store_true", help="download missing pinned public files"
    )
    parser.add_argument("--tsv", type=Path, default=REVIEWED)
    parser.add_argument("--edits", type=Path, default=HERE / "cleanup.tsv")
    args = parser.parse_args()
    check_sources(args.sources, args.fetch)
    print(f"Verified {verify(args.tsv, args.sources)} public readings")
    print(
        f"Verified evidence for {verify_edits(args.edits, args.sources)} reading edits"
    )


if __name__ == "__main__":
    main()
