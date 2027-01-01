"""Offline regression checks for reviewed edits, training and public assets."""

import tempfile
import unittest
from pathlib import Path

if __package__:
    from . import clean_dicts as clean
else:
    import clean_dicts as clean


class CleanupTests(unittest.TestCase):
    def test_precise_edits_and_aliases(self):
        entries = {
            ("乐器", ("yue", "pu")): (1400, 4),
            ("乐器", ("yue", "qi")): (1000, 4),
            ("你怎么", ("ni", "zen", "mo")): (1300, 2),
            ("长视频", ("zhang", "shi", "pin")): (1600, 0),
            ("啊啊啊", ("a",) * 3): (1600, 8),
            ("二零零零年", ("er", "ling", "ling", "ling", "nian")): (1627, 0),
        }
        edits = {k: e for k, e in clean.read_edits().items() if k in entries}
        self.assertEqual(len(edits), 4)
        removed = clean.apply_edits(entries, edits, strict=True)
        self.assertEqual(removed, {"啊啊啊"})
        self.assertNotIn(("乐器", ("yue", "pu")), entries)
        self.assertEqual(entries["乐器", ("yue", "qi")], (1000, 4))
        self.assertEqual(entries["长视频", ("chang", "shi", "pin")], (1600, 0))
        for last in ("me", "mo"):
            self.assertEqual(entries["你怎么", ("ni", "zen", last)], (1300, 2))
        self.assertEqual(len(entries), 5)
        with self.assertRaisesRegex(ValueError, "missing"):
            clean.apply_edits(entries, edits, strict=True)
        self.assertFalse(clean.apply_edits(entries, edits, strict=False))

    def test_bad_edits_fail_closed(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "edits.tsv"
            header = "word\tpinyin\treplacement\treason\n"
            valid = "乐器\tyue pu\tyue qi\ttest\n"
            for body in (
                "",
                valid + valid,
                valid + "乐器\tyue qi\t-\ttest\n",
                "乐器\tyue pu\tqi\ttest\n",
                "乐器\tyue pu\t+bogus qi\ttest\n",
                "乐器\tyue pu\t+yue pu\ttest\n",
                "你\tni\t-\ttest\n",
            ):
                path.write_text(header + body, encoding="utf-8")
                with self.subTest(body=body), self.assertRaises(ValueError):
                    clean.read_edits(path)

    def test_association_prunes_spam_not_legitimate_splits(self):
        removed = {"啊啊啊", "出现了一"}
        blocked = clean.blocked_joins(clean.read_edits(), removed)
        self.assertEqual(blocked, {"啊啊啊"})
        bi = {"啊啊": {"啊": 9, "好": 5}, "出现了": {"一": 3}, "啊啊啊": {"好": 3}}
        tri = {("啊", "啊"): {"啊": 3}, ("看", "见"): {"了": 7, "出现了一": 8}}
        clean.prune_assoc_scores(bi, tri, removed, blocked)
        self.assertEqual(bi, {"啊啊": {"好": 5}, "出现了": {"一": 3}})
        self.assertEqual(tri, {("看", "见"): {"了": 7}})

    def test_binary_reflects_all_reviewed_changes(self):
        edits = clean.read_edits()
        root = clean.extend_dict.ROOT / "dicts"
        additions = clean.extend_dict.read_additions(root / "coverage.tsv")
        missing = additions.copy()
        absent = set()
        for key, edit in edits.items():
            if edit.keep_original:
                missing.add(key)
            else:
                absent.add(key)
            if edit.reading:
                missing.add((key[0], edit.reading))
        self.assertFalse(additions & edits.keys())
        for w, p, _, _ in clean.extend_dict.read_v2(root / clean.LEX):
            key = w, p
            if key in absent:
                self.fail(f"retired key still present: {key}")
            missing.discard(key)
        self.assertEqual(len(missing), 0, sorted(missing)[:3])


if __name__ == "__main__":
    unittest.main()
