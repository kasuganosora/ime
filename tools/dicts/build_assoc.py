#!/usr/bin/env python3
"""Mine a dicts association table from open sentence next-word counts.

The decode bigram is a negative-PMI sentence model. Association needs
P(next|prev) from real continuations, plus trigram continuations such as
数据+库 -> 的. Open rime-ice phrases are only a backoff when a prefix is
rare in the sentence corpora. This script writes:
  - dicts/imecore_assoc.bin   IMCA v1 next-word table
  - /tmp/dicts_assoc_train.bin optional pairwise ranking dump
"""

from __future__ import annotations

import argparse
import collections
import math
import pathlib
import struct
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from build_dicts import is_bmp_cjk_word, iter_yaml_entries  # noqa: E402

ASSOC_IN_DIM = 16
MAX_BI_SUCC = 24
MAX_TRI_SUCC = 12
MAX_PREV_COST = 1400
MAX_NEXT_COST = 1100
TENCENT_WEIGHT = 0.12
SENTENCE_PREV_MIN = 40
SENTENCE_TRI_MIN = 12
PLURAL_SPLIT = {
    "我们": ("我", "们"),
    "你们": ("你", "们"),
    "他们": ("他", "们"),
    "她们": ("她", "们"),
    "它们": ("它", "们"),
    "咱们": ("咱", "们"),
}
OPEN_NEXT = {
    "的", "了", "着", "过", "吗", "呢", "吧", "啊", "呀", "哦", "嘛", "么",
    "啦", "呗", "哈", "哇", "我", "你", "他", "她", "它", "您", "这", "那", "哪",
}
COMMON_SINGLE = {
    "是", "在", "有", "要", "会", "说", "看", "去", "来", "到", "和", "与",
    "及", "或", "而", "但", "且", "把", "被", "让", "给", "对", "从", "向",
    "就", "都", "也", "又", "再", "很", "太", "更", "最", "不", "没", "还",
    "将", "已", "能", "可", "应", "只", "才", "正", "上", "下", "中", "里",
}
KEEP_DE_TAIL = {"好的", "真的", "我的", "你的", "他的", "是的"}


def load_imcd_costs(path: pathlib.Path) -> dict[str, int]:
    data = path.read_bytes()
    magic, ver, syl_count, entry_count = struct.unpack_from("<4sIII", data, 0)
    if magic != b"IMCD" or ver != 1:
        raise SystemExit(f"bad dict header {magic!r} v{ver}")
    pos = 16
    for _ in range(syl_count):
        n = data[pos]
        pos += 1 + n
    costs: dict[str, int] = {}
    for _ in range(entry_count):
        wlen = data[pos]
        pos += 1
        word = data[pos : pos + wlen].decode("utf-8")
        pos += wlen
        ns = data[pos]
        pos += 1 + 2 * ns + 6
        raw = struct.unpack_from("<H", data, pos - 6)[0]
        prev = costs.get(word)
        if prev is None or raw < prev:
            costs[word] = raw
    return costs


def assoc_segment(word: str, vocab: dict[str, int]) -> list[str]:
    """Prefer common 2-char tokens so 今天天气很好 stays 今天/天气/很好."""
    out = []
    i = 0
    n = len(word)
    while i < n:
        matched = None
        if i + 2 <= n and word[i : i + 2] in vocab:
            matched = word[i : i + 2]
        else:
            for length in (3, 4, 1):
                if i + length > n:
                    continue
                piece = word[i : i + length]
                if length == 1 or piece in vocab:
                    matched = piece
                    break
        if matched is None:
            matched = word[i]
        out.append(matched)
        i += len(matched)
    return out


def next_ok(prev: str, nxt: str, costs: dict[str, int]) -> bool:
    if not prev or not nxt or nxt == prev:
        return False
    next_cost = costs.get(nxt)
    if next_cost is None or next_cost > MAX_NEXT_COST:
        return False
    if len(nxt) == 2 and nxt.endswith("的") and nxt not in KEEP_DE_TAIL:
        return False
    if len(nxt) < len(prev) and prev.endswith(nxt) and nxt not in OPEN_NEXT:
        return False
    if len(nxt) == 1 and nxt not in OPEN_NEXT and nxt not in COMMON_SINGLE:
        joined = costs.get(prev + nxt)
        if joined is None or joined > 950:
            return False
    return True


def to_simplified(text: str) -> str:
    try:
        from opencc import OpenCC
    except ImportError:
        return text
    conv = getattr(to_simplified, "_conv", None)
    if conv is None:
        conv = OpenCC("t2s")
        to_simplified._conv = conv
    return conv.convert(text)


def note_plural(bi, tri, prev: str, tok: str, costs: dict[str, int]) -> None:
    pair = PLURAL_SPLIT.get(tok)
    if not pair:
        return
    head, tail = pair
    if costs.get(head, 9999) <= MAX_PREV_COST and next_ok(head, tail, costs):
        bi[head][tail] += 1.0
        if prev and costs.get(prev, 9999) <= MAX_PREV_COST:
            tri[(prev, head)][tail] += 1.0


def iter_sentence_files(corpus: pathlib.Path):
    if corpus.is_file():
        yield corpus
        return
    if not corpus.exists():
        return
    files = sorted(corpus.rglob("*sentences.txt"))
    if not files:
        files = sorted(p for p in corpus.rglob("*.txt") if p.is_file())
    yield from files


def iter_sentence_chunks(corpus: pathlib.Path):
    for path in iter_sentence_files(corpus):
        for line in path.read_text(encoding="utf-8", errors="ignore").splitlines():
            sent = line.split("\t", 1)[-1]
            sent = to_simplified(sent)
            cjk = sum(1 for ch in sent if "\u4e00" <= ch <= "\u9fff")
            if cjk < 2 or cjk / max(1, len(sent)) < 0.65:
                continue
            text = "".join(ch if "\u4e00" <= ch <= "\u9fff" else " " for ch in sent)
            for chunk in text.split():
                if len(chunk) >= 2:
                    yield chunk


def mine_sentences(corpus: pathlib.Path, vocab: dict[str, int], costs: dict[str, int]):
    bi = collections.defaultdict(lambda: collections.defaultdict(float))
    tri = collections.defaultdict(lambda: collections.defaultdict(float))
    n_chunk = 0
    for chunk in iter_sentence_chunks(corpus):
        n_chunk += 1
        # Keep 我们 / 他们 intact as next words, and also record 我→们.
        seg = assoc_segment(chunk, vocab)
        prev = ""
        for tok in seg:
            note_plural(bi, tri, prev, tok, costs)
            prev = tok
        for a, b in zip(seg, seg[1:]):
            if costs.get(a, 9999) <= MAX_PREV_COST and next_ok(a, b, costs):
                bi[a][b] += 1.0
        for a, b, c in zip(seg, seg[1:], seg[2:]):
            if (
                costs.get(a, 9999) <= MAX_PREV_COST
                and costs.get(b, 9999) <= MAX_PREV_COST
                and next_ok(b, c, costs)
            ):
                tri[(a, b)][c] += 1.0
    return bi, tri, n_chunk


def blend_counts(sentence, phrase, minimum: float):
    out = collections.defaultdict(lambda: collections.defaultdict(float))
    keys = set(sentence) | set(phrase)
    for key in keys:
        sent = sentence.get(key) or {}
        if sum(sent.values()) >= minimum:
            for nxt, cnt in sent.items():
                out[key][nxt] += cnt
            continue
        for nxt, cnt in (phrase.get(key) or {}).items():
            out[key][nxt] += cnt
        for nxt, cnt in sent.items():
            out[key][nxt] += cnt
    return out


def iter_open_phrases(rime_ice: pathlib.Path, supplement: pathlib.Path):
    paths = []
    if rime_ice.exists():
        paths.extend(sorted(rime_ice.glob("*.dict.yaml")))
    if supplement.exists():
        paths.append(supplement)
    for path in paths:
        weight = TENCENT_WEIGHT if path.name == "tencent.dict.yaml" else 1.0
        for parts in iter_yaml_entries(path):
            if not parts:
                continue
            word = parts[0]
            if not is_bmp_cjk_word(word) or not (2 <= len(word) <= 16):
                continue
            freq = 1
            if len(parts) >= 3 and parts[2].isdigit():
                freq = max(1, int(parts[2]))
            elif len(parts) >= 2 and parts[1].isdigit():
                freq = max(1, int(parts[1]))
            yield word, freq, weight


def cond_score(count: float, prev_total: float) -> int:
    cond = count / (prev_total + 1.0)
    raw = 900.0 * math.log1p(count) * (0.35 + cond)
    return max(1, min(65535, int(round(raw))))


def write_assoc(path: pathlib.Path, words: list[str], bi, tri) -> None:
    wid = {w: i + 1 for i, w in enumerate(words)}
    bi_kept = []
    for prev, succ in bi.items():
        pid = wid.get(prev)
        if not pid:
            continue
        total = sum(succ.values())
        ranked = sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_BI_SUCC]
        items = []
        for nxt, cnt in ranked:
            nid = wid.get(nxt)
            if nid:
                items.append((nid, cond_score(cnt, total)))
        if items:
            bi_kept.append((pid, items))
    bi_kept.sort()

    tri_kept = []
    for (a, b), succ in tri.items():
        id1, id2 = wid.get(a), wid.get(b)
        if not id1 or not id2:
            continue
        total = sum(succ.values())
        ranked = sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_TRI_SUCC]
        items = []
        for nxt, cnt in ranked:
            nid = wid.get(nxt)
            if nid and cnt >= 6.0 and total >= 10.0:
                items.append((nid, cond_score(cnt, total)))
        if items:
            tri_kept.append((id1, id2, items))
    tri_kept.sort()

    bi_count = sum(len(items) for _, items in bi_kept)
    buf = bytearray()
    buf += struct.pack("<4sIIIII", b"IMCA", 1, len(words), bi_count, len(tri_kept), 0)
    for word in words:
        raw = word.encode("utf-8")
        buf += struct.pack("<B", len(raw))
        buf += raw

    offsets = [0] * (len(words) + 2)
    packed = bytearray()
    cursor = 0
    by_prev = {pid: items for pid, items in bi_kept}
    for pid in range(len(words) + 1):
        offsets[pid] = cursor
        for nid, score in by_prev.get(pid, []):
            packed += struct.pack("<IH", nid, score)
            cursor += 1
    offsets[len(words) + 1] = cursor
    buf += struct.pack(f"<{len(offsets)}I", *offsets)
    buf += packed

    for id1, id2, items in tri_kept:
        buf += struct.pack("<IIH", id1, id2, len(items))
        for nid, score in items:
            buf += struct.pack("<IH", nid, score)
    path.write_bytes(buf)
    print(
        f"[assoc] words={len(words)} bigrams={bi_count} trigrams={len(tri_kept)} "
        f"size={path.stat().st_size / (1024 * 1024):.2f}MB"
    )


def feat_row(prev, nxt, costs, bi_score, tri_score, phrase_hit, joined, greeting):
    prev_cost = costs.get(prev, 1400)
    next_cost = costs.get(nxt, 1400)
    return [
        1.0,
        prev_cost / 2046.0,
        next_cost / 2046.0,
        bi_score / 65535.0,
        tri_score / 65535.0,
        0.0,
        1.0 if phrase_hit else 0.0,
        1.0 if joined else 0.0,
        min(len(nxt), 6) / 6.0,
        min(len(prev), 6) / 6.0,
        1.0 if nxt in {"的", "了", "吗", "呢", "吧", "啊", "呀"} else 0.0,
        1.0 if greeting else 0.0,
        1.0 if bi_score else 0.0,
        1.0 if tri_score else 0.0,
        0.0,
        1.0 if len(nxt) == 1 else 0.0,
    ]


def dump_train(path: pathlib.Path, bi, costs, phrases_by_prev, gold_next) -> None:
    greetings = {"你好", "您好", "谢谢", "请问", "麻烦"}
    common = [w for w, c in costs.items() if c <= 700 and 1 <= len(w) <= 2]
    common.sort(key=lambda w: (costs[w], w))
    rows = []
    for prev, golds in gold_next.items():
        if prev not in costs or costs[prev] > MAX_PREV_COST:
            continue
        succ = bi.get(prev)
        if not succ:
            continue
        ranked_gold = sorted(golds.items(), key=lambda kv: (-kv[1], kv[0]))
        gold = ranked_gold[0][0]
        if gold not in costs:
            continue
        total = sum(succ.values())
        cands = [gold]
        for nxt, _ in sorted(succ.items(), key=lambda kv: (-kv[1], kv[0])):
            if nxt not in cands:
                cands.append(nxt)
            if len(cands) >= 6:
                break
        for nxt in common:
            if nxt != prev and nxt not in cands:
                cands.append(nxt)
            if len(cands) >= 8:
                break
        if len(cands) < 2:
            continue
        # Keep gold off a fixed slot so a collapsed ranker cannot win by index.
        rot = sum(ord(ch) for ch in prev) % len(cands)
        cands = cands[rot:] + cands[:rot]
        feats = []
        target = 0
        for i, nxt in enumerate(cands):
            if nxt == gold:
                target = i
            feats.append(
                feat_row(
                    prev,
                    nxt,
                    costs,
                    cond_score(succ.get(nxt, 0.0), total),
                    0,
                    phrases_by_prev.get(prev, {}).get(nxt, False),
                    (prev + nxt) in costs,
                    prev in greetings,
                )
            )
        rows.append((feats, target))
        if len(rows) >= 20000:
            break
    with path.open("wb") as f:
        f.write(struct.pack("<4sII", b"TRNA", 1, ASSOC_IN_DIM))
        for feats, target in rows:
            f.write(struct.pack("<IIi", 0, len(feats), target))
            for row in feats:
                f.write(struct.pack("<" + "f" * ASSOC_IN_DIM, *row))
    print(f"[assoc-train] queries={len(rows)} -> {path}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rime-ice", default="/tmp/rime-ice/cn_dicts")
    ap.add_argument("--supplement", default="dicts/supplement.dict.yaml")
    ap.add_argument("--dict", default="dicts/imecore_dict.bin")
    ap.add_argument("--corpus", default="/tmp/assoc-corpus")
    ap.add_argument("--out", default="dicts/imecore_assoc.bin")
    ap.add_argument("--dump-train", default="")
    args = ap.parse_args()

    costs = load_imcd_costs(pathlib.Path(args.dict))
    vocab = {w: c for w, c in costs.items() if c <= 1600 and 1 <= len(w) <= 4}
    phrase_bi = collections.defaultdict(lambda: collections.defaultdict(float))
    phrase_tri = collections.defaultdict(lambda: collections.defaultdict(float))
    phrase_hit = collections.defaultdict(dict)

    n_phr = 0
    for word, freq, src_weight in iter_open_phrases(pathlib.Path(args.rime_ice), pathlib.Path(args.supplement)):
        n_phr += 1
        wt = math.log1p(freq) * src_weight
        seg = assoc_segment(word, vocab)
        if len(seg) >= 2:
            phrase_hit[seg[0]]["".join(seg[1:])] = True
        prev = ""
        for tok in seg:
            pair = PLURAL_SPLIT.get(tok)
            if pair:
                head, tail = pair
                if costs.get(head, 9999) <= MAX_PREV_COST and next_ok(head, tail, costs):
                    phrase_bi[head][tail] += wt
                    if prev and costs.get(prev, 9999) <= MAX_PREV_COST:
                        phrase_tri[(prev, head)][tail] += wt
            prev = tok
        for a, b in zip(seg, seg[1:]):
            if costs.get(a, 9999) <= MAX_PREV_COST and next_ok(a, b, costs):
                phrase_bi[a][b] += wt
        for a, b, c in zip(seg, seg[1:], seg[2:]):
            if (
                costs.get(a, 9999) <= MAX_PREV_COST
                and costs.get(b, 9999) <= MAX_PREV_COST
                and next_ok(b, c, costs)
            ):
                phrase_tri[(a, b)][c] += wt
        # Short dictionary phrases such as 会议室 / 数据库 still contribute the
        # committed head plus the immediate remainder when segmentation keeps
        # the whole phrase as one token.
        if 3 <= len(word) <= 6:
            for cut in (2, 1, 3):
                if cut >= len(word):
                    continue
                prev, nxt = word[:cut], word[cut:]
                if prev in vocab and next_ok(prev, nxt, costs):
                    phrase_bi[prev][nxt] += wt * 0.55
                    phrase_hit[prev][nxt] = True
                    break

    sent_bi, sent_tri, n_chunk = mine_sentences(pathlib.Path(args.corpus), vocab, costs)
    if n_chunk == 0:
        raise SystemExit(f"no sentence corpus under {args.corpus}")
    bi = blend_counts(sent_bi, phrase_bi, SENTENCE_PREV_MIN)
    tri = blend_counts(sent_tri, phrase_tri, SENTENCE_TRI_MIN)
    gold_next = bi

    words = sorted({w for prev, succ in bi.items() for w in (prev, *succ) if w in costs})
    write_assoc(pathlib.Path(args.out), words, bi, tri)
    print(f"[assoc] mined phrases={n_phr} sentence_chunks={n_chunk} prev={len(bi)}")
    if args.dump_train:
        dump_train(pathlib.Path(args.dump_train), bi, costs, phrase_hit, gold_next)


if __name__ == "__main__":
    main()
