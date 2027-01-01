"""Conservative checks for additions to the public Chinese dictionary."""

from __future__ import annotations

import re

if __package__:
    from .build_dicts import BASE_SYLLABLES, is_numeral_junk_word
else:  # Invoked by a script in tools/dicts.
    from build_dicts import BASE_SYLLABLES, is_numeral_junk_word


_HAN = re.compile(r"[\u4e00-\u9fff]+")
_TRIPLE = re.compile(r"(.)\1\1")
_YEAR = re.compile(r"[一二][零一二三四五六七八九]{3}年")
_PARTICLES = re.compile(r"[啊呀哎诶唉哇哦喔噢哟啦嘞嘛呐嗷嗯嘿哈呵吧呢吗哒哼]{3,}")
_LOOP = re.compile(r"(.{2,7})\1\1")
_DUPLICATE = re.compile(r"(.{3,11})\1")
_REDUPLICATIONS = frozenset(
    {
        "一小撮一小撮",
        "一点儿一点儿",
        "一部分一部分",
        "一点点一点点",
    }
)

# Selected incomplete tails from build_assoc.py and core/assoc.go. Many terms
# unsuitable for unsolicited predictions are ordinary words in typed Chinese.
_FRAGMENTS = frozenset(
    {
        "会更",
        "就可",
        "您对",
        "有雨滴",
        "早上八",
        "库的",
        "解到",
        "还更",
        "也更",
        "就更",
    }
)


def noise_reason(word: str) -> str | None:
    """Check text for spam-like repetition, encoding damage and broken phrases."""
    if len(word) >= 3:
        if _TRIPLE.search(word) and not _YEAR.fullmatch(word):
            return "char_run"
        if _PARTICLES.search(word) and word not in {
            "哇哈哈",
            "哇哈哈集团",
            "哇啦哇啦",
            "哼哼哈哈",
        }:
            return "particles"
        # Keep ordinary two-syllable reduplication such as 研究研究.
        if (
            len(word) >= 6
            and word not in _REDUPLICATIONS
            and (_LOOP.search(word) or _DUPLICATE.fullmatch(word))
        ):
            return "phrase_loop"
        if "锟斤拷" in word or "娴嬭瘯" in word:
            return "mojibake"
    if word in _FRAGMENTS or is_numeral_junk_word(word):
        return "fragment"
    return None


# Prefer explicit phrases and combinations. A single medical, financial or
# anatomical term does not establish abusive or promotional intent.
_INSULT = re.compile(
    r"傻[逼屄]|[操艹肏草][你他她]妈|[去滚]你妈|他妈的|"
    r"狗娘养的|王八(?:羔子|蛋)|去死吧|你全家死光"
)
_ADULT = re.compile(
    r"(?:免费|高清|在线|最新|国产|日韩|欧美|午夜|精品){0,2}"
    r"(?:(?:色情|情色|成人|黄色)(?:视频|网站|影片|电影|小说|直播|影院|图片|资源|漫画)|"
    r"(?:无码|激情|性爱)(?:色情|视频|自拍|电影|直播)|"
    r"免费看片|裸聊交友|上门约炮|招嫖信息|黄片|色情片)"
    r"(?:网|网站|下载|大全|合集|地址|导航|入口|在线观看|免费看)?"
)
_GAMBLING = re.compile(
    r"(?:澳门|网络|网上|在线|线上|真人|手机|正规|体育){0,2}"
    r"(?:(?:赌博|博彩|赌场|棋牌|彩票|六合彩)(?:平台|网站|网址|开户|代理|下注|返利|充值|投注)|"
    r"真人荷官|(?:彩票|六合彩)(?:必中|包中|内幕|稳赚)|(?:开户|注册|充值)送彩金)"
    r"(?:注册|入口|下载|官网|网址|推荐|开户|平台|在线发牌)?"
)
_PROMOTION = re.compile(
    r"(?:加我?微信|扫码|进群|加群)(?:领红包|领福利|领现金|赚钱|兼职|返现|免费领)|"
    r"(?:刷单|刷好评)(?:返现|赚钱|兼职|日结)|"
    r"(?:高价收购|高价回收)(?:银行卡|手机卡)|代开增值税发票"
)


def reason(word: str, syllables: tuple[str, ...]) -> str | None:
    """Return the first exclusion code, or None for a usable normalized entry."""
    if not 1 <= len(word) <= 22:
        return "length"
    if not _HAN.fullmatch(word):
        return "script"
    if len(syllables) != len(word):
        return "syllable_count"
    if any(s not in BASE_SYLLABLES for s in syllables):
        return "syllable"
    noise = noise_reason(word)
    if noise:
        return noise
    if word in {"妈的", "滚蛋", "去死", "混蛋", "你妈的", "狗东西"} or _INSULT.search(
        word
    ):
        return "abuse"
    if _ADULT.fullmatch(word):
        return "porn"
    if _GAMBLING.fullmatch(word):
        return "gambling"
    if _PROMOTION.fullmatch(word):
        return "promotion"
    return None
