package main

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

func TestAgentTimelineStatusGutter(t *testing.T) {
	a := newApp()
	a.motion = int(motionOff)
	tx := locales.In("zh-Hans")
	sv := &agentSessionView{}
	exitCode := int32(1)
	ok := &agentRenderItem{ID: "ok", Kind: "command", Command: "echo ok", Status: "completed", Completed: true}
	failed := &agentRenderItem{ID: "failed", Kind: "command", Command: "echo failed", Status: "failed", Completed: true, ExitCode: &exitCode}
	background := &agentRenderItem{ID: "bg", Kind: "command", Command: "echo background", Status: "running", Background: true}
	workers := []*agentRenderItem{
		{ID: "done", Kind: "subagent", Subagents: []agentsvc.SubagentStateMeta{{Title: "已完成的子代理", Status: agentsvc.SubagentStatusCompleted}}},
		{ID: "error", Kind: "subagent", Subagents: []agentsvc.SubagentStateMeta{{Title: "失败的子代理", Status: agentsvc.SubagentStatusFailed}}},
		{ID: "live", Kind: "subagent", Subagents: []agentsvc.SubagentStateMeta{{Title: "运行中的子代理", Status: agentsvc.SubagentStatusRunning}}},
	}
	const textX = 32
	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(12, 16, 12, textX).Children(func() {
			for _, item := range []*agentRenderItem{ok, failed, background} {
				a.renderAgentTraceToolStep(c, theme, p, tones, tx, nil, nil, "", sv, "", item, 0, false)
			}
			a.renderAgentTimelineGroup(c, theme, p, tones, tx, nil, "", sv, "", "test", agentTimelineGroup{
				kind: agentTimelineTools, key: "tools", items: []*agentRenderItem{ok, failed},
			}, false, false, 0)
			a.renderAgentSubagentGroup(c, theme, p, tones, tx, nil, "", sv, "test", agentTimelineGroup{
				key: "workers", items: workers,
			}, true)
		})
	}, 520, 260)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "timeline-status-gutter.png", tt)
	}

	img := tt.Image()
	canvas := img.RGBAAt(4, 4)
	for _, row := range []struct {
		label         string
		textX         int
		wantIndicator bool
	}{
		{agentToolStepLabel(tx, "", ok), textX, false},
		{agentToolStepLabel(tx, "", failed), textX, true},
		{agentToolStepLabel(tx, "", background), textX, true},
		{agentToolGroupSummary(tx, "", []*agentRenderItem{ok, failed}), textX, true},
		{tx.AgentSubagentsCount("3"), textX, true},
		{"已完成的子代理", textX + 16, false},
		{"失败的子代理", textX + 16, true},
		{"运行中的子代理", textX + 16, true},
	} {
		bounds, found := tt.Find(row.label)
		if !found {
			t.Errorf("timeline row %q missing, texts=%v", row.label, tt.Texts())
			continue
		}
		// Sample near the center of each row, entirely to the left of its text.
		midY := int(bounds.Y + bounds.H/2)
		indicator := false
		for y := midY - 4; y <= midY+4; y++ {
			for x := row.textX - 15; x < row.textX-1; x++ {
				indicator = indicator || img.RGBAAt(x, y) != canvas
			}
		}
		if indicator != row.wantIndicator {
			t.Errorf("row %q indicator in left gutter = %v, want %v", row.label, indicator, row.wantIndicator)
		}
		// The leading glyph must still draw at the regular text start.
		textStarted := false
		for y := midY - 6; y <= midY+6; y++ {
			for x := row.textX; x < row.textX+5; x++ {
				textStarted = textStarted || img.RGBAAt(x, y) != canvas
			}
		}
		if !textStarted {
			t.Errorf("row %q has no text at the shared start x=%d", row.label, row.textX)
		}
	}
}
