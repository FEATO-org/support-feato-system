"""Regression tests for reserved release identity and failure recovery."""
import copy
import json
import os
import tempfile
from unittest import TestCase, mock

import control
from services import ReleaseError

HEAD = "a" * 40
BASE = "b" * 40
MERGE = "c" * 40
VERSION = "2026-11-27.1"
REPO = "FEATO-org/support-feato-system"
RECORD = {"version": VERSION, "head": HEAD, "base": BASE, "bot_id": 123,
          "run_id": 91, "attempt": 1, "prepared_at": "2026-11-27T10:00:00+09:00"}
PR = {"number": 12, "state": "closed", "merged_at": "2026-11-27T02:00:00Z",
      "created_at": "2026-11-27T01:01:00Z",
      "merge_commit_sha": MERGE, "user": {"type": "Bot", "id": 123},
      "head": {"ref": "deploy/" + VERSION, "sha": HEAD, "repo": {"full_name": REPO}},
      "base": {"ref": "main", "repo": {"full_name": REPO}}}


class ControlTest(TestCase):
    def setUp(self):
        identity = mock.patch.object(control, "expected_bot_id", return_value=123)
        identity.start()
        self.addCleanup(identity.stop)
        rules = mock.patch.object(control, "verify_reservation_rules")
        rules.start()
        self.addCleanup(rules.stop)
        cancellation = mock.patch.object(control, "cancelled", return_value=False)
        cancellation.start()
        self.addCleanup(cancellation.stop)
        for name in ("verify_bootstrap", "verify_reservation_proof"):
            patch = mock.patch.object(control, name)
            patch.start()
            self.addCleanup(patch.stop)

    def test_pr_requires_repository_bot_and_snapshot(self):
        control.verify_pr(PR, RECORD, merged=True)
        for change in ("head", "bot", "fork", "base", "unmerged"):
            pr = copy.deepcopy(PR)
            if change == "head":
                pr["head"]["sha"] = BASE
            elif change == "bot":
                pr["user"]["id"] = 456
            elif change == "fork":
                pr["head"]["repo"]["full_name"] = "fork/repo"
            elif change == "base":
                pr["base"]["ref"] = "develop"
            else:
                pr["merged_at"] = None
            with self.subTest(change=change), self.assertRaises(ReleaseError):
                control.verify_pr(pr, RECORD, merged=True)

    def test_merge_requires_two_parents_expected_head_and_tree(self):
        data = {"parents": [{"sha": BASE}, {"sha": HEAD}], "tree": {"sha": HEAD}}
        with mock.patch.object(control, "commit", return_value=data), \
             mock.patch.object(control, "tree", side_effect=lambda value: value), \
             mock.patch.object(control, "is_ancestor", return_value=True):
            self.assertEqual(control.validate_merge(PR, RECORD, MERGE), MERGE)
            for mutation in ("squash", "head", "tree", "ancestry"):
                changed = copy.deepcopy(data)
                if mutation == "squash":
                    changed["parents"].pop()
                if mutation == "head":
                    changed["parents"][1]["sha"] = MERGE
                if mutation == "tree":
                    changed["tree"]["sha"] = BASE
                with self.subTest(mutation=mutation), \
                     mock.patch.object(control, "commit", return_value=changed), \
                     mock.patch.object(control, "is_ancestor", return_value=mutation != "ancestry"), \
                     self.assertRaises(ReleaseError):
                    control.validate_merge(PR, RECORD, MERGE)

    def test_cancelled_single_parent_merge_requires_proof_and_no_artifacts(self):
        state = mock.Mock(names=set())
        state.names = set()
        with (mock.patch.object(control, "commit", return_value={"parents": [{"sha": BASE}]}),
              mock.patch.object(control, "is_ancestor", return_value=True),
              mock.patch.object(control, "verify_reservation_proof") as proof):
            control.verify_cancelled_merge(PR, RECORD, MERGE, state)
            proof.assert_called_once_with(RECORD)
            for name in (VERSION, f"sha-{MERGE}", f"sha-{HEAD}"):
                state.names = {name}
                with self.subTest(name=name), self.assertRaises(ReleaseError):
                    control.verify_cancelled_merge(PR, RECORD, MERGE, state)
            state.names = set()
            with mock.patch.object(control, "is_ancestor", return_value=False), self.assertRaises(ReleaseError):
                control.verify_cancelled_merge(PR, RECORD, MERGE, state)
            with mock.patch.object(control, "verify_reservation_proof", side_effect=ReleaseError("invalid proof")), self.assertRaises(ReleaseError):
                control.verify_cancelled_merge(PR, RECORD, MERGE, state)

    def test_cancelled_normal_merge_is_rejected(self):
        state = mock.Mock()
        state.names = set()
        with (mock.patch.object(control, "commit", return_value={"parents": [{"sha": BASE}, {"sha": HEAD}]}),
              mock.patch.object(control, "is_ancestor", return_value=True),
              self.assertRaisesRegex(ReleaseError, "single-parent")):
            control.verify_cancelled_merge(PR, RECORD, MERGE, state)

    def test_direct_push_and_fork_are_skipped(self):
        fork = copy.deepcopy(PR)
        fork["head"]["repo"]["full_name"] = "other/repo"
        with mock.patch.object(control, "main_head", return_value=MERGE), \
             mock.patch.object(control, "gh", return_value=[[fork]]):
            self.assertIsNone(control.resolve_release("release", "", MERGE))
        with mock.patch.object(control, "main_head", return_value=MERGE), \
             mock.patch.object(control, "gh", return_value=[[]]):
            self.assertIsNone(control.resolve_release("release", "", MERGE))

    def test_normal_pr_merge_skips_and_duplicate_release_event_targets_same_merge(self):
        current = "e" * 40
        ordinary = copy.deepcopy(PR)
        ordinary["head"]["ref"] = "develop"
        with (mock.patch.object(control, "main_head", return_value=current),
              mock.patch.object(control, "gh", side_effect=[[[ordinary]], [[PR]], PR, [[PR]], PR]),
              mock.patch.object(control, "reservation", return_value=RECORD),
              mock.patch.object(control, "validate_merge", return_value=MERGE),
              mock.patch.object(control, "refs", return_value={})):
            self.assertIsNone(control.resolve_release("release", "", MERGE))
            for _ in range(2):
                self.assertEqual(control.resolve_release("release", "", MERGE), (VERSION, MERGE, current))

    def test_resume_without_formal_artifact_uses_reserved_merge(self):
        with mock.patch.object(control, "main_head", return_value=MERGE), \
             mock.patch.object(control, "pulls", return_value=[PR]), \
             mock.patch.object(control, "gh", return_value=PR), \
             mock.patch.object(control, "reservation", return_value=RECORD), \
             mock.patch.object(control, "validate_merge", return_value=MERGE), \
             mock.patch.object(control, "refs", return_value={}):
            self.assertEqual(control.resolve_release("resume", VERSION, MERGE), (VERSION, MERGE, MERGE))

    def test_stale_pr_after_later_reservation_is_rejected(self):
        later = RECORD | {"version": "2026-11-27.2", "prepared_at": "2026-11-27T01:30:00Z"}
        refs = {"tags/" + control.RESERVATION + later["version"]: {}}
        with mock.patch.object(control, "main_head", return_value=MERGE), \
             mock.patch.object(control, "pulls", return_value=[PR]), \
             mock.patch.object(control, "gh", return_value=PR), \
             mock.patch.object(control, "reservation", side_effect=[RECORD, later]), \
             mock.patch.object(control, "validate_merge", return_value=MERGE), \
             mock.patch.object(control, "refs", return_value=refs), \
             self.assertRaisesRegex(ReleaseError, "newer release"):
            control.resolve_release("resume", VERSION, MERGE)

    def test_auth_is_scoped_and_requires_expected_app(self):
        api = [[{"repositories": [{"full_name": REPO}]}]]
        with mock.patch.dict(os.environ, {"APP_SLUG": control.APP_SLUG}), \
             mock.patch.object(control, "github_api", return_value=api[0]), \
             mock.patch.object(control, "gh"), mock.patch.object(control.release, "output") as output:
            control.app_auth()
            output.assert_called_once_with({"bot_id": 123})
        with mock.patch.dict(os.environ, {"APP_SLUG": "other"}), self.assertRaises(ReleaseError):
            control.app_auth()

    def test_no_difference_and_dry_run_do_not_write(self):
        state = mock.Mock(names=set())
        state.names = set()
        state.published.return_value = []
        env = {"GITHUB_REPOSITORY": REPO, "GITHUB_EVENT_NAME": "workflow_dispatch",
               "GITHUB_REF": "refs/heads/develop", "PREPARE_MODE": "dry-run", "GITHUB_SHA": HEAD,
               "APP_BOT_ID": "123", "RECOVERY_VERSION": ""}
        def api(path, payload=None, paginate=False):
            self.assertIsNone(payload)
            if path.startswith("compare/"):
                return {"merge_base_commit": {"sha": BASE}}
            raise AssertionError(path)
        with mock.patch.dict(os.environ, env), mock.patch.object(control.release, "check_legacy_workflow"), \
             mock.patch.object(control, "Registry"), mock.patch.object(control.release.State, "load", return_value=state), \
             mock.patch.object(control, "refs", return_value={}), mock.patch.object(control, "pulls", return_value=[]), \
             mock.patch.object(control, "main_head", return_value=BASE), mock.patch.object(control, "tree", return_value=HEAD), \
             mock.patch.object(control, "gh", side_effect=api), mock.patch.object(control.release, "output") as output:
            control.prepare()
            output.assert_called_once_with({"proceed": "false"})

    def test_dry_run_reports_plan_without_creating_refs(self):
        state = mock.Mock()
        state.names = set()
        state.published.return_value = []
        env = {"GITHUB_REPOSITORY": REPO, "GITHUB_EVENT_NAME": "workflow_dispatch",
               "GITHUB_REF": "refs/heads/develop", "PREPARE_MODE": "dry-run", "GITHUB_SHA": HEAD,
               "APP_BOT_ID": "123", "RECOVERY_VERSION": "", "GITHUB_RUN_ID": "91", "GITHUB_RUN_ATTEMPT": "1"}
        def api(path, payload=None, paginate=False):
            self.assertIsNone(payload)
            if path.startswith("compare/"):
                return {"merge_base_commit": {"sha": BASE}}
            raise AssertionError(path)
        with mock.patch.dict(os.environ, env), mock.patch.object(control.release, "check_legacy_workflow"), \
             mock.patch.object(control, "Registry"), mock.patch.object(control.release.State, "load", return_value=state), \
             mock.patch.object(control, "refs", return_value={}), mock.patch.object(control, "pulls", return_value=[]), \
             mock.patch.object(control, "main_head", return_value=BASE), mock.patch.object(control, "tree", side_effect=lambda sha: sha), \
             mock.patch.object(control, "gh", side_effect=api), mock.patch.object(control.release, "check_new"), \
             mock.patch.object(control.release, "previous_release", return_value="0.1.0"), \
             mock.patch.object(control.release, "output") as output:
            control.prepare()
            self.assertEqual(output.call_args.args[0]["proceed"], "true")
            self.assertEqual(output.call_args.args[0]["sha"], HEAD)

    def test_recovery_recreates_missing_branch_for_original_snapshot(self):
        state = mock.Mock()
        state.names = set()
        state.published.return_value = []
        reserved = {"tags/" + control.RESERVATION + VERSION: {"type": "tag", "sha": "d" * 40}}
        env = {"GITHUB_REPOSITORY": REPO, "GITHUB_EVENT_NAME": "workflow_dispatch",
               "GITHUB_REF": "refs/heads/develop", "PREPARE_MODE": "prepare", "GITHUB_SHA": "f" * 40,
               "APP_BOT_ID": "123", "RECOVERY_VERSION": VERSION, "VERSION": VERSION, "TARGET_SHA": HEAD}
        writes = []
        def api(path, payload=None, paginate=False):
            writes.append((path, payload))
            return {}
        def refs(prefix):
            return reserved if prefix.startswith("tags/" + control.RESERVATION) else {}
        with mock.patch.dict(os.environ, env), mock.patch.object(control.release, "check_legacy_workflow"), \
             mock.patch.object(control, "Registry"), mock.patch.object(control.release.State, "load", return_value=state), \
             mock.patch.object(control, "refs", side_effect=refs), mock.patch.object(control, "reservation", return_value=RECORD), \
             mock.patch.object(control, "pulls", return_value=[]), mock.patch.object(control, "main_head", return_value=BASE), \
             mock.patch.object(control, "tree", side_effect=lambda sha: sha), mock.patch.object(control, "gh", side_effect=api), \
             mock.patch.object(control.release, "previous_release", return_value="0.1.0"), \
             mock.patch.object(control.release, "output") as output:
            control.prepare()
            self.assertEqual(writes, [])
            control.reserve()
            self.assertEqual(writes, [("git/refs", {"ref": "refs/heads/deploy/" + VERSION, "sha": HEAD})])
            self.assertEqual(output.call_args.args[0]["sha"], HEAD)

    def test_recovery_cannot_create_branch_without_valid_proof(self):
        env = {"PREPARE_MODE": "prepare", "RECOVERY_VERSION": VERSION, "VERSION": VERSION,
               "TARGET_SHA": HEAD, "APP_BOT_ID": "123"}
        with (mock.patch.dict(os.environ, env), mock.patch.object(control, "reservation", return_value=RECORD),
              mock.patch.object(control, "gh") as api,
              mock.patch.object(control, "verify_reservation_proof", side_effect=ReleaseError("invalid proof")),
              self.assertRaisesRegex(ReleaseError, "invalid proof")):
            control.reserve()
        api.assert_not_called()

    def test_open_pr_after_response_failure_reuses_existing_pr(self):
        existing = PR | {"state": "open", "merged_at": None, "html_url": "https://example.invalid/pr/12"}
        env = {"VERSION": VERSION, "TARGET_SHA": HEAD, "APP_BOT_ID": "123"}
        with (mock.patch.dict(os.environ, env), mock.patch.object(control, "reservation", return_value=RECORD),
              mock.patch.object(control, "main_head", return_value=BASE), mock.patch.object(control, "tree"),
              mock.patch.object(control, "pulls", return_value=[existing]),
              mock.patch.object(control, "gh", return_value={"object": {"type": "commit", "sha": HEAD}}) as api,
              mock.patch.object(control.release, "report")):
            control.open_pr()
        api.assert_called_once_with("git/ref/heads/deploy/" + VERSION)

    def test_reopened_release_ci_rejects_newer_reservation(self):
        later = RECORD | {"version": "2026-11-27.2"}
        refs = {"tags/" + control.RESERVATION + later["version"]: {}}
        with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8") as event:
            json.dump({"pull_request": PR}, event)
            event.flush()
            with (mock.patch.dict(os.environ, {"GITHUB_EVENT_PATH": event.name}),
                  mock.patch.object(control, "gh", return_value=PR),
                  mock.patch.object(control, "reservation", side_effect=[RECORD, later]),
                  mock.patch.object(control, "refs", return_value=refs),
                  self.assertRaisesRegex(ReleaseError, "newer release")):
                control.ci()

    def test_non_develop_rejected_before_side_effects(self):
        env = {"GITHUB_REPOSITORY": REPO, "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_REF": "refs/heads/main"}
        with mock.patch.dict(os.environ, env), mock.patch.object(control, "gh") as api, \
             self.assertRaisesRegex(ReleaseError, "develop"):
            control.prepare()
        api.assert_not_called()

    def test_ci_skips_forks(self):
        pr = copy.deepcopy(PR)
        pr["head"]["repo"]["full_name"] = "other/repo"
        with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8") as event:
            json.dump({"pull_request": pr}, event)
            event.flush()
            with mock.patch.dict(os.environ, {"GITHUB_EVENT_PATH": event.name}), \
                 mock.patch.object(control, "gh") as api:
                control.ci()
                api.assert_not_called()

class ReservationTest(TestCase):
    def test_rulesets_must_cover_both_namespaces(self):
        listing = [{"id": 3, "target": "tag", "enforcement": "active"}]
        detail = {"conditions": {"ref_name": {"include": [
            "refs/tags/" + control.RESERVATION + "*",
            "refs/tags/" + control.CANCELLED + "*"], "exclude": []}},
            "rules": [{"type": "update"}, {"type": "deletion"}]}
        with mock.patch.object(control, "listing", return_value=listing), \
             mock.patch.object(control, "gh", return_value=detail):
            control.verify_reservation_rules()
            detail["rules"].pop()
            with self.assertRaisesRegex(ReleaseError, "rulesets"):
                control.verify_reservation_rules()

    def test_reservation_reads_annotated_commit_without_workflow_runs_or_artifacts(self):
        tag_sha = "d" * 40
        refs = {"tags/" + control.RESERVATION + VERSION: {"sha": tag_sha, "type": "tag"}}
        tag = {"tag": control.RESERVATION + VERSION, "message": json.dumps(RECORD),
               "object": {"type": "commit", "sha": HEAD, "url": "url"}}
        with mock.patch.object(control, "gh", return_value=tag) as api:
            self.assertEqual(control.reservation(VERSION, refs), RECORD)
            api.assert_called_once_with(f"git/tags/{tag_sha}")
        tag["object"]["sha"] = BASE
        with mock.patch.object(control, "gh", return_value=tag):
            with self.assertRaisesRegex(ReleaseError, "Malformed reservation"):
                control.reservation(VERSION, refs)

    def test_proof_checks_exact_canonical_record_and_signer(self):
        def verify(*args):
            from pathlib import Path
            self.assertEqual(args[:3], ("gh", "attestation", "verify"))
            self.assertEqual(Path(args[3]).read_text(), json.dumps(RECORD, sort_keys=True))
            self.assertEqual(args[4:], ("--repo", REPO, "--signer-workflow", f"{REPO}/{control.PREPARE_WORKFLOW}",
                                        "--source-ref", "refs/heads/develop", "--source-digest", HEAD,
                                        "--deny-self-hosted-runners"))
        with mock.patch.object(control, "command", side_effect=verify) as command:
            control.verify_reservation_proof(RECORD)
            command.assert_called_once()

    def test_cancellation_must_point_to_reserved_commit(self):
        key = "tags/" + control.CANCELLED + VERSION
        self.assertTrue(control.cancelled(VERSION, RECORD, {key: {"type": "commit", "sha": HEAD}}))
        with self.assertRaisesRegex(ReleaseError, "does not match"):
            control.cancelled(VERSION, RECORD, {key: {"type": "commit", "sha": BASE}})
