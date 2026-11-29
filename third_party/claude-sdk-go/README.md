# claude-sdk-go

A standalone, zero-dependency Go SDK for driving the Claude Code CLI (`stream-json` NDJSON protocol).

## Package Layout

- [`protocol`](protocol): Wire constants, full NDJSON `DecodeFrame` union (`protocol.Event`), permission helpers, MCP elicitation & user dialog helpers, git push hook checks, workflow progress merging, multimodal PDF/base64 budget & attachment document sidecar extraction, `$skill` dispatch planning, model ledger deltas, usage token extraction, and turn error formatting.
- [`transport`](transport): Bounded NDJSON connection (`Conn`), bidirectional control request/response routing, process-group spawning with parent-death cleanup, stderr ring buffers, and subagent/background task output tailing (`TailTaskOutput`).
- [`settings`](settings): Lenient JSONC settings parsing, Claude settings file discovery, clean environment construction, executable lookup, CLI launch specification builder, and `.jsonl` subagent/workflow transcript reading (`ReadTranscriptFileEntries`, `LocateSubagentTranscriptPath`).
- [`claude`](claude): High-level `Client` and `Session` APIs for running turns, steering mid-turn, `Subscribe()` typed event streams, permission/elicitation/dialog/cancel callbacks, live model/permission/MCP/OAuth/task/settings controls, and forking sessions (`StartSessionWithSpec`, `ForkSessionWithSpec`).
- [`replay`](replay): Offline `claude_transcript.ndjson` parser, execution planner (`BuildPlan`, `SegmentActions`), redactor (`RedactTranscript`), and in-memory CLI peer emulator (`Peer`, `NewForkPeerFactory`) driving all 42 recorded fixtures in [`claude/testdata/replay`](claude/testdata/replay) with zero network or live CLI execution.

## Quick Start

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
)

func main() {
	client := claude.NewClient(claude.Options{
		Handlers: claude.Handlers{
			OnEvent: func(ev protocol.Event) {
				// Consume strongly-typed protocol.Event values.
			},
			OnCanUseTool: func(ctx context.Context, req protocol.CanUseToolRequest) map[string]any {
				return protocol.BuildPermissionResponse(
					req.ToolName,
					req.ToolUseID,
					nil,
					req.EffectiveSuggestions(),
					protocol.PermissionDecision{Action: "accept"},
				)
			},
		},
	})

	result, err := client.Run(context.Background(), claude.SessionConfig{
		Cwd:         "/path/to/repo",
		RuntimeMode: "full-access",
	}, "Summarize the repository structure.")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
```

## Streaming Session & Typed Event Subscription

```go
session, err := client.OpenSession(ctx, claude.SessionConfig{
	Cwd:         "/path/to/repo",
	RuntimeMode: "read-only",
})
if err != nil {
	log.Fatal(err)
}
defer session.Close()

stream := session.Subscribe(128)
defer stream.Close()

go func() {
	for ev := range stream.Events() {
		switch e := ev.(type) {
		case protocol.StreamEvent:
			_ = e.Event.Delta.Text
		case protocol.ResultEvent:
			_ = e.Frame.SessionID
		}
	}
}()

result, err := session.RunTurn(ctx, "Inspect pkg/ and list public types.")
```

## Offline Fixture Replay

Run the standalone SDK suite against all recorded transcripts:

```sh
GOWORK=off go test -count=1 ./...
```
