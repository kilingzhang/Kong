package settings

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The runs of a schedule. The list of sessions shows the newest one, the others
// are here (docs/specs/session-list.md 4).

const (
	scheduleRunsFirst = 5
	scheduleRunsPage  = 20
)

// runs lists what the task being edited ran, the newest first. The runs of a
// Workflow are on the Workflow's own page.
func (e *editorPen) runs(c *ui.Context) {
	s, d, tx := e.s, e.draft, e.tx
	if d.EditingID == "" || d.Flow != nil {
		return
	}
	limit := scheduleRunsFirst + scheduleRunsPage*e.ed.RunsMore
	list, total := s.host.ScheduledTaskRuns(d.EditingID, limit)
	if total == 0 {
		return
	}
	e.field(c, tx.SchedTaskRuns(), func() {
		ui.Column(c.Key("runs")).AlignSelf(ui.Stretch).Margin(0, -8).Gap(1).Children(func() {
			for i := range list {
				e.run(c, &list[i])
			}
			if more := total - len(list); more > 0 {
				label := tx.ShowMoreFmt(min(more, scheduleRunsPage))
				e.runLine(c, "more", label, func() { e.text(c, label, kit.FontLabel, kit.WeightMedium, e.secondary) }, func() { e.ed.RunsMore++ })
			}
		})
	})
}

func (e *editorPen) run(c *ui.Context, sess *agentproto.Session) {
	status := agentproto.HelperStatus(sess)
	at, tone := kit.ChatTime(e.tx, time.UnixMilli(sess.CreatedAt), e.now), e.tertiary
	word := ""
	switch {
	case sess.PendingCount > 0:
		word, tone = e.tx.HelperNeedsYou(), e.p.Warning
	case agentproto.IsSubagentActiveStatus(status):
		word, tone = e.tx.SchedTaskRunStatusRunning(), e.p.Accent
	case status == agentproto.SubagentStatusFailed:
		word, tone = e.tx.HelperFailed(), e.p.Danger
	}
	e.runLine(c, sess.ID, at, func() {
		mark := tone
		if word == "" && sess.HasUnread {
			mark = e.p.Accent
		}
		kit.RenderStatusDot(c, 6, mark)
		e.text(c, at, kit.FontBody, kit.WeightRegular, e.p.Text).FontFeatures("tnum").Grow(1).MinWidth(0)
		if word != "" {
			e.text(c, word, kit.FontCaption, kit.WeightMedium, tone).Shrink(0)
		}
	}, func() {
		if now, ok := e.s.host.FindSessionAny(sess.ID); ok && now.ArchivedAt == nil {
			e.s.openScheduledTaskChat(sess.ID)
			return
		}
		// An archived run comes back until it settles again.
		e.s.host.OpenArchivedSession(sess.ID, func() { e.s.openScheduledTaskChat(sess.ID) })
	})
}

func (e *editorPen) runLine(c *ui.Context, key, label string, content, press func()) {
	btn := ui.ButtonBase(c.Key("run-"+key)).Row().FillWidth().MinWidth(0).Height(e.s.host.TouchControlSize(c, 28)).Padding(0, 8).Radius(7).Gap(8).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
	if btn.Pressed() {
		btn.Background(e.p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(e.p.Hover)
	}
	btn.Children(content)
	kit.BindTouchClick(c, btn, press)
}
