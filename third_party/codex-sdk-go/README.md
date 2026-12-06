# codex-sdk-go

Idiomatic Go SDK for the [OpenAI Codex](https://github.com/openai/codex) JSON-RPC 2.0 protocol and app-server runtime helpers. Stdlib only, zero external dependencies.

Built against the [Codex app-server protocol schemas](appserver/protocol/schema/json/). Schema-derived coverage tests keep the typed request, notification, and server-request surfaces aligned with the checked-in protocol.

## Installation

```bash
go get github.com/dominicnunez/codex-sdk-go
```

Import the package that matches the layer you need:

```go
import codex "github.com/dominicnunez/codex-sdk-go/appserver/protocol"
```

## Requirements

- Go 1.27.3+
- A Codex CLI binary for `appserver` process helpers
- An absolute `ProcessOptions.BinaryPath` when spawning Codex from this SDK

Build and test with the default Go JSON backend; no experiment setting is
required. CI reads the Go version from `go.mod`.

## Packages

| Package | Purpose | Upstream owner |
| --- | --- | --- |
| `appserver/protocol` | Typed JSON-RPC requests, responses, notifications, approval handlers, and schema coverage | `codex-rs/app-server-protocol` |
| `appserver/transport` | Newline-delimited JSON-RPC stdio transport and notification ordering | `codex-rs/app-server-transport/src/transport` |
| `appserver` | `codex app-server --listen stdio://` process startup, client lifecycle, single-turn `Run`, streamed turns, and persistent conversations | `codex-rs/app-server`, `codex-rs/app-server-client` |
| `appserver/replay` | Offline NDJSON transcript parser, workspace redactor, in-memory stdio replay peer, and deterministic scenario runner | Kong / T3 Code fixtures |

## Documentation

- [Minimal streaming chat backend](examples/minimal-chat/README.md): runnable two-turn smoke test and JSONL output
- [Protocol guide](docs/protocol.md) — service methods, inputs, notifications, approvals, and login variants
- [Configuration guide](docs/guides/configuration.md) — single and multiple workspace login restrictions and JSON composition
- [Spec-sync maintenance](docs/spec-sync.md) — automated schema updates and superseded-PR handling
- [Threat model](docs/threat-model.md) — trust boundaries, implemented controls, residual risks, and severity calibration

For maintainers, see the [architecture and ownership reference](docs/architecture.md)
and [protocol maintenance cases](docs/protocol-maintenance.md).

## Runtime Choice

Use `appserver` as the default SDK runtime when you need typed protocol access,
persistent threads, streaming notifications, approvals, account/login methods, or
multi-turn helper flows. It starts `codex app-server --listen stdio://` and keeps
that process alive for the client lifecycle.

Direct Codex CLI exec-mode JSONL support (`codex exec --json`) is intentionally
not exposed by this app-server-first API. If needed later, it should live behind
a separate `exec` package with JSONL event parsing rather than sharing the
app-server `Process` type.

## Quick Start

The `appserver/protocol` package is protocol-only. It provides typed JSON-RPC requests,
notifications, responses, and approval handlers over a caller-provided `codex.Transport`.

```go
func run(ctx context.Context, transport codex.Transport) error {
	client := codex.NewClient(transport, codex.WithRequestTimeout(30*time.Second))

	// Initialize handshake
	_, err := client.Initialize(ctx, codex.InitializeParams{
		ClientInfo: codex.ClientInfo{
			Name:    "my-codex-client",
			Version: "1.0.0",
		},
	})
	if err != nil {
		return err
	}

	// Listen for protocol notifications
	client.OnAgentMessageDelta(func(notif codex.AgentMessageDeltaNotification) {
		fmt.Print(notif.Delta)
	})

	// Start a thread and turn
	threadResp, err := client.Thread.Start(ctx, codex.ThreadStartParams{
		Model: codex.Ptr("gpt-4"),
	})
	if err != nil {
		return err
	}

	_, err = client.Turn.Start(ctx, codex.TurnStartParams{
		ThreadID: threadResp.Thread.ID,
		Input: []codex.UserInput{
			&codex.TextUserInput{Text: "What is the capital of France?"},
		},
	})
	return err
}
```

## App-Server Runtime Helpers

The `appserver` package starts `codex app-server --listen stdio://`, initializes
the app-server lifecycle, and exposes ergonomic helpers for `Run`, `RunStreamed`,
and `StartConversation`.

```go
import (
	"context"
	"fmt"
	osexec "os/exec"

	"github.com/dominicnunez/codex-sdk-go/appserver"
)

func runCodex(ctx context.Context) error {
	binary, err := osexec.LookPath("codex")
	if err != nil {
		return err
	}

	server, err := appserver.StartProcess(ctx, &appserver.ProcessOptions{
		BinaryPath: binary,
	})
	if err != nil {
		return err
	}
	defer server.Close()

	if _, err := server.Initialize(ctx); err != nil {
		return err
	}

	result, err := server.Run(ctx, appserver.RunOptions{
		Prompt: "Summarize this repository.",
	})
	if err != nil {
		return err
	}

	fmt.Println(result.Response)
	return nil
}
```

Use `RunStreamed` for range-over-func streaming events, or `StartConversation` when you need a persistent thread across multiple turns.

## Offline Protocol Replay

Real recorded `codex app-server` sessions live under `appserver/testdata/replay/<scenario>/codex_transcript.ndjson` (28 scenarios covering streaming deltas, approvals, user input questions, proposed plans, todo updates, subagents, thread resume/fork/rollback, interrupts, model rerouting, and web search).

The stdlib-only `appserver/replay` package parses and redacts these NDJSON transcripts (`replay.LoadTranscript`, `replay.RedactTranscript`), runs an in-memory stdio peer (`replay.NewSegmentPeer`) backing an `appserver.Process` and `protocol.Client`, and drives full multi-segment scenarios deterministically (`replay.ReplayTranscript`) without spawning a real `codex` binary:

```bash
GOWORK=off go test -v -count=1 ./appserver/...
```

## Approval Handlers

Codex is bidirectional — the server sends requests back to the client for approval. Register handlers to respond:

```go
client.SetApprovalHandlers(codex.ApprovalHandlers{
	OnFileChangeRequestApproval: func(ctx context.Context, params codex.FileChangeRequestApprovalParams) (codex.FileChangeRequestApprovalResponse, error) {
		return codex.FileChangeRequestApprovalResponse{Decision: "accept"}, nil
	},
	OnCommandExecutionRequestApproval: func(ctx context.Context, params codex.CommandExecutionRequestApprovalParams) (codex.CommandExecutionRequestApprovalResponse, error) {
		return codex.CommandExecutionRequestApprovalResponse{
			Decision: codex.CommandExecutionApprovalDecisionWrapper{Value: "accept"},
		}, nil
	},
})
```

Unhandled approval types return JSON-RPC method-not-found (`-32601`).

See the [protocol guide](docs/protocol.md#approvals) for structured denial decisions and other approval-specific details.

## Architecture

JSON-RPC 2.0 over a pluggable transport layer. The protocol is bidirectional:

- **Client → Server:** Requests and notifications
- **Server → Client:** Approval requests and streaming notifications

Services: `client.Thread`, `client.Turn`, `client.Account`, `client.Config`, `client.Model`, `client.Skills`, `client.Apps`, `client.Mcp`, `client.Command`, `client.Review`, `client.Feedback`, `client.ExternalAgent`, `client.Experimental`, `client.System`

Runtime helpers import the protocol package instead of redefining schema-owned
types, so `appserver/protocol/schema/json/` remains the canonical definition for the app-server contract.

Process helpers reject relative binary paths. Pass credentials through supported environment variables instead of command-line arguments.

## Origin

Built from the JSON schemas in the [OpenAI Codex](https://github.com/openai/codex) app-server protocol and selected upstream runtime behavior. Local package structure follows the upstream `codex-rs/` owner paths where practical while preserving Go package boundaries. This is an unofficial community SDK.

## Contributing

Issues and PRs welcome on GitHub.
