import hashlib
from pathlib import Path
import struct
import subprocess
import tempfile
import unittest
from unittest.mock import patch

if __package__:
    from . import extend_dict as ext
else:
    import extend_dict as ext


class ExtendTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        dist = ext.ROOT / "dist"
        dist.mkdir(exist_ok=True)
        work = tempfile.TemporaryDirectory(dir=dist)
        cls.addClassCleanup(work.cleanup)
        cls.root = Path(work.name)
        cls.base = cls.root / "base.bin"
        cls.original = {
            ("行", ("xing",)): (1200, 70000),
            ("银行", ("yin", "hang")): (750, 2),
            ("重", ("zhong",)): (650, 3),
            ("重", ("chong",)): (1234, 3),
            ("阿", ("a",)): (1777, 0),
        }
        src = cls.root / "base.v1"
        ext._write_v1(src, cls.original)
        subprocess.run(
            [
                "go",
                "run",
                "./cmd/dicts-compile",
                "-in",
                str(src),
                "-out",
                str(cls.base),
            ],
            cwd=ext.ROOT,
            check=True,
            stdout=subprocess.DEVNULL,
        )
        cls.data = cls.base.read_bytes()

    def tsv(self, rows):
        path = self.root / "add.tsv"
        path.write_text("word\tpinyin\tsource\n" + rows, encoding="utf-8")
        return path

    def test_recompile_keeps_every_original_row_and_id(self):
        out = self.root / "expanded.bin"
        tsv = self.tsv("行\thang\tdoc-1\n重庆\tchong qing\tdoc-2\n")
        result = ext.extend(self.base, tsv, out)
        actual = {(w, p): (c, b) for w, p, c, b in ext.read_v2(out)}
        self.assertEqual(
            actual,
            {
                **self.original,
                ("行", ("hang",)): (1667, 70000),
                ("重庆", ("chong", "qing")): (1667, 0),
            },
        )
        self.assertEqual(result["entries"], len(actual))
        self.assertEqual(result["added_entries"], 2)
        self.assertEqual(result["sha256"], hashlib.sha256(out.read_bytes()).hexdigest())
        self.assertEqual(self.base.read_bytes(), self.data)

    def test_one_two_and_three_byte_ids(self):
        syllables = tuple(range(510))
        data = bytes([253, 254, 0, 254, 254, 255, 253, 1])
        self.assertEqual(
            ext._decode_reading(data, 0, 4, syllables), (253, 254, 508, 509)
        )
        self.assertEqual(ext._decode_reading(b"", 509, 1, syllables), (509,))

    def test_input_order_is_irrelevant_and_cost_only_applies_to_new_keys(self):
        rows = ["重行\tchong xing\ttest-1", "行\thang\ttest-2"]
        digests = []
        for i, order in enumerate((rows, rows[::-1])):
            out = self.root / f"replay-{i}.bin"
            result = ext.extend(self.base, self.tsv("\n".join(order)), out, 1800)
            digests.append(result["sha256"])
            for word, reading, cost, bid in ext.read_v2(out):
                if (word, reading) not in self.original:
                    self.assertEqual(cost, 1800)
                else:
                    self.assertEqual((cost, bid), self.original[word, reading])
        self.assertEqual(digests[0], digests[1])

    def test_reject_bad_header_or_lexical_row(self):
        path = self.root / "broken.bin"
        entries = struct.unpack_from("<Q", self.data, 64 + 3 * 16)[0]
        for offset in (0, 48, entries + 7):
            data = bytearray(self.data)
            data[offset] = 0 if offset == entries + 7 else data[offset] ^ 1
            path.write_bytes(data)
            with self.assertRaises(ValueError):
                list(ext.read_v2(path))
        data = bytearray(self.data)
        data[entries + 4 : entries + 7] = b"\xff" * 3
        path.write_bytes(data)
        with self.assertRaisesRegex(ValueError, "reading"):
            list(ext.read_v2(path))

    def test_reject_invalid_or_duplicate_additions(self):
        out = self.root / "invalid.bin"
        for rows in (
            "",
            "行\txing\tid",
            "行\thang\t",
            "行\thang\ta\n行\thang\tb",
            "行\tbadpy\tid",
            "啊啊啊啊啊\ta a a a a\tid",
            "需要\txu\tid",
            "行\thang\tid\textra",
            "重庆\tchong  qing\tid",
            "词" * 86 + "\tci\tid",
            "词\t" + "ci " * 32 + "ci\tid",
        ):
            with self.subTest(rows=rows), self.assertRaises(ValueError):
                ext.extend(self.base, self.tsv(rows), out)
        self.assertFalse(out.exists())

    def test_refuse_overwrite_and_bad_cost(self):
        tsv = self.tsv("行\thang\tid")
        with self.assertRaises(FileExistsError):
            ext.extend(self.base, tsv, self.base)
        with self.assertRaises(ValueError):
            ext.extend(self.base, tsv, self.root / "invalid.bin", 0)
        self.assertEqual(self.base.read_bytes(), self.data)

    def test_reject_changed_or_missing_compiled_rows_before_publish(self):
        out = self.root / "bad-compile.bin"
        tsv = self.tsv("行\thang\tid")
        for corrupt in (True, False):

            def fake_compile(cmd, **kwargs):
                data = bytearray(self.data)
                if corrupt:
                    first = struct.unpack_from("<Q", data, 64 + 3 * 16)[0]
                    data[first + 11] ^= 1  # Change the raw cost.
                Path(cmd[cmd.index("-out") + 1]).write_bytes(data)

            with patch.object(ext.subprocess, "run", side_effect=fake_compile):
                with self.assertRaisesRegex(
                    ValueError, "changed" if corrupt else "dropped"
                ):
                    ext.extend(self.base, tsv, out)
            self.assertFalse(out.exists())
