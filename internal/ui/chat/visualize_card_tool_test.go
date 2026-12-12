package chat

import (
	"testing"

	"kong/internal/client/agentchat"
)

func TestAgentVisualToolRefReadsSavedFragment(t *testing.T) {
	cases := []struct {
		name      string
		item      *agentchat.RenderItem
		wantOK    bool
		wantPath  string
		wantTitle string
		wantMode  string
	}{
		{
			name: "codex result text",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_html",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html","title":"Q4 Revenue","mode":"wide"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/q4.html", wantTitle: "Q4 Revenue", wantMode: "wide",
		},
		{
			name: "claude result output with envelope",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__render_html",
				Completed: true, Status: "completed",
				Output: `{"content":[{"type":"text","text":"{\"path\":\"/tmp/cards/a.html\",\"mode\":\"inline\"}"}]}`,
			},
			wantOK: true, wantPath: "/tmp/cards/a.html",
		},
		{
			name: "antigravity namespaced tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "mcp", ToolName: "mcp_kong-ctrlmcp_a1b2c3d4_render_html",
				Completed: true, Status: "completed",
				Output: `{"path":"/tmp/cards/b.html","title":"B"}`,
			},
			wantOK: true, wantPath: "/tmp/cards/b.html", wantTitle: "B",
		},
		{
			name: "still running",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: false, Status: "running",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "failed",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "failed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "another control tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_read",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "external MCP server",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "other-mcp", ToolName: "render_html",
				Completed: true, Status: "completed",
				Text: `{"path":"/tmp/cards/q4.html"}`,
			},
		},
		{
			name: "no result yet",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "completed",
			},
		},
		{
			name: "malformed result",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
				Completed: true, Status: "completed", Text: "saved",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, ok := agentVisualToolRef(tc.item)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (ref %+v)", ok, tc.wantOK, ref)
			}
			if !ok {
				return
			}
			if ref.Path != tc.wantPath || ref.Title != tc.wantTitle || ref.Mode != tc.wantMode {
				t.Fatalf("ref = %+v, want path %q title %q mode %q", ref, tc.wantPath, tc.wantTitle, tc.wantMode)
			}
		})
	}
}

func TestAgentVisualToolCardStaysVisibleWhenTraceCollapses(t *testing.T) {
	item := &agentchat.RenderItem{
		ID: "tool-1", Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "render_html",
		Completed: true, Status: "completed",
		Text: `{"path":"/tmp/cards/q4.html","title":"Q4"}`,
	}
	if got := agentGroupCollapsedDeliverableItems([]*AgentRenderItem{item}); len(got) != 1 || got[0] != item {
		t.Fatalf("running trace deliverables = %v", got)
	}
	sv := &SessionView{}
	seg := AgentTurnSegment{TraceItems: []*AgentRenderItem{item}}
	if got := agentCollapsedDeliverableItems(sv, seg); len(got) != 1 || got[0] != item {
		t.Fatalf("settled trace deliverables = %v", got)
	}
}
