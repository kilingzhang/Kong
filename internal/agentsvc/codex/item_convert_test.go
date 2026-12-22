//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestConvertThreadItemEnrichedToolMetadata(t *testing.T) {
	ns := "git"
	model := "gpt-5.4"
	prompt := "Review auth changes"
	agentMsg := "Reviewed 2 files cleanly"
	success := true
	results := []json.RawMessage{
		json.RawMessage(`{"title":"MyGo UI Docs","url":"https://example.com/mygo","snippet":"Layout primitives overview"}`),
	}

	mcpItem, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:        "mcp-arg-test",
		Server:    "docs",
		Tool:      "search",
		Status:    protocol.McpToolCallStatusCompleted,
		Arguments: map[string]any{"query": "uiPalette", "limit": 10},
		Result:    &protocol.McpToolCallResult{StructuredContent: map[string]any{"hits": 3}},
	})
	if !ok || !strings.Contains(mcpItem.Query, `"query":"uiPalette"`) || !strings.Contains(mcpItem.Text, `"hits":3`) {
		t.Fatalf("unexpected MCP item conversion: %+v", mcpItem)
	}

	dynItem, ok := convertThreadItem(&protocol.DynamicToolCallThreadItem{
		ID:        "dyn-1",
		Namespace: &ns,
		Tool:      "status",
		Status:    protocol.DynamicToolCallStatusCompleted,
		Arguments: map[string]any{"short": true},
		Success:   &success,
		ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{
			{Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: "On branch main"}},
		},
	})
	if !ok || dynItem.ToolServer != "git" || !strings.Contains(dynItem.Query, `"short":true`) || dynItem.Text != "On branch main" {
		t.Fatalf("unexpected dynamic tool conversion: %+v", dynItem)
	}

	wsItem, ok := convertThreadItem(&protocol.WebSearchThreadItem{
		ID:      "ws-res",
		Query:   "mygo layout",
		Results: &results,
	})
	if !ok || !strings.Contains(wsItem.Output, "MyGo UI Docs — https://example.com/mygo") || !strings.Contains(wsItem.Output, "Layout primitives overview") {
		t.Fatalf("unexpected web search conversion: %+v", wsItem)
	}

	openURL := "https://example.com/article"
	richResults := []json.RawMessage{
		json.RawMessage(`{"name":"Daily Brief","link":"https://example.com/brief","description":"### Summary\r\n> Source: CCTV\n- Point A"}`),
		json.RawMessage(`"Plain quoted summary\nwith second line"`),
	}
	wsRich, ok := convertThreadItem(&protocol.WebSearchThreadItem{
		ID:      "ws-rich",
		Query:   "daily brief",
		Action:  &protocol.WebSearchActionWrapper{Value: &protocol.OpenPageWebSearchAction{URL: &openURL}},
		Results: &richResults,
	})
	if !ok ||
		!strings.Contains(wsRich.Output, "https://example.com/article") ||
		!strings.Contains(wsRich.Output, "Daily Brief — https://example.com/brief") ||
		!strings.Contains(wsRich.Output, "  ### Summary") ||
		!strings.Contains(wsRich.Output, "  > Source: CCTV") ||
		!strings.Contains(wsRich.Output, "  - Point A") ||
		!strings.Contains(wsRich.Output, "Plain quoted summary\nwith second line") {
		t.Fatalf("unexpected rich web search conversion: %+v", wsRich)
	}

	collabItem, ok := convertThreadItem(&protocol.CollabAgentToolCallThreadItem{
		ID:     "collab-1",
		Tool:   protocol.CollabAgentToolSpawnAgent,
		Status: protocol.CollabAgentToolCallStatusCompleted,
		Model:  &model,
		Prompt: &prompt,
		AgentsStates: map[string]protocol.CollabAgentState{
			"reviewer": {Status: protocol.CollabAgentStatusCompleted, Message: &agentMsg},
		},
	})
	if !ok || collabItem.Query != "gpt-5.4" || collabItem.Text != "Review auth changes" || !strings.Contains(collabItem.Output, "reviewer: completed — Reviewed 2 files cleanly") {
		t.Fatalf("unexpected collab conversion: %+v", collabItem)
	}
}

func TestConvertTurnsMarksInterruptedPartialPlanAndReply(t *testing.T) {
	started := int64(1000)
	completed := int64(1500)
	turns := convertTurns([]protocol.Turn{
		{
			ID:     "turn-int-1",
			Status: protocol.TurnStatusInterrupted,
			Items: []protocol.ThreadItemWrapper{
				{Value: &protocol.PlanThreadItem{ID: "plan-partial", Text: "# Draft", StartedAtMs: &started}},
				{Value: &protocol.AgentMessageThreadItem{ID: "msg-partial", Text: "cut off", StartedAtMs: &started}},
				{Value: &protocol.AgentMessageThreadItem{ID: "msg-done", Text: "finished earlier", StartedAtMs: &started, CompletedAtMs: &completed}},
			},
		},
	})
	if len(turns) != 1 || len(turns[0].Items) != 3 {
		t.Fatalf("unexpected converted turns: %+v", turns)
	}
	if turns[0].Items[0].Status != "interrupted" {
		t.Fatalf("partial plan status = %q, want interrupted", turns[0].Items[0].Status)
	}
	if turns[0].Items[1].Status != "interrupted" {
		t.Fatalf("cut-off assistant reply status = %q, want interrupted", turns[0].Items[1].Status)
	}
	if turns[0].Items[2].Status != "completed" {
		t.Fatalf("completed assistant reply status = %q, want completed", turns[0].Items[2].Status)
	}
}

func TestBuildTurnStartParamsUsesCatalogDefaultEffortWhenUnset(t *testing.T) {
	drv := &Driver{}
	drv.setCachedModels([]agentproto.ModelOption{
		{ID: "gpt-5.4", Model: "gpt-5.4", DefaultReasoningEffort: "high"},
	})
	sess := &Session{driver: drv}
	params, _, _ := sess.buildTurnStartParams(context.Background(), turnStartParamsInput{
		req:      agentsvc.ProviderTurnRequest{Prompt: "hello"},
		threadID: "thr-1",
		effModel: "gpt-5.4",
		effMode:  agentproto.RuntimeModeWorkspaceWrite,
	})
	if params.Effort == nil || *params.Effort != protocol.ReasoningEffortHigh {
		t.Fatalf("expected catalog default effort high when unset, got %v", params.Effort)
	}
}

func TestBuildTurnStartParamsSendsEveryCodexEffort(t *testing.T) {
	sess := &Session{driver: &Driver{}}
	for _, effort := range []string{"low", "xhigh", "max", "ultra", "persistent"} {
		params, _, _ := sess.buildTurnStartParams(context.Background(), turnStartParamsInput{
			req:       agentsvc.ProviderTurnRequest{Prompt: "hello"},
			threadID:  "thr-1",
			effModel:  "gpt-6.3-astra",
			effEffort: effort,
			effMode:   agentproto.RuntimeModeWorkspaceWrite,
		})
		if params.Effort == nil || string(*params.Effort) != effort {
			t.Fatalf("effort %q: turn/start carried %v", effort, params.Effort)
		}
	}
	params, _, _ := sess.buildTurnStartParams(context.Background(), turnStartParamsInput{
		req:       agentsvc.ProviderTurnRequest{Prompt: "hello"},
		threadID:  "thr-1",
		effModel:  "gpt-6.3-astra",
		effEffort: "ultrathink",
		effMode:   agentproto.RuntimeModeWorkspaceWrite,
	})
	if params.Effort != nil {
		t.Fatalf("a Claude-only effort reached Codex: %v", *params.Effort)
	}
}

func TestConvertThreadItemMcpAppMetadata(t *testing.T) {
	legacyURI := "ui://legacy/app.html"
	contextURI := "ui://context/app.html"
	envID := "env-1"
	readOnly := true
	appItem, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:            "mcp-app-1",
		Server:        "weather",
		Tool:          "forecast",
		Status:        protocol.McpToolCallStatusCompleted,
		EnvironmentID: &envID,
		Arguments:     map[string]any{"city": "Shanghai"},
		Result: &protocol.McpToolCallResult{
			Content:           []interface{}{map[string]any{"type": "text", "text": "sunny"}},
			StructuredContent: map[string]any{"temp": 21},
		},
		McpAppUI: &protocol.McpAppUI{
			PreferredModelDisplayMode: protocol.McpAppDisplayModeFullscreen,
			ResourceURI:               "ui://weather/app.html",
		},
		McpAppResourceURI: &legacyURI,
		AppContext:        &protocol.McpToolCallAppContext{ConnectorID: "c1", ResourceURI: &contextURI},
		ReadOnlyHint:      &readOnly,
	})
	if !ok || appItem.McpApp == nil {
		t.Fatalf("expected MCP app metadata, got %+v", appItem)
	}
	meta := appItem.McpApp
	if meta.ResourceURI != "ui://weather/app.html" || meta.DisplayMode != "fullscreen" ||
		meta.EnvironmentID != "env-1" || !meta.ReadOnly || meta.Server != "weather" || meta.Tool != "forecast" {
		t.Fatalf("unexpected MCP app metadata: %+v", meta)
	}
	if !strings.Contains(string(meta.Arguments), `"city":"Shanghai"`) {
		t.Fatalf("expected arguments preserved, got %s", meta.Arguments)
	}
	if !strings.Contains(string(meta.Result), `"temp":21`) {
		t.Fatalf("expected result preserved, got %s", meta.Result)
	}

	legacyItem, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:                "mcp-app-2",
		Server:            "weather",
		Tool:              "forecast",
		Status:            protocol.McpToolCallStatusCompleted,
		McpAppResourceURI: &legacyURI,
		AppContext:        &protocol.McpToolCallAppContext{ConnectorID: "c1", ResourceURI: &contextURI},
	})
	if !ok || legacyItem.McpApp == nil || legacyItem.McpApp.ResourceURI != legacyURI {
		t.Fatalf("expected legacy resource uri fallback, got %+v", legacyItem.McpApp)
	}

	contextItem, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:         "mcp-app-3",
		Server:     "weather",
		Tool:       "forecast",
		Status:     protocol.McpToolCallStatusCompleted,
		AppContext: &protocol.McpToolCallAppContext{ConnectorID: "c1", ResourceURI: &contextURI},
	})
	if !ok || contextItem.McpApp == nil || contextItem.McpApp.ResourceURI != contextURI {
		t.Fatalf("expected app context resource uri fallback, got %+v", contextItem.McpApp)
	}

	plain, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:     "mcp-plain",
		Server: "docs",
		Tool:   "search",
		Status: protocol.McpToolCallStatusCompleted,
	})
	if !ok || plain.McpApp != nil {
		t.Fatalf("expected no MCP app metadata for a plain tool, got %+v", plain.McpApp)
	}

	badURI := "https://example.com/app.html"
	rejected, ok := convertThreadItem(&protocol.McpToolCallThreadItem{
		ID:                "mcp-bad",
		Server:            "weather",
		Tool:              "forecast",
		Status:            protocol.McpToolCallStatusCompleted,
		McpAppResourceURI: &badURI,
	})
	if !ok || rejected.McpApp != nil {
		t.Fatalf("expected non ui:// resource rejected, got %+v", rejected.McpApp)
	}
}
