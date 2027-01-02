"""发布身份隔离和用户安装入口。只解析配置，不访问发布端。"""

import unittest
from pathlib import Path

from workflow_contract import load


class DistributionContract(unittest.TestCase):
    def test_retry_window_and_reproducible_inputs(self):
        prepare = str(self.jobs["prepare-embeds"]["steps"])
        self.assertIn("SOURCE_DATE_EPOCH", prepare)
        self.assertIn("APP_VERSION", prepare)
        images = load(".github/workflows/container-images.yml")["jobs"]["build"]
        for job in (self.jobs["prepare-embeds"], self.jobs["build"], self.jobs["release"], images):
            uploads = [s for s in job["steps"] if "actions/upload-artifact@" in s.get("uses", "")]
            self.assertTrue(uploads)
            for step in uploads:
                self.assertGreaterEqual(int(step["with"]["retention-days"]), 14)
        for job in ("npmjs", "github-npm"):
            self.assertIn("sha256sum --strict -c", str(self.jobs[job]))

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

    def test_smoke_and_web_use_distribution_version(self):
        import shutil
        import subprocess
        windows = str(self.ci["jobs"]["jmctl-lifecycle-windows"])
        self.assertIn('jm-cli[$version]', windows)
        if not shutil.which("make"):
            self.skipTest("需要 GNU Make")
        cmd = ["make", "-n", "build-web", "VERSION=1.2.3"]
        web = subprocess.check_output(cmd, text=True)
        self.assertIn('APP_VERSION="1.2.3"', web)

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
            self.assertTrue(any(s.get("with", {}).get("name") == "npm-packs-${{ needs.metadata.outputs.version }}" for s in steps))
            self.assertTrue(any(s.get("with", {}).get("node-version") == "24" for s in steps))
            publishing = [s for s in steps if "--publish" in s.get("run", "")]
            self.assertEqual(len(publishing), 1)
            self.assertIn("--publish --registry " + registry, publishing[0]["run"])
            if registry == "npmjs":
                self.assertIn("NPM_TRUSTED_PUBLISHER_BOOTSTRAP", str(job))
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

    def test_verify_release_tag_resolves_exact_remote_ref(self):
        import os
        import shutil
        import subprocess
        import tempfile
        if os.name == "nt" or not shutil.which("bash"):
            self.skipTest("需要原生 Bash")
        with tempfile.TemporaryDirectory() as d:
            for name, body in {
                "git": 'echo "$GITHUB_SHA"',
                "gh": """case "$2" in
                  */git/ref/tags/v1.2.3)
                    case "$SCENARIO" in
                      deleted) exit 1 ;;
                      moved) echo commit "$OTHER" ;;
                      annotated) echo tag "$OTHER" ;;
                      lightweight) echo commit "$GITHUB_SHA" ;;
                    esac ;;
                  */git/tags/"$OTHER") echo commit "$GITHUB_SHA" ;;
                  *) exit 1 ;;
                esac""",
            }.items():
                tool = Path(d) / name
                tool.write_text("#!/bin/sh\n" + body + "\n")
                tool.chmod(0o755)
            for case in ("deleted", "moved", "annotated", "lightweight"):
                result = subprocess.run(["bash", "scripts/verify-release-tag.sh"],
                    cwd=Path(__file__).resolve().parent.parent,
                    env=dict(PATH=d + os.pathsep + os.environ["PATH"], SCENARIO=case,
                             GITHUB_REPOSITORY="wcpe/JianManager", GITHUB_REF="refs/tags/v1.2.3",
                             GITHUB_SHA="1"*40, OTHER="2"*40), capture_output=True)
                self.assertEqual(result.returncode == 0, case in ("annotated", "lightweight"), case)

    def test_release_rechecks_tag_before_each_writer(self):
        self.assertEqual(self.release["concurrency"], {"group": "jianmanager-release", "queue": "max"})
        for job in ("release", "npmjs", "github-npm"):
            runs = "\n".join(s.get("run", "") for s in self.jobs[job]["steps"])
            write = "gh release create" if job == "release" else "--publish"
            self.assertIn("scripts/verify-release-tag", runs)
            self.assertLess(runs.index("scripts/verify-release-tag"), runs.index(write))
        release = self.jobs["release"]["steps"][-1]["run"]
        self.assertIn("--verify-tag", release)
        self.assertGreaterEqual(release.count("bash scripts/verify-release-tag.sh"), 3)
        for job in ("npmjs", "github-npm"):
            self.assertIn("GH_TOKEN", self.jobs[job]["steps"][-1]["env"])

    def test_release_reuses_matching_assets_and_rejects_mutation(self):
        commands = "\n".join(step.get("run", "") for step in self.jobs["release"]["steps"])
        self.assertIn("release_json=$(gh api", commands)
        self.assertIn(".draft == false and .prerelease == false", commands)
        self.assertIn("remote_assets=$(gh api --paginate", commands)
        self.assertIn("正式 Release 资产摘要不一致或缺失", commands)
        self.assertNotIn("gh release upload", commands)
        self.assertNotIn("--clobber", commands)

    def test_npm_publishers_consume_one_reviewed_archive(self):
        release_steps = self.jobs["release"]["steps"]
        self.assertIn("npm-packs-${{ needs.metadata.outputs.version }}", str(release_steps))
        for name in ("npmjs", "github-npm"):
            job = self.jobs[name]
            self.assertTrue(any(s.get("with", {}).get("name", "").startswith("npm-packs-") for s in job["steps"]))
            publish = [s for s in job["steps"] if "--publish" in s.get("run", "")]
            self.assertEqual(len(publish), 1)
            self.assertIn("--packs-dir npm-packs", publish[0]["run"])

    def test_npm_publishers_reuse_one_reviewed_archive(self):
        release_steps = self.jobs["release"]["steps"]
        release_commands = "\n".join(step.get("run", "") for step in release_steps)
        self.assertIn(".tmp/jm-npm-build/packs/manifest.json", release_commands)
        self.assertIn("npm-packs-", str(release_steps))
        self.assertIn("actions/upload-artifact@v7", str(release_steps))
        for name in ("npmjs", "github-npm"):
            commands = "\n".join(step.get("run", "") for step in self.jobs[name]["steps"])
            self.assertIn("npm-packs-", str(self.jobs[name]["steps"]))
            self.assertIn("--packs-dir npm-packs", commands)
            self.assertNotIn("binaries-*", str(self.jobs[name]["steps"]))
