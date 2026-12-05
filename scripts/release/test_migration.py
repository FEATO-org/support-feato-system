import unittest
from unittest.mock import patch

import migration
from services import LABEL, SOURCE, ReleaseError


VERSION = "2026-12-05.1"
SHA = "a" * 40
SCHEMA = "b" * 64
MANIFEST = ("sha256:" + "c" * 64, b"manifest")


class FakeRegistry:
    def __init__(self):
        self.refs = {}
        self.writes = []
        self.metadata = {
            LABEL + "source": SOURCE,
            LABEL + "version": VERSION,
            LABEL + "revision": SHA,
            migration.COMPONENT: "migration",
            migration.SCHEMA: SCHEMA,
        }

    def manifest(self, ref):
        return self.refs.get(ref)

    def labels(self, manifest):
        return self.metadata

    def put(self, ref, manifest):
        self.writes.append(ref)
        self.refs[ref] = manifest


class MigrationPublicationTest(unittest.TestCase):
    def setUp(self):
        self.registry = FakeRegistry()
        self.version_tag, self.sha_tag = migration.tags(VERSION, SHA)

    def test_legacy_target_skips(self):
        with patch.object(migration, "schema_at", return_value=""):
            self.assertEqual(migration.plan(self.registry, VERSION, SHA, "resume")["required"], "false")

    def test_missing_image_requires_build(self):
        with patch.object(migration, "schema_at", return_value=SCHEMA):
            self.assertEqual(migration.plan(self.registry, VERSION, SHA, "release")["build"], "true")

    def test_resume_repairs_missing_tag_without_rebuild(self):
        self.registry.refs[self.version_tag] = MANIFEST
        with patch.object(migration, "schema_at", return_value=SCHEMA):
            result = migration.plan(self.registry, VERSION, SHA, "resume")
        self.assertEqual(result["build"], "false")
        self.assertEqual(result["digest"], MANIFEST[0])
        migration.publish(self.registry, VERSION, SHA, SCHEMA, MANIFEST[0], "")
        self.assertEqual(self.registry.writes, [self.sha_tag])

    def test_new_image_copies_exact_digest(self):
        self.registry.refs[MANIFEST[0]] = MANIFEST
        with patch.object(migration, "verified_archive", return_value=MANIFEST), patch.object(migration, "command") as copy:
            migration.publish(self.registry, VERSION, SHA, SCHEMA, "", "migration.oci.tar")
        copy.assert_called_once_with("skopeo", "copy", "--preserve-digests", "oci-archive:migration.oci.tar",
                                    f"docker://{migration.IMAGE}@{MANIFEST[0]}")
        self.assertEqual(self.registry.writes, [self.version_tag, self.sha_tag])

    def test_conflicting_tags_fail_closed(self):
        self.registry.refs[self.version_tag] = MANIFEST
        self.registry.refs[self.sha_tag] = ("sha256:" + "d" * 64, b"other")
        with self.assertRaises(ReleaseError):
            migration.inspect(self.registry, VERSION, SHA, SCHEMA)

    def test_wrong_schema_or_component_rejected(self):
        self.registry.refs[self.version_tag] = MANIFEST
        self.registry.metadata[migration.SCHEMA] = "d" * 64
        with self.assertRaises(ReleaseError):
            migration.inspect(self.registry, VERSION, SHA, SCHEMA)
        self.registry.metadata[migration.SCHEMA] = SCHEMA
        self.registry.metadata[migration.COMPONENT] = "bot"
        with self.assertRaises(ReleaseError):
            migration.inspect(self.registry, VERSION, SHA, SCHEMA)

    def test_changed_plan_fails_closed(self):
        self.registry.refs[self.version_tag] = MANIFEST
        with self.assertRaises(ReleaseError):
            migration.publish(self.registry, VERSION, SHA, SCHEMA, "", "")
        self.assertEqual(self.registry.writes, [])

    def test_dry_run_rebuilds_without_publication(self):
        self.registry.refs[self.version_tag] = MANIFEST
        with patch.object(migration, "schema_at", return_value=SCHEMA):
            self.assertEqual(migration.plan(self.registry, VERSION, SHA, "dry-run")["build"], "true")
        self.assertEqual(self.registry.writes, [])


if __name__ == "__main__":
    unittest.main()
