//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// A phone reports its own data on its own to the user's own server while
// its app runs (docs/specs/bots.md, 11.5). The server keeps what it reported
// under <StateDir>/bots/<kind>, where every bot of this computer may read it
// when the phone is not in front. Health keeps one file per day; Location,
// Alarms, and Home keep their last snapshot. Each kind also keeps where the
// app stood on the phone at its last report, so a bot can say how to allow
// it, or why the last report is old. Nothing here leaves this computer.

const (
	botReportsDir        = "bots"
	botReportKeepDays    = 90
	botReportMaxDataSize = 256 << 10
	botReportLatestFile  = "latest.json"
	botReportStatusFile  = "status.json"
	botHealthDayLayout   = agentproto.PhoneReportDayLayout
)

var botHealthDayName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\.json$`)

// botReportStore keeps what a phone reported of one kind, under the Kong
// state directory.
type botReportStore struct {
	kind agentproto.PhoneReportKind
	dir  string
}

func (s *Service) reportStore(kind string) *botReportStore {
	k, _ := agentproto.PhoneReportKindOf(kind)
	return newBotReportStore(s.stateDir, k)
}

func newBotReportStore(stateDir string, kind agentproto.PhoneReportKind) *botReportStore {
	return &botReportStore{kind: kind, dir: filepath.Join(stateDir, botReportsDir, kind.Name)}
}

// SavePhoneReport keeps what a phone reported, one file per report. A report
// with data is a day of Health or a snapshot of another kind, and replaces
// the earlier one of the same day; one without says where the app stands on
// that phone, or why its last attempt failed, and stays beside the last good
// report. A reader takes the status as the phone's word only while it is
// newer than the last good report, so two reports saved at once cannot
// contradict each other.
func (s *Service) SavePhoneReport(in agentproto.BotPhoneReport) error {
	kind, ok := agentproto.PhoneReportKindOf(in.Kind)
	if !ok {
		return errors.New("kind must be one of health, location, alarms, home")
	}
	if strings.TrimSpace(in.ClientID) == "" {
		return errors.New("client_id is required")
	}
	if in.ReportedAtMs <= 0 {
		in.ReportedAtMs = s.currentTime().UnixMilli()
	}
	switch in.Access {
	case "", agentproto.DeviceAllowed, agentproto.DeviceAsk, agentproto.DeviceDenied:
	default:
		return errors.New("access must be allowed, ask, denied, or empty")
	}
	if len(in.Data) > botReportMaxDataSize {
		return errors.New("the report is too large")
	}
	st := s.reportStore(kind.Name)
	if kind.Name != agentproto.ReportHealth {
		if strings.TrimSpace(in.Day) != "" {
			return errors.New("only a health report names a day")
		}
		if len(in.Data) > 0 && !jsonObject(in.Data) {
			return errors.New("data must be a JSON object")
		}
		if in.Access != agentproto.DeviceAllowed || len(in.Data) == 0 {
			return st.saveStatus(in)
		}
		if err := st.saveLatest(in); err != nil {
			return err
		}
		return st.prune(s.currentTime())
	}
	day, err := healthReportDay(in.Day)
	if err != nil {
		return err
	}
	if day == "" {
		return st.saveStatus(in)
	}
	var data agentproto.HealthDay
	if len(in.Data) > 0 {
		if err := json.Unmarshal(in.Data, &data); err != nil {
			return errors.New("data must be a JSON object")
		}
		if data.Day != "" && data.Day != day {
			return fmt.Errorf("data is for %s, not %s", data.Day, day)
		}
	}
	data.Day = day
	if in.Access != agentproto.DeviceAllowed || len(in.Data) == 0 {
		// The phone says where Health stands, or why its attempt failed,
		// with no data.
		return st.saveStatus(in)
	}
	if err := st.saveDay(in, data); err != nil {
		return err
	}
	return st.prune(s.currentTime())
}

// jsonObject says whether raw is a JSON object.
func jsonObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}

// healthReportDay returns the day a report is for, or "" for one that only
// says where Health stands.
func healthReportDay(day string) (string, error) {
	day = strings.TrimSpace(day)
	if day == "" {
		return "", nil
	}
	if _, err := time.Parse(botHealthDayLayout, day); err != nil {
		return "", errors.New("day must be yyyy-MM-dd")
	}
	return day, nil
}

// saveDay writes one day, replacing the report that was there.
func (st *botReportStore) saveDay(in agentproto.BotPhoneReport, day agentproto.HealthDay) error {
	in.Day = day.Day
	in.Data, _ = json.Marshal(day)
	return st.write(day.Day+".json", in)
}

// saveLatest writes the last snapshot, replacing the one that was there.
func (st *botReportStore) saveLatest(in agentproto.BotPhoneReport) error {
	return st.write(botReportLatestFile, in)
}

// saveStatus writes where the app stood on the phone at its last report.
func (st *botReportStore) saveStatus(in agentproto.BotPhoneReport) error {
	in.Day, in.Data = "", nil
	return st.write(botReportStatusFile, in)
}

// day returns the phone's last report for one day of Health.
func (st *botReportStore) day(name string) (agentproto.HealthDay, agentproto.BotPhoneReport, bool) {
	if _, err := time.Parse(botHealthDayLayout, name); err != nil {
		return agentproto.HealthDay{}, agentproto.BotPhoneReport{}, false
	}
	var in agentproto.BotPhoneReport
	if err := st.read(name+".json", &in); err != nil || len(in.Data) == 0 {
		return agentproto.HealthDay{}, agentproto.BotPhoneReport{}, false
	}
	var data agentproto.HealthDay
	if err := json.Unmarshal(in.Data, &data); err != nil {
		return agentproto.HealthDay{}, agentproto.BotPhoneReport{}, false
	}
	data.Day = name
	return data, in, true
}

// latest returns the phone's last snapshot of this kind.
func (st *botReportStore) latest() (agentproto.BotPhoneReport, map[string]any, bool) {
	var in agentproto.BotPhoneReport
	if err := st.read(botReportLatestFile, &in); err != nil || len(in.Data) == 0 {
		return agentproto.BotPhoneReport{}, nil, false
	}
	var data map[string]any
	if err := json.Unmarshal(in.Data, &data); err != nil {
		return agentproto.BotPhoneReport{}, nil, false
	}
	return in, data, true
}

// status returns where the app stood on the phone at its last report.
func (st *botReportStore) status() (agentproto.BotPhoneReport, bool) {
	var in agentproto.BotPhoneReport
	if err := st.read(botReportStatusFile, &in); err != nil {
		return agentproto.BotPhoneReport{}, false
	}
	return in, true
}

// dayNames lists the days of Health the phone reported, oldest first.
func (st *botReportStore) dayNames() []string {
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if botHealthDayName.MatchString(name) {
			out = append(out, strings.TrimSuffix(name, ".json"))
		}
	}
	slices.Sort(out)
	return out
}

// botReportTempAge is how long a temporary file of a write may sit before
// prune takes it for one a failed write left. A write in flight is younger,
// so two reports of one kind saved at once never remove each other's file.
const botReportTempAge = time.Hour

// prune drops days older than the store keeps, and temporary files a failed
// write left.
func (st *botReportStore) prune(now time.Time) error {
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	cutoff := now.AddDate(0, 0, -botReportKeepDays).Format(botHealthDayLayout)
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case botHealthDayName.MatchString(name):
			if strings.TrimSuffix(name, ".json") < cutoff {
				_ = os.Remove(filepath.Join(st.dir, name))
			}
		case strings.HasPrefix(name, ".report-"), strings.HasPrefix(name, ".health-"):
			if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > botReportTempAge {
				_ = os.Remove(filepath.Join(st.dir, name))
			}
		}
	}
	return nil
}

func (st *botReportStore) read(name string, v any) error {
	raw, err := os.ReadFile(filepath.Join(st.dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// write keeps one small file, whole: a reader never sees half of it.
func (st *botReportStore) write(name string, v any) error {
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(st.dir, ".report-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(st.dir, name))
}

// phoneCacheAction reports whether a read of an app can come from the
// phone's last report. An action that changes something never can, and
// Health's latest and workouts need the phone itself.
func phoneCacheAction(app, action string) bool {
	switch app {
	case agentproto.DeviceHealth:
		return action == "numbers" || action == "sleep"
	case agentproto.DeviceLocation:
		return action == "where"
	case agentproto.DeviceAlarms, agentproto.DeviceHome:
		return action == "list"
	}
	return false
}

// phoneReadIsLive says whether a read asks the phone now: one that names a
// device, or one in a turn the user started with the phone in front. Every
// other read comes from the phone's last report on this computer.
func (s *Service) phoneReadIsLive(sessionID string, open []botPresence, in personalAppsArgs) bool {
	if strings.TrimSpace(in.Device) != "" {
		return true
	}
	if !s.TurnUserDirected(sessionID) {
		return false
	}
	for _, p := range open {
		if p.IsPhone() && p.Focused {
			return true
		}
	}
	return false
}

// answerPhoneFromCache answers a read from what the phone reported to this
// computer. It says in every answer that it is the phone's last report and
// when the phone made it, so a bot cannot pass it off as live.
func (s *Service) answerPhoneFromCache(sessionID string, open []botPresence, in personalAppsArgs) (json.RawMessage, error) {
	if in.App == agentproto.DeviceHealth {
		return s.answerHealthFromCache(open, in)
	}
	kind, _ := agentproto.PhoneReportKindOf(in.App)
	return s.answerSnapshotFromCache(kind, open, in)
}

// phoneNotAllowedNote says, from the devices open now, that the user has not
// allowed the app on their phone, so a bot can tell them how to allow it even
// before the phone reported where it stands.
func phoneNotAllowedNote(open []botPresence, app string) string {
	for _, p := range open {
		if !p.IsPhone() {
			continue
		}
		switch p.Apps.Access(app) {
		case agentproto.DeviceAsk:
			return fmt.Sprintf("The user has not allowed %s on %s yet. Ask them to open Kong there and allow it.", app, firstNonEmptyString(p.Device, "their phone"))
		case agentproto.DeviceDenied:
			return fmt.Sprintf("The user turned %s off for Kong on %s. They can change that in the phone's Settings, then Kong.", app, firstNonEmptyString(p.Device, "their phone"))
		}
	}
	return ""
}

// answerSnapshotFromCache answers a read of Location, Alarms, or Home from
// the phone's last snapshot of it. The snapshot's own fields come as a live
// read gives them, with the source, the report time, and a note that says
// which moment the data describes.
func (s *Service) answerSnapshotFromCache(kind agentproto.PhoneReportKind, open []botPresence, in personalAppsArgs) (json.RawMessage, error) {
	st := s.reportStore(kind.Name)
	latest, data, hasLatest := st.latest()
	status, hasStatus := st.status()
	if hasLatest && status.ReportedAtMs < latest.ReportedAtMs {
		hasStatus = false
	}
	now := s.currentTime()
	out := map[string]any{"source": "phone_report"}
	device := latest.Device
	if hasStatus {
		device = status.Device
	}
	var notes []string
	notes = append(notes, s.phoneStatusNotes(kind, status, hasStatus, hasLatest, open, in.App)...)
	if hasLatest {
		for name, value := range data {
			out[name] = value
		}
		reported := s.formatHealthTime(latest.ReportedAtMs)
		age := now.Sub(time.UnixMilli(latest.ReportedAtMs))
		out["reported_at"] = reported
		out["age_seconds"] = int(age.Seconds())
		stale := age > kind.FreshFor
		out["stale"] = stale
		moment := "as the phone read them at " + reported
		if kind.Name == agentproto.DeviceLocation {
			if at, _ := data["at"].(string); at != "" {
				moment = "where the phone was at " + at
			}
		} else if snapshotUnfiltered(in.Args) {
			notes = append(notes, "The report is of the whole list, not filtered as asked; filter it yourself, or ask the phone live for that.")
		}
		if stale {
			notes = append(notes, fmt.Sprintf("That report is %s old, longer than the phone's %s schedule: Kong may be closed on the phone, or the phone off or out of reach.", ageText(age), everyText(kind.Interval)))
		}
		notes = append(notes, "This is what the phone last reported, not a live reading: "+moment+", as it reported at "+reported+". To ask the phone now, name it in device while Kong is open there.")
	} else {
		out["reported_at"] = nil
		notes = append(notes, fmt.Sprintf("The phone has not reported its %s to this computer yet. It reports every %s while Kong is open on the phone, and at once when it is overdue. To ask the phone now, name it in device while Kong is open there.", kind.Title, everyText(kind.Interval)))
	}
	out["note"] = strings.Join(notes, " ")
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	// The tool answers as it does for a live read: the app's answer as JSON
	// text, with the device that gave it.
	answer := map[string]any{"result": string(raw)}
	if device = strings.TrimSpace(device); device != "" {
		answer["device"] = device
	}
	return json.Marshal(answer)
}

// snapshotUnfiltered says whether a read asked for part of a list, which the
// phone's report of the whole list does not hold.
func snapshotUnfiltered(args json.RawMessage) bool {
	var asked map[string]any
	if strings.TrimSpace(string(args)) == "" || json.Unmarshal(args, &asked) != nil {
		return false
	}
	for name := range asked {
		switch name {
		case "limit", "offset":
		default:
			return true
		}
	}
	return false
}

// phoneStatusNotes says what the phone told of the app at its last report:
// that it is not allowed, that the device has none, or that its last attempt
// failed and why.
func (s *Service) phoneStatusNotes(kind agentproto.PhoneReportKind, status agentproto.BotPhoneReport, hasStatus, hasLatest bool, open []botPresence, app string) []string {
	// What an open phone says now comes before what it reported before.
	if note := phoneNotAllowedNote(open, app); note != "" {
		return []string{note}
	}
	if !hasStatus {
		return nil
	}
	switch {
	case status.Access == agentproto.DeviceAsk:
		return []string{"The phone has not allowed " + kind.Title + " yet. Ask the user to open Kong on the phone and allow it; then it reports while its app runs."}
	case status.Access == agentproto.DeviceDenied:
		return []string{"The user turned " + kind.Title + " off for Kong on the phone. They can change that in the phone's Settings, then Kong."}
	case status.Access == "":
		return []string{"The phone said it has no " + kind.Title + " app."}
	case status.Problem != "":
		what := "The phone tried to report " + kind.Title + " at " + s.formatHealthTime(status.ReportedAtMs) + " and could not: " + status.Problem
		if hasLatest {
			what += " What is here is from before that."
		}
		return []string{what}
	}
	return nil
}

// healthCacheArgs are the args of a health read the cache answers.
type healthCacheArgs struct {
	What string `json:"what"`
	From string `json:"from"`
	To   string `json:"to"`
	By   string `json:"by"`
}

// answerHealthFromCache answers a health read from the days the phone
// reported to this computer. It says in every row which day a number is for
// and when the phone reported it, so a bot cannot pass it off as live.
func (s *Service) answerHealthFromCache(open []botPresence, in personalAppsArgs) (json.RawMessage, error) {
	kind, _ := agentproto.PhoneReportKindOf(agentproto.DeviceHealth)
	var args healthCacheArgs
	if raw := strings.TrimSpace(string(in.Args)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
		}
	}
	now := s.currentTime()
	from, to, err := healthDays(args.From, args.To, now)
	if err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	st := s.reportStore(agentproto.DeviceHealth)
	status, hasStatus := st.status()
	var (
		days    []agentproto.HealthDay
		reports []agentproto.BotPhoneReport
		missing []string
	)
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		name := day.Format(botHealthDayLayout)
		if data, report, ok := st.day(name); ok {
			days = append(days, data)
			reports = append(reports, report)
		} else {
			missing = append(missing, name)
		}
	}
	if len(reports) > 0 && status.ReportedAtMs < reports[len(reports)-1].ReportedAtMs {
		hasStatus = false
	}
	// What the phone said of a day goes with it, such as that the user shares
	// only from a day on, or that nothing was recorded.
	dayNotes := map[string]string{}
	for _, data := range days {
		if data.Note != "" {
			dayNotes[data.Day] = data.Note
		}
	}
	out := map[string]any{
		"source":       "phone_report",
		"missing_days": missing,
	}
	if len(dayNotes) > 0 {
		out["day_notes"] = dayNotes
	}
	device, reportedAt := status.Device, status.ReportedAtMs
	if !hasStatus && len(reports) > 0 {
		device, reportedAt = reports[len(reports)-1].Device, reports[len(reports)-1].ReportedAtMs
	}
	if device = strings.TrimSpace(device); device != "" {
		out["device"] = device
	}
	if reportedAt > 0 {
		out["reported_at"] = s.formatHealthTime(reportedAt)
	}

	var notes []string
	notes = append(notes, s.phoneStatusNotes(kind, status, hasStatus, len(days) > 0, open, in.App)...)
	if in.Action == "numbers" {
		names, err := healthMeasureNames(args.What)
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
		}
		if args.By != "" && args.By != "day" {
			return nil, &agentproto.BotInvalidError{Field: "args", Reason: "The phone's report holds days, so ask with by day, or ask the phone for weeks or months."}
		}
		var notReported []string
		for _, name := range names {
			if !slices.Contains(agentproto.HealthBriefMeasures, name) {
				notReported = append(notReported, name)
			}
		}
		rows := make([]map[string]any, 0, len(days))
		for i, data := range days {
			row := map[string]any{"day": data.Day, "reported_at": s.formatHealthTime(reports[i].ReportedAtMs)}
			for _, name := range names {
				if value, ok := data.Numbers[name]; ok {
					row[name] = value
				}
			}
			rows = append(rows, row)
		}
		out["numbers"] = rows
		if len(notReported) > 0 {
			out["not_reported"] = notReported
			notes = append(notes, "The phone does not report "+strings.Join(notReported, ", ")+"; ask for "+pluralHealthMeasure(len(notReported))+" from the phone while it is awake.")
		}
	} else {
		sessions := make([]json.RawMessage, 0)
		for i, data := range days {
			for _, session := range data.Sleep {
				var row map[string]any
				if json.Unmarshal(session, &row) == nil {
					row["reported_at"] = s.formatHealthTime(reports[i].ReportedAtMs)
					if raw, err := json.Marshal(row); err == nil {
						session = raw
					}
				}
				sessions = append(sessions, session)
			}
		}
		out["sleep"] = sessions
	}
	if len(days) == 0 {
		notes = append(notes, "The phone has not reported any of those days to this computer. It reports a day while Kong is open on the phone, and once more shortly after the user leaves it.")
	} else if newest := reports[len(reports)-1].ReportedAtMs; newest > 0 && now.Sub(time.UnixMilli(newest)) > kind.FreshFor {
		// The newest day is old: the phone may not be reporting.
		out["stale"] = true
		notes = append(notes, fmt.Sprintf("The phone's last report of those days was made %s ago, longer than its %s schedule: Kong may be closed on the phone, or the phone off or out of reach.", ageText(now.Sub(time.UnixMilli(newest))), everyText(kind.Interval)))
	}
	if len(missing) > 0 {
		notes = append(notes, "These days have no report, so they are missing here and not guessed: "+strings.Join(missing, ", ")+".")
	}
	if len(days) > 0 {
		notes = append(notes, "This is what the phone last reported, not a live reading: each row says which day it is for and when the phone reported it. Ask for health without a device while the phone is awake for a live reading.")
	}
	out["note"] = strings.Join(notes, " ")
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	// The tool answers as it does for a live read: the app's answer as JSON
	// text, with the device that gave it.
	answer := map[string]any{"result": string(raw)}
	if device != "" {
		answer["device"] = device
	}
	return json.Marshal(answer)
}

// healthDays is the whole days a read asks about, the last seven by default,
// as the health app counts them.
func healthDays(from, to string, now time.Time) (time.Time, time.Time, error) {
	last := now
	if text := strings.TrimSpace(to); text != "" {
		parsed, err := healthDay(text, now.Location())
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("args.to %v", err)
		}
		last = parsed
	}
	last = time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, now.Location())
	first := last.AddDate(0, 0, -6)
	if text := strings.TrimSpace(from); text != "" {
		parsed, err := healthDay(text, now.Location())
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("args.from %v", err)
		}
		first = parsed
	}
	if first.After(last) {
		return time.Time{}, time.Time{}, errors.New("args.to must not be before args.from")
	}
	if last.Sub(first) > 366*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("ask for one year at most")
	}
	return first, last, nil
}

// healthDay reads a day a bot wrote, as a day or as a time in it.
func healthDay(text string, loc *time.Location) (time.Time, error) {
	if day, err := time.ParseInLocation(botHealthDayLayout, text, loc); err == nil {
		return day, nil
	}
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		at = at.In(loc)
		return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, loc), nil
	}
	return time.Time{}, errors.New("must be a date such as 2027-01-31, or a time such as 2027-01-31T09:00")
}

// healthMeasureNames reads args.what, one or more of the health app's names.
func healthMeasureNames(what string) ([]string, error) {
	var names []string
	for _, name := range strings.FieldsFunc(what, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("args.what is missing. Use one or more of: " + strings.Join(agentproto.HealthMeasures, ", ") + ".")
	}
	for _, name := range names {
		if !slices.Contains(agentproto.HealthMeasures, name) {
			return nil, fmt.Errorf("there is no %q. Use: %s", name, strings.Join(agentproto.HealthMeasures, ", "))
		}
	}
	return names, nil
}

// formatHealthTime says when a report was made, in this computer's time.
func (s *Service) formatHealthTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).In(s.currentTime().Location()).Format(time.RFC3339)
}

// ageText says how long ago, in whole minutes or hours.
func ageText(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	return fmt.Sprintf("%d hours", int(d.Hours()))
}

// everyText says an interval as a bot reads it.
func everyText(d time.Duration) string {
	return fmt.Sprintf("%d minute", int(d.Minutes()))
}

func pluralHealthMeasure(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// botPhoneNote says what the phone reported to this computer, one line per
// kind, so a bot knows the cache exists and how old it is.
func (s *Service) botPhoneNote() []string {
	var out []string
	for _, k := range agentproto.PhoneReportKinds {
		out = append(out, "- "+k.Title+": "+s.phoneKindNote(k))
	}
	return out
}

func (s *Service) phoneKindNote(k agentproto.PhoneReportKind) string {
	st := s.reportStore(k.Name)
	status, hasStatus := st.status()
	if k.Name == agentproto.DeviceHealth {
		if days := st.dayNames(); len(days) > 0 {
			_, report, _ := st.day(days[len(days)-1])
			line := "days " + days[0] + " to " + days[len(days)-1] + " from " + firstNonEmptyString(report.Device, "the phone") +
				", last reported " + s.formatHealthTime(report.ReportedAtMs)
			if s.reportStale(report.ReportedAtMs, k) {
				line += ", which is older than its " + everyText(k.Interval) + " schedule"
			}
			if hasStatus && status.Problem != "" && status.ReportedAtMs > report.ReportedAtMs {
				line += "; a later attempt at " + s.formatHealthTime(status.ReportedAtMs) + " could not: " + status.Problem
			}
			return line + ". numbers and sleep come from it; latest and workouts need the phone."
		}
	} else if latest, _, ok := st.latest(); ok {
		line := "last reported " + s.formatHealthTime(latest.ReportedAtMs) + " from " + firstNonEmptyString(latest.Device, "the phone")
		if s.reportStale(latest.ReportedAtMs, k) {
			line += ", which is older than its " + everyText(k.Interval) + " schedule"
		}
		if hasStatus && status.Problem != "" && status.ReportedAtMs > latest.ReportedAtMs {
			line += "; a later attempt at " + s.formatHealthTime(status.ReportedAtMs) + " could not: " + status.Problem
		}
		return line + "."
	}
	if hasStatus {
		switch {
		case status.Access == agentproto.DeviceAsk:
			return "not allowed on the phone yet; the user allows it there."
		case status.Access == agentproto.DeviceDenied:
			return "turned off for Kong on the phone; the user changes that in the phone's Settings."
		case status.Access == "":
			return "the phone has no " + k.Title + " app."
		case status.Problem != "":
			return "an attempt at " + s.formatHealthTime(status.ReportedAtMs) + " could not: " + status.Problem
		}
	}
	return "nothing reported yet; the phone reports while Kong is open on it."
}

// reportStale says whether a report is older than the phone's schedule.
func (s *Service) reportStale(ms int64, k agentproto.PhoneReportKind) bool {
	return ms > 0 && s.currentTime().Sub(time.UnixMilli(ms)) > k.FreshFor
}
