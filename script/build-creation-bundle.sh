#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

OUT_APP="build/darwin-arm64/Kong.app"
WITH_E2E=0
RELEASE_BUILD=0
NO_LOCAL_CACHE=0
SKIP_BASE_BUILD=0
SOURCE_URL_OVERRIDE=""
BUNDLE_NAME=""
BUNDLE_ID=""
SIGN_ID="${KONG_SIGN_IDENTITY:-}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out)
      OUT_APP="${2:?--out requires a path}"
      shift 2
      ;;
    --e2e)
      WITH_E2E=1
      shift
      ;;
    --release)
      RELEASE_BUILD=1
      shift
      ;;
    --no-local-cache)
      NO_LOCAL_CACHE=1
      shift
      ;;
    --skip-base-build)
      SKIP_BASE_BUILD=1
      shift
      ;;
    --source-url)
      SOURCE_URL_OVERRIDE="${2:?--source-url requires a value}"
      shift 2
      ;;
    --bundle-name)
      BUNDLE_NAME="${2:?--bundle-name requires a value}"
      shift 2
      ;;
    --bundle-id)
      BUNDLE_ID="${2:?--bundle-id requires a value}"
      shift 2
      ;;
    --sign)
      SIGN_ID="${2:?--sign requires an identity}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: build-creation-bundle.sh [--out Kong.app] [--e2e] [--release] [--no-local-cache] [--skip-base-build] [--source-url URL] [--bundle-name Name] [--bundle-id app.id] [--sign Identity]

The bundle skips first-run onboarding by default. Launch with KONG_OPEN_ONBOARDING=1 to test the guide.
The Beta and stable release workflow passes --release to enable first-run onboarding.
--skip-base-build reuses an already-built build/darwin-arm64/Kong.app (used by publish-release.sh).
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

codesign_with_retry() {
  local attempt=1
  local max_attempts=4
  local delay=2
  while true; do
    if /usr/bin/codesign "$@"; then
      return 0
    fi
    if [ "$attempt" -ge "$max_attempts" ]; then
      return 1
    fi
    echo "warning: codesign failed (attempt ${attempt}/${max_attempts}), retrying in ${delay}s..." >&2
    sleep "$delay"
    attempt=$((attempt + 1))
    delay=$((delay * 2))
  done
}

mygo_build_with_retry() {
  local attempt=1
  local max_attempts=5
  local delay=2
  while true; do
    if "$@"; then
      return 0
    fi
    if [ "$attempt" -ge "$max_attempts" ]; then
      return 1
    fi
    echo "warning: mygo build failed (attempt ${attempt}/${max_attempts}), retrying in ${delay}s..." >&2
    sleep "$delay"
    attempt=$((attempt + 1))
    delay=$((delay + 2))
  done
}

if [ -z "$SIGN_ID" ] || [ "$SIGN_ID" = "-" ]; then
  echo "error: formal Developer ID signing identity is required (ad-hoc '-' is forbidden)" >&2
  exit 1
fi

SIGN_TEAM_ID="$(printf '%s\n' "$SIGN_ID" | sed -nE 's/.*\(([A-Z0-9]{10})\).*/\1/p')"
if [ -z "$SIGN_TEAM_ID" ]; then
  echo "error: signing identity must include a 10-character Team ID, e.g. Developer ID Application: Name (ABCDE12345)" >&2
  exit 1
fi

case "$OUT_APP" in
  /*) OUT_ABS="$OUT_APP" ;;
  *) OUT_ABS="$REPO_ROOT/$OUT_APP" ;;
esac

# Avoid colliding with another concurrent mygo build in this shared workspace.
while pgrep -f 'mygo build' >/dev/null 2>&1; do
  sleep 2
done

REMOTEHOST_WORK=""
STAGE_SRC=""
HELPER_STAGE=""
PACK_PID=""
cleanup() {
  local rc=$?
  trap - EXIT
  if [ -n "$PACK_PID" ]; then
    if [ "$rc" -ne 0 ]; then
      pkill -TERM -P "$PACK_PID" 2>/dev/null || true
      kill -TERM "$PACK_PID" 2>/dev/null || true
    fi
    wait "$PACK_PID" 2>/dev/null || true
    PACK_PID=""
  fi
  if [ -n "$REMOTEHOST_WORK" ]; then
    rm -rf "$REMOTEHOST_WORK"
  fi
  if [ -n "$STAGE_SRC" ]; then
    rm -rf "$STAGE_SRC"
  fi
  if [ -n "$HELPER_STAGE" ]; then
    rm -rf "$HELPER_STAGE"
  fi
}
trap cleanup EXIT

if [ "$SKIP_BASE_BUILD" -eq 0 ]; then
  GOWORK=off go mod tidy
  if [ "${KONG_SKIP_ARCHLINT:-0}" != "1" ]; then
    ARCHLINT_BIN="$REPO_ROOT/.build/archlint"
    REBUILD_ARCHLINT=0
    if [ ! -x "$ARCHLINT_BIN" ]; then
      REBUILD_ARCHLINT=1
    else
      for archlint_src in "$REPO_ROOT"/script/archlint/main.go "$REPO_ROOT"/internal/archlint/*.go; do
        if [ "$archlint_src" -nt "$ARCHLINT_BIN" ]; then
          REBUILD_ARCHLINT=1
          break
        fi
      done
    fi
    if [ "$REBUILD_ARCHLINT" -eq 1 ]; then
      mkdir -p "$REPO_ROOT/.build"
      GOWORK=off go build -o "${ARCHLINT_BIN}.$$" ./script/archlint
      mv -f "${ARCHLINT_BIN}.$$" "$ARCHLINT_BIN"
    fi
    "$ARCHLINT_BIN" --root "$REPO_ROOT"
  fi
fi
REMOTEHOST_DYLIB=""
if [ -d "$REPO_ROOT/internal/remotehost/swift" ]; then
  REMOTEHOST_DYLIB="${KONG_PREPARED_REMOTEHOST_DYLIB:-}"
  if [ -z "$REMOTEHOST_DYLIB" ]; then
    REMOTEHOST_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kong-bundle-remotehost.XXXXXX")"
    REMOTEHOST_DYLIB="$REMOTEHOST_WORK/libRemotehost.dylib"
    python3 "$SCRIPT_DIR/prepare-remotehost.py" "$REMOTEHOST_DYLIB"
  fi
fi
# Local development bundles keep MyGo's native UI inspector (~400 KB);
# release builds (--release) leave it out unless MYGO_INSPECTOR is explicitly set.
if [ "$SKIP_BASE_BUILD" -eq 0 ]; then
  if [ "$RELEASE_BUILD" -eq 1 ] && [ -z "${MYGO_INSPECTOR:-}" ]; then
    mygo_build_with_retry go tool mygo build -skip-dmg -sign "$SIGN_ID"
  else
    MYGO_INSPECTOR="${MYGO_INSPECTOR:-1}" mygo_build_with_retry go tool mygo build -skip-dmg -sign "$SIGN_ID"
  fi
elif [ ! -d "$REPO_ROOT/build/darwin-arm64/Kong.app" ]; then
  echo "error: --skip-base-build requires an existing $REPO_ROOT/build/darwin-arm64/Kong.app" >&2
  exit 1
fi

BASE_APP="$REPO_ROOT/build/darwin-arm64/Kong.app"
if [ "$OUT_ABS" != "$BASE_APP" ]; then
  rm -rf "$OUT_ABS"
  mkdir -p "$(dirname "$OUT_ABS")"
  cp -R "$BASE_APP" "$OUT_ABS"
fi

mkdir -p "$OUT_ABS/Contents/MacOS" "$OUT_ABS/Contents/Frameworks" "$OUT_ABS/Contents/Helpers" "$OUT_ABS/Contents/Resources"
rm -f "$OUT_ABS/Contents/Helpers/mygo" "$OUT_ABS/Contents/Helpers/kong-server" "$OUT_ABS/Contents/Resources/src.tar.zst"

# Hash the source inputs of the server binary (everything ./cmd/kong links,
# plus the module files and the Go toolchain identity). The app embeds this in
# Info.plist and the server reports it at runtime, so an update that only
# touched UI code keeps the running server instead of restarting it.
echo "==> Hashing server source domain"
SERVER_DOMAIN_SHA="$("$SCRIPT_DIR/server-domain-hash.sh")"
if ! printf '%s' "$SERVER_DOMAIN_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
  echo "error: invalid server domain hash: $SERVER_DOMAIN_SHA" >&2
  exit 1
fi

CFG_META="$(python3 - "$REPO_ROOT/mygo.json" "$BUNDLE_ID" "$SOURCE_URL_OVERRIDE" <<'PY'
import json
import sys

cfg_path, bundle_id, src_url_override = sys.argv[1:4]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)

version = cfg.get("version", "0.0.0")
eff_id = bundle_id or cfg.get("identifier", "app.kong")
updates = cfg.get("updates") or {}
gh = updates.get("github", "")
prefix = updates.get("tagPrefix") or "v"
base_url = (updates.get("url") or "").rstrip("/")

source_url = src_url_override.strip()
if not source_url:
    if gh:
        source_url = f"https://github.com/{gh}/releases/download/{prefix}{version}/kong-{version}-src.tar.zst"
    elif base_url:
        source_url = f"{base_url}/kong-{version}-src.tar.zst"

print(version)
print(eff_id)
print(source_url)
PY
)"
CFG_VERSION="$(printf '%s\n' "$CFG_META" | sed -n '1p')"
EFF_BUNDLE_ID="$(printf '%s\n' "$CFG_META" | sed -n '2p')"
SOURCE_URL="$(printf '%s\n' "$CFG_META" | sed -n '3p')"

echo "==> Building and staging Kong Server.app helper (deduplicated Helpers/kong)"
HELPER_ROOT="$OUT_ABS/Contents/Resources/KongServer"
HELPER_APP="$HELPER_ROOT/Kong Server.app"
HELPER_CONTENTS="$HELPER_APP/Contents"
HELPER_EXE="$HELPER_CONTENTS/MacOS/kong"
HELPER_ICON="$HELPER_CONTENTS/Resources/AppIcon.icns"
HELPER_GHOSTTY="$HELPER_CONTENTS/Resources/libghostty-vt.dylib"
HELPER_REMOTEHOST="$HELPER_CONTENTS/Frameworks/libRemotehost.dylib"
HELPER_APPLECLOUD="$HELPER_CONTENTS/Frameworks/libApplecloud.dylib"
HELPER_IROHP2P="$HELPER_CONTENTS/Resources/libIrohp2p.dylib"
if [ ! -f "$OUT_ABS/Contents/Resources/libghostty-vt.dylib" ]; then
  echo "error: libghostty-vt.dylib missing before staging Kong Server.app" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Resources/AppIcon.icns" ]; then
  echo "error: AppIcon.icns missing before staging Kong Server.app" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Frameworks/libApplecloud.dylib" ]; then
  echo "error: libApplecloud.dylib missing before staging Kong Server.app" >&2
  exit 1
fi
SRC_IROHP2P=""
IROHP2P_SUBDIR=""
if [ -f "$OUT_ABS/Contents/Resources/libIrohp2p.dylib" ]; then
  SRC_IROHP2P="$OUT_ABS/Contents/Resources/libIrohp2p.dylib"
  IROHP2P_SUBDIR="Resources"
elif [ -f "$OUT_ABS/Contents/Frameworks/libIrohp2p.dylib" ]; then
  SRC_IROHP2P="$OUT_ABS/Contents/Frameworks/libIrohp2p.dylib"
  IROHP2P_SUBDIR="Frameworks"
else
  echo "error: libIrohp2p.dylib missing before staging Kong Server.app" >&2
  exit 1
fi
# Stage into a sibling directory first (dereferencing any existing symlinks)
# so re-running --skip-base-build on an already-deduplicated bundle is safe.
HELPER_STAGE="$(mktemp -d "$OUT_ABS/Contents/Resources/.KongServer-stage.XXXXXX")"
STAGE_HELPER_CONTENTS="$HELPER_STAGE/Kong Server.app/Contents"
mkdir -p "$STAGE_HELPER_CONTENTS/MacOS" "$STAGE_HELPER_CONTENTS/Resources" "$STAGE_HELPER_CONTENTS/Frameworks"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 GOWORK=off go build -trimpath \
  -ldflags "-s -w -X kong/internal/kongd.ServerDomainHash=$SERVER_DOMAIN_SHA" \
  -o "$STAGE_HELPER_CONTENTS/MacOS/kong" ./cmd/kong
chmod 755 "$STAGE_HELPER_CONTENTS/MacOS/kong"
cp -L "$OUT_ABS/Contents/Resources/libghostty-vt.dylib" "$STAGE_HELPER_CONTENTS/Resources/libghostty-vt.dylib"
chmod 644 "$STAGE_HELPER_CONTENTS/Resources/libghostty-vt.dylib"
cp -L "$OUT_ABS/Contents/Resources/AppIcon.icns" "$STAGE_HELPER_CONTENTS/Resources/AppIcon.icns"
chmod 644 "$STAGE_HELPER_CONTENTS/Resources/AppIcon.icns"
cp -L "$OUT_ABS/Contents/Frameworks/libApplecloud.dylib" "$STAGE_HELPER_CONTENTS/Frameworks/libApplecloud.dylib"
chmod 755 "$STAGE_HELPER_CONTENTS/Frameworks/libApplecloud.dylib"
cp -L "$SRC_IROHP2P" "$STAGE_HELPER_CONTENTS/Resources/libIrohp2p.dylib"
chmod 755 "$STAGE_HELPER_CONTENTS/Resources/libIrohp2p.dylib"
if [ -n "$REMOTEHOST_DYLIB" ]; then
  install -m 755 "$REMOTEHOST_DYLIB" "$STAGE_HELPER_CONTENTS/Frameworks/libRemotehost.dylib"
fi
rm -rf "$HELPER_ROOT"
mv "$HELPER_STAGE" "$HELPER_ROOT"
HELPER_STAGE=""
rm -f "$OUT_ABS/Contents/Helpers/kong"
ln -s "../Resources/KongServer/Kong Server.app/Contents/MacOS/kong" "$OUT_ABS/Contents/Helpers/kong"
python3 - "$HELPER_CONTENTS/Info.plist" "$CFG_VERSION" <<'PY'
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
STAGE_SRC="$(mktemp -d "${TMPDIR:-/tmp}/kong-pack-src.XXXXXX")"

SRC_ARCHIVE_OUT="$(dirname "$OUT_ABS")/kong-${CFG_VERSION}-src.tar.zst"
PACK_LOG="$STAGE_SRC/pack-source.log"
PACK_ENV="$STAGE_SRC/pack-result.env"
echo "==> Staging clean vendored source tree and packing $(basename "$SRC_ARCHIVE_OUT") in parallel with libKongCore.dylib"
(
  set -euo pipefail
  for root_file in "$REPO_ROOT"/*.go "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum" "$REPO_ROOT/mygo.json"; do
    [ -e "$root_file" ] || continue
    cp -p "$root_file" "$STAGE_SRC/"
  done
  if [ -e "$REPO_ROOT/AGENTS.md" ]; then
    cp -p "$REPO_ROOT/AGENTS.md" "$STAGE_SRC/"
  fi
  for sub in cmd internal locales resources script third_party; do
    if [ -d "$REPO_ROOT/$sub" ]; then
      rsync -a \
        --exclude='.*' \
        --exclude='__pycache__' \
        --exclude='*.pyc' \
        --exclude='*.test' \
        --exclude='*.app' \
        --exclude='*.provisionprofile' \
        --exclude='*.mobileprovision' \
        --exclude='rust/target' \
        "$REPO_ROOT/$sub" "$STAGE_SRC/"
    fi
  done
  if [ -d "$REPO_ROOT/.agents" ]; then
    rsync -a \
      --exclude='.DS_Store' \
      --exclude='__pycache__' \
      --exclude='*.pyc' \
      "$REPO_ROOT/.agents" "$STAGE_SRC/"
  fi

  (
    cd "$STAGE_SRC"
    GOWORK=off go mod tidy
    GOWORK=off go mod vendor
  )

  PACK_JSON="$("$OUT_ABS/Contents/Helpers/kong" creation pack-source --src "$STAGE_SRC" --out "$SRC_ARCHIVE_OUT")"
  SRC_SHA="$(printf '%s' "$PACK_JSON" | python3 -c 'import json, sys; print(json.load(sys.stdin)["src_sha256"])')"
  if ! printf '%s' "$SRC_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
    echo "error: invalid KongSourceSHA256 returned by pack-source: $SRC_SHA" >&2
    exit 1
  fi
  ARCHIVE_SHA="$(/usr/bin/shasum -a 256 "$SRC_ARCHIVE_OUT" | awk '{print $1}')"
  if ! printf '%s' "$ARCHIVE_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
    echo "error: invalid KongSourceArchiveSHA256 computed: $ARCHIVE_SHA" >&2
    exit 1
  fi
  SRC_BYTES="$(stat -f '%z' "$SRC_ARCHIVE_OUT")"
  echo "==> Packed external $(basename "$SRC_ARCHIVE_OUT"): $((SRC_BYTES / 1048576)) MiB ($SRC_BYTES bytes)"
  if [ "$SRC_BYTES" -gt 104857600 ]; then
    echo "error: source archive exceeds 100 MiB ceiling ($SRC_BYTES bytes)" >&2
    exit 1
  fi
  if [ "$NO_LOCAL_CACHE" -eq 0 ] && [ -n "${HOME:-}" ]; then
    LOCAL_CACHE_DIR="$HOME/Library/Caches/${EFF_BUNDLE_ID}/creation"
    mkdir -p "$LOCAL_CACHE_DIR"
    cp "$SRC_ARCHIVE_OUT" "$LOCAL_CACHE_DIR/src-${ARCHIVE_SHA}.tar.zst"
    chmod 600 "$LOCAL_CACHE_DIR/src-${ARCHIVE_SHA}.tar.zst"
  fi
  printf 'SRC_SHA=%s\nARCHIVE_SHA=%s\n' "$SRC_SHA" "$ARCHIVE_SHA" >"$PACK_ENV"
) >"$PACK_LOG" 2>&1 &
PACK_PID=$!

CORE_TAGS="kong_core"
CLANG_DEFINES=""
if [ "$WITH_E2E" -eq 1 ]; then
  CORE_TAGS="kong_core,e2e"
  CLANG_DEFINES="-DKONG_HOST_TEST_KEY_ENV=1"
elif [ "$RELEASE_BUILD" -eq 1 ] && [ -z "${MYGO_INSPECTOR:-}" ]; then
  # The release core is built outside `mygo build`, so add the production
  # tag here as well. Without it, stale ui.Element checks panic instead of
  # being compiled out as a no-op.
  CORE_TAGS="kong_core,mygo_noinspector"
fi

MYGO_META_LDFLAGS="$(python3 - "$REPO_ROOT/mygo.json" "$BUNDLE_NAME" "$BUNDLE_ID" <<'PY'
import json
import os
import shlex
import sys

cfg_path, bundle_name, bundle_id = sys.argv[1:4]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)

name = bundle_name or cfg.get("name", "Kong")
version = cfg.get("version", "")
identifier = bundle_id or cfg.get("identifier", "app.kong")
flags = [
    "-X github.com/egoist/mygo.production=1",
    f"-X github.com/egoist/mygo.packageName={shlex.quote(name)}",
]
if version:
    flags.append(f"-X github.com/egoist/mygo.packageVersion={shlex.quote(version)}")
if identifier:
    flags.append(f"-X github.com/egoist/mygo.packageIdentifier={shlex.quote(identifier)}")
updates = cfg.get("updates") or {}
pub = updates.get("publicKey", "")
gh = updates.get("github", "")
url = updates.get("url", "").rstrip("/")
feed = ""
if gh:
    prefix = updates.get("tagPrefix") or "v"
    if prefix != "v":
        feed = f"github:{gh}@{prefix}:update-darwin-arm64.json"
    else:
        feed = f"https://github.com/{gh}/releases/latest/download/update-darwin-arm64.json"
elif url:
    feed = f"{url}/update-darwin-arm64.json"
if feed and pub:
    flags.append(f"-X github.com/egoist/mygo.packageUpdateFeed={shlex.quote(feed)}")
    flags.append(f"-X github.com/egoist/mygo.packageUpdateKey={shlex.quote(pub)}")
fb_url = os.environ.get("KONG_FEEDBACK_URL", "").strip()
fb_tok = os.environ.get("KONG_FEEDBACK_TOKEN", "").strip()
if fb_url:
    flags.append(f"-X main.DefaultFeedbackURL={shlex.quote(fb_url)}")
if fb_tok:
    flags.append(f"-X main.DefaultFeedbackToken={shlex.quote(fb_tok)}")
print(" ".join(flags))
PY
)"

echo "==> Building factory libKongCore.dylib (-tags $CORE_TAGS)"
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 GOWORK=off go build \
  -buildmode=c-shared \
  -tags "$CORE_TAGS" \
  -trimpath \
  -ldflags "-s -w -X main.CoreBuildID=factory $MYGO_META_LDFLAGS" \
  -o "$OUT_ABS/Contents/Frameworks/libKongCore.dylib" .
rm -f "$OUT_ABS/Contents/Frameworks/libKongCore.h"
chmod 755 "$OUT_ABS/Contents/Frameworks/libKongCore.dylib"

echo "==> Compiling native kong-host launcher"
/usr/bin/clang -arch arm64 -mmacosx-version-min=13.0 -fobjc-arc -O2 $CLANG_DEFINES \
  -framework Foundation -framework Security -framework CoreGraphics \
  "$REPO_ROOT/cmd/kong-host/src/main.m" -o "$OUT_ABS/Contents/MacOS/Kong"
chmod 755 "$OUT_ABS/Contents/MacOS/Kong"

PACK_RC=0
if ! wait "$PACK_PID"; then
  PACK_RC=1
fi
PACK_PID=""
cat "$PACK_LOG"
if [ "$PACK_RC" -ne 0 ] || [ ! -f "$PACK_ENV" ]; then
  echo "error: source packaging failed" >&2
  exit 1
fi
# shellcheck disable=SC1090
. "$PACK_ENV"

echo "==> Patching Contents/Info.plist"
python3 - "$OUT_ABS/Contents/Info.plist" "$SRC_SHA" "$ARCHIVE_SHA" "$SOURCE_URL" "$SIGN_TEAM_ID" "$WITH_E2E" "$BUNDLE_NAME" "$BUNDLE_ID" "$SERVER_DOMAIN_SHA" "$RELEASE_BUILD" <<'PY'
import plistlib
import sys

plist_path, src_sha, archive_sha, source_url, team_id, with_e2e, bundle_name, bundle_id, server_domain_sha, release_build = sys.argv[1:]
with open(plist_path, "rb") as f:
    data = plistlib.load(f)

data["CFBundleExecutable"] = "Kong"
data["KongSourceSHA256"] = src_sha
data["KongSourceArchiveSHA256"] = archive_sha
data["KongServerDomainSHA256"] = server_domain_sha
if source_url:
    data["KongSourceURL"] = source_url
data["KongTeamID"] = team_id
data["KongWithE2E"] = (with_e2e == "1")
data["KongReleaseBuild"] = (release_build == "1")
# kong-host reads the Labs preference before loading Kong and only then sets
# MTL_HUD_ENABLED. Do not put the HUD in LaunchServices' environment: every
# launch would load libMTLHud, which deadlocks on Apple's Paravirt GPU.
environment = data.get("LSEnvironment")
if isinstance(environment, dict):
    environment.pop("MTL_HUD_ENABLED", None)
    environment.pop("MTL_HUD_DISABLE_MENU_BAR", None)
    if not environment:
        data.pop("LSEnvironment", None)
if not data.get("NSMicrophoneUsageDescription"):
    data["NSMicrophoneUsageDescription"] = "Kong uses your microphone to record voice messages in coding sessions."
if not data.get("NSCameraUsageDescription"):
    data["NSCameraUsageDescription"] = "Kong uses your camera to scan server pairing QR codes."
if not data.get("NSLocalNetworkUsageDescription"):
    data["NSLocalNetworkUsageDescription"] = "Kong finds your own Macs on the local network to share terminals, files and the desktop."
bonjour = data.get("NSBonjourServices")
if not isinstance(bonjour, list):
    bonjour = []
if "_kong._tcp" not in bonjour:
    bonjour.append("_kong._tcp")
data["NSBonjourServices"] = bonjour
if bundle_name:
    data["CFBundleName"] = bundle_name
    data["CFBundleDisplayName"] = bundle_name
if bundle_id:
    data["CFBundleIdentifier"] = bundle_id

with open(plist_path, "wb") as f:
    plistlib.dump(data, f, fmt=plistlib.FMT_XML, sort_keys=False)
PY

ENTITLEMENTS="$REPO_ROOT/cmd/kong-host/entitlements.plist"
PROVISION_PROFILE=""
if [ -z "$BUNDLE_ID" ] || [ "$BUNDLE_ID" = "app.kong" ]; then
  if [ -n "${KONG_PROVISION_PROFILE:-}" ] && [ -f "$KONG_PROVISION_PROFILE" ]; then
    PROVISION_PROFILE="$KONG_PROVISION_PROFILE"
  elif [ -f "$REPO_ROOT/script/Kong.provisionprofile" ]; then
    PROVISION_PROFILE="$REPO_ROOT/script/Kong.provisionprofile"
  else
    PROVISION_PROFILE="$(python3 - "$SIGN_TEAM_ID" <<'PY' || true
import datetime, glob, os, plistlib, subprocess, sys
team_id = sys.argv[1]
want_app_id = f"{team_id}.app.kong"
now = datetime.datetime.now(datetime.timezone.utc)
best = None
for path in glob.glob(os.path.expanduser("~/Library/Developer/Xcode/UserData/Provisioning Profiles/*.provisionprofile")):
    res = subprocess.run(["/usr/bin/security", "cms", "-D", "-i", path], capture_output=True)
    if res.returncode != 0:
        continue
    try:
        data = plistlib.loads(res.stdout)
    except Exception:
        continue
    if data.get("ProvisionedDevices"):
        continue  # skip development profiles for Developer ID builds
    exp = data.get("ExpirationDate")
    if isinstance(exp, datetime.datetime):
        if exp.tzinfo is None:
            exp = exp.replace(tzinfo=datetime.timezone.utc)
        if exp <= now:
            continue
    ent = data.get("Entitlements", {})
    if ent.get("com.apple.application-identifier") != want_app_id:
        continue
    if not ent.get("com.apple.developer.ubiquity-kvstore-identifier"):
        continue
    mtime = os.path.getmtime(path)
    if best is None or mtime > best[0]:
        best = (mtime, path)
if best:
    print(best[1])
PY
)"
  fi
fi

if [ -n "$PROVISION_PROFILE" ] && [ -f "$PROVISION_PROFILE" ]; then
  echo "==> Embedding iCloud provisioning profile from $PROVISION_PROFILE"
  cp "$PROVISION_PROFILE" "$OUT_ABS/Contents/embedded.provisionprofile"
  RESOLVED_ENTITLEMENTS="$STAGE_SRC/entitlements-icloud-resolved.plist"
  python3 - "$REPO_ROOT/cmd/kong-host/entitlements-icloud.plist" "$PROVISION_PROFILE" "$RESOLVED_ENTITLEMENTS" "$SIGN_TEAM_ID" <<'PY'
import plistlib, subprocess, sys
tmpl_path, prof_path, out_path, sign_team = sys.argv[1:5]
cms = subprocess.run(["/usr/bin/security", "cms", "-D", "-i", prof_path], capture_output=True, check=True)
prof = plistlib.loads(cms.stdout)
prof_ent = prof.get("Entitlements", {})
team = prof_ent.get("com.apple.developer.team-identifier") or sign_team
if team != sign_team:
    raise SystemExit(f"error: provisioning profile team {team!r} does not match signing identity team {sign_team!r}")
app_id = prof_ent.get("com.apple.application-identifier") or f"{team}.app.kong"
env_val = prof_ent.get("com.apple.developer.icloud-container-environment", "Production")
if isinstance(env_val, list):
    env_val = "Production" if "Production" in env_val else (env_val[0] if env_val else "Production")

with open(tmpl_path, "rb") as f:
    ent = plistlib.load(f)

ent["com.apple.application-identifier"] = app_id
ent["com.apple.developer.team-identifier"] = team
ent["com.apple.developer.icloud-container-environment"] = env_val
ent["com.apple.developer.ubiquity-kvstore-identifier"] = app_id
ent["keychain-access-groups"] = [app_id]
if isinstance(prof_ent.get("com.apple.developer.icloud-container-identifiers"), list):
    ent["com.apple.developer.icloud-container-identifiers"] = prof_ent["com.apple.developer.icloud-container-identifiers"]
aps_env = prof_ent.get("com.apple.developer.aps-environment")
if isinstance(aps_env, str) and aps_env.strip():
    ent["com.apple.developer.aps-environment"] = aps_env.strip()
elif isinstance(aps_env, list) and aps_env:
    ent["com.apple.developer.aps-environment"] = "production" if "production" in aps_env else str(aps_env[0]).strip()

with open(out_path, "wb") as f:
    plistlib.dump(ent, f, fmt=plistlib.FMT_XML, sort_keys=False)
PY
  ENTITLEMENTS="$RESOLVED_ENTITLEMENTS"
else
  echo "error: Kong requires an iCloud provisioning profile for autonomous device registration" >&2
  exit 1
fi
if [ -n "$PROVISION_PROFILE" ] && [ -f "$PROVISION_PROFILE" ]; then
  cp "$PROVISION_PROFILE" "$HELPER_CONTENTS/embedded.provisionprofile"
else
  rm -f "$HELPER_CONTENTS/embedded.provisionprofile"
fi
echo "==> Signing bundle inside-out with $SIGN_ID ($ENTITLEMENTS)"
codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$HELPER_GHOSTTY"
if [ -f "$HELPER_REMOTEHOST" ]; then
  codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$HELPER_REMOTEHOST"
fi
codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$HELPER_APPLECLOUD"
codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$HELPER_IROHP2P"
codesign_with_retry --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" \
  --identifier app.kong.server --sign "$SIGN_ID" "$HELPER_EXE"
codesign_with_retry --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" \
  --identifier app.kong.server --sign "$SIGN_ID" "$HELPER_APP"
/usr/bin/codesign --verify --deep --strict "$HELPER_APP"

# Deduplicate shared native dylibs in Kong.app by symlinking into the self-contained
# nested Kong Server.app (which keeps real signed copies for ditto staging).
rm -f "$OUT_ABS/Contents/Resources/libghostty-vt.dylib"
ln -s "KongServer/Kong Server.app/Contents/Resources/libghostty-vt.dylib" "$OUT_ABS/Contents/Resources/libghostty-vt.dylib"
if [ "$IROHP2P_SUBDIR" = "Resources" ]; then
  rm -f "$OUT_ABS/Contents/Resources/libIrohp2p.dylib"
  ln -s "KongServer/Kong Server.app/Contents/Resources/libIrohp2p.dylib" "$OUT_ABS/Contents/Resources/libIrohp2p.dylib"
else
  rm -f "$OUT_ABS/Contents/Frameworks/libIrohp2p.dylib"
  ln -s "../Resources/KongServer/Kong Server.app/Contents/Resources/libIrohp2p.dylib" "$OUT_ABS/Contents/Frameworks/libIrohp2p.dylib"
fi
rm -f "$OUT_ABS/Contents/Frameworks/libApplecloud.dylib"
ln -s "../Resources/KongServer/Kong Server.app/Contents/Frameworks/libApplecloud.dylib" "$OUT_ABS/Contents/Frameworks/libApplecloud.dylib"
if [ -f "$HELPER_REMOTEHOST" ]; then
  rm -f "$OUT_ABS/Contents/Frameworks/libRemotehost.dylib"
  ln -s "../Resources/KongServer/Kong Server.app/Contents/Frameworks/libRemotehost.dylib" "$OUT_ABS/Contents/Frameworks/libRemotehost.dylib"
fi

for dylib in "$OUT_ABS"/Contents/Frameworks/*.dylib "$OUT_ABS"/Contents/Resources/*.dylib; do
  [ -e "$dylib" ] || continue
  [ -L "$dylib" ] && continue
  codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$dylib"
done
for helper in "$OUT_ABS"/Contents/Helpers/*; do
  [ -e "$helper" ] || continue
  [ -L "$helper" ] && continue
  codesign_with_retry --force --options runtime --timestamp --sign "$SIGN_ID" "$helper"
done
FSKIT_SOURCE_DIR="$REPO_ROOT/darwin/KongFSKitExtension"
FSKIT_APPEX="$OUT_ABS/Contents/Extensions/KongFSKitExtension.appex"
FSKIT_SDK="$(xcrun --sdk macosx --show-sdk-path 2>/dev/null || true)"
FSKIT_HOST_BUNDLE_ID="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$OUT_ABS/Contents/Info.plist" 2>/dev/null || true)"
if [ -z "$FSKIT_HOST_BUNDLE_ID" ]; then
  FSKIT_HOST_BUNDLE_ID="${BUNDLE_ID:-app.kong}"
fi
FSKIT_BUNDLE_ID="${KONG_FSKIT_BUNDLE_ID:-${FSKIT_HOST_BUNDLE_ID}.fskit}"
# Kong's Developer ID profile keeps the historical application identifier
# (SD58V5WA54.app.kong), so an FSKit profile may be issued as that identifier
# plus ".fskit" instead of the current CFBundleIdentifier.
FSKIT_HOST_APP_ID=""
if [ -f "$OUT_ABS/Contents/embedded.provisionprofile" ]; then
  FSKIT_HOST_APP_ID="$(security cms -D -i "$OUT_ABS/Contents/embedded.provisionprofile" 2>/dev/null \
    | /usr/bin/plutil -extract Entitlements.com.apple.application-identifier raw -o - - 2>/dev/null || true)"
fi
FSKIT_PROFILE="${KONG_FSKIT_PROVISION_PROFILE:-}"
if [ -z "$FSKIT_PROFILE" ]; then
  FSKIT_PROFILE="$(python3 - "$FSKIT_BUNDLE_ID" "$FSKIT_HOST_APP_ID" <<'PY'
import datetime
import glob
import os
import plistlib
import subprocess
import sys

bundle_id = sys.argv[1]
host_app_id = sys.argv[2]
now = datetime.datetime.now(datetime.timezone.utc)
paths = []
for base in (
    os.path.expanduser("~/Library/Developer/Xcode/UserData/Provisioning Profiles"),
    os.path.expanduser("~/Library/MobileDevice/Provisioning Profiles"),
):
    paths.extend(glob.glob(os.path.join(base, "*.provisionprofile")))
    paths.extend(glob.glob(os.path.join(base, "*.mobileprovision")))

best = None
for path in paths:
    res = subprocess.run(["/usr/bin/security", "cms", "-D", "-i", path], capture_output=True)
    if res.returncode != 0:
        continue
    try:
        data = plistlib.loads(res.stdout)
    except Exception:
        continue
    ent = data.get("Entitlements", {})
    if not ent.get("com.apple.developer.fskit.fsmodule"):
        continue
    app_id = str(ent.get("com.apple.application-identifier", ""))
    suffix = bundle_id.rsplit(".", 1)[-1]
    legacy_app_id = host_app_id + "." + suffix if host_app_id else ""
    if app_id != bundle_id and not app_id.endswith("." + bundle_id) and app_id != legacy_app_id:
        continue
    expires = data.get("ExpirationDate")
    if isinstance(expires, datetime.datetime):
        if expires.tzinfo is None:
            expires = expires.replace(tzinfo=datetime.timezone.utc)
        if expires <= now:
            continue
    score = 0
    if data.get("ProvisionsAllDevices"):
        score += 4
    if not data.get("ProvisionedDevices"):
        score += 2
    mtime = os.path.getmtime(path)
    if best is None or (score, mtime) > best[:2]:
        best = (score, mtime, path)
if best:
    print(best[2])
PY
)"
fi

if [ ! -d "$FSKIT_SOURCE_DIR" ]; then
  if [ "$RELEASE_BUILD" -eq 1 ] || [ "${KONG_FSKIT_REQUIRED:-0}" = "1" ]; then
    echo "error: $FSKIT_SOURCE_DIR is missing; Kong releases must include KongFSKitExtension" >&2
    exit 1
  fi
  echo "notice: KongFSKitExtension source is missing; skipping appex embed (development build)"
elif [ -z "$FSKIT_SDK" ] || ! command -v swiftc >/dev/null 2>&1; then
  if [ "$RELEASE_BUILD" -eq 1 ] || [ "${KONG_FSKIT_REQUIRED:-0}" = "1" ]; then
    echo "error: macOS SDK or swiftc is unavailable; Kong releases must include KongFSKitExtension" >&2
    exit 1
  fi
  echo "notice: macOS SDK or swiftc is unavailable; skipping appex embed (development build)"
elif [ -z "$FSKIT_PROFILE" ] || [ ! -f "$FSKIT_PROFILE" ]; then
  if [ "$RELEASE_BUILD" -eq 1 ] || [ "${KONG_FSKIT_REQUIRED:-0}" = "1" ]; then
    echo "error: no Developer ID provisioning profile for $FSKIT_BUNDLE_ID with the FSKit Module capability was found." >&2
    echo "       Register $FSKIT_BUNDLE_ID in App Store Connect, enable FSKit Module, create a Mac App Direct profile," >&2
    echo "       download it, and set KONG_FSKIT_PROVISION_PROFILE to its path." >&2
    exit 1
  fi
  echo "notice: no FSKit provisioning profile for $FSKIT_BUNDLE_ID; skipping appex embed (development build)"
else
  echo "==> Building & signing KongFSKitExtension.appex ($FSKIT_BUNDLE_ID)"
  FSKIT_VERSION="${KONG_FSKIT_VERSION:-1.0}"
  FSKIT_BUILD="${KONG_FSKIT_BUILD:-1}"
  mkdir -p "$FSKIT_APPEX/Contents/MacOS"
  cp "$FSKIT_SOURCE_DIR/Info.plist" "$FSKIT_APPEX/Contents/Info.plist"
  plutil -replace CFBundleIdentifier -string "$FSKIT_BUNDLE_ID" "$FSKIT_APPEX/Contents/Info.plist"
  plutil -replace CFBundleShortVersionString -string "$FSKIT_VERSION" "$FSKIT_APPEX/Contents/Info.plist"
  plutil -replace CFBundleVersion -string "$FSKIT_BUILD" "$FSKIT_APPEX/Contents/Info.plist"
  cp "$FSKIT_PROFILE" "$FSKIT_APPEX/Contents/embedded.provisionprofile"
  # App-extension bundles must enter through Foundation's NSExtensionMain,
  # which sets up the extension runtime before the Swift @main type runs.
  # A plain Swift main traps in ExtensionFoundation's MainActor.assumeIsolated
  # as soon as fskit_agent launches the module.
  swiftc -O -sdk "$FSKIT_SDK" -target arm64-apple-macosx26.0 \
    -framework FSKit -framework ExtensionFoundation \
    -Xlinker -e -Xlinker _NSExtensionMain \
    "$FSKIT_SOURCE_DIR"/Sources/KongFSKitExtension/*.swift \
    -o "$FSKIT_APPEX/Contents/MacOS/KongFSKitExtension"
  FSKIT_ENTITLEMENTS="$STAGE_SRC/kong-fskit-entitlements-resolved.plist"
  python3 - "$FSKIT_SOURCE_DIR/KongFSKitExtension.entitlements" "$FSKIT_PROFILE" "$FSKIT_ENTITLEMENTS" "$SIGN_TEAM_ID" "$FSKIT_BUNDLE_ID" "$FSKIT_HOST_APP_ID" <<'PY'
import plistlib
import subprocess
import sys

template_path, profile_path, out_path, sign_team, bundle_id, host_app_id = sys.argv[1:7]
profile = plistlib.loads(
    subprocess.run(["/usr/bin/security", "cms", "-D", "-i", profile_path], capture_output=True, check=True).stdout
)
profile_ent = profile.get("Entitlements", {})
if not profile_ent.get("com.apple.developer.fskit.fsmodule"):
    raise SystemExit("error: provisioning profile does not include com.apple.developer.fskit.fsmodule")
team = profile_ent.get("com.apple.developer.team-identifier") or sign_team
if team != sign_team:
    raise SystemExit(f"error: FSKit provisioning profile team {team!r} does not match {sign_team!r}")
app_id = profile_ent.get("com.apple.application-identifier") or f"{team}.{bundle_id}"
suffix = bundle_id.rsplit(".", 1)[-1]
legacy_app_id = f"{host_app_id}.{suffix}" if host_app_id else ""
if app_id != bundle_id and not app_id.endswith("." + bundle_id) and app_id != legacy_app_id:
    raise SystemExit(f"error: FSKit provisioning profile app id {app_id!r} does not match {bundle_id!r}")
with open(template_path, "rb") as handle:
    merged = plistlib.load(handle)
merged["com.apple.application-identifier"] = app_id
merged["com.apple.developer.team-identifier"] = team
merged["com.apple.developer.fskit.fsmodule"] = True
with open(out_path, "wb") as handle:
    plistlib.dump(merged, handle, fmt=plistlib.FMT_XML, sort_keys=False)
PY
  codesign_with_retry --force --options runtime --timestamp \
    --entitlements "$FSKIT_ENTITLEMENTS" \
    --sign "$SIGN_ID" "$FSKIT_APPEX"
  /usr/bin/codesign --verify --strict "$FSKIT_APPEX"
  if ! /usr/bin/codesign -d --entitlements :- "$FSKIT_APPEX" 2>/dev/null | grep -q 'com.apple.developer.fskit.fsmodule'; then
    echo "error: signed KongFSKitExtension.appex is missing the FSKit Module entitlement" >&2
    exit 1
  fi
fi
codesign_with_retry --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" --sign "$SIGN_ID" "$OUT_ABS/Contents/MacOS/Kong"
codesign_with_retry --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" --sign "$SIGN_ID" "$OUT_ABS"

echo "==> Verifying slim bundle layout & code signature"
if [ -e "$OUT_ABS/Contents/Resources/src.tar.zst" ] || [ -e "$OUT_ABS/Contents/Helpers/mygo" ] || [ -e "$OUT_ABS/Contents/Helpers/kong-server" ]; then
  echo "error: slim bundle still contains disallowed source/helper artifacts inside $OUT_ABS" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Helpers/kong" ] || [ ! -x "$OUT_ABS/Contents/Helpers/kong" ]; then
  echo "error: Contents/Helpers/kong missing or not executable in $OUT_ABS" >&2
  exit 1
fi
if [ ! -f "$SRC_ARCHIVE_OUT" ]; then
  echo "error: external source archive missing at $SRC_ARCHIVE_OUT" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Resources/libghostty-vt.dylib" ]; then
  echo "error: libghostty-vt.dylib missing in $OUT_ABS/Contents/Resources" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Resources/AppIcon.icns" ]; then
  echo "error: AppIcon.icns missing in $OUT_ABS/Contents/Resources" >&2
  exit 1
fi
if [ ! -f "$HELPER_EXE" ] || [ ! -f "$HELPER_ICON" ]; then
  echo "error: nested Kong Server.app is incomplete at $HELPER_APP" >&2
  exit 1
fi
if [ ! -f "$HELPER_APPLECLOUD" ]; then
  echo "error: nested Kong Server.app is missing libApplecloud.dylib" >&2
  exit 1
fi
if [ ! -f "$HELPER_IROHP2P" ]; then
  echo "error: nested Kong Server.app is missing libIrohp2p.dylib" >&2
  exit 1
fi
if [ "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - "$HELPER_CONTENTS/Info.plist")" != "app.kong.server" ]; then
  echo "error: nested Kong Server.app has the wrong bundle identifier" >&2
  exit 1
fi
if [ "$(/usr/bin/plutil -extract CFBundleIconFile raw -o - "$HELPER_CONTENTS/Info.plist")" != "AppIcon.icns" ]; then
  echo "error: nested Kong Server.app does not declare AppIcon.icns" >&2
  exit 1
fi
if ! /usr/bin/plutil -extract NSLocalNetworkUsageDescription raw -o - "$HELPER_CONTENTS/Info.plist" | grep -q .; then
  echo "error: nested Kong Server.app does not explain local network access" >&2
  exit 1
fi
if ! /usr/bin/plutil -extract NSBonjourServices json -o - "$HELPER_CONTENTS/Info.plist" | grep -q '"_kong._tcp"'; then
  echo "error: nested Kong Server.app does not declare _kong._tcp Bonjour service" >&2
  exit 1
fi
if [ "$(/usr/bin/plutil -extract NSPrincipalClass raw -o - "$HELPER_CONTENTS/Info.plist")" != "NSApplication" ]; then
  echo "error: nested Kong Server.app does not declare NSPrincipalClass=NSApplication" >&2
  exit 1
fi
MAIN_PLIST="$OUT_ABS/Contents/Info.plist"
if ! /usr/bin/plutil -extract NSLocalNetworkUsageDescription raw -o - "$MAIN_PLIST" | grep -q .; then
  echo "error: Kong.app does not explain local network access" >&2
  exit 1
fi
if ! /usr/bin/plutil -extract NSBonjourServices json -o - "$MAIN_PLIST" | grep -q '"_kong._tcp"'; then
  echo "error: Kong.app does not declare _kong._tcp Bonjour service" >&2
  exit 1
fi
if ! /usr/bin/plutil -extract NSMicrophoneUsageDescription raw -o - "$MAIN_PLIST" | grep -q .; then
  echo "error: Kong.app does not explain microphone access" >&2
  exit 1
fi
if ! /usr/bin/plutil -extract NSCameraUsageDescription raw -o - "$MAIN_PLIST" | grep -q .; then
  echo "error: Kong.app does not explain camera access" >&2
  exit 1
fi
/usr/bin/codesign --verify --deep --strict "$HELPER_APP"
HELPER_CODESIGN_INFO="$(/usr/bin/codesign -dv --verbose=4 "$HELPER_APP" 2>&1)"
if ! printf '%s\n' "$HELPER_CODESIGN_INFO" | grep -q "Identifier=app.kong.server"; then
  echo "error: nested Kong Server.app has the wrong code identifier:" >&2
  printf '%s\n' "$HELPER_CODESIGN_INFO" >&2
  exit 1
fi
if ! printf '%s\n' "$HELPER_CODESIGN_INFO" | grep -q "Authority=Developer ID Application: "; then
  echo "error: nested Kong Server.app is not signed with Developer ID:" >&2
  printf '%s\n' "$HELPER_CODESIGN_INFO" >&2
  exit 1
fi
if ! printf '%s\n' "$HELPER_CODESIGN_INFO" | grep -q "TeamIdentifier=$SIGN_TEAM_ID"; then
  echo "error: nested Kong Server.app has the wrong TeamIdentifier:" >&2
  printf '%s\n' "$HELPER_CODESIGN_INFO" >&2
  exit 1
fi
if printf '%s\n' "$HELPER_CODESIGN_INFO" | grep -q "Signature=adhoc"; then
  echo "error: nested Kong Server.app must not use an ad-hoc signature" >&2
  exit 1
fi
HELPER_ENTITLEMENTS="$(/usr/bin/codesign -d --entitlements :- "$HELPER_APP" 2>/dev/null || true)"
for key in \
  com.apple.application-identifier \
  com.apple.developer.ubiquity-kvstore-identifier \
  com.apple.developer.icloud-container-identifiers \
  keychain-access-groups
do
  if ! printf '%s\n' "$HELPER_ENTITLEMENTS" | grep -q "$key"; then
    echo "error: nested Kong Server.app is missing iCloud entitlement $key" >&2
    exit 1
  fi
done
/usr/bin/codesign -d --entitlements :- "$HELPER_APP" >"$STAGE_SRC/helper-entitlements.plist" 2>/dev/null
/usr/bin/codesign -d --entitlements :- "$OUT_ABS" >"$STAGE_SRC/main-entitlements.plist" 2>/dev/null
python3 - "$STAGE_SRC/helper-entitlements.plist" "$STAGE_SRC/main-entitlements.plist" "$SIGN_TEAM_ID" <<'PY'
import plistlib
import sys

helper_path, owner_path, team_id = sys.argv[1:4]
with open(helper_path, "rb") as handle:
    helper = plistlib.load(handle)
with open(owner_path, "rb") as handle:
    owner = plistlib.load(handle)

def require(condition, message):
    if not condition:
        raise SystemExit(f"error: {message}")

app_id = owner.get("com.apple.application-identifier")
require(isinstance(app_id, str) and app_id.startswith(team_id + "."),
        f"Kong.app has an invalid application identifier {app_id!r}")
require(owner.get("com.apple.developer.team-identifier") == team_id,
        "Kong.app team entitlement does not match its signing team")
require(helper.get("com.apple.application-identifier") == app_id,
        "Kong Server application identifier differs from Kong.app")
require(helper.get("com.apple.developer.team-identifier") == team_id,
        "Kong Server team entitlement does not match its signing team")
require(helper.get("com.apple.developer.ubiquity-kvstore-identifier") == app_id,
        "Kong Server ubiquity identifier differs from Kong.app")
require(app_id in helper.get("keychain-access-groups", []),
        "Kong Server keychain access groups do not include its application identifier")
require(helper.get("com.apple.developer.icloud-container-identifiers") ==
        owner.get("com.apple.developer.icloud-container-identifiers"),
        "Kong Server iCloud containers differ from Kong.app")
PY
/usr/bin/codesign --verify --deep --strict "$OUT_ABS"
CODESIGN_INFO="$(/usr/bin/codesign -dv --verbose=4 "$OUT_ABS" 2>&1)"
if ! printf '%s' "$CODESIGN_INFO" | grep -q "TeamIdentifier=$SIGN_TEAM_ID"; then
  echo "error: expected TeamIdentifier=$SIGN_TEAM_ID in codesign info:" >&2
  printf '%s\n' "$CODESIGN_INFO" >&2
  exit 1
fi
echo "Built & signed slim creation bundle cleanly: $OUT_ABS (src_archive=$SRC_ARCHIVE_OUT, KongSourceSHA256=$SRC_SHA, TeamIdentifier=$SIGN_TEAM_ID, e2e=$WITH_E2E)"
