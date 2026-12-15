"""Exercise the same classifier launcher and final gate that GitHub Actions runs."""
import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest
from unittest.mock import patch

import plan


ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")


def run_step(step, cwd, env):
    # YAML の条件とは別に bash の終了値も検査する。外部ライブラリは不要。
    block = WORKFLOW.split(f"        id: {step}\n", 1)[1].split("\n      - ", 1)[0]
    script = textwrap.dedent(block.split("        run: |\n", 1)[1])
    return subprocess.run(["bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script],
                          cwd=cwd, env=env, capture_output=True, text=True)


class PlanTest(unittest.TestCase):
    def test_union_and_fallback(self):
        docs, bot, release = b"docs/racing/design.md", b"interfaces/racing.go", b"scripts/release/control.py"
        for paths, expected in [
            ([docs, b"README.md", b"EEW.md", b"ARCHITECTURE.md"], "docs"),
            ([bot, b"domain/racing/model.go", b"cmd/server/main.go"], "bot"),
            ([release, b"scripts/release/test_control.py"], "release"),
            ([docs, release], "docs"), ([release, docs, bot], "bot"),
            ([], "full"), ([docs] * 3001, "full"),
        ]:
            with self.subTest(paths=paths[:3]):
                self.assertEqual(plan.classify(paths)[0], expected)
        for path in [
            b"db/schema.sql", b"db/migrations/stage.sql", b"cmd/migration/main.go",
            b"cmd/migration/testdata/legacy_racing.sql", b"scripts/test-racing-migration.sh",
            b"config/database.go", b"utility/common.go", b"db/sqlc/query.sql.go",
            b"Dockerfile", b"Dockerfile.migration", b".dockerignore", b"Makefile",
            b".go-version", b"go.mod", b"go.sum", b".github/workflows/ci.yml",
            b"scripts/ci/plan.py", b"scripts/release/input.md", b"docs/data.json",
            b"notes.md", b"new.go", b"README.md\nREADME.md",
        ]:
            with self.subTest(path=path):
                self.assertEqual(plan.classify([docs, bot, release, path])[0], "full")

    def test_migration_context_does_not_consume_bot_sources(self):
        # 新たな共有パッケージをコピーしたときは省略対象を再検討する。
        dockerfile = (ROOT / "Dockerfile.migration").read_text()
        inputs = [line.split()[1:-1] for line in dockerfile.splitlines()
                  if line.startswith("COPY ") and "--from=" not in line]
        self.assertEqual(inputs, [["go.mod", "go.sum"], ["cmd/migration"],
                                  ["db/schema.sql"], ["db/migrations/standard_tickets_*.sql"]])

    def test_incomplete_or_unavailable_diff(self):
        for diff in (b":100644 100644 a b M\0README.md", b":100644 100644 a b M\0",
                     b":100644 120000 a b T\0README.md\0", OSError(), subprocess.TimeoutExpired("git", 30)):
            with self.subTest(diff=diff), patch.object(plan, "git", side_effect=[b"merge base head", diff]):
                self.assertEqual(plan.plan("merge", "base", "head")[0], "full")

    def test_actual_merge_including_rename_delete_and_stale_preview(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            env = os.environ | {"RUNNER_TEMP": directory, "GITHUB_EVENT_NAME": "pull_request",
                                "GITHUB_BASE_REF": "develop", "GITHUB_OUTPUT": str(root / "output"),
                                "GITHUB_STEP_SUMMARY": str(root / "summary")}

            def git(*args):
                return subprocess.check_output(["git", "-c", "user.name=Test", "-c",
                                                "user.email=test@example.invalid", *args],
                                               cwd=root, text=True, stderr=subprocess.PIPE).strip()

            def selection(**updates):
                (root / "output").write_text("")
                run = run_step("changes", root, env | updates)
                self.assertEqual(run.returncode, 0, run.stderr)
                return (root / "output").read_text().strip()

            git("init", "-b", "develop")
            (root / "scripts/ci").mkdir(parents=True)
            classifier = root / "scripts/ci/plan.py"
            classifier.write_bytes(Path(plan.__file__).read_bytes())
            (root / "docs").mkdir()
            (root / "docs/old.md").write_text("old")
            (root / "Dockerfile").write_text("from scratch")
            git("add", ".")
            git("commit", "-m", "base")
            env["BASE_SHA"] = git("rev-parse", "HEAD")
            git("switch", "-c", "docs")
            (root / "docs/a\nb.md").write_text("new")
            git("rm", "docs/old.md")
            git("add", "docs")
            git("commit", "-m", "docs")
            env["HEAD_SHA"] = git("rev-parse", "HEAD")
            git("switch", "develop")
            git("merge", "--no-ff", "-m", "preview", "docs")
            env["GITHUB_SHA"] = git("rev-parse", "HEAD")
            self.assertEqual(selection(), "plan=docs")
            for override in ({"BASE_SHA": ""}, {"BASE_SHA": "0" * 40}, {"HEAD_SHA": env["BASE_SHA"]},
                             {"GITHUB_SHA": env["HEAD_SHA"]}, {"GITHUB_BASE_REF": "main"},
                             {"GITHUB_EVENT_NAME": "workflow_dispatch"}, {"GITHUB_EVENT_NAME": "push"}):
                self.assertEqual(selection(**override), "plan=full")
            # 変更された判定器を実行せず、初回導入時も全検証する。
            classifier.write_text("raise RuntimeError()")
            self.assertEqual(selection(), "plan=full")
            git("restore", "scripts/ci/plan.py")
            env["BASE_SHA"] = env["GITHUB_SHA"]
            git("switch", "-c", "rename")
            git("mv", "Dockerfile", "docs/deleted.md")
            git("commit", "-m", "rename")
            env["HEAD_SHA"] = git("rev-parse", "HEAD")
            git("switch", "develop")
            git("merge", "--no-ff", "-m", "rename preview", "rename")
            env["GITHUB_SHA"] = git("rev-parse", "HEAD")
            self.assertEqual(selection(), "plan=full")


class GateTest(unittest.TestCase):
    def accepted(self, **overrides):
        env = os.environ | {
            "GITHUB_EVENT_NAME": "pull_request", "GITHUB_BASE_REF": "develop",
            "GITHUB_STEP_SUMMARY": os.devnull, "GATE_STATE": "success", "CHECKS": "success",
            "REQUIRE_RELEASE": "false", "RELEASE_PR": "skipped", "PLAN": "full",
            "COMMON": "success:success:success", "GO": "success:success",
            "BOT": "success:success:success", "MIGRATION": "success:success",
        }
        return run_step("gate", ROOT, env | overrides).returncode == 0

    def test_only_the_exact_plan_may_skip(self):
        bot = dict(PLAN="bot", MIGRATION="skipped:skipped")
        docs = bot | dict(PLAN="docs", BOT="skipped:skipped:skipped")
        release = docs | dict(PLAN="release", GO="skipped:skipped")
        for expected in ({}, bot, docs, release):
            self.assertTrue(self.accepted(**expected))
        for name in ("COMMON", "GO", "BOT", "MIGRATION"):
            with self.subTest(name=name):
                for bad in ("", "failure:success", "skipped:skipped", "success:cancelled",
                            "success:skipped", "success:success:skipped"):
                    self.assertFalse(self.accepted(**{name: bad}))
        for key in ("CHECKS", "GATE_STATE", "PLAN"):
            for status in ("failure", "skipped", "cancelled", ""):
                self.assertFalse(self.accepted(**{key: status}))

    def test_release_proof_is_additional_not_a_substitute(self):
        release = dict(GITHUB_BASE_REF="main", REQUIRE_RELEASE="true")
        for status in ("failure", "cancelled", "skipped", ""):
            self.assertFalse(self.accepted(**release, RELEASE_PR=status))
        self.assertTrue(self.accepted(**release, RELEASE_PR="success"))
        for event in (release | dict(RELEASE_PR="success"), dict(GITHUB_BASE_REF="main"),
                      dict(GITHUB_EVENT_NAME="workflow_dispatch")):
            self.assertFalse(self.accepted(**event, PLAN="bot", MIGRATION="skipped:skipped"))

    def test_workflow_contract(self):
        triggers = WORKFLOW.split("permissions:", 1)[0]
        self.assertIn("branches: [main, develop]", triggers)
        self.assertIn("workflow_dispatch:", triggers)
        for forbidden in ("push:", "paths:", "paths-ignore:", "pull_request_target:"):
            self.assertNotIn(forbidden, triggers)
        self.assertIn("github.event.pull_request.number || github.run_id", WORKFLOW)
        self.assertIn("cancel-in-progress: $" + "{{ github.event_name == 'pull_request' }}", WORKFLOW)
        self.assertIn("  verify:\n    needs: [checks, release-pr]\n    if: always()", WORKFLOW)
        self.assertIn("    permissions: {}\n    steps:\n      - name: Reject cancelled run", WORKFLOW)
        self.assertIn("ref: $" + "{{ github.event.pull_request.base.sha }}", WORKFLOW)
        self.assertIn("python3 scripts/release/control.py ci", WORKFLOW)
        self.assertIn("bash scripts/test-racing-migration.sh", WORKFLOW)
