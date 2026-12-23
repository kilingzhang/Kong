//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

var sessionEvents = []string{agentproto.BotEventSessionFinished, agentproto.BotEventSessionFailed, agentproto.BotEventSessionWaiting}

// openRequest opens a real approval request in the user's session and waits
// until the index shows it. It stays open until the test ends.
func (e *botEnv) openRequest(t *testing.T, requestID, command string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := agentproto.PendingRequest{ID: requestID, Kind: agentproto.PendingRequestCommandExecution, SessionID: e.work.ID, ItemID: requestID + "-item", Command: command}
	go func() {
		_, _ = e.svc.WaitPendingRequest(ctx, req, nil, func(dec agentproto.RequestDecision) (any, string, error) { return dec, dec.Action, nil })
	}()
	waitForSessionIndex(t, e.svc, e.work.ID, 2*time.Second, func(s agentproto.Session) bool {
		return s.TopPending != nil && s.TopPending.ID == requestID
	})
}

// Each event of a session starts the routine once and says what happened. A
// session starting or running is not an event.
func TestSessionEventsStartRoutines(t *testing.T) {
	env := newBotEnv(t, nil)
	r := env.addRoutine(t, "Session watch", onEvents("", sessionEvents...))
	env.setWork(t, func(st *agentproto.Session) { st.Status = "running" })
	env.tick()
	env.noPrompts(t, 0, "a session that only runs")

	step := func(want string) {
		t.Helper()
		n := len(env.driver.allPrompts())
		env.tick()
		env.tick() // the same state twice is one event
		env.waitPrompts(t, n+1)
		env.waitRuns(t, r.ID, n+1)
		env.noPrompts(t, n+1, want)
		mustContain(t, "the run's prompt", env.driver.lastPrompt(), want)
	}
	session := fmt.Sprintf("- Session %q (%s, project %q) ", "Fix release script", env.work.ID, "Kong")
	env.setWork(t, func(st *agentproto.Session) {
		finishedTurn("turn-1", "Rewrote the release script.")(st)
		st.Status = "idle"
	})
	step(session + "finished: Rewrote the release script. Tests passed.")
	env.setWork(t, failedTurn("turn-2", "exit status 1\nlong log"))
	step(session + "failed: exit status 1")
	env.openRequest(t, "req-1", "git push origin main")
	step(session + "is waiting for the user: approve a command: git push origin main")
}

// What narrows an event trigger: session, project, computer. A bot's own
// work, its chat, and archived sessions start nothing.
func TestEventTriggerMatching(t *testing.T) {
	base := botEvent{Kind: agentproto.BotEventSessionFailed, SessionID: "sess-1", Session: "Fix release script", ProjectID: "proj-1", Project: "Kong"}
	with := func(f func(*agentproto.BotTrigger)) agentproto.BotTrigger {
		tr := onEvents("", agentproto.BotEventSessionFailed)
		f(&tr)
		return tr
	}
	remote, bot := base, base
	remote.Computer, bot.BotWork = "Studio", true
	cases := []struct {
		name string
		t    agentproto.BotTrigger
		e    botEvent
		want bool
	}{
		{"any session", with(func(*agentproto.BotTrigger) {}), base, true},
		{"another event", onEvents("", agentproto.BotEventSessionFinished), base, false},
		{"session by title", with(func(t *agentproto.BotTrigger) { t.Session = "fix release script" }), base, true},
		{"session by ID", with(func(t *agentproto.BotTrigger) { t.Session = "sess-1" }), base, true},
		{"another session", with(func(t *agentproto.BotTrigger) { t.Session = "Docs" }), base, false},
		{"project", with(func(t *agentproto.BotTrigger) { t.Project = "kong" }), base, true},
		{"another project", with(func(t *agentproto.BotTrigger) { t.Project = "Other" }), base, false},
		{"this computer", with(func(t *agentproto.BotTrigger) { t.Device = "MacBook" }), base, true},
		{"this computer, remote session", with(func(t *agentproto.BotTrigger) { t.Device = "MacBook" }), remote, false},
		{"that computer", with(func(t *agentproto.BotTrigger) { t.Device = "studio" }), remote, true},
		{"a bot's work", with(func(*agentproto.BotTrigger) {}), bot, false},
	}
	for _, c := range cases {
		if got := botTriggerMatches(c.t, c.e, "MacBook"); got != c.want {
			t.Errorf("%s: matches = %v, want %v", c.name, got, c.want)
		}
	}
	archived := agentproto.Session{ArchivedAt: ptr(int64(1))}
	chat := agentproto.Session{BotID: "bot_a", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	if botWatchesSession(archived) || botWatchesSession(chat) || !botWatchesSession(agentproto.Session{BotID: "bot_a"}) {
		t.Fatal("bots watch live sessions, their own work included, but not bot chats")
	}
}

// A filter in plain words is judged by System One. Without it the run starts
// and the bot judges.
func TestEventFilters(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sys   *fakeSystemOne
		wakes bool
	}{
		{"matches", &fakeSystemOne{scores: map[string]float64{"matches": 0.9}}, true},
		{"does not match", &fakeSystemOne{scores: map[string]float64{"matches": 0.1}}, false},
		{"System One is down", &fakeSystemOne{fail: true}, true},
		{"no System One", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newBotEnv(t, tc.sys)
			env.addRoutine(t, "Release watch", onEvents("a failed release", sessionEvents...))
			env.setWork(t, failedTurn("turn-1", "exit status 1"))
			env.tick()
			if tc.wakes {
				prompt := env.waitPrompts(t, 1)[0]
				mustContain(t, "the prompt", prompt, "The trigger only wants: a failed release. If this is not that, end quietly.")
			} else {
				botWait(t, "System One to be asked", func() bool { return len(tc.sys.asked()) == 1 })
				env.noPrompts(t, 0, "an event the filter turned down")
			}
			if tc.sys != nil {
				mustContain(t, "what System One was asked", tc.sys.asked()[0], `"wanted":"a failed release"`, `"session":"Fix release script"`)
			}
		})
	}
}

// What happened while Kong was off is news when it starts again. Sessions
// this server has not seen yet are not, unless they changed since.
func TestSessionEventsAcrossRestarts(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	proj, _, err := env.svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env.work, _, err = env.svc.CreateSession(proj.ID, "Fix release script", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	env.bot = env.createBot(t, "Watcher")
	r := env.addRoutine(t, "Session watch", onEvents("", sessionEvents...))
	env.tick()
	// It finishes just as Kong stops, too late for another look.
	env.svc.bots.mu.Lock()
	env.svc.bots.engine.observeAt = env.clock.Now().Add(time.Hour)
	env.svc.bots.mu.Unlock()
	env.setWork(t, finishedTurn("turn-1", "Rewrote it."))
	_ = env.svc.Close()

	env2 := newBotEnvAt(t, stateDir, "")
	env2.bot, env2.work = env.view(t, env.bot.ID), env.work
	env2.clock.Advance(time.Hour)
	var mu sync.Mutex
	var peers []SessionComputer
	env2.svc.SetSessionDirectory(SessionDirectory{Computers: func() []SessionComputer {
		mu.Lock()
		defer mu.Unlock()
		return peers
	}})
	env2.tick()
	env2.waitRuns(t, r.ID, 1)
	mustContain(t, "the prompt after a restart", env2.driver.lastPrompt(), "finished: Rewrote it.")

	// Another computer connects with old work and then changes it.
	old := agentproto.Session{ID: "sess-studio", Title: "Ship the iPad build", Status: "idle", UpdatedAt: 1}
	finishedTurn("turn-9", "Archived the build.")(&old)
	set := func(sessions ...agentproto.Session) {
		mu.Lock()
		peers = []SessionComputer{{HostID: "host-studio", Name: "Studio", Sessions: sessions}}
		mu.Unlock()
		env2.later(time.Minute)
	}
	set(old)
	env2.noPrompts(t, 1, "a computer's old sessions appearing")
	// It drops off, and fails while it is away.
	mu.Lock()
	peers = nil
	mu.Unlock()
	env2.later(time.Hour)
	failedTurn("turn-10", "Signing failed")(&old)
	set(old)
	env2.waitRuns(t, r.ID, 2)
	mustContain(t, "the prompt", env2.driver.lastPrompt(), `Session "Ship the iPad build" (sess-studio, on "Studio") failed: Signing failed`)
}

func TestDiffBotSessionsTakesStockAndForgets(t *testing.T) {
	done := agentproto.Session{ID: "a", Title: "A", UpdatedAt: 50}
	finishedTurn("turn-1", "Done.")(&done)
	list := []computerSession{{Session: done}}
	events, marks := diffBotSessions(botSessionWatch{}, list, 100)
	if len(events) != 0 || marks["a"].Turn != "turn-1" {
		t.Fatalf("the first look = %+v, %+v; want only stock taken", events, marks)
	}
	// A session new since the last look is news; one quiet since is not.
	known := botSessionWatch{marks: map[string]botSessionMark{}, known: true, lastMs: 60}
	if events, _ := diffBotSessions(known, list, 100); len(events) != 0 {
		t.Fatalf("a quiet session that appeared = %+v", events)
	}
	known.lastMs = 40
	if events, _ := diffBotSessions(known, list, 100); len(events) != 1 || events[0].Kind != agentproto.BotEventSessionFinished {
		t.Fatalf("a session that finished since = %+v", events)
	}
	// Gone sessions keep their mark for a while.
	_, gone := diffBotSessions(botSessionWatch{marks: marks, known: true, lastMs: 100}, nil, 200)
	if gone["a"].GoneMs != 200 || gone["a"].Turn != "turn-1" {
		t.Fatalf("a session not listed = %+v, want its mark kept", gone)
	}
	if events, back := diffBotSessions(botSessionWatch{marks: gone, known: true, lastMs: 200}, list, 300); len(events) != 0 || back["a"].GoneMs != 0 {
		t.Fatalf("the same session back = %+v, %+v", events, back)
	}
	if _, late := diffBotSessions(botSessionWatch{marks: gone, known: true, lastMs: 200}, nil, 200+botMarkKeep.Milliseconds()); len(late) != 0 {
		t.Fatalf("a long gone session = %+v, want it forgotten", late)
	}
	// What needs the user comes first, and tests that failed count as a failure.
	red := agentproto.Session{ID: "b", Title: "B", UpdatedAt: 90, Triage: &agentproto.SessionTriageState{TurnID: "t", Summary: "Tried.", TestStatus: "failed"}}
	waits := agentproto.Session{ID: "c", Title: "C", UpdatedAt: 90, PendingCount: 1}
	events, _ = diffBotSessions(known, []computerSession{{Session: done}, {Session: red}, {Session: waits}}, 100)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if want := []string{agentproto.BotEventSessionWaiting, agentproto.BotEventSessionFailed, agentproto.BotEventSessionFinished}; !slices.Equal(kinds, want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
}

// A computer has to stay online or offline for a while before it counts.
func TestDeviceEventsWaitForTheConnectionToSettle(t *testing.T) {
	env := newBotEnv(t, nil)
	var mu sync.Mutex
	online := true
	env.svc.SetBotDevices(func() []BotDevice {
		mu.Lock()
		defer mu.Unlock()
		return []BotDevice{{HostID: "me", Name: "MacBook", Online: true, Self: true}, {HostID: "host-studio", Name: "Studio", Online: online}}
	})
	set := func(on bool) {
		mu.Lock()
		online = on
		mu.Unlock()
	}
	r := env.addRoutine(t, "Studio watch", agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Device: "Studio",
		Events: []string{agentproto.BotEventDeviceOnline, agentproto.BotEventDeviceOffline}})
	env.tick()
	set(false)
	env.later(time.Minute)
	set(true)
	env.later(time.Minute)
	env.later(5 * time.Minute)
	env.noPrompts(t, 0, "a short drop")
	set(false)
	env.later(time.Minute)
	env.later(botDeviceHold)
	env.waitRuns(t, r.ID, 1)
	mustContain(t, "the prompt", env.driver.lastPrompt(), `The computer "Studio" went offline.`)
	set(true)
	env.later(time.Minute)
	env.later(botDeviceHold)
	env.waitRuns(t, r.ID, 2)
	mustContain(t, "the prompt", env.driver.lastPrompt(), `The computer "Studio" came online.`)
}

// TestSessionListCoversEveryComputer checks that a bot's chat lists every
// project on every computer by default, an ordinary session its own project
// wherever the chats live, and that a computer that is off is named.
func TestSessionListCoversEveryComputer(t *testing.T) {
	env := newBotEnv(t, nil)
	env.svc.SetSessionDirectory(SessionDirectory{Self: "here", Computers: func() []SessionComputer {
		return []SessionComputer{{HostID: "studio", Name: "Studio", Sessions: []agentproto.Session{
			{ID: "sess-studio", ProjectID: "proj-ipad", Title: "Ship the iPad build", Status: "idle"},
			{ID: "sess-same", ProjectID: env.work.ProjectID, ProjectHost: "here", Title: "Same project, agent there", Status: "idle"},
			{ID: "sess-namesake", ProjectID: env.work.ProjectID, Title: "Another project with that ID", Status: "idle"},
			{ID: "sess-old", Title: "Old work", Status: "archived", ArchivedAt: ptr(int64(1))},
		}}}
	}})
	list := func(callerID, args string) (map[string]string, []string) {
		t.Helper()
		raw, err := env.svc.HandleSessionListMCP(t.Context(), callerID, json.RawMessage(args))
		if err != nil {
			t.Fatalf("session_list: %v", err)
		}
		var out struct {
			Sessions []sessionListEntry `json:"sessions"`
			Offline  []string           `json:"offline_computers"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		got := map[string]string{}
		for _, e := range out.Sessions {
			got[e.SessionID] = e.Computer
		}
		return got, out.Offline
	}
	got, offline := list(env.bot.ChatSessionID, "")
	if c, ok := got[env.work.ID]; !ok || c != "" {
		t.Fatalf("bot's list = %v, want the session in another project here", got)
	}
	if got["sess-studio"] != "Studio" || got["sess-same"] != "Studio" {
		t.Fatalf("bot's list = %v, want the Studio sessions", got)
	}
	if _, ok := got["sess-old"]; ok {
		t.Fatalf("bot's list = %v, want no archived session", got)
	}
	if !slices.Equal(offline, []string{"Studio"}) {
		t.Fatalf("offline computers = %v, want Studio", offline)
	}
	got, _ = list(env.work.ID, "")
	if want := map[string]string{env.work.ID: "", "sess-same": "Studio"}; !maps.Equal(got, want) {
		t.Fatalf("ordinary session's list = %v, want %v: its own project, wherever the chats live", got, want)
	}
	if got, _ = list(env.work.ID, `{"project_id":"*"}`); got["sess-studio"] != "Studio" {
		t.Fatalf("ordinary session's list of every project = %v, want the Studio session", got)
	}
}

// TestSessionSearchCoversEveryComputer checks that a search runs on the user's
// other computers too: their hits join this computer's, newest first and
// naming the computer, a computer it could not search is listed, and a search
// that comes from another computer stays here.
func TestSessionSearchCoversEveryComputer(t *testing.T) {
	env := newBotEnv(t, nil)
	var asked []string
	var mu sync.Mutex
	newer := time.Now().Add(time.Hour).UnixMilli()
	env.svc.SetSessionDirectory(SessionDirectory{
		Self: "here",
		Computers: func() []SessionComputer {
			return []SessionComputer{{HostID: "studio", Name: "Studio", Online: true}, {HostID: "laptop", Name: "Laptop"}}
		},
		Call: func(_ context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			mu.Lock()
			asked = append(asked, device+" "+in.Tool+" "+string(in.Args))
			mu.Unlock()
			return json.RawMessage(fmt.Sprintf(`{"query":"release","hits":[
			{"session_id":"sess-studio","title":"Release the iPad build","updated_at_ms":%d,"snippets":["...release notes..."]},
			{"session_id":%q,"title":"Fix release script","updated_at_ms":%d}]}`, newer, env.work.ID, newer)), nil
		},
	})
	search := func(ctx context.Context, callerID string) (hits []string, unsearched []unsearchedComputer) {
		t.Helper()
		raw, err := env.svc.HandleSessionSearchMCP(ctx, callerID, json.RawMessage(`{"query":"release"}`))
		if err != nil {
			t.Fatalf("session_search: %v", err)
		}
		var out struct {
			Hits       []sessionSearchHit   `json:"hits"`
			Unsearched []unsearchedComputer `json:"unsearched_computers"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		for _, h := range out.Hits {
			hits = append(hits, h.SessionID+"@"+h.Computer)
		}
		return hits, out.Unsearched
	}

	for i, callerID := range []string{env.bot.ChatSessionID, env.work.ID} {
		hits, unsearched := search(t.Context(), callerID)
		if want := []string{"sess-studio@Studio", env.work.ID + "@"}; !slices.Equal(hits, want) {
			t.Fatalf("hits = %v, want %v: newest first, a session found on both computers once, as this one's", hits, want)
		}
		if len(unsearched) != 1 || unsearched[0].Computer != "Laptop" || unsearched[0].Reason != ErrPeerOffline.Error() {
			t.Fatalf("unsearched computers = %+v, want Laptop, not connected", unsearched)
		}
		if len(asked) != i+1 || asked[i] != `studio session_search {"query":"release"}` {
			t.Fatalf("other computers were asked %q, want the query once each time", asked)
		}
	}

	hits, unsearched := search(WithCallerElsewhere(t.Context(), agentproto.SessionCaller{Device: "studio"}), "")
	if !slices.Equal(hits, []string{env.work.ID + "@"}) || len(unsearched) != 0 || len(asked) != 2 {
		t.Fatalf("a search from another computer = %v, unsearched %v, asked %v; want this computer's hits only", hits, unsearched, asked)
	}
}
