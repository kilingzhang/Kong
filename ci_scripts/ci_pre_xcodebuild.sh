#!/bin/bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=lib.sh
source "$SCRIPT_DIR/lib.sh"

root="$(ci_repo_root)"
cd "$root"

ci_ensure_go
ci_print_build_identity

version="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
short_version="${version%%-*}"
plist_version="$(python3 -c 'import json; c=json.load(open("mygo.json")); print(c["ios"]["infoPlist"]["CFBundleShortVersionString"])')"
code_version="$(sed -nE 's/^[[:space:]]*Version[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' internal/kongproto/constants.go | head -n 1 || true)"

[[ "$short_version" == "$plist_version" ]] || ci_die "mygo.json version ${version} implies short version ${short_version}, which does not match CFBundleShortVersionString ${plist_version}"
[[ "$version" == "$code_version" ]] || ci_die "mygo.json version ${version} does not match internal/kongproto ${code_version}"

ci_log "Kong ${version}: mygo.json, Info.plist, and internal/kongproto agree"
