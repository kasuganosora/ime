"""Preserve high-confidence word completions when expanding open next-word counts."""

import argparse
from pathlib import Path
import json
from collections import Counter

if __package__:
    from . import assoc_recall as recall
else:
    import assoc_recall as recall

base = recall.base
sha = recall.assoc_counts.checksum


def protect(prev, prior, current, costs, cap, stats):
    scores = dict(current)
    # A whole-word segmenter counts plurals as one token. Keep the existing
    # inflection when its evidence clearly dominates the next continuation.
    if len(prior) >= 2:
        top, weight = prior[0]
        if (
            base.PLURAL_SPLIT.get(prev + top) == (prev, top)
            and weight > prior[1][1] * 1.35
            and weight >= 4000
        ):
            scores[top] = max(weight, max(scores.values()) + 600)
            stats["plural"] += 1
    # Preserve one slot near the head for a complete public dictionary word.
    # Only use a preexisting top-two completion, never manufacture a new tail.
    if len(prev) >= 2 and len(scores) >= 7:
        for nxt, score in prior[:2]:
            if (
                len(nxt) < 2
                or score < 1200
                or costs.get(prev + nxt, 65535) > 1600
                or not recall.word_safe(nxt)
            ):
                continue
            floor = sorted(scores.values(), reverse=True)[5]
            if scores.get(nxt, 0) < floor:
                scores[nxt] = min(max(scores.values()) - 1, floor + 1)
                stats["compound"] += 1
            break
    return dict(sorted(scores.items(), key=lambda p: (-p[1], p[0]))[:cap])


def run(data, source, out, cap, avoid_repeats=False):
    if not 16 <= cap <= 64:
        raise ValueError("invalid cap")
    costs = base.load_imcd_costs(data / "imecore_dict.bin")
    _, prior, tri = base.read_imca_raw(data / "imecore_assoc.bin")
    _, current, triples = base.read_imca_raw(source)
    if triples != tri:
        raise ValueError("trigram changes")
    stats = Counter()
    rows = {}
    for p, items in current.items():
        old = prior.get(p, [])
        if avoid_repeats:
            old = [(w, s) for w, s in old if not recall.RUNS.search(p + w)]
            retained = [(w, s) for w, s in items if not recall.RUNS.search(p + w)]
            stats["removed_repeats"] += len(items) - len(retained)
            items = retained
        if items:
            rows[p] = protect(p, old, items, costs, cap, stats)
    with source.open("rb") as f:
        header = f.read(32)
    attested = int.from_bytes(header[4:8], "little") == 2 and bool(
        int.from_bytes(header[28:32], "little") & base.IMCA_FLAG_ATTESTED_SINGLES
    )
    meta = recall.write(out, rows, tri, attested, avoid_repeats)
    meta.update(
        cap=cap,
        protected=dict(stats),
        source=sha(source),
        base=sha(data / "imecore_assoc.bin"),
        dictionary=sha(data / "imecore_dict.bin"),
    )
    with out.with_suffix(".json").open("x", encoding="utf8", newline="\n") as f:
        print(json.dumps(meta, indent=2, sort_keys=True), file=f)
    print(meta, flush=True)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--data", type=Path, required=True)
    p.add_argument("--source", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--cap", type=int, default=32)
    p.add_argument("--avoid-repeats", action="store_true")
    a = p.parse_args()
    run(a.data, a.source, a.out, a.cap, a.avoid_repeats)
