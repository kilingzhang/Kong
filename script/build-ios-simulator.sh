#!/usr/bin/env bash
set -euo pipefail

# Builds Kong for the iOS simulator. The Live Activity extension for devices
# cannot run there, so build the one for the simulator first, which mygo.json
# names as its simulatorPath. Extra arguments go to mygo build, as -debug.

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

if [[ -z "${DEVELOPER_DIR:-}" ]]; then
  current_dev="$(xcode-select -p 2>/dev/null || true)"
  if [[ "$current_dev" != *Xcode*.app* ]]; then
    if [[ -d "/Applications/Xcode.app/Contents/Developer" ]]; then
      export DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer"
    fi
  fi
fi

"$REPO_ROOT/script/build-ios-live-activity.sh" \
  --sdk iphonesimulator \
  --out "$REPO_ROOT/build/ios-extensions-simulator/KongLiveActivity.appex"

exec go tool mygo build -platform ios/simulator "$@"
