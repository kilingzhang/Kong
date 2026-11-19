#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

OUT_DIR="$REPO_ROOT/build/darwin-arm64"
SIGN_ID=""
APP_ICON="$REPO_ROOT/build/darwin-arm64/Kong.app/Contents/Resources/AppIcon.icns"
TARGETS="linux-amd64 linux-arm64 darwin-arm64 darwin-amd64"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out-dir)
      OUT_DIR="${2:?--out-dir requires a directory}"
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
    -h|--help)
      cat <<'EOF'
Usage: script/build-server-tarballs.sh [--out-dir DIR] [--sign "Developer ID ..."] [--app-icon PATH] [--targets "linux-amd64 linux-arm64 darwin-arm64 darwin-amd64"]

Builds standalone headless Kong server archives:
  kong-server-<version>-<os>-<arch>.tar.gz (bin/kong + lib/libghostty-vt.<ext>; macOS also gets lib/AppIcon.icns)
EOF
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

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
    local tmp_dl="$CACHE_ROOT/$sha/.dl.$$"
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

for target in ${TARGETS//,/ }; do
  goos="${target%-*}"
  goarch="${target#*-}"
  archive_name="kong-server-${CFG_VERSION}-${goos}-${goarch}.tar.gz"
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

  rm -f "$OUT_DIR/$archive_name"
  COPYFILE_DISABLE=1 tar -C "$stage_dir" -czf "$OUT_DIR/$archive_name" bin lib
  rm -rf "$stage_dir"
done
