#!/usr/bin/env python3
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""Tests for write_compat.py."""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("write_compat.py")
TABLE = """| Case | Last result | Date | Notes |
|---|---|---|---|
| Passed `case` | pass | 2026-10-14 | by hand |
| Failed case | fail | 2026-10-14 | broke |
| Open case | not run | - | never |
"""


def write(rows, **env):
    with tempfile.TemporaryDirectory() as d:
        doc = Path(d) / "COMPATIBILITY.md"
        doc.write_text(TABLE)
        clean = {k: v for k, v in os.environ.items() if k != "KAIRON_COMPAT_DOWNGRADE"}
        p = subprocess.run(
            [sys.executable, str(SCRIPT), str(doc), "2026-12-01"],
            input="".join("\t".join(r) + "\n" for r in rows),
            text=True, capture_output=True, env={**clean, **env},
        )
        return p, doc.read_text()


class WriteCompatTest(unittest.TestCase):
    def test_not_run_keeps_a_pass(self):
        p, out = write([("Passed case", "not run", "no account")])
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(out, TABLE)
        self.assertIn("kept the pass dated 2026-10-14", p.stdout)

    def test_downgrade_on_purpose(self):
        _, out = write([("Passed case", "not run", "withdrawn")], KAIRON_COMPAT_DOWNGRADE="1")
        self.assertIn("| Passed `case` | not run | 2026-12-01 | withdrawn |", out)

    def test_pass_and_fail_replace(self):
        _, out = write([("Passed case", "fail", "regressed"), ("Failed case", "pass", "fixed"),
                        ("Open case", "not run", "still no host")])
        self.assertIn("| Passed `case` | fail | 2026-12-01 | regressed |", out)
        self.assertIn("| Failed case | pass | 2026-12-01 | fixed |", out)
        self.assertIn("| Open case | not run | 2026-12-01 | still no host |", out)

    def test_not_run_replaces_a_fail(self):
        _, out = write([("Failed case", "not run", "no host")])
        self.assertIn("| Failed case | not run | 2026-12-01 | no host |", out)

    def test_unknown_title_is_an_error(self):
        p, out = write([("Missing case", "pass", "x")])
        self.assertEqual(p.returncode, 1)
        self.assertEqual(out, TABLE)


if __name__ == "__main__":
    unittest.main()
