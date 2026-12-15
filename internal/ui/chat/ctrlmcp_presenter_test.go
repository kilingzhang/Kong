package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestControlMCPToolStepLabelsAndActions(t *testing.T) {
	tx := locales.In("zh-Hans")

	cases := []struct {
		name    string
		item    *AgentRenderItem
		running bool
		want    string
	}{
		{
			name: "session_list with count",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp__kong-ctrlmcp__session_list",
				Completed: true, Output: `{"sessions":[],"total":12}`,
			},
			want: tx.CtrlMcpSessionListCountFmt(12),
		},
		{
			name: "session_start named",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_start",
				Completed: true, Output: `{"session_id":"sess-new-1","title":"Fix Parser"}`,
			},
			want: tx.CtrlMcpSessionStartNamedFmt("Fix Parser"),
		},
		{
			name: "session_read export",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_read",
				Completed: true, Query: `{"view":"export","format":"markdown"}`, Output: `{"transcript":"# Demo"}`,
			},
			want: tx.CtrlMcpSessionExportDone(),
		},
		{
			name: "session_update clear context",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_update",
				Completed: true, Query: `{"clear_context":true}`, Output: `{"context_cleared":true}`,
			},
			want: tx.CtrlMcpSessionClearDone(),
		},
		{
			name: "worktree_handoff running",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "worktree_handoff",
				Completed: false,
			},
			running: true,
			want:    tx.CtrlMcpWorktreeHandoffRunning(),
		},
		{
			name: "antigravity hashed tool name and server",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp_34d5132d", ToolName: "mcp_kong-ctrlmcp_34d5132d_session_list",
				Completed: true, Output: `{"sessions":[],"total":5}`,
			},
			want: tx.CtrlMcpSessionListCountFmt(5),
		},
		{
			name: "antigravity mcp fallback server with hashed start tool",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "mcp", ToolName: "mcp_kong-ctrlmcp_a1b2c3d4_session_start",
				Completed: true, Output: `{"session_id":"sess-ag-1","title":"Remote Task"}`,
			},
			want: tx.CtrlMcpSessionStartNamedFmt("Remote Task"),
		},
		{
			// Codex runs kong_api on the direct entry of the same server.
			name: "kong_api find",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "kong_api",
				Completed: true, Query: `{"action":"find","query":"bot"}`, Output: `{"methods":[]}`,
			},
			want: tx.CtrlMcpKongApiFindDone(),
		},
		{
			name: "kong_api change",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "kong_api",
				// Codex keeps the result in Text, cut short when it is long;
				// the method alone says the call changed something.
				Completed: true, Query: `{"action":"call","method":"agent.bots.upsert"}`, Text: `{"changes":true,"method":"agent.bots.upsert","result":{"id":"bot_1",...`,
			},
			want: tx.CtrlMcpKongApiChangedFmt("agent.bots.upsert"),
		},
		{
			name: "kong_api read",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolName: "mcp__kong-ctrlmcp-direct__kong_api",
				Completed: true, Query: `{"action":"call","method":"agent.bots.list"}`, Text: `{"method":"agent.bots.list","changes":false}`,
			},
			want: tx.CtrlMcpKongApiReadFmt("agent.bots.list"),
		},
		{
			name: "kong_api declined",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "kong_api", Status: "failed",
				Completed: true, Query: `{"action":"call","method":"agent.bots.upsert"}`,
			},
			want: tx.CtrlMcpKongApiFailedFmt("agent.bots.upsert"),
		},
		{
			// A bot saves to memory on the direct entry; the step shows what it kept.
			name: "bot_memory save",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory",
				Completed: true, Query: `{"action":"save","kind":"about_you","text":"Lives in  Shanghai."}`,
				Text: `{"saved":{"id":"mem_1","kind":"about_you","text":"Lives in Shanghai."}}`,
			},
			want: tx.CtrlMcpBotMemorySavedFmt("Lives in Shanghai."),
		},
		{
			name: "bot_memory save running",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory",
				Query: `{"action":"save","text":"Lives in Shanghai."}`,
			},
			running: true,
			want:    tx.CtrlMcpBotMemorySaveRunning(),
		},
		{
			name: "bot_memory update",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolName: "mcp__kong-ctrlmcp-direct__bot_memory",
				Completed: true, Query: `{"action":"update","id":"mem_1","text":"Lives in Denver."}`,
			},
			want: tx.CtrlMcpBotMemoryUpdatedFmt("Lives in Denver."),
		},
		{
			// forget names the entry from the result, since its arguments only carry the ID.
			name: "bot_memory forget",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory",
				Completed: true, Query: `{"action":"forget","id":"mem_1"}`, Text: `{"forgot":{"id":"mem_1","text":"On the launch team."}}`,
			},
			want: tx.CtrlMcpBotMemoryForgotFmt("On the launch team."),
		},
		{
			name: "bot_memory forget failed",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory", Status: "failed",
				Completed: true, Query: `{"action":"forget","id":"mem_1"}`,
			},
			want: tx.CtrlMcpBotMemoryForgetRunning(),
		},
		{
			name: "bot_memory search",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory",
				Completed: true, Query: `{"action":"search","query":"budget"}`, Text: `{"entries":[]}`,
			},
			want: tx.CtrlMcpBotMemorySearchedFmt("budget"),
		},
		{
			name: "bot_memory list",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "bot_memory",
				Completed: true, Query: `{"action":"list"}`, Text: `{"entries":[]}`,
			},
			want: tx.CtrlMcpBotMemoryListDone(),
		},
		{
			name: "routine save",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "routine",
				Completed: true, Query: `{"action":"save","routine":{"name":"Morning brief","instruction":"x"}}`,
				Text: `{"routines":[{"id":"rt_1","name":"Morning brief"}]}`,
			},
			want: tx.CtrlMcpBotRoutineSavedFmt("Morning brief"),
		},
		{
			name: "routine pause",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "routine",
				Completed: true, Query: `{"action":"pause","id":"rt_1"}`,
				Text: `{"routines":[{"id":"rt_1","name":"Morning brief"}]}`,
			},
			want: tx.CtrlMcpBotRoutinePausedFmt("Morning brief"),
		},
		{
			name: "routine delete",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "routine",
				Completed: true, Query: `{"action":"delete","id":"rt_1"}`,
				Text: `{"routines":[]}`,
			},
			want: tx.CtrlMcpBotRoutineDeleted(),
		},
		{
			name: "routine list",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "routine",
				Completed: true, Query: `{"action":"list"}`,
				Text: `{"routines":[]}`,
			},
			want: tx.CtrlMcpBotRoutineListDone(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ControlMCPToolStepLabel(tx, tc.item, tc.running)
			if !ok || got != tc.want {
				t.Fatalf("ControlMCPToolStepLabel = (%q, %v), want (%q, true)", got, ok, tc.want)
			}
		})
	}

	remoteItem := &agentchat.RenderItem{
		Kind: "mcp_tool", ToolServer: "kong-ctrlmcp_34d5132d", ToolName: "mcp_kong-ctrlmcp_34d5132d_session_start",
		Completed: true, Output: `{"session_id":"sess-remote-1","server_id":"hostid:peer-2"}`,
	}
	if gotID, _ := ControlMCPStepActions(remoteItem); gotID != kit.QualifyServerEntityID("hostid:peer-2", "sess-remote-1") {
		t.Fatalf("expected server-qualified remote session id, got %q", gotID)
	}
	// Codex runs session_start on the direct entry and keeps the result in Text.
	codexStart := &agentchat.RenderItem{
		Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: "session_start",
		Completed: true, Text: `{"session_id":"sess-codex-3","title":"Fix Parser"}`,
	}
	if gotID, _ := ControlMCPStepActions(codexStart); gotID != "sess-codex-3" {
		t.Fatalf("Codex session_start opens %q, want sess-codex-3", gotID)
	}

	// Verify inline action pills ("Open session" and "Copy transcript") click cleanly.
	var openedID, copiedText string
	startItem := &agentchat.RenderItem{
		Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_start",
		Completed: true, Output: `{"session_id":"sess-created-7","title":"Fix Parser"}`,
	}
	exportItem := &agentchat.RenderItem{
		Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_read",
		Completed: true, Query: `{"view":"export"}`, Output: `{"transcript":"# Exported\nhello"}`,
	}
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("ctrlmcp-actions-harness")).Fill().Padding(12).Gap(8).Background(p.Canvas).Children(func() {
			ui.Row(c.Key("row-start")).AlignItems(ui.Center).Children(func() {
				RenderControlMCPStepActions(c, ControlMCPStepActionsOpts{
					Palette: p, Tones: tones, Tx: tx, ItemKey: "st1", Item: startItem,
					OnOpenSession: func(sid string) { openedID = sid },
				})
			})
			ui.Row(c.Key("row-export")).AlignItems(ui.Center).Children(func() {
				RenderControlMCPStepActions(c, ControlMCPStepActionsOpts{
					Palette: p, Tones: tones, Tx: tx, ItemKey: "ex1", Item: exportItem,
					OnCopyText: func(txt string) { copiedText = txt },
				})
			})
		})
	}, 420, 140)
	tester.Frame()

	if err := tester.Click(tx.SysNotifOpenSession()); err != nil {
		t.Fatalf("click Open session pill failed: %v", err)
	}
	if openedID != "sess-created-7" {
		t.Fatalf("expected openedID=sess-created-7, got %q", openedID)
	}
	if err := tester.Click(tx.CtrlMcpCopyTranscript()); err != nil {
		t.Fatalf("click Copy transcript pill failed: %v", err)
	}
	if copiedText != "# Exported\nhello" {
		t.Fatalf("expected exported transcript copied, got %q", copiedText)
	}
}
