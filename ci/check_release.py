"""Notify once per stable upstream tag newer than our pin."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys

NAMES = {"amneziawg-go": "AmneziaWG Go", "netbird": "NetBird Core", "android-client": "NetBird Android"}
STABLE = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+")


def gh(*args):
    return subprocess.check_output(["gh", "api", *args], text=True).strip()


def version(tag):
    if not STABLE.fullmatch(tag):
        raise ValueError(f"Expected a stable version tag, got {tag!r}")
    return tuple(map(int, tag[1:].split(".")))


def check(component):
    name = NAMES[component]
    if component == "amneziawg-go":
        # AmneziaWG Go publishes Git tags without GitHub Releases.
        repo = "amnezia-vpn/amneziawg-go"
        source = "netbird/patches/android-tunnel.patch"
        current, = re.findall(r"^\+\s+github\.com/amnezia-vpn/amneziawg-go/v\d+\s+(\S+)$",
                              Path(source).read_text(), re.M)
        tags = gh(f"repos/{repo}/tags?per_page=100", "--paginate", "--jq", ".[].name")
        latest = max(filter(STABLE.fullmatch, tags.splitlines()), key=version)
        link = "tree"
    else:
        pin = json.loads(Path("flake.lock").read_text())["nodes"][component]["original"]
        repo = f"{pin['owner']}/{pin['repo']}"
        source = "flake.nix"
        current = pin["ref"].removeprefix("refs/tags/")
        latest = gh(f"repos/{repo}/releases/latest", "--jq", ".tag_name")
        link = "releases/tag"

    print(f"{name} · pinned {current} · latest {latest}")
    if version(latest) <= version(current):
        return

    project = os.environ["GITHUB_REPOSITORY"]
    issues = f"repos/{project}/issues"
    marker = f"<!-- upstream-release:{repo}@{latest} -->"
    existing = gh(f"{issues}?state=all&per_page=100&creator=github-actions%5Bbot%5D",
                  "--paginate", "--jq", '.[] | select(.pull_request == null) | .body // ""')
    if marker in existing:
        print("Already reported")
        return

    url = f"https://github.com/{repo}"
    body = (f"[{name} {latest}]({url}/{link}/{latest}) is available.\n\n"
            f"Current pin [{current}](https://github.com/{project}/blob/main/{source}) · "
            f"[Compare changes]({url}/compare/{current}...{latest})\n\n{marker}")
    print(gh(issues, "--method", "POST", "-f", f"title=Update {name} to {latest}",
             "-f", f"body={body}", "--jq", ".html_url"))


if __name__ == "__main__":
    check(sys.argv[1])
