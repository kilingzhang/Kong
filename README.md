# Kong

Kong is a macOS coding session client built with Go and MyGo.

## Requirements

- macOS 26 and Xcode 26 or newer. Command Line Tools are sufficient for the
  basic local build; CI uses a full Xcode installation to assert the SDK
  version. The window chrome implementation compiles against
  `NSGlassEffectView`, which requires the macOS 26 SDK.
- Go 1.27.3, as declared in `go.mod`.
- Git and rsync.
- A Developer ID Application certificate for signed local builds.
- An iOS provisioning profile and Apple team ID for iOS builds.
- `gh` authenticated for GitHub release uploads.

## First checkout

```sh
git clone git@github.com:kilingzhang/Kong.git
cd Kong
go tool mygo vet .
./script/test.sh
```

Before the first commit, configure a repository-local GitHub noreply identity:

```sh
git config --local user.name "Kong Developer"
git config --local user.email "$(gh api user --jq '"\(.id)+\(.login)@users.noreply.github.com"')"
```

Do not use a personal email address for commits. Repository-local settings keep
this identity from affecting unrelated checkouts on the same machine.

Go downloads Kong's pinned revision of the public MyGo fork using the
replacement in `go.mod` and the checksums in `go.sum`. Kong uses the upstream
module path `github.com/egoist/mygo` in its imports and tool declaration.

## Repositories

- Source: `git@github.com:kilingzhang/Kong.git`
- Public releases and update feed: `kilingzhang/kong-releases`

The source repository is private. The release repository is public and is used
by the update feed configured in `mygo.json`.

## Build and test

```sh
go tool mygo i18n check .
go tool mygo vet .
./script/test.sh
```

Signed local bundle:

```sh
export KONG_SIGN_IDENTITY='Developer ID Application: Your Name (TEAMID)'
./script/build-creation-bundle.sh --sign "$KONG_SIGN_IDENTITY" --out build/Kong.app
```

Release upload:

```sh
export KONG_SIGN_IDENTITY='Developer ID Application: Your Name (TEAMID)'
export MYGO_UPDATER_PRIVATE_KEY_FILE="$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
./script/publish-release.sh --upload
```

`MYGO_UPDATER_PRIVATE_KEY` can be supplied directly instead of the key file.
Never commit signing certificates, provisioning profiles, updater private keys,
`script/Kong.provisionprofile`, or generated credentials.

## iOS

Set `ios.team` and `ios.provisioningProfile` in `mygo.json` to values that
exist on your Mac before building iOS. `Kong TestFlight` is a local profile
name, not a portable default. Revert machine-specific changes before committing.

### Xcode Cloud

`Kong.xcodeproj` is a thin container for Xcode Cloud. Its `Kong` target only
carries a stub `main.c`: the `Build Kong with MyGo` phase runs
`go tool mygo build -platform ios -ios-unsigned`, unpacks the resulting IPA
into the build products directory, and lets Xcode sign and archive the app.
The matching `Kong` scheme is shared, so Xcode Cloud can use it without
opening the project on another Mac.

The CI scripts install the Go version from `go.mod`, derive the signing team
from the target's `DEVELOPMENT_TEAM`, and clear the machine-specific profile
name. MyGo builds the iOS app with `-ios-unsigned`, which ad-hoc signs the app
and its embedded frameworks without needing a provisioning profile. Xcode
Cloud's outer archive then re-signs the app, and its TestFlight export applies
the distribution certificate and store profile. This avoids relying on a
local Xcode account or installed profile inside the cloud build phase.
The CI archive uses `1000 + CI_BUILD_NUMBER` as `CFBundleVersion`; local
archives keep the build number in `mygo.json`. Override it with
`KONG_IOS_BUILD_NUMBER` when needed. This value is only the archive's build
number. Xcode Cloud replaces it during export and upload with the product's
`Settings > Build Number > Next Build Number`, then increments that value for
each run. Set it above the latest App Store Connect upload before relying on a
cloud build, and verify the final uploaded value in App Store Connect instead
of assuming the archive value.

The project keeps automatic signing enabled and does not pin a signing
identity: Xcode Cloud chooses the App Store distribution certificate and
profile for the Archive action. For a local command-line archive, override
`CODE_SIGN_STYLE=Manual`, `CODE_SIGN_IDENTITY="iPhone Distribution"`, and the
UUID of a distribution profile so Xcode does not fall back to a development
profile.
`DEVELOPMENT_TEAM` is intentionally committed in `project.yml` because the
cloud build needs it; certificates, profiles, and tokens are not.

The project file is generated from `project.yml`:

```sh
xcodegen generate --spec project.yml
```

First-time Xcode Cloud setup still needs an Apple ID session in Xcode: create
the Xcode Cloud product for `app.kong`, authorize the GitHub App for this
private repository, and create a workflow that archives `main` with the `Kong`
scheme for App Store distribution. After the first run, use
`asc xcode-cloud status --run-id <id>` and verify the uploaded build in
TestFlight.

## Local-only files

`build/`, `**/.build/`, `.mygo/`, `.agents/`, and `.claude/` are local or
generated. Do not copy them between machines.

The root `AGENTS.md` is shared project guidance and must stay portable. The
`.agents/` playbooks it references are optional local agent tooling; when a
playbook is absent, follow the hard rules in `AGENTS.md` and the repository docs.
Package-level `AGENTS.md` files under source directories are package notes and
should be reviewed like source.
