# Codex SDK Go

This directory contains the non-test source of
`github.com/dominicnunez/codex-sdk-go` as of upstream commit
`5c05c764bb563de78661423e80fc318a414c4e56` (`feat(protocol): sync display,
routing and realtime schemas`, 2026-11-18). That base is carried on a
personal fork at `7c68a4ced1d51f9ea1c0c405d24bafecf25be37e`. Its merge commit
`33ba960a22a6e8c82e34f99253fa58f326bb0141` combines that base with the fork
patches below.

## Fork patches

The fork adds four commits that upstream has not merged:

- `da79454` configurable `StdioTransport` limits
- `885a9b1` unlimited `StdioTransport` defaults
- `0f80ca5` descendant shutdown detection
- `7c68a4c` checked error-event encode in the `minimal-chat` example

## Local changes

Kong also changes the copy in place. These changes exist only in this
directory, so a plain copy from the fork would drop them:

- `appserver/process.go`: `ProcessOptions.ExtraArgs`, `NewProcessFromTransport`,
  and `Process.OwnsTransport`.
- `appserver/protocol/config.go`: `Config.McpServers`.
- `appserver/protocol/account.go`: `SpendControlUnit` and the `Unit` field of
  `SpendControlLimitSnapshot`. Upstream has no unit for a spend limit.
- `appserver/protocol/dispatch_methods.go` and
  `appserver/protocol/thread_service.go`: the `thread/backgroundTerminals/*`
  methods behind `Thread.ListBackgroundTerminals`,
  `Thread.CleanBackgroundTerminals`, and `Thread.TerminateBackgroundTerminals`.
- `appserver/protocol/thread_item.go`: an agent message whose moderation
  instruction cannot be decoded is reported as a restricted answer instead of
  rejecting the item.
- `internal/process/tree_windows.go`: `ConfigureCommand` hides the console
  window of spawned processes on Windows.
- `README.md`: trimmed to the vendored packages.
- Kong-owned additions: `appserver/replay` (transcript redaction of local
  paths, account and host names, and provider connection settings, also where
  a model prints the configuration file; scenario invariants; and the check
  that every recorded notification reaches the client),
  `appserver/replay_fixtures_test.go`,
  `appserver/protocol/wave2_alignment_test.go`,
  `appserver/protocol/agent_display_fallback.go` and its test, and the recorded
  transcripts under `appserver/testdata/replay`, which
  `script/record-codex-replay` at the repository root produces.

## Omitted upstream content

The `login`, `login/auth` and `scripts/hooks` packages, upstream tests, docs,
examples, and the JSON schema under `appserver/protocol/schema` are left out
because nothing in this repository imports or runs them.

The local copy lets the repository build without depending on the fork.
Upstream licensing is preserved in `LICENSE.md`.

## Updating

1. Merge `upstream/main` into the fork.
2. Apply the fork diff for the vendored files to this directory, and keep the
   local changes above.
3. Update the commit hashes here and the pseudo-version in the root `go.mod`.

The fork's pre-push hook runs the tests, the race detector and
`golangci-lint`. Build `golangci-lint` v2.14.0 with Go 1.27.3 or newer and put
it first on `PATH`. A build made with an older Go cannot load the module's
lint configuration, so the hook rejects the push.
