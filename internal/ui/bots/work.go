package bots

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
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

func workSessionStatus(tx locales.Messages, p kit.Palette, w WorkSession) (string, s.Color) {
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
func renderWorkMark(p kit.Palette, tx locales.Messages, w WorkSession) {
	_, tone := workSessionStatus(tx, p, w)
	ui.Box().Key("mark").Style(s.Width(markWidth), s.Height(markWidth), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		switch {
		case w.Running:
			kit.RenderPixelOrbitSpinner(11, kit.IsDark(), kit.SidebarStatusSpritePalette(tone), kit.MotionContextDisabled())
		case w.Waiting:
			kit.RenderStatusDot(8, tone)
		case w.Failed:
			kit.StatusErrorIcon.DrawView(16, tone, 0, true)
		default:
			kit.AgentSettleCheckIcon.DrawView(17, tone, 0, true)
		}
	})
}

// workNote is a piece of the quiet line under a session's title.
type workNote struct {
	text string
	tone s.Color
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
		notes = append(notes, workNote{tx.HelperInList(), p.Tertiary})
	case !w.MayShowInList:
		notes = append(notes, workNote{tx.BotWorkBannerInBotWorkspace(), p.Tertiary})
	}
	return notes
}

func renderWorkNotes(p kit.Palette, notes []workNote, font float32) {
	if len(notes) == 0 {
		return
	}
	ui.Row().Key("notes").Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center)).Children(func() {
		for i, n := range notes {
			if i > 0 {
				ui.Text("·").Key("dot"+strconv.Itoa(i)).Style(s.FontSize(font), s.TextColor(p.Tertiary), s.SingleLine(true), s.NoShrink(true), s.Padding(0, 4))
			}
			ui.Text(n.text).Key(i).Style(s.FontSize(font), s.FontFeatures("tnum"), s.TextColor(n.tone), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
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

// followWork keeps the work session that shows live, and leaves one that is gone.
func (v *profile) followWork() {
	st, shown := v.st, ""
	if at := st.spot(); at.showsWork() {
		e := v.bot()
		if _, ok := findWorkSession(v.ctl.host.BotWorkSessions(e.ServerID, e.ID), at.work); ok {
			shown = at.work
		} else {
			st.workDetailID, st.workDraft = "", ""
		}
	}
	v.ctl.syncWorkPreview(shown)
}

func (ctl *Controller) openWorkDetail(st *pageState, id string) {
	if id == "" {
		return
	}
	if st.workDetailID != id {
		st.workDraft = ""
	}
	st.profileTab = profileTabSessions
	st.workDetailID = id
	ctl.syncWorkPreview(id)
}

func (ctl *Controller) closeWorkDetail(st *pageState) {
	st.workDetailID, st.workDraft = "", ""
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

// workMove names what takes w into the user's list, or back out of it,
// whichever is open to it.
func workMove(tx locales.Messages, w WorkSession) (label string, icon kit.IconRef) {
	if w.ShowInSessions {
		return tx.HelperTakeOutOfList(), kit.AgentListMinusIcon
	}
	return tx.HelperShowInList(), kit.AgentListPlusIcon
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
	if w.MayShowInList {
		label, icon := workMove(tx, w)
		items = append(items, item(label, icon, func() { ctl.moveWork(tx, e, w) }))
	}
	if w.Running {
		items = append(items, item(tx.BotsWorkStop(), kit.AgentStopIcon, func() { ctl.stopWork(tx, e, w) }))
	}
	return items
}
