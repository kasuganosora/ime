"""Build word-aligned public continuation counts from HanLP, jieba and text.

Each input text line is one sentence. Spaces are hard boundaries between Han
runs. Inputs must be normalized and filtered before mining. See assoc_recall.md.
"""

import argparse
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path
import re
import struct
import subprocess
import tempfile

if __package__:
    from .build_assoc import load_imcd_costs
else:
    from build_assoc import load_imcd_costs

HERE = Path(__file__).resolve().parent
HAN = re.compile(r"[\u4e00-\u9fff]{1,6}")
ROW = struct.Struct("<QI")


def checksum(path):
    h = sha256()
    with path.open("rb") as f:
        for b in iter(lambda: f.read(1 << 20), b""):
            h.update(b)
    return h.hexdigest()


def verified(sources, name, path):
    spec = json.loads((HERE / "coverage_sources.json").read_text(encoding="utf8"))
    file = sources / name / path
    if checksum(file) != spec[name]["files"][path]:
        raise ValueError("wrong revision " + str(file))
    return file


def lexicon(sources, imcd, out):
    # Preserve the same ID space for all evidence streams, including skipped
    # words. Only words with independent lexical evidence can be segmented.
    core = verified(sources, "HanLP", "data/dictionary/CoreNatureDictionary.txt")
    supplement = verified(sources, "jieba", "jieba/dict.txt")
    ng = verified(sources, "HanLP", "data/dictionary/CoreNatureDictionary.ngram.txt")
    costs = load_imcd_costs(imcd)
    freq = Counter()
    with core.open(encoding="utf-8-sig") as f:
        for row in f:
            parts = row.split()
            if parts and HAN.fullmatch(parts[0]):
                freq[parts[0]] += sum(int(x) for x in parts[2::2] if x.isdigit())
    with supplement.open(encoding="utf8") as f:
        for row in f:
            w, n, _ = row.split()
            if w not in freq and HAN.fullmatch(w) and w in costs and int(n) >= 3:
                freq[w] = max(1, int(n) * 0.18)
    vocab = out / "vocab.tsv"
    ids = {}
    with vocab.open("x", encoding="utf8", newline="\n") as sink:
        for i, w in enumerate(sorted(costs), 1):
            if not w or "\t" in w or "\n" in w:
                raise ValueError("unusable word")
            ids[w] = i
            sink.write(f"{w}\t{freq[w]:.4f}\n")
    seen = Counter()
    with ng.open(encoding="utf-8-sig") as f:
        for row in f:
            fields = row.split()
            if len(fields) != 2 or fields[0].count("@") != 1 or not fields[1].isdigit():
                continue
            p, q = fields[0].split("@")
            if p in ids and q in ids and p != q and int(fields[1]) > 0:
                seen[(ids[p] << 32) | ids[q]] += int(fields[1])
    with (out / "han.bin").open("xb") as f:
        for k in sorted(seen):
            f.write(ROW.pack(k, seen[k]))
    return dict(
        vocab=len(ids),
        active=sum(freq[w] > 0 for w in ids),
        han=len(seen),
        upstream={f.name: checksum(f) for f in (core, supplement, ng, imcd)},
        files={p.name: checksum(p) for p in [vocab, out / "han.bin"]},
    )


def alternative_vocab(sources, out):
    """One ID space, two segmentations. A second view is not independent evidence."""
    source = verified(sources, "jieba", "jieba/dict.txt")
    freq = {}
    with source.open(encoding="utf8") as f:
        for row in f:
            w, n, _ = row.split()
            if HAN.fullmatch(w):
                freq[w] = int(n)
    vocab = out / "vocab.tsv"
    if json.loads((out / "lexicon.json").read_text("utf8"))["files"][
        "vocab.tsv"
    ] != checksum(vocab):
        raise ValueError("vocabulary drift")
    dest = out / "seg.tsv"
    with (
        vocab.open(encoding="utf8") as f,
        dest.open("x", encoding="utf8", newline="\n") as g,
    ):
        for line in f:
            word = line.split("\t")[0]
            g.write(f"{word}\t{freq.get(word, 0)}\n")
    return dict(
        vocab=checksum(vocab),
        source=checksum(source),
        files={dest.name: checksum(dest)},
    )


def count(files, out, name, exclude=(), alternative=False):
    if (
        not files
        or not re.fullmatch("[A-Za-z0-9_-]+", name)
        or name in {"han", "vocab", "seg", "lexicon"}
    ):
        raise ValueError("expected input text files and a new stream name")
    vocab = out / "vocab.tsv"
    if json.loads((out / "lexicon.json").read_text("utf8"))["files"][
        "vocab.tsv"
    ] != checksum(vocab):
        raise ValueError("vocabulary drift")
    src = HERE / "_assoc_counts/main.go"
    seg = vocab
    if alternative:
        seg = out / "seg.tsv"
        previous = json.loads((out / "seg.json").read_text("utf8"))
        if previous["files"]["seg.tsv"] != checksum(seg) or previous[
            "vocab"
        ] != checksum(vocab):
            raise ValueError("segmentation drift")
    with tempfile.TemporaryDirectory() as d:
        exe = Path(d) / "counts.exe"
        subprocess.run(["go", "build", "-o", exe, src], check=True)
        args = [exe, "-vocab", seg, "-out", out / name]
        if exclude:
            args.extend(["-exclude", ",".join(map(str, exclude))])
        subprocess.run([*args, *files], check=True)
    return dict(
        source=checksum(src),
        vocab=checksum(vocab),
        segmentation=checksum(seg),
        inputs=[dict(file=f.name, sha256=checksum(f)) for f in files],
        exclude=[dict(file=f.name, sha256=checksum(f)) for f in exclude],
        files={
            suffix: checksum(out / (name + "." + suffix)) for suffix in ("bin", "ids")
        },
    )


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--out", type=Path, required=True)
    sub = p.add_subparsers(dest="mode", required=True)
    lex = sub.add_parser("lexicon")
    lex.add_argument("--sources", type=Path, required=True)
    lex.add_argument("--dict", type=Path, required=True)
    seg = sub.add_parser("seg")
    seg.add_argument("--sources", type=Path, required=True)
    run = sub.add_parser("count")
    run.add_argument("--name", required=True)
    run.add_argument("--alternative", action="store_true")
    run.add_argument("--exclude", action="append", type=Path, default=[])
    run.add_argument("files", nargs="+", type=Path)
    a = p.parse_args()
    a.out.mkdir(parents=True, exist_ok=True)
    if a.mode == "lexicon":
        name = "lexicon"
        report = lexicon(a.sources, a.dict, a.out)
    elif a.mode == "seg":
        name = "seg"
        report = alternative_vocab(a.sources, a.out)
    else:
        name = a.name
        report = count(a.files, a.out, name, a.exclude, a.alternative)
    with (a.out / (name + ".json")).open("x", encoding="utf8", newline="\n") as f:
        print(json.dumps(report, sort_keys=True, indent=2), file=f)
    print(name, report["files"])


if __name__ == "__main__":
    main()
