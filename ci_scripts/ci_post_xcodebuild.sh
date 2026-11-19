#!/bin/bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=lib.sh
source "$SCRIPT_DIR/lib.sh"

if [[ -n "${CI_ARCHIVE_PATH:-}" && -d "${CI_ARCHIVE_PATH}" ]]; then
	app=""
	for candidate in "${CI_ARCHIVE_PATH}/Products/Applications"/*.app; do
		if [[ -d "$candidate" ]]; then
			app="$candidate"
			break
		fi
	done
	if [[ -n "$app" ]]; then
		ci_log "Archived $(basename "$app")"
		/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Info.plist" 2>/dev/null || true
		/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$app/Info.plist" 2>/dev/null || true
		/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$app/Info.plist" 2>/dev/null || true
	fi
fi
