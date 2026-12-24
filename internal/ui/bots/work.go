package bots

import (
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

// The filters narrow a Bot's work sessions list.
const (
	workFilterAll = iota
	workFilterActive
	workFilterMoved
)

type workActionStyle int

const (
	workActionQuiet workActionStyle = iota
	workActionAccent
	workActionDanger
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

func workTag(c *ui.Context, p kit.Palette, label string) ui.Element {
	return ui.Row(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.14)).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
	})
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

// workActionButtonOpts describes one work action button.
type workActionButtonOpts struct {
	key         string
	label       string
	style       workActionStyle
	offline     bool
	offlineText string
	onClick     func()
}

// workActionButton is the small text button used on session cards and in the
// session detail actions row.
func (ctl *Controller) workActionButton(c *ui.Context, p kit.Palette, o workActionButtonOpts) ui.Element {
	b := ui.ButtonBase(c.Key(o.key)).Padding(4, 9).Radius(7).Shrink(0).Label(o.label)
	tone := p.Text
	weight := kit.WeightMedium
	switch o.style {
	case workActionAccent:
		tone, weight = p.Accent, kit.WeightStrong
		b.Background(p.Accent.Alpha(.13))
	case workActionDanger:
		tone = p.Danger
		b.Border(1, p.Danger.Alpha(.3))
	default:
		b.Border(1, p.Border)
	}
	if !o.offline {
		switch {
		case b.Pressed():
			switch o.style {
			case workActionAccent:
				b.Background(p.Accent.Alpha(.24))
			case workActionDanger:
				b.Background(p.Danger.Alpha(.16))
			default:
				b.Background(p.Pressed)
			}
		case kit.TouchHover(c, b):
			switch o.style {
			case workActionAccent:
				b.Background(p.Accent.Alpha(.19))
			case workActionDanger:
				b.Background(p.Danger.Alpha(.1))
			default:
				b.Background(p.Hover)
			}
		}
	}
	if o.offline {
		b.Opacity(.5)
	}
	kit.ApplyHoverColorTransition(c, b)
	b.Children(func() {
		ui.Text(c, o.label).FontSize(kit.FontLabel).FontWeight(weight).TextColor(tone).SingleLine()
	})
	b.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		if o.offline && o.offlineText != "" {
			ctl.host.QueueToast("error", o.label, o.offlineText)
			return
		}
		if o.onClick != nil {
			o.onClick()
		}
	})
	return b
}

// renderWorkActions adds the actions for one work session to the current row:
// viewing it here, stopping it, and moving it between Sessions and the Bot.
func (ctl *Controller) renderWorkActions(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, w WorkSession, withView bool, onView func()) {
	offlineText := tx.BotsComputerOffline()
	if withView && onView != nil {
		ctl.workActionButton(c, p, workActionButtonOpts{
			key: "bot-work-act-view-" + w.ID, label: tx.BotsWorkViewHere(), style: workActionQuiet, onClick: onView,
		})
	}
	sid := w.ID
	if w.Running {
		ctl.workActionButton(c, p, workActionButtonOpts{
			key: "bot-work-act-stop-" + sid, label: tx.BotsWorkStop(), style: workActionDanger, offline: e.Offline, offlineText: offlineText,
			onClick: func() {
				ctl.host.StopWorkSession(sid)
			},
		})
	}
	if w.CanMoveToSessions {
		if w.ShowInSessions {
			ctl.workActionButton(c, p, workActionButtonOpts{
				key: "bot-work-act-move-" + sid, label: tx.BotsWorkMoveToBot(), style: workActionQuiet, offline: e.Offline, offlineText: offlineText,
				onClick: func() {
					ctl.host.SetWorkSessionShowInSessions(sid, false)
				},
			})
		} else {
			ctl.workActionButton(c, p, workActionButtonOpts{
				key: "bot-work-act-move-" + sid, label: tx.BotsWorkMoveToSessions(), style: workActionAccent, offline: e.Offline, offlineText: offlineText,
				onClick: func() {
					ctl.host.SetWorkSessionShowInSessions(sid, true)
				},
			})
		}
	} else if !w.ShowInSessions {
		ui.Text(c, tx.BotWorkBannerInBotWorkspace()).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Padding(4, 3)
	}
}

func (ctl *Controller) workSessionMenuItems(tx locales.Messages, w WorkSession) []kit.ActionSheetItem {
	sid := w.ID
	openIc := kit.ExternalOpenIcon
	items := []kit.ActionSheetItem{{
		Label: tx.BotsWorkOpen(),
		Icon:  &openIc,
		Run:   func() { ctl.host.OpenWorkSession(sid) },
	}}
	if w.Running {
		stopIc := kit.AgentStopIcon
		items = append(items, kit.ActionSheetItem{
			Label: tx.BotsWorkStop(),
			Icon:  &stopIc,
			Run:   func() { ctl.host.StopWorkSession(sid) },
		})
	}
	if w.CanMoveToSessions {
		if w.ShowInSessions {
			botIc := kit.BotIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.BotsWorkMoveToBot(),
				Icon:  &botIc,
				Run:   func() { ctl.host.SetWorkSessionShowInSessions(sid, false) },
			})
		} else {
			sessIc := kit.MobileSessionsIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.BotsWorkMoveToSessions(),
				Icon:  &sessIc,
				Run:   func() { ctl.host.SetWorkSessionShowInSessions(sid, true) },
			})
		}
	}
	return items
}
