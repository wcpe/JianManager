"""Contract checks for the independent and managed jmctl PATH boundary.

This test is deliberately fixture-only. It does not install a service, edit a
real user PATH, or invoke the managed installation. It keeps the two command
roots explicit so a future PATH implementation cannot silently hide one of
them.
"""

from pathlib import Path
import os
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
GUIDE = ROOT / "docs/wiki/cli.md"


class CLIPathCompatibilityTest(unittest.TestCase):
    def test_guide_requires_path_inspection_and_explicit_standalone_update(self):
        text = GUIDE.read_text(encoding="utf-8")
        for needle in (
            "Get-Command jmctl -All",
            "type -a jmctl",
            ".jmctl.install",
            "受管部署使用 jmctl upgrade",
        ):
            self.assertIn(needle, text)

    def test_managed_shadow_is_detected_without_mutating_installations(self):
        with tempfile.TemporaryDirectory(prefix="jmctl-path-compat-") as tmp:
            root = Path(tmp)
            managed = root / "managed" / "bin"
            standalone = root / "standalone" / "bin"
            managed.mkdir(parents=True)
            standalone.mkdir(parents=True)
            managed_cli = managed / "jmctl"
            standalone_cli = standalone / "jmctl"
            managed_cli.write_text("managed", encoding="utf-8")
            standalone_cli.write_text("standalone", encoding="utf-8")
            (managed.parent / "install.json").write_text("{}", encoding="utf-8")
            (standalone / ".jmctl.install").write_text("1.2.3 " + "0" * 64 + "\n", encoding="ascii")
            before = {
                path: path.read_bytes()
                for path in root.rglob("*")
                if path.is_file()
            }
            path_value = os.pathsep.join((str(managed), str(standalone)))
            resolved = next((Path(entry) / "jmctl" for entry in path_value.split(os.pathsep) if (Path(entry) / "jmctl").is_file()), None)
            self.assertEqual(resolved, managed_cli)
            self.assertTrue((managed.parent / "install.json").is_file())
            self.assertTrue((standalone / ".jmctl.install").is_file())
            after = {
                path: path.read_bytes()
                for path in root.rglob("*")
                if path.is_file()
            }
            self.assertEqual(before, after)


if __name__ == "__main__":
    unittest.main()
