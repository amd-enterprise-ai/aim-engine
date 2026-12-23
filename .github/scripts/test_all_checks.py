# MIT License
#
# Copyright (c) 2025 Advanced Micro Devices, Inc.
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

import importlib.util
import unittest
from pathlib import Path

import yaml

spec = importlib.util.spec_from_file_location("all_checks", Path(__file__).with_name("all-checks.py"))
all_checks = importlib.util.module_from_spec(spec)
spec.loader.exec_module(all_checks)


class FilterPatternTest(unittest.TestCase):
    # Cases follow GitHub's "Filter pattern cheat sheet" for paths.
    CASES = {
        "docs/**": (["docs/README.md", "docs/a/b.md"], ["README.md", "docsx/a.md"]),
        "docs/*": (["docs/README.md"], ["docs/a/b.md"]),
        "docs/**/*.md": (["docs/README.md", "docs/a/b/c.md"], ["docs/a/b.txt"]),
        "**/docs/**": (["docs/hello.md", "dir/docs/my-file.txt"], ["dir/doc/file.txt"]),
        "**/README.md": (["README.md", "js/README.md"], ["README.mdx"]),
        "**/*src/**": (["a/src/app.js", "my-src/code/js/app.js"], ["src.js"]),
        "*.jsx?": (["page.js", "page.jsx"], ["page.jsxx", "src/page.js"]),
        "**.js": (["index.js", "js/index.js"], ["index.json"]),
        "go.mod": (["go.mod"], ["x/go.mod", "go.modx"]),
    }

    def test_patterns(self):
        for pattern, (included, excluded) in self.CASES.items():
            for path in included:
                self.assertTrue(all_checks.matches(path, [pattern]), f"{pattern} should match {path}")
            for path in excluded:
                self.assertFalse(all_checks.matches(path, [pattern]), f"{pattern} should not match {path}")

    def test_later_patterns_win(self):
        patterns = ["sub/**", "!sub/docs/**", "sub/docs/keep.md"]
        self.assertTrue(all_checks.matches("sub/main.go", patterns))
        self.assertFalse(all_checks.matches("sub/docs/guide.md", patterns))
        self.assertTrue(all_checks.matches("sub/docs/keep.md", patterns))


class TriggerTest(unittest.TestCase):
    def filters(self, text):
        return all_checks.pull_request_filters(yaml.safe_load(text))

    def test_trigger_forms(self):
        self.assertEqual(self.filters("on: pull_request"), {})
        self.assertEqual(self.filters("on: [push, pull_request]"), {})
        self.assertEqual(self.filters("on:\n  pull_request:\n"), {})
        self.assertEqual(self.filters("on:\n  pull_request:\n    paths: [docs/**]\n"), {"paths": ["docs/**"]})
        self.assertIsNone(self.filters("on:\n  push:\n    branches: [main]\n"))

    def test_paths(self):
        filters = {"paths": ["docs/**", "go.mod"]}
        self.assertTrue(all_checks.is_triggered(filters, ["api/x.go", "go.mod"], "main", "synchronize"))
        self.assertFalse(all_checks.is_triggered(filters, ["api/x.go"], "main", "synchronize"))

    def test_paths_ignore(self):
        filters = {"paths-ignore": ["docs/**"]}
        self.assertFalse(all_checks.is_triggered(filters, ["docs/a.md"], "main", "opened"))
        self.assertTrue(all_checks.is_triggered(filters, ["docs/a.md", "api/x.go"], "main", "opened"))

    def test_branches_and_types(self):
        self.assertTrue(all_checks.is_triggered({"branches": ["release/**"]}, ["a"], "release/v1", "opened"))
        self.assertFalse(all_checks.is_triggered({"branches": ["release/**"]}, ["a"], "main", "opened"))
        self.assertFalse(all_checks.is_triggered({"branches-ignore": ["main"]}, ["a"], "main", "opened"))
        self.assertFalse(all_checks.is_triggered({"types": ["labeled"]}, ["a"], "main", "synchronize"))
        self.assertTrue(all_checks.is_triggered({}, ["a"], "main", "reopened"))


def run(run_id, conclusion, path="lint.yml", status="completed", action="synchronize"):
    return {
        "id": run_id,
        "path": path,
        "status": status,
        "conclusion": conclusion,
        "display_title": f"{action}: Bump a dependency",
    }


class GatingRunsTest(unittest.TestCase):
    def gating_ids(self, runs, opened_by_token=False):
        return {path: r["id"] for path, r in all_checks.gating_runs(runs, opened_by_token).items()}

    def test_skipped_run_does_not_hide_an_earlier_result(self):
        self.assertEqual(self.gating_ids([run(1, "failure"), run(2, "skipped")]), {"lint.yml": 1})

    def test_newest_run_that_did_work_wins(self):
        self.assertEqual(self.gating_ids([run(1, "failure"), run(2, "skipped"), run(3, "success")]), {"lint.yml": 3})

    def test_in_progress_run_is_waited_for(self):
        self.assertEqual(self.gating_ids([run(1, "success"), run(2, None, status="in_progress")]), {"lint.yml": 2})

    def test_workflow_that_only_skips(self):
        self.assertEqual(self.gating_ids([run(1, "skipped"), run(2, "skipped")]), {"lint.yml": 2})

    def test_workflows_are_independent(self):
        runs = [run(1, "success", "lint.yml"), run(2, "skipped", "docs.yml")]
        self.assertEqual(self.gating_ids(runs), {"lint.yml": 1, "docs.yml": 2})

    def test_ready_for_review_does_not_stand_in_for_a_run_that_never_started(self):
        runs = [run(1, "success", "lint.yml"), run(2, "skipped", "docs.yml", action="ready_for_review")]
        self.assertEqual(self.gating_ids(runs), {"lint.yml": 1})

    def test_ready_for_review_does_not_hide_an_earlier_result(self):
        runs = [run(1, "failure"), run(2, "success", action="ready_for_review")]
        self.assertEqual(self.gating_ids(runs), {"lint.yml": 1})

    def test_ready_for_review_runs_gate_token_pull_requests(self):
        runs = [run(1, "failure", action="ready_for_review"), run(2, None, status="in_progress", action="ready_for_review")]
        self.assertEqual(self.gating_ids(runs, opened_by_token=True), {"lint.yml": 2})

    def test_a_pull_request_title_cannot_pose_as_the_action(self):
        runs = [run(1, "success")]
        runs[0]["display_title"] = "synchronize: ready_for_review: Bump a dependency"
        self.assertEqual(self.gating_ids(runs), {"lint.yml": 1})


class ReadyForReviewContractTest(unittest.TestCase):
    """Pull requests opened by GITHUB_TOKEN start no workflows until marked ready for review."""

    WORKFLOWS = Path(__file__).resolve().parents[1] / "workflows"
    GATE = "github.event.action != 'ready_for_review' || github.event.pull_request.user.login == 'github-actions[bot]'"
    RUN_NAME = (
        "${{ github.event.action || github.ref_name }}: ${{ github.event.pull_request.title || github.workflow }}"
    )
    STATUS_FUNCTIONS = ("always()", "cancelled()", "failure()")

    def pull_request_workflows(self):
        for path in sorted(self.WORKFLOWS.iterdir()):
            if path.suffix not in (".yml", ".yaml"):
                continue
            workflow = yaml.safe_load(path.read_text()) or {}
            filters = all_checks.pull_request_filters(workflow)
            if filters is not None:
                yield path.name, filters, workflow

    def test_every_pull_request_workflow_runs_on_ready_for_review(self):
        for name, filters, _ in self.pull_request_workflows():
            self.assertIn(
                "ready_for_review",
                all_checks.as_list(filters.get("types", all_checks.DEFAULT_PR_TYPES)),
                f"{name}: add ready_for_review to on.pull_request.types, or pull requests "
                "opened by GITHUB_TOKEN merge without this workflow running",
            )

    def test_the_run_name_renders_the_title_all_checks_drops(self):
        rendered = self.RUN_NAME.replace("${{ github.event.action || github.ref_name }}", "ready_for_review").replace(
            "${{ github.event.pull_request.title || github.workflow }}", "Bump a dependency"
        )
        self.assertEqual(rendered, all_checks.READY_FOR_REVIEW_TITLE + "Bump a dependency")

    def test_every_gated_workflow_sets_the_run_name(self):
        for name, _, workflow in self.pull_request_workflows():
            if name != "all-checks.yml":
                self.assertEqual(
                    workflow.get("run-name"),
                    self.RUN_NAME,
                    f"{name}: set this run-name, or all-checks can't tell its ready_for_review runs apart",
                )

    def test_concurrency_that_cancels_is_per_job(self):
        for name, _, workflow in self.pull_request_workflows():
            concurrency = workflow.get("concurrency")
            if name != "all-checks.yml" and isinstance(concurrency, dict):
                self.assertFalse(
                    concurrency.get("cancel-in-progress"),
                    f"{name}: move cancel-in-progress concurrency onto its jobs, or marking a pull request "
                    "ready for review cancels the run all-checks gates on",
                )

    def test_jobs_skip_ready_for_review_except_on_token_pull_requests(self):
        for name, _, workflow in self.pull_request_workflows():
            for job_id, job in workflow.get("jobs", {}).items():
                condition = str(job.get("if", ""))
                if name == "all-checks.yml":
                    self.assertEqual(condition, "", "all-checks must never skip: a skipped required check passes")
                    continue
                inherits_skip = job.get("needs") and not any(f in condition for f in self.STATUS_FUNCTIONS)
                if not inherits_skip:
                    self.assertIn(
                        self.GATE,
                        condition,
                        f"{name} job {job_id}: its `if` must include the ready_for_review gate, or marking "
                        "any pull request ready for review reruns it",
                    )


if __name__ == "__main__":
    unittest.main()
