package agentproto

import (
	"encoding/json"
	"time"
)

// A phone's Kong app reports its own data to the user's own server while the
// app runs, so a bot can read the last report when the phone is not in front.
// The server keeps the reports under <StateDir>/bots/<kind>, where the user's
// bots read them through personal_apps. Nothing sends them anywhere else.
//
// One scheduler on the phone serves every kind in PhoneReportKinds. Each kind
// has its own interval and its own last-success time, which the phone keeps on
// disk, so after a relaunch it can tell what is overdue and report it at once.

// The kinds of phone data a phone reports on its own. They are the apps a
// Mac does not have, so the phone is the only one that can report them.
const (
	ReportHealth   = DeviceHealth
	ReportLocation = DeviceLocation
	ReportAlarms   = DeviceAlarms
	ReportHome     = DeviceHome
)

// PhoneReportKind is one kind of phone data and how the phone reports it.
type PhoneReportKind struct {
	// Name is the app's name, as personal_apps takes it.
	Name string
	// Title is the name a note uses, such as Health.
	Title string
	// Action is what the reporter runs on the app to collect one report.
	Action string
	// Interval is how often the phone reports while its app runs.
	Interval time.Duration
	// Least is the shortest time between two attempts, so a failure is not
	// retried in a tight loop.
	Least time.Duration
	// Wait is how long collecting one report may take.
	Wait time.Duration
	// FreshFor is how long a report still counts as current. The server says
	// an older one is stale, since the phone may be closed, off, or away.
	FreshFor time.Duration
}

// PhoneReportKinds lists every kind a phone reports, in the order the user
// sees the apps. Health keeps the day-based reports it had; the others are a
// snapshot of a state, so they go to one file each. The intervals are a
// trade: a bot wants fresh data when the phone is not reachable, while the
// phone should not be asked too often for a reading it may not have changed.
// Location goes stale fastest and one reading is cheap while the app is in
// front, so it reports every 15 minutes like Health. Alarms are a short list
// a bot needs current before it sets or cancels one, so every 15 minutes.
// Home reads each accessory's characteristics, which takes time and battery,
// and its state changes slowly, so every 30 minutes.
var PhoneReportKinds = []PhoneReportKind{
	{Name: ReportHealth, Title: "Health", Action: "report", Interval: 15 * time.Minute, Least: 5 * time.Minute, Wait: 25 * time.Second, FreshFor: 30 * time.Minute},
	{Name: ReportLocation, Title: "Location", Action: "where", Interval: 15 * time.Minute, Least: 5 * time.Minute, Wait: 25 * time.Second, FreshFor: 30 * time.Minute},
	{Name: ReportAlarms, Title: "Alarms", Action: "list", Interval: 15 * time.Minute, Least: 5 * time.Minute, Wait: 20 * time.Second, FreshFor: 30 * time.Minute},
	{Name: ReportHome, Title: "Home", Action: "list", Interval: 30 * time.Minute, Least: 5 * time.Minute, Wait: 40 * time.Second, FreshFor: time.Hour},
}

// PhoneReportKindOf returns the kind of an app's name, or false for an app a
// phone does not report.
func PhoneReportKindOf(app string) (PhoneReportKind, bool) {
	for _, k := range PhoneReportKinds {
		if k.Name == app {
			return k, true
		}
	}
	return PhoneReportKind{}, false
}

// PhoneReportDayLayout is how a report names a day, in the phone's time.
const PhoneReportDayLayout = "2006-01-02"

// HealthDay is one day of a phone's Health data, as the health app's numbers
// and sleep actions return them. Numbers holds each measure by name, as a
// number or as an object with average, lowest, and highest. Note is what the
// health app said of the day, such as that the user shares only from a day
// on, or that nothing was recorded. A health report holds what a health brief
// needs and no more: sleep, resting heart rate, heart rate variability,
// blood oxygen, respiratory rate, steps, and exercise minutes. No workouts,
// no location, nothing else.
type HealthDay struct {
	Day     string                     `json:"day"`
	Numbers map[string]json.RawMessage `json:"numbers,omitempty"`
	Sleep   []json.RawMessage          `json:"sleep,omitempty"`
	Note    string                     `json:"note,omitempty"`
}

// BotPhoneReport is what a phone sends its own server: one report of one
// kind of its data, or where that app stands on the phone when it may not
// read it, or why its last attempt to read it failed. A report with data
// replaces the earlier one of the same kind and day. Kind is one of
// PhoneReportKinds. Day is set for Health only. Access is where the app
// stood. Problem, in English, is for the bot to read.
type BotPhoneReport struct {
	Kind         string          `json:"kind"`
	ClientID     string          `json:"client_id,omitempty"`
	Device       string          `json:"device,omitempty"`
	Platform     string          `json:"platform,omitempty"`
	Day          string          `json:"day,omitempty"`
	ReportedAtMs int64           `json:"reported_at_ms,omitempty"`
	Access       string          `json:"access,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
	Problem      string          `json:"problem,omitempty"`
}

// HealthBriefMeasures are the numbers a phone reports on its own. A read of
// any other measure needs the phone itself.
var HealthBriefMeasures = []string{
	"steps",
	"exercise_minutes",
	"resting_heart_rate_bpm",
	"heart_rate_variability_ms",
	"blood_oxygen_percent",
	"breaths_per_minute",
}

// HealthMeasures are every number the health app reads, by the names its
// numbers and latest actions take in args.what.
var HealthMeasures = []string{
	"steps",
	"walking_running_km",
	"cycling_km",
	"flights_climbed",
	"active_kcal",
	"exercise_minutes",
	"heart_rate_bpm",
	"resting_heart_rate_bpm",
	"heart_rate_variability_ms",
	"blood_oxygen_percent",
	"breaths_per_minute",
	"vo2_max",
	"weight_kg",
	"body_fat_percent",
}
