#!/usr/bin/env bash
# Builds a Rust native module of this repository for Windows and copies the
# DLL to where a build ships it from.
#
# Usage: script/windows-native-lib.sh <goarch> <module dir> <DLL name> <destination>
#
# The DLL comes from the sources in the tree on every call, which cargo keeps
# quick. A DLL that an earlier build left in the output directory or under
# .mygo/native is never taken as it is: nothing then says which sources built
# it, and 0.2.65-beta.2 shipped a Winhost.dll from before three methods the
# server calls were added. The build stops when the DLL lacks a function its
# generated implementation declares, which is what such a DLL does.
set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: $0 <goarch> <module dir> <DLL name> <destination>" >&2
  exit 2
fi
goarch="$1"
module_dir="$2"
dll_name="$3"
destination="$4"
case "$destination" in
  /*) ;;
  *) destination="$PWD/$destination" ;;
esac

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

dll=".mygo/native/windows-${goarch}/${dll_name}"
generated="$module_dir/rust/src/mygo.rs"
if [ ! -f "$generated" ]; then
  echo "error: $generated is missing, so $dll_name cannot be checked against it" >&2
  exit 1
fi

# mygo also records what it built in the module's mygo-plugin.json, as files
# to publish. This build publishes nothing, so the manifest goes back to what
# it was, which is what the package really publishes.
manifest="$module_dir/mygo-plugin.json"
manifest_before="$(mktemp "${TMPDIR:-/tmp}/kong-native-manifest.XXXXXX")"
if [ -f "$manifest" ]; then
  cp "$manifest" "$manifest_before"
else
  : >"$manifest_before"
fi
restore_manifest() {
  if [ -s "$manifest_before" ]; then
    cp "$manifest_before" "$manifest"
  elif [ -f "$manifest" ]; then
    rm "$manifest"
  fi
  rm "$manifest_before"
}
trap restore_manifest EXIT

# -force builds also when mygo-plugin.json already names a file for these
# sources, so that the DLL is always the one cargo built now.
GOWORK=off go tool mygo native build -force -target "windows-${goarch}" -lang rust "$module_dir"
if [ ! -f "$dll" ]; then
  echo "error: $dll_name was not built for windows-${goarch}" >&2
  exit 1
fi
python3 "$SCRIPT_DIR/native-exports.py" "$dll" "$generated"

mkdir -p "$(dirname "$destination")"
cp "$dll" "$destination"
