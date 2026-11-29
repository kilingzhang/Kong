# acp-sdk-go

Standalone zero-external-dependency Go SDK for Agent Client Protocol (ACP) over stdio JSON-RPC 2.0.

## Packages

- [`protocol`](protocol/types.go): JSON-RPC errors, handshake/config/model/mode structures, sealed `SessionUpdateEvent` decoding (`agent_thought_chunk`, `agent_message_chunk`, `user_message_chunk`, `tool_call`, `tool_call_update`, `usage_update`, `config_option_update`, `current_mode_update`, `available_commands_update`, `plan`), multimodal prompt block construction, permission/elicitation helpers, and backend command defaults (`agy`, `cursor-agent`, `kimi`, `grok`, `opencode`, `pi`).
- [`transport`](transport/spawn.go): Process-group-isolated child spawning with POSIX parent-death watchdog, bounded line reader, and injectable `Factory` interface.
- [`acp`](acp/client.go): Persistent bidirectional ACP client (`StartClient`, `NewSession`, `ResumeOrLoadSession`, `ForkSession`, `SetMode`, `SetModel`, `SetConfigOption`, `SetMCPServers`, `Prompt` with notification draining, `Cancel`, `CloseSession`, `Subscribe`).
- [`replay`](replay/runner.go): Deterministic in-memory stdio replay engine (`Transcript`, `RedactTranscript`, `NewSegmentPeer`, `ReplayTranscript`) backed by 10 offline `acp_transcript.ndjson` fixtures in [`acp/testdata/replay/`](acp/testdata/replay).

## Offline Verification

```sh
cd third_party/acp-sdk-go
GOWORK=off go vet ./...
GOWORK=off go test -count=1 ./...
```
