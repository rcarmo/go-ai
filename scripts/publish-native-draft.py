#!/usr/bin/env python3
"""Finish an existing owner-created native release draft without replacing assets."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys


SCRIPTS = Path(__file__).resolve().parent
ASSETS = {"sbom.cdx.json": "application/json", "sbom.cdx.json.sha256": "text/plain"}


def api(*args):
    return subprocess.check_output(["gh", "api", *args])


def verify_tag(repo, tag, runtime):
    subprocess.run([
        sys.executable, SCRIPTS / "verify-native-release-tag.py", "--mode", "github",
        "--repo", repo, "--tag", tag, "--runtime-ref", runtime,
    ], check=True)


def release_assets(data, release_id, tag, draft):
    if (data.get("id") != release_id or data.get("tag_name") != tag or
            data.get("name") != f"go-ai {tag}" or data.get("author", {}).get("login") != "rcarmo" or
            data.get("prerelease") is not False or data.get("draft") is not draft or
            bool(data.get("published_at")) == draft):
        raise ValueError(f"release {release_id} is not the expected {'draft' if draft else 'published release'} for {tag}")
    assets = {}
    for asset in data["assets"]:
        name = asset["name"]
        if (name not in ASSETS or name in assets or asset.get("state") != "uploaded" or
                type(asset.get("id")) is not int or asset["id"] <= 0):
            raise ValueError(f"unexpected or incomplete asset {name!r}; refusing to replace assets")
        assets[name] = asset
    return assets


def verify_assets(repo, assets, expected):
    for name, asset in assets.items():
        content = expected[name]
        if (asset["size"] != len(content) or
                api(f"repos/{repo}/releases/assets/{asset['id']}", "-H", "Accept: application/octet-stream") != content):
            raise ValueError(f"draft asset {name} differs from the verified file")


def finish_draft(repo, release_id, tag, runtime, directory):
    endpoint = f"repos/{repo}/releases/{release_id}"
    expected = {name: (directory / name).read_bytes() for name in ASSETS}
    checksum = hashlib.sha256(expected["sbom.cdx.json"]).hexdigest()
    if expected["sbom.cdx.json.sha256"] != f"{checksum}  sbom.cdx.json\n".encode():
        raise ValueError("staged SBOM checksum is invalid or does not use the canonical filename")
    verify_tag(repo, tag, runtime)
    assets = release_assets(json.loads(api(endpoint)), release_id, tag, draft=True)
    verify_assets(repo, assets, expected)
    for name, content_type in ASSETS.items():
        if name not in assets:
            # Use the verified draft ID, never create a release or replace an asset.
            upload = f"https://uploads.github.com/{endpoint}/assets?name={name}"
            api("--method", "POST", upload, "-H", f"Content-Type: {content_type}", "--input", str(directory / name))

    confirmed = release_assets(json.loads(api(endpoint)), release_id, tag, draft=True)
    if confirmed.keys() != expected.keys():
        raise ValueError("the draft does not contain both canonical assets")
    verify_assets(repo, confirmed, expected)
    verify_tag(repo, tag, runtime)
    published = json.loads(api("--method", "PATCH", endpoint, "-F", "draft=false", "-f", "make_latest=true"))
    assets = release_assets(published, release_id, tag, draft=False)
    if {name: asset["id"] for name, asset in assets.items()} != {name: asset["id"] for name, asset in confirmed.items()}:
        raise ValueError("published asset IDs differ from the verified draft")
    print(f"Published {tag} from draft {release_id}: {published['html_url']}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--draft-id", type=int, required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--runtime-ref", required=True)
    parser.add_argument("--assets", type=Path, required=True)
    args = parser.parse_args()
    if (not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*", args.repo) or
            args.draft_id <= 0 or not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", args.tag) or
            not re.fullmatch(r"[a-f0-9]{40}", args.runtime_ref)):
        parser.error("expected repository, positive draft ID, native version tag and full runtime SHA")
    try:
        subprocess.run([
            sys.executable, SCRIPTS / "validate-sbom.py", args.assets / "sbom.cdx.json",
            args.assets / "sbom.cdx.json.sha256", "--expected-revision", args.tag[1:],
            "--expected-vcs-revision", args.runtime_ref, "--require-guests",
        ], check=True)
        finish_draft(args.repo, args.draft_id, args.tag, args.runtime_ref, args.assets)
    except (ValueError, KeyError, TypeError, OSError, subprocess.CalledProcessError) as err:
        sys.exit(f"Native draft publication stopped: {err}")


if __name__ == "__main__":
    main()
