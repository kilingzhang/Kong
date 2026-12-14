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
	1.27.5:arm64) printf '%s\n' "fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0" ;;
	1.27.5:amd64) printf '%s\n' "830cfc7aa9cac957f03908131bee2a0e0e5d5b22f1596e2b5dcdd8740e1ee597" ;;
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
