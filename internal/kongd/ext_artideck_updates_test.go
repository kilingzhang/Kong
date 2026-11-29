//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func TestArtideckUpdatePairSelection(t *testing.T) {
	t.Parallel()
	rec := kongrpc.ExtensionRecord{
		UpstreamVersion: "1.102.9",
		CurrentVersion:  "1.102.9-kong.1",
		RuntimeVersion:  "1.25.0",
	}
	for _, tc := range []struct {
		name    string
		bundle  string
		runtime string
		want    bool
	}{
		{name: "same pair", bundle: "1.102.9", runtime: "1.25.0"},
		{name: "runtime upgrade", bundle: "1.102.9", runtime: "1.26.0", want: true},
		{name: "bundle upgrade", bundle: "1.103.0", runtime: "1.25.0", want: true},
		{name: "runtime downgrade", bundle: "1.103.0", runtime: "1.24.0"},
		{name: "bundle downgrade", bundle: "1.102.8", runtime: "1.26.0"},
		{name: "both upgrade", bundle: "1.103.0", runtime: "1.26.0", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := shouldUpdateArtideck(rec, tc.bundle, tc.runtime)
			if err != nil || got != tc.want {
				t.Fatalf("shouldUpdateArtideck = %t, %v, want %t", got, err, tc.want)
			}
		})
	}
	rec.RuntimeVersion = ""
	if update, err := shouldUpdateArtideck(rec, "1.102.9", "1.25.0"); err != nil || !update {
		t.Fatalf("unpinned Artideck runtime update = %t, %v", update, err)
	}
}

func TestArtideckUpdateSkipsIneligibleInstallations(t *testing.T) {
	var requests atomic.Int32
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", metadata.URL)
	for _, rec := range []kongrpc.ExtensionRecord{
		{},
		{ID: "artideck", State: kongrpc.ExtStateActive, Source: "official_catalog"},
		{ID: "artideck", State: kongrpc.ExtStateFailed, Enabled: true, Source: "official_catalog"},
		{ID: "artideck", State: kongrpc.ExtStateActive, Enabled: true, Source: "local_dev"},
		{ID: "artideck", State: kongrpc.ExtStateActive, Enabled: true, Source: "release_url"},
	} {
		m := &ExtensionManager{
			index:      kongrpc.ExtensionsIndex{Items: map[string]kongrpc.ExtensionRecord{"artideck": rec}},
			httpClient: metadata.Client(),
		}
		if m.checkArtideckUpdate(context.Background(), nil, false) {
			t.Fatalf("ineligible record scheduled idle retry: %+v", rec)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("ineligible records issued %d requests", got)
	}
}

func startMockArtideckUpdateRegistry(t *testing.T, initialVersion, nextVersion string) (*atomic.Bool, *atomic.Int32) {
	t.Helper()
	source := buildMockUpstreamArtideckTarball(t, "1.105.3")
	initial := buildArtideckRuntimeFixture(t, initialVersion)
	next := buildArtideckRuntimeFixture(t, nextVersion)
	var nextRelease atomic.Bool
	var sourceDownloads atomic.Int32
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v1.105.3","tarball_url":%q}`, base+"/source")
		case "/source":
			sourceDownloads.Add(1)
			_, _ = w.Write(source)
		case "/artideck/latest":
			version, data := initialVersion, initial
			if nextRelease.Load() {
				version, data = nextVersion, next
			}
			fmt.Fprintf(w, `{"name":"artideck","version":%q,"dist":{"tarball":%q,"integrity":%q}}`,
				version, base+"/runtime/"+version, artideckFixtureIntegrity(data))
		case "/runtime/" + initialVersion:
			_, _ = w.Write(initial)
		case "/runtime/" + nextVersion:
			_, _ = w.Write(next)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(registry.Close)
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_BUNDLE_URL", "")
	return &nextRelease, &sourceDownloads
}

func TestArtideckUpdateDefersForLiveView(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	nextRelease, sourceDownloads := startMockArtideckUpdateRegistry(t, initialVersion, nextVersion)
	m, err := NewExtensionManager(ExtensionManagerOptions{Config: daemonctl.Config{StateDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.Install(ctx, kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}
	ticket, err := m.IssueViewTicket(kongrpc.PluginIssueViewTicketInput{PluginID: "artideck"}, kongproto.Principal{})
	if err != nil {
		t.Fatal(err)
	}
	nextRelease.Store(true)
	if !m.checkArtideckUpdate(ctx, nil, false) {
		t.Fatal("live preview should schedule an idle retry")
	}
	assertUpdateStatus := func(state, runtime string) {
		t.Helper()
		status, err := m.Status(ctx, "artideck")
		if err != nil {
			t.Fatal(err)
		}
		if status.UpdateState != state || status.RuntimeVersion != runtime {
			t.Fatalf("Artideck state %q, runtime %q, detail %q, want %q and %q", status.UpdateState, status.RuntimeVersion, status.UpdateError, state, runtime)
		}
	}
	assertUpdateStatus("waiting_for_idle", initialVersion)
	if got := sourceDownloads.Load(); got != 1 {
		t.Fatalf("source downloaded %d times, want the initial install only", got)
	}
	m.ticketMu.Lock()
	entry := m.tickets[ticket.Ticket]
	entry.expiresAt = time.Now().Add(-time.Minute)
	m.tickets[ticket.Ticket] = entry
	m.ticketMu.Unlock()
	if m.checkArtideckUpdate(ctx, nil, false) {
		t.Fatal("expired preview should permit activation")
	}
	assertUpdateStatus("updated", nextVersion)
}

func startArtideckUpdateTestServer(t *testing.T) (*Server, *kongrpc.Client, string, chan struct{}) {
	t.Helper()
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	scrubLiveKongEnv(t)

	releaseTurn := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseTurn:
		default:
			close(releaseTurn)
		}
	})
	drv := newScriptedMockDriver(agentproto.DriverCodex, func(ctx context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		select {
		case <-releaseTurn:
		case <-ctx.Done():
		}
		ps.CompleteTurn(turnID, "completed", "done", "")
	})
	deps := isolatedResourceDeps(t)
	deps.AgentDrivers = map[string]agentsvc.ProviderDriver{
		agentproto.DriverCodex: drv,
	}
	srv, _, stateDir := startPhase1TestServer(t, daemonctl.Config{
		DisableMCPHTTP: true,
		AllowAnonymous: true,
	}, WithServerDeps(deps))
	cli, err := kongrpc.ConnectControl(t.Context(), kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: stateDir, SocketPath: srv.cfg.SocketPath},
		Endpoint: srv.cfg.Endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return srv, cli, stateDir, releaseTurn
}

func TestArtideckManualUpdateAppliesWithActiveTurnAndPreviewWS(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	nextRelease, _ := startMockArtideckUpdateRegistry(t, initialVersion, nextVersion)
	srv, cli, _, releaseTurn := startArtideckUpdateTestServer(t)

	ctx := t.Context()
	if _, err := srv.extMgr.Install(ctx, kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}
	projDir := t.TempDir()
	proj, _, err := srv.agent.AddProject("Artideck manual update", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.agent.StartTurn(ctx, sess.ID, "unrelated work", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, "active turn to start", func() bool {
		return srv.agent.ActiveTurnCount() == 1
	})

	// Open a live Artideck preview ticket and WebSocket while the unrelated turn is active.
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprint(w, `{"pid":1234}`)
		case "/ws":
			ws, wErr := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{})
			if wErr == nil {
				defer ws.ForceClose()
				for {
					if _, _, rErr := ws.ReadMessage(); rErr != nil {
						return
					}
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)
	stateFile := filepath.Join(projDir, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"url":%q}`, hub.URL+"/?key=test")), 0600); err != nil {
		t.Fatal(err)
	}
	var ticket kongrpc.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", ProjectRoot: projDir, SessionID: sess.ID, RouteKind: "hub",
	}, &ticket); err != nil {
		t.Fatal(err)
	}
	_, base := cli.HTTPClient(3 * time.Second)
	wsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+ticket.HubPrefix+"ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	cli.PrepareExtensionHTTPRequest(wsReq)
	wsReq.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
	ws, err := kongrpc.DialWebSocketWithOptions(ctx, cli.DialRaw, ticket.HubPrefix+"ws", kongrpc.WsDialOptions{Host: wsReq.Host, Headers: wsReq.Header})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.ForceClose() })

	nextRelease.Store(true)
	if !srv.extMgr.checkArtideckUpdate(ctx, srv.agent, false) {
		t.Fatal("automatic background update should defer while turn and live preview are active")
	}
	st, err := srv.extMgr.Status(ctx, "artideck")
	if err != nil || st.UpdateState != "waiting_for_idle" {
		t.Fatalf("expected waiting_for_idle before manual check, got %+v (%v)", st, err)
	}

	// Explicit manual check_update must apply without stalling on unrelated active turns or open preview WS.
	var checkOut kongrpc.ExtensionStatusInfo
	if _, err := cli.Call(ctx, "plugin.check_update", json.RawMessage(`{"id":"artideck"}`), &checkOut); err != nil {
		t.Fatalf("plugin.check_update: %v", err)
	}
	waitForCondition(t, 10*time.Second, "manual Artideck update to finish while turn and WS remain open", func() bool {
		cur, sErr := srv.extMgr.Status(ctx, "artideck")
		return sErr == nil && cur.UpdateState == "updated" && cur.RuntimeVersion == nextVersion
	})
	close(releaseTurn)
}

func TestArtideckWaitingForIdleWakesOnTurnCompletion(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	nextRelease, _ := startMockArtideckUpdateRegistry(t, initialVersion, nextVersion)
	srv, _, _, releaseTurn := startArtideckUpdateTestServer(t)

	ctx := t.Context()
	if _, err := srv.extMgr.Install(ctx, kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := srv.agent.AddProject("Artideck idle wake", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.agent.StartTurn(ctx, sess.ID, "running work", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, "active turn to start", func() bool {
		return srv.agent.ActiveTurnCount() == 1
	})

	nextRelease.Store(true)
	if !srv.extMgr.checkArtideckUpdate(ctx, srv.agent, false) {
		t.Fatal("background check should enter waiting_for_idle while turn is running")
	}

	// Completing the active turn must wake runArtideckUpdates immediately instead of sleeping 15 minutes.
	close(releaseTurn)
	waitForCondition(t, 10*time.Second, "automatic Artideck update to wake and apply on turn completion", func() bool {
		cur, sErr := srv.extMgr.Status(ctx, "artideck")
		return sErr == nil && cur.UpdateState == "updated" && cur.RuntimeVersion == nextVersion
	})
}

func TestArtideckTicketExpiryWakesPromptly(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	nextRelease, _ := startMockArtideckUpdateRegistry(t, initialVersion, nextVersion)
	srv, _, _, _ := startArtideckUpdateTestServer(t)

	ctx := t.Context()
	if _, err := srv.extMgr.Install(ctx, kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}

	// Bound the retry timer by the earliest Artideck ticket expiration instead of sleeping 15 minutes.
	srv.extMgr.ticketMu.Lock()
	srv.extMgr.tickets["short-lived-ticket"] = extViewTicketEntry{
		pluginID:  "artideck",
		expiresAt: time.Now().Add(600 * time.Millisecond),
	}
	srv.extMgr.ticketMu.Unlock()

	if delay := srv.extMgr.nextArtideckRetryDelay(srv.agent, artideckUpdateRetryDelay); delay <= 0 || delay > 2*time.Second {
		t.Fatalf("expected ticket-bounded retry delay <= 2s, got %s", delay)
	}

	nextRelease.Store(true)
	srv.signalArtideckIdle()
	waitForCondition(t, 10*time.Second, "automatic Artideck update to wake after short ticket expires", func() bool {
		cur, sErr := srv.extMgr.Status(ctx, "artideck")
		return sErr == nil && cur.UpdateState == "updated" && cur.RuntimeVersion == nextVersion
	})
}

func TestArtideckForceRestartUpdateKillsStuckRuntimeAndRevokesTickets(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("requires sleep")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	nextRelease, _ := startMockArtideckUpdateRegistry(t, initialVersion, nextVersion)
	srv, cli, _, releaseTurn := startArtideckUpdateTestServer(t)

	ctx := t.Context()
	if _, err := srv.extMgr.Install(ctx, kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}
	projDir := t.TempDir()
	proj, _, err := srv.agent.AddProject("Artideck force update", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.agent.StartTurn(ctx, sess.ID, "unrelated turn", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 3*time.Second, "active turn to start", func() bool {
		return srv.agent.ActiveTurnCount() == 1
	})

	// Simulate a stuck managed Artideck Hub process whose graceful stop command fails.
	stuckCmd := exec.Command("sleep", "60")
	daemonctl.SetExtProcessGroup(stuckCmd)
	if err := stuckCmd.Start(); err != nil {
		t.Fatalf("start dummy hub process: %v", err)
	}
	stuckPID := stuckCmd.Process.Pid
	go func() { _ = stuckCmd.Wait() }()
	t.Cleanup(func() { daemonctl.KillExtProcessGroup(stuckPID) })

	serverDir := filepath.Join(srv.extMgr.pluginDataDir("artideck"), "server")
	if err := os.MkdirAll(serverDir, 0700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(serverDir, "server.pid")
	infoFile := filepath.Join(serverDir, "server-info")
	if err := os.WriteFile(pidFile, []byte(fmt.Sprintf("%d\n", stuckPID)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(infoFile, []byte(fmt.Sprintf(`{"url":"http://127.0.0.1:27399/?key=test","pid":%d}`, stuckPID)), 0600); err != nil {
		t.Fatal(err)
	}
	wrapperPath := filepath.Join(srv.extMgr.currentBundleDir("artideck"), "kong", "artideck-wrapper.sh")
	if err := os.WriteFile(wrapperPath, []byte("#!/bin/sh\nif [ \"${1:-}\" = \"stop\" ]; then exit 1; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}

	ticket, err := srv.extMgr.IssueViewTicket(kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", ProjectRoot: projDir, SessionID: sess.ID, RouteKind: "hub",
	}, kongproto.Principal{})
	if err != nil {
		t.Fatal(err)
	}

	nextRelease.Store(true)
	if !srv.extMgr.checkArtideckUpdate(ctx, srv.agent, false) {
		t.Fatal("automatic background update should defer while turn and preview ticket are active")
	}

	// Non-forced manual update must fail when graceful stop fails.
	var manualOut kongrpc.ExtensionStatusInfo
	if _, err := cli.Call(ctx, "plugin.check_update", kongrpc.PluginCheckUpdateInput{ID: "artideck"}, &manualOut); err != nil {
		t.Fatalf("manual plugin.check_update: %v", err)
	}
	waitForCondition(t, 10*time.Second, "non-forced update to report failed stop", func() bool {
		cur, sErr := srv.extMgr.Status(ctx, "artideck")
		return sErr == nil && cur.UpdateState == "failed" && cur.RuntimeVersion == initialVersion
	})

	// Forced restart update must kill the stuck managed Hub PID, revoke old tickets,
	// install the new runtime, and leave the unrelated active turn running.
	var forceOut kongrpc.ExtensionStatusInfo
	if _, err := cli.Call(ctx, "plugin.check_update", kongrpc.PluginCheckUpdateInput{ID: "artideck", Force: true}, &forceOut); err != nil {
		t.Fatalf("forced plugin.check_update: %v", err)
	}
	if forceOut.UpdateState != "checking" && forceOut.UpdateState != "applying" {
		t.Fatalf("expected immediate checking/applying status from forced check_update, got %q", forceOut.UpdateState)
	}
	waitForCondition(t, 10*time.Second, "forced Artideck update to finish", func() bool {
		cur, sErr := srv.extMgr.Status(ctx, "artideck")
		return sErr == nil && cur.UpdateState == "updated" && cur.RuntimeVersion == nextVersion
	})
	if isPIDAlive(stuckPID) {
		t.Fatalf("stuck managed Artideck Hub PID %d survived forced restart update", stuckPID)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale server.pid to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(infoFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale server-info to be removed, stat err=%v", err)
	}
	if _, ok := srv.extMgr.validateViewTicket(ticket.Ticket, "artideck"); ok {
		t.Fatal("expected forced restart update to revoke old Artideck view tickets")
	}
	if got := srv.agent.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected unrelated active turn to remain running, got ActiveTurnCount=%d", got)
	}
	close(releaseTurn)
}
