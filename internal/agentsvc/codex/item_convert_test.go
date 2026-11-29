//go:build !ios && !android

package codex

import (
	"encoding/json"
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
