package agentproto

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Routine limits.
const (
	MaxBotRoutines           = 50
	MaxBotRoutineNameRunes   = 80
	MaxBotRoutineInstruction = 16 * 1024 // bytes
	MaxBotTriggers           = 8
	MaxBotWatchesPerRoutine  = 3
	MaxBotWatchedPages       = 5 // across all bots
	MaxBotTriggerTextRunes   = 300
	// MinBotScheduleEveryMinutes is how often time alone may start a routine.
	// What has to look more often is a watch or an event of Kong, which Kong
	// checks without a model and which start the routine only on a change.
	MinBotScheduleEveryMinutes  = 60
	MinBotWatchCommandMinutes   = 5
	MinBotWatchPageMinutes      = 15
	DefaultBotWatchEveryMinutes = 10
	MaxBotRoutineRuns           = 20
	MaxBotRunsPerHour           = 300
	MaxBotRoutineRunsPerHour    = 200
	// BotRoutineIDPrefix starts every new routine's ID. A routine moved from
	// an older Kong keeps the ID it had, so its webhook address still works.
	BotRoutineIDPrefix = "rt_"
)

// Trigger types.
const (
	BotTriggerSchedule  = "schedule"
	BotTriggerKongEvent = "kong_event"
	BotTriggerWebhook   = "webhook"
	BotTriggerWatch     = "watch"
)

// Kong events a trigger can wait for.
const (
	BotEventSessionFinished = "session_finished"
	BotEventSessionFailed   = "session_failed"
	BotEventSessionWaiting  = "session_waiting"
	BotEventDeviceOnline    = "device_online"
	BotEventDeviceOffline   = "device_offline"
)

// BotKongEvents lists the Kong events in display order.
var BotKongEvents = []string{BotEventSessionFinished, BotEventSessionFailed, BotEventSessionWaiting, BotEventDeviceOnline, BotEventDeviceOffline}

// BotTrigger is one thing that starts a routine.
type BotTrigger struct {
	ID   string `json:"id,omitempty"`
	Type string `json:"type"` // schedule | kong_event | webhook | watch

	// Schedule: exactly one of EveryMinutes, TimeOfDay, and RunAt. Watch:
	// EveryMinutes is the pace of the checks.
	EveryMinutes int    `json:"every_minutes,omitempty"`
	TimeOfDay    string `json:"time_of_day,omitempty"` // "HH:MM" in the bots' time zone
	Weekdays     []int  `json:"weekdays,omitempty"`    // 0=Sunday..6=Saturday; empty is every day
	Day          int    `json:"day,omitempty"`         // 1..31, instead of weekdays: once a month, or a year with Month
	Month        int    `json:"month,omitempty"`       // 1..12
	RunAt        string `json:"run_at,omitempty"`      // RFC3339, once

	// Kong event: which events, narrowed by session, project, or device name.
	Events  []string `json:"events,omitempty"`
	Session string   `json:"session,omitempty"` // session ID or title
	Project string   `json:"project,omitempty"` // project ID or name
	Device  string   `json:"device,omitempty"`  // computer name

	// Watch: a command, a web page, or an app's answer whose text is
	// compared. Pattern is a regular expression that keeps only the parts
	// worth comparing.
	Command string `json:"command,omitempty"`
	URL     string `json:"url,omitempty"`
	// InBrowser reads URL in the bots' browser, with its sign-ins.
	InBrowser bool   `json:"in_browser,omitempty"`
	Pattern   string `json:"pattern,omitempty"`
	// App, AppAccount, AppTool, and AppInput are the call that asks an app,
	// with a tool that only reads.
	App        string         `json:"app,omitempty"`
	AppAccount string         `json:"app_account,omitempty"`
	AppTool    string         `json:"app_tool,omitempty"`
	AppInput   map[string]any `json:"app_input,omitempty"`

	// Filter narrows an event or a change in plain words, such as "a customer complaint".
	Filter string `json:"filter,omitempty"`
}

// Schedule returns a schedule trigger's timing for NextScheduledRunAt.
func (t BotTrigger) Schedule() ScheduledTaskSchedule {
	switch {
	case t.RunAt != "":
		return ScheduledTaskSchedule{Type: ScheduleTypeOnce, RunAt: t.RunAt}
	case t.TimeOfDay != "" && t.Month > 0:
		return ScheduledTaskSchedule{Type: ScheduleTypeYearly, TimeOfDay: t.TimeOfDay, Month: t.Month, Day: t.Day}
	case t.TimeOfDay != "" && t.Day > 0:
		return ScheduledTaskSchedule{Type: ScheduleTypeMonthly, TimeOfDay: t.TimeOfDay, Day: t.Day}
	case t.TimeOfDay != "":
		return ScheduledTaskSchedule{Type: ScheduleTypeFixedTime, TimeOfDay: t.TimeOfDay, Weekdays: t.Weekdays}
	default:
		return ScheduledTaskSchedule{Type: ScheduleTypeInterval, EveryMs: int64(t.EveryMinutes) * 60_000}
	}
}

func (t BotTrigger) clone() BotTrigger {
	t.Weekdays = slices.Clone(t.Weekdays)
	t.Events = slices.Clone(t.Events)
	t.AppInput = maps.Clone(t.AppInput)
	return t
}

// BotRoutine is a saved instruction a bot runs on its own.
type BotRoutine struct {
	ID          string       `json:"id"`
	BotID       string       `json:"bot_id"`
	Name        string       `json:"name"`
	Instruction string       `json:"instruction"`
	Enabled     bool         `json:"enabled"`
	Triggers    []BotTrigger `json:"triggers"`
	// Flow is the Workflow a run starts in place of a helper, with the
	// instruction as what it is to reach.
	Flow        *BotRoutineFlow `json:"flow,omitempty"`
	CreatedAtMs int64           `json:"created_at_ms"`
	UpdatedAtMs int64           `json:"updated_at_ms"`
}

// BotRoutineFlow is the Workflow that a routine starts. One run is over before
// the next one begins, as with a helper.
type BotRoutineFlow struct {
	Template string `json:"template"`
	Name     string `json:"name,omitempty"`
	// ProjectID is the project its runs work in, and Project what that was
	// called; without one they work in the bot's own folder.
	ProjectID string `json:"project_id,omitempty"`
	Project   string `json:"project,omitempty"`
	// Allowed are the nodes that reach others and may begin without asking.
	Allowed []string `json:"allowed,omitempty"`
}

// Clone returns a copy of f.
func (f *BotRoutineFlow) Clone() *BotRoutineFlow {
	if f == nil {
		return nil
	}
	cp := *f
	cp.Allowed = slices.Clone(f.Allowed)
	return &cp
}

// Clone returns a deep copy of the routine.
func (r BotRoutine) Clone() BotRoutine {
	r.Flow = r.Flow.Clone()
	r.Triggers = slices.Clone(r.Triggers)
	for i := range r.Triggers {
		r.Triggers[i] = r.Triggers[i].clone()
	}
	return r
}

// Run statuses.
const (
	BotRunRunning   = "running"
	BotRunSucceeded = "succeeded"
	BotRunFailed    = "failed"
)

// Why Kong itself failed a run. Any other error is what the engine said.
const (
	BotRunErrLimit   = "Routine run limit reached"
	BotRunErrRestart = "Kong stopped during this run"
	BotRunErrStopped = "The run was stopped"
	BotRunErrMissed  = "Missed: Kong was not running at the time"
	BotRunErrEngine  = "The engine could not start"
	BotRunErrPassed  = "The bot's chat moved on before this run started"
)

// What started a run. The trigger types name the rest.
const BotRunTest = "test"

// BotRoutineRun is one run of a routine.
type BotRoutineRun struct {
	ID           string `json:"id"`
	Cause        string `json:"cause"` // a trigger type, or "test"
	Status       string `json:"status"`
	Error        string `json:"error,omitempty"`
	StartedAtMs  int64  `json:"started_at_ms"`
	FinishedAtMs int64  `json:"finished_at_ms,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	// FlowID is the run of a Workflow that it started.
	FlowID string `json:"flow_id,omitempty"`
}

// BotRoutineView is a routine as the bot list carries it.
type BotRoutineView struct {
	BotRoutine
	Running     bool           `json:"running,omitempty"`
	NextRunAtMs int64          `json:"next_run_at_ms,omitempty"`
	LastRun     *BotRoutineRun `json:"last_run,omitempty"`
	// WatchError says why a watch trigger's latest checks failed.
	WatchError string `json:"watch_error,omitempty"`
}

// BotRoutineDetail is the agent.bots.routines.get result.
type BotRoutineDetail struct {
	BotRoutineView
	Runs    []BotRoutineRun `json:"runs"` // newest first
	Webhook *BotWebhook     `json:"webhook,omitempty"`
}

// BotWebhook is where another service posts to start a routine.
type BotWebhook struct {
	Path string `json:"path"` // on this computer's Kong server, such as "/api/hooks/rt_x"
	Key  string `json:"key"`  // sent as "Authorization: Bearer <key>"
	URL  string `json:"url,omitempty"`
}

// BotRoutineSaveInput creates a routine when ID is empty and updates it
// otherwise. Absent fields keep their value; a flow without a template has the
// runs done by a helper again.
type BotRoutineSaveInput struct {
	ID          string          `json:"id,omitempty"`
	BotID       string          `json:"bot_id,omitempty"`
	Name        *string         `json:"name,omitempty"`
	Instruction *string         `json:"instruction,omitempty"`
	Triggers    []BotTrigger    `json:"triggers,omitempty"`
	Flow        *BotRoutineFlow `json:"flow,omitempty"`
	Enabled     *bool           `json:"enabled,omitempty"`
}

// BotRoutineIDInput names one routine.
type BotRoutineIDInput struct {
	ID string `json:"id"`
}

// BotRoutineEnableInput pauses or resumes a routine.
type BotRoutineEnableInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// Offer kinds and states.
const (
	BotOfferWork    = "work"
	BotOfferRoutine = "routine"

	BotOfferOpen      = "open"
	BotOfferAccepted  = "accepted"
	BotOfferDismissed = "dismissed"

	MaxBotOfferTitleRunes  = 120
	MaxBotOfferDetailRunes = 600
	MaxBotOffers           = 30 // kept per bot
)

// BotOffer is something a bot proposes: work to do, a routine to add, or a
// change to a routine it has.
type BotOffer struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Routine is the routine to add. With an ID it is a change to that one, and
	// holds only what changes.
	Routine *BotRoutine `json:"routine,omitempty"`
	// Was is the routine as it was when the change was offered.
	Was         *BotRoutine `json:"was,omitempty"`
	State       string      `json:"state"`
	CreatedAtMs int64       `json:"created_at_ms"`
	AnsweredMs  int64       `json:"answered_ms,omitempty"`
}

// BotOfferAnswerInput says yes or no to an offer.
type BotOfferAnswerInput struct {
	BotID   string `json:"bot_id"`
	OfferID string `json:"offer_id"`
	Accept  bool   `json:"accept"`
}

// MaxBotCheckInTimes caps how often a bot checks in a day.
const MaxBotCheckInTimes = 12

// DefaultBotCheckInTimes is when a bot checks in on its user.
var DefaultBotCheckInTimes = []string{"09:30", "13:30", "17:30", "21:30"}

// BotCheckIn is when a bot looks after its user on its own.
type BotCheckIn struct {
	Off bool `json:"off,omitempty"`
	// Times are times of day as "HH:MM", in order; none means the default ones.
	Times []string `json:"times,omitempty"`
}

// At lists the times of day the bot checks in.
func (c BotCheckIn) At() []string {
	switch {
	case c.Off:
		return nil
	case len(c.Times) == 0:
		return slices.Clone(DefaultBotCheckInTimes)
	}
	return slices.Clone(c.Times)
}

// LastBefore is the latest check-in time that has come at now, in now's zone,
// and the zero time without one.
func (c BotCheckIn) LastBefore(now time.Time) time.Time {
	var last time.Time
	for _, day := range []int{-1, 0} {
		for _, at := range c.At() {
			t, err := time.Parse("15:04", at)
			if err != nil {
				continue
			}
			when := time.Date(now.Year(), now.Month(), now.Day()+day, t.Hour(), t.Minute(), 0, 0, now.Location())
			if !when.After(now) && when.After(last) {
				last = when
			}
		}
	}
	return last
}

// ValidateBotCheckIn checks the times and puts them in order.
func ValidateBotCheckIn(c BotCheckIn) (BotCheckIn, error) {
	var times []string
	for _, at := range c.Times {
		t, err := time.Parse("15:04", strings.TrimSpace(at))
		if err != nil {
			return c, &BotInvalidError{Field: "check_in.times", Reason: fmt.Sprintf("%q is no time of day; write it like 09:30", at)}
		}
		times = append(times, t.Format("15:04"))
	}
	slices.Sort(times)
	times = slices.Compact(times)
	if len(times) > MaxBotCheckInTimes {
		return c, &BotInvalidError{Field: "check_in.times", Reason: fmt.Sprintf("give at most %d", MaxBotCheckInTimes)}
	}
	c.Times = times
	return c, nil
}

// ValidateBotRoutine normalizes a routine's name, instruction, and triggers.
func ValidateBotRoutine(r BotRoutine) (BotRoutine, error) {
	r = r.Clone()
	r.Name = strings.Join(strings.Fields(r.Name), " ")
	r.Instruction = strings.TrimSpace(r.Instruction)
	switch {
	case r.Name == "":
		return r, &BotInvalidError{Field: "name", Reason: "required"}
	case utf8.RuneCountInString(r.Name) > MaxBotRoutineNameRunes:
		return r, &BotInvalidError{Field: "name", Reason: fmt.Sprintf("at most %d characters", MaxBotRoutineNameRunes)}
	case r.Instruction == "":
		return r, &BotInvalidError{Field: "instruction", Reason: "required"}
	case len(r.Instruction) > MaxBotRoutineInstruction:
		return r, &BotInvalidError{Field: "instruction", Reason: "too long"}
	case len(r.Triggers) == 0:
		return r, &BotInvalidError{Field: "triggers", Reason: "say what starts the routine"}
	case len(r.Triggers) > MaxBotTriggers:
		return r, &BotInvalidError{Field: "triggers", Reason: fmt.Sprintf("at most %d", MaxBotTriggers)}
	}
	watches, webhooks := 0, 0
	for i := range r.Triggers {
		t, err := validateBotTrigger(r.Triggers[i])
		if err != nil {
			return r, err
		}
		r.Triggers[i] = t
		switch t.Type {
		case BotTriggerWatch:
			watches++
		case BotTriggerWebhook:
			webhooks++
		}
	}
	if watches > MaxBotWatchesPerRoutine {
		return r, &BotInvalidError{Field: "triggers", Reason: fmt.Sprintf("at most %d watches in one routine", MaxBotWatchesPerRoutine)}
	}
	if webhooks > 1 {
		return r, &BotInvalidError{Field: "triggers", Reason: "one webhook is enough; it can be used by several services"}
	}
	return r, nil
}

func validateBotTrigger(t BotTrigger) (BotTrigger, error) {
	bad := func(field, reason string) (BotTrigger, error) {
		return t, &BotInvalidError{Field: "trigger " + field, Reason: reason}
	}
	for _, f := range []*string{&t.ID, &t.Type, &t.TimeOfDay, &t.RunAt, &t.Session, &t.Project, &t.Device, &t.Command, &t.URL, &t.Pattern, &t.App, &t.AppAccount, &t.AppTool} {
		*f = strings.TrimSpace(*f)
	}
	t.Filter = strings.Join(strings.Fields(t.Filter), " ")
	if utf8.RuneCountInString(t.Filter) > MaxBotTriggerTextRunes {
		return bad("filter", fmt.Sprintf("at most %d characters", MaxBotTriggerTextRunes))
	}
	clean := BotTrigger{ID: t.ID, Type: t.Type}
	switch t.Type {
	case BotTriggerSchedule:
		set := 0
		if t.EveryMinutes != 0 {
			set++
			if t.EveryMinutes < MinBotScheduleEveryMinutes {
				return bad("every_minutes", fmt.Sprintf("at least %d for a schedule. To look more often, use a watch of what it looks at (a command, a page, or an app) or an event of Kong: Kong checks those without a model, and they start the routine only when something changed", MinBotScheduleEveryMinutes))
			}
			clean.EveryMinutes = t.EveryMinutes
		}
		if t.TimeOfDay != "" {
			set++
			h, m, ok := ParseTimeOfDay(t.TimeOfDay)
			if !ok {
				return bad("time_of_day", "use HH:MM")
			}
			clean.TimeOfDay, clean.Weekdays = FormatTimeOfDay(h, m), NormalizeWeekdays(t.Weekdays)
			if t.Day != 0 || t.Month != 0 {
				kind := ScheduleTypeMonthly
				if t.Month != 0 {
					kind = ScheduleTypeYearly
				}
				if err := ValidateScheduleDate(kind, t.Month, t.Day); err != nil {
					return bad("day", err.Error())
				}
				if len(t.Weekdays) > 0 {
					return bad("day", "use day or weekdays, not both")
				}
				clean.Day, clean.Month = t.Day, t.Month
			}
		} else if t.Day != 0 || t.Month != 0 {
			return bad("day", "set time_of_day too")
		}
		if t.RunAt != "" {
			set++
			at, ok := ParseScheduledISO(t.RunAt)
			if !ok {
				return bad("run_at", "use a date and time with an offset, such as 2027-01-31T09:00:00+01:00")
			}
			clean.RunAt = at.Format(time.RFC3339)
		}
		if set != 1 {
			return bad("schedule", "set exactly one of every_minutes, time_of_day, and run_at")
		}
	case BotTriggerKongEvent:
		for _, e := range t.Events {
			e = strings.TrimSpace(e)
			if !slices.Contains(BotKongEvents, e) {
				return bad("events", "use "+strings.Join(BotKongEvents, ", "))
			}
			if !slices.Contains(clean.Events, e) {
				clean.Events = append(clean.Events, e)
			}
		}
		if len(clean.Events) == 0 {
			return bad("events", "name at least one event")
		}
		clean.Session, clean.Project, clean.Device, clean.Filter = t.Session, t.Project, t.Device, t.Filter
	case BotTriggerWebhook:
		clean.Filter = t.Filter
	case BotTriggerWatch:
		clean.Command, clean.URL, clean.Pattern, clean.Filter, clean.EveryMinutes = t.Command, t.URL, t.Pattern, t.Filter, t.EveryMinutes
		clean.App, clean.AppAccount, clean.AppTool, clean.AppInput = t.App, t.AppAccount, t.AppTool, t.AppInput
		clean.InBrowser = t.InBrowser && t.URL != ""
		least := MinBotWatchCommandMinutes
		sources := 0
		for _, s := range []string{t.Command, t.URL, t.App} {
			if s != "" {
				sources++
			}
		}
		switch {
		case sources != 1:
			return bad("watch", "set one of command, url, and app")
		case t.App != "" && t.AppTool == "":
			return bad("app_tool", "say which of the app's tools to ask")
		case t.URL != "":
			u, err := url.Parse(t.URL)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return bad("url", "use a full http or https address")
			}
			least = MinBotWatchPageMinutes
		}
		if clean.EveryMinutes == 0 {
			clean.EveryMinutes = max(DefaultBotWatchEveryMinutes, least)
		}
		if clean.EveryMinutes < least {
			return bad("every_minutes", fmt.Sprintf("at least %d", least))
		}
		if t.Pattern != "" {
			if _, err := regexp.Compile(t.Pattern); err != nil {
				return bad("pattern", err.Error())
			}
		}
	default:
		return bad("type", "use schedule, kong_event, webhook, or watch")
	}
	return clean, nil
}
