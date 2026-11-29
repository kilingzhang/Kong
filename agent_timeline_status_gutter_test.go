package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	companionui "kong/internal/ui/chat/companion"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

func TestAgentTimelineStatusGutter(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("zh-Hans")
	sv := &chat.SessionView{}
	exitCode := int32(1)
	ok := &chat.AgentRenderItem{ID: "ok", Kind: "command", Command: "echo ok", Status: "completed", Completed: true}
	failed := &chat.AgentRenderItem{ID: "failed", Kind: "command", Command: "echo failed", Status: "failed", Completed: true, ExitCode: &exitCode}
	background := &chat.AgentRenderItem{ID: "bg", Kind: "command", Command: "echo background", Status: "running", Background: true}
	liveTool := &chat.AgentRenderItem{ID: "live-cmd", Kind: "command", Command: "echo live", Status: "running", Completed: false}
	workers := []*chat.AgentRenderItem{
		{ID: "done", Kind: "subagent", Subagents: []agentproto.SubagentStateMeta{{Title: "已完成的子代理", Status: agentproto.SubagentStatusCompleted}}},
		{ID: "error", Kind: "subagent", Subagents: []agentproto.SubagentStateMeta{{Title: "失败的子代理", Status: agentproto.SubagentStatusFailed}}},
		{ID: "live", Kind: "subagent", Subagents: []agentproto.SubagentStateMeta{{Title: "运行中的子代理", Status: agentproto.SubagentStatusRunning}}},
	}
	const textX = 32
	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(12, 16, 12, textX).Children(func() {
			for _, item := range []*chat.AgentRenderItem{ok, failed, background, liveTool} {
				a.chatCtrl().RenderAgentTraceToolStep(c, chat.AgentTraceToolStepArgs{T: theme, P: p, Tones: tones, Tx: tx, Sv: sv, Item: item})
			}
			a.chatCtrl().RenderAgentTimelineGroup(c, chat.AgentTimelineTraceCtx{T: theme, P: p, Tones: tones, Tx: tx, Sv: sv, TraceKey: "test"}, chat.AgentTimelineGroup{
				Kind: chat.AgentTimelineTools, Key: "tools", Items: []*chat.AgentRenderItem{ok, failed},
			}, false, false, 0)
			a.companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, SessionView: sv, TraceKey: "test", GroupKey: "workers", Items: chat.ToCompanionRenderItems(workers), ForceOpen: true})
		})
	}, 520, 300)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "timeline-status-gutter.png", tt)
	}

	img := tt.Image()
	canvas := img.RGBAAt(4, 4)
	for _, row := range []struct {
		label         string
		startX        int
		wantIndicator bool
	}{
		{chat.AgentToolStepLabel(tx, "", ok), textX, false},
		{chat.AgentToolStepLabel(tx, "", failed), textX, true},
		{chat.AgentToolStepLabel(tx, "", background), textX, true},
		{chat.AgentToolStepLabel(tx, "", liveTool), textX, false},
		{chat.AgentToolGroupSummary(tx, "", []*chat.AgentRenderItem{ok, failed}), textX, true},
		{tx.AgentSubagentsCount("3"), textX, false},
		{"已完成的子代理", textX + 16, false},
		{"失败的子代理", textX + 16, true},
		{"运行中的子代理", textX + 16, false},
	} {
		bounds, found := tt.Find(row.label)
		if !found {
			t.Errorf("timeline row %q missing, texts=%v", row.label, tt.Texts())
			continue
		}
		// Sample near the center of each row, entirely to the left of its start edge.
		midY := int(bounds.Y + bounds.H/2)
		indicator := false
		for y := midY - 4; y <= midY+4; y++ {
			for x := row.startX - 15; x < row.startX-1; x++ {
				indicator = indicator || img.RGBAAt(x, y) != canvas
			}
		}
		if indicator != row.wantIndicator {
			t.Errorf("row %q indicator in left gutter = %v, want %v", row.label, indicator, row.wantIndicator)
		}
		// The leading glyph or inline loader must start at the shared start edge.
		started := false
		for y := midY - 6; y <= midY+6; y++ {
			for x := row.startX; x < row.startX+6; x++ {
				started = started || img.RGBAAt(x, y) != canvas
			}
		}
		if !started {
			t.Errorf("row %q has no leading content at the shared start x=%d", row.label, row.startX)
		}
	}

	// Active subagent group's inline loader and label text must align horizontally
	// with an active tool step row (both start their loader at textX and text at the same X).
	liveToolBounds, okTool := tt.Find(chat.AgentToolStepLabel(tx, "", liveTool))
	subGrpBounds, okSubGrp := tt.Find(tx.AgentSubagentsCount("3"))
	if !okTool || !okSubGrp {
		t.Fatalf("missing active alignment bounds: okTool=%v okSubGrp=%v", okTool, okSubGrp)
	}
	firstPaintedX := func(midY, fromX, toX int) int {
		for x := fromX; x < toX; x++ {
			for y := midY - 6; y <= midY+6; y++ {
				if img.RGBAAt(x, y) != canvas {
					return x
				}
			}
		}
		return -1
	}
	toolMidY := int(liveToolBounds.Y + liveToolBounds.H/2)
	subGrpMidY := int(subGrpBounds.Y + subGrpBounds.H/2)
	toolLoaderX := firstPaintedX(toolMidY, textX-4, textX+20)
	subGrpLoaderX := firstPaintedX(subGrpMidY, textX-4, textX+20)
	if toolLoaderX != subGrpLoaderX || toolLoaderX < textX {
		t.Errorf("active loader start X mismatch: tool=%d subagentGroup=%d (want >= %d and equal)", toolLoaderX, subGrpLoaderX, textX)
	}
	// After the 15.5pt inline loader, the label text on both rows starts at the same X.
	toolTextX := firstPaintedX(toolMidY, textX+18, textX+40)
	subGrpTextX := firstPaintedX(subGrpMidY, textX+18, textX+40)
	if diff := toolTextX - subGrpTextX; diff < -1 || diff > 1 {
		t.Errorf("active label text start X mismatch: tool=%d subagentGroup=%d", toolTextX, subGrpTextX)
	}
}
