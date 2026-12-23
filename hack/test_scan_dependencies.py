# MIT License
#
# Copyright (c) 2026 Advanced Micro Devices, Inc.
#
# Permission is hereby granted, free of charge, to any person obtaining a copy
# of this software and associated documentation files (the "Software"), to deal
# in the Software without restriction, including without limitation the rights
# to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
# copies of the Software, and to permit persons to whom the Software is
# furnished to do so, subject to the following conditions:
#
# The above copyright notice and this permission notice shall be included in all
# copies or substantial portions of the Software.
#
# THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
# IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
# FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
# AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
# LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
# OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
# SOFTWARE.

"""Checks how hack/scan-dependencies.py filters OSV-Scanner's JSON report."""

import importlib.util
import unittest
from pathlib import Path


spec = importlib.util.spec_from_file_location(
    "scan_dependencies", Path(__file__).with_name("scan-dependencies.py")
)
scanner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(scanner)


def group(vuln_id, max_severity, called=None):
    """An advisory group as OSV-Scanner 2.x writes it; called=None means no call analysis."""
    entry = {"ids": [vuln_id], "aliases": [vuln_id], "max_severity": max_severity}
    if called is not None:
        entry["experimental_analysis"] = {vuln_id: {"called": called, "unimportant": False}}
    return entry


def report(*groups):
    return {
        "results": [
            {
                "source": {"path": "go.mod", "type": "lockfile"},
                "packages": [
                    {
                        "package": {"name": "golang.org/x/crypto", "version": "0.49.0", "ecosystem": "Go"},
                        "groups": list(groups),
                    }
                ],
            }
        ]
    }


class CriticalFindingsTest(unittest.TestCase):
    def test_critical_not_called_is_left_out(self):
        findings, unreached = scanner.critical_findings(report(group("GO-2026-0001", "9.8", called=False)))
        self.assertEqual(findings, [])
        self.assertEqual(unreached, 1)

    def test_critical_called_is_listed(self):
        findings, unreached = scanner.critical_findings(report(group("GO-2026-0002", "9.8", called=True)))
        self.assertEqual([f["ids"] for f in findings], ["GO-2026-0002"])
        self.assertEqual(unreached, 0)

    def test_critical_without_call_analysis_is_listed(self):
        findings, unreached = scanner.critical_findings(report(group("GO-2026-0003", "9.9")))
        self.assertEqual([f["ids"] for f in findings], ["GO-2026-0003"])
        self.assertEqual(unreached, 0)

    def test_below_critical_or_unscored_is_ignored(self):
        findings, unreached = scanner.critical_findings(
            report(group("GO-2026-0004", "8.9", called=True), group("GO-2026-0005", ""))
        )
        self.assertEqual(findings, [])
        self.assertEqual(unreached, 0)


if __name__ == "__main__":
    unittest.main()
