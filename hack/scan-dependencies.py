#!/usr/bin/env python3
"""Report critical vulnerabilities in the repository's pinned dependencies.

Runs OSV-Scanner over the tracked go.mod and requirements*.txt files and
prints the findings whose CVSS score is critical (9.0 or higher). OSV-Scanner
has no severity filter of its own, so the filter is applied to its JSON output.

For Go modules, OSV-Scanner's call analysis says whether the code reaches the
vulnerable function. A finding it marks as not called is left out. The
analysis compiles the modules; SCAN_CALL_ANALYSIS= (empty) skips it, and every
critical advisory in a dependency is then listed.

An advisory without a CVSS score can't be rated critical. Its ID is printed, but
it never fails the run.

Exit status: 0 when the scan ran, also with findings; 1 with findings when
SCAN_FAIL_ON_CRITICAL=1; 2 when the scan itself failed. On GitHub Actions each
finding is also an annotation: an error when it fails the run, else a warning.
"""

import json
import os
import re
import subprocess
import sys
import tempfile

CRITICAL = 9.0
DEPENDENCY_FILE = re.compile(r"(^|/)(go\.mod|requirements[^/]*\.txt)$")
# OSV-Scanner exits 1 when it finds any vulnerability; other codes are errors.
OSV_FOUND_VULNERABILITIES = 1


def dependency_files():
    tracked = subprocess.run(
        ["git", "ls-files"], check=True, capture_output=True, text=True
    ).stdout.splitlines()
    return [path for path in tracked if DEPENDENCY_FILE.search(path)]


def run_osv_scanner(files, report_path):
    cmd = ["osv-scanner", "scan", "source", "--format", "json", "--output-file", report_path]
    # The analysis compiles the Go modules. OSV-Scanner runs it by default, so
    # SCAN_CALL_ANALYSIS= has to turn it off explicitly.
    call_analysis = os.environ.get("SCAN_CALL_ANALYSIS", "go")
    if call_analysis:
        cmd.append("--call-analysis=" + call_analysis)
    else:
        cmd.append("--no-call-analysis=go")
    for path in files:
        cmd += ["--lockfile", path]
    result = subprocess.run(cmd, capture_output=True, text=True)
    if result.returncode not in (0, OSV_FOUND_VULNERABILITIES):
        sys.stderr.write(result.stderr)
        raise RuntimeError(f"osv-scanner exited with {result.returncode}")
    for line in result.stderr.splitlines():
        if "call analysis" in line.lower() or "code analysis" in line.lower():
            print(f"note: {line.strip()}")


def score(group):
    try:
        return float(group.get("max_severity") or 0)
    except ValueError:
        return 0.0


def not_called(group):
    analysis = group.get("experimental_analysis") or {}
    return bool(analysis) and not any(entry.get("called") for entry in analysis.values())


def critical_findings(report):
    findings, unreached = [], 0
    for result in report.get("results", []):
        source = os.path.relpath(result["source"]["path"])
        for package in result["packages"]:
            for group in package.get("groups", []):
                if score(group) < CRITICAL:
                    continue
                if not_called(group):
                    unreached += 1
                    continue
                findings.append(
                    {
                        "file": source,
                        "package": package["package"]["name"],
                        "version": package["package"]["version"],
                        "ids": ", ".join(group["ids"]),
                        "score": score(group),
                    }
                )
    findings.sort(key=lambda f: (f["file"], f["package"], f["ids"]))
    return findings, unreached


def unscored_advisories(report):
    return sorted(
        {
            ", ".join(group["ids"])
            for result in report.get("results", [])
            for package in result["packages"]
            for group in package.get("groups", [])
            if not group.get("max_severity") and not not_called(group)
        }
    )


def main():
    files = sys.argv[1:] or dependency_files()
    if not files:
        print("No dependency files to scan.")
        return 0
    with tempfile.TemporaryDirectory() as tmp:
        report_path = os.path.join(tmp, "osv.json")
        try:
            run_osv_scanner(files, report_path)
            with open(report_path, encoding="utf-8") as handle:
                report = json.load(handle)
        except (OSError, RuntimeError, ValueError) as err:
            print(f"Dependency scan failed: {err}", file=sys.stderr)
            return 2

    findings, unreached = critical_findings(report)
    print(f"Scanned {len(files)} dependency files: {', '.join(files)}")
    if unreached:
        print(f"{unreached} critical advisories are in code the Go modules never call; not listed.")
    unscored = unscored_advisories(report)
    if unscored:
        print(f"{len(unscored)} advisories have no CVSS score, so they can't be rated critical: {'; '.join(unscored)}")
    if not findings:
        print("No critical vulnerabilities.")
        return 0

    fail = os.environ.get("SCAN_FAIL_ON_CRITICAL") == "1"
    annotation = "error" if fail else "warning"
    print(f"{len(findings)} critical vulnerabilities (CVSS {CRITICAL} or higher):")
    for f in findings:
        print(f"  {f['file']}: {f['package']} {f['version']}  {f['ids']}  CVSS {f['score']}")
        if os.environ.get("GITHUB_ACTIONS") == "true":
            print(
                f"::{annotation} file={f['file']},title=Critical vulnerability::"
                f"{f['package']} {f['version']}: {f['ids']} (CVSS {f['score']})"
            )
    return 1 if fail else 0


if __name__ == "__main__":
    sys.exit(main())
