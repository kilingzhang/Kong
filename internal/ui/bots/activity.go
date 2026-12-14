package bots

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// activityDoneLimit caps the Done section.
const activityDoneLimit = 10

// RenderPanelSurface draws a bot's Activity, or its settings, inside the right
// panel of its chat. On a phone the right panel pushes it as a full-screen
// page with its own back button.
func (ctl *Controller) RenderPanelSurface(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		ctl.renderGone(c, p)
		return
	}
	st := ctl.page(e)
	tx := ctl.host.Tx(c)
	ui.Column(c.Key("bot-panel-" + e.ServerID + "-" + e.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		if st.View == ViewSettings {
			ctl.renderSettingsHeader(c, p, tx, st)
		} else {
			ctl.renderActivityHeader(c, p, tx, e, st)
		}
		kit.SettingsRule(c, p)
		ui.Scroll(c.Key("bot-panel-body-" + st.View)).TrackScroll(&st.Scroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 16, 20, 16).Gap(4).Children(func() {
				if st.View == ViewSettings {
					ctl.renderSettings(c, p, tx, e, st)
				} else {
					ctl.renderActivity(c, p, tx, e, st)
				}
			})
		})
	})
}

func (ctl *Controller) renderGone(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	ui.Column(c.Key("bot-page-gone")).Grow(1).FillWidth().Padding(32, 20).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, tx.BotsGone()).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
	})
}

func (ctl *Controller) renderActivityHeader(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	t := c.Theme()
	line := kit.BotLineFromView(e.BotView, e.Offline)
	ui.Row(c.Key("bot-activity-header")).FillWidth().Padding(14, 12, 12, 16).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(40, 40).Radius(10).Center().Shrink(0).Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.07)).Children(func() {
			kit.RenderPixelBotAvatar(c, e.AvatarSeed, 28, t.Dark, p, e.Offline || !e.Enabled)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, e.Name).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ctl.renderStateMark(c, p, e)
				sub := kit.BotStateLabel(tx, line)
				if e.HostLabel != "" {
					sub += " · " + e.HostLabel
				}
				ui.Text(c, sub).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
		gear := kit.SettingsIconButton(c, "bot-activity-settings", p, tx.BotsSettings(), kit.SettingsIcon).
			Tooltip(tx.BotsSettings())
		gear.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			st.View = ViewSettings
			st.Scroll = ui.ScrollState{}
		})
	})
	if e.FilesRecreated {
		ui.Box(c.Key("bot-page-recreated")).FillWidth().Padding(0, 16, 10, 16).Shrink(0).Children(func() {
			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.Warning.Alpha(.10)).Border(1, p.Warning.Alpha(.28)).Children(func() {
				ui.Text(c, tx.BotsFilesRecreated()).FontSize(12).TextColor(p.Text)
			})
		})
	}
}

// renderStateMark is the small dot or loader before the state words.
func (ctl *Controller) renderStateMark(c *ui.Context, p kit.Palette, e agentchat.BotEntry) {
	t := c.Theme()
	colors := kit.SidebarSessionStatusColors(t.Dark)
	tone := p.Muted.Alpha(.7)
	switch {
	case e.Offline || !e.Enabled:
	case e.State == agentproto.BotStateNeedsYou:
		tone = colors.Pending
	case e.State == agentproto.BotStateWorking:
		ui.Box(c).Size(12, 12).Center().Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 10, t.Dark, kit.SidebarStatusSpritePalette(colors.Running), kit.MotionDisabled(ctl.host.Motion(), c))
		})
		return
	default:
		tone = colors.Completed
	}
	ui.Box(c).Size(6, 6).Radius(3).Background(tone).Shrink(0)
}

func sectionTitle(c *ui.Context, p kit.Palette, key, title string) {
	ui.Text(c.Key(key), title).FontSize(11.5).FontWeight(500).TextColor(p.Muted).Margin(12, 2, 4, 2)
}

// renderActivity lists what the bot needs from the user, what it is doing,
// its heartbeat and watch list, what is scheduled, and what it finished.
func (ctl *Controller) renderActivity(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	now := c.Now()
	work := ctl.host.BotWorkSessions(e.ServerID, e.ID)
	var waiting, running, finished []agentproto.Session
	for _, sess := range work {
		switch {
		case sess.PendingCount > 0:
			waiting = append(waiting, sess)
		case sess.HasActiveWork():
			running = append(running, sess)
		default:
			finished = append(finished, sess)
		}
	}
	var needs []agentproto.BotReportSummary
	for _, r := range e.RecentReports {
		if r.Unread && r.Status == agentproto.BotReportNeedsYou {
			needs = append(needs, r)
		}
	}
	if len(needs) > 0 || len(waiting) > 0 {
		sectionTitle(c, p, "bot-activity-needs-title", tx.BotsActivityNeedsYou())
		for _, r := range needs {
			ctl.renderReportRow(c, p, tx, e, r, now)
		}
		for _, sess := range waiting {
			ctl.renderWorkRow(c, p, tx, sess, now)
		}
	}
	chatWorking := !e.Offline && ctl.host.SessionHasActiveWork(e.ChatSessionID)
	if chatWorking || len(running) > 0 {
		sectionTitle(c, p, "bot-activity-running-title", tx.BotsActivityRunning())
		if chatWorking {
			ctl.renderChatWorkingRow(c, p, tx, e)
		}
		for _, sess := range running {
			ctl.renderWorkRow(c, p, tx, sess, now)
		}
	}
	tasks, timeZone := ctl.host.BotRoutines(e.ServerID, e.ID)
	r := botRoutines{timeZone: timeZone, now: now}
	r.heartbeat, r.others = splitHeartbeat(tasks, e.HeartbeatTaskID)
	ctl.renderHeartbeat(c, p, tx, e, st, r)
	sectionTitle(c, p, "bot-activity-scheduled-title", tx.BotsActivityScheduled())
	ctl.renderRoutines(c, p, tx, e, st, r)

	type doneRow struct {
		at     int64
		report *agentproto.BotReportSummary
		sess   *agentproto.Session
	}
	var done []doneRow
	for i := range e.RecentReports {
		r := &e.RecentReports[i]
		if r.Unread && r.Status == agentproto.BotReportNeedsYou {
			continue
		}
		done = append(done, doneRow{at: r.AtMs, report: r})
	}
	for i := range finished {
		s := &finished[i]
		done = append(done, doneRow{at: max(s.UpdatedAt, s.CreatedAt), sess: s})
	}
	slices.SortStableFunc(done, func(x, y doneRow) int { return cmp.Compare(y.at, x.at) })
	if len(done) > activityDoneLimit {
		done = done[:activityDoneLimit]
	}
	if len(done) > 0 {
		sectionTitle(c, p, "bot-activity-done-title", tx.BotsActivityDone())
		for _, d := range done {
			if d.report != nil {
				ctl.renderReportRow(c, p, tx, e, *d.report, now)
			} else {
				ctl.renderWorkRow(c, p, tx, *d.sess, now)
			}
		}
	}
}

// leadSlot is the mark column every Activity row starts with, so the text
// of reports, work, and routines lines up.
func leadSlot(c *ui.Context, mark func()) {
	ui.Box(c).Size(14, 14).Center().Shrink(0).Children(mark)
}

func activityRow(c *ui.Context, ctl *Controller, p kit.Palette, key, label, desc string) ui.Element {
	row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(ctl.host.TouchControlSize(c, 40)).
		Radius(8).Padding(6, 8).Gap(10).AlignItems(ui.Center).Label(label).Description(desc)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	return row
}

func (ctl *Controller) renderReportRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, r agentproto.BotReportSummary, now time.Time) {
	t := c.Theme()
	colors := kit.SidebarSessionStatusColors(t.Dark)
	headline := strings.TrimSpace(r.Headline)
	mark := colors.Completed
	switch r.Status {
	case agentproto.BotReportNeedsYou:
		mark = colors.Pending
	case agentproto.BotReportNothing:
		// The time is on the line under it.
		headline = tx.BotsNothingNew()
		mark = p.Muted.Alpha(.6)
	}
	meta := kit.FormatShortTimestamp(r.AtMs, now)
	if title := strings.TrimSpace(citation.PromptDisplayText(r.RoutineTitle)); title != "" {
		meta = title + " · " + meta
	}
	row := activityRow(c, ctl, p, "bot-report-row-"+r.ID, headline, meta)
	row.Children(func() {
		leadSlot(c, func() { ui.Box(c).Size(6, 6).Radius(3).Background(mark) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			weight := 400
			if r.Unread {
				weight = 600
			}
			ui.Text(c, headline).FontSize(12.5).FontWeight(weight).TextColor(p.Text).MaxLines(2).Ellipsis("…")
			ui.Text(c, meta).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
	})
	chatID := e.ChatSessionID
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.host.OpenSession(chatID)
	})
}

func (ctl *Controller) renderChatWorkingRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	t := c.Theme()
	colors := kit.SidebarSessionStatusColors(t.Dark)
	// The same words as the chat's live row while a routine runs there.
	label, ok := ctl.host.BotChatLiveLabel(tx, e.ChatSessionID)
	if !ok {
		label = tx.BotsWorkingInChat()
	}
	row := activityRow(c, ctl, p, "bot-chat-working-"+e.ID, label, "")
	row.Children(func() {
		leadSlot(c, func() {
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(colors.Running), kit.MotionDisabled(ctl.host.Motion(), c))
		})
		ui.Text(c, label).FontSize(12.5).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
	})
	chatID := e.ChatSessionID
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.host.OpenSession(chatID)
	})
}

// renderWorkRow shows one session the bot started: title, where it runs,
// its age, and the running, waiting, or unread mark the sidebar uses.
func (ctl *Controller) renderWorkRow(c *ui.Context, p kit.Palette, tx locales.Messages, sess agentproto.Session, now time.Time) {
	t := c.Theme()
	colors := kit.SidebarSessionStatusColors(t.Dark)
	title := ctl.host.SessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	meta := ctl.host.SessionMeta(tx, sess)
	row := activityRow(c, ctl, p, "bot-work-"+sess.ID, title, meta)
	sessID := sess.ID
	row.Children(func() {
		leadSlot(c, func() {
			switch {
			case sess.HasActiveWork():
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(colors.Running), kit.MotionDisabled(ctl.host.Motion(), c))
			case sess.PendingCount > 0:
				kit.RenderPixelPendingBeacon(c, 9, t.Dark, kit.SidebarStatusSpritePalette(colors.Pending))
			case sess.HasUnread && sess.Status == "error":
				ui.Box(c).Size(6, 6).Radius(3).Background(colors.Failed)
			default:
				kit.AgentSideChatIcon.DrawView(c, 12, p.Muted, 0, true)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
			if meta != "" {
				ui.Text(c, meta).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})
		ui.Text(c, kit.FormatRelativeAge(tx, now, max(sess.UpdatedAt, sess.CreatedAt))).
			FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
	})
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.host.OpenSession(sessID)
	})
}

// renderRoutines lists the bot's routines other than its heartbeat: name,
// schedule in words, next run, a switch, and a menu with Run now, Edit, and
// Delete. New routines come from asking the bot.
func (ctl *Controller) renderRoutines(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState, r botRoutines) {
	tasks, timeZone, now := r.others, r.timeZone, r.now
	ctl.renderRoutineDeleteConfirm(c, p, tx, e, &st.Routines)
	if len(tasks) == 0 {
		formNote(c, p, tx.BotsRoutinesEmpty(e.Name))
		return
	}
	for _, task := range tasks {
		ctl.renderRoutineRow(c, p, e, &st.Routines, task, timeZone, now)
	}
	ui.Text(c.Key("bot-routines-ask"), tx.BotsActivityAskToSchedule(e.Name)).FontSize(11.5).TextColor(p.Muted).Margin(4, 2, 0, 2)
}

func (ctl *Controller) renderRoutineRow(c *ui.Context, p kit.Palette, e agentchat.BotEntry, st *RoutinesState, task agentproto.ScheduledTask, timeZone string, now time.Time) {
	tx := ctl.host.Tx(c)
	busy := st.Busy[task.ID] || e.Offline
	title := citation.PromptDisplayText(task.Title)
	schedule := routineScheduleLabel(tx, task, timeZone)
	state := ""
	switch {
	case !task.Enabled:
		state = tx.SchedTaskStatusPaused()
	case !e.Enabled:
		state = tx.BotsStatePaused()
	case task.NextRunAt != "":
		state = tx.SchedTaskNextRunFmt(kit.FormatScheduledRelativeTime(tx, routineNextRunAt(task, e.QuietHours, timeZone), now))
	}
	meta := schedule
	if state != "" {
		meta += " · " + state
	}
	ui.Row(c.Key("bot-routine-"+task.ID)).FillWidth().Padding(6, 4, 6, 8).Gap(10).AlignItems(ui.Center).Children(func() {
		leadSlot(c, func() {
			ring := p.Muted.Alpha(.55)
			if task.Enabled && e.Enabled {
				ring = p.Text.Alpha(.55)
			}
			ui.Box(c).Size(7, 7).Radius(3.5).Border(1.25, ring)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Text(c, meta).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).MaxLines(2).Ellipsis("…")
			if task.LastRunError != "" {
				ui.Text(c, task.LastRunError).FontSize(11).TextColor(p.Danger).MaxLines(2).Ellipsis("…").Selectable()
			}
		})
		more := kit.SettingsIconButton(c, "bot-routine-more-"+task.ID, p, tx.BotsRoutineActions(title), kit.RDMoreIcon).
			Tooltip(tx.BotsRoutineActions(title)).Disabled(busy)
		ctl.attachRoutineMenu(c, p, more, e, st, task, title)
		enabled := task.Enabled
		sw := kit.SettingsSwitchKeyed(c.Key("bot-routine-enable-"+task.ID), &enabled).
			Label(tx.SchedTaskEnableLabelFmt(title)).Disabled(busy)
		sw.OnChange(func() {
			next := enabled
			st.setBusy(task.ID, true)
			ctl.host.SetRoutineEnabledAsync(e.ServerID, task.ID, next, func(err error) {
				st.setBusy(task.ID, false)
				if err != nil {
					ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
				}
			})
		})
	})
}

func (ctl *Controller) attachRoutineMenu(c *ui.Context, p kit.Palette, btn ui.Element, e agentchat.BotEntry, st *RoutinesState, task agentproto.ScheduledTask, title string) {
	tx := ctl.host.Tx(c)
	ctl.host.AttachAdaptiveMenuButtonLazy(c, p, btn, "bot-routine-menu-"+task.ID, title, func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{
			{Label: tx.SchedTaskRunNowAction(), Run: func() {
				st.setBusy(task.ID, true)
				ctl.host.RunRoutineNowAsync(e.ServerID, task.ID, func(err error) {
					st.setBusy(task.ID, false)
					if err != nil {
						ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
						return
					}
					ctl.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(title), "")
				})
			}},
			{Label: tx.SchedTaskEditAction(), Run: func() {
				ctl.host.OpenRoutineEditor(e.ServerID, e.ID, task)
			}},
			{Separator: true},
			{Label: tx.SchedTaskDeleteAction(), Destructive: true, Run: func() {
				st.DeleteID, st.DeleteTitle, st.DeleteOpen = task.ID, title, true
			}},
		}
	})
}

// routineScheduleLabel says a routine's schedule in words, and that interval
// routines such as the heartbeat pause during quiet hours.
func routineScheduleLabel(tx locales.Messages, task agentproto.ScheduledTask, timeZone string) string {
	if task.Schedule.Type != agentproto.ScheduleTypeInterval {
		return kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, timeZone)
	}
	return tx.BotsIntervalScheduleLabel(everyLabel(tx, task.Schedule.EveryMs))
}

// everyLabel says an interval in whole hours when it is one, as "Every 3
// hours", and in minutes otherwise.
func everyLabel(tx locales.Messages, ms int64) string {
	const hour = int64(time.Hour / time.Millisecond)
	if ms >= hour && ms%hour == 0 {
		return tx.BotsEveryHours(int(ms / hour))
	}
	return tx.BotsEveryMinutes(int(max(ms/60000, 1)))
}

func (ctl *Controller) renderRoutineDeleteConfirm(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *RoutinesState) {
	if !st.DeleteOpen {
		return
	}
	ctl.renderConfirm(c, p, confirmSpec{
		key:         "bot-routine-delete-confirm",
		open:        &st.DeleteOpen,
		title:       tx.SchedTaskDeleteConfirmTitleFmt(st.DeleteTitle),
		desc:        tx.SchedTaskDeleteConfirmDesc(),
		cancelLabel: tx.SchedTaskCancelAction(),
		okLabel:     tx.SchedTaskDeleteAction(),
		danger:      true,
		busy:        st.Deleting,
		onCancel:    func() { st.DeleteOpen = false },
		onConfirm: func() {
			st.Deleting = true
			ctl.host.DeleteRoutineAsync(e.ServerID, st.DeleteID, func(err error) {
				st.Deleting = false
				if err != nil {
					ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
					return
				}
				st.DeleteOpen = false
			})
		},
	})
}

// RenderActivityBody draws a bot's Activity sections without the panel
// header, for the phone Assistant tab.
func (ctl *Controller) RenderActivityBody(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		return
	}
	tx := ctl.host.Tx(c)
	ui.Column(c.Key("bot-activity-inline-" + e.ID)).FillWidth().MinWidth(0).Gap(4).Children(func() {
		ctl.renderActivity(c, p, tx, e, ctl.page(e))
	})
}
