#!/usr/bin/env python3
"""
build_dicts.py — Build 100% open-source imecore dicts binaries from rime-ice (GPL-3.0)
                  and dicts/supplement.dict.yaml.

Outputs:
  - dicts/imecore_dict.bin   (IMCD v2 pre-indexed zero-copy mmap binary dictionary, compiled via cmd/dicts-compile; pass --v1-only for raw IMCD v1)
  - dicts/imecore_bigram.bin (IMCB v2 self-contained zero-copy mmap CSR bigram language model)
  - (optional) --dump-queries <path> : stratified (pinyin, word) pool for MLP rerank training
"""

import argparse
import collections
import math
import pathlib
import random
import struct
import subprocess
import time
import unicodedata

# Matches core/syllable.go baseSyllables exactly.
BASE_SYLLABLES = set("""
a ai an ang ao
ba bai ban bang bao bei ben beng bi bian biao bie bin bing bo bu
ca cai can cang cao ce cen ceng cha chai chan chang chao che chen cheng chi chong chou chu chua chuai chuan chuang chui chun chuo ci cong cou cu cuan cui cun cuo
da dai dan dang dao de dei den deng di dia dian diao die din ding diu dong dou du duan dui dun duo
e ei en eng er
fa fan fang fei fen feng fiao fo fou fu
ga gai gan gang gao ge gei gen geng gong gou gu gua guai guan guang gui gun guo
ha hai han hang hao he hei hen heng hm hong hou hu hua huai huan huang hui hun huo
ji jia jian jiang jiao jie jin jing jiong jiu ju juan jue jun
ka kai kan kang kao ke kei ken keng kong kou ku kua kuai kuan kuang kui kun kuo
la lai lan lang lao le lei leng li lia lian liang liao lie lin ling liu lo long lou lu luan lue lun luo lv lve
ma mai man mang mao me mei men meng mi mian miao mie min ming miu mo mou mu
na nai nan nang nao ne nei nen neng ni nian niang niao nie nin ning niu nong nou nu nuan nue nun nuo nv nve
o ou
pa pai pan pang pao pei pen peng pi pian piao pie pin ping po pou pu
qi qia qian qiang qiao qie qin qing qiong qiu qu quan que qun
ran rang rao re ren reng ri rong rou ru rua ruan rui run ruo
sa sai san sang sao se sen seng sha shai shan shang shao she shei shen sheng shi shou shu shua shuai shuan shuang shui shun shuo si song sou su suan sui sun suo
ta tai tan tang tao te tei teng ti tian tiao tie ting tong tou tu tuan tui tun tuo
wa wai wan wang wei wen weng wo wu
xi xia xian xiang xiao xie xin xing xiong xiu xu xuan xue xun
ya yan yang yao ye yi yin ying yo yong you yu yuan yue yun
za zai zan zang zao ze zei zen zeng zha zhai zhan zhang zhao zhe zhei zhen zheng zhi zhong zhou zhu zhua zhuai zhuan zhuang zhui zhun zhuo zi zong zou zu zuan zui zun zuo
""".split())


def norm_syl(s: str) -> str:
    return s.strip().lower().replace("ü", "v").replace("u:", "v")


def iter_yaml_entries(path: pathlib.Path):
    in_body = False
    with path.open("r", encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\r\n")
            if not in_body:
                if line == "...":
                    in_body = True
                continue
            if not line or line.startswith("#"):
                continue
            yield line.split("\t")


def is_cjk_word(w: str) -> bool:
    if not w or len(w) > 16:
        return False
    for ch in w:
        cp = ord(ch)
        if not (0x3400 <= cp <= 0x9FFF or 0xF900 <= cp <= 0xFAFF or 0x20000 <= cp <= 0x2CEAF):
            return False
    return True


def is_bmp_cjk_word(w: str) -> bool:
    """Fill sources may contain CJK Extension chars that pollute everyday top-5."""
    if not w or len(w) > 16:
        return False
    for ch in w:
        cp = ord(ch)
        if not (0x4E00 <= cp <= 0x9FFF):
            return False
    return True


NUMERAL_DIGITS = set("零〇一二三四五六七八九两")
NUMERAL_JUNK_TAILS = set("是的了要")
HOMOPHONE_COST_GAP = 8
KEEP_SHI_COMPOUNDS = {
    "而是", "但是", "可是", "还是", "只是", "就是", "于是", "总是", "要是",
    "不是", "也是", "都是", "正是", "真是", "倒是", "更是", "算是", "若是",
    "凡是", "或是", "硬是", "老是", "便是", "乃是", "自是", "既是", "如是",
}
KEEP_NUMERAL_WORDS = KEEP_SHI_COMPOUNDS | {
    "一个", "一些", "一下", "一样", "一直", "一定", "一起", "一切", "一般",
    "一致", "一旦", "一律", "一步", "一遍", "一万", "一亿", "一百", "一千",
    "一再", "一带", "一代", "一流", "一贯", "两个", "两位", "两点", "十点",
    "五一", "二期", "十分", "万一", "唯一", "第一", "第二", "第三",
}
IME_FREQ_CAPS = {
    "四要": 2000,
    "仙六": 2000,
}
# rime-ice under-weights or inverts a few everyday IME defaults. Raise them
# after merge so exact 「晚点」 beats fuzzy 「网点」, 「采购」 beats 「才够」,
# and interrogatives 「哪里」「在哪」 stay ahead of 「那里」「在那」.
IME_FREQ_FLOORS = {
    "哪里": 560000,
    "在哪": 220000,
    "在哪里": 280000,
    "采购": 120000,
    "号码": 160000,
    "晚点": 120000,
    "请把": 280000,
    "先做": 180000,
    "我们先": 180000,
    "穿衣": 120000,
    "抖音": 220000,
    "京东": 200000,
    "华为": 220000,
    "钉钉": 180000,
    "微博": 200000,
    "顺丰": 180000,
    "师傅": 160000,
    "报表": 140000,
    "几号": 140000,
    "点半": 120000,
    "我妈": 140000,
    "单元": 160000,
    "线路": 140000,
    "请示": 140000,
    "新冠": 140000,
    "笑死": 140000,
    "今日": 140000,
    "不记得": 140000,
    "也得": 140000,
    "就得": 140000,
    "没呢": 120000,
    "饿呢": 120000,
    "那你们": 120000,
    "不认识": 160000,
    "很紧急": 180000,
    "嗯嗯": 180000,
    "他今天没来": 200000,
    "会议时间": 180000,
    "当做": 90000,
    "叫做": 90000,
    "俩": 180000,
    "开源": 220000,
    "简拼": 170000,
    "私钥": 160000,
    "公钥": 160000,
    "限流": 150000,
    "运维": 170000,
    "告警": 160000,
    "高德地图": 180000,
    "东莞市": 200000,
    "深圳市": 320000,
}
# Isolated prefers must enter the common band; top+1 is not enough when
# Viterbi composition of 「有」+「不是」 still beats a rare 「又不是」.
IME_PREFER_FLOOR = 140000
# Isolated-query IME defaults where rime-ice ranks a different homophone first.
# Applied after frequency repair so the preferred reading wins the same-pinyin group.
IME_PINYIN_PREFER = {
    "youxian": "有限",
    "shishi": "试试",
    "buzai": "不在",
    "tongshi": "同事",
    "heji": "合计",
    "youshi": "有事",
    "dengji": "登记",
    "fangjia": "放假",
    "lianjie": "链接",
    "zuowan": "昨晚",
    "danzi": "单子",
    "xiangxiang": "想想",
    "gege": "哥哥",
    "buji": "不急",
    "jiezhi": "截止",
    "yibian": "一遍",
    "zhuren": "主任",
    "lizhi": "离职",
    "xingqi": "星期",
    "chashou": "查收",
    "zhiding": "制定",
    "daoshi": "到时",
    "shunfeng": "顺丰",
    "jingdong": "京东",
    "bujiu": "不就",
    "yichang": "异常",
    "jiqi": "机器",
    "nande": "男的",
    "huanle": "换了",
    "huishi": "回事",
    "youbushi": "又不是",
    "enen": "嗯嗯",
    "ta": "他",
    "gongji": "共计",
    "baobiao": "报表",
    "shiyi": "事宜",
    "haolei": "好嘞",
    "jihao": "几号",
    "zainali": "在哪里",
    "dianban": "点半",
    "woma": "我妈",
    "xiaohao": "小号",
    "huawei": "华为",
    "duzi": "肚子",
    "jidu": "季度",
    "wangzhe": "王者",
    "weizhu": "为主",
    "dianli": "店里",
    "shouhuo": "收货",
    "shoushang": "手上",
    "shuji": "书记",
    "jianzhi": "兼职",
    "gaode": "搞得",
    "zhizhi": "纸质",
    "buzhi": "布置",
    "maidian": "买点",
    "shuli": "梳理",
    "buwan": "不玩",
    "xinren": "新人",
    "youji": "邮寄",
    "dingding": "钉钉",
    "shouli": "手里",
    "zhuanxiang": "专项",
    "zhichu": "支出",
    "shiyou": "是有",
    "weibo": "微博",
    "gongshi": "公式",
    "liangdian": "两点",
    "qingdao": "青岛",
    "haolou": "号楼",
    "najia": "哪家",
    "dafu": "答复",
    "daye": "打野",
    "faguo": "发过",
    "shiwu": "实物",
    "wuzi": "物资",
    "wuyi": "五一",
    "erqi": "二期",
    "jiaole": "交了",
    "shinage": "是哪个",
    "yixiang": "意向",
    "bujie": "不接",
    "dade": "打的",
    "xiangqilai": "想起来",
    "buxiaode": "不晓得",
    "daihui": "待会",
    "xiaode": "晓得",
    "bujia": "不加",
    "yifa": "已发",
    "fenwei": "氛围",
    "guizi": "柜子",
    "gaihao": "改好",
    "nimei": "你妹",
    "daguo": "打过",
    "dahao": "大号",
    "duizhang": "对账",
    "yede": "也得",
    "zhijia": "支架",
    "jiekou": "接口",
    "qingjie": "清洁",
    "dingjin": "定金",
    "jiude": "就得",
    "zuozhe": "坐着",
    "dakuan": "打款",
    "meidao": "没到",
    "shidian": "十点",
    "shoudaole": "收到了",
    "xiangni": "想你",
    "zhiwei": "职位",
    "shiqu": "市区",
    "dating": "大厅",
    "gaixia": "改下",
    "nawei": "哪位",
    "paide": "拍的",
    "wubi": "务必",
    "zoude": "走的",
    "fansi": "烦死",
    "yibu": "一步",
    "youmei": "有没",
    "dajie": "大姐",
    "zhehui": "这会",
    "bufu": "不符",
    "youwu": "有误",
    "danyuan": "单元",
    "xianlu": "线路",
    "qingshi": "请示",
    "xinguan": "新冠",
    "xiaosi": "笑死",
    "jinri": "今日",
    "bujide": "不记得",
    "shangle": "上了",
    "bumang": "不忙",
    "shashi": "啥事",
    "nile": "你了",
    "meine": "没呢",
    "ene": "饿呢",
    "nanimen": "那你们",
}
PREFER_WORDS = set(IME_PINYIN_PREFER.values()) | set(IME_FREQ_FLOORS.keys()) | KEEP_NUMERAL_WORDS


def freq_to_raw_cost(freq: int, wlen: int, max_char_freq: int, max_word_freq: int) -> int:
    """Calibrate Zipfian rime-ice weights to imecore rawCost in [454, 2046] (smaller = more common)."""
    f = max(freq, 1)
    if wlen == 1:
        # Single chars have higher raw counts in 8105 (up to 77M). Keep baseline at 475 so
        # common single chars (天/原/越/连/团) are not overtaken by 2-syllable splits (提案/预案),
        # while multi-char words still cleanly beat 1+1 fragmented single characters.
        ratio = math.log(f + 1.0) / math.log(max_char_freq + 1.0)
        cost = 475.0 + (1.0 - ratio) * (2040.0 - 475.0)
    elif f >= 400000:
        # Ultra-common words sit in a low-cost band so a fuzzy reading of 「什么」
        # can still beat an exact but rarer 「神魔」.
        ratio = math.log(f + 1.0) / math.log(max_word_freq + 1.0)
        cost = 454.0 + (1.0 - ratio) * 80.0
    elif f >= 80000:
        # Common words stay cheap enough that exact 「四十」 beats a fuzzy 「事实」.
        ratio = math.log(f + 1.0) / math.log(400000.0)
        cost = 700.0 + (1.0 - min(ratio, 1.0)) * 140.0
        cost -= 12.0 if 2 <= wlen <= 4 else 0.0
    else:
        ratio = math.log(f + 1.0) / math.log(max_word_freq + 1.0)
        cost = 860.0 + (1.0 - ratio) * (1980.0 - 860.0)
        len_bonus = 16.0 if 2 <= wlen <= 4 else (8.0 if wlen <= 6 else 0.0)
        cost -= len_bonus
    return max(454, min(2046, int(round(cost))))


def is_common_numeral_word(word: str) -> bool:
    if word == "一十":
        return True
    if len(word) == 2 and word[0] == "十" and word[1] in NUMERAL_DIGITS:
        return True
    if len(word) == 2 and word[1] == "十" and word[0] in NUMERAL_DIGITS:
        return True
    if (
        len(word) == 3
        and word[1] == "十"
        and word[0] in NUMERAL_DIGITS
        and word[2] in NUMERAL_DIGITS
    ):
        return True
    return False


def is_numeral_junk_word(word: str) -> bool:
    if word in PREFER_WORDS or is_common_numeral_word(word):
        return False
    if len(word) == 2 and word[0] in NUMERAL_DIGITS and word[1] in NUMERAL_JUNK_TAILS:
        return True
    return False


def repair_anomalous_freqs(entries: dict) -> int:
    """Raise numeral compounds whose rime-ice weight is far below sibling numerals.

    Example: 「十四」 is stored as 1414 while 「十三」「十五」「四十」 are 1e5+, so
    shisi otherwise ranks 誓死 ahead of 十四. Also demote digit+是/要/... fragments such
    as 「四是」「四要」, whose rime-ice weight or fuzzy lift otherwise outranks 「四十」「私钥」.
    """
    repaired = 0
    for (word, syls), freq in list(entries.items()):
        new_freq = freq
        cap = IME_FREQ_CAPS.get(word)
        floor = IME_FREQ_FLOORS.get(word)
        if cap is not None and freq > cap:
            new_freq = cap
        elif floor is not None and freq < floor:
            new_freq = floor
        elif is_common_numeral_word(word) and freq < 12000:
            new_freq = 90000
        elif is_numeral_junk_word(word):
            new_freq = min(freq, 20000)
        if new_freq != freq:
            entries[(word, syls)] = new_freq
            repaired += 1
    repaired += repair_fuzzy_collisions(entries)
    # Fuzzy lifts can overtake earlier floors/caps such as 「哪里」 or 「四要」; restore them.
    for (word, syls), freq in list(entries.items()):
        cap = IME_FREQ_CAPS.get(word)
        floor = IME_FREQ_FLOORS.get(word)
        if cap is not None and freq > cap:
            entries[(word, syls)] = cap
            repaired += 1
        elif floor is not None and freq < floor:
            entries[(word, syls)] = floor
            repaired += 1
        elif is_numeral_junk_word(word) and freq > 20000:
            entries[(word, syls)] = 20000
            repaired += 1
    repaired += apply_ime_preferences(entries)
    return repaired


def fuzzy_syllables(syl: str) -> list:
    """One-edit fuzzy/correction neighbors matching core/segment.go."""
    out = []
    if syl.startswith("zh"):
        out.append("z" + syl[2:])
    elif syl.startswith("z"):
        out.append("zh" + syl[1:])
    elif syl.startswith("ch"):
        out.append("c" + syl[2:])
    elif syl.startswith("c"):
        out.append("ch" + syl[1:])
    elif syl.startswith("sh"):
        out.append("s" + syl[2:])
    elif syl.startswith("s"):
        out.append("sh" + syl[1:])
    elif syl.startswith("l"):
        out.extend(("n" + syl[1:], "r" + syl[1:]))
    elif syl.startswith("n"):
        out.append("l" + syl[1:])
    elif syl.startswith("r"):
        out.append("l" + syl[1:])
    elif syl.startswith("h"):
        out.append("f" + syl[1:])
    elif syl.startswith("f"):
        out.append("h" + syl[1:])
    if syl.endswith("ing"):
        out.append(syl[:-1])
    elif syl.endswith("in"):
        out.append(syl + "g")
    elif syl.endswith("eng"):
        out.append(syl[:-1])
    elif syl.endswith("en"):
        out.append(syl + "g")
    elif syl.endswith("ang"):
        out.append(syl[:-1])
    elif syl.endswith("an"):
        out.append(syl + "g")
    if syl.endswith("gn") and len(syl) >= 3:
        out.append(syl[:-2] + "ng")
    elif syl.endswith("mg") and len(syl) >= 3:
        out.append(syl[:-2] + "ng")
    seen = set()
    uniq = []
    for item in out:
        if item and item != syl and item in BASE_SYLLABLES and item not in seen:
            seen.add(item)
            uniq.append(item)
    return uniq


def repair_fuzzy_collisions(entries: dict) -> int:
    """Keep a reasonably common exact reading ahead of a stronger fuzzy neighbor.

    fuzzyEditCost is +400 rawCost, but rime-ice under-weights many exact words
    such as 「你先」「师傅」「抖音」 so a fuzzy 「离线」「私服」「都应」 still wins.
    Raise the exact pinyin head to the competitor frequency so the exact reading stays first.
    Heads below 4000 are left alone so rare collisions cannot flood the common band.
    """
    best = {}
    for (word, syls), freq in entries.items():
        py = "".join(syls)
        prev = best.get(py)
        if prev is None or freq > prev[0]:
            best[py] = (freq, word)

    repaired = 0
    for _ in range(2):
        changed = False
        # Only lift the current exact-pinyin head. Raising a weaker homophone
        # to a fuzzy neighbor's weight would let 「先在」 overtake 「现在」.
        heads = {}
        for (word, syls), freq in entries.items():
            py = "".join(syls)
            prev = heads.get(py)
            if prev is None or freq > prev[1] or (freq == prev[1] and word < prev[0]):
                heads[py] = (word, freq, syls)
        for py, (word, freq, syls) in heads.items():
            if freq < 4000 or len(word) < 2 or word in IME_FREQ_CAPS:
                continue
            if is_numeral_junk_word(word):
                continue
            target = freq
            for i, syl in enumerate(syls):
                for alt in fuzzy_syllables(syl):
                    alt_py = "".join(syls[:i] + (alt,) + syls[i + 1 :])
                    comp = best.get(alt_py)
                    if comp is None or comp[1] == word:
                        continue
                    if target < comp[0]:
                        target = comp[0]
            # Matching an ultra-common fuzzy neighbor would drop the exact
            # word into the 454-534 band, so fragments such as 「很近」+「级」
            # start beating 「很紧急」. Stop at the common-band ceiling instead.
            if target >= 400000 and freq < 400000:
                target = 399999
            if target != freq:
                entries[(word, syls)] = target
                best[py] = (target, word)
                repaired += 1
                changed = True
        if not changed:
            break
    return repaired


def apply_ime_preferences(entries: dict) -> int:
    """Raise curated isolated-query defaults above the current same-pinyin head."""
    groups = collections.defaultdict(list)
    for (word, syls), freq in entries.items():
        groups["".join(syls)].append((word, syls, freq))

    repaired = 0
    for py, want in IME_PINYIN_PREFER.items():
        items = groups.get(py)
        if not items:
            continue
        top = max(freq for _, _, freq in items)
        for word, syls, freq in items:
            if word != want:
                continue
            new_freq = max(freq, top + 1, IME_FREQ_FLOORS.get(want, 0), IME_PREFER_FLOOR)
            if new_freq != freq:
                entries[(word, syls)] = new_freq
                repaired += 1
                top = new_freq
    return repaired


def assign_discriminative_costs(entries: dict, char_freq: dict, max_char_freq: int, max_word_freq: int) -> dict:
    """Map frequencies to rawCost, then separate same-pinyin homophones.

    rime-ice boosts many everyday words into a narrow ~500k band. After log
    compression those homophones collapse onto the same uint16 cost, and the
    dictionary tie-break then falls back to Unicode order (指导 before 知道,
    这时 before 这是). Enforce a minimum cost gap inside each pinyin group so
    the higher-frequency reading always wins.
    """
    groups = collections.defaultdict(list)
    for (word, syls), freq in entries.items():
        groups[syls].append((word, freq))

    costs = {}
    for syls, items in groups.items():
        def sort_key(item):
            word, freq = item
            prod = 1
            for ch in word:
                prod *= max(char_freq.get(ch, 1), 1)
            # Do not use raw character-product as a primary signal: function
            # characters such as 是/的 would otherwise dominate numerals.
            return (-freq, -prod, word)

        items.sort(key=sort_key)
        prev = 453
        for word, freq in items:
            mapped = freq_to_raw_cost(freq, len(word), max_char_freq, max_word_freq)
            cost = mapped if mapped > prev else prev + HOMOPHONE_COST_GAP
            if cost > 2046:
                cost = 2046
            costs[(word, syls)] = cost
            prev = cost
    return costs


# New fill words stay below the common-frequency band so they add coverage
# without stealing independent-gold heads from rime-ice tuned weights.
FILL_FREQ_FLOOR = 80

_TONE_MAP = str.maketrans({
    "ā": "a", "á": "a", "ǎ": "a", "à": "a",
    "ē": "e", "é": "e", "ě": "e", "è": "e", "ê": "e",
    "ī": "i", "í": "i", "ǐ": "i", "ì": "i",
    "ō": "o", "ó": "o", "ǒ": "o", "ò": "o",
    "ū": "u", "ú": "u", "ǔ": "u", "ù": "u",
    "ǖ": "v", "ǘ": "v", "ǚ": "v", "ǜ": "v", "ü": "v",
    "ń": "n", "ň": "n", "ǹ": "n", "ḿ": "m",
})


def strip_pinyin_tones(py: str) -> list:
    """Convert tone-marked or toneless pinyin into dicts syllable tokens."""
    out = []
    for raw in py.replace("ü", "v").replace("u:", "v").split():
        s = raw.translate(_TONE_MAP)
        s = "".join(ch for ch in unicodedata.normalize("NFD", s) if unicodedata.category(ch) != "Mn")
        s = norm_syl(s)
        if s:
            out.append(s)
    return out


def fill_freq(raw) -> int:
    # Coverage fills must not outrank existing rime-ice phrases. A mid-cap
    # source weight previously mapped 「回忆事件」 ahead of 「会议时间」.
    return FILL_FREQ_FLOOR


def iter_open_yaml_paths(root: pathlib.Path, relative_globs):
    if root is None:
        return
    root = pathlib.Path(root)
    if not root.exists():
        return
    seen = set()
    for pattern in relative_globs:
        for path in sorted(root.glob(pattern)):
            if path.is_file() and path not in seen:
                seen.add(path)
                yield path


def is_clean_fill_word(word: str, common_chars: set, min_len: int = 2, max_len: int = 6) -> bool:
    if not is_bmp_cjk_word(word) or not (min_len <= len(word) <= max_len):
        return False
    if len(word) >= 4 and len(set(word)) == 1:
        return False
    return all(ch in common_chars for ch in word)


def parse_raw_weight(raw: str) -> int:
    s = raw.strip()
    if s.isdigit():
        return int(s)
    return 0


def add_missing_open_words(
    paths,
    add_entry,
    existing_words,
    phrase_sources,
    phrase_py_map,
    char_py_map,
    common_chars: set,
    source_name: str,
    min_raw_by_file: dict | None = None,
):
    """Add clean 2..6-char common-character CJK words that open dictionaries have and dicts still lacks."""
    added = 0
    skipped = 0
    min_raw_by_file = min_raw_by_file or {}
    for path in paths:
        min_raw = min_raw_by_file.get(path.name, 0)
        for parts in iter_yaml_entries(path):
            if not parts:
                continue
            word = parts[0]
            if not is_clean_fill_word(word, common_chars, 2, 6):
                continue
            if word in existing_words:
                continue
            syls = []
            raw_w = 0
            freq = FILL_FREQ_FLOOR
            if len(parts) >= 2 and not parts[1].isdigit():
                syls = strip_pinyin_tones(parts[1])
                if len(parts) >= 3:
                    raw_w = parse_raw_weight(parts[2])
                    freq = fill_freq(parts[2])
            elif len(parts) >= 2 and parts[1].isdigit():
                raw_w = parse_raw_weight(parts[1])
                freq = fill_freq(parts[1])
            if min_raw > 0 and raw_w < min_raw:
                phrase_sources.append((word, freq))
                skipped += 1
                continue
            if len(syls) != len(word) or any(s not in BASE_SYLLABLES for s in syls):
                annotated = annotate_word_pinyin(word, phrase_py_map, char_py_map)
                if not annotated:
                    skipped += 1
                    continue
                syls = list(annotated)
            if add_entry(word, syls, freq):
                existing_words.add(word)
                phrase_sources.append((word, freq))
                added += 1
            else:
                skipped += 1
    print(f"[dict] fill {source_name} added={added} skipped={skipped}")
    return added


def fnv64a_bytes(raw: bytes) -> int:
    h = 0xCBF29CE484222325
    for b in raw:
        h ^= b
        h = (h * 0x100000001B3) & 0xFFFFFFFFFFFFFFFF
    return h


def pack_imcb_v2_vocab(max_bid: int, id_to_word_bytes: dict[int, bytes]) -> tuple[bytes, int]:
    """Pack IMCB v2 self-contained zero-copy vocab section:
      idWordOffsets:   (max_bid + 2) * uint32 (1-based CSR into wordBlob)
      wordHashDir:     65537 * uint32 (bucket = fnv64a(word) >> 48)
      wordHashEntries: hashCount * (hashLo32 uint32, wordID uint32)
      wordBlob:        wordBlobLen bytes
    """
    id_word_offsets = [0] * (max_bid + 2)
    word_blob = bytearray()
    buckets: list[list[tuple[int, int]]] = [[] for _ in range(65536)]

    for bid in range(1, max_bid + 1):
        id_word_offsets[bid] = len(word_blob)
        wb = id_to_word_bytes.get(bid, b"")
        if wb:
            word_blob += wb
            h = fnv64a_bytes(wb)
            buckets[h >> 48].append((h & 0xFFFFFFFF, bid))
    id_word_offsets[max_bid + 1] = len(word_blob)

    hash_dir = [0] * 65537
    hash_entries = bytearray()
    cursor = 0
    for b in range(65536):
        hash_dir[b] = cursor
        lst = buckets[b]
        if lst:
            lst.sort()
            for h_lo, bid in lst:
                hash_entries += struct.pack("<II", h_lo, bid)
            cursor += len(lst)
    hash_dir[65536] = cursor

    sec = bytearray()
    sec += struct.pack(f"<{len(id_word_offsets)}I", *id_word_offsets)
    sec += struct.pack("<65537I", *hash_dir)
    sec += hash_entries
    sec += word_blob
    return bytes(sec), len(word_blob)


def write_imcb_v2(
    bi_path: pathlib.Path,
    max_bid: int,
    entry_cnt: int,
    fallback_cost: int,
    min_cost: int,
    offsets_bytes: bytes,
    flat_entries: bytes | bytearray,
    id_to_word_bytes: dict[int, bytes],
) -> None:
    vocab_sec, blob_len = pack_imcb_v2_vocab(max_bid, id_to_word_bytes)
    pad_len = (4 - (len(flat_entries) % 4)) % 4
    bi_path.parent.mkdir(parents=True, exist_ok=True)
    with bi_path.open("wb") as f:
        f.write(struct.pack("<4sIIIHhI", b"IMCB", 2, max_bid, entry_cnt, fallback_cost, min_cost, blob_len))
        f.write(offsets_bytes)
        f.write(flat_entries)
        if pad_len:
            f.write(b"\x00" * pad_len)
        f.write(vocab_sec)


def extract_id_to_word_from_imcd_v1(dict_path: pathlib.Path) -> dict[int, bytes]:
    data = dict_path.read_bytes()
    if len(data) < 16 or data[:4] != b"IMCD":
        raise ValueError(f"bad IMCD magic in {dict_path}")
    ver = struct.unpack_from("<I", data, 4)[0]
    if ver == 1:
        _, _, syl_cnt, ent_cnt = struct.unpack_from("<4sIII", data, 0)
        pos = 16
        for _ in range(syl_cnt):
            pos += 1 + data[pos]
        id_to_word: dict[int, bytes] = {}
        for _ in range(ent_cnt):
            wl = data[pos]
            wb = data[pos + 1 : pos + 1 + wl]
            pos += 1 + wl
            ns = data[pos]
            pos += 1 + 2 * ns
            _, bid = struct.unpack_from("<HI", data, pos)
            pos += 6
            if bid > 0 and bid not in id_to_word:
                id_to_word[bid] = wb
        return id_to_word
    if ver == 2:
        if len(data) < 320:
            raise ValueError(f"truncated IMCD v2 header in {dict_path}")
        wb_off, wb_len, _ = struct.unpack_from("<QII", data, 64 + 1 * 16)
        en_off, en_len, en_cnt = struct.unpack_from("<QII", data, 64 + 3 * 16)
        bv_off, bv_len, bv_cnt = struct.unpack_from("<QII", data, 64 + 4 * 16)
        if wb_off + wb_len > len(data) or en_off + en_len > len(data):
            raise ValueError(f"truncated IMCD v2 sections in {dict_path}")
        word_blob = data[wb_off : wb_off + wb_len]
        id_to_word = {}
        # Fast path: read SecBigramVocab (section 4: bid -> best entryIdx) directly
        if bv_cnt >= 2 and bv_len >= bv_cnt * 4 and bv_off + bv_len <= len(data):
            entry_indices = struct.unpack_from(f"<{bv_cnt}I", data, bv_off)
            for bid in range(1, bv_cnt):
                eidx = entry_indices[bid]
                if eidx < en_cnt:
                    w0, w1, _ = struct.unpack_from("<III", data, en_off + eidx * 12)
                    woff = w0 & 0x07FFFFFF
                    wlen = (w1 >> 24) & 0xFF
                    if wlen > 0 and woff + wlen <= wb_len:
                        id_to_word[bid] = word_blob[woff : woff + wlen]
            return id_to_word
        # Fallback: scan SecEntries using core/dict.go v2Entry bitmasks
        for i in range(en_cnt):
            w0, w1, w2 = struct.unpack_from("<III", data, en_off + i * 12)
            bid = w2 & 0x000FFFFF
            if bid > 0 and bid not in id_to_word:
                woff = w0 & 0x07FFFFFF
                wlen = (w1 >> 24) & 0xFF
                if wlen > 0 and woff + wlen <= wb_len:
                    id_to_word[bid] = word_blob[woff : woff + wlen]
        return id_to_word
    raise ValueError(f"unsupported IMCD version v{ver} in {dict_path}")


def upgrade_bigram_to_v2(in_imcb: pathlib.Path, dict_path: pathlib.Path, out_imcb: pathlib.Path) -> None:
    t0 = time.time()
    data = in_imcb.read_bytes()
    if len(data) < 24 or data[:4] != b"IMCB":
        raise ValueError(f"bad IMCB file: {in_imcb}")
    _, ver, max_bid, entry_cnt, fb_cost, min_cost, _ = struct.unpack_from("<4sIIIHhI", data, 0)
    if ver not in (1, 2):
        raise ValueError(f"unsupported IMCB version {ver}")
    off_bytes_len = (max_bid + 2) * 4
    ent_bytes_len = entry_cnt * 6
    if 24 + off_bytes_len + ent_bytes_len > len(data):
        raise ValueError(f"truncated IMCB CSR in {in_imcb}")
    offsets_bytes = data[24 : 24 + off_bytes_len]
    flat_entries = data[24 + off_bytes_len : 24 + off_bytes_len + ent_bytes_len]

    id_to_word = extract_id_to_word_from_imcd_v1(dict_path)
    write_imcb_v2(out_imcb, max_bid, entry_cnt, fb_cost, min_cost, offsets_bytes, flat_entries, id_to_word)
    print(
        f"[bigram] upgraded IMCB v{ver} -> v2 vocab={len(id_to_word)}/{max_bid} edges={entry_cnt} "
        f"size={out_imcb.stat().st_size / (1024 * 1024):.2f}MB ({time.time() - t0:.2f}s) -> {out_imcb}"
    )


def load_imca_edges(path: pathlib.Path):
    """Load open sentence next-word bigrams and trigrams from an IMCA v1 or v2 association table."""
    data = path.read_bytes()
    if len(data) < 24 or data[:4] != b"IMCA":
        raise ValueError(f"bad IMCA file: {path}")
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

        bi_edges = []
        for pid in range(1, wcnt + 1):
            prev_w = words[pid]
            s, e = offs[pid], offs[pid + 1]
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", entries, k * 6)
                if 0 < nid <= wcnt:
                    bi_edges.append((prev_w, words[nid], sc))

        tri_edges = []
        for _ in range(tricnt):
            if pos + 10 > len(data):
                break
            id1, id2, n_items = struct.unpack_from("<IIH", data, pos)
            pos += 10
            w1 = words[id1] if 0 < id1 <= wcnt else ""
            w2 = words[id2] if 0 < id1 <= wcnt and 0 < id2 <= wcnt else ""
            for _ in range(n_items):
                nid, sc = struct.unpack_from("<IH", data, pos)
                pos += 6
                if w1 and w2 and 0 < nid <= wcnt:
                    tri_edges.append((w1, w2, words[nid], sc))
        return bi_edges, tri_edges

    if ver == 2:
        if len(data) < 32:
            raise ValueError(f"truncated IMCA v2 header in {path}")
        _, _, wcnt, bicnt, tri_kcnt, tri_ecnt, blob_len, _ = struct.unpack_from("<4sIIIIIII", data, 0)
        pos = 32
        tri_keys = struct.unpack_from(f"<{tri_kcnt}Q", data, pos) if tri_kcnt else ()
        pos += 8 * tri_kcnt + 4 * 257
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

        bi_edges = []
        for pid in range(1, wcnt + 1):
            prev_w = words[pid]
            s, e = bi_offs[pid], bi_offs[pid + 1]
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", bi_entries, k * 6)
                if 0 < nid <= wcnt:
                    bi_edges.append((prev_w, words[nid], sc))

        tri_edges = []
        for idx, key64 in enumerate(tri_keys):
            id1 = (key64 >> 32) & 0xFFFFFFFF
            id2 = key64 & 0xFFFFFFFF
            w1 = words[id1] if 0 < id1 <= wcnt else ""
            w2 = words[id2] if 0 < id2 <= wcnt else ""
            s, e = tri_offs[idx], tri_offs[idx + 1]
            for k in range(s, e):
                nid, sc = struct.unpack_from("<IH", tri_entries, k * 6)
                if w1 and w2 and 0 < nid <= wcnt:
                    tri_edges.append((w1, w2, words[nid], sc))
        return bi_edges, tri_edges

    raise ValueError(f"unsupported IMCA version {ver} in {path}")


def annotate_word_pinyin(word: str, phrase_py: dict, char_best_py: dict):
    """Resolve pinyin for unannotated words (e.g. tencent.dict.yaml) using base phrases + 8105/41448."""
    n = len(word)
    out = []
    i = 0
    while i < n:
        matched = False
        # Longest sub-phrase match (length 4..2) from base.dict.yaml for polyphone disambiguation
        for l in range(min(4, n - i), 1, -1):
            sub = word[i : i + l]
            py = phrase_py.get(sub)
            if py is not None:
                out.extend(py)
                i += l
                matched = True
                break
        if not matched:
            ch = word[i]
            py = char_best_py.get(ch)
            if py is None:
                return None
            out.append(py)
            i += 1
    return tuple(out) if len(out) == n else None


def segment_for_bigram(word: str, word_logp: dict, max_wlen: int = 4):
    """Unigram-weighted Viterbi segmentation of a phrase into 2..k natural subwords."""
    n = len(word)
    if n < 2:
        return None
    # dp[i] = (best_score, prev_idx)
    dp = [(-1e18, -1)] * (n + 1)
    dp[0] = (0.0, -1)
    for i in range(1, n + 1):
        best_s = -1e18
        best_p = -1
        for l in range(1, min(max_wlen, i) + 1):
            # Disallow trivial single-piece full match (we want internal boundaries!)
            if l == n:
                continue
            sub = word[i - l : i]
            lp = word_logp.get(sub)
            if lp is None:
                continue
            # Prefer 2-char and 3-char natural subwords over single chars
            bonus = 1.6 if l == 2 else (1.8 if l == 3 else (1.4 if l == 4 else 0.0))
            s = dp[i - l][0] + lp + bonus
            if s > best_s:
                best_s = s
                best_p = i - l
        dp[i] = (best_s, best_p)
    if dp[n][1] < 0:
        return None
    parts = []
    cur = n
    while cur > 0:
        p = dp[cur][1]
        parts.append(word[p:cur])
        cur = p
    parts.reverse()
    return parts if len(parts) >= 2 else None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rime-ice", default="/tmp/rime-ice/cn_dicts", help="Path to rime-ice/cn_dicts")
    ap.add_argument("--supplement", default="dicts/supplement.dict.yaml", help="Path to supplement YAML")
    ap.add_argument("--out-dir", default="dicts", help="Output directory for imecore_dict.bin & imecore_bigram.bin")
    ap.add_argument("--ext-floor", type=int, default=280, help="Min frequency for clean 2-6 char rime-ice/ext entries (<=1600 rawCost)")
    ap.add_argument("--max-tencent", type=int, default=2000000, help="Cap annotated tencent entries; default imports clean 3-6 char phrases")
    ap.add_argument("--frost", default="/tmp/rime-frost", help="Optional rime-frost checkout used only to fill missing words")
    ap.add_argument("--wanxiang", default="/tmp/rime-wanxiang", help="Optional rime-wanxiang checkout used only to fill missing words")
    ap.add_argument("--assoc-bigrams", default="", help="Optional IMCA imecore_assoc.bin path to blend open sentence bigrams into IMCB")
    ap.add_argument("--max-bigram-vocab", type=int, default=180000, help="Vocab size assigned bigramIDs")
    ap.add_argument("--max-bigrams", type=int, default=3200000, help="Maximum bigram edges stored in IMCB")
    ap.add_argument("--dump-queries", default="", help="Optional path to dump stratified training queries TSV")
    ap.add_argument("--v1-only", action="store_true", help="Keep imecore_dict.bin in raw IMCD v1 format without running cmd/dicts-compile")
    ap.add_argument("--upgrade-bigram-v2", default="", help="Offline lossless upgrade of IMCB v1/v2 to self-contained IMCB v2")
    ap.add_argument("--dict", default="dicts/imecore_dict.bin", help="IMCD v1/v2 path used by --upgrade-bigram-v2")
    ap.add_argument("--out", default="", help="Output path used by --upgrade-bigram-v2")
    args = ap.parse_args()

    if args.upgrade_bigram_v2:
        out_p = pathlib.Path(args.out) if args.out else (pathlib.Path(args.out_dir) / "imecore_bigram.bin")
        upgrade_bigram_to_v2(pathlib.Path(args.upgrade_bigram_v2), pathlib.Path(args.dict), out_p)
        return

    t0 = time.time()
    cn = pathlib.Path(args.rime_ice)
    out_dir = pathlib.Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    # entries[(word, syls_tuple)] = freq
    entries = {}
    char_best = {}       # ch -> (freq, syl)
    phrase_best = {}     # word -> (freq, syls_tuple) for annotating tencent
    phrase_sources = []  # (word, weight) for bigram mining

    def add_entry(word: str, syls_list, freq: int, allow_lve_alias: bool = True):
        if not is_cjk_word(word) or len(syls_list) != len(word):
            return False
        normed = []
        for s in syls_list:
            ns = norm_syl(s)
            if ns not in BASE_SYLLABLES:
                return False
            normed.append(ns)
        t = tuple(normed)
        key = (word, t)
        if freq > entries.get(key, 0):
            entries[key] = freq
        if len(word) == 1:
            prev = char_best.get(word)
            if prev is None or freq > prev[0]:
                char_best[word] = (freq, t[0])
        elif len(word) <= 4:
            prev = phrase_best.get(word)
            if prev is None or freq > prev[0]:
                phrase_best[word] = (freq, t)
        # Emit lue/nue aliases alongside rime-ice's lve/nve so both input habits match!
        if allow_lve_alias and any(s in ("lve", "nve") for s in t):
            alias = tuple("lue" if s == "lve" else ("nue" if s == "nve" else s) for s in t)
            akey = (word, alias)
            if freq > entries.get(akey, 0):
                entries[akey] = freq
        # rime-ice stores 「也得」「就得」 as dei; everyday typing uses de.
        if allow_lve_alias and len(word) >= 2 and word.endswith("得") and t[-1] == "dei":
            alias = t[:-1] + ("de",)
            akey = (word, alias)
            if freq > entries.get(akey, 0):
                entries[akey] = freq
        return True

    # 1. Load 8105 standard chars & build common character set for clean fill filtering
    c8105 = 0
    common_chars = set()
    for parts in iter_yaml_entries(cn / "8105.dict.yaml"):
        if len(parts) >= 3 and parts[2].isdigit():
            f = max(int(parts[2]), 1)
            if f >= 50:
                common_chars.add(parts[0])
            if add_entry(parts[0], parts[1].split(), f):
                c8105 += 1

    # 2. Load 41448 extended chars (only fill missing single-char readings with low weight=1)
    c41448 = 0
    for parts in iter_yaml_entries(cn / "41448.dict.yaml"):
        if len(parts) >= 2 and len(parts[0]) == 1:
            syls = parts[1].split()
            if len(syls) == 1:
                ns = norm_syl(syls[0])
                if ns in BASE_SYLLABLES and (parts[0], (ns,)) not in entries:
                    if add_entry(parts[0], [ns], 1):
                        c41448 += 1

    # 3. Load base.dict.yaml (real tuned corpus frequencies!)
    cbase = 0
    for parts in iter_yaml_entries(cn / "base.dict.yaml"):
        if len(parts) >= 3 and parts[2].isdigit():
            w, py, f = parts[0], parts[1].split(), max(int(parts[2]), 1)
            if add_entry(w, py, f):
                cbase += 1
                if 2 <= len(w) <= 8:
                    phrase_sources.append((w, f))

    # 4. Load ext.dict.yaml: lift clean 2-6 char common-char phrases to args.ext_floor (rawCost <= 1600)
    #    so genuine rime-ice/ext words enter prefix/continuation/association/jianpin indexes while base stays primary.
    cext = 0
    for parts in iter_yaml_entries(cn / "ext.dict.yaml"):
        if len(parts) >= 2:
            w, py = parts[0], parts[1].split()
            f = int(parts[2]) if len(parts) >= 3 and parts[2].isdigit() else 100
            floor = args.ext_floor if is_clean_fill_word(w, common_chars, 2, 6) else 80
            eff_f = max(f, floor)
            if add_entry(w, py, eff_f):
                cext += 1
                if 2 <= len(w) <= 8:
                    phrase_sources.append((w, eff_f))

    # 5. Load supplement.dict.yaml (fills missing modern terms & colloquial readings!)
    csup = 0
    sup_path = pathlib.Path(args.supplement)
    if sup_path.exists():
        for parts in iter_yaml_entries(sup_path):
            if len(parts) >= 3 and parts[2].isdigit():
                w, py, f = parts[0], parts[1].split(), int(parts[2])
                if add_entry(w, py, f):
                    csup += 1
                    if 2 <= len(w) <= 8:
                        phrase_sources.append((w, f))

    # Build lookup dicts for annotating unannotated entries (others + tencent)
    phrase_py_map = {w: t for w, (_, t) in phrase_best.items()}
    char_py_map = {c: s for c, (_, s) in char_best.items()}
    existing_words = {w for (w, _) in entries.keys()}

    # 6. Load others.dict.yaml (annotate missing pinyin)
    coth = 0
    for parts in iter_yaml_entries(cn / "others.dict.yaml"):
        w = parts[0]
        if not is_cjk_word(w):
            continue
        if len(parts) >= 2 and not parts[1].isdigit():
            f = int(parts[2]) if len(parts) >= 3 and parts[2].isdigit() else 200
            if add_entry(w, parts[1].split(), f):
                coth += 1
        elif w not in existing_words:
            py = annotate_word_pinyin(w, phrase_py_map, char_py_map)
            if py and add_entry(w, list(py), 150):
                existing_words.add(w)
                coth += 1

    # 7. Annotate tencent.dict.yaml: keep clean 3-6 char common-char collocations not already in base/ext,
    #    and ALSO use ALL 2-8 char tencent phrases for bigram mining!
    cten_added = 0
    cten_bi = 0
    for parts in iter_yaml_entries(cn / "tencent.dict.yaml"):
        w = parts[0]
        if not is_cjk_word(w):
            continue
        if 2 <= len(w) <= 8:
            phrase_sources.append((w, 120))
            cten_bi += 1
        if cten_added < args.max_tencent and w not in existing_words and is_clean_fill_word(w, common_chars, 3, 6):
            py = annotate_word_pinyin(w, phrase_py_map, char_py_map)
            if py and add_entry(w, list(py), 90):
                existing_words.add(w)
                cten_added += 1

    # Fill remaining lexical gaps from curated open IME dictionaries (clean 2-6 char common-char words only;
    # skip Wubi/shorthand 4-code tables and ultra-noisy synthetic bigrams).
    frost_root = pathlib.Path(args.frost) if args.frost else None
    wanxiang_root = pathlib.Path(args.wanxiang) if args.wanxiang else None
    frost_paths = list(iter_open_yaml_paths(frost_root, [
        "cn_dicts/base.dict.yaml",
        "cn_dicts/ext.dict.yaml",
        "cn_dicts/others.dict.yaml",
        "cn_dicts_common/chengyu.dict.yaml",
        "cn_dicts_common/word.dict.yaml",
        "cn_dicts_cell/computer.dict.yaml",
        "cn_dicts_cell/exthot.dict.yaml",
        "cn_dicts_cell/food.dict.yaml",
        "cn_dicts_cell/geography.dict.yaml",
        "cn_dicts_cell/history.dict.yaml",
        "cn_dicts_cell/idiom.dict.yaml",
        "cn_dicts_cell/industry_product.dict.yaml",
        "cn_dicts_cell/inputmethod.dict.yaml",
        "cn_dicts_cell/literature.dict.yaml",
        "cn_dicts_cell/place.dict.yaml",
        "cn_dicts_cell/shulihua.dict.yaml",
        "cn_dicts_cell/sport.dict.yaml",
    ]))
    wanxiang_paths = list(iter_open_yaml_paths(wanxiang_root, [
        "dicts/duoyin.dict.yaml",
        "dicts/diming.dict.yaml",
        "dicts/jichu.dict.yaml",
    ]))
    cfrost = add_missing_open_words(
        frost_paths, add_entry, existing_words, phrase_sources, phrase_py_map, char_py_map, common_chars, "frost"
    ) if frost_paths else 0
    cwx = add_missing_open_words(
        wanxiang_paths,
        add_entry,
        existing_words,
        phrase_sources,
        phrase_py_map,
        char_py_map,
        common_chars,
        "wanxiang",
        min_raw_by_file={"jichu.dict.yaml": 500},
    ) if wanxiang_paths else 0

    n_repaired = repair_anomalous_freqs(entries)
    # Keep numeral aliases such as lue/lve and dei/de in sync after frequency repair.
    for (word, syls), freq in list(entries.items()):
        aliases = []
        if any(s in ("lve", "nve") for s in syls):
            aliases.append(tuple("lue" if s == "lve" else ("nue" if s == "nve" else s) for s in syls))
        if len(word) >= 2 and word.endswith("得") and syls and syls[-1] == "dei":
            aliases.append(syls[:-1] + ("de",))
        for alias in aliases:
            akey = (word, alias)
            if freq > entries.get(akey, 0):
                entries[akey] = freq

    print(
        f"[dict] loaded 8105={c8105} 41448_new={c41448} base={cbase} ext={cext} "
        f"supp={csup} others={coth} tencent_new={cten_added} frost_new={cfrost} "
        f"wanxiang_new={cwx} repaired={n_repaired} "
        f"=> total_entries={len(entries)} ({time.time()-t0:.2f}s)"
    )

    # Calibrate rawCost
    max_char_freq = max((f for (w, _), f in entries.items() if len(w) == 1), default=1)
    max_word_freq = max((f for (w, _), f in entries.items() if len(w) > 1), default=1)
    char_freq = {ch: freq for ch, (freq, _) in char_best.items()}
    entry_costs = assign_discriminative_costs(entries, char_freq, max_char_freq, max_word_freq)

    # Aggregate word-level max frequency for bigram vocabulary selection & segmentation
    word_freq = collections.defaultdict(int)
    for (w, _), f in entries.items():
        if f > word_freq[w]:
            word_freq[w] = f

    # Assign bigramID 1..max_bigram_vocab to highest-frequency words/chars (all 8105 + top words)
    vocab_ranked = sorted(word_freq.items(), key=lambda kv: (-kv[1], kv[0]))[: args.max_bigram_vocab]
    word_to_bid = {w: i + 1 for i, (w, _) in enumerate(vocab_ranked)}
    max_bid = len(word_to_bid)

    # Build unigram log-prob table for segmenting phrases into subwords for bigram mining
    total_wf = sum(f for _, f in vocab_ranked) + 1.0
    word_logp = {w: math.log((f + 1.0) / total_wf) for w, f in vocab_ranked if len(w) <= 4}

    t_bi = time.time()
    bi_counts = collections.defaultdict(float)
    unigram_left = collections.defaultdict(float)
    unigram_right = collections.defaultdict(float)

    # Mine word-level & char-level bigrams from all open-source phrases
    for w, f in phrase_sources:
        # Sublinear frequency weight prevents extreme single outliers from drowning normal collocations
        wt = math.log1p(f)
        if len(w) == 2:
            id1 = word_to_bid.get(w[0])
            id2 = word_to_bid.get(w[1])
            if id1 and id2:
                # Frequent 2-char words are the main source of character transitions
                # such as 想→订 / 订→票, which decide sentence homophones.
                boost = 2.4 if f >= 20000 else 1.0
                bi_counts[(id1, id2)] += wt * boost
                unigram_left[id1] += wt * boost
                unigram_right[id2] += wt * boost
            continue
        seg = segment_for_bigram(w, word_logp, max_wlen=4)
        if seg:
            for a, b in zip(seg, seg[1:]):
                id1 = word_to_bid.get(a)
                id2 = word_to_bid.get(b)
                if id1 and id2:
                    bi_counts[(id1, id2)] += wt * 1.5
                    unigram_left[id1] += wt * 1.5
                    unigram_right[id2] += wt * 1.5
        # Also record adjacent 2-char splits for 3-4 char words (e.g. ABCD -> (AB, CD), ABC -> (AB, C), (A, BC))
        if len(w) == 3:
            for a, b in ((w[:2], w[2:]), (w[:1], w[1:])):
                id1, id2 = word_to_bid.get(a), word_to_bid.get(b)
                if id1 and id2:
                    bi_counts[(id1, id2)] += wt * 0.6
                    unigram_left[id1] += wt * 0.6
                    unigram_right[id2] += wt * 0.6
        elif len(w) == 4:
            id1, id2 = word_to_bid.get(w[:2]), word_to_bid.get(w[2:])
            if id1 and id2:
                bi_counts[(id1, id2)] += wt * 1.0
                unigram_left[id1] += wt * 1.0
                unigram_right[id2] += wt * 1.0
        # Adjacent character transitions keep function-word collocations such as
        # 今天→的 even when phrase segmentation prefers a longer chunk.
        if 2 <= len(w) <= 8:
            for i in range(len(w) - 1):
                id1 = word_to_bid.get(w[i])
                id2 = word_to_bid.get(w[i + 1])
                if id1 and id2:
                    bi_counts[(id1, id2)] += wt * 0.7
                    unigram_left[id1] += wt * 0.7
                    unigram_right[id2] += wt * 0.7

    # Optional: blend open sentence next-word bigrams/trigrams from IMCA (imecore_assoc.bin)
    assoc_blended = 0
    if args.assoc_bigrams:
        assoc_path = pathlib.Path(args.assoc_bigrams)
        if assoc_path.exists():
            imca_bi, imca_tri = load_imca_edges(assoc_path)
            for prev_w, nxt_w, sc in imca_bi:
                if sc < 120:
                    continue
                id1 = word_to_bid.get(prev_w)
                id2 = word_to_bid.get(nxt_w)
                if id1 and id2:
                    wt = min(28.0, sc / 140.0)
                    bi_counts[(id1, id2)] += wt
                    unigram_left[id1] += wt
                    unigram_right[id2] += wt
                    assoc_blended += 1
            for w1, w2, nxt_w, sc in imca_tri:
                if sc < 160:
                    continue
                joined_prev = w1 + w2
                id1 = word_to_bid.get(joined_prev)
                id2 = word_to_bid.get(nxt_w)
                if id1 and id2:
                    wt = min(24.0, sc / 150.0)
                    bi_counts[(id1, id2)] += wt
                    unigram_left[id1] += wt
                    unigram_right[id2] += wt
                    assoc_blended += 1
            print(f"[bigram] blended {assoc_blended} sentence transitions from {assoc_path}")

    # Propagate incoming locative/verb transitions from 2-3 char place stems (e.g. 深圳, 北京, 广东)
    # to their common administrative compounds (深圳市, 北京市, 广东省) so cross-phrase utterances
    # such as 我在->深圳市 / 在->深圳市 / 去->杭州市 inherit attested corpus transitions.
    stem_to_admin = collections.defaultdict(list)
    for w, bid in word_to_bid.items():
        if 3 <= len(w) <= 4 and w[-1] in ("市", "省", "区") and word_freq.get(w, 0) >= 50000:
            stem_id = word_to_bid.get(w[:-1])
            if stem_id:
                stem_to_admin[stem_id].append(bid)
    admin_propagated = 0
    for (id1, id2), cnt in list(bi_counts.items()):
        if cnt >= 3.5 and id2 in stem_to_admin:
            prop_wt = cnt * 0.75
            for admin_bid in stem_to_admin[id2]:
                if id1 != admin_bid:
                    bi_counts[(id1, admin_bid)] += prop_wt
                    unigram_left[id1] += prop_wt
                    unigram_right[admin_bid] += prop_wt
                    admin_propagated += 1
    if admin_propagated:
        print(f"[bigram] propagated {admin_propagated} place-stem transitions to 市/省/区 compounds")

    total_bi = sum(bi_counts.values()) + 1.0
    fallback_cost = 400

    # Score transitions by smoothed negative PMI + conditional log-prob, mapped into [-360, 380]
    scored_edges = []
    for (id1, id2), cnt in bi_counts.items():
        if cnt < 2.0:
            continue
        p_xy = cnt / total_bi
        p_x = (unigram_left[id1] + 5.0) / total_bi
        p_y = (unigram_right[id2] + 5.0) / total_bi
        pmi = math.log(max(p_xy / (p_x * p_y), 1e-9))
        p_cond = cnt / (unigram_left[id1] + 10.0)
        # Higher strength => lower transition cost
        strength = 0.55 * pmi + 0.45 * (math.log(max(p_cond, 1e-9)) + 10.0)
        # Wider range than the first dicts build so strong collocations can
        # overcome unigram gaps such as 定 vs 订 inside a sentence.
        cost = int(round(360.0 - strength * 78.0))
        cost = max(-360, min(380, cost))
        scored_edges.append((cost, id1, id2))

    # Keep globally strong edges, plus each word's best successors so common
    # collocations such as 今天→的 / 中国→人民 survive the global cap.
    per_prev_keep = 32
    by_prev = collections.defaultdict(list)
    for cost, id1, id2 in scored_edges:
        by_prev[id1].append((cost, id1, id2))
    reserved = set()
    kept = []
    for id1, lst in by_prev.items():
        lst.sort(key=lambda x: x[0])
        for edge in lst[:per_prev_keep]:
            reserved.add((edge[1], edge[2]))
            kept.append(edge)
    scored_edges.sort(key=lambda x: x[0])
    for edge in scored_edges:
        if len(kept) >= args.max_bigrams:
            break
        key = (edge[1], edge[2])
        if key in reserved:
            continue
        reserved.add(key)
        kept.append(edge)
    if len(kept) > args.max_bigrams:
        kept.sort(key=lambda x: x[0])
        kept = kept[: args.max_bigrams]
    scored_edges = kept

    # Build CSR sorted by (prevID, curID)
    adj = collections.defaultdict(list)
    min_cost = fallback_cost
    for cost, id1, id2 in scored_edges:
        adj[id1].append((id2, cost))
        if cost < min_cost:
            min_cost = cost

    offsets = [0] * (max_bid + 2)
    flat_entries = bytearray()
    cur_off = 0
    for pid in range(max_bid + 1):
        offsets[pid] = cur_off
        lst = adj.get(pid)
        if lst:
            lst.sort(key=lambda x: x[0])
            for cid, cost in lst:
                flat_entries += struct.pack("<Ih", cid, cost)
            cur_off += len(lst)
    offsets[max_bid + 1] = cur_off

    # Write IMCB v2 (with self-contained zero-copy vocabulary section)
    bi_path = out_dir / "imecore_bigram.bin"
    id_to_word_bytes = {bid: w.encode("utf-8") for w, bid in word_to_bid.items()}
    offsets_bytes = struct.pack(f"<{len(offsets)}I", *offsets)
    write_imcb_v2(bi_path, max_bid, cur_off, fallback_cost, min_cost, offsets_bytes, flat_entries, id_to_word_bytes)

    print(
        f"[bigram] IMCB v2 vocab={max_bid} edges={cur_off} minCost={min_cost} fallback={fallback_cost} "
        f"size={bi_path.stat().st_size / (1024*1024):.2f}MB ({time.time()-t_bi:.2f}s)"
    )

    # Write IMCD v1
    t_wr = time.time()
    syl_list = sorted(BASE_SYLLABLES)
    syl_to_id = {s: i for i, s in enumerate(syl_list)}

    sorted_entries = sorted(entries.items(), key=lambda kv: (-kv[1], kv[0][0], kv[0][1]))
    dict_path = out_dir / "imecore_dict.bin"
    buf = bytearray()
    buf += struct.pack("<4sIII", b"IMCD", 1, len(syl_list), len(sorted_entries))
    for s in syl_list:
        sb = s.encode("ascii")
        buf.append(len(sb))
        buf += sb
    for (w, syls), f in sorted_entries:
        wb = w.encode("utf-8")
        if len(wb) > 255 or len(syls) > 32:
            continue
        rc = entry_costs[(w, syls)]
        bid = word_to_bid.get(w, 0)
        buf.append(len(wb))
        buf += wb
        buf.append(len(syls))
        for sy in syls:
            buf += struct.pack("<H", syl_to_id[sy])
        buf += struct.pack("<HI", rc, bid)

    with dict_path.open("wb") as f:
        f.write(buf)
    print(
        f"[dict] wrote raw IMCD v1 {dict_path} entries={len(sorted_entries)} "
        f"size={dict_path.stat().st_size / (1024*1024):.2f}MB ({time.time()-t_wr:.2f}s)"
    )

    if not args.v1_only:
        repo_root = pathlib.Path(__file__).resolve().parents[2]
        abs_dict = str(dict_path.resolve())
        subprocess.run(
            ["go", "run", "./cmd/dicts-compile", "-in", abs_dict, "-out", abs_dict],
            cwd=repo_root,
            check=True,
        )

    # Optional: dump clean canonical + multi-word + user-history query pool for MLP rerank training.
    # Canonical targets are restricted to genuinely common words (f >= 15000, rawCost <= 1360) plus
    # synthesized multi-word bigram sentences of common words, preventing rare-target frequency inversion!
    if args.dump_queries:
        rng = random.Random(20261218)
        pool_2 = []
        pool_34 = []
        pool_long = []
        user_alt = []
        seen_py = {}
        # sorted_entries is already sorted descending by frequency, so the first entry per pinyin
        # is guaranteed to be the canonical highest-frequency target.
        for (w, syls), f in sorted_entries:
            py = "".join(syls)
            rc = entry_costs[(w, syls)]
            if py in seen_py:
                # Secondary homophones are ONLY used in the explicit user_hit=1 personalization slice,
                # and must themselves be reasonably common (f >= 15000) so base rawCost weights never invert.
                if len(w) == 2 and f >= 15000 and rc <= 1360 and len(user_alt) < 2400 and seen_py[py] == 1:
                    user_alt.append((py, w, f, 1))
                    seen_py[py] = 2
                continue
            seen_py[py] = 1
            if f < 15000 or rc > 1360:
                continue
            if len(w) == 2:
                pool_2.append((py, w, f, 0))
            elif 3 <= len(w) <= 4:
                pool_34.append((py, w, f, 0))
            elif 5 <= len(w) <= 8:
                pool_long.append((py, w, f, 0))

        # Synthesize natural 2-phrase compound sentences (4..8 chars) from high-freq common words & strong bigrams
        bid_to_best = {}
        for (w, syls), f in sorted_entries:
            if f < 20000:
                continue
            bid = word_to_bid.get(w, 0)
            if bid and bid not in bid_to_best and 2 <= len(w) <= 4:
                bid_to_best[bid] = (w, "".join(syls), f)

        synth = []
        seen_synth_py = set()
        for cost, id1, id2 in scored_edges[:200000]:
            if cost > 100:
                continue
            a = bid_to_best.get(id1)
            b = bid_to_best.get(id2)
            if a and b and 4 <= len(a[0]) + len(b[0]) <= 8:
                py = a[1] + b[1]
                if py not in seen_synth_py and py not in seen_py:
                    seen_synth_py.add(py)
                    synth.append((py, a[0] + b[0], min(a[2], b[2]), 0))

        # Keep top-frequency head words + stratified common sample so head readings & tail order stay monotonic
        head_2 = pool_2[:3000]
        rest_2 = pool_2[3000:]
        rng.shuffle(rest_2)
        rng.shuffle(pool_34)
        rng.shuffle(pool_long)
        rng.shuffle(synth)
        rng.shuffle(user_alt)

        selected = (
            head_2
            + rest_2[:3000]
            + pool_34[:5000]
            + pool_long[:2000]
            + synth[:8000]
            + user_alt[:1200]
        )
        rng.shuffle(selected)
        qpath = pathlib.Path(args.dump_queries)
        with qpath.open("w", encoding="utf-8") as qf:
            for py, w, f, uh in selected:
                qf.write(f"{py}\t{w}\t{f}\t{uh}\n")
        print(f"[queries] dumped {len(selected)} training/eval queries to {qpath}")


if __name__ == "__main__":
    main()
