# Codex App-Server Transcript Recorder (`record-codex-replay`)

## Purpose and Offline Test Rule

`script/record-codex-replay` is a **manual** CLI recording tool. It launches `codex app-server --listen stdio://` in an isolated workspace, runs a scripted session, answers interactive approval and user-input requests the way the fixtures expect, redacts local paths and machine identifiers, and saves `codex_transcript.ndjson` for deterministic offline replay.

- **Automated tests stay offline**: `go test` and `./script/test.sh` read checked-in `.ndjson` transcripts under [`third_party/codex-sdk-go/appserver/testdata/replay/`](../../third_party/codex-sdk-go/appserver/testdata/replay/) and never launch a live `codex` binary.
- **Run manually only** when capturing a new scenario or refreshing the fixtures for a new Codex CLI version.

## Recording Modes

- **Scenario mode**: `-scenario` names an entry of the table in `scenarios.go`. The recorder sends the same request sequence as the existing fixtures (`initialize`, `config/read`, `thread/start`, `thread/name/set`, `config/read` before every turn, `thread/fork`, `thread/resume`, `thread/revert`, `turn/interrupt`, and app-server restarts), and `-verify` checks that the recording reproduces the behavior the scenario exists to cover.
- **Prompt mode**: any other `-scenario` name sends the `-prompt` texts as sequential turns on one thread.

The recorder talks to the app-server through the SDK, so a frame the SDK cannot decode fails the recording immediately. `-verify` also replays the finished recording and fails it when a recorded notification never reaches the SDK client, which happens to a frame that carries a `jsonrpc` member other than `"2.0"`.

## Isolated Codex Home

`-codex-home` points at a `CODEX_HOME` prepared for recording:

- `config.toml` selects the model and provider the recordings use. `-redact-workspace` removes the provider endpoint and credentials from the recordings.
- `fixture-mcp-server.py` is copied into the home and registered as its only MCP server, so every recording carries `mcpServer/startupStatus/updated` from the current CLI. The app-server sends none when no MCP server is configured.
- `auth.json` and anything else that belongs to a real account stay out of it.
- The model catalog that `model_catalog_json` names is copied into the home as well. A model that reads `config.toml` learns every path in it, so the catalog must not lead back to the daily home.

```toml
[mcp_servers.fixture]
command = "python3"
args = ["/tmp/codex-replay-record/codex-home/fixture-mcp-server.py"]
```

## Recording Environment

The recorded app-server runs with an empty temporary home directory in place of `~` and inherits only `PATH`, `TMPDIR`, `LANG`, `LC_ALL`, and `LC_CTYPE` from the recorder. A login shell exports many variables that name the home directory, such as `GOPATH` or `NVM_DIR`, so everything else stays with the recorder unless `-keep-env` names it.

A recording that still names the real home directory, outside the Codex home and the workspace, is refused instead of redacted: redaction hides a path, not the file contents the model read there. The `config/read` reply is the one exception, because its `config` and `origins` describe the app-server's own configuration.

A model in read-only mode can read the whole disk and the environment of every process of the same account, which `ps -E -p <pid>` prints. The recording must offer it nothing that leads to the real home or to a credential:

- Keep the Codex home under a directory that holds nothing else, and start the recorder with `TMPDIR` under that directory. The workspace is created there, so the directories next to the workspace and next to the Codex home are empty.
- Start the recorder with a `PATH` that has no directory under the home directory. `which` prints where a tool is installed, and that is enough to name the home directory. The recorder refuses a `PATH` or a `TMPDIR` under the home directory before it records anything.
- Build the recorder first, then start it from a clean environment, detached from the shell. The recorder and the shell that started it are processes of the same account, so a model that reads their environment with `ps` would copy every key that shell exports into the recording.

The other processes of the account keep their environment, so a recording can still carry a value the guards do not know. Scan the finished files before they replace a checked-in fixture; the command follows the flag table.

```sh
mkdir -p /tmp/codex-replay-record/tmp /tmp/codex-replay-record/codex-home
# Fill /tmp/codex-replay-record/codex-home with config.toml, models.json, and fixture-mcp-server.py.
go build -o /tmp/codex-replay-recorder ./script/record-codex-replay
mkdir -p /tmp/kong-replay-fixtures
(
  env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin \
      HOME="$HOME" TMPDIR=/tmp/codex-replay-record/tmp LANG=C.UTF-8 \
      /tmp/codex-replay-recorder -scenario all -keep-going \
        -out-dir /tmp/kong-replay-fixtures \
        -codex-home /tmp/codex-replay-record/codex-home \
        -model <model id> > /tmp/kong-replay-fixtures/run.log 2>&1 &
)
```

`HOME` stays in that environment on purpose. The recorder reads it to learn which paths and names a recording must never carry, and it never reaches the app-server.

## Flags

| Flag | Default | Description |
| --- | --- | --- |
| `-scenario` | `simple` | Scenario name, comma-separated names, or `all` (repeatable). Any other name runs in prompt mode. |
| `-out` | | Destination `codex_transcript.ndjson` path (exactly one scenario). |
| `-out-dir` | | Directory that receives `<scenario>/codex_transcript.ndjson` per scenario. |
| `-codex-home` | `$CODEX_HOME` | Isolated `CODEX_HOME` for the recorded app-server. The daily `~/.codex` is refused: recording against it would write real sessions and copy MCP servers, skills, and credentials into the fixture. |
| `-codex-bin` | `PATH` lookup | Path to the `codex` CLI binary. |
| `-cwd` | Temp directory | Workspace passed to Codex (cleaned up if auto-created). |
| `-prompt` | `Reply with exactly: ok` | Prompt mode only. Prompt to send (repeat for sequential turns). |
| `-model` | Config default | Model for `thread/start`, `thread/resume`, `thread/fork`, and `turn/start`. |
| `-effort` | Config default | Optional reasoning effort written to the thread config. |
| `-runtime-mode` | `full-access` | Prompt mode only: `full-access`, `approval-required`, `supervised`, or `read-only`. |
| `-keep-env` | | Environment variable the recorded app-server inherits in addition to `PATH`, `TMPDIR`, and the locale (repeatable). The value of a variable whose name marks it as a credential is refused in every recording. |
| `-redact-workspace` | `true` | Rewrite local paths, user and host identifiers, and provider connection details before writing. |
| `-verify` | `true` | Replay each recording offline and check its scenario invariants before reporting success. |
| `-keep-going` | `false` | Continue with the remaining scenarios when one fails. |
| `-list` | `false` | Print the scenario table and exit. |
| `-timeout` | `30m` | Overall recording timeout. |
| `-turn-timeout` | `3m` | Timeout for one turn. |

`KONG_RECORD_FORBIDDEN_VALUES` lists newline-separated values that must never reach a transcript. The recorder refuses to write a recording that contains one of the values, and the app-server never inherits the variable. Do not use it for a real key: the recorder would then hold that key in its own environment, where a recorded model can read it with `ps`. Scan the finished files instead, which reads the values without printing them:

```sh
python3 - <<'EOF'
import os, pathlib, re

credential = re.compile(r"(?i)(KEY|TOKEN|SECRET|PASSW|CREDENTIAL|COOKIE|AUTH)")
values = [v for k, v in os.environ.items() if credential.search(k) and len(v) >= 8]
for path in sorted(pathlib.Path("/tmp/kong-replay-fixtures").rglob("*.ndjson")):
    if any(v in path.read_text(errors="replace") for v in values):
        print("credential value in", path)
EOF
```

## Example

Record every scenario with the environment above, then review the output directory before replacing any checked-in fixture:

```sh
go run ./script/record-codex-replay -list
```

Verify a fixture offline:

```sh
cd third_party/codex-sdk-go && GOWORK=off go test -count=1 ./appserver/... -run 'TestCodexSDKReplayAllFixtures/simple'
./script/test.sh ./internal/agentsvc/codex/
```
