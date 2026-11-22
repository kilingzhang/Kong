#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"
START_SECONDS=$SECONDS

SIGN_ID="${KONG_SIGN_IDENTITY:-}"
DEFAULT_KEY_FILE="${MYGO_UPDATER_PRIVATE_KEY_FILE:-$HOME/Library/Application Support/mygo/update-keys/mygo-update.key}"
DO_UPLOAD=0
DO_PUBLISH=0
RESUME_IOS=""
NOTES_FILE=""
BETA=0
SKIP_DMG=0
EXTRA_ARGS=()
IOS_PID=""
SIGN_HELPER=""

cleanup() {
  if [ -n "$SIGN_HELPER" ]; then
    rm -f "$SIGN_HELPER"
  fi
  if [ -n "$IOS_PID" ]; then
    echo "==> Waiting for the background iOS TestFlight upload before exiting" >&2
    wait "$IOS_PID" || true
    IOS_PID=""
  fi
}
trap cleanup EXIT

while [ "$#" -gt 0 ]; do
  case "$1" in
    --upload)
      DO_UPLOAD=1
      shift
      ;;
    --publish)
      DO_UPLOAD=1
      DO_PUBLISH=1
      shift
      ;;
    --resume-ios)
      RESUME_IOS=1
      shift
      ;;
    --notes-file)
      NOTES_FILE="${2:?--notes-file requires a path}"
      shift 2
      ;;
    --beta)
      BETA=1
      shift
      ;;
    --sign)
      SIGN_ID="${2:?--sign requires a signing identity}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: script/publish-release.sh --publish [--beta] [--notes-file FILE] [--sign "Developer ID ..."]
       script/publish-release.sh --publish [--beta] --resume-ios [--notes-file FILE]
       script/publish-release.sh [--upload] [--beta] [--sign "Developer ID ..."] [-- extra mygo build flags]

--publish runs the full test suite, builds macOS and iOS, and starts the
verified iOS TestFlight upload while macOS packages. Both platforms must
verify before the macOS GitHub Release is published.
If the macOS build fails after the IPA is ready, the internal TestFlight
build may already exist; fix the macOS build, run --upload to finish the
draft, then rerun with --resume-ios.
--beta requires a prerelease version such as 0.2.9-beta.1.
--resume-ios continues an interrupted --publish using the same macOS draft
and the already uploaded iOS build for the configured version and build number.
--notes-file supplies GitHub release notes. Otherwise the draft notes are used.
--upload is the macOS-only maintenance entry point for uploading assets.
Without --publish or --upload, the script only builds signed macOS artifacts.
EOF
      exit 0
      ;;
    --)
      shift
      for arg in "$@"; do
        if [ "$arg" = "-skip-dmg" ] || [ "$arg" = "--skip-dmg" ]; then
          SKIP_DMG=1
        else
          EXTRA_ARGS+=("$arg")
        fi
      done
      break
      ;;
    -skip-dmg|--skip-dmg)
      SKIP_DMG=1
      shift
      ;;
    *)
      EXTRA_ARGS+=("$1")
      shift
      ;;
  esac
done

if [ "$DO_PUBLISH" -eq 0 ] && { [ -n "$RESUME_IOS" ] || [ -n "$NOTES_FILE" ]; }; then
  echo "error: --resume-ios and --notes-file require --publish" >&2
  exit 1
fi
if [ -n "$NOTES_FILE" ] && { [ ! -f "$NOTES_FILE" ] || [ ! -r "$NOTES_FILE" ]; }; then
  echo "error: cannot read release notes at $NOTES_FILE" >&2
  exit 1
fi

CFG_VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
D_VERSION="$(grep -rhE '^[[:space:]]*Version[[:space:]]+=[[:space:]]+"' internal/kongd/*.go | head -n 1 | sed -E 's/.*"([^"]+)".*/\1/')"
if [ -z "$CFG_VERSION" ] || [ "$CFG_VERSION" != "$D_VERSION" ]; then
  echo "error: version mismatch: mygo.json=$CFG_VERSION internal/kongd=$D_VERSION" >&2
  exit 1
fi

# Beta drafts must carry a prerelease version and be marked as prereleases so
# stable clients (which skip prereleases) never receive them by accident.
case "$CFG_VERSION" in
  *-*)
    if [ "$BETA" -ne 1 ]; then
      echo "error: $CFG_VERSION is a prerelease; pass --beta to publish it" >&2
      exit 1
    fi
    ;;
  *)
    if [ "$BETA" -eq 1 ]; then
      echo "error: --beta needs a prerelease version in mygo.json, such as 0.2.8-beta.1 (got $CFG_VERSION)" >&2
      exit 1
    fi
    ;;
esac

OUT_DIR="$REPO_ROOT/build/darwin-arm64"
TAR_NAME="kong-${CFG_VERSION}-darwin-arm64.tar.gz"
DMG_NAME="Kong-${CFG_VERSION}-darwin-arm64.dmg"
SRC_ARC_NAME="kong-${CFG_VERSION}-src.tar.zst"
MANIFEST_PATH="$OUT_DIR/update-darwin-arm64.json"
SUMS_PATH="$REPO_ROOT/build/SHA256SUMS"

SUM_FILES=("$TAR_NAME" "$SRC_ARC_NAME")
if [ "$SKIP_DMG" -eq 0 ]; then
  SUM_FILES+=("$DMG_NAME")
fi
for srv_target in linux-amd64 linux-arm64 darwin-arm64 darwin-amd64; do
  SUM_FILES+=("kong-server-${CFG_VERSION}-${srv_target}.tar.gz")
done
UPLOAD_ASSETS=()
for asset in "${SUM_FILES[@]}"; do
  UPLOAD_ASSETS+=("$OUT_DIR/$asset")
done
UPLOAD_ASSETS+=("$SUMS_PATH")

github_draft_state() {
  local result
  if result=$(gh release view "$TAG" --repo "$REPO" --json isDraft --jq .isDraft 2>&1); then
    if [ "$result" = true ]; then
      echo draft
      return
    fi
    echo "error: $TAG is already public on $REPO. Use a new version for the next paired release." >&2
    return 1
  fi
  if [ "$result" = "release not found" ]; then
    echo missing
    return
  fi
  printf 'error: could not check GitHub release %s: %s\n' "$TAG" "$result" >&2
  return 1
}

verify_macos_draft() {
  local assets path name
  assets=$(gh release view "$TAG" --repo "$REPO" --json isDraft,isPrerelease,assets --jq \
    "select(.isDraft and .isPrerelease == $PRERELEASE) | .assets[] | select(.state == \"uploaded\" and .size > 0) | .name")
  for path in "${UPLOAD_ASSETS[@]}" "$MANIFEST_PATH"; do
    name=${path##*/}
    case $'\n'"$assets"$'\n' in
      *$'\n'"$name"$'\n'*) ;;
      *) echo "error: $TAG requires a macOS draft on the requested channel with uploaded asset $name" >&2; return 1 ;;
    esac
  done
}

wait_for_ios_upload() {
  local pid="$IOS_PID"
  IOS_PID=""
  if ! wait "$pid"; then
    echo "error: the background iOS TestFlight upload failed. The macOS release remains a draft." >&2
    echo "If App Store Connect accepted the build, repeat with --resume-ios and the same version and build number." >&2
    return 1
  fi
  python3 "$SCRIPT_DIR/publish-ios-testflight.py" finish
}

publish_pair() {
  local url
  local edit_args=(--draft=false "--prerelease=$PRERELEASE")
  if ! verify_macos_draft; then
    return 1
  fi

  if [ -n "$IOS_PID" ]; then
    if ! wait_for_ios_upload; then
      echo "error: TestFlight verification failed. The macOS release remains a draft." >&2
      echo "If the configured iOS build reached App Store Connect, repeat with --resume-ios and the same version and build number." >&2
      return 1
    fi
  elif ! python3 "$SCRIPT_DIR/publish-ios-testflight.py" publish ${RESUME_IOS:+--resume}; then
    echo "error: TestFlight verification failed. The macOS release remains a draft." >&2
    echo "If the configured iOS build reached App Store Connect, repeat with --resume-ios and the same version and build number." >&2
    return 1
  fi

  if [ -n "$NOTES_FILE" ]; then
    edit_args+=(--notes-file "$NOTES_FILE")
  fi
  echo "==> Publishing macOS release $TAG"
  if ! gh release edit "$TAG" --repo "$REPO" "${edit_args[@]}"; then
    echo "error: iOS TestFlight is ready. If $TAG is still a GitHub draft, retry with --resume-ios." >&2
    return 1
  fi
  url=$(gh release view "$TAG" --repo "$REPO" --json isDraft,isPrerelease,url --jq \
    "select(.isDraft == false and .isPrerelease == $PRERELEASE) | .url")
  if [ -z "$url" ]; then
    echo "error: could not verify that $TAG is public on the requested channel" >&2
    return 1
  fi
  echo "==> macOS and iOS TestFlight release verified: $url ($((SECONDS - START_SECONDS))s)"
}

if [ "$DO_UPLOAD" -eq 1 ]; then
  REPO="${KONG_RELEASES_REPO:-$(python3 -c 'import json; print(json.load(open("mygo.json"))["updates"]["github"])')}"
  case "$REPO" in
    example/*)
      echo "error: set KONG_RELEASES_REPO=owner/repo or update mygo.json updates.github before uploading" >&2
      exit 1
      ;;
  esac
  TAG="v${CFG_VERSION}"
  PRERELEASE=false
  if [ "$BETA" -eq 1 ]; then
    PRERELEASE=true
  fi
fi

if [ "$DO_PUBLISH" -eq 1 ]; then
  draft_state=$(github_draft_state)
  command -v asc >/dev/null || { echo "error: the asc CLI is required for TestFlight distribution" >&2; exit 1; }
  if [ -n "$RESUME_IOS" ]; then
    if [ "$draft_state" != draft ]; then
      echo "error: --resume-ios requires an existing macOS draft for $TAG" >&2
      exit 1
    fi
    publish_pair
    exit 0
  fi
fi

if [ -z "$SIGN_ID" ] || [ "$SIGN_ID" = "-" ]; then
  echo "error: formal Developer ID signing identity is required; set KONG_SIGN_IDENTITY or pass --sign" >&2
  exit 1
fi

if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  if [ ! -f "$DEFAULT_KEY_FILE" ]; then
    echo "error: MYGO_UPDATER_PRIVATE_KEY is unset and key file was not found at $DEFAULT_KEY_FILE" >&2
    exit 1
  fi
  export MYGO_UPDATER_PRIVATE_KEY
  MYGO_UPDATER_PRIVATE_KEY="$(cat "$DEFAULT_KEY_FILE")"
fi

echo "==> Running i18n, generate, and vet checks for Kong $CFG_VERSION"
go tool mygo i18n check .
go tool mygo generate .
go tool mygo vet .

if [ "$DO_PUBLISH" -eq 1 ]; then
  echo "==> Running full Kong test suite"
  env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR -u KONG_PREFERENCES_PATH \
    CI=true KONG_LIVE_PREVIEW=0 "$SCRIPT_DIR/test.sh"
  python3 "$SCRIPT_DIR/publish-ios-testflight.py" prepare
  # TestFlight processing is the longest network wait; start it before the
  # macOS build so Apple can process the verified IPA in parallel.
  echo "==> Starting the verified iOS TestFlight upload in parallel with the macOS build"
  python3 "$SCRIPT_DIR/publish-ios-testflight.py" upload </dev/null &
  IOS_PID=$!
fi

echo "==> Generating initial update metadata via mygo build"
BUILD_ARGS=(-skip-dmg -sign "$SIGN_ID")
if [ "${#EXTRA_ARGS[@]}" -gt 0 ]; then
  BUILD_ARGS+=("${EXTRA_ARGS[@]}")
fi
go tool mygo build "${BUILD_ARGS[@]}"

echo "==> Replacing Kong.app with slim Creation Mode split bundle"
"$SCRIPT_DIR/build-creation-bundle.sh" --release --no-local-cache --sign "$SIGN_ID" --out "$OUT_DIR/Kong.app"
if [ ! -f "$OUT_DIR/$SRC_ARC_NAME" ]; then
  echo "error: expected external source archive at $OUT_DIR/$SRC_ARC_NAME" >&2
  exit 1
fi

rm -f "$OUT_DIR"/*.delta "$OUT_DIR/$TAR_NAME" "$OUT_DIR/$DMG_NAME"
echo "==> Packaging $TAR_NAME"
COPYFILE_DISABLE=1 tar -C "$OUT_DIR" -czf "$OUT_DIR/$TAR_NAME" Kong.app

echo "==> Resigning $MANIFEST_PATH for split bundle tarball"
SIGN_HELPER="$(mktemp /tmp/kong-sign-manifest.XXXXXX.go)"
cat <<'GO' >"$SIGN_HELPER"
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	tarPath, manifestPath := os.Args[1], os.Args[2]
	privRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY")))
	if err != nil || len(privRaw) != ed25519.PrivateKeySize {
		fmt.Fprintf(os.Stderr, "invalid MYGO_UPDATER_PRIVATE_KEY\n")
		os.Exit(1)
	}
	f, err := os.Open(tarPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open tarball: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash tarball: %v\n", err)
		os.Exit(1)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(privRaw), h.Sum(nil))
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read manifest: %v\n", err)
		os.Exit(1)
	}
	var m map[string]any
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		fmt.Fprintf(os.Stderr, "parse manifest: %v\n", err)
		os.Exit(1)
	}
	m["size"] = size
	m["signature"] = base64.StdEncoding.EncodeToString(sig)
	delete(m, "deltas")
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode manifest: %v\n", err)
		os.Exit(1)
	}
	out = append(out, '\n')
	if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write manifest: %v\n", err)
		os.Exit(1)
	}
}
GO
go run "$SIGN_HELPER" "$OUT_DIR/$TAR_NAME" "$MANIFEST_PATH"

if [ "$SKIP_DMG" -eq 0 ]; then
  echo "==> Creating and signing $DMG_NAME"
  DMG_STAGE="$(mktemp -d /tmp/kong-dmg-stage.XXXXXX)"
  cp -R "$OUT_DIR/Kong.app" "$DMG_STAGE/Kong.app"
  ln -s /Applications "$DMG_STAGE/Applications"
  hdiutil create -volname Kong -srcfolder "$DMG_STAGE" -ov -format UDZO "$OUT_DIR/$DMG_NAME"
  rm -rf "$DMG_STAGE"
  /usr/bin/codesign --force --timestamp --sign "$SIGN_ID" "$OUT_DIR/$DMG_NAME"
fi

echo "==> Building multi-arch standalone server tarballs"
chmod +x "$SCRIPT_DIR/build-server-tarballs.sh"
"$SCRIPT_DIR/build-server-tarballs.sh" --out-dir "$OUT_DIR" --sign "$SIGN_ID"

echo "==> Regenerating $SUMS_PATH"
(cd "$OUT_DIR" && shasum -a 256 "${SUM_FILES[@]}" >"$SUMS_PATH")
if [ "$DO_UPLOAD" -eq 1 ]; then
  if [ "$DO_PUBLISH" -eq 1 ]; then
    draft_state=$(github_draft_state)
  elif gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
    draft_state=draft
  else
    draft_state=missing
  fi

  echo "==> Uploading macOS assets for $TAG to $REPO"
  if [ "$draft_state" = draft ]; then
    gh release upload "$TAG" --repo "$REPO" --clobber "${UPLOAD_ASSETS[@]}"
    gh release upload "$TAG" --repo "$REPO" --clobber "$MANIFEST_PATH"
    if [ "$BETA" -eq 1 ]; then
      gh release edit "$TAG" --repo "$REPO" --prerelease >/dev/null
    fi
  else
    if [ "$BETA" -eq 1 ]; then
      gh release create "$TAG" --repo "$REPO" --draft --prerelease --title "Kong ${CFG_VERSION}" --generate-notes "${UPLOAD_ASSETS[@]}" "$MANIFEST_PATH"
    else
      gh release create "$TAG" --repo "$REPO" --draft --title "Kong ${CFG_VERSION}" --generate-notes "${UPLOAD_ASSETS[@]}" "$MANIFEST_PATH"
    fi
  fi
  if [ "$DO_PUBLISH" -eq 1 ]; then
    publish_pair
    exit 0
  elif [ "$BETA" -eq 1 ]; then
    echo "==> Draft $TAG is a prerelease. Publish it after adding notes with:"
    echo "    gh release edit $TAG --repo $REPO --prerelease --draft=false --notes-file <notes>"
  else
    echo "==> Draft $TAG. Publish it after adding notes with:"
    echo "    gh release edit $TAG --repo $REPO --draft=false --notes-file <notes>"
  fi
fi

echo "==> Done: release artifacts ready for Kong $CFG_VERSION in $OUT_DIR ($((SECONDS - START_SECONDS))s)"
