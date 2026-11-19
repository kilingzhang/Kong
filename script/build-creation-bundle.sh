#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

OUT_APP="build/darwin-arm64/Kong.app"
WITH_E2E=0
RELEASE_BUILD=0
NO_LOCAL_CACHE=0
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
Usage: build-creation-bundle.sh [--out Kong.app] [--e2e] [--release] [--no-local-cache] [--source-url URL] [--bundle-name Name] [--bundle-id app.id] [--sign Identity]

The bundle skips first-run onboarding by default. Launch with KONG_OPEN_ONBOARDING=1 to test the guide.
The Beta and stable release workflow passes --release to enable first-run onboarding.
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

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

GOWORK=off go mod tidy
# This is the local development bundle, so keep MyGo's native UI inspector
# (~400 KB) even though the build is otherwise a production one. Release
# builds use publish-release.sh and leave it out.
MYGO_INSPECTOR=1 go tool mygo build -skip-dmg -sign "$SIGN_ID"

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
SERVER_DOMAIN_SHA="$(
  cd "$REPO_ROOT"
  {
    {
      GOWORK=off go list -deps -f '{{.Dir}}' ./cmd/kong | grep -F "$REPO_ROOT/" | sort -u | while IFS= read -r dir; do
        find "$dir" -maxdepth 1 -type f \( -name '*.go' -o -name '*.c' -o -name '*.h' -o -name '*.m' -o -name '*.mm' -o -name '*.s' -o -name '*.swift' \) -print
      done
      printf '%s\n' "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum"
    } | sed "s#^$REPO_ROOT/##" | LC_ALL=C sort -u | while IFS= read -r f; do
      [ -f "$f" ] || continue
      printf '%s  %s\n' "$(/usr/bin/shasum -a 256 "$f" | cut -d' ' -f1)" "$f"
    done
    printf 'toolchain  %s\n' "$(GOWORK=off go version 2>/dev/null | /usr/bin/shasum -a 256 | cut -d' ' -f1)"
  } | /usr/bin/shasum -a 256 | /usr/bin/awk '{print $1}'
)"
if ! printf '%s' "$SERVER_DOMAIN_SHA" | grep -Eq '^[0-9a-f]{64}$'; then
  echo "error: invalid server domain hash: $SERVER_DOMAIN_SHA" >&2
  exit 1
fi

echo "==> Building Helpers (kong)"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 GOWORK=off go build -trimpath \
  -ldflags "-s -w -X kong/internal/kongd.ServerDomainHash=$SERVER_DOMAIN_SHA" \
  -o "$OUT_ABS/Contents/Helpers/kong" ./cmd/kong
chmod 755 "$OUT_ABS/Contents/Helpers/kong"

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

echo "==> Staging signed Kong Server.app helper"
HELPER_ROOT="$OUT_ABS/Contents/Resources/KongServer"
HELPER_APP="$HELPER_ROOT/Kong Server.app"
HELPER_CONTENTS="$HELPER_APP/Contents"
HELPER_EXE="$HELPER_CONTENTS/MacOS/kong"
HELPER_ICON="$HELPER_CONTENTS/Resources/AppIcon.icns"
HELPER_GHOSTTY="$HELPER_CONTENTS/Resources/libghostty-vt.dylib"
if [ ! -f "$OUT_ABS/Contents/Resources/libghostty-vt.dylib" ]; then
  echo "error: libghostty-vt.dylib missing before staging Kong Server.app" >&2
  exit 1
fi
if [ ! -f "$OUT_ABS/Contents/Resources/AppIcon.icns" ]; then
  echo "error: AppIcon.icns missing before staging Kong Server.app" >&2
  exit 1
fi
rm -rf "$HELPER_ROOT"
mkdir -p "$HELPER_CONTENTS/MacOS" "$HELPER_CONTENTS/Resources"
install -m 755 "$OUT_ABS/Contents/Helpers/kong" "$HELPER_EXE"
install -m 644 "$OUT_ABS/Contents/Resources/libghostty-vt.dylib" "$HELPER_GHOSTTY"
install -m 644 "$OUT_ABS/Contents/Resources/AppIcon.icns" "$HELPER_ICON"
python3 - "$HELPER_CONTENTS/Info.plist" "$CFG_VERSION" <<'PY'
import plistlib
import sys

plist_path, version = sys.argv[1:]
info = {
    "CFBundleExecutable": "kong",
    "CFBundleIdentifier": "app.kong.server",
    "CFBundleName": "Kong Server",
    "CFBundleDisplayName": "Kong Server",
    "CFBundleIconFile": "AppIcon.icns",
    "CFBundlePackageType": "APPL",
    "CFBundleShortVersionString": version,
    "CFBundleVersion": "1",
    "LSUIElement": True,
}
with open(plist_path, "wb") as file:
    plistlib.dump(info, file, fmt=plistlib.FMT_XML, sort_keys=False)
PY
/usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$HELPER_GHOSTTY"
/usr/bin/codesign --force --options runtime --timestamp --identifier app.kong.server --sign "$SIGN_ID" "$HELPER_EXE"
/usr/bin/codesign --force --options runtime --timestamp --identifier app.kong.server --sign "$SIGN_ID" "$HELPER_APP"
/usr/bin/codesign --verify --deep --strict "$HELPER_APP"

STAGE_SRC="$(mktemp -d "${TMPDIR:-/tmp}/kong-pack-src.XXXXXX")"
cleanup() {
  rm -rf "$STAGE_SRC"
}
trap cleanup EXIT

SRC_ARCHIVE_OUT="$(dirname "$OUT_ABS")/kong-${CFG_VERSION}-src.tar.zst"
echo "==> Staging clean vendored source tree and packing external $(basename "$SRC_ARCHIVE_OUT") (strict allowlist)"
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

CORE_TAGS="kong_core"
CLANG_DEFINES=""
if [ "$WITH_E2E" -eq 1 ]; then
  CORE_TAGS="kong_core,e2e"
  CLANG_DEFINES="-DKONG_HOST_TEST_KEY_ENV=1"
fi

MYGO_META_LDFLAGS="$(python3 - "$REPO_ROOT/mygo.json" "$BUNDLE_NAME" "$BUNDLE_ID" <<'PY'
import json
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
if not data.get("NSMicrophoneUsageDescription"):
    data["NSMicrophoneUsageDescription"] = "Kong uses your microphone to record voice messages in coding sessions."
if not data.get("NSCameraUsageDescription"):
    data["NSCameraUsageDescription"] = "Kong uses your camera to scan server pairing QR codes."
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

with open(out_path, "wb") as f:
    plistlib.dump(ent, f, fmt=plistlib.FMT_XML, sort_keys=False)
PY
  ENTITLEMENTS="$RESOLVED_ENTITLEMENTS"
else
  rm -f "$OUT_ABS/Contents/embedded.provisionprofile"
fi
echo "==> Signing bundle inside-out with $SIGN_ID ($ENTITLEMENTS)"
for dylib in "$OUT_ABS"/Contents/Frameworks/*.dylib "$OUT_ABS"/Contents/Resources/*.dylib; do
  [ -e "$dylib" ] || continue
  /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$dylib"
done
for helper in "$OUT_ABS"/Contents/Helpers/*; do
  [ -e "$helper" ] || continue
  /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGN_ID" "$helper"
done
/usr/bin/codesign --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" --sign "$SIGN_ID" "$OUT_ABS/Contents/MacOS/Kong"
/usr/bin/codesign --force --options runtime --timestamp --entitlements "$ENTITLEMENTS" --sign "$SIGN_ID" "$OUT_ABS"

echo "==> Verifying slim bundle layout & code signature"
if [ -e "$OUT_ABS/Contents/Resources/src.tar.zst" ] || [ -e "$OUT_ABS/Contents/Helpers/mygo" ] || [ -e "$OUT_ABS/Contents/Helpers/kong-server" ]; then
  echo "error: slim bundle still contains disallowed source/helper artifacts inside $OUT_ABS" >&2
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
if [ "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - "$HELPER_CONTENTS/Info.plist")" != "app.kong.server" ]; then
  echo "error: nested Kong Server.app has the wrong bundle identifier" >&2
  exit 1
fi
if [ "$(/usr/bin/plutil -extract CFBundleIconFile raw -o - "$HELPER_CONTENTS/Info.plist")" != "AppIcon.icns" ]; then
  echo "error: nested Kong Server.app does not declare AppIcon.icns" >&2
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
/usr/bin/codesign --verify --deep --strict "$OUT_ABS"
CODESIGN_INFO="$(/usr/bin/codesign -dv --verbose=4 "$OUT_ABS" 2>&1)"
if ! printf '%s' "$CODESIGN_INFO" | grep -q "TeamIdentifier=$SIGN_TEAM_ID"; then
  echo "error: expected TeamIdentifier=$SIGN_TEAM_ID in codesign info:" >&2
  printf '%s\n' "$CODESIGN_INFO" >&2
  exit 1
fi
echo "Built & signed slim creation bundle cleanly: $OUT_ABS (src_archive=$SRC_ARCHIVE_OUT, KongSourceSHA256=$SRC_SHA, TeamIdentifier=$SIGN_TEAM_ID, e2e=$WITH_E2E)"
