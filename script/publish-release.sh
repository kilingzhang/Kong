#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

SIGN_ID="${KONG_SIGN_IDENTITY:-}"
DEFAULT_KEY_FILE="${MYGO_UPDATER_PRIVATE_KEY_FILE:-$HOME/Library/Application Support/mygo/update-keys/mygo-update.key}"
DO_UPLOAD=0
BETA=0
SKIP_DMG=0
EXTRA_ARGS=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --upload)
      DO_UPLOAD=1
      shift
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
Usage: script/publish-release.sh [--upload] [--beta] [--sign "Developer ID ..."] [-- extra mygo build flags]

Builds signed Kong release artifacts using the slim Creation Mode split bundle layout
(update-darwin-arm64.json, kong-<ver>-darwin-arm64.tar.gz, .dmg, kong-<ver>-src.tar.zst, SHA256SUMS)
signed by MYGO_UPDATER_PRIVATE_KEY or the default mygo-update.key file.
Pass --upload to create/update a draft GitHub release on <owner>/kong-releases.
Pass --beta to publish a prerelease. The version in mygo.json must carry a
prerelease suffix such as 0.2.8-beta.1, and the draft must be published with
--prerelease so stable clients skip it.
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

if [ -z "$SIGN_ID" ] || [ "$SIGN_ID" = "-" ]; then
  echo "error: formal Developer ID signing identity is required; set KONG_SIGN_IDENTITY or pass --sign" >&2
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

echo "==> Generating initial update metadata via mygo build"
BUILD_ARGS=(-skip-dmg -sign "$SIGN_ID")
if [ "${#EXTRA_ARGS[@]}" -gt 0 ]; then
  BUILD_ARGS+=("${EXTRA_ARGS[@]}")
fi
go tool mygo build "${BUILD_ARGS[@]}"

OUT_DIR="$REPO_ROOT/build/darwin-arm64"
TAR_NAME="kong-${CFG_VERSION}-darwin-arm64.tar.gz"
DMG_NAME="Kong-${CFG_VERSION}-darwin-arm64.dmg"
SRC_ARC_NAME="kong-${CFG_VERSION}-src.tar.zst"
MANIFEST_PATH="$OUT_DIR/update-darwin-arm64.json"
SUMS_PATH="$REPO_ROOT/build/SHA256SUMS"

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
trap 'rm -f "$SIGN_HELPER"' EXIT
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

UPLOAD_ASSETS=("$OUT_DIR/$TAR_NAME" "$OUT_DIR/$SRC_ARC_NAME")
SUM_FILES=("$TAR_NAME" "$SRC_ARC_NAME")
if [ "$SKIP_DMG" -eq 0 ]; then
  echo "==> Creating and signing $DMG_NAME"
  DMG_STAGE="$(mktemp -d /tmp/kong-dmg-stage.XXXXXX)"
  cp -R "$OUT_DIR/Kong.app" "$DMG_STAGE/Kong.app"
  ln -s /Applications "$DMG_STAGE/Applications"
  hdiutil create -volname Kong -srcfolder "$DMG_STAGE" -ov -format UDZO "$OUT_DIR/$DMG_NAME"
  rm -rf "$DMG_STAGE"
  /usr/bin/codesign --force --timestamp --sign "$SIGN_ID" "$OUT_DIR/$DMG_NAME"
  UPLOAD_ASSETS+=("$OUT_DIR/$DMG_NAME")
  SUM_FILES+=("$DMG_NAME")
fi

echo "==> Building multi-arch standalone server tarballs"
chmod +x "$SCRIPT_DIR/build-server-tarballs.sh"
"$SCRIPT_DIR/build-server-tarballs.sh" --out-dir "$OUT_DIR" --sign "$SIGN_ID"
for srv_target in linux-amd64 linux-arm64 darwin-arm64 darwin-amd64; do
  srv_tar="kong-server-${CFG_VERSION}-${srv_target}.tar.gz"
  UPLOAD_ASSETS+=("$OUT_DIR/$srv_tar")
  SUM_FILES+=("$srv_tar")
done

echo "==> Regenerating $SUMS_PATH"
(cd "$OUT_DIR" && shasum -a 256 "${SUM_FILES[@]}" >"$SUMS_PATH")
UPLOAD_ASSETS+=("$SUMS_PATH")

if [ "$DO_UPLOAD" -eq 1 ]; then
  REPO="${KONG_RELEASES_REPO:-$(python3 -c 'import json; print(json.load(open("mygo.json"))["updates"]["github"])')}"
  case "$REPO" in
    example/*)
      echo "error: set KONG_RELEASES_REPO=owner/repo or update mygo.json updates.github before --upload" >&2
      exit 1
      ;;
  esac
  TAG="v${CFG_VERSION}"
  echo "==> Uploading draft release $TAG to $REPO"
  if gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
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
  if [ "$BETA" -eq 1 ]; then
    echo "==> Draft $TAG is a prerelease. Publish it after adding notes with:"
    echo "    gh release edit $TAG --repo $REPO --prerelease --draft=false --notes-file <notes>"
  else
    echo "==> Draft $TAG. Publish it after adding notes with:"
    echo "    gh release edit $TAG --repo $REPO --draft=false --notes-file <notes>"
  fi
fi

echo "==> Done: release artifacts ready for Kong $CFG_VERSION in $OUT_DIR"
