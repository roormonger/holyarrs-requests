"""Write catalog.json, the Silo plugin repository index, for one release.

Usage: update_catalog.py <owner/name> <tag>
Reads the release's checksums.txt and the manifest.json at the tagged commit.
"""
import json
import os
import re
import sys
import urllib.request

repo, tag = sys.argv[1], sys.argv[2]
base = f"https://github.com/{repo}"
download = f"{base}/releases/download/{tag}/"


def get(url):
    # Runners share IP addresses, so unauthenticated GitHub API calls get
    # rate limited. The workflow's token avoids that.
    request = urllib.request.Request(url)
    token = os.environ.get("GITHUB_TOKEN")
    if token and url.startswith("https://api.github.com/"):
        request.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(request, timeout=30) as resp:
        return resp.read().decode()


commit = json.loads(get(f"https://api.github.com/repos/{repo}/commits/{tag}"))["sha"]
manifest = json.loads(get(f"https://raw.githubusercontent.com/{repo}/{commit}/manifest.json"))
manifest.pop("checksum", None)
if manifest["version"] != tag.removeprefix("v"):
    sys.exit(f"manifest version {manifest['version']} does not match tag {tag}")

binaries = {}
for line in get(download + "checksums.txt").splitlines():
    digest, name = line.split()
    m = re.fullmatch(r"plugin-([a-z0-9]+)-([a-z0-9]+)", name)
    if m:
        binaries[f"{m[1]}/{m[2]}"] = {"url": download + name, "checksum": digest}
if not binaries:
    sys.exit("checksums.txt lists no plugin binaries")

catalog = {
    "plugins": [
        {
            "manifest": manifest,
            "repo_url": base,
            "checksums_url": download + "checksums.txt",
            "bundle_url": download + "plugin.sigstore.json",
            "binaries": dict(sorted(binaries.items())),
            "tag": tag,
            "source_commit": commit,
        }
    ]
}
with open("catalog.json", "w") as f:
    json.dump(catalog, f, indent=2)
    f.write("\n")
