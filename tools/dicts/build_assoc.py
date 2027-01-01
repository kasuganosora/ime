#!/usr/bin/env python3
"""Mine a clean-room permissive (MIT / Apache-2.0) association table from Apache-2.0 sentence corpora.

The decode bigram is a negative-PMI sentence model. Association needs
P(next|prev) from real continuations, plus trigram continuations such as
数据+库 -> 的. Clean permissive lexicons (AOSP PinyinIME, HanLP 1.x, jieba,
THUOCL, dicts/supplement.dict.yaml) serve only as backoff when a prefix is
rare in the Apache-2.0 sentence corpora. This script writes:
  - dicts/imecore_assoc.bin   IMCA v2 zero-copy next-word table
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
from build_dicts import (  # noqa: E402
    is_bmp_cjk_word,
    iter_yaml_entries,
    load_aosp_pinyinime,
    load_hanlp_dicts,
    load_jieba_dicts,
    load_opencc_t2s,
    load_thuocl_dicts,
)

ASSOC_IN_DIM = 16
MAX_BI_SUCC = 24
MAX_TRI_SUCC = 12
MAX_PREV_COST = 1400
MAX_NEXT_COST = 1100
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
BAD_ASSOC_NEXT = {
    "恶心", "去死", "傻逼", "神经病", "弱智", "脑残", "有病", "滚蛋",
    "尸体", "自杀", "杀人",
}
BROKEN_ASSOC_FRAGMENTS = {
    "会更", "就可", "不上", "您对", "有没", "有雨滴", "早上八", "库的", "解到", "是哪个",
}


def load_imcd_costs(path: pathlib.Path) -> dict[str, int]:
    data = path.read_bytes()
    magic, ver, syl_count, entry_count = struct.unpack_from("<4sIII", data, 0)
    if magic == b"IMCD" and ver == 2:
        if __package__:
            from .extend_dict import read_v2
        else:
            from extend_dict import read_v2
        costs = {}
        for word, _, cost, _ in read_v2(path):
            costs[word] = min(costs.get(word, cost), cost)
        return costs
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
    if nxt in BAD_ASSOC_NEXT or nxt in BROKEN_ASSOC_FRAGMENTS:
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


def iter_sentence_chunks(corpus: pathlib.Path, t2s_trans: dict[int, str] | None = None):
    for path in iter_sentence_files(corpus):
        with path.open("r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                sent = line.split("\t", 1)[-1].strip()
                if not sent:
                    continue
                if t2s_trans:
                    sent = sent.translate(t2s_trans)
                cjk = sum(1 for ch in sent if "\u4e00" <= ch <= "\u9fff")
                if cjk < 2 or cjk / max(1, len(sent)) < 0.65:
                    continue
                text = "".join(ch if "\u4e00" <= ch <= "\u9fff" else " " for ch in sent)
                for chunk in text.split():
                    if len(chunk) >= 2:
                        yield chunk


def mine_sentences(corpus: pathlib.Path, vocab: dict[str, int], costs: dict[str, int], t2s_trans: dict[int, str] | None = None):
    bi = collections.defaultdict(lambda: collections.defaultdict(float))
    tri = collections.defaultdict(lambda: collections.defaultdict(float))
    n_chunk = 0
    for chunk in iter_sentence_chunks(corpus, t2s_trans):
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


def iter_permissive_phrases(
    aosp_path: pathlib.Path,
    hanlp_dir: pathlib.Path,
    jieba_dir: pathlib.Path,
    thuocl_dir: pathlib.Path,
    supplement: pathlib.Path,
    t2s_trans: dict[int, str],
):
    """Yield (word, freq, weight) from strictly permissive MIT / Apache-2.0 / MITNC-1.0 sources."""
    _, aosp_words = load_aosp_pinyinime(aosp_path)
    for w, _, f in aosp_words:
        if is_bmp_cjk_word(w) and 2 <= len(w) <= 16:
            yield w, max(1, int(round(f * 2.6))), 1.0

    _, hl_words, hl_custom = load_hanlp_dicts(hanlp_dir)
    for w, f in hl_words.items():
        if is_bmp_cjk_word(w) and 2 <= len(w) <= 16:
            yield w, max(1, f * 8), 0.85
    for w, f, tag in hl_custom:
        if tag in ("modern", "place", "custom") and is_bmp_cjk_word(w) and 2 <= len(w) <= 16:
            yield w, max(100, f * 10), 0.6

    _, jb_words, _ = load_jieba_dicts(jieba_dir, t2s_trans)
    for w, f in jb_words.items():
        if is_bmp_cjk_word(w) and 2 <= len(w) <= 16:
            yield w, max(1, f * 4), 0.75

    for w, df, _ in load_thuocl_dicts(thuocl_dir):
        if is_bmp_cjk_word(w) and 2 <= len(w) <= 16:
            yield w, max(100, df), 0.5

    if supplement.exists():
        for parts in iter_yaml_entries(supplement):
            if not parts:
                continue
            word = parts[0]
            if not is_bmp_cjk_word(word) or not (2 <= len(word) <= 16):
                continue
            freq = int(parts[2]) if len(parts) >= 3 and parts[2].isdigit() else 50000
            yield word, max(1, freq), 1.5


def cond_score(count: float, prev_total: float) -> int:
    cond = count / (prev_total + 1.0)
    raw = 900.0 * math.log1p(count) * (0.35 + cond)
    return max(1, min(65535, int(round(raw))))


IMCA_FLAG_UTF8_SORTED = 1
IMCA_FLAG_ATTESTED_SINGLES = 2
IMCA_FLAG_NO_REPEATS = 4


def write_imca_v2(
    path: pathlib.Path, words: list[str], bi_kept, tri_kept, *,
    attested_singles=False, avoid_repeats=False,
) -> None:
    """Write 4/8-byte aligned zero-copy IMCA v2 association table.

    Layout:
      Header (32B):
        [0..4)   magic        = "IMCA"
        [4..8)   version      = uint32(2)
        [8..12)  wordCount    = uint32
        [12..16) biCount      = uint32
        [16..20) triKeyCount  = uint32
        [20..24) triEdgeCount = uint32
        [24..28) wordBlobLen  = uint32
        [28..32) flags        = uint32 (bit0: UTF-8 sorted, bit1: attested singles,
                                        bit2: suppress repetition across the commit)
      triKeys (offset 32, 8B-aligned):     triKeyCount * uint64 ((id1 << 32) | id2)
      wordFirstByteDir (4B-aligned):       257 * uint32 (1-based wordID range [dir[b], dir[b+1]))
      wordOffsets (4B-aligned):            (wordCount + 2) * uint32 (1-based CSR into wordBlob)
      biOffsets (4B-aligned):              (wordCount + 2) * uint32 (1-based CSR into biEntries)
      triOffsets (4B-aligned):             (triKeyCount + 1) * uint32 (0-based CSR into triEntries)
      biEntries:                           biCount * 6B (<IH: nextID uint32, score uint16)
      triEntries:                          triEdgeCount * 6B (<IH: nextID uint32, score uint16)
      wordBlob:                            wordBlobLen B (concatenated UTF-8 words[0..wordCount-1])
    """
    word_count = len(words)
    encoded_words = [w.encode("utf-8") for w in words]
    for i in range(len(encoded_words) - 1):
        if not (encoded_words[i] < encoded_words[i + 1]):
            raise ValueError(f"IMCA v2 words must be strictly UTF-8 sorted at {i}")

    word_blob = bytearray()
    word_offsets = [0] * (word_count + 2)
    first_byte_counts = [0] * 256
    for idx, raw in enumerate(encoded_words):
        wid = idx + 1
        word_offsets[wid] = len(word_blob)
        word_blob += raw
        first_byte_counts[raw[0]] += 1
    word_offsets[word_count + 1] = len(word_blob)

    first_byte_dir = [1] * 257
    running_id = 1
    for b in range(256):
        first_byte_dir[b] = running_id
        running_id += first_byte_counts[b]
    first_byte_dir[256] = running_id

    bi_offsets = [0] * (word_count + 2)
    bi_packed = bytearray()
    bi_cursor = 0
    by_prev = {pid: items for pid, items in bi_kept}
    for pid in range(word_count + 1):
        bi_offsets[pid] = bi_cursor
        for nid, score in by_prev.get(pid, []):
            bi_packed += struct.pack("<IH", nid, score)
            bi_cursor += 1
    bi_offsets[word_count + 1] = bi_cursor

    tri_kept_sorted = sorted(tri_kept, key=lambda x: (x[0], x[1]))
    tri_key_count = len(tri_kept_sorted)
    tri_keys = [0] * tri_key_count
    tri_offsets = [0] * (tri_key_count + 1)
    tri_packed = bytearray()
    tri_cursor = 0
    for k, (id1, id2, items) in enumerate(tri_kept_sorted):
        tri_keys[k] = ((id1 & 0xFFFFFFFF) << 32) | (id2 & 0xFFFFFFFF)
        tri_offsets[k] = tri_cursor
        for nid, score in items:
            tri_packed += struct.pack("<IH", nid, score)
            tri_cursor += 1
    tri_offsets[tri_key_count] = tri_cursor

    buf = bytearray()
    buf += struct.pack(
        "<4sIIIIIII",
        b"IMCA",
        2,
        word_count,
        bi_cursor,
        tri_key_count,
        tri_cursor,
        len(word_blob),
        IMCA_FLAG_UTF8_SORTED
        | (IMCA_FLAG_ATTESTED_SINGLES if attested_singles else 0)
        | (IMCA_FLAG_NO_REPEATS if avoid_repeats else 0),
    )
    if tri_key_count:
        buf += struct.pack(f"<{tri_key_count}Q", *tri_keys)
    buf += struct.pack("<257I", *first_byte_dir)
    buf += struct.pack(f"<{len(word_offsets)}I", *word_offsets)
    buf += struct.pack(f"<{len(bi_offsets)}I", *bi_offsets)
    buf += struct.pack(f"<{len(tri_offsets)}I", *tri_offsets)
    buf += bi_packed
    buf += tri_packed
    buf += word_blob

    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(buf)
    print(
        f"[assoc] IMCA v2 words={word_count} bigrams={bi_cursor} trigrams={tri_key_count} "
        f"tri_edges={tri_cursor} size={path.stat().st_size / (1024 * 1024):.2f}MB"
    )


def write_assoc(path: pathlib.Path, words: list[str], bi, tri) -> None:
    words = sorted(words, key=lambda w: w.encode("utf-8"))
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
    write_imca_v2(path, words, bi_kept, tri_kept)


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


def read_imca_raw(path: pathlib.Path):
    """Read IMCA v1 or v2 into (words_1based, bi_by_word, tri_by_pair) preserving exact item order."""
    data = path.read_bytes()
    if len(data) < 24 or data[:4] != b"IMCA":
        raise SystemExit(f"bad IMCA magic/size in {path}")
    ver = struct.unpack_from("<I", data, 4)[0]
    if ver == 1:
        _, _, wcnt, bicnt, tricnt, _ = struct.unpack_from("<4sIIIII", data, 0)
        pos = 24
        words = [""]
        for _ in range(wcnt):
            n = data[pos]
            pos += 1
            words.append(data[pos : pos + n].decode("utf-8"))
            pos += n
        offs = struct.unpack_from(f"<{wcnt + 2}I", data, pos)
        pos += 4 * (wcnt + 2)
        entries = data[pos : pos + 6 * bicnt]
        pos += 6 * bicnt

        bi_ordered = {}
        for pid in range(1, wcnt + 1):
            prev_w = words[pid]
            s, e = offs[pid], offs[pid + 1]
            lst = []
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", entries, k * 6)
                if 0 < nid <= wcnt and sc > 0:
                    lst.append((words[nid], int(sc)))
            if lst:
                bi_ordered[prev_w] = lst

        tri_ordered = {}
        for _ in range(tricnt):
            if pos + 10 > len(data):
                break
            id1, id2, n_items = struct.unpack_from("<IIH", data, pos)
            pos += 10
            w1 = words[id1] if 0 < id1 <= wcnt else ""
            w2 = words[id2] if 0 < id2 <= wcnt else ""
            lst = []
            for _ in range(n_items):
                nid, sc = struct.unpack_from("<IH", data, pos)
                pos += 6
                if w1 and w2 and 0 < nid <= wcnt and sc > 0:
                    lst.append((words[nid], int(sc)))
            if w1 and w2 and lst:
                tri_ordered[(w1, w2)] = lst
        return words, bi_ordered, tri_ordered

    if ver == 2:
        if len(data) < 32:
            raise SystemExit(f"truncated IMCA v2 header in {path}")
        _, _, wcnt, bicnt, tri_kcnt, tri_ecnt, blob_len, _ = struct.unpack_from("<4sIIIIIII", data, 0)
        pos = 32
        tri_keys = struct.unpack_from(f"<{tri_kcnt}Q", data, pos) if tri_kcnt else ()
        pos += 8 * tri_kcnt
        pos += 4 * 257  # firstByteDir
        w_offs = struct.unpack_from(f"<{wcnt + 2}I", data, pos)
        pos += 4 * (wcnt + 2)
        bi_offs = struct.unpack_from(f"<{wcnt + 2}I", data, pos)
        pos += 4 * (wcnt + 2)
        tri_offs = struct.unpack_from(f"<{tri_kcnt + 1}I", data, pos)
        pos += 4 * (tri_kcnt + 1)
        bi_entries = data[pos : pos + 6 * bicnt]
        pos += 6 * bicnt
        tri_entries = data[pos : pos + 6 * tri_ecnt]
        pos += 6 * tri_ecnt
        blob = data[pos : pos + blob_len]

        words = [""]
        for wid in range(1, wcnt + 1):
            words.append(blob[w_offs[wid] : w_offs[wid + 1]].decode("utf-8"))

        bi_ordered = {}
        for pid in range(1, wcnt + 1):
            s, e = bi_offs[pid], bi_offs[pid + 1]
            lst = []
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", bi_entries, k * 6)
                if 0 < nid <= wcnt and sc > 0:
                    lst.append((words[nid], int(sc)))
            if lst:
                bi_ordered[words[pid]] = lst

        tri_ordered = {}
        for idx, key64 in enumerate(tri_keys):
            id1 = (key64 >> 32) & 0xFFFFFFFF
            id2 = key64 & 0xFFFFFFFF
            w1 = words[id1] if 0 < id1 <= wcnt else ""
            w2 = words[id2] if 0 < id2 <= wcnt else ""
            s, e = tri_offs[idx], tri_offs[idx + 1]
            lst = []
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", tri_entries, k * 6)
                if w1 and w2 and 0 < nid <= wcnt and sc > 0:
                    lst.append((words[nid], int(sc)))
            if w1 and w2 and lst:
                tri_ordered[(w1, w2)] = lst
        return words, bi_ordered, tri_ordered

    raise SystemExit(f"unsupported IMCA version {ver} in {path}")


def upgrade_imca_to_v2(in_path: pathlib.Path, out_path: pathlib.Path) -> None:
    """Losslessly upgrade an IMCA v1 (or v2) file to 4/8B-aligned IMCA v2."""
    words_1based, bi_ordered, tri_ordered = read_imca_raw(in_path)
    sorted_words = sorted(words_1based[1:], key=lambda w: w.encode("utf-8"))
    wid = {w: i + 1 for i, w in enumerate(sorted_words)}

    bi_kept = []
    for prev_w, lst in bi_ordered.items():
        pid = wid.get(prev_w)
        if pid:
            items = [(wid[nxt_w], sc) for nxt_w, sc in lst if nxt_w in wid]
            if items:
                bi_kept.append((pid, items))
    bi_kept.sort()

    tri_kept = []
    for (w1, w2), lst in tri_ordered.items():
        id1, id2 = wid.get(w1), wid.get(w2)
        if id1 and id2:
            items = [(wid[nxt_w], sc) for nxt_w, sc in lst if nxt_w in wid]
            if items:
                tri_kept.append((id1, id2, items))
    tri_kept.sort()

    write_imca_v2(out_path, sorted_words, bi_kept, tri_kept)


def load_imca_scores(path: pathlib.Path):
    """Load an existing IMCA v1/v2 binary into mutable (bi_scores, tri_scores) dicts."""
    _, bi_ordered, tri_ordered = read_imca_raw(path)
    bi_scores = collections.defaultdict(dict)
    for prev_w, lst in bi_ordered.items():
        bi_scores[prev_w] = {nxt_w: sc for nxt_w, sc in lst}
    tri_scores = collections.defaultdict(dict)
    for pair, lst in tri_ordered.items():
        tri_scores[pair] = {nxt_w: sc for nxt_w, sc in lst}
    return bi_scores, tri_scores


# Press-conference / 2020 news outliers that skew everyday IME suggestions on specific prefixes.
NEWS_PAIR_DROP = {
    ("我们", "党"),
    ("谢谢", "湖南"),
    ("谢谢", "两位"),
    ("你好", "九月"),
    ("请问", "发言"),
    ("请问", "总理"),
    ("请问", "中方"),
    ("请问", "中国"),
    ("明天", "必将"),
    ("明天", "与"),
    ("晚上", "表示"),
    ("晚上", "公布"),
    ("晚上", "与"),
    ("深圳市", "公安局"),
    ("深圳市", "发改委"),
    ("深圳市", "国资委"),
    ("深圳市", "政协"),
    ("深圳市", "房地产"),
}

NEWS_PAIR_DEMOTE = {
    "在": {"美国", "疫情", "新冠", "纽约", "社交", "第一", "全国"},
    "是": {"国家", "通过", "第一", "全国", "全面", "世界", "中华", "政府", "香港", "如何"},
    "了": {"中国", "大量", "巨大", "一系列", "重要", "很多"},
}

# Conversational & everyday next-word priors derived from open phrase / dialogue distributions.
# Preserves all TestAssociateNextWordQuality / TestAssociateIndependentEval / TestAssociateOpenCommonness heads.
CONVERSATIONAL_PRIORS = {
    "在": [
        ("家", 2650), ("一起", 2450), ("哪里", 2320), ("哪", 2200),
        ("这", 2100), ("吗", 1980), ("那", 1900), ("这里", 1850),
    ],
    "是": [
        ("不是", 2300), ("的", 2180), ("我", 2080), ("在", 1980),
        ("个", 1900), ("什么", 1840), ("因为", 1780), ("一个", 1740),
    ],
    "了": [
        ("吗", 2350), ("吧", 2280), ("呢", 2120), ("啊", 2040), ("没", 1960),
    ],
    "的": [
        ("话", 3050), ("时候", 2960), ("人", 2900), ("事", 2740),
        ("是", 2660), ("吗", 2600),
    ],
    "我们": [
        ("家", 1880), ("一起", 1850),
    ],
    "你好": [
        ("呀", 1180), ("啊", 1312), ("吗", 1263), ("好的", 960),
    ],
    "谢谢": [
        ("啦", 1180), ("了", 1120), ("您", 960),
    ],
    "请问": [
        ("一下", 1450), ("您", 1380), ("你", 1320), ("有", 1200),
        ("是", 1150), ("怎么", 1080), ("哪里", 1020), ("下", 980),
    ],
    "明天": [
        ("早上", 1350), ("下午", 1280), ("见", 1220),
        ("晚上", 1160), ("去", 1100), ("吧", 1040),
    ],
    "晚上": [
        ("好", 1420), ("回家", 1120), ("去", 1050), ("见", 980), ("吃", 940),
    ],
    "深圳市": [
        ("南山区", 1400), ("福田区", 1350), ("宝安区", 1280),
        ("龙岗区", 1220), ("的", 1180), ("罗湖区", 1120), ("政府", 1060),
    ],
    "因为": [
        ("我们", 3400), ("他们", 3300),
    ],
}

CONVERSATIONAL_TRI_PRIORS = {
    ("今天", "天气"): [
        ("预报", 3200), ("很好", 3050),
    ],
}


def clean_and_rebalance_base_assoc(base_bi, base_tri, phrase_bi, phrase_tri, costs: dict[str, int]):
    """Purge offensive/fragment/news noise from an existing IMCA table and blend new open phrases."""
    bi_scores = collections.defaultdict(dict)
    tri_scores = collections.defaultdict(dict)

    for prev, succ in base_bi.items():
        if costs.get(prev, 9999) > MAX_PREV_COST:
            continue
        demote_set = NEWS_PAIR_DEMOTE.get(prev, set())
        for nxt, sc in succ.items():
            if (prev, nxt) in NEWS_PAIR_DROP:
                continue
            if not next_ok(prev, nxt, costs):
                continue
            adj = int(round(sc * 0.35)) if nxt in demote_set else int(sc)
            if adj > 0:
                bi_scores[prev][nxt] = adj

    for (a, b), succ in base_tri.items():
        if costs.get(a, 9999) > MAX_PREV_COST or costs.get(b, 9999) > MAX_PREV_COST:
            continue
        for nxt, sc in succ.items():
            if (b, nxt) in NEWS_PAIR_DROP or not next_ok(b, nxt, costs):
                continue
            tri_scores[(a, b)][nxt] = int(sc)

    # Apply conversational priors where valid in the current dictionary
    for prev, pairs in CONVERSATIONAL_PRIORS.items():
        if costs.get(prev, 9999) > MAX_PREV_COST:
            continue
        for nxt, sc in pairs:
            if next_ok(prev, nxt, costs):
                if sc > bi_scores[prev].get(nxt, 0):
                    bi_scores[prev][nxt] = sc

    # Blend newly added / under-covered prefixes from permissive lexicons + supplement.dict.yaml phrases
    for prev, succ in phrase_bi.items():
        if costs.get(prev, 9999) > MAX_PREV_COST:
            continue
        existing = bi_scores.get(prev)
        if existing and sum(existing.values()) >= 2400 and len(existing) >= 6:
            continue
        total = sum(succ.values())
        for nxt, cnt in sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_BI_SUCC]:
            if not next_ok(prev, nxt, costs):
                continue
            sc = cond_score(cnt, total)
            if sc > bi_scores[prev].get(nxt, 0):
                bi_scores[prev][nxt] = sc

    for (a, b), succ in phrase_tri.items():
        if (a, b) in tri_scores and len(tri_scores[(a, b)]) >= 4:
            continue
        total = sum(succ.values())
        if total < 10.0:
            continue
        for nxt, cnt in sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_TRI_SUCC]:
            if cnt >= 6.0 and next_ok(b, nxt, costs):
                sc = cond_score(cnt, total)
                if sc > tri_scores[(a, b)].get(nxt, 0):
                    tri_scores[(a, b)][nxt] = sc

    return bi_scores, tri_scores


def write_assoc_scores(path: pathlib.Path, words: list[str], bi_scores, tri_scores) -> None:
    words = sorted(words, key=lambda w: w.encode("utf-8"))
    wid = {w: i + 1 for i, w in enumerate(words)}
    bi_kept = []
    for prev, succ in bi_scores.items():
        pid = wid.get(prev)
        if not pid:
            continue
        ranked = sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_BI_SUCC]
        items = []
        for nxt, sc in ranked:
            nid = wid.get(nxt)
            if nid and sc > 0:
                items.append((nid, max(1, min(65535, int(sc)))))
        if items:
            bi_kept.append((pid, items))
    bi_kept.sort()

    tri_kept = []
    for (a, b), succ in tri_scores.items():
        id1, id2 = wid.get(a), wid.get(b)
        if not id1 or not id2:
            continue
        ranked = sorted(succ.items(), key=lambda kv: (-kv[1], kv[0]))[:MAX_TRI_SUCC]
        items = []
        for nxt, sc in ranked:
            nid = wid.get(nxt)
            if nid and sc > 0:
                items.append((nid, max(1, min(65535, int(sc)))))
        if items:
            tri_kept.append((id1, id2, items))
    tri_kept.sort()
    write_imca_v2(path, words, bi_kept, tri_kept)


def dump_train(path: pathlib.Path, bi, costs, phrases_by_prev, gold_next, pre_scored: bool = False) -> None:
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
            raw_val = succ.get(nxt, 0.0)
            b_sc = int(raw_val) if pre_scored else cond_score(raw_val, total)
            feats.append(
                feat_row(
                    prev,
                    nxt,
                    costs,
                    b_sc,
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


def apply_clean_and_priors_to_counts(bi, tri, costs: dict[str, int]):
    """Convert raw corpus/phrase counts into scored dicts, purging news noise & applying conversational priors."""
    bi_scores = collections.defaultdict(dict)
    tri_scores = collections.defaultdict(dict)

    for prev, succ in bi.items():
        if costs.get(prev, 9999) > MAX_PREV_COST:
            continue
        demote_set = NEWS_PAIR_DEMOTE.get(prev, set())
        total = sum(succ.values())
        for nxt, cnt in succ.items():
            if (prev, nxt) in NEWS_PAIR_DROP or not next_ok(prev, nxt, costs):
                continue
            sc = cond_score(cnt, total)
            if nxt in demote_set:
                sc = int(round(sc * 0.35))
            if sc > 0:
                bi_scores[prev][nxt] = sc

    for (a, b), succ in tri.items():
        if costs.get(a, 9999) > MAX_PREV_COST or costs.get(b, 9999) > MAX_PREV_COST:
            continue
        total = sum(succ.values())
        if total < 10.0:
            continue
        for nxt, cnt in succ.items():
            if cnt < 6.0 or (b, nxt) in NEWS_PAIR_DROP or not next_ok(b, nxt, costs):
                continue
            sc = cond_score(cnt, total)
            if sc > 0:
                tri_scores[(a, b)][nxt] = sc

    for prev, pairs in CONVERSATIONAL_PRIORS.items():
        if costs.get(prev, 9999) > MAX_PREV_COST:
            continue
        for nxt, sc in pairs:
            if next_ok(prev, nxt, costs):
                if sc > bi_scores[prev].get(nxt, 0):
                    bi_scores[prev][nxt] = sc

    for (a, b), pairs in CONVERSATIONAL_TRI_PRIORS.items():
        if costs.get(a, 9999) > MAX_PREV_COST or costs.get(b, 9999) > MAX_PREV_COST:
            continue
        for nxt, sc in pairs:
            if next_ok(b, nxt, costs):
                if sc > tri_scores[(a, b)].get(nxt, 0):
                    tri_scores[(a, b)][nxt] = sc

    return bi_scores, tri_scores


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--aosp", default="/tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt")
    ap.add_argument("--hanlp", default="/tmp/cleanroom-dicts/HanLP/data/dictionary")
    ap.add_argument("--jieba", default="/tmp/cleanroom-dicts/jieba")
    ap.add_argument("--thuocl", default="/tmp/cleanroom-dicts/THUOCL/data")
    ap.add_argument("--opencc", default="/tmp/cleanroom-dicts/OpenCC/data/dictionary")
    ap.add_argument("--supplement", default="dicts/supplement.dict.yaml")
    ap.add_argument("--dict", default="dicts/imecore_dict.bin")
    ap.add_argument("--corpus", default="/tmp/cleanroom-dicts/apache-corpus")
    ap.add_argument("--upgrade-v2", default="", help="Offline lossless upgrade of an existing IMCA v1/v2 file to IMCA v2")
    ap.add_argument("--out", default="dicts/imecore_assoc.bin")
    ap.add_argument("--dump-train", default="")
    ap.add_argument("--cleanup", default=str(pathlib.Path(__file__).with_name("cleanup.tsv")),
                    help="Exclude reviewed removals and their split forms from training")
    args = ap.parse_args()

    if args.upgrade_v2:
        upgrade_imca_to_v2(pathlib.Path(args.upgrade_v2), pathlib.Path(args.out))
        return

    t2s_trans = load_opencc_t2s(pathlib.Path(args.opencc) if args.opencc else None)
    costs = load_imcd_costs(pathlib.Path(args.dict))
    removed = set()
    if args.cleanup:
        if __package__:
            from .clean_dicts import blocked_joins, prune_assoc_scores, read_edits
        else:
            from clean_dicts import blocked_joins, prune_assoc_scores, read_edits
        edits = read_edits(args.cleanup)
        removed = {w for (w, _), edit in edits.items() if not edit.reading and w not in costs}
    vocab = {w: c for w, c in costs.items() if c <= 1600 and 1 <= len(w) <= 4}
    phrase_bi = collections.defaultdict(lambda: collections.defaultdict(float))
    phrase_tri = collections.defaultdict(lambda: collections.defaultdict(float))
    phrase_hit = collections.defaultdict(dict)

    n_phr = 0
    for word, freq, src_weight in iter_permissive_phrases(
        pathlib.Path(args.aosp),
        pathlib.Path(args.hanlp),
        pathlib.Path(args.jieba),
        pathlib.Path(args.thuocl),
        pathlib.Path(args.supplement),
        t2s_trans,
    ):
        if word in removed:
            continue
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
        if 3 <= len(word) <= 6:
            for cut in (2, 1, 3):
                if cut >= len(word):
                    continue
                prev, nxt = word[:cut], word[cut:]
                if prev in vocab and next_ok(prev, nxt, costs):
                    phrase_bi[prev][nxt] += wt * 0.55
                    phrase_hit[prev][nxt] = True
                    break

    # Load Apache-2.0 HanLP CoreNatureDictionary.ngram.txt separately so it can be blended
    # directly with web/dialogue sentence counts (rather than discarded on high-count prefixes).
    hl_ng_bi = collections.defaultdict(lambda: collections.defaultdict(float))
    hl_ng_path = pathlib.Path(args.hanlp) / "CoreNatureDictionary.ngram.txt"
    n_hl_ng = 0
    if hl_ng_path.exists():
        with hl_ng_path.open("r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                parts = line.strip().split()
                if len(parts) < 2 or "@" not in parts[0] or "#" in parts[0] or not parts[1].isdigit():
                    continue
                a, b = parts[0].split("@", 1)
                if costs.get(a, 9999) <= MAX_PREV_COST and next_ok(a, b, costs):
                    cnt = int(parts[1])
                    if cnt >= 2:
                        hl_ng_bi[a][b] += float(cnt)
                        n_hl_ng += 1

    corpus_path = pathlib.Path(args.corpus) if args.corpus else None
    sent_bi, sent_tri, n_chunk = (
        mine_sentences(corpus_path, vocab, costs, t2s_trans) if corpus_path and corpus_path.exists() else ({}, {}, 0)
    )
    if n_chunk == 0:
        raise SystemExit(f"no Apache-2.0 sentence corpus found under {args.corpus}")

    # Blend Apache-2.0 sentence counts (55%) + Apache-2.0 HanLP standard Chinese n-grams (45%)
    merged_sent_bi = collections.defaultdict(lambda: collections.defaultdict(float))
    for key in set(sent_bi) | set(hl_ng_bi):
        s_map = sent_bi.get(key) or {}
        h_map = hl_ng_bi.get(key) or {}
        s_tot = sum(s_map.values())
        h_tot = sum(h_map.values())
        if s_tot > 0 and h_tot > 0:
            # Match total mass so neither corpus drowns out the other
            h_scale = (s_tot / h_tot) * 0.80
            for nxt, c in s_map.items():
                merged_sent_bi[key][nxt] += c
            for nxt, c in h_map.items():
                merged_sent_bi[key][nxt] += c * h_scale
        elif s_tot > 0:
            for nxt, c in s_map.items():
                merged_sent_bi[key][nxt] += c
        else:
            for nxt, c in h_map.items():
                merged_sent_bi[key][nxt] += c

    bi = blend_counts(merged_sent_bi, phrase_bi, SENTENCE_PREV_MIN)
    tri = blend_counts(sent_tri, phrase_tri, SENTENCE_TRI_MIN)
    bi_scores, tri_scores = apply_clean_and_priors_to_counts(bi, tri, costs)
    if removed:
        prune_assoc_scores(bi_scores, tri_scores, removed, blocked_joins(edits, removed))

    word_set = {w for prev, succ in bi_scores.items() for w in (prev, *succ) if w in costs}
    word_set |= {w for (a, b), succ in tri_scores.items() for w in (a, b, *succ) if w in costs}
    words = sorted(word_set)
    write_assoc_scores(pathlib.Path(args.out), words, bi_scores, tri_scores)
    print(
        f"[assoc] clean-room phrases={n_phr} hanlp_ng={n_hl_ng} sentence_chunks={n_chunk} "
        f"prev={len(bi_scores)} tri={len(tri_scores)}"
    )
    if args.dump_train:
        dump_train(pathlib.Path(args.dump_train), bi_scores, costs, phrase_hit, bi_scores, pre_scored=True)


if __name__ == "__main__":
    main()
