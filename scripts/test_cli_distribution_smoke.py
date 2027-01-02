"""Negative controls for the native distribution smoke tests."""

import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "cli_smoke", Path(__file__).with_name("cli-distribution-smoke.py")
)
smoke = importlib.util.module_from_spec(spec)
spec.loader.exec_module(smoke)


class CLISmokeTest(unittest.TestCase):
    def test_smoke_build_uses_packaged_cli_version(self):
        def build(args, *rest):
            self.assertIn("Version=jm-cli[1.2.3]", args[args.index("-ldflags")+1])
            Path(args[args.index("-o")+1]).write_bytes(b"jm-cli[1.2.3]")
            return subprocess.CompletedProcess(args, 0)

        with tempfile.TemporaryDirectory() as d, patch.object(smoke, "run", build):
            smoke.prepare(Path(d) / "dist", "1.2.3", "linux-amd64", ("jm", "jmctl"), None)

    def test_supported_tools(self):
        self.assertEqual(smoke.target("Linux", "x86_64"), ("linux-amd64", ("jm", "jmctl")))
        self.assertEqual(smoke.target("Windows", "AMD64"), ("windows-amd64", ("jm", "jmctl")))
        self.assertEqual(smoke.target("Linux", "aarch64"), ("linux-arm64", ("jm",)))
        self.assertEqual(smoke.target("Darwin", "arm64"), ("darwin-arm64", ("jm",)))
        for system, arch in [("Windows", "arm64"), ("Linux", "riscv64")]:
            with self.assertRaises(smoke.Failure):
                smoke.target(system, arch)

    def test_all_installer_calls_disable_path_and_use_local_source(self):
        base = Path.cwd() / "test root"
        for platform in ["linux-amd64", "windows-amd64", "darwin-arm64"]:
            cmd = smoke.installer(platform, base / "dist", base / "bin", "1.2.3")
            windows = platform.startswith("windows")
            self.assertIn("-NoPath" if windows else "--no-path", cmd)
            pos = cmd.index("-Source" if windows else "--source")
            self.assertEqual(cmd[pos + 1], base / "dist")
            tool = cmd.index("-Tool" if windows else "--tool")
            self.assertEqual(cmd[tool + 1], "both" if platform.endswith("amd64") else "jm")

    def test_guard_cannot_pass_on_unrelated_error_or_on_output_echo(self):
        def result(code, reason):
            body = {"schemaVersion": 1, "operation": "self-update", "tool": "jmctl",
                    "exitCode": 4, "error": reason}
            return subprocess.CompletedProcess([], code, json.dumps(body), "")

        smoke.verify_report(result(4, "use jmctl upgrade"), "jmctl", 4, "jmctl upgrade")
        for code, reason in [(4, "unexpected-detail"), (0, "jmctl upgrade")]:
            with self.assertRaises(smoke.Failure) as err:
                smoke.verify_report(result(code, reason), "jmctl", 4, "jmctl upgrade")
            self.assertNotIn(reason, str(err.exception))

    def test_check_is_read_only_for_receipts_and_binaries(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            installed = root / "jm"
            installed.write_bytes(b"fixture")
            receipt = root / ".jm.install"
            receipt.write_text("1.2.3 fake\n", encoding="ascii")
            before = smoke.snapshot(root)
            receipt.write_text("1.2.4 fake\n", encoding="ascii")
            self.assertNotEqual(before, smoke.snapshot(root))
            (root / ".jm.install.lock").mkdir()
            with self.assertRaises(smoke.Failure):
                smoke.snapshot(root)

    def test_powershell_runtime_cache_is_not_a_profile(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cache = root / "AppData/Local/Microsoft/Windows/PowerShell/StartupProfileData-NonInteractive"
            cache.parent.mkdir(parents=True)
            profile = root / ".profile"
            profile.write_bytes(b"untouched")
            before = smoke.home_state(root)
            cache.write_bytes(b"cache")
            self.assertEqual(before, smoke.home_state(root))
            profile.write_bytes(b"modified")
            self.assertNotEqual(before, smoke.home_state(root))
            profile.write_bytes(b"untouched")
            (cache.parent / "profile.ps1").write_bytes(b"unexpected")
            self.assertNotEqual(before, smoke.home_state(root))

    def test_swapped_guard_cannot_pass_on_partial_install(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "jm-linux-amd64").write_bytes(b"fixture")

            def reject_halfway(args, base, env):
                (base / "rejected" / "jm").write_bytes(b"unexpected")
                return subprocess.CompletedProcess(args, 1, "", "")

            with patch.object(smoke, "run", side_effect=reject_halfway), \
                    self.assertRaisesRegex(smoke.Failure, "partial"):
                smoke.reject_swapped_binary(root, "linux-amd64", root, {})

    def test_swapped_guard_requires_identity_rejection(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "jm-windows-amd64.exe").write_bytes(b"fixture")
            proc = subprocess.CompletedProcess([], 1, "", "missing dependency")
            with patch.object(smoke, "run", return_value=proc), \
                    self.assertRaisesRegex(smoke.Failure, "unrelated"):
                smoke.reject_swapped_binary(root, "windows-amd64", root, {})


if __name__ == "__main__":
    unittest.main()
