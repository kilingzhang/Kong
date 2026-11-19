#!/bin/bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=lib.sh
source "$SCRIPT_DIR/lib.sh"

ci_log "Preparing Kong for Xcode Cloud"
ci_ensure_go
ci_print_build_identity

root="$(ci_repo_root)"
[[ -f "$root/Kong.xcodeproj/project.pbxproj" ]] || ci_die "Kong.xcodeproj is missing"
[[ -x "$root/ci_scripts/build_ios_app.sh" ]] || ci_die "ci_scripts/build_ios_app.sh is not executable"
