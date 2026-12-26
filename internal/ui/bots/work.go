package bots

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The profile tabs switch between what a Bot is and the sessions it started.
const (
	profileTabInfo = iota
	profileTabSessions
)

func findWorkSession(list []WorkSession, id string) (WorkSession, bool) {
	for _, w := range list {
		if w.ID == id {
			return w, true
		}
	}
	return WorkSession{}, false
}

func workActiveCount(list []WorkSession) int {
	n := 0
	for _, w := range list {
		if w.Running || w.Waiting {
			n++
		}
	}
	return n
}

func workSessionTitle(tx locales.Messages, w WorkSession) string {
	if w.Title != "" {
		return w.Title
	}
	return tx.AgentUntitledSession()
}

func workSessionStatus(tx locales.Messages, p kit.Palette, w WorkSession) (string, ui.Color) {
	switch {
	case w.Running:
		return tx.BotsWorkStatusRunning(), p.Accent
	case w.Waiting:
		return tx.BotsWorkStatusWaiting(), p.Warning
	case w.Failed:
		return tx.BotsWorkStatusFailed(), p.Danger
	default:
		return tx.BotsWorkStatusDone(), p.Tertiary
	}
}

// renderWorkMark is the small mark in front of a session: it moves while the
// session runs, and is a dot while it waits for the user.
func (ctl *Controller) renderWorkMark(c *ui.Context, p kit.Palette, tx locales.Messages, w WorkSession) {
	_, tone := workSessionStatus(tx, p, w)
	ui.Box(c.Key("mark")).Size(markWidth, markWidth).Center().Shrink(0).Children(func() {
		switch {
		case w.Running:
			kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, kit.SidebarStatusSpritePalette(tone), kit.MotionDisabled(ctl.host.Motion(), c))
		case w.Waiting:
			ui.Box(c.Key("dot")).Size(8, 8).Radius(4).Background(tone)
		case w.Failed:
			kit.StatusErrorIcon.DrawView(c, 16, tone, 0, true)
		default:
			kit.AgentSettleCheckIcon.DrawView(c, 17, tone, 0, true)
		}
	})
}

// workNote is a piece of the quiet line under a session's title.
type workNote struct {
	text string
	tone ui.Color
}

// workNotes says where a session belongs, and what its heading and its mark
// leave open: that it failed, and whether it is among the user's sessions.
func workNotes(tx locales.Messages, p kit.Palette, w WorkSession) []workNote {
	var notes []workNote
	if w.ProjectName != "" {
		notes = append(notes, workNote{w.ProjectName, p.Tertiary})
	}
	if w.Failed && !w.Running && !w.Waiting {
		notes = append(notes, workNote{tx.BotsWorkStatusFailed(), p.Danger})
	}
	switch {
	case w.ShowInSessions:
		notes = append(notes, workNote{tx.BotsWorkInSessions(), p.Tertiary})
	case !w.CanMoveToSessions:
		notes = append(notes, workNote{tx.BotWorkBannerInBotWorkspace(), p.Tertiary})
	}
	return notes
}

func renderWorkNotes(c *ui.Context, p kit.Palette, notes []workNote, font float32) {
	if len(notes) == 0 {
		return
	}
	ui.Row(c.Key("notes")).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
		for i, n := range notes {
			if i > 0 {
				ui.Text(c.Key("dot"+strconv.Itoa(i)), "·").FontSize(font).TextColor(p.Tertiary).SingleLine().Shrink(0).Padding(0, 4)
			}
			ui.Text(c.Key(i), n.text).FontSize(font).FontFeatures("tnum").TextColor(n.tone).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

// workSpoken is what a screen reader says after a session's title.
func workSpoken(tx locales.Messages, p kit.Palette, w WorkSession) string {
	status, _ := workSessionStatus(tx, p, w)
	parts := []string{status}
	for _, n := range workNotes(tx, p, w) {
		if n.text != status {
			parts = append(parts, n.text)
		}
	}
	return strings.Join(parts, tx.ListSeparator())
}

// ReleaseWorkPreview stops keeping a sidebar session detail attached without
// closing the detail. Showing the detail again resumes its live preview.
func (ctl *Controller) ReleaseWorkPreview() {
	ctl.syncWorkPreview("")
}

// syncWorkPreview keeps one work session live in the chat runtime while the
// sidebar shows its detail, and releases it when the detail closes.
func (ctl *Controller) syncWorkPreview(sessionID string) {
	if ctl.workPreview == sessionID {
		return
	}
	ctl.workPreview = sessionID
	ctl.host.SetWorkSessionPreview(sessionID)
}

func (ctl *Controller) openWorkDetail(st *pageState, id string) {
	if id == "" {
		return
	}
	if st.workDetailID != id {
		st.workDraft = ""
		st.workInput = ui.Handle{}
	}
	st.profileTab = profileTabSessions
	st.workDetailID = id
	ctl.syncWorkPreview(id)
}

func (ctl *Controller) closeWorkDetail(st *pageState) {
	st.workDetailID = ""
	st.workDraft = ""
	st.workInput = ui.Handle{}
	ctl.syncWorkPreview("")
}

// whenThere does what needs the Bot's computer, or says that it is away.
func (ctl *Controller) whenThere(tx locales.Messages, e agentchat.BotEntry, label string, run func()) {
	if e.Offline {
		ctl.host.QueueToast("error", label, tx.BotsComputerOffline())
		return
	}
	run()
}

func (ctl *Controller) stopWork(tx locales.Messages, e agentchat.BotEntry, w WorkSession) {
	ctl.whenThere(tx, e, tx.BotsWorkStop(), func() { ctl.host.StopWorkSession(w.ID) })
}

// workMove names the way between the user's sessions and the Bot's, whichever
// is open to w.
func workMove(tx locales.Messages, w WorkSession) (label string, icon kit.IconRef) {
	if w.ShowInSessions {
		return tx.BotsWorkMoveToBot(), kit.BotIcon
	}
	return tx.BotsWorkMoveToSessions(), kit.MobileSessionsIcon
}

func (ctl *Controller) moveWork(tx locales.Messages, e agentchat.BotEntry, w WorkSession) {
	label, _ := workMove(tx, w)
	ctl.whenThere(tx, e, label, func() { ctl.host.SetWorkSessionShowInSessions(w.ID, !w.ShowInSessions) })
}

// workSessionMenuItems is what can be done with a session besides looking at it
// here.
func (ctl *Controller) workSessionMenuItems(tx locales.Messages, e agentchat.BotEntry, w WorkSession) []kit.ActionSheetItem {
	item := func(label string, icon kit.IconRef, run func()) kit.ActionSheetItem {
		return kit.ActionSheetItem{Label: label, Icon: &icon, Run: run}
	}
	items := []kit.ActionSheetItem{item(tx.BotsWorkOpenWide(), kit.ExternalOpenIcon, func() { ctl.host.OpenWorkSession(w.ID) })}
	if w.CanMoveToSessions {
		label, icon := workMove(tx, w)
		items = append(items, item(label, icon, func() { ctl.moveWork(tx, e, w) }))
	}
	if w.Running {
		items = append(items, item(tx.BotsWorkStop(), kit.AgentStopIcon, func() { ctl.stopWork(tx, e, w) }))
	}
	return items
}
