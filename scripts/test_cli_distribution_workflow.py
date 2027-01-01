"""发布身份隔离和用户安装入口。只解析配置，不访问发布端。"""

import unittest
from pathlib import Path

from workflow_contract import load


class DistributionContract(unittest.TestCase):
    def setUp(self):
        self.ci = load(".github/workflows/ci.yml")
        self.release = load(".github/workflows/release.yml")
        self.jobs = self.release["jobs"]

    def test_ci_has_no_registry_write_permission(self):
        self.assertEqual(self.ci["permissions"], {"contents": "read"})
        for job in self.ci["jobs"].values():
            self.assertNotIn("write", job.get("permissions", {}).values())
            self.assertNotIn("--publish", str(job))
            self.assertNotIn("container-publish.yml", str(job))
        self.assertIn("scripts/install-cli.test.ps1", str(self.ci["jobs"]["jmctl-lifecycle-windows"]))
        posix = self.ci["jobs"]["cli-install"]
        self.assertIn("scripts/install-cli.test.sh", str(posix))
        self.assertIn("cli-distribution-smoke.py", str(posix))
        self.assertIn("build-npm-packages.test.js", str(self.ci["jobs"]))
        self.assertIn("jm-image-web", str(self.ci["jobs"]["web-static"]))
        self.assertEqual(self.ci["jobs"]["images"]["needs"], "web-static")
        self.assertEqual(self.ci["jobs"]["images"]["uses"], "./.github/workflows/container-images.yml")
        self.assertNotIn("reuse_release", self.ci["jobs"]["images"].get("with", {}))

    def test_each_jm_asset_is_built_once(self):
        steps = self.jobs["build"]["steps"]
        jm, = [s for s in steps if "JM_TARGETS" in s.get("env", {})]
        self.assertIn('case "${{ matrix.os }}/$os" in', jm["run"])
        self.assertIn("windows/windows|linux/linux|linux/darwin", jm["run"])
        self.assertIn("*) continue", jm["run"])

    def test_publishers_require_verified_release(self):
        self.assertIn("verify-ci", self.jobs["prepare-embeds"]["needs"])
        for name in ("npmjs", "github-npm", "ghcr"):
            job = self.jobs[name]
            self.assertIn("metadata", job["needs"])
            self.assertIn("release", job["needs"])
            for guard in ("wcpe/JianManager", "needs.metadata.outputs.is_release == 'true'",
                          "needs.metadata.outputs.release_tag", "github.ref"):
                self.assertIn(guard, job["if"])
            self.assertEqual(job["permissions"]["contents"], "read")
        self.assertIn("images", self.jobs["release"]["needs"])
        self.assertIn("images", self.jobs["ghcr"]["needs"])
        self.assertEqual(self.jobs["images"]["with"]["reuse_release"], "true")
        self.assertIn("needs.metadata.outputs.version", self.jobs["images"]["with"]["version"])
        self.assertEqual(self.jobs["ghcr"]["uses"], "./.github/workflows/container-publish.yml")
        self.assertEqual(self.jobs["ghcr"]["permissions"], {"contents": "read", "packages": "write"})

    def test_oidc_and_github_registry_are_isolated(self):
        self.assertNotIn("NPM_TOKEN", str(self.release))
        self.assertNotIn("--publish", str(self.jobs["release"]))
        for name, registry, permission in (("npmjs", "npmjs", "id-token"), ("github-npm", "github", "packages")):
            job = self.jobs[name]
            self.assertEqual(job["permissions"], {"contents": "read", permission: "write"})
            steps = job["steps"]
            self.assertTrue(any(s.get("with", {}).get("pattern") == "binaries-*" for s in steps))
            self.assertTrue(any(s.get("with", {}).get("node-version") == "24" for s in steps))
            publishing = [s for s in steps if "--publish" in s.get("run", "")]
            self.assertEqual(len(publishing), 1)
            self.assertIn("--publish --registry " + registry, publishing[0]["run"])
            self.assertIn("needs.metadata.outputs.version", str(job))
            if registry == "npmjs":
                self.assertNotIn("NODE_AUTH_TOKEN", str(job))
                self.assertNotIn("registry-url", str(job))
            else:
                self.assertEqual(publishing[0]["env"]["NODE_AUTH_TOKEN"], "${{ github.token }}")

    def test_installers_are_in_release_before_checksums(self):
        commands = "\n".join(step.get("run", "") for step in self.jobs["release"]["steps"])
        for ext in ("sh", "ps1"):
            path = "scripts/install-cli." + ext
            self.assertTrue((Path(__file__).resolve().parent.parent / path).is_file())
            self.assertLess(commands.index(path), commands.index("sha256sum *"))
        self.assertLess(commands.index("--dry-run"), commands.index("gh release create"))
