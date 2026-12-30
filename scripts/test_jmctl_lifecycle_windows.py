"""Local, unprivileged tests for the Windows runner's safety boundaries."""

import importlib.util
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "jmctl_lifecycle", Path(__file__).with_name("jmctl-lifecycle-windows.py")
)
script = importlib.util.module_from_spec(spec)
spec.loader.exec_module(script)


class WindowsLifecycleTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        with patch.object(script, "reserve_ports", return_value=(31101, 31102, 31103)):
            self.case = script.Lifecycle(Path(temp.name), "1.2.3", "1.2.4")

    def test_random_logins_always_registered_for_redaction(self):
        first, second = self.case.new_password(), self.case.new_password()
        self.assertNotEqual(first, second)
        self.assertTrue(all(value in self.case.secrets for value in (first, second)))

    def test_not_a_local_installer(self):
        argv = ["test", "--source", ".", "--upgrade-source", "."]
        with patch.dict(os.environ, {"GITHUB_ACTIONS": "false"}), patch("sys.argv", argv), \
                patch.object(script, "system") as system, self.assertRaises(script.CheckFailed):
            script.main()
        system.assert_not_called()

    def test_permissions_diagnostics_only_report_the_failing_level(self):
        code = "acl-writer-0x00000040"
        for path, kind in ((self.case.base.parent, "volume"), (self.case.root, "root"),
                           (self.case.cp / "control-plane.yml", "config"),
                           (self.case.base / "unknown", "child")):
            message = f"denied: [{code}] test: {path}"
            self.assertEqual(self.case.permission_failure(message), kind + "/" + code)
        self.assertEqual(self.case.permission_failure("no details"), "unknown")

    @unittest.skipUnless(os.name == "nt", "requires the Windows security descriptor API")
    def test_fixture_creation_requests_only_system_and_administrators(self):
        # Exercise the real conversion without creating an administrator-only
        # directory on a developer's machine.
        from ctypes import wintypes as w
        import ctypes
        real = ctypes.WinDLL
        kernel = real("kernel32")
        convert = real("advapi32").ConvertSecurityDescriptorToStringSecurityDescriptorW
        convert.argtypes = (w.LPVOID, w.DWORD, w.DWORD, ctypes.POINTER(w.LPWSTR), w.LPVOID)

        def verify(path, attributes):
            sd = attributes._obj.descriptor
            acl = w.LPWSTR()
            self.assertTrue(convert(sd, 1, 4, ctypes.byref(acl), None))
            try:
                self.assertEqual(acl.value, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
            finally:
                kernel.LocalFree(acl)
            return 0

        kernel.LocalFree.argtypes = (w.LPVOID,)
        kernel.LocalFree.restype = w.LPVOID
        kernel.CreateDirectoryW = verify
        with patch.object(ctypes, "WinDLL", side_effect=lambda name, **kw: kernel if name == "kernel32" else real(name, **kw)), \
                self.assertRaisesRegex(script.CheckFailed, "create private fixture"):
            script.private_fixture(self.case.base)

    def test_failed_preflight_never_stops_anything(self):
        with patch.object(self.case, "state", return_value=(4, 123)) as state, \
                patch.object(self.case, "scm") as scm:
            with self.assertRaises(script.CheckFailed):
                self.case.install()
            self.case.cleanup()
            state.assert_called_once()
            scm.assert_not_called()

    def test_cleanup_rejects_different_service_image(self):
        self.case.created = True
        with patch.object(self.case, "state", return_value=(4, 123)), \
                patch.object(script, "registered_image", return_value=("another.exe", 2)), \
                patch.object(script, "system") as system:
            with self.assertRaisesRegex(script.CheckFailed, "unexpected service image"):
                self.case.cleanup()
            system.assert_not_called()

    def test_reject_wrong_http_listener_before_login(self):
        with patch.object(self.case, "state", return_value=(4, 123)), \
                patch.object(script, "listeners", return_value={31101: (script.LOOPBACK, 456)}), \
                patch.object(script.http.client, "HTTPConnection") as client:
            with self.assertRaises(script.CheckFailed):
                self.case.api("/auth/login", {})
            client.assert_not_called()

    def test_credential_echo_fails_without_printing_response(self):
        secret = script.secrets.token_urlsafe()
        self.case.secrets.append(secret)
        output = json.dumps({"error": secret, "exitCode": 4})
        failed = subprocess.CompletedProcess([], 4, output, "")
        with patch.object(script, "run", return_value=failed), \
                self.assertRaisesRegex(script.CheckFailed, "credential") as raised:
            self.case.jm("worker", "enroll", "--token-stdin", stdin=secret, refusal="拒绝")
        self.assertNotIn(secret, str(raised.exception))

    def test_unrelated_cli_failure_is_not_an_expected_refusal(self):
        output = json.dumps({"error": "different failure", "exitCode": 4})
        failed = subprocess.CompletedProcess([], 4, output, "")
        with patch.object(script, "run", return_value=failed), self.assertRaises(script.CheckFailed):
            self.case.jm("cp", "start", refusal="写权限不可信")

    def test_unknown_status_does_not_count_as_stopped(self):
        row = {"serviceState": "unknown", "running": None}
        with patch.object(self.case, "state", return_value=(1, 0)), \
                patch.object(self.case, "status", return_value=row), self.assertRaises(script.CheckFailed):
            self.case.stopped("cp")


if __name__ == "__main__":
    unittest.main()
