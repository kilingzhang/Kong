# ACP Stdio Transcript Recorder (`record-acp-replay`)

## Purpose and Offline Test Rule

`script/record-acp-replay` is a **manual** CLI recording tool. It launches an ACP stdio backend (`agy`, `cursor-agent`, `kimi`, `grok`, `opencode`, or `pi`) in an isolated workspace, sends prompts one turn at a time, answers interactive permission and `elicitation/create` prompts, redacts local workspace/home paths and machine names, and writes `acp_transcript.ndjson` for deterministic offline replay.

- **Automated tests stay offline**: `go test` and `./script/test.sh` read checked-in `.ndjson` transcripts under [`third_party/acp-sdk-go/acp/testdata/replay/`](../../third_party/acp-sdk-go/acp/testdata/replay/) and never spawn real ACP backends.
- **Run manually only** when capturing or refreshing protocol fixtures.

## Flags

| Flag | Default | Description |
| --- | --- | --- |
| `-backend` | `antigravity` | ACP backend slug (`agy`, `cursor`, `kimi`, `grok`, `opencode`, `pi`). |
| `-acp-bin` | Backend default | Override binary path (otherwise resolved via `PATH`). |
| `-scenario` | `recorded` | Scenario name stored in `transcript_start.scenario`. |
| `-out` | Required | Destination `acp_transcript.ndjson` path. |
| `-cwd` | Temp directory | Workspace passed to ACP session (cleaned up if auto-created). |
| `-prompt` | `"Reply with exactly: ok"` | Prompt to send (repeat `-prompt` for sequential multi-turn recordings). |
| `-model` | Unset | Optional model ID applied before prompts. |
| `-effort` | Unset | Optional reasoning effort applied before prompts. |
| `-runtime-mode` | `full-access` | One of `full-access`, `approval-required`, or `read-only`. |
| `-redact-workspace` | `true` | Rewrite local paths and host identifiers via `replay.RedactTranscript`. |
| `-timeout` | `120s` | Overall recording timeout. |

## Example

```sh
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR \
  go run ./script/record-acp-replay \
  -backend agy \
  -scenario simple \
  -prompt "Reply with exactly: ok" \
  -out third_party/acp-sdk-go/acp/testdata/replay/simple/acp_transcript.ndjson
```

Verify the fixture offline:

```sh
(cd third_party/acp-sdk-go && GOWORK=off go test -v -count=1 ./acp -run '^TestACPSDKReplayAllFixtures/simple$')
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR CI=true CGO_ENABLED=0 \
  go test -v -count=1 ./internal/agentsvc/acp -run '^TestACPDriverReplayAllFixtures/simple$'
```
