# claude-sdk-go

A standalone, zero-dependency Go SDK for driving the Claude Code CLI (`stream-json` NDJSON protocol).

## Provenance and Baseline

Anthropic publishes no Go SDK. This module and Kong's `internal/agentsvc/claude` driver are a Go
translation of T3 Code's Claude stack, which is built on the official TypeScript package
`@anthropic-ai/claude-agent-sdk`:

- Turn handling: `apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts`,
  `ClaudeTaskOutputTail.ts`, `apps/server/src/provider/Drivers/ClaudeSkills.ts`.
- Capability probe and model catalog: `apps/server/src/provider/ClaudeProvider.ts`,
  `ClaudeModelCatalog.ts`, `claudeUsageLimits.ts`.
- Wire types: the `sdk.d.ts` shipped with `@anthropic-ai/claude-agent-sdk`.

The fixtures under [`claude/testdata/replay`](claude/testdata/replay) are byte-identical copies of
T3 Code's `apps/server/src/orchestration-v2/testkit/fixtures/<scenario>/claude_transcript.ndjson`.
Each was recorded on the Claude Code release current at the time (`claude_code_version` 2.1.111
through 2.1.326), so an older fixture shows an older wire shape. Nothing in this module is generated
from T3 Code or from the SDK: a new release is compared by hand.

Last compared on 2026-12-10 with T3 Code `48308f14`, Claude Code 2.1.340 and
`@anthropic-ai/claude-agent-sdk` 0.3.341. What those versions offer and this module leaves out:

- `get_usage` `utilization_precise`: a more precise figure for display only. Limit decisions keep
  reading `utilization`.
- `mcp_call` request flags `soft_error_result` and `resumes_deferred_tool`: `CallMCPTool` sends
  neither.
- `set_permission_mode`'s returned `mode`, `permission_denials[]` and `task_notification` `reason`:
  no caller reads them, so none is decoded.
- The `askWhenAutoModeCannotCheck` initialize option: never sent. It must be declared only where a
  person answers every permission ask, and Kong's hook chain and goal module also answer by rule.
  An `auto_mode_unchecked` ask that arrives anyway is allowed for that one call only.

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
