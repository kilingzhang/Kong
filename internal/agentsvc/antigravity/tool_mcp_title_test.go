//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestAntigravityEagerKongToolCallIsAnMCPStep(t *testing.T) {
	title, kind, running, done := "Run mcp_kong-ctrlmcp_preview_ui", "other", "in_progress", "completed"
	started, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "t-preview", Status: "running"}, agyRawToolUpdate{
		Title: &title, Kind: &kind, Status: &running,
		RawInput: json.RawMessage(`{"source":"<Card />","width":393,"toolSummary":"Preview tip calculator"}`),
	}, t.TempDir(), nil)
	if started.Kind != "mcp_tool" || started.ToolServer != agyKongMCPServerName || started.ToolName != "mcp_kong-ctrlmcp_preview_ui" {
		t.Fatalf("started = kind %q server %q tool %q, want an mcp_tool step for kong-ctrlmcp preview_ui", started.Kind, started.ToolServer, started.ToolName)
	}
	if started.Command != "" {
		t.Fatalf("an MCP step must not read as a shell command, got %q", started.Command)
	}

	// Updates carry no title; the step keeps its kind and names.
	finished, _, _ := mergeAntigravityToolItemWithEditCache(started, agyRawToolUpdate{
		Status:    &done,
		RawOutput: json.RawMessage(`{"output":"{\"available\":true,\"warnings\":[]}"}`),
	}, t.TempDir(), nil)
	if finished.Kind != "mcp_tool" || finished.ToolServer != agyKongMCPServerName || finished.ToolName != "mcp_kong-ctrlmcp_preview_ui" || finished.Status != "completed" {
		t.Fatalf("finished = %+v, want a completed kong-ctrlmcp preview_ui step", finished)
	}

	// agy may put a per-session prefix before the tool name.
	hashed := "Run mcp_kong-ctrlmcp_06d8a612_session_list"
	prefixed, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "t-list", Status: "running"}, agyRawToolUpdate{
		Title: &hashed, Kind: &kind, Status: &running, RawInput: json.RawMessage(`{}`),
	}, t.TempDir(), nil)
	if base, ok := agentsvc.BuiltInControlToolBaseName(prefixed.ToolName); prefixed.Kind != "mcp_tool" || !ok || base != "session_list" {
		t.Fatalf("prefixed = kind %q tool %q (base %q), want the session_list Kong step", prefixed.Kind, prefixed.ToolName, base)
	}
	if !isAntigravityKongControlMCPRequest(hashed+"?", json.RawMessage(`{}`)) {
		t.Fatal("a prefixed Kong tool call must still count as Kong's own for approvals")
	}

	// Another server's direct call is not taken for Kong's.
	other := "Run mcp_github_create_issue"
	foreign, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "t-gh", Status: "running"}, agyRawToolUpdate{
		Title: &other, Kind: &kind, Status: &running, RawInput: json.RawMessage(`{"title":"x"}`),
	}, t.TempDir(), nil)
	if foreign.ToolServer == agyKongMCPServerName {
		t.Fatalf("foreign call classified as Kong's: %+v", foreign)
	}
}
