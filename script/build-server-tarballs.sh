#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

OUT_DIR="$REPO_ROOT/build/darwin-arm64"
SIGN_ID=""
APP_ICON="$REPO_ROOT/build/darwin-arm64/Kong.app/Contents/Resources/AppIcon.icns"
APP_BUNDLE="$REPO_ROOT/build/darwin-arm64/Kong.app"
APP_PROFILE="$APP_BUNDLE/Contents/embedded.provisionprofile"
APP_APPLECLOUD="$APP_BUNDLE/Contents/Frameworks/libApplecloud.dylib"
TARGETS="linux-amd64 linux-arm64 darwin-arm64 darwin-amd64"
JOBS="${KONG_SERVER_JOBS:-4}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out-dir)
      OUT_DIR="${2:?--out-dir requires a directory}"
      APP_BUNDLE="$OUT_DIR/Kong.app"
      APP_PROFILE="$APP_BUNDLE/Contents/embedded.provisionprofile"
      APP_APPLECLOUD="$APP_BUNDLE/Contents/Frameworks/libApplecloud.dylib"
      shift 2
      ;;
    --sign)
      SIGN_ID="${2:?--sign requires a signing identity}"
      shift 2
      ;;
    --app-icon)
      APP_ICON="${2:?--app-icon requires a path}"
      shift 2
      ;;
    --targets)
      TARGETS="${2:?--targets requires space/comma-separated os-arch targets}"
      shift 2
      ;;
    --jobs)
      JOBS="${2:?--jobs requires a positive number}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: script/build-server-tarballs.sh [--out-dir DIR] [--sign "Developer ID ..."] [--app-icon PATH] [--targets "linux-amd64 linux-arm64 darwin-arm64 darwin-amd64"] [--jobs N]

Builds standalone headless Kong server archives:
  kong-server-<version>-<os>-<arch>.tar.gz (bin/kong + lib/libghostty-vt.<ext>; macOS also gets lib/AppIcon.icns)
--jobs defaults to 4 and can also be set with KONG_SERVER_JOBS.
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

SIGN_TEAM_ID="${SIGN_TEAM_ID:-}"
if [ -n "$SIGN_ID" ] && [ -z "$SIGN_TEAM_ID" ]; then
  SIGN_TEAM_ID="$(printf '%s\n' "$SIGN_ID" | sed -nE 's/.*\(([A-Z0-9]{10})\).*/\1/p')"
  if [ -z "$SIGN_TEAM_ID" ]; then
    echo "error: cannot derive team identifier from signing identity: $SIGN_ID" >&2
    exit 1
  fi
fi

CFG_VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
# The native library manifest is in the extracted module cache on fresh checkouts.
GOWORK=off go mod download github.com/egoist/mygo
MOD_DIR="$(GOWORK=off go list -mod=readonly -m -f '{{.Dir}}' github.com/egoist/mygo)"
PLUGIN_JSON="$MOD_DIR/plugins/terminal/mygo-plugin.json"
if [ -z "$MOD_DIR" ] || [ ! -f "$PLUGIN_JSON" ]; then
  echo "error: MyGo terminal plugin manifest is missing: $PLUGIN_JSON" >&2
  exit 1
fi
CACHE_ROOT="${HOME}/Library/Caches/mygo/natives"
if [ "$(uname -s)" != "Darwin" ]; then
  CACHE_ROOT="${XDG_CACHE_HOME:-$HOME/.cache}/mygo/natives"
fi

mkdir -p "$OUT_DIR" "$CACHE_ROOT"

case "$JOBS" in
  *[!0-9]*|"") JOBS=4 ;;
esac
if [ "$JOBS" -lt 1 ]; then
  JOBS=1
fi

fetch_ghostty_lib() {
  local platform="$1"
  local dest="$2"
  local meta
  meta="$(python3 - "$PLUGIN_JSON" "$platform" <<'PY'
import json
import sys

plugin_path, plat = sys.argv[1:3]
data = json.load(open(plugin_path, "r", encoding="utf-8"))
for lib in data.get("libraries", []):
    if lib.get("name") == "libghostty-vt":
        entry = lib.get("files", {}).get(plat)
        if entry:
            print(entry["name"])
            print(entry["sha256"])
            print(entry["url"])
            sys.exit(0)
sys.exit(1)
PY
)"
  local lib_name sha url
  lib_name="$(printf '%s\n' "$meta" | sed -n '1p')"
  sha="$(printf '%s\n' "$meta" | sed -n '2p')"
  url="$(printf '%s\n' "$meta" | sed -n '3p')"

  local cached="$CACHE_ROOT/$sha/$lib_name"
  if [ ! -f "$cached" ]; then
    mkdir -p "$CACHE_ROOT/$sha"
    local tmp_dl
    tmp_dl="$(mktemp "$CACHE_ROOT/$sha/.dl.XXXXXX")"
    curl -fsSL "$url" -o "$tmp_dl"
    local actual
    actual="$(shasum -a 256 "$tmp_dl" | awk '{print $1}')"
    if [ "$actual" != "$sha" ]; then
      rm -f "$tmp_dl"
      echo "error: libghostty-vt checksum mismatch for $platform: got $actual want $sha" >&2
      exit 1
    fi
    mv "$tmp_dl" "$cached"
  fi
  mkdir -p "$(dirname "$dest")"
  cp "$cached" "$dest/$lib_name"
  chmod 0644 "$dest/$lib_name"
  printf '%s' "$lib_name"
}

build_server_target() {
  local target="$1"
  local goos="${target%-*}"
  local goarch="${target#*-}"
  local archive_name="kong-server-${CFG_VERSION}-${goos}-${goarch}.tar.gz"
  local stage_dir
  local lib_name
  local helper_app helper_contents
  local lipo_arch hostcap_slice hostcap_source candidate
  local applecloud_source helper_entitlements helper_entitlements_effective

  stage_dir="$(mktemp -d /tmp/kong-server-stage.XXXXXX)"
  echo "==> Building standalone server for ${goos}/${goarch} (${archive_name})"
  mkdir -p "$stage_dir/bin" "$stage_dir/lib"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOWORK=off \
    go build -trimpath -ldflags "-s -w" -o "$stage_dir/bin/kong" ./cmd/kong
  chmod 0755 "$stage_dir/bin/kong"

  lib_name="$(fetch_ghostty_lib "${goos}-${goarch}" "$stage_dir/lib")"

  if [ "$goos" = "darwin" ]; then
    if [ ! -f "$APP_ICON" ]; then
      echo "error: AppIcon.icns missing for macOS server bundle: $APP_ICON (use --app-icon)" >&2
      exit 1
    fi
    cp "$APP_ICON" "$stage_dir/lib/AppIcon.icns"
    chmod 0644 "$stage_dir/lib/AppIcon.icns"
  fi

  if [ "$goos" = "darwin" ] && [ -n "$SIGN_ID" ] && [ "$(uname -s)" = "Darwin" ]; then
    /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$stage_dir/lib/$lib_name"
    /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$stage_dir/bin/kong"
  fi

  if [ "$goos" = "darwin" ]; then
    # The Darwin archives ship a pre-signed helper app so a remote Mac can
    # offer the desktop without a local signing key (spec 18.4).
    helper_app="$stage_dir/Kong Server.app"
    helper_contents="$helper_app/Contents"
    mkdir -p "$helper_contents/MacOS" "$helper_contents/Resources" "$helper_contents/Frameworks"
    cp "$stage_dir/bin/kong" "$helper_contents/MacOS/kong"
    chmod 0755 "$helper_contents/MacOS/kong"
    cp "$APP_ICON" "$helper_contents/Resources/AppIcon.icns"
    chmod 0644 "$helper_contents/Resources/AppIcon.icns"
    cp "$stage_dir/lib/$lib_name" "$helper_contents/Resources/$lib_name"
    chmod 0644 "$helper_contents/Resources/$lib_name"
    case "$goarch" in
      amd64) lipo_arch="x86_64" ;;
      *) lipo_arch="$goarch" ;;
    esac
    applecloud_source=""
    if [ -f "$APP_APPLECLOUD" ] &&
       /usr/bin/lipo -archs "$APP_APPLECLOUD" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
      applecloud_source="$APP_APPLECLOUD"
    else
      GOWORK=off go tool mygo native build -target "darwin-${goarch}" -lang swift internal/applecloud
      candidate="$REPO_ROOT/.mygo/native/darwin-${goarch}/libApplecloud.dylib"
      if [ -f "$candidate" ] &&
         /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
        applecloud_source="$candidate"
      fi
    fi
    if [ -z "$applecloud_source" ]; then
      # Swift modules can publish only a darwin-universal library. Reuse its
      # universal dylib when the per-architecture build has no slice on disk.
      universal_archive="$(ls -t "$REPO_ROOT"/.mygo/native/release/Applecloud-darwin-universal-*.tar.gz 2>/dev/null | head -n 1 || true)"
      if [ -n "$universal_archive" ]; then
        mkdir -p "$REPO_ROOT/.mygo/native/darwin-${goarch}"
        if tar -xzf "$universal_archive" -C "$REPO_ROOT/.mygo/native/darwin-${goarch}" libApplecloud.dylib 2>/dev/null; then
          candidate="$REPO_ROOT/.mygo/native/darwin-${goarch}/libApplecloud.dylib"
          if [ -f "$candidate" ] &&
             /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
            applecloud_source="$candidate"
          fi
        fi
      fi
    fi
    if [ -z "$applecloud_source" ]; then
      echo "error: libApplecloud.dylib with ${lipo_arch} slice is missing for darwin-${goarch}" >&2
      exit 1
    fi
    cp "$applecloud_source" "$helper_contents/Frameworks/libApplecloud.dylib"
    chmod 0755 "$helper_contents/Frameworks/libApplecloud.dylib"
    irohp2p_source=""
    for candidate in "$APP_BUNDLE/Contents/Frameworks/libIrohp2p.dylib" "$REPO_ROOT/.mygo/native/darwin-${goarch}/libIrohp2p.dylib"; do
      if [ -f "$candidate" ] &&
         /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
        irohp2p_source="$candidate"
        break
      fi
    done
    if [ -n "$irohp2p_source" ]; then
      cp "$irohp2p_source" "$helper_contents/Frameworks/libIrohp2p.dylib"
      chmod 0755 "$helper_contents/Frameworks/libIrohp2p.dylib"
    fi
    if [ -d "$REPO_ROOT/internal/hostcap/swift" ] && [ "$(uname -s)" = "Darwin" ]; then
      hostcap_slice="$REPO_ROOT/.mygo/native/darwin-${goarch}/libHostcap.dylib"
      hostcap_source=""
      # The signed app already carries the universal library built from the
      # current sources. Prefer it so Darwin archives can build in parallel.
      for candidate in "$HOSTCAP_APP"; do
        if [ -f "$candidate" ] && /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
          hostcap_source="$candidate"
          break
        fi
      done
      if [ -z "$hostcap_source" ]; then
        rm -f "$hostcap_slice"
        if ! (cd "$REPO_ROOT" && GOWORK=off go tool mygo native build -target "darwin-${goarch}" -lang swift internal/hostcap); then
          echo "error: failed to build libHostcap.dylib for darwin-${goarch}" >&2
          exit 1
        fi
        for candidate in "$hostcap_slice" "$REPO_ROOT/build/darwin-${goarch}/Kong.app/Contents/Frameworks/libHostcap.dylib"; do
          if [ -f "$candidate" ] && /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
            hostcap_source="$candidate"
            break
          fi
        done
      fi
      if [ -z "$hostcap_source" ]; then
        # MyGo publishes Hostcap as a darwin-universal archive. Reuse that
        # archive when the per-architecture native build leaves only a
        # manifest behind.
        universal_archive="$(ls -t "$REPO_ROOT"/.mygo/native/release/Hostcap-darwin-universal-*.tar.gz 2>/dev/null | head -n 1 || true)"
        if [ -n "$universal_archive" ]; then
          mkdir -p "$REPO_ROOT/.mygo/native/darwin-${goarch}"
          if tar -xzf "$universal_archive" -C "$REPO_ROOT/.mygo/native/darwin-${goarch}" libHostcap.dylib 2>/dev/null; then
            candidate="$REPO_ROOT/.mygo/native/darwin-${goarch}/libHostcap.dylib"
            if [ -f "$candidate" ] &&
               /usr/bin/lipo -archs "$candidate" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
              hostcap_source="$candidate"
            fi
          fi
        fi
      fi
      if [ -z "$hostcap_source" ]; then
        echo "error: libHostcap.dylib with ${lipo_arch} slice is missing for darwin-${goarch}" >&2
        exit 1
      fi
      /usr/bin/lipo -info "$hostcap_source"
      cp "$hostcap_source" "$helper_contents/Frameworks/libHostcap.dylib"
      chmod 0755 "$helper_contents/Frameworks/libHostcap.dylib"
    fi
    python3 - "$helper_contents/Info.plist" "$CFG_VERSION" <<'PY'
import plistlib
import sys

plist_path, version = sys.argv[1:]
info = {
    "CFBundleDevelopmentRegion": "en",
    "CFBundleLocalizations": ["en"],
    "CFBundleExecutable": "kong",
    "CFBundleIdentifier": "app.kong.server",
    "CFBundleName": "Kong Server",
    "CFBundleDisplayName": "Kong Server",
    "CFBundleIconFile": "AppIcon.icns",
    "CFBundlePackageType": "APPL",
    "CFBundleShortVersionString": version,
    "CFBundleVersion": "1",
    "NSLocalNetworkUsageDescription": "Kong finds your own Macs on the local network to share terminals, files and the desktop.",
    "NSBonjourServices": ["_kong._tcp"],
    "LSUIElement": True,
    "NSPrincipalClass": "NSApplication",
}
with open(plist_path, "wb") as file:
    plistlib.dump(info, file, fmt=plistlib.FMT_XML, sort_keys=False)
PY
    helper_plist="$helper_contents/Info.plist"
    if [ "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - "$helper_plist")" != "app.kong.server" ]; then
      echo "error: Kong Server.app has the wrong bundle identifier" >&2
      exit 1
    fi
    if [ "$(/usr/bin/plutil -extract CFBundleExecutable raw -o - "$helper_plist")" != "kong" ]; then
      echo "error: Kong Server.app has the wrong executable" >&2
      exit 1
    fi
    if [ "$(/usr/bin/plutil -extract CFBundlePackageType raw -o - "$helper_plist")" != "APPL" ]; then
      echo "error: Kong Server.app is not an application bundle" >&2
      exit 1
    fi
    if [ "$(/usr/bin/plutil -extract LSUIElement raw -o - "$helper_plist")" != "true" ]; then
      echo "error: Kong Server.app must stay out of the Dock" >&2
      exit 1
    fi
    if [ "$(/usr/bin/plutil -extract NSPrincipalClass raw -o - "$helper_plist")" != "NSApplication" ]; then
      echo "error: Kong Server.app does not declare NSPrincipalClass=NSApplication" >&2
      exit 1
    fi
    if ! /usr/bin/plutil -extract NSLocalNetworkUsageDescription raw -o - "$helper_plist" | grep -q .; then
      echo "error: Kong Server.app does not explain local network access" >&2
      exit 1
    fi
    if ! /usr/bin/plutil -extract NSBonjourServices json -o - "$helper_plist" | grep -q '"_kong._tcp"'; then
      echo "error: Kong Server.app does not declare _kong._tcp Bonjour service" >&2
      exit 1
    fi
    if [ -n "$SIGN_ID" ] && [ "$(uname -s)" = "Darwin" ]; then
      if [ ! -f "$APP_PROFILE" ]; then
        echo "error: signed macOS server requires $APP_PROFILE" >&2
        exit 1
      fi
      helper_entitlements="$stage_dir/server-entitlements.plist"
      /usr/bin/codesign -d --entitlements :- "$APP_BUNDLE" >"$helper_entitlements" 2>/dev/null
      for key in \
        com.apple.application-identifier \
        com.apple.developer.ubiquity-kvstore-identifier \
        com.apple.developer.icloud-container-identifiers \
        keychain-access-groups
      do
        if ! grep -q "$key" "$helper_entitlements"; then
          echo "error: Kong.app is missing iCloud entitlement $key" >&2
          exit 1
        fi
      done
      cp "$APP_PROFILE" "$helper_contents/embedded.provisionprofile"
      /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$helper_contents/Resources/$lib_name"
      if [ -f "$helper_contents/Frameworks/libHostcap.dylib" ]; then
        /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$helper_contents/Frameworks/libHostcap.dylib"
      fi
      /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$helper_contents/Frameworks/libApplecloud.dylib"
      if [ -f "$helper_contents/Frameworks/libIrohp2p.dylib" ]; then
        /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$helper_contents/Frameworks/libIrohp2p.dylib"
      fi
      /usr/bin/codesign --force --options runtime --timestamp --entitlements "$helper_entitlements" \
        --identifier app.kong.server --sign "$SIGN_ID" "$helper_contents/MacOS/kong"
      /usr/bin/codesign --force --options runtime --timestamp --entitlements "$helper_entitlements" \
        --identifier app.kong.server --sign "$SIGN_ID" "$helper_app"
      /usr/bin/codesign --verify --deep --strict "$helper_app"
      helper_codesign_info="$(/usr/bin/codesign -dv --verbose=4 "$helper_app" 2>&1)"
      for want in \
        "Identifier=app.kong.server" \
        "TeamIdentifier=$SIGN_TEAM_ID" \
        "Authority=Developer ID Application: "
      do
        if ! printf '%s\n' "$helper_codesign_info" | grep -Fq "$want"; then
          echo "error: signed Kong Server.app is missing $want" >&2
          printf '%s\n' "$helper_codesign_info" >&2
          exit 1
        fi
      done
      if ! printf '%s\n' "$helper_codesign_info" | grep -Eq 'flags=0x[0-9a-fA-F]+\(runtime\)'; then
        echo "error: signed Kong Server.app is missing the hardened runtime flag" >&2
        printf '%s\n' "$helper_codesign_info" >&2
        exit 1
      fi
      if ! printf '%s\n' "$helper_codesign_info" | grep -q '^Timestamp=' ||
         printf '%s\n' "$helper_codesign_info" | grep -q '^Timestamp=none'; then
        echo "error: signed Kong Server.app is missing a trusted timestamp" >&2
        printf '%s\n' "$helper_codesign_info" >&2
        exit 1
      fi
      helper_entitlements_effective="$(/usr/bin/codesign -d --entitlements :- "$helper_app" 2>/dev/null || true)"
      for key in \
        com.apple.application-identifier \
        com.apple.developer.ubiquity-kvstore-identifier \
        com.apple.developer.icloud-container-identifiers \
        keychain-access-groups
      do
        if ! printf '%s\n' "$helper_entitlements_effective" | grep -q "$key"; then
          echo "error: signed Kong Server.app is missing iCloud entitlement $key" >&2
          exit 1
        fi
      done
      /usr/bin/codesign -d --entitlements :- "$APP_BUNDLE" >"$stage_dir/app-entitlements.plist" 2>/dev/null
      printf '%s\n' "$helper_entitlements_effective" >"$stage_dir/helper-entitlements.plist"
      python3 - "$stage_dir/app-entitlements.plist" "$stage_dir/helper-entitlements.plist" "$SIGN_TEAM_ID" <<'PY'
import plistlib
import sys

owner_path, helper_path, team_id = sys.argv[1:4]
with open(owner_path, "rb") as handle:
    owner = plistlib.load(handle)
with open(helper_path, "rb") as handle:
    helper = plistlib.load(handle)

def require(condition, message):
    if not condition:
        raise SystemExit(f"error: {message}")

app_id = owner.get("com.apple.application-identifier")
require(isinstance(app_id, str) and app_id.startswith(team_id + "."),
        f"Kong.app has an invalid application identifier {app_id!r}")
require(owner.get("com.apple.developer.team-identifier") == team_id,
        "Kong.app team entitlement does not match the signing identity")
require(helper.get("com.apple.application-identifier") == app_id,
        "Kong Server application identifier differs from Kong.app")
require(helper.get("com.apple.developer.team-identifier") == team_id,
        "Kong Server team entitlement does not match the signing identity")
require(helper.get("com.apple.developer.ubiquity-kvstore-identifier") == app_id,
        "Kong Server ubiquity identifier differs from Kong.app")
require(app_id in helper.get("keychain-access-groups", []),
        "Kong Server keychain access groups do not include its application identifier")
require(helper.get("com.apple.developer.icloud-container-identifiers") ==
        owner.get("com.apple.developer.icloud-container-identifiers"),
        "Kong Server iCloud containers differ from Kong.app")
PY
    fi
  fi

  rm -f "$OUT_DIR/$archive_name"
  if [ -d "$stage_dir/Kong Server.app" ]; then
    COPYFILE_DISABLE=1 tar -C "$stage_dir" -czf "$OUT_DIR/$archive_name" bin lib "Kong Server.app"
  else
    COPYFILE_DISABLE=1 tar -C "$stage_dir" -czf "$OUT_DIR/$archive_name" bin lib
  fi
  rm -rf "$stage_dir"
}

TARGET_LIST=()
for target in ${TARGETS//,/ }; do
  TARGET_LIST+=("$target")
done
if [ "${#TARGET_LIST[@]}" -eq 0 ]; then
  echo "error: --targets requires at least one os-arch target" >&2
  exit 1
fi
if [ "$JOBS" -gt "${#TARGET_LIST[@]}" ]; then
  JOBS="${#TARGET_LIST[@]}"
fi

HOSTCAP_APP=""
HOSTCAP_APP_PATH="$OUT_DIR/Kong.app/Contents/Frameworks/libHostcap.dylib"
if [ -f "$HOSTCAP_APP_PATH" ] && [ -d "$REPO_ROOT/internal/hostcap" ]; then
  if ! find "$REPO_ROOT/internal/hostcap" \
      -path '*/.build/*' -prune -o \
      -type f \( -name '*.swift' -o -name 'Package.swift' -o -name '*.go' -o -name '*.h' -o -name '*.m' \) \
      -newer "$HOSTCAP_APP_PATH" -print -quit | grep -q .; then
    HOSTCAP_APP="$HOSTCAP_APP_PATH"
  fi
fi
case " $TARGETS " in
  *darwin-*)
    if [ -d "$REPO_ROOT/internal/hostcap/swift" ] && [ "$(uname -s)" = "Darwin" ]; then
      hostcap_ready=1
      for hostcap_arch in arm64 amd64; do
        case "$hostcap_arch" in
          amd64) lipo_arch="x86_64" ;;
          *) lipo_arch="$hostcap_arch" ;;
        esac
        if [ ! -f "$HOSTCAP_APP" ] || ! /usr/bin/lipo -archs "$HOSTCAP_APP" 2>/dev/null | tr ' ' '\n' | grep -qx "$lipo_arch"; then
          hostcap_ready=0
        fi
      done
      if [ "$hostcap_ready" -eq 0 ]; then
        echo "==> Universal libHostcap.dylib is unavailable; building server archives serially"
        JOBS=1
      fi
    fi
    ;;
esac

if [ "$JOBS" -eq 1 ]; then
  for target in "${TARGET_LIST[@]}"; do
    build_server_target "$target"
  done
  exit 0
fi

LOG_DIR="$(mktemp -d /tmp/kong-server-logs.XXXXXX)"
trap 'rm -rf "$LOG_DIR"' EXIT INT HUP TERM

failed=0
batch_pids=()
batch_targets=()
for target in "${TARGET_LIST[@]}"; do
  log="$LOG_DIR/$target.log"
  echo "==> Queued standalone server for $target"
  build_server_target "$target" >"$log" 2>&1 &
  batch_pids+=("$!")
  batch_targets+=("$target")
  if [ "${#batch_pids[@]}" -ge "$JOBS" ]; then
    idx=0
    while [ "$idx" -lt "${#batch_pids[@]}" ]; do
      if wait "${batch_pids[$idx]}"; then
        echo "==> Built standalone server for ${batch_targets[$idx]}"
      else
        echo "error: failed to build standalone server for ${batch_targets[$idx]}" >&2
        sed -n '1,240p' "$LOG_DIR/${batch_targets[$idx]}.log" >&2 || true
        failed=1
      fi
      idx=$((idx + 1))
    done
    batch_pids=()
    batch_targets=()
    if [ "$failed" -ne 0 ]; then
      break
    fi
  fi
done

if [ "$failed" -eq 0 ] && [ "${#batch_pids[@]}" -gt 0 ]; then
  idx=0
  while [ "$idx" -lt "${#batch_pids[@]}" ]; do
    if wait "${batch_pids[$idx]}"; then
      echo "==> Built standalone server for ${batch_targets[$idx]}"
    else
      echo "error: failed to build standalone server for ${batch_targets[$idx]}" >&2
      sed -n '1,240p' "$LOG_DIR/${batch_targets[$idx]}.log" >&2 || true
      failed=1
    fi
    idx=$((idx + 1))
  done
fi

if [ "$failed" -ne 0 ]; then
  exit 1
fi
