#!/usr/bin/env python3
"""
build_dicts.py — Build 100% permissive (MIT / Apache-2.0 / Unicode-3.0) imecore Chinese
                  dictionary and bigram binaries from clean-room upstream sources:
                    - Google AOSP PinyinIME (Apache-2.0): rawdict_utf16_65105_freq.txt
                    - hankcs/HanLP 1.x (Apache-2.0): CoreNatureDictionary, ngram, custom, pinyin
                    - fxsjy/jieba (MIT): dict.txt, extra_dict/dict.txt.big
                    - thunlp/THUOCL (MIT): 11 domain lexicons
                    - BYVoid/OpenCC (Apache-2.0): STPhrases.txt, TSCharacters.txt
                    - mozillazg/pinyin-data (MIT + Unicode-3.0, Unihan/MIT files only; NO cc_cedict/zdic)
                    - mozillazg/phrase-pinyin-data (MIT files only; NO cc_cedict/large_pinyin/zdic)
                    - Apache-2.0 Chinese text corpora (ChineseWebText2.0, m-a-p/Matrix, OpenAssistant/oasst1+2)
                    - dicts/supplement.dict.yaml (MITNC-1.0 original hand-curated supplement)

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
import re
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
# Everyday IME frequency floors applied after multi-source merge so exact 「晚点」
# beats fuzzy 「网点」, 「采购」 beats 「才够」, and 「哪里」「在哪」 beat 「那里」「在那」.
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
    "是吧": 180000,
    "你先": 160000,
    "折现": 120000,
    "路由": 240000,
    "旅游": 210000,
    "人事": 90000,
    "中文": 320000,
    "效率": 260000,
    "女孩": 260000,
}
# Isolated prefers must enter the common band; top+1 is not enough when
# Viterbi composition of 「有」+「不是」 still beats a rare 「又不是」.
IME_PREFER_FLOOR = 140000
# Isolated-query IME defaults where corpus/lexicon frequencies can rank another homophone first.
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
    "shiba": "是吧",
    "zhexian": "折现",
    "luyou": "路由",
    "nixian": "你先",
}
PREFER_WORDS = set(IME_PINYIN_PREFER.values()) | set(IME_FREQ_FLOORS.keys()) | KEEP_NUMERAL_WORDS


def freq_to_raw_cost(freq: int, wlen: int, max_char_freq: int, max_word_freq: int) -> int:
    """Calibrate unified Zipfian frequencies to imecore rawCost in [454, 2046] (smaller = more common)."""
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
    """Raise numeral compounds whose merged weight is far below sibling numerals.

    Example: 「十四」 can sit far below 「十三」「十五」「四十」, causing
    shisi to rank 誓死 ahead of 十四. Also demote digit+是/要/... fragments such
    as 「四是」「四要」, whose raw weight or fuzzy lift otherwise outranks 「四十」「私钥」.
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

    fuzzyEditCost is +400 rawCost, so under-weighted exact words
    such as 「你先」「师傅」「抖音」 can lose to a fuzzy 「离线」「私服」「都应」.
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

    Everyday high-frequency words cluster in a narrow ~500k band. After log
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


# Coverage fill words stay below the common-frequency band so they add coverage
# without stealing independent-gold heads from calibrated IME weights.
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


def is_clean_fill_word(word: str, common_chars: set, min_len: int = 2, max_len: int = 6) -> bool:
    if not is_bmp_cjk_word(word) or not (min_len <= len(word) <= max_len):
        return False
    if len(word) >= 4 and len(set(word)) == 1:
        return False
    return all(ch in common_chars for ch in word)


# Strictly allowlisted Unihan (Unicode-3.0) & MIT files inside mozillazg/pinyin-data.
# Excludes cc_cedict.txt (CC-BY-SA), zdic.txt, and merged pinyin.txt.
CLEAN_PINYIN_DATA_FILES = (
    "kMandarin_overwrite.txt",
    "kMandarin_8105.txt",
    "kTGHZ2013.txt",
    "kMandarin.txt",
    "overwrite.txt",
    "kHanyuPinlu.txt",
    "kXHC1983.txt",
    "kHanyuPinyin.txt",
)

# Strictly allowlisted MIT files inside mozillazg/phrase-pinyin-data.
# Excludes cc_cedict.txt (CC-BY-SA), large_pinyin.txt, zdic_cibs.txt, zdic_cybs.txt.
CLEAN_PHRASE_PINYIN_FILES = (
    "overwrite.txt",
    "di.txt",
    "pinyin.txt",
)

_TONE_DIGIT_RE = re.compile(r"[0-9]+$")


def load_opencc_t2s(opencc_dir: pathlib.Path | None) -> dict[int, str]:
    """Load Traditional->Simplified char map from BYVoid/OpenCC (Apache-2.0)."""
    if not opencc_dir:
        return {}
    p = opencc_dir / "TSCharacters.txt"
    if not p.exists():
        return {}
    t2s: dict[int, str] = {}
    for line in p.read_text(encoding="utf-8").splitlines():
        parts = line.split("\t")
        if len(parts) >= 2 and len(parts[0]) == 1:
            tgt = parts[1].split()[0]
            if len(tgt) == 1 and tgt != parts[0]:
                t2s[ord(parts[0])] = tgt
    return str.maketrans(t2s)


def _parse_unihan_pinyin_file(path: pathlib.Path) -> dict[str, list[str]]:
    out: dict[str, list[str]] = {}
    if not path.exists():
        return out
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.split("#")[0].strip()
        if not line or ":" not in line:
            continue
        cp_str, pys_str = line.split(":", 1)
        cp_str = cp_str.strip()
        if not cp_str.startswith("U+"):
            continue
        try:
            ch = chr(int(cp_str[2:], 16))
        except ValueError:
            continue
        syls = []
        for tok in pys_str.split(","):
            st = strip_pinyin_tones(tok)
            if st and st[0] in BASE_SYLLABLES and st[0] not in syls:
                syls.append(st[0])
        if syls:
            out[ch] = syls
    return out


def load_clean_pinyin_data(pinyin_data_dir: pathlib.Path):
    """Load strictly clean Unicode-3.0 + MIT character readings from mozillazg/pinyin-data."""
    per_file = {fn: _parse_unihan_pinyin_file(pinyin_data_dir / fn) for fn in CLEAN_PINYIN_DATA_FILES}
    set_8105 = set(per_file["kMandarin_8105.txt"].keys())
    char_primary: dict[str, str] = {}
    char_all: dict[str, list[str]] = collections.defaultdict(list)
    for fn in CLEAN_PINYIN_DATA_FILES:
        for ch, syls in per_file[fn].items():
            if not is_cjk_word(ch):
                continue
            if ch not in char_primary and syls:
                char_primary[ch] = syls[0]
            lst = char_all[ch]
            for s in syls:
                if s not in lst:
                    lst.append(s)
    return set_8105, char_primary, dict(char_all), per_file


def load_clean_phrase_pinyin(phrase_pinyin_dir: pathlib.Path | None, hanlp_dir: pathlib.Path | None) -> dict[str, tuple[str, ...]]:
    """Build disambiguated multi-character pinyin map from MIT phrase-pinyin-data + Apache-2.0 HanLP."""
    phrase_py: dict[str, tuple[str, ...]] = {}

    # Lower priority first so higher-priority overrides win cleanly:
    # 1. MIT phrase-pinyin-data/pinyin.txt
    # 2. Apache-2.0 HanLP data/dictionary/pinyin/pinyin.txt
    # 3. MIT phrase-pinyin-data/di.txt & overwrite.txt (highest priority)
    def load_ppd_file(path: pathlib.Path):
        if not path.exists():
            return
        for raw in path.read_text(encoding="utf-8").splitlines():
            line = raw.split("#")[0].strip()
            if not line or ":" not in line:
                continue
            w, py_s = line.split(":", 1)
            w = w.strip()
            if not is_cjk_word(w) or len(w) < 2:
                continue
            syls = strip_pinyin_tones(py_s)
            if len(syls) == len(w) and all(s in BASE_SYLLABLES for s in syls):
                phrase_py[w] = tuple(syls)

    if phrase_pinyin_dir and phrase_pinyin_dir.exists():
        load_ppd_file(phrase_pinyin_dir / "pinyin.txt")

    if hanlp_dir and (hanlp_dir / "pinyin/pinyin.txt").exists():
        for raw in (hanlp_dir / "pinyin/pinyin.txt").read_text(encoding="utf-8").splitlines():
            if "=" not in raw:
                continue
            w, py_s = raw.split("=", 1)
            w = w.strip()
            if not is_cjk_word(w) or len(w) < 2:
                continue
            syls = []
            for tok in py_s.split(","):
                s = norm_syl(_TONE_DIGIT_RE.sub("", tok.strip()))
                if s in BASE_SYLLABLES:
                    syls.append(s)
            if len(syls) == len(w):
                phrase_py[w] = tuple(syls)

    if phrase_pinyin_dir and phrase_pinyin_dir.exists():
        load_ppd_file(phrase_pinyin_dir / "di.txt")
        load_ppd_file(phrase_pinyin_dir / "overwrite.txt")

    return phrase_py


def load_aosp_pinyinime(aosp_path: pathlib.Path):
    """Load Google AOSP PinyinIME rawdict_utf16_65105_freq.txt (Apache-2.0)."""
    char_entries: list[tuple[str, str, float]] = []
    word_entries: list[tuple[str, tuple[str, ...], float]] = []
    if not aosp_path.exists():
        return char_entries, word_entries
    text = aosp_path.read_bytes().decode("utf-16")
    for raw in text.splitlines():
        parts = raw.strip().split()
        if len(parts) < 4:
            continue
        w = parts[0]
        if not is_cjk_word(w):
            continue
        try:
            freq = float(parts[1])
        except ValueError:
            continue
        syls = [norm_syl(s) for s in parts[3:]]
        if len(syls) != len(w) or any(s not in BASE_SYLLABLES for s in syls):
            continue
        if len(w) == 1:
            char_entries.append((w, syls[0], freq))
        else:
            word_entries.append((w, tuple(syls), freq))
    return char_entries, word_entries


def load_hanlp_dicts(hanlp_dir: pathlib.Path):
    """Load hankcs/HanLP 1.x Apache-2.0 core & custom dictionaries."""
    core_chars: dict[str, int] = {}
    core_words: dict[str, int] = {}
    custom_words: list[tuple[str, int, str]] = []
    if not hanlp_dir.exists():
        return core_chars, core_words, custom_words

    core_path = hanlp_dir / "CoreNatureDictionary.txt"
    if core_path.exists():
        for raw in core_path.read_text(encoding="utf-8").splitlines():
            parts = raw.split("\t")
            if len(parts) < 3 or "#" in parts[0]:
                continue
            w = parts[0].strip()
            if not is_bmp_cjk_word(w):
                continue
            tot = sum(int(parts[i]) for i in range(2, len(parts), 2) if parts[i].isdigit())
            if tot <= 0:
                continue
            if len(w) == 1:
                core_chars[w] = max(core_chars.get(w, 0), tot)
            elif 2 <= len(w) <= 8:
                core_words[w] = max(core_words.get(w, 0), tot)

    custom_specs = [
        ("custom/CustomDictionary.txt", "custom"),
        ("custom/现代汉语补充词库.txt", "modern"),
        ("custom/全国地名大全.txt", "place"),
        ("custom/上海地名.txt", "place"),
        ("custom/机构名词典.txt", "org"),
        ("custom/人名词典.txt", "person"),
    ]
    for rel, tag in custom_specs:
        p = hanlp_dir / rel
        if not p.exists():
            continue
        for raw in p.read_text(encoding="utf-8", errors="ignore").splitlines():
            parts = raw.strip().split()
            if not parts:
                continue
            w = parts[0]
            if not is_bmp_cjk_word(w) or not (2 <= len(w) <= 8):
                continue
            f = 1
            for tok in parts[1:]:
                if tok.isdigit():
                    f = max(f, int(tok))
            custom_words.append((w, f, tag))

    return core_chars, core_words, custom_words


def load_jieba_dicts(jieba_dir: pathlib.Path, t2s_trans: dict[int, str]):
    """Load fxsjy/jieba MIT dictionaries (jieba/dict.txt + extra_dict/dict.txt.big)."""
    chars: dict[str, int] = {}
    main_words: dict[str, int] = {}
    big_words: dict[str, int] = {}
    if not jieba_dir.exists():
        return chars, main_words, big_words

    p_main = jieba_dir / "jieba/dict.txt"
    if p_main.exists():
        for raw in p_main.read_text(encoding="utf-8").splitlines():
            parts = raw.strip().split()
            if len(parts) < 2 or not parts[1].isdigit():
                continue
            w, f = parts[0], int(parts[1])
            if not is_bmp_cjk_word(w):
                continue
            if len(w) == 1:
                chars[w] = max(chars.get(w, 0), f)
            elif 2 <= len(w) <= 8:
                main_words[w] = max(main_words.get(w, 0), f)

    p_big = jieba_dir / "extra_dict/dict.txt.big"
    if p_big.exists():
        for raw in p_big.read_text(encoding="utf-8").splitlines():
            parts = raw.strip().split()
            if len(parts) < 2 or not parts[1].isdigit():
                continue
            w_raw, f = parts[0], int(parts[1])
            w = w_raw.translate(t2s_trans) if t2s_trans else w_raw
            if is_bmp_cjk_word(w) and 2 <= len(w) <= 6:
                if f > big_words.get(w, 0):
                    big_words[w] = f

    return chars, main_words, big_words


def load_thuocl_dicts(thuocl_dir: pathlib.Path):
    """Load thunlp/THUOCL MIT domain lexicons."""
    out: list[tuple[str, int, str]] = []
    if not thuocl_dir.exists():
        return out
    for p in sorted(thuocl_dir.glob("THUOCL_*.txt")):
        domain = p.stem.replace("THUOCL_", "")
        for raw in p.read_text(encoding="utf-8", errors="ignore").splitlines():
            parts = raw.strip().split()
            if len(parts) < 2:
                continue
            w = parts[0]
            if not is_bmp_cjk_word(w) or not (2 <= len(w) <= 8):
                continue
            df = int(parts[1]) if parts[1].isdigit() else 1
            out.append((w, df, domain))
    return out


def load_opencc_phrases(opencc_dir: pathlib.Path | None) -> list[str]:
    """Load BYVoid/OpenCC Apache-2.0 Simplified phrase list (STPhrases.txt)."""
    if not opencc_dir:
        return []
    p = opencc_dir / "STPhrases.txt"
    if not p.exists():
        return []
    words = []
    for raw in p.read_text(encoding="utf-8").splitlines():
        parts = raw.split("\t")
        if parts and is_bmp_cjk_word(parts[0]) and 2 <= len(parts[0]) <= 6:
            words.append(parts[0])
    return words


_CJK_CHUNK_RE = re.compile(r"[\u4e00-\u9fff]{2,}")


def mine_apache_corpus(corpus_dir: pathlib.Path | None, vocab_weight: dict[str, int], common_chars: set):
    """Stream Apache-2.0 Chinese sentence corpora for modern unigram frequencies, collocations & bigrams."""
    char_cnt: dict[str, int] = collections.defaultdict(int)
    word_cnt: dict[str, int] = collections.defaultdict(int)
    bi_cnt: dict[tuple[str, str], int] = collections.defaultdict(int)
    if not corpus_dir or not corpus_dir.exists():
        return char_cnt, word_cnt, bi_cnt, 0

    files = sorted(p for p in corpus_dir.rglob("*.txt") if p.is_file())
    if not files:
        return char_cnt, word_cnt, bi_cnt, 0

    # Restrict segmentation dictionary to genuine common words (2..4 chars) so sentences segment naturally
    seg_vocab = {w for w, f in vocab_weight.items() if 2 <= len(w) <= 4 and f >= 300}
    n_sent = 0
    for p in files:
        with p.open("r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                n_sent += 1
                for m in _CJK_CHUNK_RE.finditer(line):
                    chunk = m.group(0)
                    for ch in chunk:
                        char_cnt[ch] += 1
                    # Fast forward maximum matching (prefers 2-char & 3-char natural tokens)
                    n = len(chunk)
                    i = 0
                    prev = ""
                    while i < n:
                        tok = ""
                        # Check 2-char first if 3/4-char is not a strong idiom/entity, else max-match 4..2
                        for l in (4, 3, 2):
                            if i + l <= n:
                                sub = chunk[i : i + l]
                                if sub in seg_vocab:
                                    # Avoid swallowing a high-freq 2+2 split into a rare 4-char chunk
                                    if l == 4 and vocab_weight.get(sub, 0) < 20000 and chunk[i : i + 2] in seg_vocab and chunk[i + 2 : i + 4] in seg_vocab:
                                        continue
                                    tok = sub
                                    break
                        if not tok:
                            tok = chunk[i]
                        word_cnt[tok] += 1
                        if prev:
                            bi_cnt[(prev, tok)] += 1
                        prev = tok
                        i += len(tok)
    return char_cnt, word_cnt, bi_cnt, n_sent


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
    ap.add_argument("--aosp", default="/tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt", help="Path to Google AOSP PinyinIME rawdict (Apache-2.0)")
    ap.add_argument("--hanlp", default="/tmp/cleanroom-dicts/HanLP/data/dictionary", help="Path to hankcs/HanLP 1.x data/dictionary (Apache-2.0)")
    ap.add_argument("--jieba", default="/tmp/cleanroom-dicts/jieba", help="Path to fxsjy/jieba checkout (MIT)")
    ap.add_argument("--thuocl", default="/tmp/cleanroom-dicts/THUOCL/data", help="Path to thunlp/THUOCL/data (MIT)")
    ap.add_argument("--opencc", default="/tmp/cleanroom-dicts/OpenCC/data/dictionary", help="Path to BYVoid/OpenCC data/dictionary (Apache-2.0)")
    ap.add_argument("--pinyin-data", default="/tmp/cleanroom-dicts/pinyin-data", help="Path to mozillazg/pinyin-data (MIT + Unicode-3.0 clean files only)")
    ap.add_argument("--phrase-pinyin-data", default="/tmp/cleanroom-dicts/phrase-pinyin-data", help="Path to mozillazg/phrase-pinyin-data (MIT files only)")
    ap.add_argument("--corpus", default="/tmp/cleanroom-dicts/apache-corpus", help="Path to Apache-2.0 Chinese sentence corpora for modern frequency & collocation mining")
    ap.add_argument("--supplement", default="dicts/supplement.dict.yaml", help="Path to original supplement YAML")
    ap.add_argument("--coverage", default=str(pathlib.Path(__file__).resolve().parents[2] / "dicts/coverage.tsv"),
                    help="Reviewed tail entries added after calibration. Pass an empty string to skip additions.")
    ap.add_argument("--cleanup", default=str(pathlib.Path(__file__).with_name("cleanup.tsv")),
                    help="Reviewed base reading edits. Pass an empty string for an unedited build.")
    ap.add_argument("--out-dir", default="dicts", help="Output directory for imecore_dict.bin & imecore_bigram.bin")
    ap.add_argument("--ext-floor", type=int, default=280, help="Min frequency for clean 2-6 char hot-indexed entries (<=1600 rawCost)")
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
    out_dir = pathlib.Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    aosp_path = pathlib.Path(args.aosp)
    hanlp_dir = pathlib.Path(args.hanlp)
    jieba_dir = pathlib.Path(args.jieba)
    thuocl_dir = pathlib.Path(args.thuocl)
    opencc_dir = pathlib.Path(args.opencc) if args.opencc else None
    pinyin_data_dir = pathlib.Path(args.pinyin_data)
    phrase_pinyin_dir = pathlib.Path(args.phrase_pinyin_data) if args.phrase_pinyin_data else None
    corpus_dir = pathlib.Path(args.corpus) if args.corpus else None
    sup_path = pathlib.Path(args.supplement)

    # entries[(word, syls_tuple)] = freq
    entries: dict[tuple[str, tuple[str, ...]], int] = {}
    char_best: dict[str, tuple[int, str]] = {}
    phrase_best: dict[str, tuple[int, tuple[str, ...]]] = {}
    phrase_sources: list[tuple[str, int]] = []

    def emit_aliases(word: str, t: tuple[str, ...], freq: int):
        aliases = []
        if any(s in ("lve", "nve") for s in t):
            aliases.append(tuple("lue" if s == "lve" else ("nue" if s == "nve" else s) for s in t))
        if any(s in ("lue", "nue") for s in t):
            aliases.append(tuple("lve" if s == "lue" else ("nve" if s == "nue" else s) for s in t))
        if len(word) >= 2 and word.endswith("得") and t[-1] == "dei":
            aliases.append(t[:-1] + ("de",))
        for alias in aliases:
            akey = (word, alias)
            if freq > entries.get(akey, 0):
                entries[akey] = freq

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
        if allow_lve_alias:
            emit_aliases(word, t, freq)
        return True

    # 1. Load clean Unicode-3.0 + MIT character pinyin tables & OpenCC t2s
    t2s_trans = load_opencc_t2s(opencc_dir)
    set_8105, char_primary_py, char_all_pys, per_unihan = load_clean_pinyin_data(pinyin_data_dir)
    common_chars = set(set_8105)
    print(f"[dict] clean pinyin-data: 8105={len(set_8105)} total_chars={len(char_all_pys)}")

    # 2. Load disambiguated multi-character pinyin map (MIT phrase-pinyin-data + Apache-2.0 HanLP + AOSP)
    phrase_py_map = load_clean_phrase_pinyin(phrase_pinyin_dir, hanlp_dir)
    aosp_chars, aosp_words = load_aosp_pinyinime(aosp_path)

    # AOSP multi-char highest-freq readings also serve as IME-grade pinyin disambiguation
    aosp_word_best: dict[str, tuple[float, tuple[str, ...]]] = {}
    for w, syls, f in aosp_words:
        prev = aosp_word_best.get(w)
        if prev is None or f > prev[0]:
            aosp_word_best[w] = (f, syls)
    for w, (_, syls) in aosp_word_best.items():
        if w not in phrase_py_map:
            phrase_py_map[w] = syls

    # Pre-seed supplement readings into phrase_py_map so modern polyphones are always annotated cleanly
    sup_entries_raw: list[tuple[str, list[str], int]] = []
    if sup_path.exists():
        for parts in iter_yaml_entries(sup_path):
            if len(parts) >= 3 and parts[2].isdigit():
                w, py, f = parts[0], parts[1].split(), int(parts[2])
                sup_entries_raw.append((w, py, f))
                if len(w) >= 2 and len(py) == len(w):
                    normed = [norm_syl(s) for s in py]
                    if all(s in BASE_SYLLABLES for s in normed):
                        phrase_py_map[w] = tuple(normed)

    # 3. Load HanLP 1.x (Apache-2.0), jieba (MIT), THUOCL (MIT), OpenCC (Apache-2.0)
    hl_chars, hl_words, hl_custom = load_hanlp_dicts(hanlp_dir)
    jb_chars, jb_words, jb_big = load_jieba_dicts(jieba_dir, t2s_trans)
    thu_words = load_thuocl_dicts(thuocl_dir)
    occ_phrases = load_opencc_phrases(opencc_dir)

    # Build initial vocabulary weight map for Apache-2.0 modern sentence corpus segmentation
    # Dampen dated 2009 / newspaper outliers before blending with modern corpus
    AOSP_DATED_CAPS = {"呵呵": 45000}
    HANLP_NEWS_CAPS = {"记者": 55000, "新华社": 35000, "本报": 35000, "本报讯": 25000, "电": 45000}

    def scale_aosp_word(f: float) -> int:
        return int(round((max(f, 1.0) ** 1.07) * 4.2))

    prior_word_freq: dict[str, int] = collections.defaultdict(int)
    for w, syls, f in aosp_words:
        if not is_bmp_cjk_word(w):
            continue
        sc = scale_aosp_word(f)
        if w in AOSP_DATED_CAPS:
            sc = min(sc, AOSP_DATED_CAPS[w])
        if sc > prior_word_freq[w]:
            prior_word_freq[w] = sc
    for w, f in hl_words.items():
        sc = int(round(f * 8.0))
        if w in HANLP_NEWS_CAPS:
            sc = min(sc, HANLP_NEWS_CAPS[w])
        if sc > prior_word_freq[w]:
            prior_word_freq[w] = sc
    for w, f in jb_words.items():
        sc = int(round(f * 4.5))
        if f >= 25 and is_clean_fill_word(w, common_chars, 2, 6):
            sc = max(sc, args.ext_floor)
        if sc > prior_word_freq[w]:
            prior_word_freq[w] = sc
    for w, df, dom in thu_words:
        if dom in ("IT", "chengyu", "diming"):
            sc = min(3500, int(round(120 + 240 * math.log1p(df))))
        else:
            sc = min(600, int(round(90 + 70 * math.log1p(df))))
        if sc > prior_word_freq[w]:
            prior_word_freq[w] = sc
    for w, f, tag in hl_custom:
        if tag in ("modern", "place", "custom"):
            sc = min(3200, max(args.ext_floor if f >= 20 else 90, f * 10))
        else:
            sc = min(600, max(80, f * 2))
        if sc > prior_word_freq[w]:
            prior_word_freq[w] = sc
    for w, py, f in sup_entries_raw:
        if len(w) >= 2 and f > prior_word_freq[w]:
            prior_word_freq[w] = f

    # 4. Stream Apache-2.0 modern Chinese corpora for modern unigram calibration, collocation mining & bigrams
    t_corp = time.time()
    corp_chars, corp_words, corp_bi, n_corp_sent = mine_apache_corpus(corpus_dir, prior_word_freq, common_chars)
    print(
        f"[dict] apache-corpus sentences={n_corp_sent:,} uniq_chars={len(corp_chars):,} "
        f"uniq_words={len(corp_words):,} bigrams={len(corp_bi):,} ({time.time()-t_corp:.1f}s)"
    )

    # Dynamic scaling of Apache-2.0 corpus frequencies to match unified scale (~550k at top-20 words, ~75M at top standalone char)
    corp_multi_counts = sorted((cnt for w, cnt in corp_words.items() if len(w) >= 2), reverse=True)
    corp_word_scale = (520000.0 / corp_multi_counts[20]) if len(corp_multi_counts) > 20 else 60.0
    corp_standalone_char_max = max((cnt for w, cnt in corp_words.items() if len(w) == 1), default=1)
    corp_standalone_char_scale = 75000000.0 / max(1, corp_standalone_char_max)

    # 5. Assemble single-character entries using standalone IME frequencies (AOSP + segmented standalone tokens)
    #    rather than raw unsegmented compound counts, so bound morphemes (联/员/决/持) never drown out standalone chars (连/原/觉/吃).
    aosp_char_by_ch: dict[str, list[tuple[str, float]]] = collections.defaultdict(list)
    for ch, syl, f in aosp_chars:
        aosp_char_by_ch[ch].append((syl, f))

    c_chars = 0
    all_single_chars = set(char_all_pys.keys()) | set(aosp_char_by_ch.keys()) | set(hl_chars.keys()) | set(jb_chars.keys())
    for ch in all_single_chars:
        if not is_cjk_word(ch):
            continue
        aosp_list = aosp_char_by_ch.get(ch, [])
        aosp_sum = sum(f for _, f in aosp_list)
        corp_sa = int(round(corp_words.get(ch, 0) * corp_standalone_char_scale))
        if aosp_list and aosp_sum > 0:
            aosp_total = int(round(aosp_sum * 16.0))
            # Trust AOSP standalone IME frequency (75%) blended gently with segmented standalone modern corpus (25%)
            blended_total = int(round(0.75 * aosp_total + 0.25 * corp_sa)) if corp_sa > 0 else aosp_total
            for syl, f in aosp_list:
                share = f / aosp_sum
                eff = int(round(blended_total * share))
                if ch in set_8105:
                    eff = max(eff, 50)
                if add_entry(ch, [syl], max(eff, 1)):
                    c_chars += 1
        else:
            if ch in set_8105:
                fallback_total = max(
                    min(int(round(hl_chars.get(ch, 0) * 15.0)), 12000),
                    min(int(round(jb_chars.get(ch, 0) * 4.0)), 4000),
                    min(corp_sa, 30000),
                )
            else:
                # Non-8105 characters absent from AOSP (including rare jieba zg entries like 勪/岄)
                # remain searchable in the tail without displacing common GB/8105 characters.
                fallback_total = max(
                    min(hl_chars.get(ch, 0), 80),
                    min(jb_chars.get(ch, 0) // 10, 40),
                    min(corp_sa // 20, 120),
                )
            if fallback_total > 0 and ch in char_primary_py:
                if add_entry(ch, [char_primary_py[ch]], max(fallback_total, 50 if ch in set_8105 else 1)):
                    c_chars += 1

        # Guarantee every 8105 standard reading and extended Unicode-3.0 char is present
        unihan_pys = char_all_pys.get(ch, [])
        if unihan_pys:
            base_ref = char_best.get(ch, (0, ""))[0]
            for idx, syl in enumerate(unihan_pys):
                if (ch, (syl,)) not in entries:
                    if ch in set_8105:
                        f_fallback = max(200, int(base_ref * 0.20)) if idx == 0 else (40 if syl in per_unihan["kTGHZ2013.txt"].get(ch, []) else 5)
                    else:
                        f_fallback = 1
                    if add_entry(ch, [syl], f_fallback):
                        c_chars += 1

    # Ensure char_py_map uses authoritative primary Mandarin readings (kMandarin_8105 / kMandarin / AOSP)
    char_py_map = dict(char_primary_py)
    for ch, (_, sy) in char_best.items():
        if ch not in char_py_map:
            char_py_map[ch] = sy

    # 6. Assemble multi-character words with modern corpus blending
    c_aosp_w = 0
    for w, syls, f in aosp_words:
        if not is_bmp_cjk_word(w):
            continue
        prior = scale_aosp_word(f)
        if w in AOSP_DATED_CAPS:
            prior = min(prior, AOSP_DATED_CAPS[w])
        c_cnt = corp_words.get(w, 0)
        if c_cnt >= 3:
            c_scaled = int(round(c_cnt * corp_word_scale))
            if prior > 100000:
                eff = int(round(0.55 * c_scaled + 0.45 * prior))
            else:
                eff = max(prior, c_scaled)
        else:
            eff = prior
        if add_entry(w, list(syls), max(eff, 100)):
            c_aosp_w += 1
            phrase_sources.append((w, max(eff, 100)))

    def register_word(w: str, prior_f: int, allow_floor: int = 80) -> bool:
        if not is_bmp_cjk_word(w) or not (2 <= len(w) <= 8):
            return False
        syls = phrase_py_map.get(w)
        if syls is None:
            syls = annotate_word_pinyin(w, phrase_py_map, char_py_map)
        if not syls:
            return False
        c_cnt = corp_words.get(w, 0)
        if c_cnt >= 3:
            c_scaled = int(round(c_cnt * corp_word_scale))
            eff = max(prior_f, c_scaled)
        else:
            eff = prior_f
        eff = max(eff, allow_floor)
        if add_entry(w, list(syls), eff):
            phrase_sources.append((w, eff))
            return True
        return False

    c_hl = 0
    for w, f in hl_words.items():
        sc = int(round(f * 8.0))
        if w in HANLP_NEWS_CAPS:
            sc = min(sc, HANLP_NEWS_CAPS[w])
        floor = args.ext_floor if (f >= 15 and is_clean_fill_word(w, common_chars, 2, 6)) else FILL_FREQ_FLOOR
        if register_word(w, sc, floor):
            c_hl += 1

    c_jb = 0
    for w, f in jb_words.items():
        sc = int(round(f * 4.5))
        floor = args.ext_floor if (f >= 25 and is_clean_fill_word(w, common_chars, 2, 6)) else FILL_FREQ_FLOOR
        if register_word(w, sc, floor):
            c_jb += 1

    c_thu = 0
    for w, df, dom in thu_words:
        if dom in ("IT", "chengyu", "diming"):
            sc = min(3500, int(round(120 + 240 * math.log1p(df))))
            floor = args.ext_floor if (df >= 200 and is_clean_fill_word(w, common_chars, 2, 6)) else FILL_FREQ_FLOOR
        else:
            sc = min(600, int(round(90 + 70 * math.log1p(df))))
            floor = FILL_FREQ_FLOOR
        if register_word(w, sc, floor):
            c_thu += 1

    existing_words = {w for (w, _) in entries.keys()}
    c_hl_cust = 0
    for w, f, tag in hl_custom:
        if not is_clean_fill_word(w, common_chars, 2, 6):
            continue
        if tag in ("modern", "place", "custom"):
            floor = args.ext_floor if f >= 20 else FILL_FREQ_FLOOR
            sc = min(3200, max(floor, f * 10))
            if register_word(w, sc, floor):
                existing_words.add(w)
                c_hl_cust += 1
        elif w not in existing_words:
            if register_word(w, min(600, max(FILL_FREQ_FLOOR, f * 2)), FILL_FREQ_FLOOR):
                existing_words.add(w)
                c_hl_cust += 1

    c_jb_big = 0
    for w, f in jb_big.items():
        if w not in existing_words and is_clean_fill_word(w, common_chars, 2, 6):
            if register_word(w, min(1500, max(FILL_FREQ_FLOOR, f)), FILL_FREQ_FLOOR):
                existing_words.add(w)
                c_jb_big += 1

    c_occ = 0
    for w in occ_phrases:
        if w not in existing_words and is_clean_fill_word(w, common_chars, 2, 6):
            if register_word(w, FILL_FREQ_FLOOR, FILL_FREQ_FLOOR):
                existing_words.add(w)
                c_occ += 1

    # 7. Mine high-PMI modern 3..6 char collocations directly from Apache-2.0 Chinese corpora
    c_colloc = 0
    total_toks = sum(corp_words.values()) + 1.0
    BAD_COLLOC_START = set("的了着过吗呢吧啊呀哦嘛么")
    BAD_COLLOC_END = set("的着与及或而被把向从")
    for (a, b), cnt in corp_bi.items():
        if cnt < 18:
            continue
        joined = a + b
        if joined in existing_words or not is_clean_fill_word(joined, common_chars, 3, 6):
            continue
        if joined[0] in BAD_COLLOC_START or joined[-1] in BAD_COLLOC_END:
            continue
        ca = corp_words.get(a, 1)
        cb = corp_words.get(b, 1)
        pmi = math.log(max((cnt * total_toks) / (ca * cb), 1e-9))
        if pmi < 2.2 and cnt < 100:
            continue
        syls = phrase_py_map.get(joined) or annotate_word_pinyin(joined, phrase_py_map, char_py_map)
        if not syls:
            continue
        f_col = max(args.ext_floor, min(120000, int(round(cnt * corp_word_scale * 0.40))))
        if add_entry(joined, list(syls), f_col):
            existing_words.add(joined)
            phrase_sources.append((joined, f_col))
            c_colloc += 1

    # 8. Load original hand-curated supplement.dict.yaml (MITNC-1.0)
    csup = 0
    for w, py, f in sup_entries_raw:
        if add_entry(w, py, f):
            csup += 1
            if 2 <= len(w) <= 8:
                phrase_sources.append((w, f))

    n_repaired = repair_anomalous_freqs(entries)
    # Keep bidirectional lue/lve, nue/nve, and dei/de aliases in sync after frequency repair.
    for (word, syls), freq in list(entries.items()):
        emit_aliases(word, syls, freq)

    # Apply the same reviewed edits before calibration, bigram assignment and query mining.
    removed = set()
    blocked = set()
    edits = {}
    if args.cleanup:
        if __package__:
            from .clean_dicts import apply_edits, blocked_joins, read_edits
        else:
            from clean_dicts import apply_edits, blocked_joins, read_edits
        edits = read_edits(args.cleanup)
        removed = apply_edits(entries, edits, strict=False)
        blocked = blocked_joins(edits, removed)
        print(f"[dict] removed {len(removed)} reviewed words")

    print(
        f"[dict] loaded chars={c_chars} aosp_w={c_aosp_w} hanlp_core={c_hl} hanlp_cust={c_hl_cust} "
        f"jieba={c_jb} jieba_big={c_jb_big} thuocl={c_thu} opencc={c_occ} "
        f"corpus_colloc={c_colloc} supp={csup} repaired={n_repaired} "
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

    # 9a. Load Apache-2.0 HanLP CoreNatureDictionary.ngram.txt (2.93M real Chinese word-pair bigrams!)
    hl_ng_added = 0
    hl_ng_path = hanlp_dir / "CoreNatureDictionary.ngram.txt"
    if hl_ng_path.exists():
        with hl_ng_path.open("r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                parts = line.strip().split()
                if len(parts) < 2 or "@" not in parts[0] or "#" in parts[0] or not parts[1].isdigit():
                    continue
                w1, w2 = parts[0].split("@", 1)
                id1 = word_to_bid.get(w1)
                id2 = word_to_bid.get(w2)
                if id1 and id2:
                    c = int(parts[1])
                    wt = (c ** 0.55) * 1.2
                    bi_counts[(id1, id2)] += wt
                    unigram_left[id1] += wt
                    unigram_right[id2] += wt
                    hl_ng_added += 1
        print(f"[bigram] loaded {hl_ng_added:,} Apache-2.0 HanLP ngram edges")

    # 9b. Add modern sentence bigrams mined from Apache-2.0 corpora
    corp_bi_added = 0
    for (w1, w2), cnt in corp_bi.items():
        if cnt < 2:
            continue
        id1 = word_to_bid.get(w1)
        id2 = word_to_bid.get(w2)
        if id1 and id2:
            wt = (cnt ** 0.55) * 1.4
            bi_counts[(id1, id2)] += wt
            unigram_left[id1] += wt
            unigram_right[id2] += wt
            corp_bi_added += 1
    if corp_bi_added:
        print(f"[bigram] added {corp_bi_added:,} Apache-2.0 modern corpus sentence edges")

    # 9c. Mine word-level & char-level bigrams from clean permissive phrases
    for w, f in phrase_sources:
        if w in removed:
            continue
        wt = math.log1p(f)
        if len(w) == 2:
            id1 = word_to_bid.get(w[0])
            id2 = word_to_bid.get(w[1])
            if id1 and id2:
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
        if 2 <= len(w) <= 8:
            for i in range(len(w) - 1):
                id1 = word_to_bid.get(w[i])
                id2 = word_to_bid.get(w[i + 1])
                if id1 and id2:
                    bi_counts[(id1, id2)] += wt * 0.7
                    unigram_left[id1] += wt * 0.7
                    unigram_right[id2] += wt * 0.7

    # 9d. Optional: blend open sentence next-word bigrams/trigrams from IMCA (imecore_assoc.bin)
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
                    wt = min(35.0, sc / 100.0)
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
                    wt = min(28.0, sc / 120.0)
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

    # Score transitions by smoothed PMI (p_y^0.75 + Laplace damping) + conditional log-prob into [-360, 380].
    # This prevents rare hapaxes (cnt=2) from outscoring high-frequency everyday transitions like 我们->是/在/时/事.
    scored_edges = []
    for (id1, id2), cnt in bi_counts.items():
        if cnt < 2.0 or (blocked and vocab_ranked[id1 - 1][0] + vocab_ranked[id2 - 1][0] in blocked):
            continue
        p_xy = cnt / total_bi
        p_x = (unigram_left[id1] + 25.0) / total_bi
        p_y = (unigram_right[id2] + 40.0) / total_bi
        pmi = math.log(max(p_xy / (p_x * (p_y ** 0.75)), 1e-9))
        p_cond = cnt / (unigram_left[id1] + 25.0)
        # Higher strength => lower transition cost
        strength = 0.42 * pmi + 0.58 * (math.log(max(p_cond, 1e-9)) + 10.0)
        # Wider range so strong collocations overcome unigram gaps (e.g. 定 vs 订, 公司+人事 vs 认识).
        cost = int(round(340.0 - strength * 68.0))
        cost = max(-360, min(380, cost))
        scored_edges.append((cost, id1, id2, cnt))

    # Tiered per-prev reservation by frequency rank (id1=1 is most frequent) so reserved edges
    # stay strictly under args.max_bigrams and high-frequency words keep BOTH their top-PMI
    # collocations AND their highest-count everyday continuations (e.g. 我们->是/在/的/时/事/试).
    by_prev = collections.defaultdict(list)
    for edge in scored_edges:
        by_prev[edge[1]].append(edge)
    reserved = set()
    kept = []
    for id1 in sorted(by_prev.keys()):
        lst = by_prev[id1]
        if id1 <= 5000:
            k_cost, k_cnt = 48, 32
        elif id1 <= 30000:
            k_cost, k_cnt = 20, 8
        elif id1 <= 100000:
            k_cost, k_cnt = 8, 0
        else:
            k_cost, k_cnt = 3, 0
        lst.sort(key=lambda x: x[0])
        for cost, a, b, _ in lst[:k_cost]:
            key = (a, b)
            if key not in reserved:
                reserved.add(key)
                kept.append((cost, a, b))
        if k_cnt > 0:
            lst.sort(key=lambda x: -x[3])
            for cost, a, b, _ in lst[:k_cnt]:
                key = (a, b)
                if key not in reserved:
                    reserved.add(key)
                    kept.append((cost, a, b))
    scored_edges.sort(key=lambda x: x[0])
    for cost, a, b, _ in scored_edges:
        if len(kept) >= args.max_bigrams:
            break
        key = (a, b)
        if key in reserved:
            continue
        reserved.add(key)
        kept.append((cost, a, b))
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
    # Keep coverage out of frequency calibration, bigram assignment and training queries.
    # If an upstream has since added a reading, its original calibrated row wins.
    extra = []
    if args.coverage:
        if __package__:
            from .extend_dict import DEFAULT_RAW_COST, read_additions
        else:
            from extend_dict import DEFAULT_RAW_COST, read_additions
        extra = sorted(read_additions(pathlib.Path(args.coverage)).difference(entries))
        if any(key in edits or key[0] in removed for key in extra):
            raise ValueError("coverage conflicts with reviewed dictionary edits")
        print(f"[dict] reviewed coverage: {len(extra)} additional readings")
    dict_path = out_dir / "imecore_dict.bin"
    buf = bytearray()
    buf += struct.pack("<4sIII", b"IMCD", 1, len(syl_list), len(sorted_entries) + len(extra))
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

    for w, syls in extra:
        wb = w.encode("utf-8")
        buf += bytes([len(wb)]) + wb + bytes([len(syls)])
        for sy in syls:
            buf += struct.pack("<H", syl_to_id[sy])
        buf += struct.pack("<HI", DEFAULT_RAW_COST, word_to_bid.get(w, 0))

    with dict_path.open("wb") as f:
        f.write(buf)
    print(
        f"[dict] wrote raw IMCD v1 {dict_path} entries={len(sorted_entries) + len(extra)} "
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
        # Compatibility spellings remain usable, but are never positive labels.
        aliases = {key for key, edit in edits.items() if edit.keep_original}
        rng = random.Random(20261218)
        pool_2 = []
        pool_34 = []
        pool_long = []
        user_alt = []
        seen_py = {}
        # sorted_entries is already sorted descending by frequency, so the first entry per pinyin
        # is guaranteed to be the canonical highest-frequency target.
        for (w, syls), f in sorted_entries:
            if (w, syls) in aliases:
                continue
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
            if f < 20000 or (w, syls) in aliases:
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
                if py not in seen_synth_py and py not in seen_py and a[0] + b[0] not in removed:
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
