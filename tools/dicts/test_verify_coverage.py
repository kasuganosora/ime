"""Offline tests for public word, reading and source-line verification."""

import hashlib
from io import BytesIO
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

if __package__:
    from . import verify_coverage as coverage
else:
    import verify_coverage as coverage


NGRAM = "HanLP/data/dictionary/CoreNatureDictionary.ngram.txt"
OVERWRITE = "phrase-pinyin-data/overwrite.txt"


class CoverageTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.tsv = self.root / "coverage.tsv"
        chars = {
            "强": "qiáng,jiàng",
            "烈": "liè",
            "地": "dì,de",
            "震": "zhèn",
            "真": "zhēn",
            "实": "shí",
            "址": "zhǐ",
            "轻": "qīng",
            "微": "wēi",
            "森": "sēn",
            "林": "lín",
            "防": "fáng",
            "火": "huǒ",
            "山": "shān",
        }
        readings = "".join(f"U+{ord(c):04X}: {py}\n" for c, py in chars.items())
        files = {
            "pinyin-data/kMandarin_8105.txt": readings,
            "pinyin-data/kTGHZ2013.txt": readings,
            OVERWRITE: "# Verified phrase\n银行: yín háng\n",
            "phrase-pinyin-data/pinyin.txt": "银行: yín xíng\n",
            "phrase-pinyin-data/di.txt": (
                "强烈地: qiáng liè de\n真实地: zhēn shí de\n轻微地: qīng wēi de\n"
            ),
            "HanLP/data/dictionary/pinyin/pinyin.txt": (
                "地震=di4,zhen4\n强烈=qiang2,lie4\n真实=zhen1,shi2\n"
                "地址=di4,zhi3\n轻微=qing1,wei1\n"
            ),
            "HanLP/data/dictionary/CoreNatureDictionary.txt": (
                "强烈 a 50 d 1\n地震 n 10\n森林 n 10\n防火 vn 10\n山林 n 10\n"
                "真实 a 10\n地址 n 10\n轻微 a 10\n"
            ),
            # Independent mass makes the 18-count pairs pass the PMI cutoff.
            NGRAM: (
                "其他@内容 6000\n强烈@地震 18\n森林@防火 18\n山林@防火 17\n"
                "真实@地址 18\n轻微@地震 18\n"
            ),
            "jieba/jieba/dict.txt": "银行 12 n\n",
            "THUOCL/data/THUOCL_IT.txt": "山火 60\n",
            "OpenCC/data/dictionary/TSCharacters.txt": "銀\t银\n",
        }
        tables = {}
        for name, content in files.items():
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            data = content.encode("utf-8")
            path.write_bytes(data)
            folder, rel = name.split("/", 1)
            table = tables.setdefault(
                folder, {"repo": "test/local", "commit": "0" * 40, "files": {}}
            )
            table["files"][rel] = hashlib.sha256(data).hexdigest()
        registry = patch.object(coverage, "TABLES", tables)
        registry.start()
        self.addCleanup(registry.stop)

    def verify(self, *rows):
        content = "word\tpinyin\tsource\n" + "".join(f"{row}\n" for row in rows)
        self.tsv.write_text(content, encoding="utf-8")
        return coverage.verify(self.tsv, self.root)

    def test_annotated_prefers_longest_phrase_and_requires_unambiguous_fallback(self):
        primary = {"行": "xing", "卡": "ka", "家": "jia", "山": "shan"}
        standard = {"行": ["xing", "hang"], "卡": ["qia"], "山": ["shan"]}
        phrases = {"银行": ("yin", "hang"), "银行家": ("yin", "hang", "jia")}
        self.assertEqual(
            coverage.annotated("银行家", phrases, primary, standard),
            ("yin", "hang", "jia"),
        )
        self.assertEqual(
            coverage.annotated("山", phrases, primary, standard), ("shan",)
        )
        for word in ("行", "卡", "家", "水"):
            with self.subTest(word=word):
                self.assertIsNone(coverage.annotated(word, phrases, primary, standard))

    def test_checks_source_bytes_offline_and_rejects_modified_cache(self):
        with patch.object(coverage, "urlopen") as fetch:
            coverage.check_sources(self.root)
            (self.root / OVERWRITE).write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "digest mismatch"):
                coverage.check_sources(self.root, fetch=True)
            fetch.assert_not_called()

    def test_failed_download_digest_never_enters_cache(self):
        path = self.root / NGRAM
        path.unlink()
        with patch.object(coverage, "urlopen", return_value=BytesIO(b"tampered")):
            with self.assertRaisesRegex(ValueError, "unexpected upstream bytes"):
                coverage.check_sources(self.root, fetch=True)
        self.assertFalse(path.exists())

    def test_reconstructs_words_phrases_and_collocations(self):
        self.assertEqual(
            self.verify(
                "山火\tshan huo\tTHUOCL/data/THUOCL_IT.txt:1",
                f"森林防火\tsen lin fang huo\t{NGRAM}:3",
                f"银行\tyin hang\t{OVERWRITE}:2",
            ),
            3,
        )

    def test_rejects_forged_reading_source_line_or_weak_collocation(self):
        for row in (
            f"银行\tyin xing\t{OVERWRITE}:2",
            f"银行\tyin hang\t{OVERWRITE}:1",
            "银行\tyin hang\tjieba/jieba/dict.txt:1",
            "山水\tshan shui\tTHUOCL/data/THUOCL_IT.txt:1",
            f"山林防火\tshan lin fang huo\t{NGRAM}:4",
        ):
            with (
                self.subTest(row=row),
                self.assertRaisesRegex(ValueError, "unverified"),
            ):
                self.verify(row)

    def test_reviewed_pairs_keep_independently_attested_token_readings(self):
        # The longer matches 强烈地 and 真实地 would turn 地 into a particle.
        for word, reading, line in (
            ("强烈地震", "qiang lie di zhen", 2),
            ("真实地址", "zhen shi di zhi", 5),
        ):
            with self.subTest(word=word):
                row = f"{word}\t{reading}\t{NGRAM}:{line}"
                self.assertEqual(self.verify(row), 1)
                with self.assertRaisesRegex(ValueError, "unverified"):
                    self.verify(row.replace(" di ", " de "))

    def test_reviewed_boundary_still_requires_independent_noun_evidence(self):
        # Even an unambiguous single-character fallback cannot certify the noun.
        standard = self.root / "pinyin-data/kTGHZ2013.txt"
        standard.write_text(
            standard.read_text(encoding="utf-8").replace("dì,de", "dì"),
            encoding="utf-8",
        )
        phrases = self.root / "HanLP/data/dictionary/pinyin/pinyin.txt"
        for noun in ("", "地震=de5,zhen4\n"):
            with self.subTest(noun=noun):
                phrases.write_text("强烈=qiang2,lie4\n" + noun, encoding="utf-8")
                self.assertEqual(coverage.evidence(self.root, {"强烈地震"}), {})

    def test_other_cross_boundary_conflicts_are_rejected(self):
        # A similar pair clears both frequency and POS checks, but has
        # no reviewed exception. Neither reading should be admitted.
        words = {"轻微地震"}
        self.assertEqual(
            list(
                coverage._collocations(
                    self.root / NGRAM, words, coverage._tags(self.root)
                )
            ),
            [("轻微地震", 6, "轻微", "地震")],
        )
        self.assertEqual(coverage.evidence(self.root, words), {})
        for syllable in ("di", "de"):
            with (
                self.subTest(syllable=syllable),
                self.assertRaisesRegex(ValueError, "unverified"),
            ):
                self.verify(f"轻微地震\tqing wei {syllable} zhen\t{NGRAM}:6")


if __name__ == "__main__":
    unittest.main()
