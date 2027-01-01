"""Tests for the public dictionary addition policy."""

import unittest

if __package__:
    from .entry_filter import BASE_SYLLABLES, noise_reason, reason
else:
    from entry_filter import BASE_SYLLABLES, noise_reason, reason


class EntryFilterTests(unittest.TestCase):
    def test_normalized_entries(self):
        self.assertEqual(len(BASE_SYLLABLES), 417)
        for word, reading in (
            ("啊", "a"),
            ("嗯", "hm"),
            ("旅客", "lv ke"),
            ("龘", "da"),
            ("高高兴兴", "gao gao xing xing"),
            ("一心一意", "yi xin yi yi"),
            ("研究研究", "yan jiu yan jiu"),
            ("哈哈大笑", "ha ha da xiao"),
        ):
            with self.subTest(word=word):
                self.assertIsNone(reason(word, tuple(reading.split())))

    def test_shape_and_readings(self):
        word = "一二三四五六七八九十百千万亿兆上下左右东西南"
        self.assertEqual(len(word), 22)
        self.assertIsNone(reason(word, ("yi",) * 22))
        self.assertEqual(reason(word + "北", ("yi",) * 23), "length")
        self.assertEqual(reason("", ()), "length")
        for bad in ("中A", "中１", "中·", "中 ", "中\u200b", "中\U00020000"):
            with self.subTest(bad=bad):
                self.assertEqual(reason(bad, ("zhong", "a")), "script")
        self.assertEqual(reason("北京", ("bei",)), "syllable_count")
        self.assertEqual(reason("北京", ("bei", "jing", "er")), "syllable_count")
        for syllable in ("", "Bei", "běi", "bei3", "bei jing", "zzz"):
            with self.subTest(syllable=syllable):
                self.assertEqual(reason("北京", (syllable, "jing")), "syllable")

    def test_noise_codes(self):
        for code, words in (
            ("char_run", ("啊啊啊啊啊", "哈哈哈", "好好好", "你你你说")),
            ("particles", ("嗯啊哦", "啊呀哇啦", "好的啊哈嘿")),
            ("phrase_loop", ("你好你好你好", "刷屏刷屏刷屏呀", "测试词测试词")),
            ("mojibake", ("锟斤拷", "娴嬭瘯")),
            ("fragment", ("会更", "早上八", "四是")),
        ):
            for word in words:
                with self.subTest(word=word):
                    self.assertEqual(noise_reason(word), code)
                    self.assertEqual(reason(word, ("a",) * len(word)), code)

    def test_content_is_separate_from_text_noise(self):
        for code, words in (
            ("abuse", ("滚蛋", "你去死吧", "傻逼", "王八蛋")),
            ("porn", ("成人视频", "免费黄色网站", "色情视频下载")),
            ("gambling", ("赌博网站", "网络博彩平台", "注册送彩金")),
            ("promotion", ("加微信领红包", "刷单返现", "高价回收银行卡")),
        ):
            for word in words:
                with self.subTest(word=word):
                    self.assertIsNone(noise_reason(word))
                    self.assertEqual(reason(word, ("a",) * len(word)), code)

    def test_ordinary_usage_is_retained(self):
        for word in (
            "哈哈",
            "哇哈哈集团",
            "哼哼哈哈",
            "哩哩啦啦",
            "马马虎虎",
            "念念不忘",
            "千千万万",
            "彼此彼此",
            "一点儿一点儿",
            "一九九九年",
            "二零零零年",
            "恶心",
            "神经病学",
            "心理健康",
            "性教育",
            "乳腺癌",
            "生殖系统",
            "成人教育",
            "黄色预警",
            "反色情",
            "举报色情网站",
            "预防自杀",
            "疫情",
            "大小",
            "介绍",
            "打击赌博平台",
            "体育彩票",
            "博彩业",
            "银行卡",
            "登录微信",
            "刷单返现诈骗",
        ):
            with self.subTest(word=word):
                self.assertIsNone(reason(word, ("a",) * len(word)))


if __name__ == "__main__":
    unittest.main()
