package main

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestServerUpdateCountsOnlyCurrentDeviceAndClearsStaleBootstrapActiveTurns(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.shell().ServerUpdate.LocalDomainReady = true
	a.shell().ServerUpdate.LocalDomain = "domain-new"

	var stopCalls int
	var lastForce bool
	a.shell().ServerUpdate.StopHook = func(force bool) {
		stopCalls++
		lastForce = force
	}

	// Remote device has 2 running sessions (in both merged index and session views).
	remoteHost := "host:peer-game"
	remoteS1 := qualifyServerEntityID(remoteHost, "sess-r1")
	remoteS2 := qualifyServerEntityID(remoteHost, "sess-r2")
	a.gw.Hosts = []kongproto.HostRecord{{ID: remoteHost, Label: "kong-game"}}
	a.gw.Nodes = map[string]*meshNodeState{
		remoteHost: {
			AgentIndex: gateway.QualifyAgentIndex(remoteHost, agentproto.IndexSnapshot{
				Revision: 1,
				Sessions: []agentproto.Session{
					{ID: "sess-r1", Status: "running"},
					{ID: "sess-r2", Status: "running"},
				},
			}),
		},
	}
	svRemote := a.chatCtrl().State.EnsureSessionView(remoteS1)
	svRemote.Status = "running"
	svRemote.ActiveTurnID = "turn-remote"

	// Bootstrap arrives while 1 local session is still running.
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{
		Running:      true,
		ServerDomain: "domain-old",
		ActiveTurns:  1,
	})
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 10,
		Sessions: []agentproto.Session{
			{ID: "sess-local-1", Status: "running"},
		},
	})

	if got := a.gwMgr().RunningSessionCount(); got != 1 {
		t.Fatalf("runningSessionCount = %d, want 1 (ignore remote sessions)", got)
	}
	if got, known := a.shell().ServerUpdateTurns(); !known || got != 1 {
		t.Fatalf("ServerUpdateTurns = (%d, %v), want (1, true)", got, known)
	}
	if !a.shell().ServerUpdate.UpdatePromptOpen {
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
	a.shell().ApplyServerUpdateWhenIdle()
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
	if !a.chatCtrl().HandleAgentServerEvent("agent_index_delta", deltaRaw) {
		t.Fatal("expected agent_index_delta to be applied")
	}

	// Stale bootstrap ActiveTurns must reconcile to 0 and ignore remote running sessions.
	if a.server.Status.ActiveTurns != 0 {
		t.Fatalf("stale ActiveTurns = %d, want 0 after local session completed", a.server.Status.ActiveTurns)
	}
	if got := a.gwMgr().LocalServerActiveTurns(); got != 0 {
		t.Fatalf("localServerActiveTurns = %d, want 0", got)
	}
	if a.hasActiveAgentTurn() {
		t.Fatalf("hasActiveAgentTurn = true with only remote sessions %q, %q running; want false", remoteS1, remoteS2)
	}
	if got := a.gwMgr().ServerStopDetail(); got != a.msg().ServerStopDetail() {
		t.Fatalf("serverStopDetail = %q, want idle detail %q", got, a.msg().ServerStopDetail())
	}
	if stopCalls != 1 || lastForce {
		t.Fatalf("expected automatic non-forced restart once local sessions became idle: calls=%d force=%v", stopCalls, lastForce)
	}
}

func TestServerUpdatePromptDoesNotShowZeroInterruptedSessionsWhenIdle(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.shell().ServerUpdate.LocalDomainReady = true
	a.shell().ServerUpdate.LocalDomain = "domain-new"
	a.shell().ServerUpdate.UpdatePending = true
	a.shell().ServerUpdate.UpdateManual = true
	a.chatCtrl().State.IndexLoaded = true

	// Only a remote session is active; local device is idle.
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{
		{ID: qualifyServerEntityID("host:peer-remote", "sess-r1"), Status: "running"},
	}

	a.shell().OpenServerUpdatePrompt()
	tt := newTester(t, a)
	tt.Frame()
	if tt.HasText("0 running session") {
		t.Fatalf("prompt must not show 0 running sessions when idle, texts=%v", tt.Texts())
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), a.msg().ServerUpdatePendingDetail()) {
		t.Fatalf("expected idle pending detail %q, texts=%v", a.msg().ServerUpdatePendingDetail(), tt.Texts())
	}
}

func TestServerUpdateCountsPinnedServiceAndBackgroundSessionsAsBusy(t *testing.T) {
	cases := []struct {
		name string
		sess agentproto.Session
	}{
		{name: "service pin", sess: agentproto.Session{ID: "sess-pinned", Status: "idle", PinnedByService: true}},
		{name: "background task", sess: agentproto.Session{ID: "sess-background", Status: "idle", BackgroundTaskCount: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.server.Connected = true
			a.shell().ServerUpdate.LocalDomainReady = true
			a.shell().ServerUpdate.LocalDomain = "domain-new"
			a.shell().ServerUpdate.UpdatePending = true
			a.shell().ServerUpdate.UpdatePrompted = false

			a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
				Revision: 1,
				Sessions: []agentproto.Session{tc.sess},
			})

			if got := a.gwMgr().LocalServerActiveTurns(); got != 1 {
				t.Fatalf("LocalServerActiveTurns = %d, want 1", got)
			}
			if got, known := a.shell().ServerUpdateTurns(); !known || got != 1 {
				t.Fatalf("ServerUpdateTurns = (%d, %v), want (1, true)", got, known)
			}
			a.shell().MaybeAdvanceServerUpdate()
			if !a.shell().ServerUpdate.UpdatePromptOpen {
				t.Fatal("expected update prompt while a pinned service or background task keeps the session busy")
			}
		})
	}
}

func TestServerUpdateAllowsDetachedServiceToSurvive(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.shell().ServerUpdate.LocalDomainReady = true
	a.shell().ServerUpdate.LocalDomain = "domain-new"
	a.shell().ServerUpdate.UpdatePending = true
	a.shell().ServerUpdate.UpdatePrompted = false

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Sessions: []agentproto.Session{{ID: "sess-service", Status: "idle", ActiveServiceCount: 1}},
	})

	if got := a.gwMgr().LocalServerActiveTurns(); got != 0 {
		t.Fatalf("LocalServerActiveTurns = %d, want 0 for a detached service", got)
	}
}
