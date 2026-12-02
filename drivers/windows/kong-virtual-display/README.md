# Kong Virtual Display Driver (`KongVirtualDisplay`)

UMDF2 Indirect Display Driver (`IddCx 1.4+`) providing on-demand headless virtual monitors up to `3840x2160` (`4K`) at `60Hz`–`120Hz` with optional HiDPI scaling (`210 DPI`) and zero phantom monitors at idle.

## Prerequisites (Windows Build Host)

1. Visual Studio 2022 (`Desktop development with C++` + Spectre-mitigated libraries for `x64` and `ARM64`).
2. Windows 11 / Windows 10 WDK matching the installed Windows SDK (provides `iddcx.h`, `stampinf`, `inf2cat`, and `signtool`).
3. Code signing certificate:
   - **Development / VM testing**: run `script/build-win-vdd.ps1 -TestSign` on an elevated Windows host with `bcdedit /set testsigning on`.
   - **Production distribution**: sign with an EV Code Signing certificate and complete Windows Hardware Compatibility Program (WHCP) attestation signing via Partner Center so Windows installs the driver without test-signing mode.

## Build & Sign

From the repository root on Windows (Developer PowerShell):

```powershell
# Self-signed test build (x64 & arm64):
powershell -ExecutionPolicy Bypass -File .\script\build-win-vdd.ps1 -TestSign

# Release build signed with a specific SHA-1 certificate thumbprint:
powershell -ExecutionPolicy Bypass -File .\script\build-win-vdd.ps1 -Arch x64,arm64 -CertThumbprint <THUMBPRINT>
```

Signed driver outputs are written to:

```text
drivers/windows/kong-virtual-display/dist/<arch>/
  KongVirtualDisplay.dll
  KongVirtualDisplay.inf
  KongVirtualDisplay.cat
```

When present, `script/build-windows.sh` packages `drivers/windows/kong-virtual-display/dist/<arch>/` into the NSIS installer (`pnputil /add-driver ... /install`). When absent (e.g. macOS cross-builds without Windows CI driver artifacts), `build-windows.sh` logs a clear notice and skips the driver cleanly, and `Winhost.dll` reports `SupportsVirtualDisplay = false` (`Error::Unsupported`).

## IOCTL Protocol (`IoctlProtocol.h`)

- **Device interface**: `{7A6B29E4-4C31-4B8F-9D2A-6E1F8A9C5301}` (also `\\.\KongVirtualDisplay`)
- **Pipe endpoint**: `\\.\pipe\KongVirtualDisplay` (if bridged by a privileged host service)
- `IOCTL_KONG_VDD_ENSURE_MONITOR` (`0x00232000`): attach or resize a virtual monitor slot (`0..3`, `640x480`..`3840x2160`, `30..120Hz`, `hidpi` flag).
- `IOCTL_KONG_VDD_REMOVE_MONITOR` (`0x00232004`): detach a monitor slot or `0xFFFFFFFF` for all slots.
- `IOCTL_KONG_VDD_QUERY_STATE` (`0x00232008`) / `IOCTL_KONG_VDD_PING` (`0x0023200C`): probe driver readiness and active monitor state.
