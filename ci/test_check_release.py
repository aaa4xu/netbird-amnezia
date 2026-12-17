from contextlib import redirect_stdout
import io
import os
import subprocess
import unittest
from unittest.mock import patch

import check_release


@patch.dict(os.environ, GITHUB_REPOSITORY="example/project")
class ReleaseTest(unittest.TestCase):
    def simulate(self, component, versions, issues=""):
        with patch.object(check_release, "gh", side_effect=[versions, issues, "created"]) as api, \
                redirect_stdout(io.StringIO()):
            check_release.check(component)
        return [call.args for call in api.call_args_list]

    def test_amnezia_picks_highest_stable_tag(self):
        tags = "v4.0.0-rc.1\nv3.10.20261201\nv3.9.20261222\nlatest"
        pin = "+\tgithub.com/amnezia-vpn/amneziawg-go/v3 v3.1.20261116\n"
        with patch("pathlib.Path.read_text", return_value=pin + pin.rstrip() + " h1:checksum\n"):
            tags, issues, post = self.simulate("amneziawg-go", tags)
        self.assertIn("/tags?", tags[0])
        self.assertIn("--paginate", tags)
        self.assertIn("state=all", issues[0])
        self.assertIn("--paginate", issues)
        self.assertIn("title=Update AmneziaWG Go to v3.10.20261201", post)
        self.assertIn("/compare/v3.1.20261116...v3.10.20261201", " ".join(post))

    def test_netbird_components_and_closed_issues_are_independent(self):
        for component in ("netbird", "android-client"):
            repo = f"netbirdio/{component}"
            marker = f"<!-- upstream-release:{repo}@v99.0.0 -->"
            release, _, post = self.simulate(component, "v99.0.0", marker.replace("99", "98"))
            self.assertEqual(release[0], f"repos/{repo}/releases/latest")
            self.assertEqual(post[:3], ("repos/example/project/issues", "--method", "POST"))
            self.assertIn(marker, " ".join(post))
            self.assertEqual(len(self.simulate(component, "v99.0.0", marker)), 2)

    def test_current_or_older_version_does_not_query_issues(self):
        for component in check_release.NAMES:
            self.assertEqual(len(self.simulate(component, "v0.0.0")), 1)
        with patch("pathlib.Path.read_text", return_value="+\tgithub.com/amnezia-vpn/amneziawg-go/v3 v3.1.0"):
            self.assertEqual(len(self.simulate("amneziawg-go", "v3.1.0")), 1)

    def test_issue_lookup_failure_stops_the_run(self):
        with self.assertRaises(subprocess.CalledProcessError):
            self.simulate("netbird", "v99.0.0", subprocess.CalledProcessError(1, ["gh"]))
