package main

import (
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestRelaunchForInstallUsesExitThenOpenOrFallback(t *testing.T) {
	prevRelaunch := relaunchInstalledBundleFn
	prevQuit := relaunchQuitFn
	prevFallback := relaunchFallbackFn
	t.Cleanup(func() {
		relaunchInstalledBundleFn = prevRelaunch
		relaunchQuitFn = prevQuit
		relaunchFallbackFn = prevFallback
	})

	var quitCalls, fallbackCalls int
	relaunchInstalledBundleFn = func() bool { return true }
	relaunchQuitFn = func() { quitCalls++ }
	relaunchFallbackFn = func() { fallbackCalls++ }

	a := newApp()
	a.relaunchForInstall()
	if !a.allowQuit {
		t.Fatal("relaunchForInstall must allow quit")
	}
	if quitCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("expected exit-then-open relaunch: quit=%d fallback=%d", quitCalls, fallbackCalls)
	}

	relaunchInstalledBundleFn = func() bool { return false }
	a.relaunchForInstall()
	if quitCalls != 1 || fallbackCalls != 1 {
		t.Fatalf("expected fallback relaunch when bundle helper declines: quit=%d fallback=%d", quitCalls, fallbackCalls)
	}
}

func TestServerUpdateCountsOnlyCurrentDeviceAndClearsStaleBootstrapActiveTurns(t *testing.T) {
	prevStop := serverUpdateStop
	t.Cleanup(func() { serverUpdateStop = prevStop })

	var stopCalls int
	var lastForce bool
	serverUpdateStop = func(_ *app, force bool) {
		stopCalls++
		lastForce = force
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.domainUpd.localDomainReady = true
	a.server.domainUpd.localDomain = "domain-new"

	// Remote device has 2 running sessions (in both merged index and session views).
	remoteHost := "host:peer-game"
	remoteS1 := qualifyServerEntityID(remoteHost, "sess-r1")
	remoteS2 := qualifyServerEntityID(remoteHost, "sess-r2")
	a.gw.hosts = []kongproto.HostRecord{{ID: remoteHost, Label: "kong-game"}}
	a.gw.nodes = map[string]*meshNodeState{
		remoteHost: {
			agentIndex: qualifyAgentIndex(remoteHost, agentproto.IndexSnapshot{
				Revision: 1,
				Sessions: []agentproto.Session{
					{ID: "sess-r1", Status: "running"},
					{ID: "sess-r2", Status: "running"},
				},
			}),
		},
	}
	svRemote := a.agent.ensureSessionView(remoteS1)
	svRemote.status = "running"
	svRemote.activeTurnID = "turn-remote"

	// Bootstrap arrives while 1 local session is still running.
	a.acceptServerStatus(kongproto.ServerStatus{
		Running:      true,
		ServerDomain: "domain-old",
		ActiveTurns:  1,
	})
	a.recordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 10,
		Sessions: []agentproto.Session{
			{ID: "sess-local-1", Status: "running"},
		},
	})

	if got := a.runningSessionCount(); got != 1 {
		t.Fatalf("runningSessionCount = %d, want 1 (ignore remote sessions)", got)
	}
	if got, known := a.serverUpdateTurns(); !known || got != 1 {
		t.Fatalf("serverUpdateTurns = (%d, %v), want (1, true)", got, known)
	}
	if !a.server.domainUpd.updatePromptOpen {
		t.Fatal("expected server update prompt open while 1 local session is running")
	}
	if stopCalls != 0 {
		t.Fatalf("expected no restart while local session is running, got %d", stopCalls)
	}
	if !a.hasActiveAgentTurn() {
		t.Fatal("expected hasActiveAgentTurn == true while local session is running")
	}

	// Render the prompt while 1 local session is running (should show 1, not 3).
	tt := newTester(t, a)
	tt.Frame()
	if !tt.HasText("1 running session") {
		t.Fatalf("expected prompt to warn about 1 local running session, texts=%v", tt.Texts())
	}

	// User chooses "When Idle" while local session is still running.
	a.applyServerUpdateWhenIdle()
	if stopCalls != 0 {
		t.Fatalf("expected restart deferred while local session still runs, got %d", stopCalls)
	}

	// Local session completes via live agent_index_delta while both remote sessions keep running.
	deltaRaw, err := json.Marshal(agentproto.IndexDelta{
		BaseRevision: 10,
		Revision:     11,
		UpsertedSessions: []agentproto.Session{
			{ID: "sess-local-1", Status: "idle"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !a.handleAgentServerEvent("agent_index_delta", deltaRaw) {
		t.Fatal("expected agent_index_delta to be applied")
	}

	// Stale bootstrap ActiveTurns must reconcile to 0 and ignore remote running sessions.
	if a.server.status.ActiveTurns != 0 {
		t.Fatalf("stale ActiveTurns = %d, want 0 after local session completed", a.server.status.ActiveTurns)
	}
	if got := a.localServerActiveTurns(); got != 0 {
		t.Fatalf("localServerActiveTurns = %d, want 0", got)
	}
	if a.hasActiveAgentTurn() {
		t.Fatalf("hasActiveAgentTurn = true with only remote sessions %q, %q running; want false", remoteS1, remoteS2)
	}
	if got := a.serverStopDetail(); got != a.msg().ServerStopDetail() {
		t.Fatalf("serverStopDetail = %q, want idle detail %q", got, a.msg().ServerStopDetail())
	}
	if stopCalls != 1 || lastForce {
		t.Fatalf("expected automatic non-forced restart once local sessions became idle: calls=%d force=%v", stopCalls, lastForce)
	}
}

func TestServerUpdatePromptDoesNotShowZeroInterruptedSessionsWhenIdle(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.domainUpd.localDomainReady = true
	a.server.domainUpd.localDomain = "domain-new"
	a.server.domainUpd.updatePending = true
	a.server.domainUpd.updateManual = true
	a.agent.indexLoaded = true

	// Only a remote session is active; local device is idle.
	a.agent.index.Sessions = []agentproto.Session{
		{ID: qualifyServerEntityID("host:peer-remote", "sess-r1"), Status: "running"},
	}

	a.openServerUpdatePrompt()
	tt := newTester(t, a)
	tt.Frame()
	if tt.HasText("0 running session") {
		t.Fatalf("prompt must not show 0 running sessions when idle, texts=%v", tt.Texts())
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), a.msg().ServerUpdatePendingDetail()) {
		t.Fatalf("expected idle pending detail %q, texts=%v", a.msg().ServerUpdatePendingDetail(), tt.Texts())
	}
}
