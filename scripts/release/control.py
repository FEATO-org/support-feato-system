"""Prepare immutable release snapshots and authenticate merged release PRs."""
import json
import os
import sys
import tempfile
import time
from datetime import datetime
from pathlib import Path

import release
from services import (
    REPOSITORY, SOURCE, HttpError, Registry, ReleaseError, command, gh, github_api,
    is_ancestor, require_sha,
)

RESERVATION = "sfs-release/reservations/"
CANCELLED = "sfs-release/cancelled/"
DEPLOY = "deploy/"
APP_SLUG = "feato-release-bot"
PREPARE_WORKFLOW = ".github/workflows/prepare-release.yml"


def listing(endpoint, key=None):
    pages = gh(endpoint, paginate=True)
    return [item for page in pages for item in (page[key] if key else page)]


def refs(prefix):
    return {item["ref"].removeprefix("refs/"): item["object"] for item in gh(f"git/matching-refs/{prefix}")}


def verify_reservation_rules():
    protected = set()
    for item in listing("rulesets?includes_parents=false&per_page=100"):
        if item.get("target") != "tag" or item.get("enforcement") != "active":
            continue
        ruleset = gh(f"rulesets/{int(item['id'])}")
        conditions = (ruleset.get("conditions") or {}).get("ref_name") or {}
        rules = {rule["type"] for rule in ruleset.get("rules", [])}
        if conditions.get("exclude") or not {"update", "deletion"}.issubset(rules):
            continue
        for prefix in (RESERVATION, CANCELLED):
            if "refs/tags/" + prefix + "*" in (conditions.get("include") or []):
                protected.add(prefix)
    if protected != {RESERVATION, CANCELLED}:
        raise ReleaseError("Configure active tag rulesets preventing reservation and cancellation ref updates and deletions.")


def cancelled(version, record, cancellation_refs=None):
    cancellation_refs = cancellation_refs if cancellation_refs is not None else refs("tags/" + CANCELLED)
    marker = cancellation_refs.get("tags/" + CANCELLED + version)
    if marker is None:
        return False
    if marker.get("type") != "commit" or marker.get("sha") != record["head"]:
        raise ReleaseError(f"Cancellation marker for {version} does not match the reservation.")
    return True


def commit(sha):
    result = gh(f"git/commits/{require_sha(sha)}")
    if result["sha"] != sha:
        raise ReleaseError("GitHub returned a different commit.")
    return result


def tree(sha):
    return require_sha(commit(sha)["tree"]["sha"])


def main_head():
    return require_sha(gh("git/ref/heads/main")["object"]["sha"])


def verify_bootstrap(main_sha):
    try:
        for path in (PREPARE_WORKFLOW, "scripts/release/control.py"):
            gh(f"contents/{path}?ref={main_sha}")
    except HttpError as error:
        if error.status != 404:
            raise
        raise ReleaseError("Merge the release automation bootstrap into main before preparing a release.") from None


def reservation(version, all_refs=None):
    if not release.version_key(version):
        raise ReleaseError("Invalid release reservation version.")
    all_refs = all_refs if all_refs is not None else refs("tags/" + RESERVATION)
    ref = all_refs.get("tags/" + RESERVATION + version)
    if not ref or ref.get("type") != "tag":
        raise ReleaseError(f"Missing annotated reservation for {version}.")
    tag = gh(f"git/tags/{require_sha(ref['sha'])}")
    try:
        record = json.loads(tag["message"])
        head = require_sha(record["head"])
        base = require_sha(record["base"])
        identifiers = (record["run_id"], record["attempt"], record["bot_id"])
        if (record["version"] != version or tag["tag"] != RESERVATION + version
                or tag["object"]["sha"] != head or tag["object"]["type"] != "commit"
                or any(type(value) is not int or value <= 0 for value in identifiers)
                or datetime.fromisoformat(record["prepared_at"]).utcoffset() is None):
            raise ValueError("invalid reservation")
    except (KeyError, TypeError, ValueError):
        raise ReleaseError(f"Malformed reservation for {version}.") from None
    return record


def reservation_json(record):
    return json.dumps(record, sort_keys=True)


def verify_reservation_proof(record):
    # Verification uses the separately stored Sigstore attestation and its signing
    # identity. A writer who creates a lookalike Git ref cannot authenticate it.
    with tempfile.TemporaryDirectory() as directory:
        subject = Path(directory) / "sfs-reservation.json"
        subject.write_bytes(reservation_json(record).encode("utf-8"))
        try:
            command("gh", "attestation", "verify", str(subject), "--repo", REPOSITORY,
                    "--signer-workflow", f"{REPOSITORY}/{PREPARE_WORKFLOW}",
                    "--source-ref", "refs/heads/develop", "--source-digest", require_sha(record["head"]),
                    "--deny-self-hosted-runners")
        except ReleaseError as error:
            raise ReleaseError(f"Could not verify Prepare attestation for {record['version']}: {error}") from None


def pulls():
    return listing("pulls?state=all&per_page=100")


def version_prs(version, entries):
    return [pr for pr in entries if pr.get("head", {}).get("ref") == DEPLOY + version
            and (pr.get("head", {}).get("repo") or {}).get("full_name", "").lower() == REPOSITORY.lower()]


def expected_bot_id():
    bot = github_api(f"users/{APP_SLUG}%5Bbot%5D")
    if (bot.get("type") != "Bot" or bot.get("login", "").lower() != APP_SLUG + "[bot]"
            or not isinstance(bot.get("id"), int) or bot["id"] <= 0):
        raise ReleaseError("The configured release App bot identity is unavailable.")
    return bot["id"]


def verify_pr(pr, record, *, merged):
    version = record["version"]
    head = pr.get("head") or {}
    base = pr.get("base") or {}
    user = pr.get("user") or {}
    if (head.get("ref") != DEPLOY + version or head.get("sha") != record["head"]
            or (head.get("repo") or {}).get("full_name", "").lower() != REPOSITORY.lower()
            or base.get("ref") != "main"
            or (base.get("repo") or {}).get("full_name", "").lower() != REPOSITORY.lower()
            or user.get("type") != "Bot" or user.get("id") != record["bot_id"]
            or record["bot_id"] != expected_bot_id()):
        raise ReleaseError(f"Release PR {pr.get('number')} disagrees with its reservation or App identity.")
    if merged and not pr.get("merged_at"):
        raise ReleaseError("The release PR was not merged.")
    if datetime.fromisoformat(pr["created_at"].replace("Z", "+00:00")) < datetime.fromisoformat(record["prepared_at"]):
        raise ReleaseError("The PR was created before the release reservation.")


def validate_merge(pr, record, current):
    verify_pr(pr, record, merged=True)
    sha = require_sha(pr.get("merge_commit_sha"))
    result = commit(sha)
    parents = result.get("parents", [])
    if (len(parents) != 2 or parents[1].get("sha") != record["head"]
            or tree(parents[0]["sha"]) != tree(record["base"])
            or result["tree"]["sha"] != tree(record["head"])
            or not is_ancestor(sha, current)):
        raise ReleaseError("Merge commit, source tree or main ancestry differs from the reservation.")
    return sha


def verify_cancelled_merge(pr, record, current, state):
    # An explicit cancellation marker may retire a squash/rebase merge only.
    # Never turn a valid release or an unverifiable API response into a cancellation.
    verify_pr(pr, record, merged=True)
    verify_reservation_proof(record)
    sha = require_sha(pr.get("merge_commit_sha"))
    if (pr.get("state") != "closed"
            or {record["version"], f"sha-{sha}", f"sha-{record['head']}"} & state.names):
        raise ReleaseError("Cannot cancel a merged reservation with formal artifacts or an open PR.")
    result = commit(sha)
    parents = result["parents"]
    if (len(parents) != 1 or not is_ancestor(record["base"], sha)
            or not is_ancestor(sha, current)):
        raise ReleaseError("Only a confirmed single-parent release merge on main may be cancelled.")


def app_auth():
    slug = os.environ.get("APP_SLUG", "")
    if slug != APP_SLUG:
        raise ReleaseError("The authenticated App differs from the configured release App.")
    pages = github_api("installation/repositories?per_page=100", paginate=True)
    repositories = [repo for page in pages for repo in page["repositories"]]
    if len(repositories) != 1 or repositories[0]["full_name"].lower() != REPOSITORY.lower():
        raise ReleaseError("The App token must be restricted to this repository.")
    # Token creation explicitly requests pull-requests:write and contents:read.
    # GitHub refuses issuance when the installation lacks the requested permissions.
    gh("pulls?state=open&per_page=1")
    release.output({"bot_id": expected_bot_id()})


def prepare():
    if (os.environ.get("GITHUB_REPOSITORY", "").lower() != REPOSITORY.lower()
            or os.environ.get("GITHUB_EVENT_NAME") != "workflow_dispatch"
            or os.environ.get("GITHUB_REF") != "refs/heads/develop"):
        raise ReleaseError("Run Prepare SFS Release from develop in the SFS repository.")
    mode = os.environ.get("PREPARE_MODE")
    recovery = os.environ.get("RECOVERY_VERSION", "").strip()
    if mode not in ("prepare", "dry-run") or (recovery and not release.version_key(recovery)):
        raise ReleaseError("Invalid prepare mode or recovery version.")
    head = require_sha(os.environ["GITHUB_SHA"])
    bot_id = int(os.environ["APP_BOT_ID"])
    if bot_id <= 0:
        raise ReleaseError("The App identity is invalid.")
    release.check_legacy_workflow()
    verify_reservation_rules()
    registry = Registry()
    state = release.State.load(registry)
    reservations = refs("tags/" + RESERVATION)
    branches = refs("heads/" + DEPLOY)
    cancellations = refs("tags/" + CANCELLED)
    entries = pulls()
    current = main_head()
    verify_bootstrap(current)
    records = {key.removeprefix("tags/" + RESERVATION): reservation(key.removeprefix("tags/" + RESERVATION), reservations)
               for key in reservations}
    # Incomplete reservations block a new release until recovered or the PR is closed.
    duplicate = None
    for version, record in records.items():
        matching = version_prs(version, entries)
        if len(matching) > 1:
            raise ReleaseError(f"Multiple PRs use reservation {version}.")
        pr = matching[0] if matching else None
        if pr:
            verify_pr(pr, record, merged=False)
        completed = version in state.published()
        if completed:
            published_sha, manifest, _ = release.inspect(registry, state, version, current)
            if registry.manifest(f"sha-{published_sha}") != manifest:
                raise ReleaseError(f"Release {version} has an inconsistent SHA image tag.")
            if version == state.published()[-1] and any(
                    registry.manifest(alias) != manifest for alias in ("latest", "main")):
                raise ReleaseError(f"Release {version} has incomplete aliases. Resume it first.")
        marked = cancelled(version, record, cancellations)
        abandoned = marked or (pr and pr.get("state") == "closed" and not pr.get("merged_at"))
        if marked:
            if version in state.names:
                raise ReleaseError(f"Cancelled reservation {version} has a formal artifact.")
            if pr and pr.get("merged_at"):
                verify_cancelled_merge(pr, record, current, state)
        if not completed and not abandoned and version != recovery:
            raise ReleaseError(f"Release {version} is unfinished. Recover it before preparing another.")
        if record["head"] == head and version != recovery:
            duplicate = version
    if recovery:
        if recovery not in records:
            raise ReleaseError("The requested reservation does not exist.")
        record = records[recovery]
        verify_reservation_proof(record)
        if cancelled(recovery, record, cancellations):
            raise ReleaseError("The requested reservation was cancelled.")
        if record["bot_id"] != bot_id:
            raise ReleaseError("The release App identity differs from the reservation.")
        matching = version_prs(recovery, entries)
        if matching and matching[0].get("state") != "open":
            raise ReleaseError("The reserved release PR is already closed.")
        if recovery in state.names:
            raise ReleaseError("The reserved version already has a formal artifact.")
        head, current, version = record["head"], record["base"], recovery
        if tree(main_head()) != tree(current):
            raise ReleaseError("main changed since reservation. Close this release and prepare a new one.")
    else:
        base = gh(f"compare/{current}...{head}")
        merge_base = require_sha(base["merge_base_commit"]["sha"])
        if tree(current) != tree(merge_base):
            raise ReleaseError("main contains independent changes. Reconcile them with develop by PR.")
        if tree(current) == tree(head):
            release.report("- No source changes are available for a release.")
            release.output({"proceed": "false"})
            return
        if duplicate:
            raise ReleaseError(f"Commit already reserved by {duplicate}.")
        occupied = set(state.names) | set(records)
        occupied.update(name.removeprefix("heads/" + DEPLOY) for name in branches)
        occupied.update(pr["head"]["ref"].removeprefix(DEPLOY) for pr in entries
                        if pr.get("head", {}).get("ref", "").startswith(DEPLOY))
        prepared_at = datetime.now(release.TOKYO)
        version = release.next_version(occupied, prepared_at)
        release.check_new(registry, state, head, version)
        record = {"version": version, "head": head, "base": current, "bot_id": bot_id,
                  "run_id": int(os.environ["GITHUB_RUN_ID"]), "attempt": int(os.environ["GITHUB_RUN_ATTEMPT"]),
                  "prepared_at": prepared_at.isoformat(timespec="seconds")}
    previous = release.previous_release(registry, state, version, current, current)
    release.report(f"- Release version: `{version}`", f"- Develop snapshot: `{head}`",
                   f"- Branch: `{DEPLOY + version}`", f"- Base: `{current}`")
    existing = branches.get("heads/" + DEPLOY + version)
    if existing and (existing.get("sha") != head or existing.get("type") != "commit"):
        raise ReleaseError("Existing deploy branch differs from the reserved snapshot.")
    new_reservation = mode == "prepare" and not recovery
    if new_reservation:
        subject = Path(os.environ["RUNNER_TEMP"]) / "sfs-reservation.json"
        subject.write_bytes(reservation_json(record).encode("utf-8"))
    release.output({"version": version, "sha": head, "previous": previous, "proceed": "true",
                    "new_reservation": "true" if new_reservation else "false"})


def reserve():
    if os.environ.get("PREPARE_MODE") != "prepare":
        raise ReleaseError("Only prepare mode may create remote refs.")
    version = os.environ["VERSION"]
    head = require_sha(os.environ["TARGET_SHA"])
    if not release.version_key(version):
        raise ReleaseError("Invalid version from the Prepare plan.")
    recovery = os.environ.get("RECOVERY_VERSION", "").strip()
    if recovery:
        if recovery != version:
            raise ReleaseError("Recovery version differs from the Prepare plan.")
        record = reservation(version)
    else:
        subject = Path(os.environ["RUNNER_TEMP"]) / "sfs-reservation.json"
        record = json.loads(subject.read_bytes())
    if record["version"] != version or record["head"] != head or record["bot_id"] != int(os.environ["APP_BOT_ID"]):
        raise ReleaseError("Reservation differs from the Prepare plan.")
    verify_reservation_proof(record)
    if cancelled(version, record) or tree(main_head()) != tree(record["base"]):
        raise ReleaseError("The reservation was cancelled or main changed during preparation.")
    state = release.State.load(Registry())
    if version in state.names:
        raise ReleaseError("The reserved version now has a formal artifact.")
    branch = "heads/" + DEPLOY + version
    existing = refs(branch).get(branch)
    if existing and (not recovery or existing.get("sha") != head or existing.get("type") != "commit"):
        raise ReleaseError("Existing deploy branch conflicts with this reservation.")
    if not recovery:
        tag = gh("git/tags", {"tag": RESERVATION + version, "message": reservation_json(record),
                              "object": head, "type": "commit"})
        gh("git/refs", {"ref": "refs/tags/" + RESERVATION + version, "sha": require_sha(tag["sha"])})
    if not existing:
        gh("git/refs", {"ref": "refs/" + branch, "sha": head})


def open_pr():
    version = os.environ["VERSION"]
    record = reservation(version)
    if (record["head"] != os.environ["TARGET_SHA"]
            or record["bot_id"] != int(os.environ["APP_BOT_ID"])):
        raise ReleaseError("The planned PR differs from the reservation.")
    if cancelled(version, record):
        raise ReleaseError("The release reservation was cancelled.")
    branch = gh("git/ref/heads/" + DEPLOY + version)["object"]
    if branch.get("type") != "commit" or branch.get("sha") != record["head"]:
        raise ReleaseError("The deploy branch changed after reservation.")
    if tree(main_head()) != tree(record["base"]):
        raise ReleaseError("main changed after reservation.")
    matching = version_prs(version, pulls())
    if matching:
        if len(matching) != 1 or matching[0].get("state") != "open":
            raise ReleaseError("The reserved branch already has a closed or duplicate PR.")
        verify_pr(matching[0], record, merged=False)
        release.report(f"- Existing release PR: {matching[0]['html_url']}")
        return
    comparison = gh(f"compare/{record['base']}...{record['head']}")
    files = comparison.get("files", [])
    if not isinstance(files, list):
        raise ReleaseError("Cannot read the release change summary.")
    changes = "\n".join(f"- `{file['filename'].replace('`', '')}` ({file['status']})" for file in files[:30])
    if len(files) > 30:
        changes += "\n- Additional changed files are available in the PR diff."
    body = (f"## Release {version}\n\n- Prepared: {record['prepared_at']}\n"
            f"- Develop commit: `{record['head']}`\n- Previous release: `{os.environ.get('PREVIOUS') or 'none'}`\n"
            f"- Prepare run: {SOURCE}/actions/runs/{record['run_id']}/attempts/{record['attempt']}\n\n"
            f"## Changes\n\n{changes or '- See the pull request diff.'}\n\n"
            "Merging this PR automatically publishes the release. Use a merge commit.\n")
    pr = gh("pulls", {"title": f"Release {version}", "head": DEPLOY + version, "base": "main", "body": body})
    verify_pr(pr, record, merged=False)
    release.report(f"- Created release PR: {pr['html_url']}")


def resolve_release(mode, requested, event_sha):
    current = main_head()
    if mode == "release":
        entries = gh(f"commits/{require_sha(event_sha)}/pulls?per_page=100", paginate=True)
        candidates = [pr for page in entries for pr in page if pr.get("merge_commit_sha") == event_sha
                      and (pr.get("head") or {}).get("ref", "").startswith(DEPLOY)
                      and ((pr.get("head") or {}).get("repo") or {}).get("full_name", "").lower() == REPOSITORY.lower()]
        if not candidates:
            return None
        if len(candidates) != 1:
            raise ReleaseError("More than one release PR matches the merge commit.")
        pr = gh(f"pulls/{int(candidates[0]['number'])}")
        version = pr["head"]["ref"].removeprefix(DEPLOY)
    elif mode in ("resume", "dry-run"):
        version = requested
        if not release.version_key(version):
            raise ReleaseError("Specify a reserved version for dry-run or resume.")
        matching = version_prs(version, pulls())
        if len(matching) != 1:
            raise ReleaseError("Expected exactly one PR for the reserved version.")
        pr = gh(f"pulls/{int(matching[0]['number'])}")
    else:
        raise ReleaseError("Unexpected publication mode.")
    verify_reservation_rules()
    record = reservation(version)
    verify_reservation_proof(record)
    if cancelled(version, record):
        raise ReleaseError("The release reservation was cancelled.")
    sha = validate_merge(pr, record, current)
    merged_at = datetime.fromisoformat(pr["merged_at"].replace("Z", "+00:00"))
    reject_superseded(version, merged_at)
    if mode == "release" and sha != event_sha:
        raise ReleaseError("The merge commit differs from the push event.")
    return version, sha, current


def reject_superseded(version, merged_at=None):
    all_reservations = refs("tags/" + RESERVATION)
    for name in all_reservations:
        other = name.removeprefix("tags/" + RESERVATION)
        if release.version_key(other) and release.version_key(other) > release.version_key(version):
            later = reservation(other, all_reservations)
            prepared_at = datetime.fromisoformat(later["prepared_at"].replace("Z", "+00:00"))
            if merged_at is None or prepared_at <= merged_at:
                raise ReleaseError("A newer release was reserved before this PR was merged.")


def ci():
    with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as handle:
        event = json.load(handle)
    item = event.get("pull_request") or {}
    head = item.get("head") or {}
    if not head.get("ref", "").startswith(DEPLOY):
        return
    if (head.get("repo") or {}).get("full_name", "").lower() != REPOSITORY.lower():
        return
    version = head["ref"].removeprefix(DEPLOY)
    pr = gh(f"pulls/{int(item['number'])}")
    verify_reservation_rules()
    record = reservation(version)
    verify_reservation_proof(record)
    if cancelled(version, record):
        raise ReleaseError("The release reservation was cancelled.")
    reject_superseded(version)
    verify_pr(pr, record, merged=False)
    if tree(main_head()) != tree(record["base"]):
        raise ReleaseError("main changed since the release reservation.")
    merge_sha = pr.get("merge_commit_sha")
    for _ in range(6):
        if merge_sha:
            break
        time.sleep(5)
        pr = gh(f"pulls/{int(item['number'])}")
        verify_pr(pr, record, merged=False)
        merge_sha = pr.get("merge_commit_sha")
    if not merge_sha:
        raise ReleaseError("GitHub has not produced a merge preview yet. Rerun CI.")
    preview = commit(merge_sha)
    if preview["tree"]["sha"] != tree(record["head"]):
        raise ReleaseError("The merge preview would change the reserved source tree.")


def main():
    action = sys.argv[1]
    {"prepare-auth": app_auth, "prepare": prepare, "reserve": reserve, "open-pr": open_pr, "ci": ci}[action]()


if __name__ == "__main__":
    try:
        main()
    except (ReleaseError, OSError, ValueError, TypeError, KeyError, IndexError) as error:
        release.report(f"- Release control failed: {error}")
        sys.exit(1)
