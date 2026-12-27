//go:build !ios && !android

package agentsvc

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// listener is an engine that takes what runs hear, and writes down what holds
// as the real one does.
type listener struct {
	*beginner
	mu    sync.Mutex
	heard []agentproto.FlowSensed
	asked []string
}

func (e *listener) Sensed(_ context.Context, l flow.Listen, got agentproto.FlowSensed) {
	if got.OK {
		_, _, _ = e.mod.Do(l.Flow, newID("test"), agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, func(*flow.State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: l.Visit, Cond: l.Cond, OK: true, Output: got.Text, Value: got.Heard}}}, nil
		})
	}
	e.mu.Lock()
	e.heard = append(e.heard, got)
	e.mu.Unlock()
}

func (e *listener) Call(_ context.Context, id, key, text string) (int, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.asked = append(e.asked, id+" "+key+" "+text)
	return http.StatusAccepted, id == "flow_1"
}

func (e *listener) all() []agentproto.FlowSensed {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.heard)
}

// sensesEnv is a computer whose runs wait for things to happen.
type sensesEnv struct {
	*botEnv
	engine *listener
}

func newSensesEnv(t *testing.T, stateDir string) *sensesEnv {
	t.Helper()
	env := &sensesEnv{botEnv: newBotEnvAt(t, stateDir, "")}
	env.engine = &listener{beginner: &beginner{mod: env.svc.Flows()}}
	return env
}

// listens starts a run that stands at a node which waits for sense.
func (e *sensesEnv) listens(t *testing.T, sense agentproto.BotTrigger, shows string) flow.Listen {
	t.Helper()
	d := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "wait", Kind: agentproto.FlowNodeWait, Name: "Wait", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactEvent, Sense: &sense, Shows: shows}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: agentproto.FlowExitOK, To: "wait"}, {ID: "b", From: "wait", Exit: agentproto.FlowExitOK, To: "end"}},
	}
	kong := agentproto.IssueAuthor{Kind: agentproto.IssueByKong}
	f, err := e.engine.mod.Start(newID("test"), kong, nil, agentproto.FlowStart{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}, Name: "Run", Drawing: d})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.engine.mod.Do(f.ID, newID("test"), kong, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{begunRecord(), enterRecord("wait", 1), {Kind: agentproto.FlowRecordFact, Fact: &agentproto.FlowFact{Visit: "v-wait", Pending: true}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	all := e.svc.flowListens()
	i := slices.IndexFunc(all, func(l flow.Listen) bool { return l.Flow == f.ID })
	if i < 0 {
		t.Fatalf("the run does not listen: %+v", all)
	}
	return all[i]
}

// heardAll waits until the runs heard n things.
func (e *sensesEnv) heardAll(t *testing.T, n int) []agentproto.FlowSensed {
	t.Helper()
	botWait(t, "the run to hear of it", func() bool { return len(e.engine.all()) >= n })
	all := e.engine.all()
	if len(all) != n {
		t.Fatalf("the runs heard %+v, want %d", all, n)
	}
	return all
}

func (e *sensesEnv) quiet(t *testing.T, n int, why string) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	if all := e.engine.all(); len(all) != n {
		t.Fatalf("%s: the runs heard %+v, want %d", why, all, n)
	}
}

// TestRunsHearOfSessions: without a bot on the computer the sessions are
// looked at while a run waits for one, and only then. What was there before
// is no news, and neither are the run's own sessions.
func TestRunsHearOfSessions(t *testing.T) {
	env := newSensesEnv(t, t.TempDir())
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if env.work, _, err = env.svc.CreateSession(proj.ID, "Release", "", ""); err != nil {
		t.Fatal(err)
	}
	env.setWork(t, finishedTurn("t1", "Old news."))
	env.tick()
	if env.svc.bots.engine.sessions.known {
		t.Error("nobody waits, and the sessions are looked at")
	}
	env.svc.SetFlowEngine(env.engine)
	l := env.listens(t, agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}, Project: "Kong"}, "")
	env.tick()
	env.quiet(t, 0, "what was there before")

	own, _, err := env.svc.CreateSession(proj.ID, "Build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	finish := func(id, turn, said string) {
		t.Helper()
		if _, _, err := env.svc.store.UpdateSession(id, func(s *agentproto.Session) {
			finishedTurn(turn, said)(s)
			if id == own.ID {
				s.Schedulers.Flow = &agentproto.FlowSeat{Flow: l.Flow, Node: "build"}
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	finish(own.ID, "t1", "Built.")
	env.later(10 * time.Second)
	env.quiet(t, 0, "a session of its own")

	finish(env.work.ID, "t2", "Version 2 is out.")
	env.svc.noteBotSessionChange()
	if env.svc.bots.engine.observeAt.IsZero() {
		t.Error("a change of a session wakes nobody")
	}
	env.later(10 * time.Second)
	got := env.heardAll(t, 1)[0]
	if !got.OK || got.Text != agentproto.FlowWhyDone.Text("Release") || got.Heard != "Version 2 is out. Tests passed." {
		t.Errorf("heard %+v", got)
	}
	// Nobody waits any more.
	env.tick()
	if env.svc.bots.engine.forFlows || env.svc.bots.engine.sessions.known {
		t.Error("the sessions are still looked at")
	}

	// What it brings has to match.
	env.listens(t, agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: sessionEvents}, "Version 3")
	env.tick()
	finish(env.work.ID, "t3", "Version 2.1 is out.")
	env.later(10 * time.Second)
	env.quiet(t, 1, "another version")
	finish(env.work.ID, "t4", "Version 3 is out.")
	env.later(10 * time.Second)
	env.heardAll(t, 2)

	// The work of a bot counts only for a run that names it.
	finished := agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}}
	env.listens(t, finished, "")
	env.setWork(t, func(s *agentproto.Session) { s.BotID = "bot_1" })
	env.tick()
	finish(env.work.ID, "t5", "Version 4 is out.")
	env.later(10 * time.Second)
	env.quiet(t, 2, "the work of a bot")
	finished.Session = "Release"
	env.listens(t, finished, "")
	env.tick()
	finish(env.work.ID, "t6", "Version 5 is out.")
	env.later(10 * time.Second)
	env.heardAll(t, 3)
}

// TestAWaitWakesTheLoop: what a node begins to wait for is looked at at once,
// not when the loop would look next.
func TestAWaitWakesTheLoop(t *testing.T) {
	wake := make(chan struct{}, 1)
	svc := &Service{bots: &botManager{}}
	svc.bots.engine.wake = wake
	fact := func(f agentproto.FlowFact) []agentproto.FlowRecord {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordFact, Fact: &f}}
	}
	svc.flowStartsListening(fact(agentproto.FlowFact{OK: true}))
	svc.flowStartsListening([]agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{}}})
	select {
	case <-wake:
		t.Error("nothing is waited for, and the loop looks")
	case <-time.After(20 * time.Millisecond):
	}
	svc.flowStartsListening(fact(agentproto.FlowFact{Pending: true}))
	select {
	case <-wake:
	case <-time.After(5 * time.Second):
		t.Error("the loop does not hear of it")
	}
}

// TestRunsHearBesideABot: with a bot here the same look serves both.
func TestRunsHearBesideABot(t *testing.T) {
	env := &sensesEnv{botEnv: newBotEnv(t, nil)}
	env.noCheckIns(t)
	env.engine = &listener{beginner: &beginner{mod: env.svc.Flows()}}
	env.svc.SetFlowEngine(env.engine)
	env.listens(t, agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFailed}}, "")
	env.setWork(t, func(s *agentproto.Session) { s.Status, s.LastError = "error", "The disk is full." })
	env.later(10 * time.Second)
	if got := env.heardAll(t, 1)[0]; got.Text != agentproto.FlowWhyDidFail.Text("Fix release script") || got.Heard != "The disk is full." {
		t.Errorf("heard %+v", got)
	}
}

// TestWhatIsNamedHoldsAsItIs: a session that rests has finished, a computer
// that is there is online, and one that Kong does not know is said.
func TestWhatIsNamedHoldsAsItIs(t *testing.T) {
	env := newSensesEnv(t, t.TempDir())
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if env.work, _, err = env.svc.CreateSession(proj.ID, "Release", "", ""); err != nil {
		t.Fatal(err)
	}
	env.svc.SetBotDevices(func() []BotDevice {
		return []BotDevice{{Name: "studio", Self: true}, {Name: "game", Online: true}, {Name: "tower"}}
	})
	stands := func(sense agentproto.BotTrigger, shows string) agentproto.FlowSensed {
		t.Helper()
		sense.Type = agentproto.BotTriggerKongEvent
		c, err := agentproto.FlowCondition{Kind: agentproto.FlowFactEvent, Sense: &sense, Shows: shows}.Listens()
		if err != nil {
			t.Fatal(err)
		}
		return env.svc.FlowSensed(flow.Listen{Flow: "f", Visit: "v", Sense: c})
	}
	release := func(events ...string) agentproto.BotTrigger {
		return agentproto.BotTrigger{Events: events, Session: "release"}
	}
	done, fails, asks := agentproto.BotEventSessionFinished, agentproto.BotEventSessionFailed, agentproto.BotEventSessionWaiting
	if got := stands(release(done), ""); got != (agentproto.FlowSensed{}) {
		t.Errorf("a session that has not worked yet: %+v", got)
	}
	env.setWork(t, finishedTurn("t1", "Out."))
	if got := stands(release(done), ""); !got.OK || got.Heard != "Out. Tests passed." {
		t.Errorf("a session that rests: %+v", got)
	}
	if got := stands(release(done), "failed to"); got.OK {
		t.Errorf("what it does not show: %+v", got)
	}
	if got := stands(release(fails, asks), ""); got.OK || got.Text != "" {
		t.Errorf("another event: %+v", got)
	}
	env.setWork(t, func(s *agentproto.Session) { s.Triage.TestStatus = "failed" })
	if got := stands(release(done), ""); got.OK {
		t.Errorf("a session whose tests failed has not finished: %+v", got)
	}
	if got := stands(release(fails), ""); !got.OK || got.Text != agentproto.FlowWhyDidFail.Text("Release") {
		t.Errorf("a session whose tests failed: %+v", got)
	}
	env.setWork(t, func(s *agentproto.Session) { s.Status = "running" })
	if got := stands(release(done), ""); got.OK {
		t.Errorf("a session at work: %+v", got)
	}
	env.setWork(t, func(s *agentproto.Session) { s.Status = "idle" })
	env.openRequest(t, "r1", "make")
	if got := stands(release(done, asks), ""); got.Text != agentproto.FlowWhyIsWaiting.Text("Release") || !strings.Contains(got.Heard, "make") {
		t.Errorf("a session that asks: %+v", got)
	}
	if got := stands(agentproto.BotTrigger{Events: []string{done}, Session: "Nobody"}, ""); got.OK || got.Text != agentproto.FlowWhyNoSuchChat.Text("Nobody") {
		t.Errorf("no such session: %+v", got)
	}
	if got := stands(agentproto.BotTrigger{Events: []string{done}}, ""); got != (agentproto.FlowSensed{}) {
		t.Errorf("without a name: %+v", got)
	}

	comes, goes := agentproto.BotEventDeviceOnline, agentproto.BotEventDeviceOffline
	for _, tc := range []struct {
		device, event string
		want          agentproto.FlowSensed
	}{
		{"game", comes, agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyOnline.Text("game")}},
		{"Studio", comes, agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyOnline.Text("studio")}},
		{"tower", comes, agentproto.FlowSensed{}},
		{"tower", goes, agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyOffline.Text("tower")}},
		{"game", goes, agentproto.FlowSensed{}},
		{"moon", comes, agentproto.FlowSensed{Text: agentproto.FlowWhyNoSuchHost.Text("moon")}},
		{"", comes, agentproto.FlowSensed{}},
	} {
		if got := stands(agentproto.BotTrigger{Events: []string{tc.event}, Device: tc.device}, ""); got != tc.want {
			t.Errorf("%s of %q: %+v, want %+v", tc.event, tc.device, got, tc.want)
		}
	}
}

// TestRunsWatchPages: a page is read at its pace. The first look takes stock,
// a change counts, also one from while Kong was away; with shows the page
// holds as soon as it shows it. What cannot be read is said.
func TestRunsWatchPages(t *testing.T) {
	dir := t.TempDir()
	p := &testPage{}
	p.set(page("1", "10 euros"), http.StatusOK)
	url := p.serve(t)
	watch := agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: url, EveryMinutes: 15}
	env := newSensesEnv(t, dir)
	env.svc.SetFlowEngine(env.engine)
	l := env.listens(t, watch, "")
	read := func(n int) {
		t.Helper()
		botWait(t, "the page to be read", func() bool {
			env.svc.bots.mu.Lock()
			defer env.svc.bots.mu.Unlock()
			w := env.svc.bots.engine.flowWatches[flowWatchKey(l)]
			return p.seen() >= n && (w == nil || !w.busy)
		})
	}
	env.tick()
	read(1)
	env.later(5 * time.Minute)
	env.quiet(t, 0, "the first look")
	if p.seen() != 1 {
		t.Errorf("read %d times before it is due", p.seen())
	}
	botWait(t, "what was seen to be kept", func() bool { rows, _ := env.svc.db.ListBotPlaces(flowReader(l)); return len(rows) == 1 })

	// Kong restarts, and the page changes meanwhile.
	_ = env.svc.Close()
	p.set(page("2", "8 euros"), http.StatusOK)
	env = newSensesEnv(t, dir)
	env.clock.Advance(20 * time.Minute)
	env.svc.SetFlowEngine(env.engine)
	env.tick()
	got := env.heardAll(t, 1)[0]
	if !got.OK || got.Text != agentproto.FlowWhyPageNew.Text(url) || !strings.Contains(got.Heard, "8 euros") || strings.Contains(got.Heard, "10 euros") {
		t.Errorf("heard %+v", got)
	}
	env.tick()
	botWait(t, "what was seen to be forgotten", func() bool { rows, _ := env.svc.db.ListBotPlaces(flowReader(l)); return len(rows) == 0 })

	// With shows, what is there counts at once.
	l = env.listens(t, watch, `\b8 euros`)
	env.tick()
	if got := env.heardAll(t, 2)[1]; !got.OK || got.Text != agentproto.FlowWhyPageShows.Text(url) || !strings.Contains(got.Heard, "8 euros") {
		t.Errorf("a page that shows it: %+v", got)
	}
	time.Sleep(50 * time.Millisecond)
	if rows, _ := env.svc.db.ListBotPlaces(flowReader(l)); len(rows) != 0 {
		t.Errorf("a wait that is over keeps what it saw: %+v", rows)
	}

	// It cannot be read: said the first time, and taken back once it can.
	p.set("", http.StatusInternalServerError)
	l = env.listens(t, watch, "sold out")
	env.tick()
	if got := env.heardAll(t, 3)[2]; got.OK || !strings.Contains(got.Text, "could not be looked at: the page answered 500") {
		t.Errorf("a page that cannot be read: %+v", got)
	}
	if got := env.svc.FlowSensed(l); got != env.engine.all()[2] {
		t.Errorf("asked again: %+v", got)
	}
	env.later(16 * time.Minute)
	env.quiet(t, 3, "the same trouble again")
	p.set(page("3", "9 euros"), http.StatusOK)
	env.later(16 * time.Minute)
	if got := env.heardAll(t, 4)[3]; got != (agentproto.FlowSensed{}) {
		t.Errorf("a page that can be read again: %+v", got)
	}

	// One bad answer in between says nothing; several in a row do.
	p.set("", http.StatusInternalServerError)
	for range botWatchFailsShown - 1 {
		env.later(16 * time.Minute)
		env.quiet(t, 4, "a page that was not there for a moment")
	}
	env.later(16 * time.Minute)
	if got := env.heardAll(t, 5)[4]; got.OK || got.Text == "" {
		t.Errorf("a page that is gone for long: %+v", got)
	}

	// A paused run looks at nothing.
	n := p.seen()
	if _, _, err := env.engine.mod.Do(l.Flow, newID("test"), agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	env.later(time.Hour)
	env.quiet(t, 5, "while it is paused")
	if p.seen() != n {
		t.Error("a paused run reads the page")
	}
}

// TestWhatAPageBrings: lines that are gone count when nothing is new.
func TestWhatAPageBrings(t *testing.T) {
	watch := agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: "https://example.com"}
	c, err := agentproto.FlowCondition{Kind: agentproto.FlowFactEvent, Sense: &watch}.Listens()
	if err != nil {
		t.Fatal(err)
	}
	l := flow.Listen{Sense: c}
	got, ok := sensedPage(l, flowWatch{Seen: true, Text: "a\nb"}, flowWatch{Seen: true, Text: "a"}, true)
	if !ok || got.Text != agentproto.FlowWhyPageGone.Text("example.com") || got.Heard != "b" {
		t.Errorf("gone: %+v, %v", got, ok)
	}
	if _, ok := sensedPage(l, flowWatch{Seen: true, Text: "a\nb"}, flowWatch{Seen: true, Text: "a"}, false); ok {
		t.Error("a page that could not be read counts")
	}
}

// TestACallGoesToItsRun with what it brought: its body, else its query with
// the secrets taken out.
func TestACallGoesToItsRun(t *testing.T) {
	env := newSensesEnv(t, t.TempDir())
	ctx := context.Background()
	if _, found := env.svc.TriggerFlowWebhook(ctx, "flow_1", "k", WebhookRequest{}); found {
		t.Error("found without an engine")
	}
	env.svc.SetFlowEngine(env.engine)
	if status, found := env.svc.TriggerFlowWebhook(ctx, " flow_1 ", "k", WebhookRequest{BodyText: " {} ", Query: "a=1"}); !found || status != http.StatusAccepted {
		t.Errorf("a call = %d, %v", status, found)
	}
	if _, found := env.svc.TriggerFlowWebhook(ctx, "rt_1", "k", WebhookRequest{Query: "state=ok&token=secret"}); found {
		t.Error("another address is taken for a run's")
	}
	if got := strings.Join(env.engine.asked, "\n"); got != "flow_1 k {}\nrt_1 k "+RedactWebhookQuery("state=ok&token=secret") || strings.Contains(got, "secret") {
		t.Errorf("handed on: %q", got)
	}
}
