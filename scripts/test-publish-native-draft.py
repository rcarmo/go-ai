#!/usr/bin/env python3
"""Exercise the CI draft publisher without real credentials or network calls."""

import hashlib
import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


SPEC = importlib.util.spec_from_file_location("publisher", Path(__file__).with_name("publish-native-draft.py"))
PUBLISHER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLISHER)
REPO = "rcarmo/go-ai"
DRAFT_ID = 479786823
TAG = "v1.10.0"
RUNTIME = "a" * 40
ENDPOINT = f"repos/{REPO}/releases/{DRAFT_ID}"


class DraftPublisherTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.directory = Path(scratch.name)
        self.sbom = b'{"bomFormat":"CycloneDX"}\n'
        self.checksum = f"{hashlib.sha256(self.sbom).hexdigest()}  sbom.cdx.json\n".encode()
        (self.directory / "sbom.cdx.json").write_bytes(self.sbom)
        (self.directory / "sbom.cdx.json.sha256").write_bytes(self.checksum)
        self.release = {
            "id": DRAFT_ID, "name": f"go-ai {TAG}", "tag_name": TAG, "draft": True,
            "prerelease": False, "published_at": None, "author": {"login": "rcarmo"},
            "html_url": f"https://github.com/{REPO}/releases/tag/{TAG}", "assets": [],
        }
        self.bytes_by_id = {}
        self.uploaded = []
        self.patches = 0
        self.deny_upload = False
        self.corrupt_upload = False
        api = patch.object(PUBLISHER, "api", side_effect=self.api)
        self.addCleanup(api.stop)
        api.start()
        tag = patch.object(PUBLISHER, "verify_tag")
        self.addCleanup(tag.stop)
        self.tag_check = tag.start()

    def add_asset(self, name, content):
        asset_id = len(self.bytes_by_id) + 1
        self.bytes_by_id[asset_id] = content
        self.release["assets"].append({"name": name, "id": asset_id, "size": len(content), "state": "uploaded"})

    def api(self, *args):
        if args == (ENDPOINT,):
            return json.dumps(self.release).encode()
        if args[0].startswith(f"repos/{REPO}/releases/assets/"):
            self.assertEqual(args[1:], ("-H", "Accept: application/octet-stream"))
            return self.bytes_by_id[int(args[0].split("/")[-1])]
        if args[:2] == ("--method", "POST"):
            name = Path(args[-1]).name
            self.assertEqual(args[2], f"https://uploads.github.com/{ENDPOINT}/assets?name={name}")
            self.assertNotIn(name, [asset["name"] for asset in self.release["assets"]])
            self.assertTrue(self.release["draft"])
            if self.deny_upload:
                raise subprocess.CalledProcessError(1, args)
            content = Path(args[-1]).read_bytes()
            self.add_asset(name, b"!" + content[1:] if self.corrupt_upload else content)
            self.uploaded.append(name)
            return b"{}"
        self.assertEqual(args, ("--method", "PATCH", ENDPOINT, "-F", "draft=false", "-f", "make_latest=true"))
        self.patches += 1
        self.release.update(draft=False, published_at="2026-12-18T00:00:00Z")
        return json.dumps(self.release).encode()

    def finish(self):
        PUBLISHER.finish_draft(REPO, DRAFT_ID, TAG, RUNTIME, self.directory)

    def test_publishes_only_after_upload_and_verification(self):
        self.finish()
        self.assertEqual(self.uploaded, list(PUBLISHER.ASSETS))
        self.assertEqual(self.patches, 1)
        self.assertFalse(self.release["draft"])
        self.assertEqual(self.tag_check.call_count, 2)

    def test_resumes_without_replacing_a_verified_asset(self):
        self.add_asset("sbom.cdx.json", self.sbom)
        self.finish()
        self.assertEqual(self.uploaded, ["sbom.cdx.json.sha256"])
        self.assertEqual(self.patches, 1)

    def test_refuses_unexpected_draft_or_asset(self):
        self.release["author"] = {"login": "somebody-else"}
        with self.assertRaisesRegex(ValueError, "not the expected draft"):
            self.finish()
        self.release["author"] = {"login": "rcarmo"}
        self.add_asset("sbom.cdx.json", b"!" + self.sbom[1:])
        with self.assertRaisesRegex(ValueError, "differs"):
            self.finish()
        self.assertEqual(self.uploaded, [])
        self.assertEqual(self.patches, 0)

    def test_denial_or_corrupted_upload_keeps_draft(self):
        self.deny_upload = True
        with self.assertRaises(subprocess.CalledProcessError):
            self.finish()
        self.deny_upload = False
        self.corrupt_upload = True
        with self.assertRaisesRegex(ValueError, "differs"):
            self.finish()
        self.assertEqual(self.patches, 0)
        self.assertTrue(self.release["draft"])

    def test_rejects_bad_local_checksum_before_tag_check(self):
        (self.directory / "sbom.cdx.json.sha256").write_bytes(b"incorrect\n")
        with self.assertRaisesRegex(ValueError, "checksum is invalid"):
            self.finish()
        self.tag_check.assert_not_called()
        self.assertEqual(self.patches, 0)


if __name__ == "__main__":
    unittest.main()
