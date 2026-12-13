#!/usr/bin/env bash
# Move installs that read their updates from kilingzhang/kong-releases over to
# this repository.
#
# Copies the update manifests of a release published here into a release of the
# same version there. The manifests keep pointing at the downloads in this
# repository, and the updated app reads its feed from here from then on.
# Run it once after the first beta and once after the first stable release.
#
# Usage: script/publish-handover.sh vX.Y.Z[-beta.N]
set -euo pipefail

SOURCE_REPO=kilingzhang/Kong
HANDOVER_REPO=kilingzhang/kong-releases
TAG="${1:?usage: script/publish-handover.sh vX.Y.Z[-beta.N]}"

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

state="$(gh release view "$TAG" --repo "$SOURCE_REPO" --json isDraft,isPrerelease --jq '"\(.isDraft) \(.isPrerelease)"')"
read -r draft prerelease <<<"$state"
if [ "$draft" != false ]; then
  echo "error: publish $TAG in $SOURCE_REPO first; its downloads are not public yet" >&2
  exit 1
fi
gh release download "$TAG" --repo "$SOURCE_REPO" --pattern 'update-*.json' --dir "$dir"

args=(release create "$TAG" --repo "$HANDOVER_REPO" --title "Kong ${TAG#v}"
  --notes "This update moves Kong to https://github.com/$SOURCE_REPO/releases for all later versions.")
# A stable release must be marked latest: stable installs read only that one.
if [ "$prerelease" = true ]; then args+=(--prerelease); else args+=(--latest); fi
gh "${args[@]}" "$dir"/update-*.json
