package threaddetails

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveCardLayoutMatchesT3Code(t *testing.T) {
	for _, w := range []float32{0, 420, 760, 800, 900, 979} {
		if _, ok := ResolveCardLayout(w, 800, ChatLanePadding, MinChatWidth, 0); ok {
			t.Fatalf("paneW=%.0f should fall back to popover mode", w)
		}
	}
	for _, w := range []float32{980, 1072, 1152, 1440, 1800} {
		pl, ok := ResolveCardLayout(w, 800, ChatLanePadding, MinChatWidth, 0)
		if !ok {
			t.Fatalf("paneW=%.0f should allow inline mode", w)
		}
		if pl.Width != CardWidth || pl.Right != CardGap || pl.X != w-CardWidth-CardGap {
			t.Fatalf("paneW=%.0f unexpected placement: %+v", w, pl)
		}
	}
	if _, ok := ResolveCardLayout(1200, 180, ChatLanePadding, MinChatWidth, 0); ok {
		t.Fatal("expected short pane to fall back to popover")
	}
}

func TestResolveChatCanvasLayoutClearsCard(t *testing.T) {
	const maxChatW = float32(840)
	wideCard, ok := ResolveCardLayout(2000, 900, ChatLanePadding, MinChatWidth, 0)
	if !ok {
		t.Fatal("expected inline card at 2000px")
	}
	wideLane := ResolveChatCanvasLayout(2000, ChatLanePadding, maxChatW, &wideCard)
	if wideLane.InsetEnd != 0 || math.Abs(float64(wideLane.Left-(2000-maxChatW)/2)) > 0.01 {
		t.Fatalf("expected centered chat on ultra-wide canvas, got %+v", wideLane)
	}
}

func TestResolveCardDensityAndLineageWindow(t *testing.T) {
	if got := ResolveCardDensity(400, 320, 180); got != DensityFull {
		t.Fatalf("got %q, want full", got)
	}
	if got := ResolveCardDensity(260, 320, 180); got != DensityCompact {
		t.Fatalf("got %q, want compact", got)
	}
	if got := ResolveCardDensity(160, 320, 180); got != DensityEssential {
		t.Fatalf("got %q, want essential", got)
	}
	shown, hidden := ResolveLineageWindow(18, 0)
	if shown != LineageInitialCount || hidden != 12 {
		t.Fatalf("got (%d, %d), want (%d, 12)", shown, hidden, LineageInitialCount)
	}
}

func TestIsFinishedSubagentStatus(t *testing.T) {
	if !IsFinishedSubagentStatus(agentproto.SubagentStatusCompleted) || !IsFinishedSubagentStatus("error") {
		t.Fatal("expected settled statuses to return true")
	}
	if IsFinishedSubagentStatus(agentproto.SubagentStatusRunning) {
		t.Fatal("expected running status to return false")
	}
}

func TestCollectBranchListsAndPaneMenus(t *testing.T) {
	branches := []kongrpc.FSGitBranchItem{
		{Name: "main", Current: true},
		{Name: "feat/one"},
		{Name: "origin/feat/one", Remote: true},
	}
	res := collectBranchLists(branches, "feat")
	if !res.hasAnyRemote || res.exactLocal || len(res.localList) != 1 || len(res.remoteList) != 1 {
		t.Fatalf("unexpected branch filter result: %+v", res)
	}

	st := PaneState{
		Branch: &BranchState{WorkspacePopoverOpen: true},
		Commit: &CommitState{},
		MenusA: &MenusAState{BranchMenuOpen: true},
		MenusB: &MenusBState{},
		Layout: &LayoutState{},
	}
	if !st.AnyMenuOpen() {
		t.Fatal("expected AnyMenuOpen=true")
	}
	st.DismissTransient()
	if st.AnyMenuOpen() || st.Branch.WorkspacePopoverOpen {
		t.Fatal("expected DismissTransient to clear menus and popover")
	}

	tx := locales.In("en")
	if GitActionLabel(tx, "commit", "") == "" || ProjectScriptIconRef("test") != kit.ScriptTestIcon {
		t.Fatal("unexpected helper outputs")
	}
}

func TestClaudeCronRowTitle(t *testing.T) {
	cases := map[string]string{
		"/loop 10m Refactor the project in Rust":   "Refactor the project in Rust",
		"/loop /agents-skills:review Check layout": "Check layout",
		"/proactive 10m Check the deploy\nsecond":  "Check the deploy",
		"Inspect the interaction design\nsecond":   "Inspect the interaction design",
		`/loop 10m <session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference> Check the logs`: "排查设备卡死 Check the logs",
	}
	for input, want := range cases {
		if got := claudeCronRowTitle(input); got != want {
			t.Fatalf("claudeCronRowTitle(%q) = %q, want %q", input, got, want)
		}
	}
	if !isClaudeCronIntervalToken("10m") || !isClaudeCronIntervalToken("2H") || isClaudeCronIntervalToken("m10") {
		t.Fatal("unexpected interval token detection")
	}
}

func TestSessionServicePresentationHelpers(t *testing.T) {
	tx := locales.In("en")
	if got := sessionServiceStateLabel(tx, agentproto.SessionServiceRunning); got != "Running" {
		t.Fatalf("running label = %q", got)
	}
	if got := sessionServiceStateLabel(tx, agentproto.SessionServiceFailed); got != "Failed" {
		t.Fatalf("failed label = %q", got)
	}
	if !sessionServiceIsLive(agentproto.SessionServiceStarting) ||
		!sessionServiceIsLive(agentproto.SessionServiceRunning) ||
		sessionServiceIsLive(agentproto.SessionServiceStopped) ||
		sessionServiceIsLive(agentproto.SessionServiceFailed) {
		t.Fatal("unexpected live service states")
	}
	if got := shortServiceCommand("  npm   run dev\n--host 0.0.0.0  "); got != "npm run dev" {
		t.Fatalf("shortServiceCommand = %q", got)
	}
	first := []agentproto.SessionService{{ID: "a", Name: "web", State: agentproto.SessionServiceRunning, Port: 3000, UpdatedAtMs: 1}}
	if !sameSessionServices(first, append([]agentproto.SessionService(nil), first...)) {
		t.Fatal("expected identical service lists to compare equal")
	}
	changed := append([]agentproto.SessionService(nil), first...)
	changed[0].State = agentproto.SessionServiceFailed
	if sameSessionServices(first, changed) {
		t.Fatal("expected changed service state to compare different")
	}
	if got := sessionServiceDisplayName(agentproto.SessionService{ID: "svc-1"}); got != "svc-1" {
		t.Fatalf("display name = %q", got)
	}
}

type serviceCacheTestHost struct {
	Host
	services  []agentproto.SessionService
	listCalls atomic.Int32
	stopCalls atomic.Int32
}

func (h *serviceCacheTestHost) HasGateway() bool                    { return true }
func (h *serviceCacheTestHost) NormalizeServerID(sid string) string { return sid }
func (h *serviceCacheTestHost) PostHubUIUpdate(fn func())           { fn() }
func (h *serviceCacheTestHost) InvalidateAllWindows()               {}
func (h *serviceCacheTestHost) QueueErrorToast(error)               {}
func (h *serviceCacheTestHost) CallNodeSessionServicesList(context.Context, string, string) ([]agentproto.SessionService, error) {
	h.listCalls.Add(1)
	return append([]agentproto.SessionService(nil), h.services...), nil
}
func (h *serviceCacheTestHost) CallNodeSessionServiceStop(_ context.Context, _, _, serviceID string) (agentproto.SessionService, error) {
	h.stopCalls.Add(1)
	return agentproto.SessionService{ID: serviceID, State: agentproto.SessionServiceStopped}, nil
}

func TestCachedSessionServicesRefreshesOnDemandAndAfterStop(t *testing.T) {
	host := &serviceCacheTestHost{
		services: []agentproto.SessionService{{
			ID: "svc-1", Name: "web", Command: "npm run dev", Port: 3000, State: agentproto.SessionServiceRunning,
		}},
	}
	ctrl := NewController(host)
	waitFor := func(cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timed out waiting for service cache")
	}

	ctrl.CachedSessionServices("local", "sess-1")
	waitFor(func() bool { return len(ctrl.CachedSessionServices("local", "sess-1")) == 1 })
	ctrl.CachedSessionServices("local", "sess-1")
	time.Sleep(5 * time.Millisecond)
	if got := host.listCalls.Load(); got != 1 {
		t.Fatalf("list calls within cache TTL = %d, want 1", got)
	}

	ctrl.StopSessionService("local", "sess-1", "svc-1")
	waitFor(func() bool { return host.stopCalls.Load() == 1 && host.listCalls.Load() == 2 })
}

type serverListTestHost struct {
	Host
	mu      sync.Mutex
	servers map[string][]LocalDevServerEntry // by session
	fail    error
	status  string
	calls   int
}

func (h *serverListTestHost) HasGateway() bool                    { return true }
func (h *serverListTestHost) NormalizeServerID(sid string) string { return sid }
func (h *serverListTestHost) InvalidateAllWindows()               {}
func (h *serverListTestHost) QueueErrorToast(error)               {}
func (h *serverListTestHost) BlockEffectiveServerAndRoot(string) (string, string, agentproto.Project, bool) {
	return "local", "/project", agentproto.Project{}, true
}
func (h *serverListTestHost) SessionViewInfo(string) SessionViewInfo {
	return SessionViewInfo{Status: h.status}
}
func (h *serverListTestHost) PostHubUIUpdate(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
}
func (h *serverListTestHost) CallNodeWorkspacePortsList(_ context.Context, _, _, sessionID string) ([]LocalDevServerEntry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	return slices.Clone(h.servers[sessionID]), h.fail
}
func (h *serverListTestHost) CallNodeWorkspacePortStop(_ context.Context, _, _, sessionID string, pid int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.servers[sessionID] = slices.DeleteFunc(h.servers[sessionID], func(s LocalDevServerEntry) bool { return s.PID == pid })
	return nil
}

func TestServersOfTwoChatsInOneFolderStayApart(t *testing.T) {
	host := &serverListTestHost{servers: map[string][]LocalDevServerEntry{
		"a": {{PID: 11, Port: 3000}}, "b": {{PID: 12, Port: 4000}},
	}}
	ctrl := NewController(host)
	ports := func(session string) []int {
		host.mu.Lock()
		defer host.mu.Unlock()
		var out []int
		for _, server := range ctrl.CachedLocalDevServers("block-"+session, session) {
			out = append(out, server.Port)
		}
		return out
	}
	calls := func() int {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.calls
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !cond(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("timed out: " + what)
			}
		}
	}
	// Both are on screen, so both are asked for in turn.
	wait("both lists", func() bool {
		a, b := ports("a"), ports("b")
		if slices.Contains(a, 4000) || slices.Contains(b, 3000) {
			t.Fatalf("a chat shows the other's server: %v %v", a, b)
		}
		return len(a) == 1 && len(b) == 1
	})
	for range 20 {
		ports("a")
		ports("b")
	}
	if got := calls(); got != 2 {
		t.Fatalf("two chats side by side asked %d times, want 2", got)
	}

	// The end of a turn asks again, and a computer that does not answer
	// takes nothing off the list.
	host.mu.Lock()
	host.status, host.fail = "idle", errors.New("away")
	host.mu.Unlock()
	ports("a")
	wait("the list after a turn", func() bool { return calls() == 3 })
	if got := ports("a"); !slices.Equal(got, []int{3000}) {
		t.Fatalf("the list after a failed call = %v", got)
	}

	host.mu.Lock()
	host.fail = nil
	ctrl.StopWorkspaceDevServer("block-a", "a", 11)
	if !ctrl.stoppingDevServer("block-a", "a", 11) {
		t.Fatal("the button does not say that the server is stopping")
	}
	host.mu.Unlock()
	wait("the stopped server to leave", func() bool { return len(ports("a")) == 0 })
	if got := ports("b"); !slices.Equal(got, []int{4000}) {
		t.Fatalf("stopping a server of one chat changed the other: %v", got)
	}
}
