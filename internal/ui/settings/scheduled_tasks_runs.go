package settings

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The runs of a schedule. The list of sessions shows the newest one, the others
// are here (docs/specs/session-list.md 4).

const (
	scheduleRunsFirst = 5
	scheduleRunsPage  = 20
)

// scheduleRunLine is a run as the editor lists it.
type scheduleRunLine struct {
	id, at string
	// word says what is to be known about it, if anything, and mark is the color
	// of its dot.
	word       string
	tone, mark style.Color
}

// runs lists what the task being edited ran, the newest first. The runs of a
// Workflow are on the Workflow's own page.
func (e *editorPen) runs() {
	list, total := live.Two(func() ([]scheduleRunLine, int) {
		if e.draft.EditingID == "" || e.draft.Flow != nil {
			return nil, 0
		}
		sessions, total := e.s.host.ScheduledTaskRuns(e.draft.EditingID, scheduleRunsFirst+scheduleRunsPage*e.ed.RunsMore)
		lines := make([]scheduleRunLine, len(sessions))
		for i := range sessions {
			lines[i] = e.runLine(&sessions[i])
		}
		return lines, total
	})
	ui.Show(func() bool { return total() > 0 }, func() {
		e.field(e.tx.SchedTaskRuns(), func() {
			ui.Column().Style(style.AlignSelf(style.Stretch), style.Margin(0, -8), style.Gap(1)).Children(func() {
				live.Each(list, func(run scheduleRunLine) string { return run.id }, func(_ string, run func() scheduleRunLine) { live.From(run, e.run) })
				live.From(func() int { return total() - len(list()) }, func(more int) {
					if more <= 0 {
						return
					}
					label := e.tx.ShowMoreFmt(min(more, scheduleRunsPage))
					e.runButton("more", label, func() { e.text(label, kit.FontLabel, kit.WeightMedium, e.secondary) }, func() { e.ed.RunsMore++ })
				})
			})
		})
	})
}

func (e *editorPen) runLine(sess *agentproto.Session) scheduleRunLine {
	run := scheduleRunLine{id: sess.ID, at: kit.ChatTime(e.tx, time.UnixMilli(sess.CreatedAt), e.now()), tone: e.tertiary}
	switch status := agentproto.HelperStatus(sess); {
	case sess.PendingCount > 0:
		run.word, run.tone = e.tx.HelperNeedsYou(), e.p.Warning
	case agentproto.IsSubagentActiveStatus(status):
		run.word, run.tone = e.tx.SchedTaskRunStatusRunning(), e.p.Accent
	case status == agentproto.SubagentStatusFailed:
		run.word, run.tone = e.tx.HelperFailed(), e.p.Danger
	}
	run.mark = run.tone
	if run.word == "" && sess.HasUnread {
		run.mark = e.p.Accent
	}
	return run
}

func (e *editorPen) run(run scheduleRunLine) {
	e.runButton(run.id, run.at, func() {
		kit.RenderStatusDot(6, run.mark)
		e.text(run.at, kit.FontBody, kit.WeightRegular, e.p.Text).Style(style.FontFeatures("tnum"), style.Grow(1), style.MinWidth(0))
		if run.word != "" {
			e.text(run.word, kit.FontCaption, kit.WeightMedium, run.tone).Style(style.NoShrink(true))
		}
	}, func() {
		if now, ok := e.s.host.FindSessionAny(run.id); ok && now.ArchivedAt == nil {
			e.s.openScheduledTaskChat(run.id)
			return
		}
		// An archived run comes back until it settles again.
		e.s.host.OpenArchivedSession(run.id, func() { e.s.openScheduledTaskChat(run.id) })
	})
}

func (e *editorPen) runButton(key, label string, content, press func()) {
	btn := ui.ButtonBase().Key("run-"+key).Label(label).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(kit.WorkspaceControlSize(28)), style.Padding(0, 8), style.Radius(7), style.Gap(8), style.Justify(style.Start),
		kit.Hovered(style.Background(e.p.Hover)), style.Pressed(style.Background(e.p.Pressed))).Children(content)
	kit.BindTouchClick(btn, press)
}
