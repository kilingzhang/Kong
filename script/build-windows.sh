#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

ARCHES="amd64"
SKIP_INSTALLER=0
SKIP_SERVER=0
OUT_ROOT="$REPO_ROOT/build"
DEFAULT_KEY_FILE="${MYGO_UPDATER_PRIVATE_KEY_FILE:-$HOME/Library/Application Support/mygo/update-keys/mygo-update.key}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --arch)
      ARCHES="${2:?--arch requires amd64, arm64, or amd64,arm64}"
      shift 2
      ;;
    --out)
      OUT_ROOT="${2:?--out requires a directory}"
      shift 2
      ;;
    --skip-installer)
      SKIP_INSTALLER=1
      shift
      ;;
    --skip-server)
      SKIP_SERVER=1
      shift
      ;;
    -h|--help)
      cat <<'EOF'
Usage: script/build-windows.sh [--arch amd64|arm64|amd64,arm64] [--out DIR] [--skip-installer] [--skip-server]

Builds the Windows Kong desktop app (Kong.exe + KongServer.exe + ghostty-vt.dll + Irohp2p.dll + Mfdec.dll + Winhost.dll),
NSIS installer (kong-setup-<version>-<arch>.exe), signed update archive &
manifest (when MYGO_UPDATER_PRIVATE_KEY or the default key file is available),
and standalone Windows server tarball (kong-server-<version>-windows-<arch>.tar.gz).
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

# Prefer rustup's toolchain on macOS so cross-targets (x86_64-pc-windows-gnu) are visible.
if [ "$(uname -s)" = "Darwin" ]; then
  if [ -d "$HOME/.kiri/bin" ]; then
    export PATH="$HOME/.kiri/bin:$PATH"
  fi
  if [ -d "/opt/homebrew/opt/rustup/bin" ]; then
    export PATH="/opt/homebrew/opt/rustup/bin:$PATH"
  elif [ -d "/usr/local/opt/rustup/bin" ]; then
    export PATH="/usr/local/opt/rustup/bin:$PATH"
  fi
  if command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
    export CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER="${CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER:-x86_64-w64-mingw32-gcc}"
    export CC_x86_64_pc_windows_gnu="${CC_x86_64_pc_windows_gnu:-x86_64-w64-mingw32-gcc}"
    export AR_x86_64_pc_windows_gnu="${AR_x86_64_pc_windows_gnu:-x86_64-w64-mingw32-ar}"
  fi
fi

if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ] && [ -f "$DEFAULT_KEY_FILE" ]; then
  export MYGO_UPDATER_PRIVATE_KEY
  MYGO_UPDATER_PRIVATE_KEY="$(cat "$DEFAULT_KEY_FILE")"
fi

PLATFORMS=""
SERVER_TARGETS=()
for arch in ${ARCHES//,/ }; do
  case "$arch" in
    amd64|arm64)
      if [ -n "$PLATFORMS" ]; then
        PLATFORMS="${PLATFORMS},windows/${arch}"
      else
        PLATFORMS="windows/${arch}"
      fi
      SERVER_TARGETS+=("windows-${arch}")
      ;;
    *)
      echo "error: unsupported Windows architecture: $arch (expected amd64 or arm64)" >&2
      exit 2
      ;;
  esac
done

BUILD_ARGS=(-platform "$PLATFORMS" -o "$OUT_ROOT")
NSIS_SHIM_DIR=""
NSIS_TMPDIR=""
VDD_SHIM_DIR=""
cleanup_nsis() {
  if [ -n "$NSIS_SHIM_DIR" ]; then
    rm -rf "$NSIS_SHIM_DIR"
  fi
  if [ -n "$VDD_SHIM_DIR" ]; then
    rm -rf "$VDD_SHIM_DIR"
  fi
  if [ -n "$NSIS_TMPDIR" ]; then
    rm -rf "$NSIS_TMPDIR"
  fi
}
trap cleanup_nsis EXIT

if [ "$SKIP_INSTALLER" -eq 0 ] && [ "$(uname -s)" != "MINGW"* ] && [ "$(uname -s)" != "MSYS"* ]; then
  nsis_ok=0
  if [ "$(uname -s)" = "Darwin" ] && [ "$(uname -m)" = "arm64" ] && [ "${KONG_FORCE_HOST_MAKENSIS:-0}" != "1" ]; then
    # macOS arm64 host builds of NSIS (e.g. Homebrew makensis 3.13) pass small probes
    # intermittently yet abort with std::bad_alloc when packing large installers.
    nsis_ok=0
  elif command -v makensis >/dev/null 2>&1; then
    nsis_probe="$(mktemp -d "${TMPDIR:-/tmp}/kong-nsis-probe.XXXXXX")"
    python3 -c 'import os, sys; open(sys.argv[1], "wb").write(os.urandom(65536))' "$nsis_probe/payload.bin"
    printf '\xef\xbb\xbf' >"$nsis_probe/probe.nsi"
    cat >>"$nsis_probe/probe.nsi" <<NSI
Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
!include "MUI2.nsh"
OutFile "$nsis_probe/probe.exe"
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"
Section
  SetOutPath "\$TEMP"
  File "$nsis_probe/payload.bin"
SectionEnd
NSI
    if python3 -c 'import os, subprocess, sys; r = subprocess.run(["makensis", "-V1", sys.argv[1]], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL); sys.exit(0 if r.returncode == 0 and os.path.isfile(sys.argv[2]) else 1)' "$nsis_probe/probe.nsi" "$nsis_probe/probe.exe"; then
      nsis_ok=1
    fi
    rm -rf "$nsis_probe"
  fi
  if [ "$nsis_ok" -eq 0 ] && command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    echo "==> Host makensis unavailable/broken; using Docker NSIS image (kong-makensis:latest)"
    if ! docker image inspect kong-makensis:latest >/dev/null 2>&1; then
      docker_cfg="$(mktemp -d "${TMPDIR:-/tmp}/kong-docker-cfg.XXXXXX")"
      printf '{}' >"$docker_cfg/config.json"
      DOCKER_CONFIG="$docker_cfg" docker pull debian:bookworm-slim
      builder_name="kong-makensis-builder-$$"
      docker rm -f "$builder_name" >/dev/null 2>&1 || true
      docker run --name "$builder_name" debian:bookworm-slim sh -c \
        "apt-get update && apt-get install -y --no-install-recommends nsis && rm -rf /var/lib/apt/lists/*"
      docker commit --change 'ENTRYPOINT ["makensis"]' "$builder_name" kong-makensis:latest >/dev/null
      docker rm -f "$builder_name" >/dev/null 2>&1 || true
      rm -rf "$docker_cfg"
    fi
    mkdir -p "$OUT_ROOT"
    NSIS_TMPDIR="$(mktemp -d "$OUT_ROOT/.tmp-nsis.XXXXXX")"
    NSIS_SHIM_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kong-makensis-shim.XXXXXX")"
    real_repo_root="$(cd "$REPO_ROOT" && pwd -P)"
    real_out_root="$(cd "$OUT_ROOT" && pwd -P)"
    extra_mount_arg=""
    case "$real_out_root/" in
      "$real_repo_root/"*) ;;
      *) extra_mount_arg="$real_out_root" ;;
    esac
    {
      echo '#!/usr/bin/env bash'
      echo 'set -euo pipefail'
      printf 'REPO_MOUNT=%q\n' "$REPO_ROOT"
      printf 'REAL_REPO_MOUNT=%q\n' "$real_repo_root"
      printf 'OUT_MOUNT=%q\n' "$OUT_ROOT"
      printf 'EXTRA_MOUNT=%q\n' "$extra_mount_arg"
      cat <<'SHIM'
args=(run --rm -v "$REAL_REPO_MOUNT:$REAL_REPO_MOUNT" -w "$REAL_REPO_MOUNT")
if [ -n "$EXTRA_MOUNT" ]; then
  args+=(-v "$EXTRA_MOUNT:$EXTRA_MOUNT")
fi
if [ "$REPO_MOUNT" != "$REAL_REPO_MOUNT" ] || { [ -n "$EXTRA_MOUNT" ] && [ "$OUT_MOUNT" != "$EXTRA_MOUNT" ]; }; then
  args+=(--entrypoint /bin/sh kong-makensis:latest -c '
    if [ "$1" != "$2" ]; then mkdir -p "$(dirname "$1")" && ln -sfn "$2" "$1"; fi
    if [ -n "$4" ] && [ "$3" != "$4" ]; then mkdir -p "$(dirname "$3")" && ln -sfn "$4" "$3"; fi
    shift 4
    exec makensis "$@"
  ' -- "$REPO_MOUNT" "$REAL_REPO_MOUNT" "$OUT_MOUNT" "$EXTRA_MOUNT" "$@")
else
  args+=(kong-makensis:latest "$@")
fi
exec docker "${args[@]}"
SHIM
    } >"$NSIS_SHIM_DIR/makensis"
    chmod +x "$NSIS_SHIM_DIR/makensis"
    export PATH="$NSIS_SHIM_DIR:$PATH"
    export TMPDIR="$NSIS_TMPDIR"
    nsis_ok=1
  fi
  if [ "$nsis_ok" -eq 0 ]; then
    echo "warning: makensis is unavailable or failed self-test on this host; skipping NSIS installer (portable .zip and update .tar.gz will still be created)" >&2
    SKIP_INSTALLER=1
  fi
fi

# Package prebuilt signed KongVirtualDisplay driver artifacts when present;
# skip cleanly with a clear notice when building without Windows CI driver artifacts.
HAS_ANY_VDD_DRIVER=0
for arch in ${ARCHES//,/ }; do
  helper_dir="$REPO_ROOT/resources/windows-${arch}"
  vdd_dist="$REPO_ROOT/drivers/windows/kong-virtual-display/dist/${arch}"
  vdd_stage="$helper_dir/drivers/kong-virtual-display"
  rm -rf "$vdd_stage"
  if [ -s "$vdd_dist/KongVirtualDisplay.dll" ] \
    && [ -s "$vdd_dist/KongVirtualDisplay.inf" ] \
    && [ -s "$vdd_dist/KongVirtualDisplay.cat" ]
  then
    echo "==> Packaging prebuilt signed KongVirtualDisplay driver for windows/${arch}"
    mkdir -p "$vdd_stage"
    cp -L "$vdd_dist/KongVirtualDisplay.dll" "$vdd_stage/KongVirtualDisplay.dll"
    cp -L "$vdd_dist/KongVirtualDisplay.inf" "$vdd_stage/KongVirtualDisplay.inf"
    cp -L "$vdd_dist/KongVirtualDisplay.cat" "$vdd_stage/KongVirtualDisplay.cat"
    HAS_ANY_VDD_DRIVER=1
  else
    echo "notice: prebuilt signed KongVirtualDisplay driver artifacts missing under drivers/windows/kong-virtual-display/dist/${arch}; skipping virtual display driver copy for windows/${arch}"
  fi
  winfsp_dist="$REPO_ROOT/drivers/windows/winfsp/${arch}"
  winfsp_stage="$helper_dir/drivers/winfsp"
  if [ -d "$winfsp_dist" ]; then
    mkdir -p "$winfsp_stage"
    cp -R "$winfsp_dist"/. "$winfsp_stage"/
  fi
done

if [ "$SKIP_INSTALLER" -eq 0 ] && [ "$HAS_ANY_VDD_DRIVER" -eq 1 ]; then
  # Wrap whichever makensis will execute (Docker shim or host makensis) so generated
  # installers register/remove KongVirtualDisplay.inf via pnputil when driver files are staged.
  underlying_makensis=""
  if command -v makensis >/dev/null 2>&1; then
    underlying_makensis="$(command -v makensis)"
  elif [ -f "${ProgramFiles:-}/NSIS/makensis.exe" ]; then
    underlying_makensis="${ProgramFiles}/NSIS/makensis.exe"
  elif [ -f "${ProgramFiles:-} (x86)/NSIS/makensis.exe" ]; then
    underlying_makensis="${ProgramFiles} (x86)/NSIS/makensis.exe"
  fi
  if [ -n "$underlying_makensis" ]; then
    VDD_SHIM_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kong-vdd-nsis-shim.XXXXXX")"
    {
      echo '#!/usr/bin/env bash'
      echo 'set -euo pipefail'
      printf 'REAL_MAKENSIS=%q\n' "$underlying_makensis"
      cat <<'WRAP'
for arg in "$@"; do
  if [ "${arg##*.}" = "nsi" ] && [ -f "$arg" ]; then
    python3 - "$arg" <<'PY'
import sys

nsi_path = sys.argv[1]
with open(nsi_path, "r", encoding="utf-8-sig") as f:
    src = f.read()

if ("KongVirtualDisplay" in src or "drivers\\kong-virtual-display" in src or "/drivers" in src or "\\drivers" in src) and "pnputil.exe" not in src:
    install_hook = """  ; Install Kong Virtual Display UMDF2 IddCx driver when staged
  IfFileExists "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" 0 vdd_install_done
    StrCpy $R0 "$SYSDIR\\pnputil.exe"
    IfFileExists "$WINDIR\\Sysnative\\pnputil.exe" 0 vdd_install_pnp_ready
      StrCpy $R0 "$WINDIR\\Sysnative\\pnputil.exe"
    vdd_install_pnp_ready:
    ClearErrors
    ExecWait '"$R0" /add-driver "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" /install' $0
    IntCmp $0 0 vdd_install_done
    IntCmp $0 3010 vdd_install_done
    IfSilent vdd_install_done
    ExecShell "runas" '"$R0"' '/add-driver "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" /install' SW_HIDE
  vdd_install_done:
"""
    uninstall_hook = """  ; Uninstall Kong Virtual Display UMDF2 driver package if present
  IfFileExists "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" 0 vdd_uninst_done
    StrCpy $R0 "$SYSDIR\\pnputil.exe"
    IfFileExists "$WINDIR\\Sysnative\\pnputil.exe" 0 vdd_uninst_pnp_ready
      StrCpy $R0 "$WINDIR\\Sysnative\\pnputil.exe"
    vdd_uninst_pnp_ready:
    ClearErrors
    ExecWait '"$R0" /delete-driver "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" /uninstall /force' $0
    IntCmp $0 0 vdd_uninst_done
    IfSilent vdd_uninst_done
    ExecShell "runas" '"$R0"' '/delete-driver "$INSTDIR\\drivers\\kong-virtual-display\\KongVirtualDisplay.inf" /uninstall /force' SW_HIDE
  vdd_uninst_done:
"""
    if "SectionEnd" in src:
        src = src.replace("SectionEnd", install_hook + "SectionEnd", 1)
    if 'RMDir /r "$INSTDIR"' in src:
        src = src.replace('RMDir /r "$INSTDIR"', uninstall_hook + '  RMDir /r "$INSTDIR"', 1)
    with open(nsi_path, "w", encoding="utf-8-sig") as f:
        f.write(src)
PY
  fi
done
exec "$REAL_MAKENSIS" "$@"
WRAP
    } >"$VDD_SHIM_DIR/makensis"
    chmod +x "$VDD_SHIM_DIR/makensis"
    export PATH="$VDD_SHIM_DIR:$PATH"
  fi
fi

if [ "$SKIP_INSTALLER" -eq 1 ]; then
  BUILD_ARGS+=(-skip-installer)
fi

# Windows has no app bundle to nest a server helper in, and the desktop entry
# no longer carries the server CLI.
# Ship ./cmd/kong next to Kong.exe as KongServer.exe, which daemonctl prefers
# over the desktop executable. The file name must match
# daemonctl.ServerHelperExeName. mygo packages resources/windows-<arch>/ into
# the app, so the helper lands in the portable .zip, the NSIS installer, and
# the update archive.
# The helper and the app embed the same server source domain, so the app can
# tell that a running server was built from older inputs and restart it after
# an update. Windows has no Info.plist, so the app receives the hash through
# MYGO_LDFLAGS instead. It is computed once for every target.
SERVER_DOMAIN_SHA="$(CGO_ENABLED=0 GOOS=windows GOARCH="${ARCHES%%,*}" "$SCRIPT_DIR/server-domain-hash.sh")"
if ! printf '%s' "$SERVER_DOMAIN_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
  echo "error: invalid server domain hash: $SERVER_DOMAIN_SHA" >&2
  exit 1
fi
export MYGO_LDFLAGS="${MYGO_LDFLAGS:+$MYGO_LDFLAGS }-X main.KongServerDomainSHA256=$SERVER_DOMAIN_SHA"
for arch in ${ARCHES//,/ }; do
  helper_dir="$REPO_ROOT/resources/windows-${arch}"
  mkdir -p "$helper_dir"
  echo "==> Building bundled Windows server helper for windows/${arch}"
  CGO_ENABLED=0 GOOS=windows GOARCH="$arch" GOWORK=off \
    go build -trimpath -ldflags "-s -w -X kong/internal/kongd.ServerDomainHash=$SERVER_DOMAIN_SHA" -o "$helper_dir/KongServer.exe" ./cmd/kong
  # Winhost.dll belongs to the server closure (remote desktop host), so it
  # ships beside the helper and staging copies it into the version directory.
  winhost_src=""
  for cand in \
    "$OUT_ROOT/windows-${arch}/Winhost.dll" \
    "$REPO_ROOT/build/windows-${arch}/Winhost.dll" \
    "$REPO_ROOT/.mygo/native/windows-${arch}/Winhost.dll"
  do
    if [ -f "$cand" ]; then
      winhost_src="$cand"
      break
    fi
  done
  if [ -z "$winhost_src" ]; then
    GOWORK=off go tool mygo native build -target "windows-${arch}" -lang rust internal/remotehost/winhost
    winhost_src="$REPO_ROOT/.mygo/native/windows-${arch}/Winhost.dll"
  fi
  if [ ! -f "$winhost_src" ]; then
    echo "error: Winhost.dll is missing for windows-${arch}" >&2
    exit 1
  fi
  cp -L "$winhost_src" "$helper_dir/Winhost.dll"
done

echo "==> Building Kong desktop app for $PLATFORMS"
GOWORK=off go tool mygo build "${BUILD_ARGS[@]}"

CFG_VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
for arch in ${ARCHES//,/ }; do
  win_dir="$OUT_ROOT/windows-${arch}"
  zip_path="$win_dir/Kong-${CFG_VERSION}-windows-${arch}.zip"
  if [ -f "$win_dir/Kong.exe" ] && [ ! -f "$win_dir/KongServer.exe" ]; then
    echo "error: $win_dir lacks KongServer.exe; without it the Windows app cannot start its server" >&2
    exit 1
  fi
  if [ -f "$win_dir/Kong.exe" ]; then
    echo "==> Packaging portable Windows archive $(basename "$zip_path")"
    rm -f "$zip_path"
    python3 - "$win_dir" "$zip_path" <<'PY'
import os
import sys
import zipfile

win_dir, zip_path = sys.argv[1:3]
skip_prefixes = ("kong-", "Kong-", "update-", "install.ps1")
with zipfile.ZipFile(zip_path, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
    for root, dirs, files in os.walk(win_dir):
        dirs.sort()
        files.sort()
        for name in files:
            full = os.path.join(root, name)
            rel = os.path.relpath(full, win_dir)
            if rel == name and name != "Kong.exe" and name.startswith(skip_prefixes):
                continue
            zf.write(full, arcname=os.path.join("Kong", rel))
PY
  fi
done

if [ "$SKIP_SERVER" -eq 0 ]; then
  chmod +x "$SCRIPT_DIR/build-server-tarballs.sh"
  for srv_target in "${SERVER_TARGETS[@]}"; do
    echo "==> Building standalone Windows server archive for $srv_target"
    "$SCRIPT_DIR/build-server-tarballs.sh" \
      --out-dir "$OUT_ROOT/$srv_target" \
      --targets "$srv_target" \
      --jobs 1
  done
fi

echo "==> Windows build artifacts ready under $OUT_ROOT"
