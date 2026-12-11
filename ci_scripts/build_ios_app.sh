#!/bin/bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=lib.sh
source "$SCRIPT_DIR/lib.sh"

root="$(ci_repo_root)"
cd "$root"

ci_ensure_go

version="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
short_version_cfg="$(python3 -c 'import json, re; c=json.load(open("mygo.json")); print(c.get("ios",{}).get("infoPlist",{}).get("CFBundleShortVersionString") or re.sub(r"-.*$", "", c["version"]))')"
team="${DEVELOPMENT_TEAM:-}"
[[ -n "$team" ]] || ci_die "DEVELOPMENT_TEAM is not set"
[[ "$team" != *'$('* ]] || ci_die "DEVELOPMENT_TEAM did not resolve: ${team}"

if [[ -n "${KONG_IOS_BUILD_NUMBER:-}" ]]; then
	build_number="$KONG_IOS_BUILD_NUMBER"
elif [[ -n "${CI_BUILD_NUMBER:-}" ]]; then
	build_number="$((1000 + CI_BUILD_NUMBER))"
else
	build_number="$(python3 -c 'import json; print(json.load(open("mygo.json"))["ios"]["buildNumber"])')"
fi

[[ "$build_number" =~ ^[0-9]+$ ]] || ci_die "invalid iOS build number: ${build_number}"

backup="$(mktemp)"
cp mygo.json "$backup"
restore_config() {
	cp "$backup" mygo.json
	rm -f "$backup"
}
trap restore_config EXIT

python3 - "$team" "$build_number" <<'PY'
import json
import sys

team, build_number = sys.argv[1], sys.argv[2]
path = "mygo.json"
with open(path, encoding="utf-8") as f:
    config = json.load(f)
config.setdefault("ios", {})["team"] = team
# The profile name is machine-specific. An unsigned build does not need it,
# and Xcode's outer archive applies the distribution signing assets.
config["ios"]["provisioningProfile"] = ""
config["ios"]["buildNumber"] = build_number
for ext in config["ios"].get("extensions") or []:
    if isinstance(ext, dict):
        ext["provisioningProfile"] = ""
with open(path, "w", encoding="utf-8") as f:
    json.dump(config, f, indent=2, ensure_ascii=False)
    f.write("\n")
PY

"$root/script/build-ios-live-activity.sh" \
	--sdk iphoneos \
	--version "$short_version_cfg" \
	--build-number "$build_number" \
	--out "$root/build/ios-extensions/KongLiveActivity.appex"

out="${DERIVED_FILE_DIR:-$root/build/xcode-cloud}/mygo-ios"
rm -rf "$out"
mkdir -p "$out"

ci_log "Building Kong ${version} (${build_number}) for team ${team}"
go tool mygo build -platform ios -ios-unsigned -o "$out"

ipa=""
for candidate in "$out"/ios-arm64/*.ipa; do
	if [[ -f "$candidate" ]]; then
		ipa="$candidate"
		break
	fi
done
[[ -n "$ipa" ]] || ci_die "MyGo did not produce an IPA under ${out}/ios-arm64"

stage="${out}/unpacked"
rm -rf "$stage"
mkdir -p "$stage"
ditto -x -k "$ipa" "$stage"

source_app=""
for candidate in "$stage"/Payload/*.app; do
	if [[ -d "$candidate" ]]; then
		source_app="$candidate"
		break
	fi
done
[[ -d "$source_app" ]] || ci_die "the IPA has no Payload/*.app"

dest="${TARGET_BUILD_DIR}/${WRAPPER_NAME}"
rm -rf "$dest"
mkdir -p "${TARGET_BUILD_DIR}"
ditto "$source_app" "$dest"

bundle_id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$dest/Info.plist")"
bundle_version="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$dest/Info.plist")"
short_version="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$dest/Info.plist")"
[[ "$bundle_id" == "app.kong" ]] || ci_die "unexpected bundle identifier: ${bundle_id}"
[[ "$bundle_version" == "$build_number" ]] || ci_die "unexpected CFBundleVersion: ${bundle_version}"
[[ "$short_version" == "$short_version_cfg" ]] || ci_die "unexpected CFBundleShortVersionString: ${short_version} (expected ${short_version_cfg})"

codesign --verify --deep --strict "$dest"
ci_log "Prepared ${dest} (${short_version} / ${bundle_version})"
