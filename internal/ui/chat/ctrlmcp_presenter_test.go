package chat

import (
	"kong/internal/agentproto"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TestSubagentToolIsNotKongs: some agents call their own tool for subagents
// Task.
func TestSubagentToolIsNotKongs(t *testing.T) {
	if _, ok := NormalizeControlMCPToolName("", "Task"); ok {
		t.Error("an agent's own Task tool is taken for Kong's")
	}
}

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
			name: "task made",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong", ToolName: "task",
				Completed: true, Query: `{"action":"create","title":"Start faster"}`, Output: `{"task":"T-3 · studio","done":"made"}`,
			},
			want: tx.CtrlMcpTaskMade("T-3 · studio"),
		},
		{
			name: "task linked with a note",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolName: "mcp__kong__task",
				Completed: true, Query: `{"action":"link","resource":"#12"}`, Output: `{"linked":{"task":"T-3 · studio"},"note":"Its state is not known."}`,
			},
			want: tx.CtrlMcpTaskLinked("T-3 · studio"),
		},
		{
			name: "looked at the screen",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong", ToolName: "remote_control",
				Completed: true, Query: `{"action":"look","reason":"A firewall question"}`,
			},
			want: tx.CtrlMcpScreenLook(),
		},
		{
			name: "clicked on the screen",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolName: "mcp__kong__remote_control",
				Completed: true, Query: `{"action":"click","x":1,"y":2,"reason":"Allow"}`,
			},
			want: tx.CtrlMcpScreenClick(),
		},
		{
			name: "a step on the screen that failed",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong", ToolName: "remote_control", Status: "failed",
				Completed: true, Query: `{"action":"click","x":1,"y":2,"reason":"Allow"}`,
			},
			want: tx.CtrlMcpScreenFailed(),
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
			name: "antigravity eager preview_ui running",
			item: &agentchat.RenderItem{
				Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "mcp_kong-ctrlmcp_06d8a612_preview_ui",
			},
			running: true,
			want:    tx.AgentVisualizeLoading(),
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
					OnCopyTranscript: func() { _, copiedText = ControlMCPStepActions(exportItem) },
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

func TestStepsThatAreTheirPicture(t *testing.T) {
	picture := []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: "/tmp/remote-1.jpg"}}
	for name, c := range map[string]struct {
		item AgentRenderItem
		want bool
	}{
		"an image it looked at":     {AgentRenderItem{Kind: "image_view"}, true},
		"remote control":            {AgentRenderItem{Kind: "mcp_tool", ToolServer: "kong", ToolName: "remote_control", Media: picture}, true},
		"remote control, refused":   {AgentRenderItem{Kind: "mcp_tool", ToolServer: "kong", ToolName: "remote_control"}, false},
		"another tool with a photo": {AgentRenderItem{Kind: "mcp_tool", ToolServer: "maps", ToolName: "photo", Media: picture}, false},
	} {
		if stepIsPicture(&c.item) != c.want {
			t.Errorf("%s: %v", name, !c.want)
		}
	}
}

func TestTaskStepReadsTheAnswer(t *testing.T) {
	step, ok := controlMCPTaskStep(&agentchat.RenderItem{
		Kind: "mcp_tool", ToolServer: "kong", ToolName: "task", Completed: true, Query: `{"action":"create","title":"Start faster","relation":"works_on"}`,
		Output: `{"task":"T-3 · studio","address":"kong://task/hostid:a/i3","done":"made","self":true,"before":"kong://task/hostid:a/i1"}`,
	})
	if want := (TaskStep{Address: "kong://task/hostid:a/i3", Made: true, Self: true, Before: "kong://task/hostid:a/i1"}); !ok || step != want {
		t.Fatalf("read %+v, want %+v", step, want)
	}
	if _, ok := controlMCPTaskStep(&agentchat.RenderItem{Kind: "mcp_tool", ToolServer: "kong", ToolName: "task", Completed: true, Query: `{"action":"find"}`, Output: `{"tasks":[]}`}); ok {
		t.Fatal("a search has no task to open")
	}
}
