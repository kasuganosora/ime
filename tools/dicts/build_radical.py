#!/usr/bin/env python3
"""
build_radical.py — Compile dicts/imecore_radical.bin (IMCR v1 zero-copy mmap radical, stroke & tone table).

All upstream sources are 100% open-source and GPL-3.0 compatible:
  - mirtlecn/rime-radical-pinyin (GPL-3.0): src/dict/radical.yaml
  - kfcd/chaizi (CC-BY-3.0): chaizi-jt.txt, chaizi-ft.txt
  - yi-bai/ids (MIT): ids_lv1.txt, ids_lv0.txt
  - YQ-YSY/stroke-seq_MB (GPL-3.0+): 单字码表/单字_笔顺码_20988个.txt (GB13000.1 standard stroke orders)
  - rime/rime-stroke (LGPL-3.0): stroke.dict.yaml (CJK Ext-A..J stroke orders & variants)
  - mozillazg/pinyin-data (MIT): kMandarin.txt, kTGHZ2013.txt, kMandarin_8105.txt, zdic.txt, pinyin.txt
  - iDvel/rime-ice (GPL-3.0): cn_dicts/8105.dict.yaml, cn_dicts/41448.dict.yaml
"""
from __future__ import annotations

import argparse
import itertools
import struct
import time
import unicodedata
from collections import defaultdict
from pathlib import Path

IMCR_MAGIC = b"IMCR"
IMCR_VERSION = 1
IMCR_HEADER_SIZE = 256
IMCR_SECTION_COUNT = 12
ALIGN_BYTES = 64

RAW_STROKE_GLYPHS = set(
    "一丨丿丶乛乚亅㇀㇏乀𠃌𠃍𠃊㇉𠃋㇇㇁㇂㇃㇄㇅㇆㇈㇊㇋㇌㇍㇎㇐㇑㇒㇓㇔㇕㇖㇗㇘㇙㇚㇛㇜㇝㇞㇟㇠㇡㇢㇣"
)

# Radical tags (1..32) synchronize with core/vmode.go colloquial radical alias definitions.
RADICAL_SPECS: dict[int, tuple[str, list[str], list[str], int]] = {
    1:  ("氵", ["sanshui", "sandianshui"], ["shui", "dian"], 80),
    2:  ("扌", ["tishou", "tishoupang"], ["shou", "cai"], 220),
    3:  ("亻", ["danren", "danrenpang"], ["ren"], 60),
    4:  ("艹", ["caotou", "caozitou"], ["cao"], 40),
    5:  ("忄", ["shuxin", "shuxinpang"], ["xin"], 60),
    6:  ("辶", ["zhichuo", "zouzhi"], ["zou", "zhi", "chuo"], 0),
    7:  ("阝", ["erdao", "shuanger"], ["er", "fu", "yi"], 0),
    8:  ("犭", ["fanquan", "quanpang"], ["quan", "gou"], 40),
    9:  ("宀", ["baogai", "baogaitou"], ["bao", "mi"], 0),
    10: ("纟", ["jiaosi", "jiaosipang"], ["si", "mi"], 40),
    11: ("钅", ["jinzi", "jinzipang"], ["jin"], 40),
    12: ("讠", ["yanzi", "yanzipang"], ["yan"], 40),
    13: ("饣", ["shizi", "shizipang"], ["shi"], 40),
    14: ("礻", ["shizi", "shizipang"], ["shi"], 20),
    15: ("衤", ["yizi", "yizipang"], ["yi"], 40),
    16: ("⺮", ["zhutou", "zhuzitou"], ["zhu"], 20),
    17: ("疒", ["bingzi", "bingzitou"], ["bing", "ne"], 0),
    18: ("灬", ["sidian", "sidianhuo"], ["huo", "biao"], 60),
    19: ("刂", ["lidao", "lidaopang"], ["dao"], 40),
    20: ("冫", ["liangdian", "liangdianshui"], ["bing", "dian", "shui"], 160),
    21: ("攵", ["fanwen", "fanwenpang"], ["wen", "pu"], 0),
    22: ("冖", ["tubao", "pingbao"], ["mi", "bao"], 0),
    23: ("囗", ["fangkuang", "guozikuang"], ["wei", "kou", "guo"], 40),
    24: ("冂", ["tongkuang", "tongzikuang"], ["tong", "jiong"], 0),
    25: ("匚", ["sankuang"], ["kuang", "fang"], 0),
    26: ("彳", ["shuangren", "shuangrenpang"], ["chi", "ren"], 60),
    27: ("爫", ["zhaozitou"], ["zhao", "zhua"], 0),
    28: ("罒", ["sizitou"], ["si", "wang"], 0),
    29: ("𤣩", ["xiewang", "wangzipang"], ["wang", "yu"], 20),
    30: ("𧾷", ["zuzi", "zuzipang"], ["zu"], 20),
    31: ("⺼", ["rouzi", "yuezipang"], ["yue", "rou"], 0),
    32: ("卩", ["daner", "danerpang"], ["er", "jie"], 0),
}

GLYPH_TO_RADTAG: dict[str, int] = {
    primary_glyph: tag for tag, (primary_glyph, _, _, _) in RADICAL_SPECS.items()
}
GLYPH_TO_RADTAG.update({
    "龵": 2,
    "⻀": 4, "艸": 4, "屮": 4,
    "⻌": 6, "⻍": 6, "辵": 6,
    "⻖": 7, "⻏": 7,
    "糹": 10, "糸": 10,
    "釒": 11,
    "訁": 12,
    "飠": 13,
    "𥫗": 16,
    "夂": 21, "夊": 21,
    "⺆": 24,
    "匸": 25,
})

SPECIAL_COMP_READINGS: dict[str, list[str]] = {
    "一": ["heng", "yi"],
    "丨": ["shu"],
    "丿": ["pie"],
    "丶": ["dian", "na"],
    "㇏": ["na"],
    "乀": ["na"],
    "乁": ["na"],
    "㇀": ["ti", "heng"],
    "乚": ["gou", "zhe"],
    "𠄌": ["gou", "shu"],
    "亅": ["gou", "shu"],
    "𠃌": ["zhe", "gou"],
    "㇉": ["zhe", "gou"],
    "𠃊": ["zhe"],
    "𠃍": ["zhe"],
    "乛": ["zhe"],
    "𠃋": ["zhe"],
    "㇇": ["zhe"],
    "㇁": ["zhe", "gou"],
    "㇂": ["gou", "zhe"],
    "𠂉": ["ren", "pie"],
    "⺌": ["xiao"],
    "卜": ["bu", "bo"],
    "⺊": ["bu", "bo"],
    "厶": ["si"],
    "爿": ["pan", "pian", "qiang"],
    "丬": ["jiang", "qiang"],
    "乂": ["yi"],
    "亠": ["tou", "wen"],
    "𫶧": ["chuan"],
    "龶": ["feng"],
    "𠂊": ["dao"],
    "⺈": ["dao"],
    "𫜹": ["shan", "ji"],
    "彐": ["shan", "ji"],
    "彑": ["ji", "shan"],
    "廾": ["gong", "nong"],
    "⺄": ["yi"],
    "疋": ["pi", "ding"],
    "长": ["chang", "zhang"],
    "凵": ["kan", "xiong"],
    "𡗗": ["chun"],
    "龴": ["si"],
    "": ["yi"],
    "廴": ["jian", "yin"],
    "龷": ["gong", "cao"],
    "癶": ["deng"],
    "彡": ["shan", "san"],
    "曰": ["yue", "ri"],
    "重": ["zhong", "chong"],
    "龰": ["zhi", "zu"],
    "⺮": ["zhu"],
    "𥫗": ["zhu"],
    "龵": ["shou"],
    "𤣩": ["wang", "yu"],
    "𧾷": ["zu"],
    "⺼": ["yue", "rou"],
    "⺆": ["tong", "jiong"],
    "⻌": ["zou", "zhi", "chuo"],
    "⻍": ["zou", "zhi", "chuo"],
    "⻖": ["er", "fu"],
    "⻏": ["er", "yi"],
    "⻀": ["cao"],
    "⺀": ["bing", "dian"],
    "〢": ["shu", "er"],
}
for _tag, (_g, _, _syls, _) in RADICAL_SPECS.items():
    SPECIAL_COMP_READINGS.setdefault(_g, _syls)
for _g, _tag in GLYPH_TO_RADTAG.items():
    SPECIAL_COMP_READINGS.setdefault(_g, RADICAL_SPECS[_tag][2])


def fnv64a_bytes(b: bytes) -> int:
    h = 14695981039346656037
    for x in b:
        h ^= x
        h = (h * 1099511628211) & 0xFFFFFFFFFFFFFFFF
    return h


def fnv64a_u16_tuple(ids: tuple[int, ...] | list[int]) -> int:
    h = 14695981039346656037
    for sid in ids:
        h ^= sid & 0xFF
        h = (h * 1099511628211) & 0xFFFFFFFFFFFFFFFF
        h ^= (sid >> 8) & 0xFF
        h = (h * 1099511628211) & 0xFFFFFFFFFFFFFFFF
    return h


def imcr_header_checksum(hdr: bytes) -> int:
    assert len(hdr) == IMCR_HEADER_SIZE
    return fnv64a_bytes(hdr[:48] + hdr[64:IMCR_HEADER_SIZE])


def strip_tone(py: str) -> str:
    nfd = unicodedata.normalize("NFD", py)
    out = []
    for c in nfd:
        if unicodedata.category(c) == "Mn":
            if ord(c) == 0x0308 and out and out[-1] == "u":
                out[-1] = "v"
            continue
        out.append(c)
    return "".join(out).replace("ü", "v")


def has_tone_mark(py: str) -> bool:
    return any(ord(c) > 127 and c != "ü" for c in py)


def read_imcd_v2_single_chars(path: Path):
    data = path.read_bytes()
    magic = data[:4]
    ver = struct.unpack_from("<I", data, 4)[0]
    if magic != b"IMCD" or ver != 2:
        raise ValueError(f"expected IMCD v2 at {path}, got {magic!r} v{ver}")
    syl_cnt, entry_cnt, uniq_word_cnt, _, _ = struct.unpack_from("<5I", data, 24)
    secs = [struct.unpack_from("<QII", data, 64 + i * 16) for i in range(16)]

    sb_off, sb_len, _ = secs[0]
    sb = data[sb_off : sb_off + sb_len]
    syl_table = []
    p = 0
    for _ in range(syl_cnt):
        slen = sb[p]
        p += 1
        syl_table.append(sb[p : p + slen].decode("ascii"))
        p += slen

    wb_off, wb_len, _ = secs[1]
    wb = data[wb_off : wb_off + wb_len]

    eb_off, _, _ = secs[3]
    char_best_cost: dict[str, int] = {}
    char_syls: dict[str, list[tuple[int, str]]] = defaultdict(list)

    for idx in range(entry_cnt):
        w0, w1, w2 = struct.unpack_from("<3I", data, eb_off + idx * 12)
        word_off = w0 & 0x07FFFFFF
        syl_len = (w0 >> 27) + 1
        syl_id = w1 & 0x00FFFFFF
        word_len = w1 >> 24
        raw_cost = w2 >> 20
        if syl_len == 1 and word_len <= 4:
            w = wb[word_off : word_off + word_len].decode("utf-8", errors="ignore")
            if len(w) == 1:
                sy = syl_table[syl_id]
                char_syls[w].append((raw_cost, sy))
                if w not in char_best_cost or raw_cost < char_best_cost[w]:
                    char_best_cost[w] = raw_cost

    for ch in char_syls:
        char_syls[ch].sort()
    return entry_cnt, uniq_word_cnt, char_best_cost, char_syls


def parse_rime_char_dict(path: Path):
    chars: dict[str, list[tuple[int, str]]] = defaultdict(list)
    in_body = False
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not in_body:
            if line == "...":
                in_body = True
            continue
        if not line or line.startswith("#"):
            continue
        parts = line.split("\t")
        ch = parts[0].strip()
        if len(ch) != 1:
            continue
        py = parts[1].strip() if len(parts) > 1 else ""
        wt = int(parts[2]) if len(parts) > 2 and parts[2].isdigit() else 1
        chars[ch].append((wt, py))
    return chars


def parse_tab_splits(path: Path):
    splits: dict[str, list[list[str]]] = defaultdict(list)
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split("\t")
        if len(parts) < 2:
            continue
        ch = parts[0].strip()
        if len(ch) == 1:
            for u in parts[1:]:
                comps = u.strip().split()
                if comps:
                    splits[ch].append(comps)
    return splits


def parse_yibai_ids(path: Path):
    idc = set("⿰⿱⿲⿳⿴⿵⿶⿷⿸⿹⿺⿻⿼⿽⿾⿿")
    ids_map: dict[str, list[list[str]]] = defaultdict(list)
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        cols = line.split("\t")
        ch = cols[0].strip()
        if len(ch) != 1:
            continue
        for col in cols[1:]:
            for item in col.split(";"):
                seq = item.split("(")[0].strip()
                if not seq or seq == ch or "{" in seq or "#" in seq:
                    continue
                comps = [c for c in seq if c not in idc and not c.isspace()]
                if len(comps) >= 2:
                    ids_map[ch].append(comps)
    return ids_map


def parse_rime_stroke(path: Path):
    strokes: dict[str, list[str]] = defaultdict(list)
    in_body = False
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not in_body:
            if line == "...":
                in_body = True
            continue
        if not line or line.startswith("#"):
            continue
        parts = line.split("\t")
        if len(parts) < 2:
            continue
        ch, code = parts[0].strip(), parts[1].strip()
        if len(ch) == 1 and code and all(c in "hspnz" for c in code):
            if code not in strokes[ch]:
                strokes[ch].append(code)
    return strokes


def parse_gb13000_strokes(path: Path):
    trans = str.maketrans("12345", "hspnz")
    out: dict[str, str] = {}
    for raw in path.read_text(encoding="utf-8").splitlines():
        parts = raw.strip().split("\t")
        if len(parts) >= 2 and len(parts[0]) == 1 and all(c in "12345" for c in parts[1]):
            out[parts[0]] = parts[1].translate(trans)
    return out


def parse_pinyin_data_file(path: Path):
    out: dict[str, list[str]] = {}
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.split("#")[0].strip()
        if not line or ":" not in line:
            continue
        cp_str, pys_str = line.split(":", 1)
        cp_str = cp_str.strip()
        if not cp_str.startswith("U+"):
            continue
        ch = chr(int(cp_str[2:], 16))
        pys = [p.strip() for p in pys_str.split(",") if p.strip()]
        if pys:
            out[ch] = pys
    return out


def encode_v2_hash_csr(postings_by_h64: dict[int, list[int]]) -> tuple[bytes, int]:
    """Encode map[h64 -> list[uint32]] into core/dict.go v2HashCSR binary format."""
    by_h32: dict[int, list[int]] = defaultdict(list)
    for h64, vals in postings_by_h64.items():
        h32 = (h64 >> 32) & 0xFFFFFFFF
        bucket_vals = by_h32[h32]
        for v in vals:
            bucket_vals.append(v)

    sorted_h32 = sorted(by_h32.keys())
    k_cnt = len(sorted_h32)
    dir_arr = [0] * 65537
    spans = [0] * k_cnt
    hash_lo = [0] * k_cnt
    values: list[int] = []

    cur_bucket = 0
    for idx, h32 in enumerate(sorted_h32):
        b = h32 >> 16
        while cur_bucket <= b:
            dir_arr[cur_bucket] = idx
            cur_bucket += 1
        hash_lo[idx] = h32 & 0xFFFF

        # Deduplicate while preserving cost-sorted insertion order
        seen = set()
        uniq = []
        for v in by_h32[h32]:
            if v not in seen:
                seen.add(v)
                uniq.append(v)

        if len(uniq) == 1 and uniq[0] < 0x80000000:
            spans[idx] = 0x80000000 | uniq[0]
        else:
            start = len(values)
            if start >= (1 << 22):
                raise ValueError(f"v2HashCSR values start {start} exceeds 22-bit span offset")
            cnt = len(uniq)
            if cnt < 512:
                spans[idx] = start | (cnt << 22)
                values.extend(uniq)
            else:
                spans[idx] = start  # cnt == 0 escape encoding
                values.append(cnt)
                values.extend(uniq)

    while cur_bucket <= 65536:
        dir_arr[cur_bucket] = k_cnt
        cur_bucket += 1

    buf = bytearray()
    buf.extend(struct.pack("<65537I", *dir_arr))
    if k_cnt > 0:
        buf.extend(struct.pack(f"<{k_cnt}I", *spans))
    if values:
        buf.extend(struct.pack(f"<{len(values)}I", *values))
    if k_cnt > 0:
        buf.extend(struct.pack(f"<{k_cnt}H", *hash_lo))
    return bytes(buf), k_cnt


def build_imcr(args: argparse.Namespace) -> None:
    t0 = time.time()
    dict_path = Path(args.dict)
    rime_ice_dir = Path(args.rime_ice)
    rad_dir = Path(args.radical_pinyin)
    chaizi_dir = Path(args.chaizi)
    yibai_dir = Path(args.yibai_ids)
    gb_stroke_path = Path(args.gb_strokes)
    rime_stroke_path = Path(args.rime_stroke)
    pinyin_data_dir = Path(args.pinyin_data)
    out_path = Path(args.out)

    _, _, imcd_costs, imcd_syls = read_imcd_v2_single_chars(dict_path)
    c8105 = parse_rime_char_dict(rime_ice_dir / "8105.dict.yaml")
    c41448 = parse_rime_char_dict(rime_ice_dir / "41448.dict.yaml")
    set_8105 = set(c8105.keys())
    set_41448 = set(c41448.keys())
    all_target_chars = sorted(
        set_8105 | set_41448 | set(imcd_costs.keys()),
        key=lambda c: (imcd_costs.get(c, 2200), ord(c)),
    )

    rad_src = parse_tab_splits(rad_dir / "src/dict/radical.yaml")
    chaizi_jt = parse_tab_splits(chaizi_dir / "chaizi-jt.txt")
    chaizi_ft = parse_tab_splits(chaizi_dir / "chaizi-ft.txt")
    yibai_lv1 = parse_yibai_ids(yibai_dir / "ids_lv1.txt")
    yibai_lv0 = parse_yibai_ids(yibai_dir / "ids_lv0.txt")
    gb_strokes = parse_gb13000_strokes(gb_stroke_path)
    rime_strokes = parse_rime_stroke(rime_stroke_path)

    km8105 = parse_pinyin_data_file(pinyin_data_dir / "kMandarin_8105.txt")
    ktghz = parse_pinyin_data_file(pinyin_data_dir / "kTGHZ2013.txt")
    kmand = parse_pinyin_data_file(pinyin_data_dir / "kMandarin.txt")
    zdic = parse_pinyin_data_file(pinyin_data_dir / "zdic.txt")
    pyall = parse_pinyin_data_file(pinyin_data_dir / "pinyin.txt")

    # Build canonical syllable vocabulary (excluding 1-letter non-vowel interjections m/n)
    syl_set: set[str] = set()
    for lst in imcd_syls.values():
        for _, sy in lst:
            syl_set.add(sy)
    for src_d in (c8105, c41448):
        for lst in src_d.values():
            for _, sy in lst:
                if sy:
                    syl_set.add(sy.replace("ü", "v"))
    for lst in SPECIAL_COMP_READINGS.values():
        syl_set.update(lst)

    comp_readings: dict[str, list[str]] = {}
    all_known_glyphs = (
        set(imcd_syls) | set(c8105) | set(c41448) | set(kmand) | set(zdic) | set(SPECIAL_COMP_READINGS)
    )
    for ch in all_known_glyphs:
        if ch in SPECIAL_COMP_READINGS:
            comp_readings[ch] = list(dict.fromkeys(SPECIAL_COMP_READINGS[ch]))[:3]
            continue
        rs: list[str] = []
        for _, sy in imcd_syls.get(ch, []):
            if sy not in rs and len(rs) < 3:
                rs.append(sy)
        if not rs:
            for src in (kmand, ktghz, km8105, zdic, pyall):
                for p in src.get(ch, []):
                    st = strip_tone(p)
                    if st and st.isalpha() and st not in rs:
                        rs.append(st)
                        syl_set.add(st)
                        if len(rs) >= 3:
                            break
                if rs:
                    break
        if rs:
            comp_readings[ch] = rs

    syl_list = sorted(s for s in syl_set if (len(s) >= 2 or s in ("a", "e", "o")) and s.isascii() and s.isalpha())
    syl_valid = set(syl_list)
    for ch in list(comp_readings.keys()):
        rs = [s for s in comp_readings[ch] if s in syl_valid][:3]
        if rs:
            comp_readings[ch] = rs
        else:
            del comp_readings[ch]
    syl_to_id = {s: i for i, s in enumerate(syl_list)}

    raw_ids_lookup: dict[str, list[str]] = {}
    for src in (rad_src, yibai_lv1, yibai_lv0, chaizi_jt, chaizi_ft):
        for ch, sps in src.items():
            if ch not in raw_ids_lookup and sps:
                raw_ids_lookup[ch] = sps[0]

    def flatten_unpronounceable(comps: list[str], depth: int = 0) -> list[str] | None:
        out: list[str] = []
        for c in comps:
            if c in comp_readings:
                out.append(c)
            elif depth < 4 and c in raw_ids_lookup:
                sub = flatten_unpronounceable(raw_ids_lookup[c], depth + 1)
                if sub is None:
                    return None
                out.extend(sub)
            else:
                return None
        return out

    # 1-level sub-component expansion for genuine 8105 intermediate compounds (e.g. 斌 -> 文 武)
    sub_expand: dict[str, list[str]] = {}
    for ch in all_target_chars:
        if imcd_costs.get(ch, 2100) <= 1050 or ch in GLYPH_TO_RADTAG:
            continue
        for src in (rad_src, chaizi_jt, yibai_lv1):
            for sp in src.get(ch, []):
                if len(sp) == 2 and all(
                    c in comp_readings
                    and c not in RAW_STROKE_GLYPHS
                    and c in set_8105
                    and imcd_costs.get(c, 2100) <= 1450
                    for c in sp
                ):
                    sub_expand[ch] = sp
                    break
            if ch in sub_expand:
                break

    char_records = []
    all_decomps: list[tuple[int, tuple[str, ...], int]] = []
    comp_glyph_set: set[str] = set()
    stroke_entries: list[tuple[str, bool, int, int]] = []

    for ch in all_target_chars:
        cidx = len(char_records)
        raw_cost = min(imcd_costs.get(ch, 2100), 65535)
        in_8105 = ch in set_8105

        learn_syl = ""
        for _, sy in imcd_syls.get(ch, []):
            if sy in syl_to_id:
                learn_syl = sy
                break
        if not learn_syl:
            for src_d in (c8105, c41448):
                for _, sy in src_d.get(ch, []):
                    sy_norm = sy.replace("ü", "v")
                    if sy_norm in syl_to_id:
                        learn_syl = sy_norm
                        break
                if learn_syl:
                    break
        if not learn_syl:
            learn_syl = comp_readings.get(ch, ["a"])[0]

        pool: list[str] = []
        for src in (kmand, ktghz, km8105, zdic, pyall):
            for p in src.get(ch, []):
                if p not in pool:
                    pool.append(p)
        toned_pool = [p for p in pool if has_tone_mark(p)]
        if ch in kmand and kmand[ch] and strip_tone(kmand[ch][0]) == learn_syl:
            primary_tone = kmand[ch][0]
        else:
            primary_tone = ""
            for p in (toned_pool or pool):
                st = strip_tone(p)
                if st == learn_syl or {st, learn_syl} <= {"lue", "lve"} or {st, learn_syl} <= {"nue", "nve"}:
                    primary_tone = p
                    break
            if not primary_tone:
                primary_tone = toned_pool[0] if toned_pool else (pool[0] if pool else learn_syl)

        # Include major polyphone reading for well-known 8105 polyphones when weights are close
        imcd_char_syls = imcd_syls.get(ch, [])
        if in_8105 and len(imcd_char_syls) >= 2:
            c0, s0 = imcd_char_syls[0]
            c1, s1 = imcd_char_syls[1]
            if s1 != s0 and {s0, s1} != {"lue", "lve"} and {s0, s1} != {"nue", "nve"} and (c1 - c0) <= 220:
                second_tone = ""
                for p in toned_pool:
                    if strip_tone(p) == s1 and p != primary_tone:
                        second_tone = p
                        break
                if second_tone:
                    cand_disp = f"{primary_tone}/{second_tone}"
                    if len(cand_disp.encode("utf-8")) <= 32:
                        primary_tone = cand_disp

        p_stroke = gb_strokes.get(ch, "")
        r_list = rime_strokes.get(ch, [])
        if not p_stroke and r_list:
            p_stroke = r_list[0]

        yb = yibai_lv1.get(ch)
        is_simplex_or_smod = (not yb) or any(any(c in RAW_STROKE_GLYPHS for c in sp) for sp in yb)
        is_stroke_target = in_8105 and is_simplex_or_smod and (1050 <= raw_cost <= 1700)

        if p_stroke:
            eff = raw_cost + (0 if in_8105 else 600) - (740 if (len(p_stroke) >= 3 and is_stroke_target) else 0)
            stroke_entries.append((p_stroke, False, eff, cidx))
            for rv in r_list:
                if rv != p_stroke:
                    stroke_entries.append((rv, True, eff + 350, cidx))

        seen_splits: dict[tuple[str, ...], int] = {}

        def add_split(sp: list[str], base_pen: int) -> None:
            flat = flatten_unpronounceable(sp)
            if not flat or len(flat) < 2 or len(flat) > 12:
                return
            pen = base_pen
            if all(c in RAW_STROKE_GLYPHS for c in flat):
                pen += 240
            elif any(c in RAW_STROKE_GLYPHS for c in flat):
                pen += 60
            t = tuple(flat)
            if t not in seen_splits or pen < seen_splits[t]:
                seen_splits[t] = pen

        yb_chars = {c for ysp in yibai_lv1.get(ch, []) for c in ysp}

        def has_fake_full_radical(sp: list[str]) -> bool:
            for side_g, full_g in [("扌", "手"), ("龵", "手"), ("氵", "水"), ("亻", "人"), ("忄", "心"), ("灬", "火")]:
                if full_g in sp and side_g in yb_chars and full_g not in yb_chars:
                    return True
            return False

        for sp in yibai_lv1.get(ch, []):
            add_split(sp, 0)
        for sp in rad_src.get(ch, []):
            if not has_fake_full_radical(sp):
                add_split(sp, 0)
        for sp in chaizi_jt.get(ch, []):
            if not has_fake_full_radical(sp):
                add_split(sp, 20)
        if not seen_splits:
            for sp in yibai_lv0.get(ch, []) + chaizi_ft.get(ch, []):
                add_split(sp, 30)

        base_items = list(seen_splits.items())
        for sp_t, pen in base_items:
            sp = list(sp_t)
            if len(sp) == 2:
                if sp[0] in sub_expand and len(sub_expand[sp[0]]) + 1 <= 6:
                    add_split(list(sub_expand[sp[0]]) + [sp[1]], pen + 60)
                if sp[1] in sub_expand and 1 + len(sub_expand[sp[1]]) <= 6:
                    add_split([sp[0]] + list(sub_expand[sp[1]]), pen + 60)
                if sp[0] in sub_expand and sp[1] in sub_expand and len(sub_expand[sp[0]]) + len(sub_expand[sp[1]]) <= 6:
                    add_split(list(sub_expand[sp[0]]) + list(sub_expand[sp[1]]), pen + 90)
            if (
                len(sp) == 3
                and (sp[0] == sp[2] or {sp[0], sp[2]} == {"龵", "手"})
                and sp[0] != sp[1]
                and sp[0] not in RAW_STROKE_GLYPHS
            ):
                canon_a = "手" if sp[0] == "龵" else sp[0]
                add_split([canon_a, sp[1]], pen)

        for sp_t, pen in seen_splits.items():
            comp_glyph_set.update(sp_t)
            all_decomps.append((cidx, sp_t, min(pen, 2550)))

        char_records.append({
            "ch": ch,
            "cost": raw_cost,
            "learn_syl_id": syl_to_id[learn_syl],
            "tone": primary_tone,
            "stroke": p_stroke,
            "in_8105": in_8105,
            "stroke_target": is_stroke_target,
        })

    # Sort decompositions by (char rawCost ascending, base penalty ascending, charIdx ascending)
    all_decomps.sort(key=lambda item: (char_records[item[0]]["cost"] + item[2], item[0]))

    # Section [0] SylTable
    sec0_syl = bytearray()
    for s in syl_list:
        b = s.encode("ascii")
        sec0_syl.append(len(b))
        sec0_syl.extend(b)

    # Section [1] CompTable (12B * compCount)
    comp_list = sorted(comp_glyph_set, key=ord)
    comp_to_id = {g: i for i, g in enumerate(comp_list)}
    sec1_comp = bytearray()
    for g in comp_list:
        rs = comp_readings[g]
        s0 = syl_to_id[rs[0]]
        s1 = syl_to_id[rs[1]] if len(rs) > 1 else 0xFFFF
        s2 = syl_to_id[rs[2]] if len(rs) > 2 else 0xFFFF
        rtag = GLYPH_TO_RADTAG.get(g, 0)
        g_stroke = gb_strokes.get(g, rime_strokes.get(g, [""])[0])
        slen = min(len(g_stroke), 63)
        is_raw = 1 if (g in RAW_STROKE_GLYPHS or len(g_stroke) == 1) else 0
        cflags = is_raw | (slen << 1)
        sec1_comp.extend(struct.pack("<IHHHBB", ord(g), s0, s1, s2, rtag, cflags))

    # Section [3] ToneBlob
    unique_tones = sorted({r["tone"] for r in char_records}, key=lambda x: (-len(x), x))
    tone_blob = bytearray()
    tone_offsets: dict[str, tuple[int, int]] = {}
    for t in unique_tones:
        tb = t.encode("utf-8")
        pos = tone_blob.find(tb)
        if pos >= 0:
            tone_offsets[t] = (pos, len(tb))
        else:
            tone_offsets[t] = (len(tone_blob), len(tb))
            tone_blob.extend(tb)

    # Section [4] StrokeBlob (substring-deduplicated)
    all_stroke_strs = {s for s, _, _, _ in stroke_entries if s} | {r["stroke"] for r in char_records if r["stroke"]}
    unique_strokes = sorted(all_stroke_strs, key=lambda x: (-len(x), x))
    stroke_blob_str = ""
    stroke_offsets: dict[str, int] = {}
    for s in unique_strokes:
        pos = stroke_blob_str.find(s)
        if pos >= 0:
            stroke_offsets[s] = pos
        else:
            stroke_offsets[s] = len(stroke_blob_str)
            stroke_blob_str += s
    sec4_sblob = stroke_blob_str.encode("ascii")

    # Section [2] CharTable (16B * charCount)
    sec2_char = bytearray()
    for r in char_records:
        toff, tlen = tone_offsets[r["tone"]]
        tone_ref = (toff & 0x00FFFFFF) | ((tlen & 0xFF) << 24)
        st_str = r["stroke"]
        soff = stroke_offsets[st_str] if st_str else 0
        slen = min(len(st_str), 63)
        stroke_ref = (
            (soff & 0x00FFFFFF)
            | (slen << 24)
            | ((1 if r["in_8105"] else 0) << 30)
            | ((1 if r["stroke_target"] else 0) << 31)
        )
        sec2_char.extend(
            struct.pack("<IHHII", ord(r["ch"]), r["cost"], r["learn_syl_id"], tone_ref, stroke_ref)
        )

    # Section [5] StrokeIndex (8B * strokeEntryCount), sorted by (stroke_str, eff_cost, char_idx)
    stroke_entries.sort(key=lambda x: (x[0], x[2], x[3]))
    sec5_sidx = bytearray()
    for s_str, is_var, _, cidx in stroke_entries:
        soff = stroke_offsets[s_str]
        slen = min(len(s_str), 127)
        w0 = (soff & 0x00FFFFFF) | (slen << 24) | ((1 if is_var else 0) << 31)
        sec5_sidx.extend(struct.pack("<II", w0, cidx))

    # Section [6] DecompTable (8B * decompCount) & Section [7] CompIDStream (uint16[])
    sec6_decomp = bytearray()
    comp_stream: list[int] = []
    ord_postings: dict[int, list[int]] = defaultdict(list)
    bag_postings: dict[int, list[int]] = defaultdict(list)
    first_syl_lists: list[list[int]] = [[] for _ in range(len(syl_list))]
    init_postings: dict[int, list[int]] = defaultdict(list)

    for didx, (cidx, sp_t, pen) in enumerate(all_decomps):
        coff = len(comp_stream)
        for g in sp_t:
            comp_stream.append(comp_to_id[g])
        clen = len(sp_t)
        pen10 = min(pen // 10, 255)
        w0 = (cidx & 0x000FFFFF) | ((clen & 0x0F) << 20) | (pen10 << 24)
        sec6_decomp.extend(struct.pack("<II", w0, coff))

        # Index first component's readings into ByFirstSylCSR
        for sy in comp_readings[sp_t[0]]:
            first_syl_lists[syl_to_id[sy]].append(didx)

        # Index reading combinations (up to 16 combinations for multi-reading components)
        per_comp_sids = [[syl_to_id[sy] for sy in comp_readings[g]] for g in sp_t]
        combos = 1
        for lst in per_comp_sids:
            combos *= len(lst)
        if combos <= 16:
            iter_tuples = list(itertools.product(*per_comp_sids))
        else:
            iter_tuples = [tuple(lst[0] for lst in per_comp_sids)]

        for sid_tup in iter_tuples:
            ord_postings[fnv64a_u16_tuple(sid_tup)].append(didx)
            bag_postings[fnv64a_u16_tuple(tuple(sorted(sid_tup)))].append(didx)
            if 2 <= clen <= 4:
                init_bytes = bytes(ord(syl_list[sid][0]) for sid in sid_tup)
                init_postings[fnv64a_bytes(init_bytes)].append(didx)

    sec7_cstream = struct.pack(f"<{len(comp_stream)}H", *comp_stream)
    sec8_ord, k_ord = encode_v2_hash_csr(ord_postings)
    sec9_bag, k_bag = encode_v2_hash_csr(bag_postings)

    # Section [10] ByFirstSylCSR: [sylCount+1]uint32 offsets + values[]uint32
    fs_offsets = [0]
    fs_values: list[int] = []
    for lst in first_syl_lists:
        seen_d = set()
        for d in lst:
            if d not in seen_d:
                seen_d.add(d)
                fs_values.append(d)
        fs_offsets.append(len(fs_values))
    sec10_fs = bytearray()
    sec10_fs.extend(struct.pack(f"<{len(fs_offsets)}I", *fs_offsets))
    if fs_values:
        sec10_fs.extend(struct.pack(f"<{len(fs_values)}I", *fs_values))

    sec11_init, k_init = encode_v2_hash_csr(init_postings)

    sections = [
        (bytes(sec0_syl), len(syl_list)),
        (bytes(sec1_comp), len(comp_list)),
        (bytes(sec2_char), len(char_records)),
        (bytes(tone_blob), len(unique_tones)),
        (bytes(sec4_sblob), len(unique_strokes)),
        (bytes(sec5_sidx), len(stroke_entries)),
        (bytes(sec6_decomp), len(all_decomps)),
        (bytes(sec7_cstream), len(comp_stream)),
        (sec8_ord, k_ord),
        (sec9_bag, k_bag),
        (bytes(sec10_fs), len(fs_values)),
        (sec11_init, k_init),
    ]

    body = bytearray()
    sec_descs: list[tuple[int, int, int]] = []
    cur_off = IMCR_HEADER_SIZE
    for sec_bytes, sec_cnt in sections:
        if len(sec_bytes) == 0:
            sec_descs.append((0, 0, sec_cnt))
            continue
        pad = (ALIGN_BYTES - (cur_off % ALIGN_BYTES)) % ALIGN_BYTES
        if pad:
            body.extend(b"\x00" * pad)
            cur_off += pad
        sec_descs.append((cur_off, len(sec_bytes), sec_cnt))
        body.extend(sec_bytes)
        cur_off += len(sec_bytes)

    file_size = IMCR_HEADER_SIZE + len(body)
    hdr = bytearray(IMCR_HEADER_SIZE)
    struct.pack_into(
        "<4s3IQ6I2Q",
        hdr,
        0,
        IMCR_MAGIC,
        IMCR_VERSION,
        0,
        IMCR_HEADER_SIZE,
        file_size,
        len(syl_list),
        len(comp_list),
        len(char_records),
        len(all_decomps),
        len(stroke_entries),
        IMCR_SECTION_COUNT,
        0,
        0,
    )
    for i, (soff, slen, scnt) in enumerate(sec_descs):
        struct.pack_into("<QII", hdr, 64 + i * 16, soff, slen, scnt)
    csum = imcr_header_checksum(bytes(hdr))
    struct.pack_into("<Q", hdr, 48, csum)

    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_bytes(bytes(hdr) + bytes(body))
    dur = time.time() - t0
    print(
        f"Wrote {out_path} ({file_size:,} B / {file_size / (1024*1024):.2f} MiB) in {dur:.2f}s | "
        f"chars={len(char_records):,} comps={len(comp_list):,} decomps={len(all_decomps):,} "
        f"strokes={len(stroke_entries):,} checksum=0x{csum:016x}"
    )


def main() -> None:
    ap = argparse.ArgumentParser(description="Compile dicts/imecore_radical.bin (IMCR v1)")
    ap.add_argument("--dict", default="dicts/imecore_dict.bin", help="Path to IMCD v2 imecore_dict.bin")
    ap.add_argument("--rime-ice", default="/tmp/vmode-probe/rime-ice/cn_dicts", help="Path to rime-ice cn_dicts")
    ap.add_argument("--radical-pinyin", default="/tmp/vmode-probe/rime-radical-pinyin", help="Path to rime-radical-pinyin repo")
    ap.add_argument("--chaizi", default="/tmp/vmode-probe/chaizi", help="Path to kfcd/chaizi repo")
    ap.add_argument("--yibai-ids", default="/tmp/vmode-probe/yi-bai-ids", help="Path to yi-bai/ids repo")
    ap.add_argument(
        "--gb-strokes",
        default="/tmp/vmode-probe/stroke-seq_MB/单字码表/单字_笔顺码_20988个.txt",
        help="Path to YQ-YSY/stroke-seq_MB GB13000.1 stroke order table",
    )
    ap.add_argument("--rime-stroke", default="/tmp/vmode-probe/rime-stroke/stroke.dict.yaml", help="Path to rime-stroke stroke.dict.yaml")
    ap.add_argument("--pinyin-data", default="/tmp/vmode-probe/pinyin-data", help="Path to mozillazg/pinyin-data repo")
    ap.add_argument("--out", default="dicts/imecore_radical.bin", help="Output IMCR v1 binary path")
    build_imcr(ap.parse_args())


if __name__ == "__main__":
    main()
