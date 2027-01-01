"""Synthetic regression tests for the optional public evidence builder."""

import importlib.util
import struct
import tempfile
import unittest
from collections import Counter
from pathlib import Path

if importlib.util.find_spec("numpy"):
    if __package__:
        from . import assoc_recall as recall
        from . import assoc_protect
    else:
        import assoc_recall as recall
        import assoc_protect


@unittest.skipUnless(
    importlib.util.find_spec("numpy"), "optional NumPy build dependency"
)
class TestAssociationRecall(unittest.TestCase):
    def test_safety_and_single_tokens(self):
        for word in (
            "啊啊啊啊啊",
            "色情网站",
            "扫码",
            "哈哈哈哈",
            "网址",
            "？？？",
            "上图",
        ):
            self.assertFalse(recall.word_safe(word), word)
        self.assertFalse(recall.safe_pair("天气", "天气", {}, set(), True))
        self.assertFalse(recall.safe_pair("事情", "后", {}, set()))
        self.assertTrue(recall.safe_pair("事情", "后", {}, set(), True))
        self.assertFalse(recall.safe_pair("事情", "后", {}, {"事情后"}, True))
        self.assertFalse(recall.safe_pair("今天后", "后", {}, set(), True))
        self.assertIn("后", recall.standalone_words())
        self.assertNotIn("啊", recall.standalone_words())

    def test_optional_flag_and_roundtrip(self):
        with tempfile.TemporaryDirectory() as temp:
            for flag in [False, True]:
                path = Path(temp) / f"{flag}.bin"
                rows = {"天气": {"不错": 12, "很好": 13}, "工作": {"后": 21}}
                tri = {("今天", "天气"): [("很好", 34)]}
                answer = recall.write(path, rows, tri, attested=flag)
                flags = struct.unpack_from("<I", path.read_bytes(), 28)[0]
                self.assertEqual(flags, 3 if flag else 1)
                self.assertEqual(answer["bigram"], 3)
                self.assertEqual(answer["trigram"], 1)
                with self.assertRaises(FileExistsError):
                    recall.write(path, rows, tri)

    def test_protection_uses_public_prior(self):
        current = [(w, 2400 - j * 10) for j, w in enumerate("甲乙丙丁戊己庚辛")]
        counts = Counter()
        cost = {"软件开发": 1300}
        plain = assoc_protect.protect("软件", [], current, cost, 8, counts)
        self.assertNotIn("开发", plain)
        updated = assoc_protect.protect(
            "软件", [("开发", 1800)], current, cost, 8, counts
        )
        self.assertIn("开发", list(updated)[:6])
        self.assertEqual(counts["compound"], 1)
        self.assertEqual(len(updated), 8)
        plural = assoc_protect.protect(
            "我", [("们", 4500), ("在", 2000)], current, {}, 8, counts
        )
        self.assertEqual(next(iter(plural)), "们")
        self.assertEqual(counts["plural"], 1)

    def test_zero_lookup_and_exact_alignment(self):
        import numpy as np

        table = np.asarray([(5, 7), (13, 12)], dtype=recall.COUNT)
        self.assertEqual(
            recall.values(
                table, np.array([0, 1, 5, 6, 13, 14], dtype=np.uint64)
            ).tolist(),
            [0, 0, 7, 0, 12, 0],
        )


if __name__ == "__main__":
    unittest.main()
