#!/bin/sh
# Type-check Kong for every configuration it ships or tests.
#
# CI only runs tests on macOS with default tags, so a file that lacks a build tag, or a
# test that names a platform-only symbol, breaks Windows, Linux, iOS, or a tagged build
# without anyone noticing. `go vet` compiles tests too, which makes it the cheapest proof
# that every package still builds everywhere.
#
# iOS needs the iPhoneOS SDK for cgo; that step is skipped when Xcode has no such SDK.
set -eu
cd "$(dirname "$0")/.."
unset KONG_SERVER_SOCK KONG_SERVER KONG_STATE_DIR || true

build_p="${KONG_TEST_BUILD_P:-2}"

step() {
  printf '==> %s\n' "$*"
}

step "darwin (default tags)"
go vet -p "$build_p" ./...

step "darwin -tags kong_no_tailscale (root UI test binary)"
go vet -p "$build_p" -tags kong_no_tailscale ./...

step "darwin -tags kong_core,e2e (libKongCore)"
go vet -p "$build_p" -tags kong_core,e2e ./...

step "windows/amd64"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet -p "$build_p" ./...

step "linux/amd64"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet -p "$build_p" ./...

ios_sdk="$(xcrun --sdk iphoneos --show-sdk-path 2>/dev/null || true)"
if [ -z "$ios_sdk" ]; then
  step "ios/arm64 skipped: no iPhoneOS SDK"
  exit 0
fi

ios_flags="-isysroot $ios_sdk -miphoneos-version-min=17.0 -arch arm64"
ios_env() {
  CGO_ENABLED=1 GOOS=ios GOARCH=arm64 CC="$(xcrun --sdk iphoneos --find clang)" \
    CGO_CFLAGS="$ios_flags" CGO_LDFLAGS="$ios_flags" "$@"
}

# Tests never run on iOS, so only product files must build there. Every library package
# must either build completely or be excluded completely: a package with a single
# untagged desktop-only file breaks the moment anything on iOS imports it.
step "ios/arm64 (every library package that has iOS files)"
# -e: a program for the desktop, such as tear/bridge, may import a package that
# iOS leaves out. The build below still fails for a library that does.
ios_pkgs="$(ios_env go list -e -f '{{if and (ne .Name "main") (gt (len .GoFiles) 0)}}{{.ImportPath}}{{end}}' ./...)"
# shellcheck disable=SC2086 # package list is intentionally word-split
ios_env go build -p "$build_p" $ios_pkgs

step "ios/arm64 (app library)"
ios_out="$(mktemp -d "${TMPDIR:-/tmp}/kong-ios-matrix.XXXXXX")"
trap 'rm -rf "$ios_out"' EXIT INT HUP TERM
ios_env go build -p "$build_p" -buildmode=c-archive -o "$ios_out/kong.a" .
