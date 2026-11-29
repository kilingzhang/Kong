# Codex App-Server Transcript Recorder (`record-codex-replay`)

## Purpose and Offline Test Rule

`script/record-codex-replay` is a **manual** CLI recording tool. It launches `codex app-server --listen stdio://` in an isolated workspace, sends prompts one turn at a time, automatically responds to interactive approval or user-input prompts, redacts local paths and machine identifiers, and saves `codex_transcript.ndjson` for deterministic offline replay.

- **Automated tests stay offline**: `go test` and `./script/test.sh` read checked-in `.ndjson` transcripts under [`third_party/codex-sdk-go/appserver/testdata/replay/`](../../third_party/codex-sdk-go/appserver/testdata/replay/) and never launch a live `codex` binary.
- **Run manually only** when capturing a new scenario or refreshing an existing protocol fixture.

## Flags

| Flag | Default | Description |
| --- | --- | --- |
| `-codex-bin` | `PATH` lookup | Path to `codex` binary. |
| `-scenario` | `recorded` | Scenario name written to `transcript_start.scenario`. |
| `-out` | Required | Destination `codex_transcript.ndjson` path. |
| `-cwd` | Temp directory | Workspace passed to Codex (cleaned up if auto-created). |
| `-prompt` | `"Reply with exactly: ok"` | Prompt to send (repeat `-prompt` for sequential multi-turn recordings). |
| `-model` | Unset | Optional model ID for `thread/start` and `turn/start`. |
| `-effort` | Unset | Optional reasoning effort (`low`, `medium`, `high`, `xhigh`). |
| `-runtime-mode` | `full-access` | One of `full-access`, `approval-required`, `supervised`, or `read-only`. |
| `-redact-workspace` | `true` | Rewrite local workspace/home paths and host identifiers via `replay.RedactTranscript`. |
| `-timeout` | `120s` | Overall recording timeout. |

## Example

```sh
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR \
  go run ./script/record-codex-replay \
  -scenario simple \
  -prompt "Reply with exactly: ok" \
  -out third_party/codex-sdk-go/appserver/testdata/replay/simple/codex_transcript.ndjson
```

Verify the fixture offline:

```sh
cd third_party/codex-sdk-go && GOWORK=off go test -v -count=1 ./appserver/... -run 'TestCodexSDKReplayAllFixtures/simple'
```
