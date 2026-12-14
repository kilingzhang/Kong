package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RoutinesState tracks routine rows waiting on the host and the delete
// confirmation.
type RoutinesState struct {
	Busy        map[string]bool
	DeleteOpen  bool
	DeleteID    string
	DeleteTitle string
	Deleting    bool
}

func (st *RoutinesState) setBusy(taskID string, busy bool) {
	if st.Busy == nil {
		st.Busy = make(map[string]bool)
	}
	if busy {
		st.Busy[taskID] = true
	} else {
		delete(st.Busy, taskID)
	}
}

// renderRoutinesTab lists the bot's routines in the scheduled task list
// style. Add routine opens the scheduled task editor preset for this bot.
func (ctl *Controller) renderRoutinesTab(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	tasks, timeZone := ctl.host.BotRoutines(e.ServerID, e.ID)
	ctl.renderRoutineDeleteConfirm(c, p, tx, e, &st.Routines)
	addRoutine := func() {
		ctl.host.TouchHapticSelection(c)
		ctl.host.OpenRoutineEditor(e.ServerID, e.ID, nil)
	}
	if len(tasks) == 0 {
		ui.Column(c.Key("bot-routines-empty")).FillWidth().Padding(28, 12).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.BotsRoutinesEmpty()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(320)
			kit.SettingsPrimaryButton(c, "bot-routines-add", p, tx.BotsAddRoutine()).
				Disabled(e.Offline).OnClick(addRoutine)
		})
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Spacer(c)
		kit.SettingsButton(c, "bot-routines-add", p, tx.BotsAddRoutine()).Disabled(e.Offline).OnClick(addRoutine)
	})
	now := c.Now()
	ui.Column(c.Key("bot-routines-list")).FillWidth().Children(func() {
		for i, task := range tasks {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			ctl.renderRoutineRow(c, routineRowArgs{p: p, tx: tx, e: e, st: &st.Routines, task: task, timeZone: timeZone, now: now})
		}
	})
}

type routineRowArgs struct {
	p        kit.Palette
	tx       locales.Messages
	e        agentchat.BotEntry
	st       *RoutinesState
	task     agentproto.ScheduledTask
	timeZone string
	now      time.Time
}

// renderRoutineRow shows one routine: its name, where it runs, its schedule
// and next run, and the switch, Run now, Edit, and Delete controls.
func (ctl *Controller) renderRoutineRow(c *ui.Context, args routineRowArgs) {
	p, tx, e, st, task, timeZone, now := args.p, args.tx, args.e, args.st, args.task, args.timeZone, args.now
	busy := st.Busy[task.ID] || e.Offline
	title := citation.PromptDisplayText(task.Title)
	where := tx.BotsRoutineInChat()
	if agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID) == agentproto.ScheduledThreadModeNewThread {
		where = tx.BotsRoutineAsWork()
	}
	state := ""
	switch {
	case !task.Enabled:
		state = tx.SchedTaskStatusPaused()
	case !e.Enabled:
		state = tx.BotsRoutineBotOff()
	case task.Schedule.Type == agentproto.ScheduleTypeWebhook:
		state = tx.SchedTaskStatusListening()
	case task.NextRunAt != "":
		state = tx.SchedTaskNextRunFmt(kit.FormatScheduledRelativeTime(tx, task.NextRunAt, now))
	default:
		state = tx.SchedTaskStatusNotScheduled()
	}
	meta := kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, timeZone) + " · " + state
	touch := ctl.host.UseTouchUI(c)
	details := func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				ui.Box(c).Padding(1, 6).Radius(5).Background(p.Text.Alpha(.06)).Shrink(0).Children(func() {
					ui.Text(c, where).FontSize(10.5).TextColor(p.Muted).SingleLine()
				})
			})
			ui.Text(c, meta).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
			if task.LastRunError != "" {
				ui.Text(c, task.LastRunError).FontSize(11.5).TextColor(p.Danger).MaxLines(2).Ellipsis("…").Selectable()
			}
		})
	}
	actions := func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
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
			if task.Schedule.Type != agentproto.ScheduleTypeWebhook {
				run := kit.SettingsIconButton(c, "bot-routine-run-"+task.ID, p, tx.SchedTaskRunNowAction(), kit.WSPlayOutlineIcon).
					Tooltip(tx.SchedTaskRunNowAction()).Disabled(busy)
				run.OnClick(func() {
					st.setBusy(task.ID, true)
					ctl.host.RunRoutineNowAsync(e.ServerID, task.ID, func(err error) {
						st.setBusy(task.ID, false)
						if err != nil {
							ctl.host.QueueToast("error", ctl.host.FormatError(err), "")
							return
						}
						ctl.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(title), "")
					})
				})
			}
			edit := kit.SettingsIconButton(c, "bot-routine-edit-"+task.ID, p, tx.SchedTaskEditAction(), kit.WSEditIcon).
				Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
			edit.OnClick(func() {
				t := task
				ctl.host.OpenRoutineEditor(e.ServerID, e.ID, &t)
			})
			del := kit.SettingsIconButton(c, "bot-routine-delete-"+task.ID, p, tx.SchedTaskDeleteAction(), kit.WSTrashIcon).
				Tooltip(tx.SchedTaskDeleteAction()).Disabled(busy)
			del.OnClick(func() {
				st.DeleteID, st.DeleteTitle, st.DeleteOpen = task.ID, title, true
			})
		})
	}
	if touch {
		ui.Column(c.Key("bot-routine-"+task.ID)).FillWidth().Padding(11, 0).Gap(8).Children(func() {
			ui.Row(c).FillWidth().Children(details)
			ui.Row(c).FillWidth().Justify(ui.End).Children(actions)
		})
		return
	}
	ui.Row(c.Key("bot-routine-"+task.ID)).FillWidth().Padding(11, 0).Gap(12).AlignItems(ui.Center).Children(func() {
		details()
		actions()
	})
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
