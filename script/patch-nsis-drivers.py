#!/usr/bin/env python3
"""Add Windows driver install and uninstall steps to the NSIS script mygo writes.

build-windows.sh runs this on the generated .nsi right before makensis. The
installer runs without administrator rights (RequestExecutionLevel user), so
every driver step asks Windows for elevation itself.

  --vdd     register the signed Kong Virtual Display driver (pnputil)
  --winfsp  install the bundled WinFsp MSI, which remote workspace mounting needs

Each step is guarded at install time by the files it needs, so a build that did
not stage a driver still gets a working installer.
"""
import argparse
import sys

VDD_INSTALL = r"""  ; Install Kong Virtual Display UMDF2 IddCx driver when staged
  IfFileExists "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" 0 vdd_install_done
    StrCpy $R0 "$SYSDIR\pnputil.exe"
    IfFileExists "$WINDIR\Sysnative\pnputil.exe" 0 vdd_install_pnp_ready
      StrCpy $R0 "$WINDIR\Sysnative\pnputil.exe"
    vdd_install_pnp_ready:
    ClearErrors
    ExecWait '"$R0" /add-driver "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" /install' $0
    IntCmp $0 0 vdd_install_done
    IntCmp $0 3010 vdd_install_done
    IfSilent vdd_install_done
    ExecShell "runas" '"$R0"' '/add-driver "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" /install' SW_HIDE
  vdd_install_done:
"""

VDD_UNINSTALL = r"""  ; Uninstall Kong Virtual Display UMDF2 driver package if present
  IfFileExists "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" 0 vdd_uninst_done
    StrCpy $R0 "$SYSDIR\pnputil.exe"
    IfFileExists "$WINDIR\Sysnative\pnputil.exe" 0 vdd_uninst_pnp_ready
      StrCpy $R0 "$WINDIR\Sysnative\pnputil.exe"
    vdd_uninst_pnp_ready:
    ClearErrors
    ExecWait '"$R0" /delete-driver "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" /uninstall /force' $0
    IntCmp $0 0 vdd_uninst_done
    IfSilent vdd_uninst_done
    ExecShell "runas" '"$R0"' '/delete-driver "$INSTDIR\drivers\kong-virtual-display\KongVirtualDisplay.inf" /uninstall /force' SW_HIDE
  vdd_uninst_done:
"""

# WinFsp is a shared component other programs may use, so it is never removed
# on uninstall. A machine that already has the runtime is left alone, and a
# silent install does not raise a UAC prompt, matching the display driver.
WINFSP_INSTALL = r"""  ; Install WinFsp (remote workspace mount) when bundled and not installed yet
  IfFileExists "$INSTDIR\drivers\winfsp\winfsp.msi" 0 winfsp_install_done
    IfFileExists "$PROGRAMFILES32\WinFsp\bin\winfsp-x64.dll" winfsp_install_done 0
    IfFileExists "$PROGRAMFILES32\WinFsp\bin\winfsp-a64.dll" winfsp_install_done 0
    IfSilent winfsp_install_done
    ExecShell "runas" "$SYSDIR\msiexec.exe" '/i "$INSTDIR\drivers\winfsp\winfsp.msi" /passive /norestart' SW_SHOWNORMAL
  winfsp_install_done:
"""

UNINSTALL_ANCHOR = 'RMDir /r "$INSTDIR"'


def patch(src: str, vdd: bool, winfsp: bool) -> str:
    install = ""
    uninstall = ""
    if vdd and "pnputil.exe" not in src:
        install += VDD_INSTALL
        uninstall += VDD_UNINSTALL
    if winfsp and "winfsp.msi" not in src:
        install += WINFSP_INSTALL
    if install and "SectionEnd" in src:
        src = src.replace("SectionEnd", install + "SectionEnd", 1)
    if uninstall and UNINSTALL_ANCHOR in src:
        src = src.replace(UNINSTALL_ANCHOR, uninstall + "  " + UNINSTALL_ANCHOR, 1)
    return src


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("nsi", help="path of the generated .nsi file, rewritten in place")
    parser.add_argument("--vdd", action="store_true")
    parser.add_argument("--winfsp", action="store_true")
    args = parser.parse_args(argv)
    with open(args.nsi, "r", encoding="utf-8-sig") as f:
        src = f.read()
    patched = patch(src, args.vdd, args.winfsp)
    if patched != src:
        with open(args.nsi, "w", encoding="utf-8-sig") as f:
            f.write(patched)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
