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
	MaxBotRoutines              = 50
	MaxBotRoutineNameRunes      = 80
	MaxBotRoutineInstruction    = 16 * 1024 // bytes
	MaxBotTriggers              = 8
	MaxBotWatchesPerRoutine     = 3
	MaxBotWatchedPages          = 5 // across all bots
	MaxBotTriggerTextRunes      = 300
	MinBotScheduleEveryMinutes  = 5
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
	case t.TimeOfDay != "":
		return ScheduledTaskSchedule{Type: ScheduleTypeFixedTime, TimeOfDay: t.TimeOfDay, Weekdays: t.Weekdays}
	default:
		return ScheduledTaskSchedule{Type: ScheduleTypeInterval, EveryMs: int64(t.EveryMinutes) * 60_000}
	}
}

// BotRoutine is a saved instruction a bot runs on its own.
type BotRoutine struct {
	ID          string       `json:"id"`
	BotID       string       `json:"bot_id"`
	Name        string       `json:"name"`
	Instruction string       `json:"instruction"`
	Enabled     bool         `json:"enabled"`
	Triggers    []BotTrigger `json:"triggers"`
	CreatedAtMs int64        `json:"created_at_ms"`
	UpdatedAtMs int64        `json:"updated_at_ms"`
}

// Clone returns a deep copy of the routine.
func (r BotRoutine) Clone() BotRoutine {
	r.Triggers = slices.Clone(r.Triggers)
	for i := range r.Triggers {
		r.Triggers[i].Weekdays = slices.Clone(r.Triggers[i].Weekdays)
		r.Triggers[i].Events = slices.Clone(r.Triggers[i].Events)
		r.Triggers[i].AppInput = maps.Clone(r.Triggers[i].AppInput)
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
// otherwise. Absent fields keep their value.
type BotRoutineSaveInput struct {
	ID          string       `json:"id,omitempty"`
	BotID       string       `json:"bot_id,omitempty"`
	Name        *string      `json:"name,omitempty"`
	Instruction *string      `json:"instruction,omitempty"`
	Triggers    []BotTrigger `json:"triggers,omitempty"`
	Enabled     *bool        `json:"enabled,omitempty"`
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

// BotOffer is something a bot proposes: work to do, or a routine to add.
type BotOffer struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`
	Title       string      `json:"title"`
	Detail      string      `json:"detail,omitempty"`
	Routine     *BotRoutine `json:"routine,omitempty"`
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

// Check-in pace.
const (
	DefaultBotCheckInMinutes     = 30
	DefaultBotCheckInIdleMinutes = 120
	MinBotCheckInMinutes         = 5
	MaxBotCheckInMinutes         = 24 * 60
)

// BotCheckIn is how often a bot wakes on its own to go through its
// HEARTBEAT.md. Zero values mean the defaults.
type BotCheckIn struct {
	Off          bool `json:"off,omitempty"`
	EveryMinutes int  `json:"every_minutes,omitempty"` // how often it looks by day whether to wake
	// IdleMinutes is how long it may stay asleep while nothing new happened in
	// the user's sessions. At or under EveryMinutes it wakes at every look.
	// Only the primary bot hears about sessions, so for any other this is how
	// often it wakes.
	IdleMinutes int `json:"idle_minutes,omitempty"`
}

// Every is the time between looks.
func (c BotCheckIn) Every() time.Duration {
	if c.EveryMinutes > 0 {
		return time.Duration(c.EveryMinutes) * time.Minute
	}
	return DefaultBotCheckInMinutes * time.Minute
}

// Idle is the longest the bot sleeps between two wake-ups by day.
func (c BotCheckIn) Idle() time.Duration {
	idle := time.Duration(DefaultBotCheckInIdleMinutes) * time.Minute
	if c.IdleMinutes > 0 {
		idle = time.Duration(c.IdleMinutes) * time.Minute
	}
	return max(idle, c.Every())
}

// ValidateBotCheckIn checks the pace.
func ValidateBotCheckIn(c BotCheckIn) (BotCheckIn, error) {
	for _, f := range []struct {
		name    string
		minutes int
	}{{"check_in.every_minutes", c.EveryMinutes}, {"check_in.idle_minutes", c.IdleMinutes}} {
		if f.minutes != 0 && (f.minutes < MinBotCheckInMinutes || f.minutes > MaxBotCheckInMinutes) {
			return c, &BotInvalidError{Field: f.name, Reason: fmt.Sprintf("use %d to %d, or 0 for the default", MinBotCheckInMinutes, MaxBotCheckInMinutes)}
		}
	}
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
				return bad("every_minutes", fmt.Sprintf("at least %d", MinBotScheduleEveryMinutes))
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
