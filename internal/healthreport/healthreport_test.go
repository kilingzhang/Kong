package healthreport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/deviceapps"
)

var (
	dayLayout = agentproto.PhoneReportDayLayout
	fixedDay  = time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local)
)

type fakeService struct {
	mu     sync.Mutex
	access map[string]string
	answer map[string]deviceapps.Answer
	err    map[string]error
	block  chan struct{} // Run waits here when set
	runs   map[string]int
	args   map[string][]string
	woke   func()
	closed bool
}

func newFakeService() *fakeService {
	return &fakeService{
		access: map[string]string{},
		answer: map[string]deviceapps.Answer{},
		err:    map[string]error{},
		runs:   map[string]int{},
		args:   map[string][]string{},
	}
}

// allow sets where every kind stands; a kind left out has no app.
func (f *fakeService) allow(access map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.access = access
}

func (f *fakeService) Access() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return mapsClone(f.access)
}

func (f *fakeService) Run(_ context.Context, app, _, args string) (deviceapps.Answer, error) {
	f.mu.Lock()
	f.runs[app]++
	f.args[app] = append(f.args[app], args)
	answer, err := f.answer[app], f.err[app]
	block := f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return answer, err
}

func (f *fakeService) WatchHealth(woke func()) io.Closer {
	f.mu.Lock()
	f.woke = woke
	f.mu.Unlock()
	return fakeCloser{closed: &f.closed}
}

func (f *fakeService) wokeFunc() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.woke
}

func (f *fakeService) runCount(app string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[app]
}

func (f *fakeService) lastArgs(app string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if list := f.args[app]; len(list) > 0 {
		return list[len(list)-1]
	}
	return ""
}

// argsOf lists every args the app was run with, in order.
func (f *fakeService) argsOf(app string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.args[app])
}

type fakeCloser struct{ closed *bool }

func (c fakeCloser) Close() error { *c.closed = true; return nil }

func mapsClone(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// collector takes what the reporter sends, and may say the server is away.
type collector struct {
	mu      sync.Mutex
	reports []agentproto.BotPhoneReport
	away    atomic.Bool
}

func (c *collector) send(_ context.Context, report agentproto.BotPhoneReport) error {
	if c.away.Load() {
		return errors.New("the server is away")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reports = append(c.reports, report)
	return nil
}

func (c *collector) list() []agentproto.BotPhoneReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.reports)
}

// keys names each report by its kind and day, sorted.
func (c *collector) keys() []string { return keysOf(c.list()) }

// oneOf returns the one report of a kind, and of a day when given.
func oneOf(t *testing.T, reports []agentproto.BotPhoneReport, kind, day string) agentproto.BotPhoneReport {
	t.Helper()
	var found []agentproto.BotPhoneReport
	for _, r := range reports {
		if r.Kind == kind && (day == "" || r.Day == day) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d reports of %s %s; want 1: %v", len(found), kind, day, keysOf(reports))
	}
	return found[0]
}

func keysOf(reports []agentproto.BotPhoneReport) []string {
	var out []string
	for _, r := range reports {
		key := r.Kind
		if r.Day != "" {
			key += ":" + r.Day
		}
		if r.Data == nil {
			if r.Access == agentproto.DeviceAllowed {
				key += " (problem)"
			} else {
				key += " (status: " + r.Access + ")"
			}
		}
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func (c *collector) wait(t *testing.T, n int) []agentproto.BotPhoneReport {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if got := c.list(); len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d reports came: %v", len(c.list()), n, c.keys())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// quiet says no more report comes.
func (c *collector) quiet(t *testing.T, have int) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	if got := len(c.list()); got != have {
		t.Fatalf("%d reports came; want %d: %v", got, have, c.keys())
	}
}

// clock is a clock the test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// env is a reporter on a fake phone, with everything allowed unless said.
type env struct {
	t       *testing.T
	service *fakeService
	sent    *collector
	clock   *clock
	logs    *logBox
	store   Store
}

type logBox struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBox) printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logBox) has(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(l.lines, func(line string) bool { return strings.Contains(line, part) })
}

func allAllowed() map[string]string {
	return map[string]string{
		agentproto.ReportHealth: agentproto.DeviceAllowed, agentproto.ReportLocation: agentproto.DeviceAllowed,
		agentproto.ReportAlarms: agentproto.DeviceAllowed, agentproto.ReportHome: agentproto.DeviceAllowed,
	}
}

func newEnv(t *testing.T, store Store) *env {
	t.Helper()
	e := &env{t: t, service: newFakeService(), sent: &collector{}, clock: &clock{now: fixedDay}, logs: &logBox{}, store: store}
	e.service.allow(allAllowed())
	for _, app := range []string{agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome} {
		e.service.answer[app] = deviceapps.Answer{Result: `{"snapshot":"` + app + `"}`}
	}
	e.service.answer[agentproto.ReportHealth] = deviceapps.Answer{Result: `{"day":"2026-12-14","numbers":{"steps":5432}}`}
	return e
}

func (e *env) reporter() *Reporter {
	return New(e.service, e.sent.send, e.store, func() string { return "Ann's iPhone" }, func() string { return "phone-1" }, e.clock.Now, e.logs.printf)
}

func (e *env) start() *Reporter {
	r := e.reporter()
	r.Start()
	return r
}

// settled waits until the store holds n kinds that reported, so a relaunch
// sees their last success and not an attempt still under way.
func (e *env) settled(t *testing.T, store Store, n int) {
	t.Helper()
	e.settledSince(t, store, n, time.Time{})
}

// settledSince waits until n kinds have a last success at or after when, so
// what a relaunch reported is written before the test moves the clock again.
func (e *env) settledSince(t *testing.T, store Store, n int, when time.Time) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	since := when.UnixMilli()
	for {
		st, _ := store.Load()
		reported := 0
		for _, kind := range st.Kinds {
			if kind.LastSuccessMs > 0 && kind.LastSuccessMs >= since {
				reported++
			}
		}
		if reported >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the store holds %d kinds that reported; want %d", reported, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func sorted(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

func newFileStore(t *testing.T) Store {
	return NewFileStore(filepath.Join(t.TempDir(), "state", "phone-reports.json"))
}

// The first run has no state, so every allowed kind counts as overdue and
// reports at once; Health also reports the day before, which is whole.
func TestFirstRunReportsEveryAllowedKindAtOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	got := e.sent.wait(t, 5)
	want := []string{"alarms", "health:2026-12-13", "health:2026-12-14", "home", "location"}
	if !slices.Equal(e.sent.keys(), want) {
		t.Fatalf("reports = %v; want %v", e.sent.keys(), want)
	}
	for _, r := range got {
		if r.ClientID != "phone-1" || r.Device != "Ann's iPhone" || r.Access != agentproto.DeviceAllowed || r.Problem != "" || len(r.Data) == 0 {
			t.Fatalf("report = %+v", r)
		}
	}
	// Today and the day before are read at once, so either may come first.
	if got := e.service.argsOf(agentproto.ReportHealth); !slices.Equal(sorted(got), []string{`{"day":"2026-12-13"}`, `{"day":"2026-12-14"}`}) {
		t.Fatalf("health args = %q", got)
	}
	for _, app := range []string{agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome} {
		if e.service.lastArgs(app) != "" {
			t.Fatalf("%s args = %q; want none", app, e.service.lastArgs(app))
		}
	}
}

// After a relaunch the state on disk says what is overdue, and only that is
// reported. What the phone reported a moment ago waits for its interval.
func TestARelaunchReportsWhatIsOverdue(t *testing.T) {
	store := newFileStore(t)
	e := newEnv(t, store)
	e.start()
	e.sent.wait(t, 5)
	e.settled(t, store, 5)
	e.clock.move(20 * time.Minute)

	e.start() // a relaunch reads the state and reports what is overdue
	got := e.sent.wait(t, 8)
	want := []string{"alarms", "health:2026-12-14", "location"}
	if got := keysOf(got[5:]); !slices.Equal(got, want) {
		t.Fatalf("after 20 minutes: %v; want %v", got, want)
	}
	e.settledSince(t, store, 3, e.clock.Now())

	e.clock.move(3 * time.Minute)
	e.start()
	e.sent.quiet(t, 8)
	e.clock.move(11 * time.Minute)
	e.start()
	got = e.sent.wait(t, 9)
	if keysOf(got[8:])[0] != agentproto.ReportHome {
		t.Fatalf("after 34 minutes %v came; want home", keysOf(got[8:]))
	}
}

// A report that was not sent does not count as sent: the kind is tried again
// at the next trigger, but never sooner than the spacing, so a server that
// is away is not hammered.
func TestAFailedAttemptIsNotASuccessAndWaitsForTheSpacing(t *testing.T) {
	e := newEnv(t, nil)
	e.sent.away.Store(true)
	r := e.start()
	e.sent.quiet(t, 0)
	e.clock.move(4 * time.Minute)
	e.sent.away.Store(false)
	r.AppActive()
	e.sent.quiet(t, 0)
	e.clock.move(2 * time.Minute)
	r.AppActive()
	e.sent.wait(t, 5)
}

// Kinds are independent: one that failed is tried again while the others,
// which reported, wait for their interval.
func TestKindsAreIndependent(t *testing.T) {
	e := newEnv(t, nil)
	e.service.err[agentproto.ReportLocation] = errors.New("the phone could not tell where it is")
	r := e.start()
	// The start reports what it can; the kind that could not be read says so,
	// with the problem and no data.
	got := e.sent.wait(t, 5)
	if last := oneOf(t, got, agentproto.ReportLocation, ""); last.Problem == "" || last.Data != nil {
		t.Fatalf("the failed kind's report = %+v", last)
	}
	e.clock.move(6 * time.Minute)
	r.AppActive()
	got = e.sent.wait(t, 6)
	if last := oneOf(t, got[5:], agentproto.ReportLocation, ""); last.Problem == "" {
		t.Fatalf("the kind that failed did not report alone: %+v", last)
	}
	if len(got) != 6 {
		t.Fatalf("a kind that reported came again: %v", keysOf(got[5:]))
	}
	delete(e.service.err, agentproto.ReportLocation)
	e.clock.move(6 * time.Minute)
	r.AppActive()
	got = e.sent.wait(t, 7)
	if last := oneOf(t, got[6:], agentproto.ReportLocation, ""); last.Problem != "" {
		t.Fatalf("the kind that failed did not get through alone: %+v", last)
	}
	// Twenty-eight minutes after the start: Health, Location (16 minutes
	// after its retry), and Alarms are due; Home reports every 30 minutes.
	e.clock.move(16 * time.Minute)
	r.AppActive()
	e.sent.wait(t, 10)
	e.sent.quiet(t, 10)
	e.clock.move(16 * time.Minute)
	r.AppActive()
	got = e.sent.wait(t, 14)
	want := []string{"alarms", "health:2026-12-14", "home", "location"}
	if got := keysOf(got[10:]); !slices.Equal(got, want) {
		t.Fatalf("after 44 minutes %v came; want %v", got, want)
	}
}

// A trigger within the interval and the spacing reports nothing; one after
// the interval reports.
func TestTheIntervalAndSpacingHold(t *testing.T) {
	e := newEnv(t, nil)
	r := e.start()
	e.sent.wait(t, 5)
	e.clock.move(14 * time.Minute)
	r.AppActive()
	e.sent.quiet(t, 5)
	e.clock.move(2 * time.Minute)
	r.AppActive()
	e.sent.wait(t, 8)
	e.sent.quiet(t, 8)
}

// Once the day changes, the day before is whole: Health reports it once,
// and today.
func TestTheDayChangeReportsTheDayBefore(t *testing.T) {
	e := newEnv(t, nil)
	e.clock.now = time.Date(2026, 12, 14, 23, 50, 0, 0, time.Local)
	r := e.start()
	e.sent.wait(t, 5)
	e.clock.move(11 * time.Minute) // 00:01 on the 15th
	r.AppActive()
	got := e.sent.wait(t, 7)
	want := []string{"health:2026-12-14", "health:2026-12-15"}
	if got := keysOf(got[5:]); !slices.Equal(got, want) {
		t.Fatalf("after the day change: %v; want %v", got, want)
	}
	e.clock.move(time.Minute)
	r.AppActive()
	e.sent.quiet(t, 7)
}

// When iOS wakes the app for new Health data, what is due goes out; what
// just went waits for the spacing.
func TestIOSWakeReportsWhatIsDue(t *testing.T) {
	e := newEnv(t, nil)
	r := e.start()
	e.sent.wait(t, 5)
	r.watch()
	woke := e.service.wokeFunc()
	if woke == nil {
		t.Fatal("the watch was not installed")
	}
	e.clock.move(16 * time.Minute)
	woke()
	e.sent.wait(t, 8)
	e.clock.move(time.Minute)
	woke()
	e.sent.quiet(t, 8)
}

// Where an app is not allowed, or the device has none, the phone says where
// it stands once and reads nothing; the allowed kinds still report.
func TestWhereAnAppIsNotAllowedItIsSaidOnce(t *testing.T) {
	e := newEnv(t, nil)
	access := allAllowed()
	access[agentproto.ReportLocation] = agentproto.DeviceAsk
	delete(access, agentproto.ReportHome)
	e.service.allow(access)
	r := e.start()
	got := e.sent.wait(t, 5)
	want := []string{"alarms", "health:2026-12-13", "health:2026-12-14", "home (status: )", "location (status: ask)"}
	if !slices.Equal(e.sent.keys(), want) {
		t.Fatalf("reports = %v; want %v", e.sent.keys(), want)
	}
	for _, r := range got {
		if r.Kind == agentproto.ReportLocation && (r.Problem == "" || !strings.Contains(r.Problem, "Location")) {
			t.Fatalf("where location stands = %+v", r)
		}
	}
	if e.service.runCount(agentproto.ReportLocation) != 0 || e.service.runCount(agentproto.ReportHome) != 0 {
		t.Fatal("an app that is not allowed was read")
	}
	e.clock.move(time.Minute)
	r.AppActive()
	e.sent.quiet(t, 5)
	// Once the user allows it, the next trigger reports it.
	e.service.allow(allAllowed())
	r.LinkUp()
	got = e.sent.wait(t, 7)
	if got := keysOf(got[5:]); !slices.Equal(got, []string{"home", "location"}) {
		t.Fatalf("after allowing: %v", got)
	}
}

// A word of where an app stands that could not be delivered waits for the
// spacing like a report does, so a server that is away is not asked every
// minute.
func TestAWordThatWasNotSentWaitsForTheSpacing(t *testing.T) {
	e := newEnv(t, nil)
	access := allAllowed()
	access[agentproto.ReportLocation] = agentproto.DeviceAsk
	delete(access, agentproto.ReportHome)
	e.service.allow(access)
	e.sent.away.Store(true)
	r := e.start()
	e.sent.quiet(t, 0)
	e.sent.away.Store(false)
	e.clock.move(time.Minute)
	r.AppActive()
	e.sent.quiet(t, 0)
	e.clock.move(4 * time.Minute)
	r.AppActive()
	e.sent.wait(t, 5)
}

// The window after the user leaves is short, so the spacing is a minute
// there: a kind that just reported does not report again, and one whose
// attempt failed goes out.
func TestTheBackgroundWindowUsesAShorterSpacing(t *testing.T) {
	e := newEnv(t, nil)
	e.service.err[agentproto.ReportLocation] = errors.New("Kong is in the background and may not read its location")
	r := e.start()
	e.sent.wait(t, 5)
	e.clock.move(30 * time.Second)
	r.AppBackground()
	e.sent.quiet(t, 5)
	e.clock.move(40 * time.Second)
	delete(e.service.err, agentproto.ReportLocation)
	r.AppBackground()
	e.sent.wait(t, 6)
	if !e.logs.has("in the background for") {
		t.Fatal("the report did not say how long the window took")
	}
}

// The link to the computer coming back is a trigger, which is when a report
// that could not be delivered goes out.
func TestTheLinkComingBackIsATrigger(t *testing.T) {
	e := newEnv(t, nil)
	e.sent.away.Store(true)
	r := e.start()
	e.sent.quiet(t, 0)
	e.sent.away.Store(false)
	r.LinkUp()
	e.sent.wait(t, 5)
}

// Triggers that come at once, such as the start, the app coming to the
// front, and the link, do not collect the same report twice.
func TestTriggersAtOnceDoNotReportTwice(t *testing.T) {
	e := newEnv(t, nil)
	e.service.block = make(chan struct{})
	r := e.start()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.AppActive()
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for e.service.runCount(agentproto.ReportHealth) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(e.service.block)
	e.sent.wait(t, 5)
	for _, app := range []string{agentproto.ReportHealth, agentproto.ReportLocation, agentproto.ReportAlarms, agentproto.ReportHome} {
		want := 1
		if app == agentproto.ReportHealth {
			want = 2 // today and the day before
		}
		if got := e.service.runCount(app); got != want {
			t.Fatalf("%s was read %d times; want %d", app, got, want)
		}
	}
}

func TestFileStoreKeepsTheStateWhole(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "state", "phone-reports.json"))
	if st, err := store.Load(); err != nil || st.Kinds != nil {
		t.Fatalf("a missing file gave %+v, %v; want nothing", st, err)
	}
	want := State{Kinds: map[string]KindState{
		agentproto.ReportLocation: {LastSuccessMs: 1_700_000_000_000, LastAttemptMs: 1_700_000_001_000, Failure: "the server is away"},
		prevKey:                   {LastSuccessMs: 1_700_000_000_000, Day: "2026-12-13", PrevDone: "2026-12-13"},
	}}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("loaded %+v, %v; want %+v", got, err, want)
	}
	entries, err := os.ReadDir(filepath.Dir(store.path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".phone-reports") {
			t.Fatalf("a temporary file stayed: %s", entry.Name())
		}
	}
	if info, err := os.Stat(store.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v; want 0600", info, err)
	}
	// A file that cannot be read is an error, and the reporter goes on with
	// everything overdue.
	if err := os.WriteFile(store.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("a broken file loaded")
	}
	r := New(newFakeService(), func(context.Context, agentproto.BotPhoneReport) error { return nil }, store, nil, nil, nil, nil)
	if st := r.state.Kinds; len(st) != 0 {
		t.Fatalf("a broken file gave state %v", st)
	}
}
