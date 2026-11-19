#!/bin/bash

set -euo pipefail

ci_log() {
	printf '==> %s\n' "$*"
}

ci_die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

ci_repo_root() {
	if [[ -n "${CI_PRIMARY_REPOSITORY_PATH:-}" ]]; then
		printf '%s\n' "$CI_PRIMARY_REPOSITORY_PATH"
	elif [[ -n "${SRCROOT:-}" ]]; then
		printf '%s\n' "$SRCROOT"
	else
		cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd
	fi
}

ci_go_version_from_mod() {
	local root="$1"
	awk '/^go [0-9]/ { print $2; exit }' "$root/go.mod"
}

ci_go_tarball_sha256() {
	local version="$1" arch="$2"
	case "$version:$arch" in
	1.27.3:arm64) printf '%s\n' "dd3908cf20959d798c1e06ebe5b72213f0505ce01373b40ce3110975a6cd99c2" ;;
	1.27.3:amd64) printf '%s\n' "b6f8e931e4ab497fcde6da8ae4499a58f9d258e55c8a80824a516eae5950a750" ;;
	*) return 1 ;;
	esac
}

ci_install_go() (
	set -euo pipefail

	local version="$1"
	local arch tarball url want got tmp cache
	case "$(uname -m)" in
		arm64) arch=arm64 ;;
		x86_64) arch=amd64 ;;
		*) ci_die "unsupported macOS architecture: $(uname -m)" ;;
	esac

	tarball="go${version}.darwin-${arch}.tar.gz"
	url="https://go.dev/dl/${tarball}"
	if ! want="$(ci_go_tarball_sha256 "$version" "$arch")"; then
		ci_die "no pinned SHA-256 for Go ${version} on ${arch}; add it to ci_scripts/lib.sh"
	fi

	cache="${HOME}/.cache/kong-xcode-cloud"
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT

	ci_log "Installing Go ${version} for ${arch}"
	curl --fail --location --silent --show-error --retry 3 --output "$tmp/$tarball" "$url"
	got="$(shasum -a 256 "$tmp/$tarball" | awk '{ print $1 }')"
	if [[ "$got" != "$want" ]]; then
		ci_die "Go ${version} checksum mismatch: got ${got}, want ${want}"
	fi

	mkdir -p "$cache"
	rm -rf "$cache/go-${version}"
	tar -C "$tmp" -xzf "$tmp/$tarball"
	mv "$tmp/go" "$cache/go-${version}"
)

ci_ensure_go() {
	local root want cached
	root="$(ci_repo_root)"
	want="$(ci_go_version_from_mod "$root")"
	[[ -n "$want" ]] || ci_die "go.mod has no go directive"

	cached="${HOME}/.cache/kong-xcode-cloud/go-${want}/bin/go"
	if [[ -x "$cached" ]]; then
		export GOROOT="${HOME}/.cache/kong-xcode-cloud/go-${want}"
		export PATH="$GOROOT/bin:${PATH}"
	elif command -v go >/dev/null 2>&1 && [[ "$(go env GOVERSION | sed 's/^go//')" == "$want" ]]; then
		:
	else
		ci_install_go "$want"
		export GOROOT="${HOME}/.cache/kong-xcode-cloud/go-${want}"
		export PATH="$GOROOT/bin:${PATH}"
	fi

	local have
	have="$(go env GOVERSION | sed 's/^go//')"
	[[ "$have" == "$want" ]] || ci_die "Go ${have} is active, but go.mod requires ${want}"
	ci_log "Go ${have} at $(command -v go)"
}

ci_print_build_identity() {
	local root
	root="$(ci_repo_root)"
	cd "$root"
	ci_log "Repository $(git remote get-url origin 2>/dev/null || printf 'unknown')"
	ci_log "Commit $(git rev-parse HEAD 2>/dev/null || printf 'unknown')"
	ci_log "macOS $(sw_vers -productVersion) ($(uname -m))"
	ci_log "Xcode $(xcodebuild -version | tr '\n' ' ')"
	ci_log "iOS SDK $(xcrun --sdk iphoneos --show-sdk-version)"
	if [[ -n "${CI_BUILD_NUMBER:-}" ]]; then
		ci_log "Xcode Cloud build ${CI_BUILD_NUMBER}"
	fi
}

ci_ios_team() {
	local root="$1" team=""

	team="${DEVELOPMENT_TEAM:-}"
	if [[ ! "$team" =~ ^[A-Z0-9]{10}$ ]]; then
		team="${CI_TEAM_ID:-}"
	fi
	if [[ ! "$team" =~ ^[A-Z0-9]{10}$ ]]; then
		team=""
	fi
	if [[ -z "$team" && -f "$root/project.yml" ]]; then
		team="$(sed -nE 's/^[[:space:]]*DEVELOPMENT_TEAM:[[:space:]]*([A-Z0-9]+).*/\1/p' "$root/project.yml" | head -n 1)"
	fi
	if [[ -z "$team" && -f "$root/Kong.xcodeproj/project.pbxproj" ]]; then
		team="$(sed -nE 's/.*DEVELOPMENT_TEAM = ([A-Z0-9]+);.*/\1/p' "$root/Kong.xcodeproj/project.pbxproj" | head -n 1)"
	fi
	[[ "$team" =~ ^[A-Z0-9]{10}$ ]] ||
		ci_die "could not determine the iOS development team (DEVELOPMENT_TEAM=${DEVELOPMENT_TEAM:-unset}, CI_TEAM_ID=${CI_TEAM_ID:-unset})"
	printf '%s\n' "$team"
}

# ci_prepare_ios_signing makes Xcode install the automatic signing assets
# before MyGo runs. Xcode Cloud starts the outer archive with
# CODE_SIGN_IDENTITY=-, so the MyGo build phase cannot find a distribution
# profile until an App Store export has populated the profile directories.
ci_prepare_ios_signing() (
	set -euo pipefail

	local root team identifier work archive export_dir ipa stage app profile_plist
	local profile_uuid profile_appid get_task_allow beta_reports_active profile_dir
	root="$(ci_repo_root)"
	[[ "${CI_XCODE_CLOUD:-}" == "TRUE" || "${CI:-}" == "TRUE" ]] || return 0
	[[ "${CI_XCODEBUILD_ACTION:-}" == "archive" ]] || return 0
	[[ "${CI_PRODUCT_PLATFORM:-iOS}" == "iOS" ]] || return 0

	team="$(ci_ios_team "$root")"
	identifier="$(
		python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["identifier"])' \
			"$root/mygo.json"
	)"
	work="${CI_DERIVED_DATA_PATH:-$root/build/xcode-cloud}/signing-preparation"
	rm -rf "$work"
	mkdir -p "$work"
	archive="$work/Kong.xcarchive"
	export_dir="$work/export"

	ci_log "Preparing automatic iOS signing for team ${team}"
	# The nested archive must not run the MyGo build phase. Xcode Cloud's
	# development identity override cannot be combined with automatic App Store
	# signing, so remove it for this separate archive.
	env -u CODE_SIGN_IDENTITY \
		KONG_SKIP_MYGO_BUILD=1 \
		xcodebuild \
			-project "$root/Kong.xcodeproj" \
			-scheme Kong \
			-configuration Release \
			-destination generic/platform=iOS \
			-archivePath "$archive" \
			-derivedDataPath "$work/DerivedData" \
			-allowProvisioningUpdates \
			CODE_SIGN_STYLE=Automatic \
			AD_HOC_CODE_SIGNING_ALLOWED=NO \
			DEVELOPMENT_TEAM="$team" \
			archive

	cat > "$work/ExportOptions.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>method</key>
	<string>app-store-connect</string>
	<key>signingStyle</key>
	<string>automatic</string>
	<key>teamID</key>
	<string>${team}</string>
	<key>manageAppVersionAndBuildNumber</key>
	<false/>
	<key>uploadSymbols</key>
	<false/>
</dict>
</plist>
EOF

	# An archive signed for development still only installs a development
	# profile. The App Store export asks Xcode for the store profile MyGo needs.
	env -u CODE_SIGN_IDENTITY \
		xcodebuild \
		-exportArchive \
		-archivePath "$archive" \
		-exportPath "$export_dir" \
		-exportOptionsPlist "$work/ExportOptions.plist" \
		-allowProvisioningUpdates

	ipa=""
	for candidate in "$export_dir"/*.ipa; do
		if [[ -f "$candidate" ]]; then
			ipa="$candidate"
			break
		fi
	done
	[[ -n "$ipa" ]] || ci_die "Xcode's App Store export produced no IPA"

	stage="$work/ipa"
	ditto -x -k "$ipa" "$stage"
	app=""
	for candidate in "$stage"/Payload/*.app; do
		if [[ -d "$candidate" ]]; then
			app="$candidate"
			break
		fi
	done
	[[ -d "$app" ]] || ci_die "Xcode's App Store export has no Payload/*.app"
	[[ -f "$app/embedded.mobileprovision" ]] || ci_die "Xcode's App Store export has no provisioning profile"

	profile_plist="$work/profile.plist"
	security cms -D -i "$app/embedded.mobileprovision" > "$profile_plist"
	profile_uuid="$(plutil -extract UUID raw -o - "$profile_plist")"
	profile_appid="$(
		plutil -extract Entitlements.application-identifier raw -o - "$profile_plist"
	)"
	get_task_allow="$(
		plutil -extract Entitlements.get-task-allow raw -o - "$profile_plist"
	)"
	beta_reports_active="$(
		plutil -extract Entitlements.beta-reports-active raw -o - "$profile_plist"
	)"

	[[ "$profile_appid" == "$team.$identifier" ]] ||
		ci_die "the App Store profile is for ${profile_appid}, not ${team}.${identifier}"
	[[ "$get_task_allow" == "false" ]] ||
		ci_die "the App Store profile is a development profile"
	[[ "$beta_reports_active" == "true" ]] ||
		ci_die "the App Store profile cannot distribute through TestFlight"

	for profile_dir in \
		"$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles" \
		"$HOME/Library/MobileDevice/Provisioning Profiles"; do
		mkdir -p "$profile_dir"
		cp "$app/embedded.mobileprovision" "$profile_dir/$profile_uuid.mobileprovision"
	done
	ci_log "Installed App Store profile ${profile_uuid} for ${profile_appid}"
)
