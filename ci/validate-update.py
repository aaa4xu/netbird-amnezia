"""Validate the candidate without evaluating any Nix from the bot branch."""
import json
from pathlib import Path
import re
import subprocess
import sys

LOCK = "flake.lock"
HASHES = ("android/go-deps-hash.nix", "netbird/vendor-hash.nix")
SHA256 = r"sha256-[A-Za-z0-9+/]{43}="


def git(*args):
    return subprocess.check_output(["git", *args], text=True)


def validate_lock(before, after):
    old = before["nodes"]["netbird"]["locked"]
    new = after["nodes"]["netbird"]["locked"]
    if not re.fullmatch(r"[a-f0-9]{40}", new["rev"]) or new["rev"] == old["rev"]:
        raise ValueError("expected a different NetBird commit")
    if not re.fullmatch(SHA256, new["narHash"]) or type(new["lastModified"]) is not int:
        raise ValueError("invalid NetBird lock metadata")
    for field in ("rev", "narHash", "lastModified"):
        old[field] = new[field]
    if before != after:
        raise ValueError("update changed another input or the source identity")


def validate(base, head=None):
    if head and git("show", "-s", "--format=%P", head).strip() != git("rev-parse", base).strip():
        raise ValueError("expected one bot commit on the current main")
    revisions = [base, head] if head else [base]
    changes = git("diff", "--no-renames", "--name-only", "-z", *revisions, "--")
    files = set(changes.split("\0")) - {""}
    if LOCK not in files or files - {LOCK, *HASHES}:
        raise ValueError(f"unexpected update files: {files}")
    if git("diff", "--summary", *revisions, "--"):
        raise ValueError("file creation, removal or mode change in update")

    def read(path):
        return git("show", f"{head}:{path}") if head else Path(path).read_text()

    validate_lock(json.loads(git("show", f"{base}:{LOCK}")), json.loads(read(LOCK)))
    for path in HASHES:
        if not re.fullmatch(f'"{SHA256}"\\n?', read(path)):
            raise ValueError(f"expected a single quoted SRI hash in {path}")


if __name__ == "__main__":
    validate(*sys.argv[1:])
