"""Build a candidate IMCA v2 from public word counts without changing the installed dictionaries."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import numpy as np

if __package__:
    from . import assoc_counts, build_assoc as base, clean_dicts, entry_filter
else:
    import assoc_counts
    import build_assoc as base
    import clean_dicts
    import entry_filter

COUNT = np.dtype([("key", "<u8"), ("count", "<u4")])
PRESETS = {
    "append": (0.15, 0.25, 0.60),
    "prior": (0.45, 0.20, 0.35),
    "balanced": (0.15, 0.25, 0.60),
    "natural": (0.05, 0.12, 0.83),
    "formal": (0.10, 0.44, 0.46),
    "twin": (0.05, 0.12, 0.83),
    "mixed": (0.05, 0.12, 0.83),
    "modern": (0.04, 0.08, 0.88),
    "confirm": (0.05, 0.12, 0.83),
    "broad": (0.05, 0.12, 0.83),
    "evidence": (0.04, 0.08, 0.88),
}
ALT_SHARE = {
    "mixed": 0.5,
    "twin": 0.85,
    "modern": 0.75,
    "confirm": 0.85,
    "broad": 0.85,
    "evidence": 0.9,
}
EXTRA_SHARE = {"confirm": 0.20, "broad": 0.0, "evidence": 0.28}
EXCLUDE = (
    {
        "妈的",
        "混蛋",
        "你妈的",
        "狗东西",
        "疫情",
        "新冠",
        "新冠肺炎",
        "都可",
        "也更",
        "还更",
        "就更",
        "类别",
        "大小",
        "简介",
        "名称",
        "介绍",
        "小编",
        "网友",
        "本文",
        "本报",
        "本网",
        "转载",
        "投稿",
        "记者",
        "博彩",
        "赌场",
        "色情",
        "赌博",
        "性爱",
        "招嫖",
        "裸聊",
        "黄色网站",
        "色情片",
        "色情网站",
        "黄网",
        "上篇",
        "下篇",
        "来源",
        "编辑",
        "责编",
        "上图",
        "下图",
        "相关阅读",
        "版权所有",
        "手机号",
        "本站",
        "点击",
        "原文",
        "浏览",
        "微信号",
        "网址",
        "扫码",
        "二维码",
    }
    | base.BAD_ASSOC_NEXT
    | base.BROKEN_ASSOC_FRAGMENTS
)
HAN = re.compile(r"[\u4e00-\u9fff]{1,6}")
RUNS = re.compile(r"(.)\1\1|(.{2,4})\2\2")


# Avoid incomplete suffixes, catalog fragments and unsolicited negative content.
def word_safe(w):
    return (
        bool(HAN.fullmatch(w))
        and w not in EXCLUDE
        and not (
            entry_filter.noise_reason(w)
            or entry_filter._INSULT.search(w)
            or entry_filter._ADULT.fullmatch(w)
            or entry_filter._GAMBLING.fullmatch(w)
            or entry_filter._PROMOTION.fullmatch(w)
            or (len(w) == 2 and w.endswith("的") and w not in base.KEEP_DE_TAIL)
        )
    )


def standalone_words():
    core = Path(__file__).resolve().parents[2] / "core" / "assoc_evidence.go"
    chars = re.search(
        r'const assocStandaloneSingles = "([^"]+)"', core.read_text("utf8")
    )
    if not chars or len(chars[1]) != len(set(chars[1])):
        raise ValueError("invalid standalone list")
    return set(chars[1])


def safe_pair(p, w, costs, blocked, standalone=False):
    if p == w or not w or not p or (p, w) in base.NEWS_PAIR_DROP:
        return False
    if len(w) < len(p) and p.endswith(w) and w not in base.OPEN_NEXT:
        return False
    joined = p + w
    if len(w) == 1 and w not in base.COMMON_SINGLE and w not in base.OPEN_NEXT:
        if not standalone and not 0 < costs.get(joined, 65535) <= 1700:
            return False
    if joined in blocked or RUNS.search(joined) or entry_filter._INSULT.search(joined):
        return False
    return not (
        entry_filter._ADULT.fullmatch(joined)
        or entry_filter._GAMBLING.fullmatch(joined)
        or entry_filter._PROMOTION.fullmatch(joined)
    )


def stream(folder, name):
    meta = json.loads(
        (folder / ("lexicon.json" if name == "han" else name + ".json")).read_text(
            "utf8"
        )
    )
    p = folder / (name + ".bin")
    if assoc_counts.checksum(p) != meta["files"]["han.bin" if name == "han" else "bin"]:
        raise ValueError("count checksum")
    if name != "han" and meta["vocab"] != assoc_counts.checksum(folder / "vocab.tsv"):
        raise ValueError("vocabulary")
    data = np.memmap(p, dtype=COUNT, mode="r")
    if (
        not len(data)
        or np.any(data["key"][1:] <= data["key"][:-1])
        or not np.all(data["count"])
    ):
        raise ValueError("expected strictly increasing nonempty counts")
    return data


def values(table, keys):
    ix = np.searchsorted(table["key"], keys).clip(max=len(table) - 1)
    return np.where(table["key"][ix] == keys, table["count"][ix], 0)


def load_vocab(folder):
    lexicon = json.loads((folder / "lexicon.json").read_text("utf8"))
    p = folder / "vocab.tsv"
    if assoc_counts.checksum(p) != lexicon["files"]["vocab.tsv"]:
        raise ValueError("vocabulary changed")
    words = [""] + [line.split("\t")[0] for line in p.read_text("utf8").splitlines()]
    if len(words) != lexicon["vocab"] + 1:
        raise ValueError("unaligned vocabulary")
    return words


def total_by_prefix(table, n):
    return np.bincount(
        (table["key"] >> 32).astype(np.int32), weights=table["count"], minlength=n
    )


def old_counts(imca, ids):
    _, old, tri = base.read_imca_raw(imca)
    a = np.asarray(
        [((ids[p] << 32) | ids[w], s) for p, items in old.items() for w, s in items],
        dtype=COUNT,
    )
    a.sort(order="key")
    return a, tri


def prepare(counts, imcd, imca, attested=False, dual=False, confirmed=False):
    words = load_vocab(counts)
    ids = {w: i for i, w in enumerate(words)}
    costs = base.load_imcd_costs(imcd)
    if set(ids) != (set(costs) | {""}):
        raise ValueError("dictionary drift")
    edits = clean_dicts.read_edits()
    removed = {w for (w, _), e in edits.items() if not e.reading and w not in costs}
    blocked = clean_dicts.blocked_joins(edits, removed)
    old, tri = old_counts(imca, ids)
    web, han, chat = [stream(counts, name) for name in ("web", "han", "chat")]
    views = {"web": web, "han": han, "chat": chat}
    if dual:
        views["alt"] = stream(counts, "alt")
        # A second segmentation of exactly the same sentences counts once.
        if assoc_counts.checksum(counts / "alt.ids") != assoc_counts.checksum(
            counts / "web.ids"
        ):
            raise ValueError("segmentation sources differ")
    if confirmed:
        views["confirm"] = stream(counts, "confirm")
        meta = json.loads((counts / "confirm.json").read_text("utf8"))
        blocked_ids = {item["file"]: item["sha256"] for item in meta["exclude"]}
        for name in ("chat", "web"):
            key = name + ".ids"
            if blocked_ids.get(key) != assoc_counts.checksum(counts / key):
                raise ValueError("confirmation texts must be independent")
    candidates = np.unique(
        np.concatenate(
            [old["key"], *(v["key"][v["count"] >= 2] for v in views.values())]
        )
    )
    if int((candidates >> 32).max()) >= len(words) or int(
        (candidates & 0xFFFFFFFF).max()
    ) >= len(words):
        raise ValueError("out of range")
    eligible = np.array(
        [
            bool(w) and costs[w] <= 1600 and word_safe(w) and w not in removed
            for w in words
        ]
    )
    prev = (candidates >> 32).astype(np.int32)
    nxt = (candidates & 0xFFFFFFFF).astype(np.int32)
    original = values(old, candidates)
    # Preserve already reviewed entries as a separate control. New additions
    # must independently satisfy the eligibility checks.
    keep = (original > 0) | (eligible[prev] & eligible[nxt])
    allow = np.zeros(len(candidates), dtype=bool)
    if attested:
        standalone = standalone_words() - set(base.COMMON_SINGLE) - set(base.OPEN_NEXT)
        ix = np.flatnonzero(keep & np.array([w in standalone for w in words])[nxt])
        k = candidates[ix]
        support = values(web, k)
        if dual:
            support = np.maximum(support, values(views["alt"], k))
        corroborated = values(han, k) >= 2
        if confirmed:
            corroborated |= (values(views["confirm"], k) >= 2) | (values(chat, k) >= 2)
        allow[ix] = (support >= 5) & corroborated
        # Legacy edges must also satisfy the new evidence requirement
        # if the ordinary joined-word check would have rejected them.
        for t in ix[(original[ix] > 0) & ~allow[ix]]:
            if not 0 < costs.get(words[prev[t]] + words[nxt[t]], 65535) <= 1700:
                keep[t] = False
    selected = np.flatnonzero(keep)
    legal = np.fromiter(
        (
            safe_pair(words[i], words[j], costs, blocked, trusted)
            for i, j, trusted in zip(prev[selected], nxt[selected], allow[selected])
        ),
        dtype=bool,
        count=len(selected),
    )
    keep[selected] = legal | (original[selected] > 0)
    keys = candidates[keep]
    p, q = prev[keep], nxt[keep]
    raw = original[keep]
    print("qualified", len(keys), "prior", np.count_nonzero(raw), flush=True)
    result = dict(key=keys, prev=p, next=q, raw=raw)
    n = len(words)
    for name, table in views.items():
        result[name] = values(table, keys)
        result[name + "_total"] = total_by_prefix(table, n)[p].astype(np.float32)
    result["demote"] = np.fromiter(
        (words[j] in base.NEWS_PAIR_DEMOTE.get(words[i], ()) for i, j in zip(p, q)),
        dtype=bool,
        count=len(keys),
    )
    return result, words, tri


def rank(data, words, name, cap):
    # Shrink each source by its own context support. The input scores are
    # log-scaled and are not comparable to raw frequency counts.
    old_weight, han_weight, web_weight = PRESETS[name]
    p, q, raw = data["prev"], data["next"], data["raw"]
    n = len(words)
    old = raw > 0
    prior = np.exp((np.minimum(raw.astype(np.float32), 3800) - 3000) / 400) * old
    prior_total = np.bincount(p, weights=prior, minlength=n)
    posterior = (prior / (prior_total[p] + 1e-12) * old_weight).astype(np.float32)
    evidence = np.bincount(p, weights=old, minlength=n)[p]
    norm = np.where(evidence > 0, old_weight, 0).astype(np.float32)
    alt = ALT_SHARE.get(name, 0.0)
    extra = EXTRA_SHARE.get(name, 0.0)
    for source, weight, discount in (
        ("web", web_weight * (1 - alt) * (1 - extra), 8),
        ("alt", web_weight * alt * (1 - extra), 8),
        ("confirm", web_weight * extra, 8),
        ("han", han_weight, 12),
        ("chat", 0.28 if name == "modern" else 0.12, 55),
    ):
        if not weight:
            continue
        total = data[source + "_total"]
        posterior += weight * data[source] / (total + discount)
        norm += weight * total / (total + discount)
    posterior /= np.maximum(norm, 1e-8)
    posterior[data["demote"]] *= 0.20
    score = (
        np.rint(3000 + 375 * np.log(np.maximum(1e-8, posterior) * 10))
        .clip(35, 6500)
        .astype(np.int32)
    )
    if name == "append":
        floor = np.full(n, 65535, dtype=np.int32)
        np.minimum.at(floor, p[old], raw[old].astype(np.int32))
        score = np.where(
            old,
            raw,
            np.where(
                evidence == 0, score, np.maximum(1, np.minimum(floor[p] - 1, score))
            ),
        ).astype(np.int32)
    # Preserve the existing conversational priorities; do not impose a new
    # global head on unrelated contexts. Suppress stale prior-only edges in
    # dense contexts when multiple independent sources agree.
    order = np.lexsort((q, -score, p))
    pp = p[order]
    rank_in_group = np.arange(len(pp)) - np.repeat(
        np.flatnonzero(np.r_[True, pp[1:] != pp[:-1]]), np.bincount(pp)[np.unique(pp)]
    )
    keep = order[rank_in_group < cap]
    result = {}
    for i, j, s in zip(p[keep], q[keep], score[keep]):
        result.setdefault(words[i], {})[words[j]] = int(s)
    if name != "append":
        ids = {w: i for i, w in enumerate(words)}
        heads = set(base.CONVERSATIONAL_PRIORS) | {
            h for h, _ in base.PLURAL_SPLIT.values()
        }
        for w in heads:
            if w not in result:
                continue
            i = ids[w]
            a, b = np.searchsorted(p, [i, i + 1])
            required = {k for k, _ in base.CONVERSATIONAL_PRIORS.get(w, ())}
            required.update(t for h, t in base.PLURAL_SPLIT.values() if h == w)
            for j, s in zip(q[a:b], raw[a:b]):
                if s and words[j] in required:
                    result[w][words[j]] = max(
                        result[w].get(words[j], 0), min(int(s), 2950)
                    )
            if len(result[w]) > cap:
                result[w] = dict(
                    sorted(result[w].items(), key=lambda z: (-z[1], z[0]))[:cap]
                )
    return result


def write(path, bi, tri, attested=False, avoid_repeats=False):
    vocab = {w for p, h in bi.items() for w in (p, *h)}
    vocab.update(w for (p, q), row in tri.items() for w in (p, q, *(k for k, _ in row)))
    words = sorted(vocab)
    ids = {w: i for i, w in enumerate(words, 1)}
    entries = []
    for p, h in bi.items():
        items = sorted(h.items(), key=lambda z: (-z[1], z[0]))
        entries.append((ids[p], [(ids[w], s) for w, s in items]))
    triples = [
        (ids[p], ids[q], [(ids[w], s) for w, s in row]) for (p, q), row in tri.items()
    ]
    if path.exists():
        raise FileExistsError(path)
    base.write_imca_v2(
        path,
        words,
        entries,
        triples,
        attested_singles=attested,
        avoid_repeats=avoid_repeats,
    )
    _, got, tri2 = base.read_imca_raw(path)
    if (
        tri != tri2
        or len(got) != len(bi)
        or any(dict(got[p]) != row for p, row in bi.items())
    ):
        raise ValueError("IMCA round trip")
    return dict(
        attested_singles=attested,
        avoid_repeats=avoid_repeats,
        words=len(words),
        prev=len(bi),
        bigram=sum(map(len, bi.values())),
        trigram=sum(map(len, tri.values())),
        max_successors=max(map(len, bi.values())),
        size=path.stat().st_size,
        sha256=assoc_counts.checksum(path),
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--counts", required=True, type=Path)
    parser.add_argument("--data", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--cap", type=int, default=32)
    parser.add_argument("--attested", action="store_true")
    parser.add_argument(
        "--variants",
        choices=sorted(PRESETS),
        nargs="+",
        default=[k for k in PRESETS if k not in ALT_SHARE],
    )
    a = parser.parse_args()
    if not 24 <= a.cap <= 64:
        raise ValueError("unexpected expansion")
    a.out.mkdir(exist_ok=True, parents=True)
    d = a.data / "imecore_dict.bin"
    old = a.data / "imecore_assoc.bin"
    dual = bool(set(a.variants) & ALT_SHARE.keys())
    if dual and not all(n in ALT_SHARE for n in a.variants):
        raise ValueError("build single and dual views separately")
    confirmed = bool(set(a.variants) & EXTRA_SHARE.keys())
    if confirmed and (not a.attested or not all(n in EXTRA_SHARE for n in a.variants)):
        raise ValueError("build corroborated views separately with --attested")
    data, words, tri = prepare(a.counts, d, old, a.attested, dual, confirmed)
    for name in a.variants:
        rows = rank(data, words, name, a.cap)
        stats = write(a.out / (name + ".bin"), rows, tri, a.attested)
        stats.update(
            preset=name,
            weights=PRESETS[name],
            alt_share=ALT_SHARE.get(name, 0),
            confirmation_share=EXTRA_SHARE.get(name, 0),
            cap=a.cap,
            base=assoc_counts.checksum(old),
            dictionary=assoc_counts.checksum(d),
            counts={
                n: assoc_counts.checksum(a.counts / (n + ".bin"))
                for n in (
                    ["han", "web", "chat"]
                    + (["alt"] if dual else [])
                    + (["confirm"] if confirmed else [])
                )
            },
        )
        print(name, stats, flush=True)
        with (a.out / (name + ".json")).open("x", encoding="utf8", newline="\n") as f:
            print(json.dumps(stats, sort_keys=True, indent=2), file=f)
        del rows


if __name__ == "__main__":
    main()
