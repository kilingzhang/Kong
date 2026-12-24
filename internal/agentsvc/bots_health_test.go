//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func phoneTestReport(kind, day string, ms int64, data string) agentproto.BotPhoneReport {
	return agentproto.BotPhoneReport{
		Kind: kind, ClientID: "phone-1", Device: "Ann's iPhone", Platform: "ios",
		Day: day, ReportedAtMs: ms, Access: agentproto.DeviceAllowed, Data: json.RawMessage(data),
	}
}

func snapshotTestReport(kind string, ms int64) agentproto.BotPhoneReport {
	return phoneTestReport(kind, "", ms, fmt.Sprintf(`{"kind":"%s","at":"2026-12-14T09:00:00+08:00"}`, kind))
}

// readPhone makes a personal_apps call and decodes the app's answer.
func readPhone(t *testing.T, e *cardEnv, args string) (map[string]any, string, error) {
	t.Helper()
	out, err := e.svc.HandlePersonalApps(t.Context(), e.bot.ChatSessionID, json.RawMessage(args))
	if err != nil {
		return nil, "", err
	}
	var answer struct {
		Device string `json:"device"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		t.Fatalf("answer = %s: %v", out, err)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(answer.Result), &result); err != nil {
		t.Fatalf("result = %q: %v", answer.Result, err)
	}
	return result, answer.Device, nil
}

func TestPhoneStoreKeepsAndReplacesADay(t *testing.T) {
	e := newCardEnv(t)
	now := e.clock.Now().UnixMilli()
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", now, `{"day":"2026-12-14","numbers":{"steps":100}}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", now+1, `{"day":"2026-12-14","numbers":{"steps":200}}`)); err != nil {
		t.Fatal(err)
	}
	st := e.svc.reportStore(agentproto.ReportHealth)
	day, report, ok := st.day("2026-12-14")
	if !ok {
		t.Fatal("the day is missing")
	}
	var steps int
	if err := json.Unmarshal(day.Numbers["steps"], &steps); err != nil || steps != 200 {
		t.Fatalf("steps = %d, %v; want the second report's 200", steps, err)
	}
	if report.ReportedAtMs != now+1 || report.Kind != agentproto.ReportHealth {
		t.Fatalf("report = %+v", report)
	}
	if names := st.dayNames(); len(names) != 1 || names[0] != "2026-12-14" {
		t.Fatalf("days = %v", names)
	}
	// A report with data is one file: no status is written beside it.
	if status, ok := st.status(); ok {
		t.Fatalf("a report with data wrote a status: %+v", status)
	}
	if _, _, ok := st.day("2026-12-13"); ok {
		t.Fatal("a day with no report is there")
	}
	files, err := os.ReadDir(filepath.Join(e.stateDir, "bots", "health"))
	if err != nil {
		t.Fatal(err)
	}
	days := 0
	for _, file := range files {
		if file.Name() != botReportStatusFile {
			days++
		}
	}
	if days != 1 {
		t.Fatalf("the store kept %d day files; want 1", days)
	}
}

func TestPhoneStoreKeepsASnapshotOfEachKind(t *testing.T) {
	e := newCardEnv(t)
	now := e.clock.Now().UnixMilli()
	for _, kind := range []string{agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome} {
		if err := e.svc.SavePhoneReport(snapshotTestReport(kind, now)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.SavePhoneReport(phoneTestReport(kind, "", now+1, `{"later":true}`)); err != nil {
			t.Fatal(err)
		}
		st := e.svc.reportStore(kind)
		latest, data, ok := st.latest()
		if !ok || latest.ReportedAtMs != now+1 || data["later"] != true || latest.Day != "" {
			t.Fatalf("%s: latest = %+v, %v, %v", kind, latest, data, ok)
		}
		if _, err := os.Stat(filepath.Join(e.stateDir, "bots", kind, botReportLatestFile)); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if status, ok := st.status(); ok {
			t.Fatalf("%s: a report with data wrote a status: %+v", kind, status)
		}
		if names := st.dayNames(); len(names) != 0 {
			t.Fatalf("%s kept day files: %v", kind, names)
		}
	}
}

// A failed attempt is kept as where the app stands, with the problem, and
// the last good snapshot stays.
func TestPhoneStoreKeepsAFailedAttemptBesideTheSnapshot(t *testing.T) {
	e := newCardEnv(t)
	now := e.clock.Now().UnixMilli()
	if err := e.svc.SavePhoneReport(snapshotTestReport(agentproto.ReportLocation, now)); err != nil {
		t.Fatal(err)
	}
	failed := agentproto.BotPhoneReport{Kind: agentproto.ReportLocation, ClientID: "phone-1", Device: "Ann's iPhone", ReportedAtMs: now + 60_000, Access: agentproto.DeviceAllowed,
		Problem: "The phone cannot read its location while Kong is in the background"}
	if err := e.svc.SavePhoneReport(failed); err != nil {
		t.Fatal(err)
	}
	st := e.svc.reportStore(agentproto.ReportLocation)
	if latest, _, ok := st.latest(); !ok || latest.ReportedAtMs != now {
		t.Fatalf("the failed attempt replaced the snapshot: %+v, %v", latest, ok)
	}
	status, ok := st.status()
	if !ok || status.Problem == "" || status.Data != nil {
		t.Fatalf("status = %+v, %v", status, ok)
	}
}

func TestPhoneStoreKeepsNinetyDays(t *testing.T) {
	e := newCardEnv(t)
	st := e.svc.reportStore(agentproto.ReportHealth)
	now := e.clock.Now().UnixMilli()
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-01", now, `{"day":"2026-12-01","numbers":{"steps":1}}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-01-01", now, `{"day":"2026-01-01","numbers":{"steps":2}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := st.day("2026-01-01"); ok {
		t.Fatal("a day older than ninety days stayed")
	}
	if _, _, ok := st.day("2026-12-01"); !ok {
		t.Fatal("a day inside ninety days was dropped")
	}
	// A file a failed write left goes at the next report.
	dir := filepath.Join(e.stateDir, "bots", "health")
	if err := os.WriteFile(filepath.Join(dir, ".report-123"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := e.clock.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, ".report-123"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-02", now, `{"day":"2026-12-02","numbers":{"steps":3}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".report-123")); !os.IsNotExist(err) {
		t.Fatalf("a temporary file stayed: %v", err)
	}
}

func TestPhoneStoreKeepsWhereAnAppStands(t *testing.T) {
	e := newCardEnv(t)
	st := e.svc.reportStore(agentproto.ReportLocation)
	in := agentproto.BotPhoneReport{
		Kind: agentproto.ReportLocation, ClientID: "phone-1", Device: "Ann's iPhone", Platform: "ios",
		ReportedAtMs: e.clock.Now().UnixMilli(), Access: agentproto.DeviceAsk,
		Problem: "The user has not allowed Location on the phone yet.",
	}
	if err := e.svc.SavePhoneReport(in); err != nil {
		t.Fatal(err)
	}
	status, ok := st.status()
	if !ok || status.Access != agentproto.DeviceAsk || status.Problem == "" {
		t.Fatalf("status = %+v, %v", status, ok)
	}
	if _, _, ok := st.latest(); ok {
		t.Fatal("a report with no data made a snapshot")
	}
}

func TestPhoneReportRefusesWhatItCannotKeep(t *testing.T) {
	e := newCardEnv(t)
	for _, in := range []agentproto.BotPhoneReport{
		{Kind: agentproto.ReportHealth, Access: agentproto.DeviceAllowed, Day: "2026-12-14", Data: json.RawMessage(`{"day":"2026-12-14"}`)},
		{Kind: agentproto.ReportHealth, ClientID: "phone-1", Access: "maybe"},
		{Kind: agentproto.ReportHealth, ClientID: "phone-1", Day: "12/14/2026", Access: agentproto.DeviceAllowed, Data: json.RawMessage(`{"day":"12/14/2026"}`)},
		{Kind: agentproto.ReportHealth, ClientID: "phone-1", Day: "2026-12-14", Access: agentproto.DeviceAllowed, Data: json.RawMessage(`{"day":"2026-12-13","numbers":{"steps":1}}`)},
		{Kind: agentproto.ReportHealth, ClientID: "phone-1", Day: "2026-12-14", Access: agentproto.DeviceAllowed, Data: json.RawMessage(`[]`)},
		{Kind: "calendar", ClientID: "phone-1", Access: agentproto.DeviceAllowed},
		{Kind: agentproto.ReportLocation, ClientID: "phone-1", Access: agentproto.DeviceAllowed, Day: "2026-12-14", Data: json.RawMessage(`{"latitude":1}`)},
		{Kind: agentproto.ReportAlarms, ClientID: "phone-1", Access: agentproto.DeviceAllowed, Data: json.RawMessage(`[{"id":"a"}]`)},
	} {
		if err := e.svc.SavePhoneReport(in); err == nil {
			t.Fatalf("kept %+v", in)
		}
	}
}

func TestPhoneStoreWritesConcurrently(t *testing.T) {
	e := newCardEnv(t)
	now := e.clock.Now().UnixMilli()
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			kind := []string{agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome}[i%3]
			in := phoneTestReport(kind, "", now+int64(i), fmt.Sprintf(`{"n":%d}`, i))
			if err := e.svc.SavePhoneReport(in); err != nil {
				t.Errorf("save %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	for _, kind := range []string{agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome} {
		latest, data, ok := e.svc.reportStore(kind).latest()
		if !ok || data["n"] == nil {
			t.Fatalf("%s: latest = %+v, %v, %v", kind, latest, data, ok)
		}
		entries, err := os.ReadDir(filepath.Join(e.stateDir, "bots", kind))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".report-") {
				t.Fatalf("a temporary file stayed: %s", entry.Name())
			}
		}
		if status, ok := e.svc.reportStore(kind).status(); ok {
			t.Fatalf("%s: a report with data wrote a status: %+v", kind, status)
		}
		raw, err := os.ReadFile(filepath.Join(e.stateDir, "bots", kind, botReportLatestFile))
		if err != nil || !json.Valid(raw) {
			t.Fatalf("%s: latest.json is not whole: %v", kind, err)
		}
	}
}

func TestHealthReadFallsBackToThePhoneReport(t *testing.T) {
	e := newCardEnv(t)
	data := `{"day":"2026-12-14","numbers":{"steps":5432,"resting_heart_rate_bpm":{"average":55,"lowest":50,"highest":61}},"sleep":[{"day":"2026-12-14","asleep_minutes":420}],"note":"The user shares this data only from 2026-12-01 on."}`
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", e.clock.Now().UnixMilli(), data)); err != nil {
		t.Fatal(err)
	}
	result, device, err := readPhone(t, e, `{"app":"health","action":"numbers","args":{"what":"steps,resting_heart_rate_bpm,weight_kg","from":"2026-12-13","to":"2026-12-14"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if device != "Ann's iPhone" {
		t.Fatalf("device = %q", device)
	}
	if result["source"] != "phone_report" {
		t.Fatalf("source = %v", result["source"])
	}
	rows, _ := result["numbers"].([]any)
	if len(rows) != 1 {
		t.Fatalf("rows = %v", result["numbers"])
	}
	row, _ := rows[0].(map[string]any)
	if row["day"] != "2026-12-14" || row["steps"] != float64(5432) || row["reported_at"] == "" {
		t.Fatalf("row = %v", row)
	}
	if _, ok := row["weight_kg"]; ok {
		t.Fatal("a measure the phone does not report was filled in")
	}
	if got := strings.Join(toStrings(result["missing_days"]), ","); got != "2026-12-13" {
		t.Fatalf("missing days = %q", got)
	}
	if got := strings.Join(toStrings(result["not_reported"]), ","); got != "weight_kg" {
		t.Fatalf("not reported = %q", got)
	}
	if !strings.Contains(result["note"].(string), "not a live reading") {
		t.Fatalf("note = %q", result["note"])
	}
	// What the phone said of the day comes with it.
	notes, _ := result["day_notes"].(map[string]any)
	if notes["2026-12-14"] != "The user shares this data only from 2026-12-01 on." {
		t.Fatalf("day notes = %v", result["day_notes"])
	}

	result, _, err = readPhone(t, e, `{"app":"health","action":"sleep","args":{"from":"2026-12-12","to":"2026-12-14"}}`)
	if err != nil {
		t.Fatal(err)
	}
	sleep, _ := result["sleep"].([]any)
	if len(sleep) != 1 {
		t.Fatalf("sleep = %v", result["sleep"])
	}
	if got := strings.Join(toStrings(result["missing_days"]), ","); got != "2026-12-12,2026-12-13" {
		t.Fatalf("missing days = %q", got)
	}
	if notes, _ := result["day_notes"].(map[string]any); notes["2026-12-14"] == "" {
		t.Fatalf("a sleep read lost the day's note: %v", result["day_notes"])
	}
}

// A read of a snapshot kind comes from the phone's last report, with the
// snapshot's own fields, the report time, and a note that says which moment
// the data describes.
func TestSnapshotReadsFallBackToThePhoneReport(t *testing.T) {
	e := newCardEnv(t)
	reported := e.clock.Now().Add(-10 * time.Minute).UnixMilli()
	for kind, data := range map[string]string{
		agentproto.ReportLocation: `{"latitude":31.23,"longitude":121.47,"accuracy_meters":65.0,"precise":false,"at":"2026-12-14T10:49:00+08:00"}`,
		agentproto.ReportAlarms:   `{"alarms":[{"id":"A","title":"Wake up","rings":"2026-12-14T07:30:00+08:00"}]}`,
		agentproto.ReportHome:     `{"accessories":[{"id":"H1","name":"Lamp","on":"on"}]}`,
	} {
		if err := e.svc.SavePhoneReport(phoneTestReport(kind, "", reported, data)); err != nil {
			t.Fatal(err)
		}
	}
	location, device, err := readPhone(t, e, `{"app":"location","action":"where"}`)
	if err != nil {
		t.Fatal(err)
	}
	if device != "Ann's iPhone" || location["source"] != "phone_report" || location["latitude"] != 31.23 || location["at"] != "2026-12-14T10:49:00+08:00" {
		t.Fatalf("location = %v, %q", location, device)
	}
	if location["stale"] != false || location["age_seconds"] != float64(600) {
		t.Fatalf("stale = %v, age = %v", location["stale"], location["age_seconds"])
	}
	want := time.UnixMilli(reported).Format(time.RFC3339)
	note := location["note"].(string)
	for _, part := range []string{"where the phone was at 2026-12-14T10:49:00+08:00", "reported at " + want, "not a live reading"} {
		if !strings.Contains(note, part) {
			t.Fatalf("the location note lacks %q: %q", part, note)
		}
	}
	alarms, _, err := readPhone(t, e, `{"app":"alarms","action":"list"}`)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := alarms["alarms"].([]any); len(list) != 1 || alarms["source"] != "phone_report" {
		t.Fatalf("alarms = %v", alarms)
	}
	if !strings.Contains(alarms["note"].(string), "as the phone read them at "+want) {
		t.Fatalf("alarms note = %q", alarms["note"])
	}
	home, _, err := readPhone(t, e, `{"app":"home","action":"list","args":{"room":"Kitchen"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := home["accessories"].([]any); len(list) != 1 {
		t.Fatalf("home = %v", home)
	}
	// A read for part of a list says the report is of the whole list.
	if !strings.Contains(home["note"].(string), "not filtered as asked") {
		t.Fatalf("home note = %q", home["note"])
	}
}

// What the cache cannot answer is named: no report yet, an app not allowed,
// a report that is stale, and an attempt that failed.
func TestSnapshotReadSaysWhatTheCacheCannotAnswer(t *testing.T) {
	e := newCardEnv(t)
	result, _, err := readPhone(t, e, `{"app":"location","action":"where"}`)
	if err != nil {
		t.Fatal(err)
	}
	if reported, ok := result["reported_at"]; !ok || reported != nil {
		t.Fatalf("with no report, reported_at = %v", reported)
	}
	if !strings.Contains(result["note"].(string), "has not reported its Location to this computer yet") {
		t.Fatalf("note = %q", result["note"])
	}
	// The phone said it is not allowed.
	e.svc.SavePhoneReport(agentproto.BotPhoneReport{Kind: agentproto.ReportLocation, ClientID: "phone-1", Access: agentproto.DeviceAsk, ReportedAtMs: e.clock.Now().UnixMilli()})
	result, _, err = readPhone(t, e, `{"app":"location","action":"where"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result["note"].(string), "has not allowed Location yet") || !strings.Contains(result["note"].(string), "open Kong on the phone and allow it") {
		t.Fatalf("note = %q", result["note"])
	}
	// A report older than the phone's schedule is stale.
	old := e.clock.Now().Add(-2 * time.Hour).UnixMilli()
	e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportLocation, "", old, `{"latitude":1,"at":"2026-12-14T07:00:00+08:00"}`))
	result, _, err = readPhone(t, e, `{"app":"location","action":"where"}`)
	if err != nil {
		t.Fatal(err)
	}
	if result["stale"] != true || !strings.Contains(result["note"].(string), "2 hours old") {
		t.Fatalf("stale = %v, note = %q", result["stale"], result["note"])
	}
	// A later attempt that failed says why, and the old report stays.
	e.svc.SavePhoneReport(agentproto.BotPhoneReport{Kind: agentproto.ReportLocation, ClientID: "phone-1", Device: "Ann's iPhone", Access: agentproto.DeviceAllowed, ReportedAtMs: e.clock.Now().UnixMilli(),
		Problem: "The phone cannot read its location while Kong is in the background"})
	result, _, err = readPhone(t, e, `{"app":"location","action":"where"}`)
	if err != nil {
		t.Fatal(err)
	}
	if result["latitude"] != float64(1) || !strings.Contains(result["note"].(string), "could not: The phone cannot read its location while Kong is in the background") {
		t.Fatalf("location = %v, note = %q", result["latitude"], result["note"])
	}
}

// An action that changes something is never answered from a report: it
// needs the phone, and says so when the phone is not reachable.
func TestActionsAreNeverAnsweredFromAReport(t *testing.T) {
	e := newCardEnv(t)
	e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportAlarms, "", e.clock.Now().UnixMilli(), `{"alarms":[]}`))
	for _, args := range []string{
		`{"app":"alarms","action":"alarm","args":{"time":"07:30"}}`,
		`{"app":"alarms","action":"timer","args":{"seconds":60}}`,
		`{"app":"alarms","action":"cancel","args":{"id":"A"}}`,
		`{"app":"home","action":"set","args":{"id":"Lamp","what":"on","value":"off"}}`,
	} {
		_, _, err := readPhone(t, e, args)
		if err == nil || !strings.Contains(err.Error(), "never done from a report") {
			t.Fatalf("%s: %v", args, err)
		}
	}
	// With the phone open, even out of front, an action goes to it live.
	phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceApps{Alarms: agentproto.DeviceAllowed, Home: agentproto.DeviceAllowed})
	phone.Focused = false
	e.svc.SetBotPresence(phone)
	calls := 0
	e.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
		calls++
		go e.svc.AnswerDeviceCall(agentproto.BotDeviceAnswerInput{ID: c.ID, Result: json.RawMessage(`{"set":{"id":"B"}}`)})
	}
	out, err := e.svc.HandlePersonalApps(t.Context(), e.bot.ChatSessionID, json.RawMessage(`{"app":"alarms","action":"alarm","args":{"time":"07:30"}}`))
	if err != nil || !strings.Contains(string(out), `"set"`) || calls != 1 {
		t.Fatalf("alarm: %s %v, calls %d", out, err, calls)
	}
}

// A read chooses live or the report by the same rule for every kind: a
// routine, or a phone that is not in front, reads the report; a turn the
// user started with the phone in front, or a read that names the device,
// asks the phone.
func TestPhoneReadChoosesLiveOrTheReport(t *testing.T) {
	e := newCardEnv(t)
	e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", e.clock.Now().UnixMilli(), `{"day":"2026-12-14","numbers":{"steps":1}}`))
	e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportLocation, "", e.clock.Now().UnixMilli(), `{"latitude":1,"at":"2026-12-14T09:00:00+08:00"}`))
	phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceApps{Health: agentproto.DeviceAllowed, Location: agentproto.DeviceAllowed})
	e.svc.SetBotPresence(phone)
	calls := 0
	e.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
		calls++
		result := `{"numbers":[{"day":"2026-12-14","steps":99}]}`
		if c.App == agentproto.DeviceLocation {
			result = `{"latitude":2,"at":"2026-12-14T09:01:00+08:00"}`
		}
		go e.svc.AnswerDeviceCall(agentproto.BotDeviceAnswerInput{ID: c.ID, Result: json.RawMessage(result)})
	}
	use := func(args string) (string, error) {
		out, err := e.svc.HandlePersonalApps(t.Context(), e.bot.ChatSessionID, json.RawMessage(args))
		return string(out), err
	}

	// A routine, with the phone open but not in front: the report answers.
	for _, args := range []string{`{"app":"health","action":"numbers","args":{"what":"steps"}}`, `{"app":"location","action":"where"}`} {
		if out, err := use(args); err != nil || !strings.Contains(out, "phone_report") || calls != 0 {
			t.Fatalf("routine %s: %s %v, calls %d", args, out, err, calls)
		}
	}

	// A turn the user started, with the phone in front: the phone answers.
	end := e.begin(t, "Where am I?")
	phone.Focused = true
	e.svc.SetBotPresence(phone)
	out, err := use(`{"app":"location","action":"where"}`)
	if err != nil || !strings.Contains(out, `"latitude":2`) || calls != 1 {
		t.Fatalf("live: %s %v, calls %d", out, err, calls)
	}
	end()

	// Naming the device asks the phone, even in a routine.
	phone.Focused = false
	e.svc.SetBotPresence(phone)
	out, err = use(`{"app":"location","action":"where","device":"Ann's iPhone"}`)
	if err != nil || !strings.Contains(out, `"latitude":2`) || calls != 2 {
		t.Fatalf("named: %s %v, calls %d", out, err, calls)
	}
	// A routine with the phone not allowed says so, and shows no card.
	phone.Apps.Location = agentproto.DeviceAsk
	e.svc.SetBotPresence(phone)
	if out, err = use(`{"app":"location","action":"where","device":"Ann's iPhone"}`); err == nil || !strings.Contains(err.Error(), "has not allowed location on Ann's iPhone") {
		t.Fatalf("not allowed: %s %v", out, err)
	}
}

func TestPhoneReadSaysWhatTheCacheCannotAnswer(t *testing.T) {
	e := newCardEnv(t)
	if err := e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", e.clock.Now().UnixMilli(), `{"day":"2026-12-14","numbers":{"steps":1}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readPhone(t, e, `{"app":"health","action":"numbers","args":{"what":"stepz"}}`); err == nil || !strings.Contains(err.Error(), "stepz") {
		t.Fatalf("an unknown measure: %v", err)
	}
	if _, _, err := readPhone(t, e, `{"app":"health","action":"numbers","args":{"what":"steps","by":"week"}}`); err == nil || !strings.Contains(err.Error(), "holds days") {
		t.Fatalf("a week: %v", err)
	}
	block, _ := e.svc.botTurnBlock(e.chat(t))
	for _, part := range []string{"What the phone reported to this computer", "Health: days 2026-12-14 to 2026-12-14 from Ann's iPhone", "Location: nothing reported yet", "Alarms: nothing reported yet", "Home: nothing reported yet"} {
		if !strings.Contains(block, part) {
			t.Fatalf("the bot does not know of the cache (%q):\n%s", part, block)
		}
	}
	// Once the phone reported a kind, the block says how old it is, and says
	// when it is stale or not allowed.
	old := e.clock.Now().Add(-2 * time.Hour).UnixMilli()
	e.svc.SavePhoneReport(phoneTestReport(agentproto.ReportLocation, "", old, `{"latitude":1}`))
	e.svc.SavePhoneReport(agentproto.BotPhoneReport{Kind: agentproto.ReportHome, ClientID: "phone-1", Access: agentproto.DeviceAsk, ReportedAtMs: e.clock.Now().UnixMilli()})
	block, _ = e.svc.botTurnBlock(e.chat(t))
	for _, part := range []string{"Location: last reported " + time.UnixMilli(old).Format(time.RFC3339) + " from Ann's iPhone, which is older than its 15 minute schedule", "Home: not allowed on the phone yet"} {
		if !strings.Contains(block, part) {
			t.Fatalf("the bot block lacks %q:\n%s", part, block)
		}
	}
}

// A routine reads what the phone reported while the phone is idle, and the
// answer says when the phone made it.
func TestPhoneRoutineReadsTheReport(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Hourly check", agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, EveryMinutes: 60})
	hold := make(chan struct{})
	env.driver.push(botTurnStep{hold: hold, reply: "Checked."})
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	chatID := env.bot.ChatSessionID
	botWait(t, "the routine's turn", func() bool {
		return env.svc.TurnOrigin(chatID) == TurnOriginRoutine && env.chat(t).Status == "running"
	})
	reported := env.svc.currentTime().Add(-2 * time.Hour).UnixMilli()
	if err := env.svc.SavePhoneReport(phoneTestReport(agentproto.ReportHealth, "2026-12-14", reported, `{"day":"2026-12-14","numbers":{"steps":7654}}`)); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.SavePhoneReport(phoneTestReport(agentproto.ReportLocation, "", reported, `{"latitude":31.2,"at":"2026-12-14T07:00:00+08:00"}`)); err != nil {
		t.Fatal(err)
	}
	phone := withApps("phone-1", "ios", "Ann's iPhone", agentproto.DeviceApps{Health: agentproto.DeviceAllowed, Location: agentproto.DeviceAllowed})
	phone.Focused = false // Kong is not in front there
	env.svc.SetBotPresence(phone)
	env.svc.callbacks.onBotDeviceCall = func(c agentproto.BotDeviceCall) {
		t.Errorf("a routine asked the idle phone for %s", c.App)
	}
	out, err := env.svc.HandlePersonalApps(context.Background(), chatID, json.RawMessage(
		`{"app":"health","action":"numbers","args":{"what":"steps"}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := time.UnixMilli(reported).Format(time.RFC3339)
	for _, part := range []string{"phone_report", "steps", "7654", want, "not a live reading"} {
		if !strings.Contains(string(out), part) {
			t.Fatalf("a routine's read lacks %q: %s", part, out)
		}
	}
	out, err = env.svc.HandlePersonalApps(context.Background(), chatID, json.RawMessage(`{"app":"location","action":"where"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"phone_report", "31.2", want, "not a live reading", "stale"} {
		if !strings.Contains(string(out), part) {
			t.Fatalf("a routine's location read lacks %q: %s", part, out)
		}
	}
	close(hold)
	env.waitRuns(t, r.ID, 1)
}

func toStrings(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, _ := item.(string)
		out = append(out, text)
	}
	return out
}
