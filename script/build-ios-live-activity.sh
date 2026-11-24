#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

SDK="iphoneos"
CONFIGURATION="Release"
OUT_PATH="$REPO_ROOT/build/ios-extensions/KongLiveActivity.appex"
MARKETING_VERSION=""
BUILD_NUMBER=""

while [[ "$#" -gt 0 ]]; do
  case "$1" in
    --sdk)
      SDK="${2:?--sdk requires iphoneos or iphonesimulator}"
      shift 2
      ;;
    --configuration)
      CONFIGURATION="${2:?--configuration requires Debug or Release}"
      shift 2
      ;;
    --out)
      OUT_PATH="${2:?--out requires a destination .appex path}"
      shift 2
      ;;
    --version)
      MARKETING_VERSION="${2:?--version requires a marketing version}"
      shift 2
      ;;
    --build-number)
      BUILD_NUMBER="${2:?--build-number requires a build number}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: script/build-ios-live-activity.sh [--sdk iphoneos|iphonesimulator] [--configuration Release|Debug] [--out PATH] [--version VER] [--build-number NUM]

Builds ios/KongLiveActivity/KongLiveActivity.xcodeproj into an unsigned .appex
bundle synced to mygo.json's iOS marketing version and build number, ready for
MyGo's ios.extensions embedding and signing pipeline.
EOF
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [[ -z "${DEVELOPER_DIR:-}" ]]; then
  current_dev="$(xcode-select -p 2>/dev/null || true)"
  if [[ "$current_dev" != *Xcode*.app* ]]; then
    if [[ -d "/Applications/Xcode.app/Contents/Developer" ]]; then
      export DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer"
    fi
  fi
fi

if [[ -z "$MARKETING_VERSION" || -z "$BUILD_NUMBER" ]]; then
  read -r cfg_ver cfg_build < <(python3 -c '
import json, re
cfg = json.load(open("mygo.json", encoding="utf-8"))
ios = cfg.get("ios", {})
info = ios.get("infoPlist", {})
ver = info.get("CFBundleShortVersionString") or re.sub(r"-.*$", "", cfg["version"])
build = str(ios.get("buildNumber", "1"))
print(ver, build)
')
  MARKETING_VERSION="${MARKETING_VERSION:-$cfg_ver}"
  BUILD_NUMBER="${BUILD_NUMBER:-$cfg_build}"
fi

PROJ="$REPO_ROOT/ios/KongLiveActivity/KongLiveActivity.xcodeproj"
if [[ ! -d "$PROJ" ]]; then
  echo "error: missing Xcode project at $PROJ" >&2
  exit 1
fi

DERIVED="$(mktemp -d "${TMPDIR:-/tmp}/kong-liveactivity-build.XXXXXX")"
trap 'rm -rf "$DERIVED"' EXIT

DEST="generic/platform=iOS"
if [[ "$SDK" == "iphonesimulator" ]]; then
  DEST="generic/platform=iOS Simulator"
fi

echo "==> Building KongLiveActivity.appex (${SDK}, ${CONFIGURATION}, ${MARKETING_VERSION} / ${BUILD_NUMBER})"
xcodebuild \
  -project "$PROJ" \
  -scheme KongLiveActivity \
  -configuration "$CONFIGURATION" \
  -sdk "$SDK" \
  -destination "$DEST" \
  -derivedDataPath "$DERIVED" \
  MARKETING_VERSION="$MARKETING_VERSION" \
  CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
  CODE_SIGNING_ALLOWED=NO \
  CODE_SIGNING_REQUIRED=NO \
  CODE_SIGN_IDENTITY="" \
  PROVISIONING_PROFILE_SPECIFIER="" \
  ONLY_ACTIVE_ARCH=NO \
  build >/dev/null

BUILT_APPEX="$DERIVED/Build/Products/${CONFIGURATION}-${SDK}/KongLiveActivity.appex"
if [[ ! -d "$BUILT_APPEX" ]]; then
  echo "error: expected built extension at $BUILT_APPEX" >&2
  exit 1
fi

mkdir -p "$(dirname "$OUT_PATH")"
rm -rf "$OUT_PATH"
ditto "$BUILT_APPEX" "$OUT_PATH"

got_id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$OUT_PATH/Info.plist")"
got_ver="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$OUT_PATH/Info.plist")"
got_build="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$OUT_PATH/Info.plist")"
if [[ "$got_id" != "app.kong.liveactivity" || "$got_ver" != "$MARKETING_VERSION" || "$got_build" != "$BUILD_NUMBER" ]]; then
  echo "error: built extension Info.plist mismatch: id=$got_id ver=$got_ver build=$got_build" >&2
  exit 1
fi

echo "==> Built $OUT_PATH ($got_id $got_ver / $got_build)"
