"""Exercise the updater offline, including its Git and Nix failure boundaries."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
ANDROID = "android/go-deps-hash.nix"
VENDOR = "netbird/vendor-hash.nix"
A = "sha256-" + "A" * 43 + "="
B = "sha256-" + "B" * 42 + "A="

# This is the three-line fixed-output diagnostic emitted by Nix. The mock
# also checks the candidate files as seen by the final verification build.
NIX = r"""#!/usr/bin/env bash
set -eu
echo "$*" >> "$TRACE"
case "$*" in
  'build --no-link --no-update-lock-file path:.#netbird-server-src')
    [[ $MODE != patch ]] ;;
  'eval --raw --no-update-lock-file path:.#netbird.goModules.drvPath')
    echo /nix/store/linux.drv ;;
  'eval --raw --no-update-lock-file path:.#android-aar.goProxy.drvPath')
    echo /nix/store/android.drv ;;
  'build --no-link /nix/store/'*'.drv^out')
    [[ $MODE != hit ]] || exit 0
    drv=${3%^out}
    hash=$VENDOR_HASH
    if [[ $drv == /nix/store/android.drv ]]; then
      hash=$ANDROID_HASH
      case $MODE in
        nested) drv=/nix/store/dependency.drv ;;
        malformed) hash=broken ;;
        fetch) echo 'network failure' >&2; exit 1 ;;
      esac
    fi
    echo "error: hash mismatch in fixed-output derivation '$drv':" >&2
    echo "         specified: $ANDROID_HASH" >&2
    echo "            got:    $hash" >&2
    exit 1 ;;
  'build --no-link --no-update-lock-file path:.#netbird.goModules path:.#netbird-server.goModules path:.#android-aar.goProxy')
    [[ $MODE != verify ]] || exit 1
    [[ $MODE != hit ]] || exit 0
    [[ $(cat android/go-deps-hash.nix) == "\"$ANDROID_HASH\"" ]]
    [[ $(cat netbird/vendor-hash.nix) == "\"$VENDOR_HASH\"" ]] ;;
  *) exit 2 ;;
esac
"""


class UpdateTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.cwd = Path(tmp.name)
        for directory in ("android", "netbird", "server", "linux"):
            (self.cwd / directory).mkdir()
        for file in ("flake.nix", "flake.lock", ANDROID, VENDOR):
            shutil.copyfile(ROOT / file, self.cwd / file)
        (self.cwd / "nix").write_text(NIX)
        (self.cwd / "nix").chmod(0o755)
        self.git("init", "--quiet")
        self.git("add", "flake.lock", ANDROID, VENDOR)
        self.git("commit", "-qm", "base")
        self.lock = json.loads((self.cwd / "flake.lock").read_text())
        self.lock["nodes"]["netbird"]["locked"]["rev"] = "1" * 40
        self.save_lock()

    def git(self, *args):
        subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@example.org",
                        "-c", "commit.gpgsign=false", *args], cwd=self.cwd, check=True)

    def save_lock(self):
        (self.cwd / "flake.lock").write_text(json.dumps(self.lock))

    def validate(self, *revisions):
        return subprocess.run([sys.executable, ROOT / "ci/validate-update.py", *revisions],
                              cwd=self.cwd, capture_output=True).returncode

    def refresh(self, mode):
        env = dict(os.environ, PATH=f"{self.cwd}:{os.environ['PATH']}", MODE=mode,
                   TRACE=str(self.cwd / "trace"), ANDROID_HASH=A, VENDOR_HASH=B)
        return subprocess.run(["bash", ROOT / "ci/update-go-hash.sh"], env=env,
                              cwd=self.cwd, capture_output=True, text=True)

    def test_both_hashes_and_exact_commit(self):
        result = self.refresh("refresh")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads((self.cwd / ANDROID).read_text()), A)
        self.assertEqual(json.loads((self.cwd / VENDOR).read_text()), B)
        self.assertEqual(self.validate("HEAD"), 0)
        self.git("commit", "-qam", "candidate")
        self.assertEqual(self.validate("HEAD^", "HEAD"), 0)
        self.git("commit", "--allow-empty", "-qm", "extra")
        self.assertNotEqual(self.validate("HEAD^^", "HEAD"), 0)

    def test_failed_or_unnecessary_refresh_keeps_both_files(self):
        for mode in ("patch", "nested", "malformed", "fetch", "verify", "hit"):
            with self.subTest(mode=mode):
                result = self.refresh(mode)
                self.assertEqual(result.returncode == 0, mode == "hit", result.stderr)
                if mode == "patch":
                    self.assertEqual(len((self.cwd / "trace").read_text().splitlines()), 1)
                for file in (ANDROID, VENDOR):
                    self.assertEqual((self.cwd / file).read_bytes(), (ROOT / file).read_bytes())

    def test_reject_unrelated_changes(self):
        self.assertEqual(self.validate("HEAD"), 0)
        self.lock["nodes"]["nixpkgs"]["locked"]["rev"] = "2" * 40
        self.save_lock()
        self.assertNotEqual(self.validate("HEAD"), 0)

    def test_reject_nix_expression_and_extra_file(self):
        (self.cwd / VENDOR).write_text('builtins.readFile ./unexpected')
        self.assertNotEqual(self.validate("HEAD"), 0)
        shutil.copyfile(ROOT / VENDOR, self.cwd / VENDOR)
        self.git("add", "flake.nix")
        self.assertNotEqual(self.validate("HEAD"), 0)


if __name__ == "__main__":
    unittest.main()
