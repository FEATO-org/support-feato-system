"""Publish the companion migration image without changing legacy Bot metadata."""
import json
import os
import subprocess
import sys
import tarfile

from release import output, report, validate_dispatch, version_key, check_legacy_workflow
from services import (
    IMAGE, LABEL, Registry, ReleaseError, archive_image, command, digest,
    require_sha, require_digest, verify_labels, check_config,
)

COMPONENT = "io.feato.sfs.component"
SCHEMA = "io.feato.sfs.schema-sha256"


def schema_at(sha):
    # The revision comes from the existing signed release reservation.
    require_sha(sha)
    files = command("git", "ls-tree", "--name-only", sha, "Dockerfile.migration")
    if not files.strip():
        return ""
    if files.strip() != "Dockerfile.migration":
        raise ReleaseError("Unexpected migration Dockerfile tree entry.")
    result = subprocess.run(["git", "show", f"{sha}:db/schema.sql"], capture_output=True)
    if result.returncode or not result.stdout:
        raise ReleaseError("Could not read the pinned migration schema.")
    return digest(result.stdout).removeprefix("sha256:")


def tags(version, sha):
    if not version_key(version):
        raise ReleaseError("Invalid migration release version.")
    require_sha(sha)
    names = (f"migration-{version}", f"migration-sha-{sha}")
    if any(len(name) > 128 for name in names):
        raise ReleaseError("Migration tag exceeds registry tag length.")
    return names


def verify_component(labels, version, sha, schema):
    verify_labels(labels, version, sha)
    if labels.get(COMPONENT) != "migration" or labels.get(SCHEMA) != schema:
        raise ReleaseError("Migration image component or schema hash does not match.")


def inspect(registry, version, sha, schema):
    names = tags(version, sha)
    found = [registry.manifest(name) for name in names]
    if all(found) and found[0] != found[1]:
        raise ReleaseError("Migration version and SHA tags disagree.")
    manifest = found[0] or found[1]
    if manifest:
        verify_component(registry.labels(manifest), version, sha, schema)
    return manifest


def plan(registry, version, sha, mode):
    schema = schema_at(sha)
    if not schema:
        return {"required": "false", "build": "false", "digest": "", "schema": ""}
    manifest = inspect(registry, version, sha, schema)
    report(
        f"- Migration schema SHA-256: `{schema}`",
        f"- Existing migration digest: `{manifest[0] if manifest else 'none'}`",
    )
    return {
        "required": "true", "build": "true" if not manifest or mode == "dry-run" else "false",
        "digest": manifest[0] if manifest else "", "schema": schema,
    }


def verified_archive(path, version, sha, schema):
    manifest = archive_image(path, version, sha)
    with tarfile.open(path) as archive:
        config_digest = require_digest(json.loads(manifest[1])["config"]["digest"])
        handle = archive.extractfile("blobs/sha256/" + config_digest.split(":")[1])
        if handle is None:
            raise ReleaseError("Migration archive lacks image config.")
        raw = handle.read()
        if digest(raw) != config_digest:
            raise ReleaseError("Migration archive config digest mismatch.")
        verify_component(check_config(json.loads(raw)), version, sha, schema)
    return manifest


def publish(registry, version, sha, schema, planned_digest, path):
    current = inspect(registry, version, sha, schema)
    if (current[0] if current else "") != planned_digest:
        raise ReleaseError("Migration image changed since planning; dispatch resume.")
    manifest = current
    if manifest is None:
        if not path:
            raise ReleaseError("No verified migration archive available.")
        manifest = verified_archive(path, version, sha, schema)
        command("skopeo", "copy", "--preserve-digests", f"oci-archive:{path}",
                f"docker://{IMAGE}@{manifest[0]}")
        if registry.manifest(manifest[0]) != manifest:
            raise ReleaseError("Registry did not preserve migration manifest.")
    verify_component(registry.labels(manifest), version, sha, schema)
    for name in tags(version, sha):
        existing = registry.manifest(name)
        if existing is None:
            registry.put(name, manifest)
        elif existing != manifest:
            raise ReleaseError(f"Migration tag {name} would be overwritten.")
        if registry.manifest(name) != manifest:
            raise ReleaseError(f"Migration tag {name} could not be verified.")
    report(
        f"- Migration deployment: `{IMAGE}:migration-{version}@{manifest[0]}`",
        f"- Migration source tag: `migration-sha-{sha}`",
        f"- Migration schema SHA-256: `{schema}`",
    )
    return manifest[0]


def main(action):
    mode = os.environ["RELEASE_MODE"]
    requested = os.environ.get("RESUME_VERSION", "")
    event_sha = validate_dispatch(mode, requested)
    version, sha = os.environ["VERSION"], require_sha(os.environ["TARGET_SHA"])
    tags(version, sha)
    if requested and requested != version:
        raise ReleaseError("Migration version differs from requested release.")
    if action == "plan":
        output(plan(Registry(), version, sha, mode))
        return
    schema = schema_at(sha)
    if not schema or schema != os.environ["MIGRATION_SCHEMA"]:
        raise ReleaseError("Migration schema differs from the release plan.")
    if action == "archive":
        manifest = verified_archive(os.environ["MIGRATION_ARCHIVE"], version, sha, schema)
        report(f"- Built migration OCI digest: `{manifest[0]}`")
    elif action == "publish" and mode in ("release", "resume"):
        from control import resolve_release
        target = resolve_release(mode, requested, event_sha)
        if target is None or target[:2] != (version, sha):
            raise ReleaseError("The authorized release PR no longer matches the migration plan.")
        check_legacy_workflow()
        planned = os.environ["MIGRATION_PLANNED_DIGEST"]
        if planned:
            require_digest(planned)
        publish(Registry(write=True), version, sha, schema, planned,
                os.environ.get("MIGRATION_ARCHIVE", ""))
    else:
        raise ReleaseError("Unexpected migration publication action.")


if __name__ == "__main__":
    try:
        main(sys.argv[1])
    except ReleaseError as error:
        report(f"- Migration publication error: {error}")
        sys.exit(1)
    except (OSError, ValueError, TypeError, KeyError, IndexError, tarfile.TarError) as error:
        report(f"- Migration publication could not verify state ({type(error).__name__}).")
        sys.exit(1)
