#!/usr/bin/env bash
# Prints the SHA-256 that identifies the server source domain: the inputs of
# everything ./cmd/kong links, the module files, the native sources the server
# closes over, and the Go toolchain identity. The app embeds the value and the
# server reports it at runtime, so an update that only touched UI code keeps
# the running server instead of restarting it. GOOS and GOARCH select the
# server target when set; the host platform is used otherwise.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

{
  {
    GOWORK=off go list -deps -f '{{.Dir}}' ./cmd/kong | grep -F "$REPO_ROOT/" | sort -u | while IFS= read -r dir; do
      find "$dir" -maxdepth 1 -type f \( -name '*.go' -o -name '*.c' -o -name '*.h' -o -name '*.m' -o -name '*.mm' -o -name '*.s' -o -name '*.swift' \) -print
    done
    printf '%s\n' "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum"
    # Native remote-desktop host, Apple CloudKit, Iroh P2P, and screen memory sources participate in the server binary:
    # a change here must restart the server.
    for pkg in internal/remotehost internal/remotehostsvc internal/irohp2p internal/applecloud internal/screenwatch; do
      [ -d "$REPO_ROOT/$pkg" ] || continue
      find "$REPO_ROOT/$pkg" -type f \( -name '*.go' -o -name '*.swift' -o -name 'Package.swift' -o -name '*.rs' -o -name 'Cargo.toml' -o -name 'Cargo.lock' \) \
        -not -path '*/.build/*' -not -path '*/target/*' -print
    done
    # The file system extension of Kong.app answers the mounts a running server
    # holds. macOS ends it when the app is replaced, and the server then mounts
    # again through the new one, so the two must come from the same source: a
    # change to the extension restarts the server on a Mac.
    if [ "${GOOS:-$(GOWORK=off go env GOOS)}" = "darwin" ] && [ -d "$REPO_ROOT/darwin/KongFSKitExtension" ]; then
      find "$REPO_ROOT/darwin/KongFSKitExtension" -type f \( -name '*.swift' -o -name 'Info.plist' -o -name '*.entitlements' \) \
        -not -path '*/.build/*' -print
    fi
  } | sed "s#^$REPO_ROOT/##" | LC_ALL=C sort -u | while IFS= read -r f; do
    [ -f "$f" ] || continue
    printf '%s  %s\n' "$(/usr/bin/shasum -a 256 "$f" | cut -d' ' -f1)" "$f"
  done
  printf 'toolchain  %s\n' "$(GOWORK=off go version 2>/dev/null | /usr/bin/shasum -a 256 | cut -d' ' -f1)"
} | /usr/bin/shasum -a 256 | /usr/bin/awk '{print $1}'
