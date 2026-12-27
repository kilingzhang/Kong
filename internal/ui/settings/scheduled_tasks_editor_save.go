package settings

import (
	"cmp"
	"math"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// draftPart is the part of the editor that something is wrong with.
type draftPart int

const (
	draftElsewhere draftPart = iota // not in a field of its own
	draftTitle
	draftWhen
	draftRules   // which requests run it
	draftRepeats // requests that come again
	draftSignature
	draftPrompt
	draftCheckout
)

// draftProblem is why a draft cannot be saved, without text when it can.
type draftProblem struct {
	part draftPart
	text string
}

// problem is the first thing that is wrong with the draft, from the top.
func (d *ScheduledTaskDraft) problem(tx locales.Messages, now time.Time) draftProblem {
	_, when := d.schedule(tx, now)
	switch {
	case strings.TrimSpace(d.Title) == "":
		return draftProblem{draftTitle, tx.SchedTaskErrTitleRequired()}
	case when.text != "":
		return when
	case strings.TrimSpace(d.Prompt) == "":
		return draftProblem{draftPrompt, tx.SchedTaskErrPromptRequired()}
	case strings.TrimSpace(d.ProjectID) == "":
		return draftProblem{draftElsewhere, tx.SchedTaskErrProjectRequired()}
	case d.WorkspaceMode == agentproto.ScheduledWorkspaceExistingWorktree && strings.TrimSpace(d.CheckoutPath) == "":
		return draftProblem{draftCheckout, tx.SchedTaskErrCheckoutRequired()}
	}
	return draftProblem{}
}

// schedule is when the draft runs, or what is wrong with that.
func (d *ScheduledTaskDraft) schedule(tx locales.Messages, now time.Time) (agentproto.ScheduledTaskUpsertSchedule, draftProblem) {
	bad := func(text string) (agentproto.ScheduledTaskUpsertSchedule, draftProblem) {
		return agentproto.ScheduledTaskUpsertSchedule{}, draftProblem{draftWhen, text}
	}
	sched := agentproto.ScheduledTaskUpsertSchedule{Type: d.scheduleType()}
	clock := d.TimeOfDay
	if sched.Type == agentproto.ScheduleTypeOnce {
		clock = d.OnceTime
	}
	h, minute, clockOK := agentproto.ParseTimeOfDay(clock)
	switch sched.Type {
	case agentproto.ScheduleTypeInterval:
		mins, err := strconv.ParseFloat(strings.TrimSpace(d.IntervalMinutes), 64)
		if err != nil || math.IsNaN(mins) || mins < 1 {
			return bad(tx.SchedTaskErrIntervalInvalid())
		}
		sched.EveryMs = int64(math.Round(mins * 60_000))
		return sched, draftProblem{}
	case agentproto.ScheduleTypeWebhook:
		return d.webhook(tx, sched)
	}
	if !clockOK {
		return bad(tx.SchedTaskErrTimeInvalid())
	}
	switch sched.Type {
	case agentproto.ScheduleTypeOnce:
		year, month, day := d.Once.Numbers()
		at := time.Date(year, month, day, h, minute, 0, 0, time.Local)
		sched.RunAt = agentproto.FormatScheduledISO(at)
		saved, ok := agentproto.ParseScheduledISO(d.saved.runAtISO)
		same := ok && saved.Truncate(time.Minute).Equal(at)
		if same {
			sched.RunAt = d.saved.runAtISO
		}
		// One that ran can be renamed as it is, but not switched on again.
		if d.Enabled && !(same && d.saved.enabled) && !at.After(now) {
			return bad(tx.SchedTaskErrOnceInvalid())
		}
		return sched, draftProblem{}
	case agentproto.ScheduleTypeMonthly, agentproto.ScheduleTypeYearly:
		_, month, day := d.On.Numbers()
		sched.Day = day
		if sched.Type == agentproto.ScheduleTypeYearly {
			sched.Month = int(month)
		}
	default:
		var days []int
		for day, on := range d.Weekdays {
			if on {
				days = append(days, day)
			}
		}
		sched.Weekdays = agentproto.NormalizeWeekdays(days)
	}
	sched.TimeOfDay = agentproto.FormatTimeOfDay(h, minute)
	return sched, draftProblem{}
}

// webhook adds what the requests of a webhook have to be like.
func (d *ScheduledTaskDraft) webhook(tx locales.Messages, sched agentproto.ScheduledTaskUpsertSchedule) (agentproto.ScheduledTaskUpsertSchedule, draftProblem) {
	sched.HasFilters = true
	if text := strings.TrimSpace(d.MaxAgeMinutes); text != "" {
		age, err := strconv.Atoi(text)
		if err != nil || age < 1 || age > agentproto.MaxWebhookDeliveryAgeMinutes {
			return sched, draftProblem{draftRules, tx.SchedTaskErrMaxAgeInvalid()}
		}
		sched.MaxDeliveryAgeMinutes = &age
	}
	for _, rule := range d.Filters {
		f := agentproto.ScheduledTaskWebhookFilter{Path: strings.TrimSpace(rule.Path), Op: rule.Op}
		switch {
		case f.Path == "":
			continue
		case f.Op == agentproto.WebhookFilterOpIn:
			for _, value := range strings.Split(rule.Value, ",") {
				if value = strings.TrimSpace(value); value != "" {
					f.Values = append(f.Values, value)
				}
			}
		case f.Op != agentproto.WebhookFilterOpExists:
			f.Value = rule.Value
		}
		sched.Filters = append(sched.Filters, f)
	}
	dedupe := agentproto.ScheduledTaskWebhookDedupe{ReplayKey: strings.TrimSpace(d.ReplayKey), CoalesceKey: strings.TrimSpace(d.CoalesceKey)}
	if text := strings.TrimSpace(d.CoalesceWindow); text != "" {
		wait, err := strconv.Atoi(text)
		if err != nil || wait < agentproto.MinWebhookCoalesceWindowSeconds || wait > agentproto.MaxWebhookCoalesceWindowSeconds {
			return sched, draftProblem{draftRepeats, tx.SchedTaskErrCoalesceWinInvalid()}
		}
		dedupe.CoalesceWindowSeconds = wait
	}
	if dedupe.ReplayKey != "" || dedupe.CoalesceKey != "" {
		sched.Dedupe = &dedupe
	}
	sched.ClearSignature = !d.SigEnabled
	if d.SigEnabled {
		sched.Signature = &agentproto.ScheduledTaskWebhookSignatureInput{
			Header: strings.TrimSpace(d.SigHeader), Encoding: d.SigEncoding, Prefix: d.SigPrefix, Secret: strings.TrimSpace(d.SigSecret),
		}
	}
	return sched, draftProblem{}
}

// nextRun says when the draft runs and how long that is from now, or what is
// wrong with its time. timeZone is that of the computer that keeps it.
func (d *ScheduledTaskDraft) nextRun(tx locales.Messages, timeZone string, now time.Time) (string, draftProblem) {
	in, bad := d.schedule(tx, now)
	if bad.text != "" {
		return "", bad
	}
	task := agentproto.ScheduledTask{Enabled: d.Enabled, Schedule: agentproto.ScheduledTaskSchedule{
		Type: in.Type, EveryMs: in.EveryMs, TimeOfDay: in.TimeOfDay, Weekdays: in.Weekdays, Day: in.Day, Month: in.Month, RunAt: in.RunAt,
	}}
	switch {
	case d.Enabled && d.saved.enabled && agentproto.IsSameSchedule(d.saved.schedule, task.Schedule):
		task.NextRunAt = d.saved.nextRunAt // saving it does not start the time over
	case d.Enabled:
		there := now
		if loc, err := time.LoadLocation(timeZone); err == nil && timeZone != "" {
			there = now.In(loc)
		}
		if next := agentproto.NextScheduledRunAt(task.Schedule, there); next != nil {
			task.NextRunAt = agentproto.FormatScheduledISO(*next)
		}
	}
	return kit.FormatScheduledTaskScheduleLabel(tx, task.Schedule, kit.ScheduledTaskZone(timeZone, now)) + " · " + kit.ScheduledTaskState(tx, task, timeZone, now), bad
}

func (d *ScheduledTaskDraft) workspace() agentproto.ScheduledTaskWorkspaceStrategy {
	switch d.WorkspaceMode {
	case agentproto.ScheduledWorkspaceWorktree:
		return agentproto.ScheduledTaskWorkspaceStrategy{Type: d.WorkspaceMode, BaseRef: strings.TrimSpace(d.BaseRef), StartFromOrigin: d.StartFromOrigin}
	case agentproto.ScheduledWorkspaceExistingWorktree:
		return agentproto.ScheduledTaskWorkspaceStrategy{Type: d.WorkspaceMode, WorktreePath: strings.TrimSpace(d.CheckoutPath)}
	}
	return agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
}

// submitScheduledTaskEditor saves the draft, or goes to what is wrong with it.
func (s *Controller) submitScheduledTaskEditor(tx locales.Messages) {
	ed := &s.SchedTasks.EditorUI
	d, now := &ed.Draft, time.Now()
	bad := d.problem(tx, now)
	ed.EditorErr, ed.tried = bad.text, bad.text != ""
	if ed.tried {
		ed.goTo = bad.part
		s.host.InvalidateAllWindows()
		return
	}
	sched, _ := d.schedule(tx, now)
	s.saveScheduledTaskUpsert(strings.TrimSpace(d.Title), strings.TrimSpace(d.Prompt), d.workspace(), sched)
}

func (s *Controller) saveScheduledTaskUpsert(title, prompt string, ws agentproto.ScheduledTaskWorkspaceStrategy, sched agentproto.ScheduledTaskUpsertSchedule) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	input := agentproto.ScheduledTaskUpsertInput{
		UseDefaultDevice:   d.EditingID != "" && d.DevicePlacement.Requirements == nil && d.DevicePlacement.Target() == "",
		DeviceRequirements: agentproto.CloneDeviceRequirements(d.DevicePlacement.Requirements),
		UserSelection:      scheduledTaskDeviceSelection(d),
		ID:                 d.EditingID,
		RequireExisting:    d.EditingID != "",
		Title:              title,
		Prompt:             prompt,
		Enabled:            d.Enabled,
		Schedule:           sched,
		ProjectID:          d.ProjectID,
		ProjectHost:        scheduledTaskProjectHost(d),
		SessionID:          d.SessionID,
		UnbindSession:      d.SessionID == "" && d.SavedSessionID != "",
		ThreadMode:         d.ThreadMode,
		WorkspaceStrategy:  ws,
		Engine:             d.Engine,
		Model:              d.Model,
		ReasoningEffort:    d.Effort,
		ServiceTier:        d.ServiceTier,
		RuntimeMode:        d.RuntimeMode,
		CreationSource:     "desktop",
		Issue:              cmp.Or(d.Issue.Clone(), &agentproto.ScheduledIssue{}),
		Flow:               cmp.Or(d.Flow.Clone(), &agentproto.ScheduledFlow{}),
	}
	if !s.host.PlatformDesktop() {
		input.CreationSource = "mobile"
	}

	st.EditorUI.EditorSaving = true
	st.EditorUI.EditorSaveSeq++
	saveSeq := st.EditorUI.EditorSaveSeq
	saveSID := kit.NormalizeServerID(d.ServerID)
	s.host.UpsertScheduledTaskAsync(d.ServerID, input, func(_ agentproto.ScheduledTask, err error) {
		if st.EditorUI.EditorSaveSeq != saveSeq {
			return
		}
		st.EditorUI.EditorSaving = false
		if err != nil {
			if st.EditorUI.EditorOpen && kit.NormalizeServerID(st.EditorUI.Draft.ServerID) == saveSID {
				st.EditorUI.EditorErr = err.Error()
			}
			return
		}
		st.EditorUI.EditorOpen = false
		st.EditorUI.EditorErr = ""
	})
}
