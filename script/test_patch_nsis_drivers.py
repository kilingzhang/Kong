#!/usr/bin/env python3
"""Tests for the NSIS driver patcher used by build-windows.sh."""

import importlib.util
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path


def load_patcher():
    path = Path(__file__).resolve().parent / "patch-nsis-drivers.py"
    spec = importlib.util.spec_from_file_location("patch_nsis_drivers", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


PATCH = load_patcher()

# The shape of what mygo writes: one install section, one uninstall section.
SAMPLE_NSI = """Unicode true
Name "Kong"
OutFile "setup.exe"
InstallDir "$LOCALAPPDATA\\\\Programs\\\\Kong"
RequestExecutionLevel user

Section "Install"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\\\\Uninstall.exe"
SectionEnd

Section "Uninstall"
  Delete "$INSTDIR\\\\Uninstall.exe"
  RMDir /r "$INSTDIR"
SectionEnd
"""


class TestPatchNsisDrivers(unittest.TestCase):
    def test_winfsp_goes_into_install_section_only(self):
        out = PATCH.patch(SAMPLE_NSI, vdd=False, winfsp=True)
        install, uninstall = out.split('Section "Uninstall"')
        self.assertIn("winfsp.msi", install)
        # The installer runs with administrator rights, so it is named by its
        # full path in the system directory.
        self.assertIn('"runas" "$SYSDIR\\msiexec.exe"', install)
        self.assertNotIn("winfsp", uninstall.lower(), "WinFsp is shared and must survive an uninstall")
        self.assertNotIn("pnputil", out)

    def test_vdd_adds_install_and_uninstall_steps(self):
        out = PATCH.patch(SAMPLE_NSI, vdd=True, winfsp=False)
        install, uninstall = out.split('Section "Uninstall"')
        self.assertIn("/add-driver", install)
        self.assertIn("/delete-driver", uninstall)
        self.assertNotIn("winfsp", out.lower())
        self.assertLess(uninstall.index("/delete-driver"), uninstall.index('RMDir /r "$INSTDIR"'))

    def test_patching_twice_does_not_duplicate(self):
        once = PATCH.patch(SAMPLE_NSI, vdd=True, winfsp=True)
        twice = PATCH.patch(once, vdd=True, winfsp=True)
        self.assertEqual(once, twice)

    def test_no_flags_is_a_no_op(self):
        self.assertEqual(PATCH.patch(SAMPLE_NSI, vdd=False, winfsp=False), SAMPLE_NSI)

    def test_main_rewrites_file_in_place_with_bom(self):
        with tempfile.TemporaryDirectory() as tmp:
            nsi = Path(tmp) / "installer.nsi"
            nsi.write_text(SAMPLE_NSI, encoding="utf-8-sig")
            self.assertEqual(PATCH.main([str(nsi), "--winfsp"]), 0)
            raw = nsi.read_bytes()
            self.assertTrue(raw.startswith(b"\xef\xbb\xbf"), "NSIS needs the UTF-8 BOM kept")
            self.assertIn(b"winfsp.msi", raw)

    @unittest.skipUnless(shutil.which("docker"), "docker is not available")
    def test_patched_script_compiles_with_makensis(self):
        probe = subprocess.run(["docker", "image", "inspect", "kong-makensis:latest"], capture_output=True)
        if probe.returncode != 0:
            self.skipTest("kong-makensis image is not built")
        with tempfile.TemporaryDirectory() as tmp:
            nsi = Path(tmp) / "installer.nsi"
            nsi.write_text(PATCH.patch(SAMPLE_NSI, vdd=True, winfsp=True), encoding="utf-8-sig")
            res = subprocess.run(
                ["docker", "run", "--rm", "-v", f"{tmp}:/work", "-w", "/work", "kong-makensis:latest", "installer.nsi"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            self.assertTrue((Path(tmp) / "setup.exe").is_file())


if __name__ == "__main__":
    unittest.main()
