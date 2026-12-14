package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botRoutines are a bot's routines as Activity shows them: the heartbeat on
// its own, then the others.
type botRoutines struct {
	heartbeat *agentproto.ScheduledTask
	others    []agentproto.ScheduledTask
	timeZone  string
	now       time.Time
}

// routineNextRunAt is when a routine next really runs. The server skips an
// interval routine's ticks inside its bot's quiet hours, so a next tick that
// falls in them moves to the first tick after the window, read in the home
// host's time zone.
func routineNextRunAt(task agentproto.ScheduledTask, quiet agentproto.BotQuietHours, timeZone string) string {
	if task.Schedule.Type != agentproto.ScheduleTypeInterval || task.Schedule.EveryMs <= 0 || !quiet.Enabled {
		return task.NextRunAt
	}
	next, ok := agentproto.ParseScheduledISO(task.NextRunAt)
	if !ok {
		return task.NextRunAt
	}
	loc := time.Local
	if l, err := time.LoadLocation(timeZone); timeZone != "" && err == nil {
		loc = l
	}
	every := time.Duration(max(task.Schedule.EveryMs, int64(time.Minute/time.Millisecond))) * time.Millisecond
	for range int(24*time.Hour/every) + 1 {
		local := next.In(loc)
		if !quiet.Contains(local.Hour()*60 + local.Minute()) {
			return agentproto.FormatScheduledISO(next)
		}
		next = next.Add(every)
	}
	return task.NextRunAt
}

// splitHeartbeat takes the bot's heartbeat out of its routines.
func splitHeartbeat(tasks []agentproto.ScheduledTask, heartbeatID string) (*agentproto.ScheduledTask, []agentproto.ScheduledTask) {
	if heartbeatID == "" {
		return nil, tasks
	}
	rest := make([]agentproto.ScheduledTask, 0, len(tasks))
	var heartbeat *agentproto.ScheduledTask
	for i := range tasks {
		if tasks[i].ID == heartbeatID {
			heartbeat = &tasks[i]
			continue
		}
		rest = append(rest, tasks[i])
	}
	return heartbeat, rest
}

// renderHeartbeat shows what the latest heartbeat did, how often the model
// ran today, and the watch list the heartbeat goes over.
func (ctl *Controller) renderHeartbeat(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState, r botRoutines) {
	if r.heartbeat == nil && len(e.Watch) == 0 {
		return
	}
	sectionTitle(c, p, "bot-activity-heartbeat-title", tx.BotsHeartbeat())
	if r.heartbeat != nil {
		ctl.renderHeartbeatRow(c, p, tx, e, &st.Routines, r)
	}
	sectionTitle(c, p, "bot-activity-watch-title", tx.BotsWatching())
	if len(e.Watch) == 0 {
		formNote(c, p, tx.BotsWatchEmpty(e.Name))
		return
	}
	for _, w := range e.Watch {
		ctl.renderWatchRow(c, p, tx, e, &st.Routines, w)
	}
}

func heartbeatLastLabel(tx locales.Messages, e agentchat.BotEntry, now time.Time) string {
	at := e.Heartbeat.LastAtMs
	if at <= 0 {
		return tx.BotsHeartbeatNever()
	}
	when := kit.FormatScheduledRelativeTime(tx, agentproto.FormatScheduledISO(time.UnixMilli(at)), now)
	if e.Heartbeat.LastWoke {
		return tx.BotsHeartbeatLastWoke(when, e.Name)
	}
	return tx.BotsHeartbeatLastQuiet(when)
}

func (ctl *Controller) renderHeartbeatRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *RoutinesState, r botRoutines) {
	task, now := *r.heartbeat, r.now
	busy := st.Busy[task.ID] || e.Offline
	meta := routineScheduleLabel(tx, task, r.timeZone)
	switch {
	case !task.Enabled:
		meta += " · " + tx.SchedTaskStatusPaused()
	case !e.Enabled:
		meta += " · " + tx.BotsStatePaused()
	case task.NextRunAt != "":
		meta += " · " + tx.SchedTaskNextRunFmt(kit.FormatScheduledRelativeTime(tx, routineNextRunAt(task, e.QuietHours, r.timeZone), now))
	}
	ui.Row(c.Key("bot-heartbeat-"+task.ID)).FillWidth().Padding(6, 4, 6, 8).Gap(10).AlignItems(ui.Center).Children(func() {
		leadSlot(c, func() {
			mark := p.Muted.Alpha(.55)
			if task.Enabled && e.Enabled {
				mark = kit.SidebarSessionStatusColors(c.Theme().Dark).Completed
			}
			ui.Box(c).Size(7, 7).Radius(3.5).Background(mark)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, heartbeatLastLabel(tx, e, now)).FontSize(12.5).FontWeight(500).TextColor(p.Text).MaxLines(2).Ellipsis("…")
			ui.Text(c, meta).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).MaxLines(3).Ellipsis("…")
			if hb := e.Heartbeat; hb.ChecksToday > 0 {
				ui.Text(c, tx.BotsHeartbeatToday(hb.ChecksToday, hb.WakesToday)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).MaxLines(2).Ellipsis("…")
			}
			if task.LastRunError != "" {
				ui.Text(c, task.LastRunError).FontSize(11).TextColor(p.Danger).MaxLines(2).Ellipsis("…").Selectable()
			}
		})
		title := tx.BotsHeartbeat()
		more := kit.SettingsIconButton(c, "bot-routine-more-"+task.ID, p, tx.BotsRoutineActions(title), kit.RDMoreIcon).
			Tooltip(tx.BotsRoutineActions(title)).Disabled(busy)
		ctl.host.AttachAdaptiveMenuButtonLazy(c, p, more, "bot-routine-menu-"+task.ID, title, func() []kit.ActionSheetItem {
			return []kit.ActionSheetItem{{Label: tx.SchedTaskRunNowAction(), Run: func() {
				st.setBusy(task.ID, true)
				ctl.host.RunRoutineNowAsync(e.ServerID, task.ID, func(err error) {
					st.setBusy(task.ID, false)
					if err != nil {
						ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
						return
					}
					ctl.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(title), "")
				})
			}}}
		})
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

// watchPaceLabel says when the heartbeat looks at a watch item.
func watchPaceLabel(tx locales.Messages, w agentproto.BotWatchItem) string {
	if w.EveryMinutes > 0 {
		return everyLabel(tx, int64(w.EveryMinutes)*int64(time.Minute/time.Millisecond))
	}
	return tx.BotsWatchOnChange()
}

func (ctl *Controller) renderWatchRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *RoutinesState, w agentproto.BotWatchItem) {
	busy := st.Busy[w.ID] || e.Offline
	ui.Row(c.Key("bot-watch-"+w.ID)).FillWidth().Padding(6, 4, 6, 8).Gap(10).AlignItems(ui.Center).Children(func() {
		leadSlot(c, func() { ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Muted.Alpha(.7)) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, w.Text).FontSize(12.5).TextColor(p.Text).MaxLines(3).Ellipsis("…").Selectable()
			ui.Text(c, watchPaceLabel(tx, w)).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		remove := kit.SettingsIconButton(c, "bot-watch-remove-"+w.ID, p, tx.BotsWatchRemoveItem(w.Text), kit.CloseIcon).
			Tooltip(tx.BotsWatchRemove()).Disabled(busy)
		remove.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			st.setBusy(w.ID, true)
			ctl.host.Bots().RemoveWatchAsync(e.ServerID, e.ID, w.ID, func(err error) {
				st.setBusy(w.ID, false)
				if err != nil {
					ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
				}
			})
		})
	})
}
