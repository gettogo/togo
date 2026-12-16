"""Offline regression tests for the TogoMosh package preparation step."""

import hashlib
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import prepare_protobuf as prep


class PreparationTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="mosh test ")
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name)
        self.target = self.base / prep.NAME

    def framework(self, root):
        framework = root / prep.NAME
        for path, target in prep.BROKEN.items():
            link = framework / path
            link.parent.mkdir(parents=True, exist_ok=True)
            link.symlink_to(target)
        (framework / "Headers").mkdir()
        (framework / "public").symlink_to("Headers")
        (framework / "binary").write_bytes(b"original")
        return framework

    def test_only_known_links_are_removed(self):
        framework = self.framework(self.base)
        prep.repair(framework)
        self.assertTrue((framework / "public").is_symlink())
        self.assertEqual((framework / "binary").read_bytes(), b"original")
        self.assertFalse(any((framework / p).is_symlink() for p in prep.BROKEN))

    def test_unexpected_link_target_fails_before_changes(self):
        framework = self.framework(self.base)
        link = framework / next(iter(prep.BROKEN))
        link.unlink()
        link.symlink_to("unexpected")
        with self.assertRaises(ValueError):
            prep.repair(framework)
        self.assertTrue(all((framework / p).is_symlink() for p in prep.BROKEN))

    def test_wrong_zip_never_extracted(self):
        with patch.object(prep, "download", lambda p: p.write_bytes(b"wrong")), \
                patch.object(prep.subprocess, "run") as extract:
            with self.assertRaises(ValueError):
                prep.prepare(self.base)
            extract.assert_not_called()
        self.assertFalse(self.target.exists())

    def test_interrupted_extraction_does_not_publish(self):
        def interrupt(args, **kwargs):
            self.framework(Path(args[-1]))
            raise OSError("interrupted")

        with patch.object(prep, "download", lambda p: p.touch()), \
                patch.object(prep, "ZIP_SHA", hashlib.sha256(b"").hexdigest()), \
                patch.object(prep.subprocess, "run", side_effect=interrupt):
            with self.assertRaises(OSError):
                prep.prepare(self.base)
        self.assertFalse(self.target.exists())

    def test_cold_install_publishes_only_verified_contents(self):
        expected = self.framework(self.base / "expected")
        prep.repair(expected)

        def extract(args, **kwargs):
            self.assertFalse(self.target.exists())
            self.framework(Path(args[-1]))

        with patch.object(prep, "download", lambda p: p.touch()), \
                patch.object(prep, "ZIP_SHA", hashlib.sha256(b"").hexdigest()), \
                patch.object(prep.subprocess, "run", side_effect=extract):
            with self.assertRaises(ValueError):
                prep.prepare(self.base)
            self.assertFalse(self.target.exists())
            with patch.object(prep, "TREE_SHA", prep.digest(expected)):
                prep.prepare(self.base)
        self.assertEqual(prep.digest(self.target), prep.digest(expected))

    def test_reuse_offline_and_refuse_modified_files(self):
        framework = self.framework(self.base)
        prep.repair(framework)
        with patch.object(prep, "TREE_SHA", prep.digest(framework)), \
                patch.object(prep, "download") as download:
            prep.prepare(self.base)
            (framework / "binary").write_bytes(b"changed")
            with self.assertRaises(ValueError):
                prep.prepare(self.base)
            download.assert_not_called()


if __name__ == "__main__":
    unittest.main()
