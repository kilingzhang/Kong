package main

import (
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/kongd/sshaskpass"
	"kong/internal/kongd/sshconfig"
	"kong/internal/termsvc"
)

func TestRemoteAgentRPCConnectionRecovery(t *testing.T) {
	for _, scenario := range []string{"wait for connection", "stale before send", "drop after send"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			t.Setenv("KONG_STATE_DIR", t.TempDir())
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			bootstrap := make(chan struct{})
			var connections, firstMutations, laterMutations atomic.Int32
			var stale atomic.Bool
			status := kongd.ServerStatus{Running: true, InstanceID: "test-remote"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
					Subprotocols: []string{kongd.ControlProtocol},
				})
				if err != nil {
					return
				}
				defer conn.CloseNow()
				number := connections.Add(1)
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
				write := func(value any) error {
					raw, err := json.Marshal(value)
					if err != nil {
						return err
					}
					return conn.Write(ctx, websocket.MessageText, raw)
				}
				if err := write(kongd.WelcomeMessage{
					Type: "welcome", Protocol: kongd.ControlProtocol, APIRevision: kongd.CurrentAPIRevision,
					Client: &kongd.WelcomeClient{ID: "test-client"},
				}); err != nil {
					return
				}
				for {
					_, raw, err := conn.Read(ctx)
					if err != nil {
						return
					}
					var request kongd.RequestMessage
					if json.Unmarshal(raw, &request) != nil {
						return
					}
					var payload any = struct{}{}
					switch request.Method {
					case "server.bootstrap":
						select {
						case <-bootstrap:
						case <-ctx.Done():
							return
						}
						payload = kongd.BootstrapOutput{ServerStatus: status}
					case "server.status":
						if number == 1 && stale.Load() {
							continue
						}
						payload = status
					case "agent.turn.start":
						if number == 1 {
							firstMutations.Add(1)
							if scenario == "drop after send" {
								return
							}
						} else {
							laterMutations.Add(1)
						}
						payload = map[string]string{"turn_id": "test-turn"}
					}
					body, _ := json.Marshal(payload)
					if err := write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body}); err != nil {
						return
					}
				}
			}))
			defer server.Close()

			app := newApp()
			app.prefs.Interface.Language = "zh-Hans"
			app.server.cfg = kongd.Config{StateDir: t.TempDir()}
			host := kongd.HostRecord{ID: "test-remote", Label: "Test Mac", Endpoints: []string{server.URL}}
			app.hub.conns[host.ID] = &serverConnState{record: host}
			defer app.shutdownRemoteHub()
			app.connectRemoteHostAsync(host.ID)

			if scenario == "wait for connection" {
				waitCtx, stopWaiting := context.WithTimeout(ctx, 20*time.Millisecond)
				_, err := app.callAgentRPC(waitCtx, host.ID, "server.status", nil, nil)
				stopWaiting()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("RPC while connecting = %v, want caller deadline", err)
				}
			}
			close(bootstrap)
			if scenario == "wait for connection" {
				var out kongd.ServerStatus
				if _, err := app.callAgentRPC(ctx, host.ID, "server.status", nil, &out); err != nil || out.InstanceID != status.InstanceID {
					t.Fatalf("status after connection = %q, %v", out.InstanceID, err)
				}
				return
			}

			initial, err := app.awaitRemoteAgentConnection(ctx, host.ID)
			if err != nil || initial.client == nil {
				t.Fatalf("initial connection failed: %v", err)
			}
			stale.Store(scenario == "stale before send")
			var out struct {
				TurnID string `json:"turn_id"`
			}
			_, generation, err := app.callAgentRPCWithGeneration(ctx, host.ID, "agent.turn.start", nil, &out)
			if scenario == "stale before send" {
				if err != nil || out.TurnID != "test-turn" || generation == initial.gen {
					t.Fatalf("turn after reconnect = %q at generation %d, %v", out.TurnID, generation, err)
				}
				if firstMutations.Load() != 0 || laterMutations.Load() != 1 {
					t.Fatalf("turn sends on initial/replacement connection = %d/%d", firstMutations.Load(), laterMutations.Load())
				}
				// A route can change again while the successful response is in
				// flight. The accepted turn still belongs to the existing session.
				sv := app.agent.ensureSessionView("sess-test")
				app.hub.mu.Lock()
				app.hub.conns[host.ID].gen++
				app.hub.mu.Unlock()
				if !app.canApplyAgentRPCResult(host.ID, "sess-test", sv, generation, nil) {
					t.Fatal("successful remote mutation was dropped after a later route change")
				}
				return
			}

			var offline hostNotConnectedError
			if !errors.As(err, &offline) || offline.serverID != host.ID {
				t.Fatalf("dropped turn error = %v, want hostNotConnectedError", err)
			}
			if got := app.formatAppError(err); got != "未连接到 Test Mac，正在重连…" {
				t.Fatalf("localized disconnect = %q", got)
			}
			replacement, err := app.awaitRemoteAgentConnection(ctx, host.ID)
			if err != nil || replacement.client == nil || replacement.gen == initial.gen {
				t.Fatalf("replacement connection unavailable: %v", err)
			}
			if firstMutations.Load() != 1 || laterMutations.Load() != 0 {
				t.Fatalf("turn sends on initial/replacement connection = %d/%d", firstMutations.Load(), laterMutations.Load())
			}
		})
	}
}

func TestRemoteAgentSessionAttachRecoversStaleConnection(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	prevHealthTO := remoteAgentHealthTimeout
	prevWatchDelay := remoteAgentAttachWatchdogDelay
	remoteAgentHealthTimeout = 350 * time.Millisecond
	remoteAgentAttachWatchdogDelay = 200 * time.Millisecond
	defer func() {
		remoteAgentHealthTimeout = prevHealthTO
		remoteAgentAttachWatchdogDelay = prevWatchDelay
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	var connections, statusProbes, firstAttaches, laterAttaches atomic.Int32
	var stale atomic.Bool
	unblockStale := make(chan struct{})
	defer close(unblockStale)
	status := kongd.ServerStatus{Running: true, InstanceID: "test-remote-attach"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		number := connections.Add(1)
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		if err := write(kongd.WelcomeMessage{
			Type: "welcome", Protocol: kongd.ControlProtocol, APIRevision: kongd.CurrentAPIRevision,
			Client: &kongd.WelcomeClient{ID: "test-client"},
		}); err != nil {
			return
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if json.Unmarshal(raw, &request) != nil {
				return
			}
			var payload any = struct{}{}
			switch request.Method {
			case "server.bootstrap":
				payload = kongd.BootstrapOutput{ServerStatus: status}
			case "server.status":
				// Ignore initial connect ping probes (only count status probes on
				// connection 1 after stale is armed, to verify attach doesn't probe).
				if number == 1 && stale.Load() {
					statusProbes.Add(1)
				}
				payload = status
			case "agent.session.attach":
				if number == 1 {
					firstAttaches.Add(1)
					if stale.Load() {
						// Stop reading on connection 1 to simulate a blackholed
						// half-open socket that answers neither RPCs nor Pings.
						select {
						case <-unblockStale:
						case <-ctx.Done():
						}
						return
					}
				} else {
					laterAttaches.Add(1)
				}
				payload = agentsvc.HydrateResult{
					Session:  agentsvc.Session{ID: "sess-attach", Status: "idle"},
					Replayed: true,
				}
			}
			body, _ := json.Marshal(payload)
			if err := write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body}); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	app := newApp()
	app.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{ID: "test-remote-attach", Label: "Test Remote", Endpoints: []string{server.URL}}
	app.hub.conns[host.ID] = &serverConnState{record: host}
	defer app.shutdownRemoteHub()
	app.connectRemoteHostAsync(host.ID)

	initial, err := app.awaitRemoteAgentConnection(ctx, host.ID)
	if err != nil || initial.client == nil {
		t.Fatalf("initial connection failed: %v", err)
	}
	stale.Store(true)

	var res agentsvc.HydrateResult
	_, generation, err := app.callAgentRPCWithGeneration(ctx, host.ID, "agent.session.attach", map[string]any{
		"session_id": qualifyServerEntityID(host.ID, "sess-attach"),
		"hydrate":    false,
	}, &res)
	if err != nil {
		t.Fatalf("attach after stale connection failed: %v", err)
	}
	if generation == initial.gen {
		t.Fatalf("expected attach to reconnect to a new generation, stayed at %d", generation)
	}
	if statusProbes.Load() != 0 {
		t.Fatalf("expected 0 pre-flight server.status probes for idempotent attach, got %d", statusProbes.Load())
	}
	if firstAttaches.Load() != 1 || laterAttaches.Load() != 1 {
		t.Fatalf("attach calls on stale/replacement connection = %d/%d, want 1/1", firstAttaches.Load(), laterAttaches.Load())
	}
	if res.Session.ID != qualifyServerEntityID(host.ID, "sess-attach") || !res.Replayed {
		t.Fatalf("unexpected attach result: %+v", res)
	}
}

func TestRemoteAgentSessionAttachSurvivesSlowHealthyHydrateWithoutDisconnect(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	prevHealthTO := remoteAgentHealthTimeout
	prevWatchDelay := remoteAgentAttachWatchdogDelay
	remoteAgentHealthTimeout = 300 * time.Millisecond
	remoteAgentAttachWatchdogDelay = 120 * time.Millisecond
	defer func() {
		remoteAgentHealthTimeout = prevHealthTO
		remoteAgentAttachWatchdogDelay = prevWatchDelay
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	var connections, statusProbes, attachCalls atomic.Int32
	status := kongd.ServerStatus{Running: true, InstanceID: "test-remote-slow-hydrate"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		connections.Add(1)
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		var writeMu sync.Mutex
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		if err := write(kongd.WelcomeMessage{
			Type: "welcome", Protocol: kongd.ControlProtocol, APIRevision: kongd.CurrentAPIRevision,
			Client: &kongd.WelcomeClient{ID: "test-client"},
		}); err != nil {
			return
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if json.Unmarshal(raw, &request) != nil {
				return
			}
			switch request.Method {
			case "server.bootstrap":
				body, _ := json.Marshal(kongd.BootstrapOutput{ServerStatus: status})
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "server.status":
				statusProbes.Add(1)
				body, _ := json.Marshal(status)
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "agent.session.attach":
				attachCalls.Add(1)
				reqID := request.ID
				// Handle asynchronously so conn.Read keeps answering WebSocket Pings
				// while hydration takes longer than remoteAgentAttachWatchdogDelay.
				go func() {
					time.Sleep(450 * time.Millisecond)
					body, _ := json.Marshal(agentsvc.HydrateResult{
						Session: agentsvc.Session{ID: "sess-slow", Status: "idle"},
					})
					_ = write(kongd.ResponseMessage{Type: "response", ID: reqID, Payload: body})
				}()
			}
		}
	}))
	defer server.Close()

	app := newApp()
	app.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{ID: "test-remote-slow", Label: "Test Remote", Endpoints: []string{server.URL}}
	app.hub.conns[host.ID] = &serverConnState{record: host}
	defer app.shutdownRemoteHub()
	app.connectRemoteHostAsync(host.ID)

	initial, err := app.awaitRemoteAgentConnection(ctx, host.ID)
	if err != nil || initial.client == nil {
		t.Fatalf("initial connection failed: %v", err)
	}
	statusProbes.Store(0)

	var res agentsvc.HydrateResult
	_, generation, err := app.callAgentRPCWithGeneration(ctx, host.ID, "agent.session.attach", map[string]any{
		"session_id": qualifyServerEntityID(host.ID, "sess-slow"),
		"hydrate":    true,
	}, &res)
	if err != nil {
		t.Fatalf("slow healthy attach failed: %v", err)
	}
	if generation != initial.gen || connections.Load() != 1 {
		t.Fatalf("slow healthy hydrate tore down connection: gen=%d->%d connections=%d", initial.gen, generation, connections.Load())
	}
	if statusProbes.Load() != 0 {
		t.Fatalf("expected 0 pre-flight server.status calls on attach, got %d", statusProbes.Load())
	}
	if attachCalls.Load() != 1 {
		t.Fatalf("expected 1 attach call, got %d", attachCalls.Load())
	}
}

func TestRemoteGitBranchSidebarNoStormAndBackoff(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var gitCalls atomic.Int32
	var sawBranchOnly atomic.Bool
	var failGit atomic.Bool
	status := kongd.ServerStatus{Running: true, InstanceID: "test-remote-git-branch"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		_ = write(kongd.WelcomeMessage{
			Type: "welcome", Protocol: kongd.ControlProtocol, APIRevision: kongd.CurrentAPIRevision,
			Client: &kongd.WelcomeClient{ID: "test-client"},
		})
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if json.Unmarshal(raw, &request) != nil {
				return
			}
			switch request.Method {
			case "server.bootstrap":
				body, _ := json.Marshal(kongd.BootstrapOutput{ServerStatus: status})
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "server.status":
				body, _ := json.Marshal(status)
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "fs.git_info":
				gitCalls.Add(1)
				var in kongd.FSGitInfoInput
				if json.Unmarshal(request.Payload, &in) == nil && in.BranchOnly {
					sawBranchOnly.Store(true)
				}
				if failGit.Load() {
					_ = write(kongd.ResponseMessage{
						Type:  "response",
						ID:    request.ID,
						Error: kongd.NewAPIError(kongd.ErrCodeInternal, 500, "git busy"),
					})
					continue
				}
				body, _ := json.Marshal(kongd.FSGitInfoOutput{IsRepo: true, Root: "/repo", Branch: "main"})
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			}
		}
	}))
	defer server.Close()

	app := newApp()
	app.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{ID: "test-remote-git", Label: "Test Remote", Endpoints: []string{server.URL}}
	app.hub.conns[host.ID] = &serverConnState{record: host}
	defer app.shutdownRemoteHub()
	app.connectRemoteHostAsync(host.ID)
	if _, err := app.awaitRemoteAgentConnection(ctx, host.ID); err != nil {
		t.Fatalf("connect: %v", err)
	}

	proj := agentsvc.Project{ID: qualifyServerEntityID(host.ID, "proj-1"), RootPath: "/repo"}

	// 1. Sidebar cached lookup must NOT fire remote fs.git_info RPCs.
	if br, ok := app.agentCachedGitBranchForProject(proj); br != "" || ok || gitCalls.Load() != 0 {
		t.Fatalf("sidebar cached lookup should not trigger remote RPC: branch=%q ok=%v calls=%d", br, ok, gitCalls.Load())
	}

	// 2. Active pane branch lookup sends branch_only=true and caches for 60s.
	br, isRepo := app.agentGitBranchForProject(proj)
	if !isRepo || br != "main" {
		t.Fatalf("agentGitBranchForProject = (%q, %v), want (main, true)", br, isRepo)
	}
	if !sawBranchOnly.Load() || gitCalls.Load() != 1 {
		t.Fatalf("expected 1 branch_only fs.git_info call, got calls=%d branchOnly=%v", gitCalls.Load(), sawBranchOnly.Load())
	}

	// 3. Sidebar now sees the cached branch without extra RPCs.
	if br, ok := app.agentCachedGitBranchForProject(proj); !ok || br != "main" || gitCalls.Load() != 1 {
		t.Fatalf("cached sidebar lookup = (%q, %v) calls=%d, want (main, true, 1)", br, ok, gitCalls.Load())
	}

	// 4. On transient failure after TTL expiry, keep previous branch and back off.
	failGit.Store(true)
	cacheKey := qualifyServerEntityID(host.ID, "/repo")
	app.agent.gitBranchCache[cacheKey].nextCheckAt = time.Now().Add(-time.Second)
	br, isRepo = app.agentGitBranchForProject(proj)
	if !isRepo || br != "main" {
		t.Fatalf("transient error must preserve cached branch, got (%q, %v)", br, isRepo)
	}
	if gitCalls.Load() != 2 {
		t.Fatalf("expected 1 retry call, got %d", gitCalls.Load())
	}
	entry := app.agent.gitBranchCache[cacheKey]
	if entry.failCount != 1 || time.Until(entry.nextCheckAt) < 20*time.Second {
		t.Fatalf("expected exponential backoff >= 20s after failure, got failCount=%d nextIn=%v", entry.failCount, time.Until(entry.nextCheckAt))
	}
	// Immediate re-call during backoff must not fire another RPC.
	_, _ = app.agentGitBranchForProject(proj)
	if gitCalls.Load() != 2 {
		t.Fatalf("expected backoff to suppress immediate retry, got calls=%d", gitCalls.Load())
	}
}

func TestRemoteGitSummaryBackoffPreservesLastKnownSummary(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var summaryCalls atomic.Int32
	var failSummary atomic.Bool
	status := kongd.ServerStatus{Running: true, InstanceID: "test-remote-git-summary"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		_ = write(kongd.WelcomeMessage{
			Type: "welcome", Protocol: kongd.ControlProtocol, APIRevision: kongd.CurrentAPIRevision,
			Client: &kongd.WelcomeClient{ID: "test-client"},
		})
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if json.Unmarshal(raw, &request) != nil {
				return
			}
			switch request.Method {
			case "server.bootstrap":
				body, _ := json.Marshal(kongd.BootstrapOutput{ServerStatus: status})
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "server.status":
				body, _ := json.Marshal(status)
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			case "fs.git_summary":
				summaryCalls.Add(1)
				if failSummary.Load() {
					_ = write(kongd.ResponseMessage{
						Type:  "response",
						ID:    request.ID,
						Error: kongd.NewAPIError(kongd.ErrCodeInternal, 500, "git summary timeout"),
					})
					continue
				}
				body, _ := json.Marshal(kongd.FSGitSummaryOutput{IsRepo: true, Root: "/repo", Branch: "develop"})
				_ = write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body})
			}
		}
	}))
	defer server.Close()

	app := newApp()
	app.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{ID: "test-remote-summary", Label: "Test Remote", Endpoints: []string{server.URL}}
	app.hub.conns[host.ID] = &serverConnState{record: host}
	defer app.shutdownRemoteHub()
	app.connectRemoteHostAsync(host.ID)
	if _, err := app.awaitRemoteAgentConnection(ctx, host.ID); err != nil {
		t.Fatalf("connect: %v", err)
	}

	sum, _, errMsg := app.agentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
	if errMsg != "" || !sum.IsRepo || sum.Branch != "develop" || summaryCalls.Load() != 1 {
		t.Fatalf("initial summary = (%+v, %q) calls=%d", sum, errMsg, summaryCalls.Load())
	}

	// Expire TTL and inject transient error: previous summary stays intact and backoff engages.
	failSummary.Store(true)
	key := gitSummaryCacheKey(host.ID, "/repo", "HEAD")
	app.agent.gitSummaryCache[key].nextCheckAt = time.Now().Add(-time.Second)
	sum, _, errMsg = app.agentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
	if !sum.IsRepo || sum.Branch != "develop" || errMsg == "" || summaryCalls.Load() != 2 {
		t.Fatalf("failed summary refresh = (%+v, %q) calls=%d", sum, errMsg, summaryCalls.Load())
	}
	entry := app.agent.gitSummaryCache[key]
	if entry.failCount != 1 || time.Until(entry.nextCheckAt) < 20*time.Second {
		t.Fatalf("expected exponential backoff >= 20s, got failCount=%d nextIn=%v", entry.failCount, time.Until(entry.nextCheckAt))
	}
	_, _, _ = app.agentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
	if summaryCalls.Load() != 2 {
		t.Fatalf("expected backoff to suppress immediate retry, got calls=%d", summaryCalls.Load())
	}
}

func TestServerHubEntityQualificationAndMergedIndex(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	if got := qualifyServerEntityID("local", "proj-1"); got != "proj-1" {
		t.Fatalf("local ID should stay unprefixed, got %q", got)
	}
	q := qualifyServerEntityID("gpu-box", "proj-1")
	if q != "@gpu-box/proj-1" {
		t.Fatalf("expected @gpu-box/proj-1, got %q", q)
	}
	if got := qualifyServerEntityID("gpu-box", q); got != q {
		t.Fatalf("qualifyServerEntityID must be idempotent, got %q", got)
	}
	sid, raw := splitServerEntityID(q)
	if sid != "gpu-box" || raw != "proj-1" {
		t.Fatalf("splitServerEntityID(%q) = (%q, %q)", q, sid, raw)
	}

	a := newApp()
	a.hub.hosts = []kongd.HostRecord{
		{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"ssh://dev@gpu-box"}},
		{ID: "ts-node", Label: "TS Node", Endpoints: []string{"https://ts-node.tail.ts.net"}},
	}
	a.hub.conns["gpu-box"] = &serverConnState{record: a.hub.hosts[0], connected: true, transportKind: "ssh"}
	a.hub.conns["ts-node"] = &serverConnState{record: a.hub.hosts[1], connected: true, transportKind: "tailscale"}

	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-local", Name: "local-mac", RootPath: "/Users/example/kong"}},
		Sessions: []agentsvc.Session{{ID: "s-local", ProjectID: "p-local", Title: "Local Thread"}},
	})
	a.recordServerAgentIndex("gpu-box", agentsvc.IndexSnapshot{
		Projects:         []agentsvc.Project{{ID: "p-gpu", Name: "cuda-kernel", RootPath: "/home/example/cuda"}},
		Sessions:         []agentsvc.Session{{ID: "s-gpu", ProjectID: "p-gpu", Title: "GPU Thread"}},
		ArchivedSessions: []agentsvc.Session{{ID: "s-gpu-arch", ProjectID: "p-gpu", Title: "Archived GPU"}},
	})
	a.recordServerAgentIndex("ts-node", agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-ts", Name: "api-srv", RootPath: "/srv/api"}},
		Sessions: []agentsvc.Session{{ID: "s-ts", ProjectID: "p-ts", Title: "Tailscale Thread"}},
	})

	// Updating local index again must preserve remote projects, sessions, and archived sessions.
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-local", Name: "local-mac", RootPath: "/Users/example/kong"}},
		Sessions: []agentsvc.Session{{ID: "s-local", ProjectID: "p-local", Title: "Local Thread Updated"}},
	})

	if len(a.agent.index.Projects) != 3 {
		t.Fatalf("expected 3 merged projects, got %d: %+v", len(a.agent.index.Projects), a.agent.index.Projects)
	}
	if len(a.agent.index.Sessions) != 3 {
		t.Fatalf("expected 3 merged sessions, got %d", len(a.agent.index.Sessions))
	}
	if len(a.agent.index.ArchivedSessions) != 1 || a.agent.index.ArchivedSessions[0].ID != "@gpu-box/s-gpu-arch" {
		t.Fatalf("expected qualified archived session from gpu-box, got %+v", a.agent.index.ArchivedSessions)
	}

	// Verify routeCodexRPC unwraps qualified IDs and qualifyCodexRawPayload re-qualifies responses.
	routedSID, _, wireParams := a.routeAgentRPC(localServerID, map[string]any{
		"session_id": "@gpu-box/s-gpu",
		"project_id": "@gpu-box/p-gpu",
	})
	if routedSID != "gpu-box" {
		t.Fatalf("expected routed server gpu-box, got %q", routedSID)
	}
	rawBytes, ok := wireParams.(json.RawMessage)
	if !ok || strings.Contains(string(rawBytes), "@gpu-box/") {
		t.Fatalf("expected unwrapped wire params, got %s", string(rawBytes))
	}
	resp := qualifyAgentRawPayload("gpu-box", json.RawMessage(`{"session":{"id":"s-new","project_id":"p-gpu"}}`))
	if !strings.Contains(string(resp), `"@gpu-box/s-new"`) || !strings.Contains(string(resp), `"@gpu-box/p-gpu"`) {
		t.Fatalf("expected qualified response payload, got %s", string(resp))
	}
}

func TestMultiHostSidebarShowsInlineMachineLabels(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff) // Animation Style: Off
	a.server.connected = true
	now := time.Now().UnixMilli()
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-loc", Name: "local-repo", RootPath: "/tmp/local-repo"}},
		Sessions: []agentsvc.Session{{ID: "s-loc", ProjectID: "p-loc", Title: "Fix local layout", UpdatedAt: now - 1000}},
	})

	// A local-only sidebar needs no machine label.
	tt := ui.NewTester(a.view, 1180, 760)
	if !tt.HasText("Fix local layout") {
		t.Fatalf("expected local session in single-host sidebar; index=%+v texts=%v", a.agent.index, tt.Texts())
	}
	if tt.HasText("Local") {
		t.Fatal("local-only sidebar should omit the Local badge")
	}

	// Enable multi-host mode with SSH (connected), Tailscale (needs install), and TCP (offline).
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{
		{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"ssh://dev@gpu-box"}},
		{ID: "ts-node", Label: "Tailnet Mac", Endpoints: []string{"https://mac.tail.ts.net"}},
		{ID: "edge-vm", Label: "Edge VM", Endpoints: []string{"tcp://10.0.0.8:9800"}},
	}
	a.hub.conns["gpu-box"] = &serverConnState{
		record:        a.hub.hosts[0],
		connected:     true,
		transportKind: "ssh",
	}
	a.hub.conns["ts-node"] = &serverConnState{
		record:        a.hub.hosts[1],
		needsInstall:  true,
		transportKind: "tailscale",
	}
	a.hub.conns["edge-vm"] = &serverConnState{
		record:        a.hub.hosts[2],
		lastErr:       "connection refused",
		transportKind: "tcp",
	}
	a.hub.mu.Unlock()
	a.recordServerAgentIndex("gpu-box", agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{
			{ID: "p-gpu", Name: "remote-ml", RootPath: "/home/example/ml"},
			{ID: "p-idle", Name: "Idle Repo", RootPath: "/home/example/idle"},
		},
		Sessions: []agentsvc.Session{{ID: "s-gpu", ProjectID: "p-gpu", Title: "Train transformer", UpdatedAt: now}},
	})

	tt.Frame()
	engineLabel := a.engineDisplayLabel(a.msg(), agentsvc.EngineCodex)
	centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	assertBadge := func(title, project, machine string) {
		t.Helper()
		row, rowOK := tt.AccessByRole(ui.RoleButton, title)
		proj, projOK := tt.Find(project)
		badge, badgeOK := tt.Find(machine)
		if !rowOK || !projOK || !badgeOK || badge.X <= proj.X ||
			badge.X+badge.W > row.Bounds.X+row.Bounds.W ||
			badge.Y < row.Bounds.Y || badge.Y+badge.H > row.Bounds.Y+row.Bounds.H ||
			math.Abs(float64(centerY(badge)-centerY(proj))) > 1 {
			t.Fatalf("expected machine %q inline with project %q on the metadata line inside %q: row=%+v project=%+v badge=%+v", machine, project, title, row.Bounds, proj, badge)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, machine); ok {
			t.Fatalf("found machine group button %q", machine)
		}
		if row.Description != engineLabel {
			t.Fatalf("expected %q to describe its engine as %q, got %q", title, engineLabel, row.Description)
		}
	}
	assertNoLocalBadge := func(title, project, localLabel string) {
		t.Helper()
		row, rowOK := tt.AccessByRole(ui.RoleButton, title)
		proj, projOK := tt.Find(project)
		if !rowOK || !projOK ||
			proj.Y < row.Bounds.Y || proj.Y+proj.H > row.Bounds.Y+row.Bounds.H {
			t.Fatalf("expected project %q inside %q: row=%+v project=%+v", project, title, row.Bounds, proj)
		}
		if badge, ok := tt.Find(localLabel); ok &&
			badge.Y >= row.Bounds.Y-1 && badge.Y+badge.H <= row.Bounds.Y+row.Bounds.H+1 &&
			badge.X >= row.Bounds.X && badge.X+badge.W <= row.Bounds.X+row.Bounds.W+1 {
			t.Fatalf("expected local session %q to omit %q badge: row=%+v badge=%+v", title, localLabel, row.Bounds, badge)
		}
		if row.Description != engineLabel {
			t.Fatalf("expected %q to describe its engine as %q, got %q", title, engineLabel, row.Description)
		}
	}
	assertNoLocalBadge("Fix local layout", "local-repo", "Local")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	remote, _ := tt.AccessByRole(ui.RoleButton, "Train transformer")
	local, _ := tt.AccessByRole(ui.RoleButton, "Fix local layout")
	if remote.Bounds.Y >= local.Bounds.Y {
		t.Fatal("expected the newer remote session above the older local session")
	}
	for _, unwanted := range []string{"Tailnet Mac", "Edge VM", "Install Server", "Reconnect", "Idle Repo"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected standalone sidebar row %q", unwanted)
		}
	}

	if err := tt.Click(a.msg().SidebarProjectFilter()); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Idle Repo") || !tt.HasText(a.msg().RemoteOpenFolderOnHost("GPU Box")) {
		t.Fatal("expected idle projects and remote folder picker in the project filter")
	}
	tt.Key(0, ui.KeyEscape)

	save := func(name string) {
		t.Helper()
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	save("sidebar-machine-labels-en.png")
	a.material = 1
	tt.Frame()
	assertNoLocalBadge("Fix local layout", "local-repo", "Local")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-en-classic.png")
	a.material = 0

	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(true)
	tt.Frame()
	assertNoLocalBadge("Fix local layout", "local-repo", "本机")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-zh.png")
	a.material = 1
	tt.Frame()
	assertNoLocalBadge("Fix local layout", "local-repo", "本机")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-zh-classic.png")
	a.material = 0

	a.agent.searchQuery = "Train"
	tt.Frame()
	assertBadge("Train transformer", "remote-ml", "GPU Box")
}

func TestSidebarMetaRowOpticalAlignment(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	now := time.Now().UnixMilli()
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-loc", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentsvc.Session{{
			ID:        "s-loc",
			ProjectID: "p-loc",
			Title:     "UI 布局与时间显示优化",
			Branch:    "main",
			UpdatedAt: now - 60_000,
			UserSelection: agentsvc.ExecutionProfile{
				Driver:             agentsvc.DriverACP,
				ProviderInstanceID: "acp:antigravity",
			},
		}},
	})
	remote := kongd.HostRecord{ID: "gih", Label: "kong-lab-pc-01", Endpoints: []string{"ssh://dev@gih"}}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{remote}
	a.hub.conns[remote.ID] = &serverConnState{record: remote, connected: true, transportKind: "ssh"}
	a.hub.mu.Unlock()
	a.recordServerAgentIndex(remote.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-rem", Name: "utility-x-cli", RootPath: "/srv/utility-x-cli"}},
		Sessions: []agentsvc.Session{{
			ID:        "s-rem",
			ProjectID: "p-rem",
			Title:     "示例模板迁到新仓库并与命令行保持一致",
			Branch:    "develop",
			UpdatedAt: now,
		}},
	})

	tt := ui.NewTester(a.view, 1180, 760)
	tt.SetScale(2)
	tt.SetDark(true)
	tt.Frame()

	// Local row must omit "本机" / "Local".
	localRow, ok := tt.AccessByRole(ui.RoleButton, "UI 布局与时间显示优化")
	if !ok {
		t.Fatalf("missing local row, texts=%v", tt.Texts())
	}
	if badge, ok := tt.Find(a.msg().HostLocalLabel()); ok &&
		badge.Y >= localRow.Bounds.Y-1 && badge.Y+badge.H <= localRow.Bounds.Y+localRow.Bounds.H+1 &&
		badge.X >= localRow.Bounds.X && badge.X+badge.W <= localRow.Bounds.X+localRow.Bounds.W+1 {
		t.Fatalf("local row should omit %q badge: row=%+v badge=%+v", a.msg().HostLocalLabel(), localRow.Bounds, badge)
	}

	// Remote row renders machine icon, host label, and brand icon aligned on one optical horizontal center line.
	remoteRow, ok := tt.AccessByRole(ui.RoleButton, "示例模板迁到新仓库并与命令行保持一致")
	if !ok {
		t.Fatalf("missing remote row, texts=%v", tt.Texts())
	}
	hostRect, hostOK := tt.Find("lab-pc-01")
	logoRect, logoOK := tt.Find(a.engineDisplayLabel(a.msg(), agentsvc.EngineCodex))
	if !hostOK || !logoOK {
		t.Fatalf("missing remote metadata elements: host=%v logo=%v texts=%v", hostOK, logoOK, tt.Texts())
	}
	// Measure actual rendered 2x ink vertical centers for monitor icon, host text, and brand logo.
	img := tt.Image()
	measureInk := func(r ui.Rect) (top, bot int, centerY, comY float64) {
		t.Helper()
		x0 := max(0, int(math.Floor(float64(r.X)*2)))
		x1 := min(img.Bounds().Dx(), int(math.Ceil(float64(r.X+r.W)*2)))
		y0 := max(0, int(math.Floor(float64(r.Y-3)*2)))
		y1 := min(img.Bounds().Dy(), int(math.Ceil(float64(r.Y+r.H+3)*2)))
		bgR, bgG, bgB, _ := img.At(max(0, int(remoteRow.Bounds.X*2)+6), max(0, int(remoteRow.Bounds.Y*2)+4)).RGBA()
		top, bot = y1, -1
		var wSum, wySum float64
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				cr, cg, cb, _ := img.At(x, y).RGBA()
				dr := float64(int(cr>>8) - int(bgR>>8))
				dg := float64(int(cg>>8) - int(bgG>>8))
				db := float64(int(cb>>8) - int(bgB>>8))
				dist := math.Sqrt(dr*dr + dg*dg + db*db)
				if dist > 22 {
					if y < top {
						top = y
					}
					if y > bot {
						bot = y
					}
					wSum += dist
					wySum += dist * float64(y)
				}
			}
		}
		if bot < 0 || wSum == 0 {
			t.Fatalf("no ink found inside rect %+v", r)
		}
		return top, bot, float64(top+bot) / 2.0, wySum / wSum
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		save := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		save("sidebar-meta-alignment-dark-2x.png")
		tt.SetDark(false)
		tt.Frame()
		save("sidebar-meta-alignment-light-2x.png")
		tt.SetDark(true)
		tt.Frame()
	}

	monRect, monOK := tt.Find(a.msg().SidebarMachineScope(a.serverLabel(remote.ID)))
	if !monOK {
		t.Fatalf("missing monitor icon rect, texts=%v", tt.Texts())
	}
	img = tt.Image()
	mTop, mBot, mCy, mCom := measureInk(monRect)
	hTop, hBot, hCy, hCom := measureInk(hostRect)
	lTop, lBot, lCy, lCom := measureInk(logoRect)
	t.Logf("2x ink alignment: monitor=[%d..%d] cy=%.2f com=%.2f | host=[%d..%d] cy=%.2f com=%.2f | logo=[%d..%d] cy=%.2f com=%.2f",
		mTop, mBot, mCy, mCom, hTop, hBot, hCy, hCom, lTop, lBot, lCy, lCom)
	if math.Abs(mCy-lCy) > 1.5 || math.Abs(mCom-hCom) > 2.2 || math.Abs(lCom-hCom) > 2.2 {
		t.Fatalf("metadata cluster optical centers drifted: monitor(cy=%.2f,com=%.2f) host(cy=%.2f,com=%.2f) logo(cy=%.2f,com=%.2f)",
			mCy, mCom, hCy, hCom, lCy, lCom)
	}

	// Every supported sidebar engine logo should have a tinted brand color (not monochrome fallback).
	fallback := ui.Hex("#808080")
	for _, dark := range []bool{false, true} {
		for _, eng := range []string{
			agentsvc.EngineCodex,
			"claude",
			agentsvc.EngineAntigravity,
			"gemini",
			"grok",
			"opencode",
			"pi",
			"cursor",
			"muse",
		} {
			col := sidebarEngineBrandColor(eng, dark, fallback, false, false)
			if col.R == fallback.R && col.G == fallback.G && col.B == fallback.B {
				t.Fatalf("sidebarEngineBrandColor(%q, dark=%v) fell back to monochrome gray %+v", eng, dark, col)
			}
		}
	}
}

func TestMultiHostPinnedSessionsAboveRecents(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	tx := a.msg()

	host := kongd.HostRecord{ID: "remote", Label: "Remote Mac"}
	a.hub.hosts = []kongd.HostRecord{host}
	a.hub.conns[host.ID] = &serverConnState{record: host, connected: true, transportKind: "ssh"}
	a.recordLocalAgentIndex(env.svc.Index())
	now := time.Now().UnixMilli()
	a.recordServerAgentIndex(host.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "remote-project", Name: "Remote Repo"}},
		Sessions: []agentsvc.Session{
			{ID: "remote-pin", ProjectID: "remote-project", Title: "Remote pinned session", PinnedAt: &now, PinOrderKey: "a"},
			{ID: "remote-recent", ProjectID: "remote-project", Title: "Remote recent session"},
		},
	})
	tt.Frame()

	if err := tt.RightClick(env.s2.Title); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(tx.AgentPinSession()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	newChat, newOK := findSidebarButton(tt, tx.SidebarNewChat())
	pinned, pinOK := tt.Find(tx.SidebarPinnedShelf())
	recents, recentsOK := tt.Find(tx.SidebarRecentsShelf())
	if !newOK || !pinOK || !recentsOK || newChat.Y+newChat.H > pinned.Y || pinned.Y >= recents.Y {
		t.Fatalf("expected Pinned between New chat and Recents: new=%+v pinned=%+v recents=%+v", newChat, pinned, recents)
	}
	assertPinned := func(title string) ui.Rect {
		t.Helper()
		var row ui.Rect
		count := 0
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == title {
				count++
				row = info.Bounds
			}
		}
		if count != 1 || row.Y < pinned.Y+pinned.H || row.Y+row.H > recents.Y {
			t.Fatalf("expected exactly one row for %q in Pinned: count=%d bounds=%+v", title, count, row)
		}
		return row
	}
	localPinned := assertPinned(env.s2.Title)
	remotePinned := assertPinned("Remote pinned session")
	badge, badgeOK := tt.Find(host.Label)
	if remotePinned.Y <= localPinned.Y || !badgeOK || badge.Y < remotePinned.Y || badge.Y+badge.H > remotePinned.Y+remotePinned.H {
		t.Fatalf("expected remote pin below local pin with its host shown: local=%+v remote=%+v", localPinned, remotePinned)
	}
	remoteSessionID := qualifyServerEntityID(host.ID, "remote-pin")
	for _, id := range []string{env.s2.ID, remoteSessionID} {
		if canUp, canDown := a.agentPinnedSessionMoveBounds(id); canUp || canDown {
			t.Fatalf("only pinned session on %q's host should have no move targets", id)
		}
	}
	for _, status := range []string{"running", "error", "idle"} {
		a.setAgentSessionStatus(env.s2.ID, status, "")
		tt.Frame()
		assertPinned(env.s2.Title)
		if _, _, _, _, running := a.agentSidebarShelfBuckets(); running != (status == "running") {
			t.Fatalf("unexpected running timer state for pinned session with status %q", status)
		}
	}

	click(t, tt, env.s2.Title)
	if w := a.ensureLayout(); w.Blocks[w.activeWindow().FocusedBlockID].SessionID != env.s2.ID {
		t.Fatal("expected clicking a pinned row to activate its session")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.AgentUnpinSession() && info.Bounds.Y >= localPinned.Y && info.Bounds.Y < localPinned.Y+localPinned.H {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			break
		}
	}
	recents, recentsOK = tt.Find(tx.SidebarRecentsShelf())
	unpinned, ok := findSidebarButton(tt, env.s2.Title)
	if !ok || !recentsOK || unpinned.Y < recents.Y+recents.H {
		t.Fatalf("expected unpinned session back under Recents: recents=%+v row=%+v", recents, unpinned)
	}
}

func TestSettledSessionShowsPlainMachineLabel(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	now := tt.Now()
	marker := now.UnixMilli()
	localSettledUpdated := now.Add(-23 * time.Hour).UnixMilli()
	remoteSettledUpdated := now.Add(-12 * time.Hour).UnixMilli()
	remoteSettled2Updated := now.Add(-5 * time.Minute).UnixMilli()

	host := kongd.HostRecord{ID: "remote", Label: "Remote Mac"}
	host2 := kongd.HostRecord{ID: "gpu", Label: "GPU Box"}
	a.hub.hosts = []kongd.HostRecord{host, host2}
	a.hub.conns[host.ID] = &serverConnState{record: host, connected: true, transportKind: "ssh"}
	a.hub.conns[host2.ID] = &serverConnState{record: host2, connected: true, transportKind: "ssh"}
	localIdx := env.svc.Index()
	localIdx.Sessions = append(localIdx.Sessions, agentsvc.Session{
		ID:        "local-settled",
		ProjectID: env.proj1.ID,
		Title:     "Iroh P2P Remote Desktop Architecture",
		SettledAt: &marker,
		UpdatedAt: localSettledUpdated,
		CreatedAt: localSettledUpdated,
		Lineage:   agentsvc.SessionLineage{ForkedFromID: "parent-sess"},
	})
	a.recordLocalAgentIndex(localIdx)
	a.recordServerAgentIndex(host.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "remote-project", Name: "Remote Repo"}},
		Sessions: []agentsvc.Session{{
			ID:        "remote-settled",
			ProjectID: "remote-project",
			Title:     "Remote Settled",
			SettledAt: &marker,
			UpdatedAt: remoteSettledUpdated,
			CreatedAt: remoteSettledUpdated,
		}},
	})
	a.recordServerAgentIndex(host2.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "gpu-project", Name: "GPU Repo"}},
		Sessions: []agentsvc.Session{{
			ID:        "remote-settled-short",
			ProjectID: "gpu-project",
			Title:     "Remote Quick Task",
			SettledAt: &marker,
			UpdatedAt: remoteSettled2Updated,
			CreatedAt: remoteSettled2Updated,
		}},
	})
	a.agent.settledExpanded = true
	tt.Frame()

	row, ok := findSidebarButton(tt, "Remote Settled")
	if !ok {
		t.Fatalf("expected the settled session row, texts=%v", tt.Texts())
	}
	localRow, ok := findSidebarButton(tt, "Iroh P2P Remote Desktop Architecture")
	if !ok {
		t.Fatalf("expected the local settled session row, texts=%v", tt.Texts())
	}
	inRow := func(r, row ui.Rect) bool {
		return r.Y >= row.Y-1 && r.Y+r.H <= row.Y+row.H+1 && r.X >= row.X && r.X+r.W <= row.X+row.W+1
	}

	// Local settled rows omit the redundant "Local" label while keeping the relative age.
	// Inspect texts inside the Settled section (between "Settled" and "Toggle Appearance")
	// to verify no "Local" badge is rendered for the compact local settled row.
	texts := tt.Texts()
	settledIdx := slices.Index(texts, a.msg().SidebarSettledShelf())
	if settledIdx < 0 {
		t.Fatalf("missing Settled section in texts=%v", texts)
	}
	footerIdx := slices.Index(texts[settledIdx:], a.msg().SidebarToggleAppearance())
	settledTexts := texts[settledIdx:]
	if footerIdx > 0 {
		settledTexts = texts[settledIdx : settledIdx+footerIdx]
	}
	for _, txt := range settledTexts {
		if txt == a.msg().HostLocalLabel() {
			t.Fatalf("expected compact local settled row to omit %q, settledTexts=%v", a.msg().HostLocalLabel(), settledTexts)
		}
	}
	localAge, ok := tt.Find("23h")
	if !ok || !inRow(localAge, localRow) {
		t.Fatalf("expected local settled row to show 23h age: row=%+v age=%+v texts=%v", localRow, localAge, tt.Texts())
	}

	// Remote settled rows show plain machine label · age without overlapping.
	machine, ok := tt.Find(host.Label)
	if !ok || !inRow(machine, row) {
		t.Fatalf("expected plain machine label inside the settled row: row=%+v machine=%+v", row, machine)
	}
	remoteAge, ok := tt.Find("12h")
	if !ok || !inRow(remoteAge, row) {
		t.Fatalf("expected 12h age inside remote settled row: row=%+v age=%+v", row, remoteAge)
	}
	if machine.X+machine.W >= remoteAge.X {
		t.Fatalf("expected non-overlapping remote host and age: host=%+v age=%+v", machine, remoteAge)
	}
	if sep, ok := tt.Find("·"); !ok || !inRow(sep, row) || machine.X+machine.W >= sep.X || sep.X+sep.W >= remoteAge.X {
		// Note: recents rows may also contain "·" before branch; check that at least the spacing between host and age fits the separator cleanly.
		if remoteAge.X-(machine.X+machine.W) < 8 {
			t.Fatalf("expected room for dot separator between remote host and age: host=%+v age=%+v sep=%+v", machine, remoteAge, sep)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, host.Label); ok {
		t.Fatalf("found machine group button %q in the settled row", host.Label)
	}

	// Right edges of ages align cleanly across local and remote settled rows.
	shortAge, ok := tt.Find("5m")
	if !ok {
		t.Fatalf("expected 5m age for short remote settled row, texts=%v", tt.Texts())
	}
	if math.Abs(float64((localAge.X+localAge.W)-(remoteAge.X+remoteAge.W))) > 1.5 ||
		math.Abs(float64((shortAge.X+shortAge.W)-(remoteAge.X+remoteAge.W))) > 1.5 {
		t.Fatalf("expected aligned age right edges: local=%+v remote=%+v short=%+v", localAge, remoteAge, shortAge)
	}

	// Hovering the remote settled row shows Reopen without shifting or colliding with the host label.
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	machineHover, ok := tt.Find(host.Label)
	if !ok || !inRow(machineHover, row) {
		t.Fatalf("expected host label to remain visible on hover: row=%+v machine=%+v", row, machineHover)
	}
	if math.Abs(float64(machineHover.X-machine.X)) > 0.5 {
		t.Fatalf("expected zero horizontal jitter on hover: rest=%+v hover=%+v", machine, machineHover)
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().AgentReopenSession() && info.Bounds.Y >= row.Y && info.Bounds.Y < row.Y+row.H {
			if machineHover.X+machineHover.W >= info.Bounds.X {
				t.Fatalf("expected reopen button clear of host label: host=%+v reopen=%+v", machineHover, info.Bounds)
			}
			break
		}
	}

	// Move pointer away before saving snapshots so we inspect the default resting state.
	tt.Move(0, 0)
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		saveSettled := func(name string) {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			file, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := png.Encode(file, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		saveSettled("settled-plain-machine-label-light.png")
		tt.SetDark(true)
		tt.Frame()
		saveSettled("settled-plain-machine-label-dark.png")
	}
}

func TestRemoteHostsSettingsEditorAndSSHImport(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.remoteHostsUI.probeLoaded = true
	a.remoteHostsUI.sshCaps = sshconfig.ClientCapabilities{
		Available:       true,
		SupportsSetEnv:  true,
		VersionRaw:      "OpenSSH_9.8p1",
		TermGuardActive: true,
	}

	for idx, cat := range settingsCategories {
		if cat.id == "devices" {
			a.settings.navigate(idx)
			break
		}
	}
	a.server.advancedOpen = true

	tt := ui.NewTester(a.settingsView, 920, 1400)
	if !tt.HasText("No devices added") {
		t.Fatal("expected empty devices card")
	}
	if !tt.HasText("Terminal Compatibility Guard") {
		t.Fatal("expected SSH TERM compatibility guard row")
	}

	// Open Add Device modal and check cleartext warning on non-loopback tcp:// endpoint.
	a.openAddRemoteHostModal()
	a.remoteHostsUI.draftLabel = "Staging Box"
	a.remoteHostsUI.draftEndpoints = []string{"tcp://203.0.113.42:9800"}
	tt.Frame()
	if !tt.HasText("Add Device") {
		t.Fatal("expected Add Device dialog title")
	}
	if !tt.HasText("Unencrypted endpoint over a non-local network. Prefer ssh:// or https:// (Tailscale) to protect credentials and traffic.") {
		t.Fatal("expected cleartext endpoint warning banner for non-loopback tcp://")
	}

	// Switching to ssh:// clears the warning.
	a.remoteHostsUI.draftEndpoints = []string{"ssh://ubuntu@203.0.113.42"}
	tt.Frame()
	if tt.HasText("Unencrypted endpoint over a non-local network. Prefer ssh:// or https:// (Tailscale) to protect credentials and traffic.") {
		t.Fatal("ssh:// endpoint should not trigger cleartext warning")
	}
	a.remoteHostsUI.editorOpen = false

	// Verify ~/.ssh/config import modal with deduplication.
	a.hub.hosts = []kongd.HostRecord{
		{ID: "already", Label: "prod-1", Endpoints: []string{"ssh://prod-1"}},
	}
	a.remoteHostsUI.importOpen = true
	a.remoteHostsUI.importLoading = false
	a.remoteHostsUI.importSelected = make(map[string]bool)
	a.remoteHostsUI.discoveredSSH = []sshconfig.DiscoveredHost{
		{Alias: "prod-1", HostName: "10.0.1.10", User: "root", Endpoint: "ssh://prod-1"},
		{Alias: "dev-gpu", HostName: "10.0.1.25", User: "dev", Port: 2222, Endpoint: "ssh://dev-gpu"},
	}
	tt.Frame()
	if !tt.HasText("Added") {
		t.Fatal("expected Added badge on already-imported SSH host")
	}
	if err := tt.Click("dev-gpu"); err != nil {
		t.Fatalf("select dev-gpu in SSH import modal: %v", err)
	}
	if !tt.HasText("Import 1 Host") {
		t.Fatal("expected Import 1 Host button label after selecting dev-gpu")
	}
}

func TestRemoteFolderPickerAndAttachmentStaging(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	localState := t.TempDir()
	remoteState := t.TempDir()
	remoteHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(remoteHome, "existing-proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_STATE_DIR", localState)

	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: remoteState})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := kongd.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	remoteClient, boot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-hub-remote",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect remote server: %v", err)
	}
	defer remoteClient.Close(ctx)

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.status = kongd.ServerStatus{Running: true, HostID: "local-host-id-distinct"}

	rec := kongd.HostRecord{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"unix://" + cfg.SocketPath}}
	remoteStatus := boot.ServerStatus
	remoteStatus.HostID = "remote-host-id-distinct"
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns["gpu-box"] = &serverConnState{
		record:        rec,
		client:        remoteClient,
		connected:     true,
		transportKind: "ssh",
		status:        remoteStatus,
	}
	a.hub.mu.Unlock()

	if !a.shouldUseRemoteFS("gpu-box") {
		t.Fatal("expected shouldUseRemoteFS(gpu-box) == true when HostID differs")
	}

	// Stage local file and image media to remote server uploads directory.
	srcDir := t.TempDir()
	attLocal := filepath.Join(srcDir, "notes.txt")
	imgLocal := filepath.Join(srcDir, "diagram.png")
	if err := os.WriteFile(attLocal, []byte("hello remote world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgLocal, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o600); err != nil {
		t.Fatal(err)
	}
	stagedAtts, stagedMedia, err := a.stageRemoteTurnAttachments(
		ctx,
		"gpu-box",
		[]string{attLocal},
		[]agentsvc.MediaInput{{Kind: "image", Path: imgLocal, Name: "diagram.png", MimeType: "image/png"}},
	)
	if err != nil {
		t.Fatalf("stageRemoteTurnAttachments: %v", err)
	}
	if len(stagedAtts) != 1 || !strings.HasPrefix(stagedAtts[0], filepath.Join(remoteState, "uploads")) {
		t.Fatalf("unexpected staged attachment path: %+v", stagedAtts)
	}
	if len(stagedMedia) != 1 || !strings.HasPrefix(stagedMedia[0].Path, filepath.Join(remoteState, "uploads")) {
		t.Fatalf("unexpected staged media path: %+v", stagedMedia)
	}

	// Open RemoteFolderPicker, navigate to remoteHome, create a new subfolder, and select it!
	tt := ui.NewTester(a.view, 1100, 720)
	a.openRemoteProjectPicker("gpu-box", "")
	a.loadRemoteFolderPickerDir(remoteHome)

	waitUntil(t, 2*time.Second, func() bool {
		return !a.remotePicker.loading && a.remotePicker.currentPath == remoteHome
	})
	tt.Frame()
	if !tt.HasText("Open Folder on GPU Box") || !tt.HasText("existing-proj") {
		t.Fatal("expected RemoteFolderPicker to list existing-proj")
	}

	a.remotePicker.newFolderOpen = true
	a.remotePicker.newFolderName = "fresh-service"
	a.createRemotePickerSubfolder()
	newDirPath := filepath.Join(remoteHome, "fresh-service")
	waitUntil(t, 2*time.Second, func() bool {
		return !a.remotePicker.creatingDir && !a.remotePicker.loading && a.remotePicker.currentPath == newDirPath
	})
	tt.Frame()

	// The remote server resolves symlinks when it stores the project root (on
	// macOS /var is /private/var), so compare against the canonical path.
	canonicalNewDir := newDirPath
	if resolved, err := filepath.EvalSymlinks(newDirPath); err == nil {
		canonicalNewDir = resolved
	}

	if err := tt.Click("Open Folder"); err != nil {
		t.Fatalf("confirm Open Folder: %v", err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		for _, p := range a.agent.index.Projects {
			if strings.HasPrefix(p.ID, "@gpu-box/") && p.RootPath == canonicalNewDir {
				return true
			}
		}
		return false
	})
}

func TestSSHPromptCenterAllSixPromptKindsBilingual(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	cases := []struct {
		name      string
		lang      string
		prompt    sshaskpass.Prompt
		wantTitle string
		typeText  string
		clickBtn  string
		wantValue string
	}{
		{
			name:      "password-en",
			lang:      "en",
			prompt:    sshaskpass.Prompt{ID: "p1", Kind: sshaskpass.KindPassword, Host: "dev@gpu-box", Secret: true},
			wantTitle: "SSH Password",
			typeText:  "s3cr3t!",
			clickBtn:  "Continue",
			wantValue: "s3cr3t!",
		},
		{
			name:      "passphrase-zh",
			lang:      "zh-Hans",
			prompt:    sshaskpass.Prompt{ID: "p2", Kind: sshaskpass.KindPassphrase, KeyPath: "~/.ssh/id_ed25519", Secret: true},
			wantTitle: "输入 SSH 私钥口令",
			typeText:  "key-pass",
			clickBtn:  "解锁",
			wantValue: "key-pass",
		},
		{
			name:      "otp-en",
			lang:      "en",
			prompt:    sshaskpass.Prompt{ID: "p3", Kind: sshaskpass.KindOTP, RawPrompt: "Verification code:", Secret: false},
			wantTitle: "Verification Code",
			typeText:  "482910",
			clickBtn:  "Verify",
			wantValue: "482910",
		},
		{
			name:      "fido-pin-en",
			lang:      "en",
			prompt:    sshaskpass.Prompt{ID: "p4", Kind: sshaskpass.KindFIDOTouch, TouchOnly: false, Secret: true, RawPrompt: "Enter PIN for ED25519-SK key:"},
			wantTitle: "Security Key PIN",
			typeText:  "123456",
			clickBtn:  "Unlock",
			wantValue: "123456",
		},
		{
			name:      "host-key-new-en",
			lang:      "en",
			prompt:    sshaskpass.Prompt{ID: "p5", Kind: sshaskpass.KindHostKeyNew, Host: "gpu-box.example.com", KeyType: "ED25519", Fingerprint: "SHA256:AbCdEf123456"},
			wantTitle: "Verify New SSH Host Key",
			clickBtn:  "Trust & Connect",
			wantValue: "yes",
		},
	}

	tt := ui.NewTester(a.view, 1024, 680)
	handler := a.sshPrompts.HandlerForHost("gpu-box", "GPU Box")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.prefs.Interface.Language = tc.lang
			resCh := make(chan sshaskpass.Response, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			go func() {
				resp, _ := handler(ctx, tc.prompt)
				resCh <- resp
			}()

			waitUntil(t, time.Second, func() bool { return a.sshPrompts.PendingCount() == 1 })
			tt.Frame()
			if !tt.HasText(tc.wantTitle) {
				t.Fatalf("missing prompt title %q for %s", tc.wantTitle, tc.name)
			}
			if tc.typeText != "" {
				if entry := a.sshPrompts.activeEntry(); entry != nil {
					entry.inputValue = tc.typeText
				}
				tt.Frame()
			}
			if err := tt.Click(tc.clickBtn); err != nil {
				t.Fatalf("click %q: %v", tc.clickBtn, err)
			}
			select {
			case got := <-resCh:
				if got.Canceled || got.Value != tc.wantValue {
					t.Fatalf("got %+v, want Value=%q", got, tc.wantValue)
				}
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for prompt response")
			}
		})
	}

	// Verify FIDO touch-only and HostKeyChanged cancel cleanly via Cancel button.
	for _, extra := range []struct {
		name      string
		prompt    sshaskpass.Prompt
		wantTitle string
	}{
		{
			name:      "fido-touch-only",
			prompt:    sshaskpass.Prompt{ID: "p6", Kind: sshaskpass.KindFIDOTouch, TouchOnly: true, RawPrompt: "Confirm user presence for key ED25519-SK"},
			wantTitle: "Touch Your Security Key",
		},
		{
			name:      "host-key-changed",
			prompt:    sshaskpass.Prompt{ID: "p7", Kind: sshaskpass.KindHostKeyChanged, Host: "gpu-box", KnownHostsLine: "~/.ssh/known_hosts:12", Fingerprint: "SHA256:ChangedKey"},
			wantTitle: "SSH Host Key Changed",
		},
	} {
		t.Run(extra.name, func(t *testing.T) {
			a.prefs.Interface.Language = "en"
			resCh := make(chan sshaskpass.Response, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			go func() {
				resp, _ := handler(ctx, extra.prompt)
				resCh <- resp
			}()
			waitUntil(t, time.Second, func() bool { return a.sshPrompts.PendingCount() == 1 })
			tt.Frame()
			if !tt.HasText(extra.wantTitle) {
				t.Fatalf("missing title %q", extra.wantTitle)
			}
			if err := tt.Click("Cancel"); err != nil {
				t.Fatalf("click Cancel: %v", err)
			}
			got := <-resCh
			if !got.Canceled {
				t.Fatalf("expected Canceled=true, got %+v", got)
			}
		})
	}
}

func TestRemoteSessionSplitTerminalOpensSinglePane(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	localState := t.TempDir()
	remoteState := t.TempDir()
	remoteProjDir := t.TempDir()
	t.Setenv("KONG_STATE_DIR", localState)

	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: remoteState})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitUntil(t, 3*time.Second, func() bool {
		st, pErr := kongd.ProbeStatus(ctx, cfg.SocketPath)
		return pErr == nil && st.Running
	})

	evCh := make(chan kongd.SequencedEvent, 32)
	remoteClient, boot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:          cfg,
		ClientLabel:     "test-split-term",
		WantDataTickets: true,
		AutoStart:       false,
		OnEvent: func(ev kongd.SequencedEvent) {
			select {
			case evCh <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect remote server: %v", err)
	}
	defer remoteClient.Close(ctx)

	a := newApp()
	defer a.shutdownTerminals()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.status = kongd.ServerStatus{Running: true, HostID: "local-host-id-distinct"}

	const remoteSID = "remote-mac"
	const connGen uint64 = 1
	rec := kongd.HostRecord{ID: remoteSID, Label: "remote-mac", Endpoints: []string{"unix://" + cfg.SocketPath}}
	remoteStatus := boot.ServerStatus
	remoteStatus.HostID = "remote-host-id-distinct"
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[remoteSID] = &serverConnState{
		record:        rec,
		gen:           connGen,
		client:        remoteClient,
		connected:     true,
		transportKind: "ssh",
		status:        remoteStatus,
	}
	a.hub.mu.Unlock()

	a.recordServerAgentIndex(remoteSID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-07", Name: "07", RootPath: remoteProjDir}},
		Sessions: []agentsvc.Session{{ID: "s-07", ProjectID: "p-07", Title: "在吗", UpdatedAt: 300}},
	})

	tt := ui.NewTester(a.view, 1280, 800)
	a.bindActivePaneToSession("@remote-mac/s-07")
	tt.Frame()

	// Click "分屏打开终端" once on the remote chat pane.
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if !a.toggleWorkspaceTerminalSplit(a.primaryChatBlockInWindow(win).ID) {
		t.Fatal("failed to open terminal split")
	}
	tt.Frame()

	termBlkID := win.FocusedBlockID
	termBlk := wl.Blocks[termBlkID]
	if termBlk == nil || termBlk.Kind != blockKindTerminal {
		t.Fatalf("expected focused block %q to be terminal, got %+v", termBlkID, termBlk)
	}

	// Rendering the first frame starts attachTerminalClient asynchronously and pre-assigns TerminalID immediately.
	tt.Frame()
	if !strings.HasPrefix(termBlk.TerminalID, "@remote-mac/term-") {
		t.Fatalf("expected pre-assigned qualified TerminalID immediately on attach start, got %q", termBlk.TerminalID)
	}

	// Even if terminal_index_changed or reconnect reconciliation fires BEFORE bindTerminalConn finishes,
	// it must recognize termBlk's pre-assigned TerminalID and never split a duplicate second terminal pane.
	_, rawPreID := splitServerEntityID(termBlk.TerminalID)
	inFlightPayload, _ := json.Marshal(map[string]any{
		"terminals": []termsvc.SessionInfo{{
			ID:             rawPreID,
			ProjectID:      "p-07",
			AgentSessionID: "s-07",
			Cwd:            remoteProjDir,
		}},
	})
	a.handleRemoteHostEvent(remoteSID, connGen, kongd.SequencedEvent{
		Type: "terminal_index_changed",
		Data: inFlightPayload,
	})
	a.onRemoteTerminalServerConnected(remoteSID, []termsvc.SessionInfo{{
		ID:             rawPreID,
		ProjectID:      "p-07",
		AgentSessionID: "s-07",
		Cwd:            remoteProjDir,
	}})

	// Wait for the real remote PTY stream to attach and drain all live server events (including terminal_index_changed).
	deadline := time.Now().Add(5 * time.Second)
	attached := false
	for time.Now().Before(deadline) {
		for {
			select {
			case ev := <-evCh:
				a.handleRemoteHostEvent(remoteSID, connGen, ev)
			default:
				goto drained
			}
		}
	drained:
		tt.Frame()
		a.term.mu.Lock()
		v := a.term.views[termBlkID]
		attached = v != nil && v.term != nil && !v.attaching
		a.term.mu.Unlock()
		if attached {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !attached {
		t.Fatalf("timed out waiting for remote terminal block %s to attach (errMsg=%q)", termBlkID, a.term.views[termBlkID].errMsg)
	}

	// Drain any trailing events after attach and verify still only 1 terminal block exists.
	time.Sleep(50 * time.Millisecond)
	for {
		select {
		case ev := <-evCh:
			a.handleRemoteHostEvent(remoteSID, connGen, ev)
		default:
			goto doneDrain
		}
	}
doneDrain:
	tt.Frame()

	var termIDs []string
	for _, bid := range leafBlockIDsInWindow(win) {
		if b := wl.Blocks[bid]; b != nil && b.Kind == blockKindTerminal {
			termIDs = append(termIDs, bid)
		}
	}
	if len(termIDs) != 1 {
		t.Fatalf("expected exactly 1 terminal pane after clicking Split Terminal once, got %d (%v)", len(termIDs), termIDs)
	}
}

func TestTailscaleCustomDomainTransportBadge(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	if got := classifyEndpointTransport("https://mac.tail123.ts.net"); got != "tailscale" {
		t.Fatalf("official ts.net endpoint = %q, want tailscale", got)
	}
	if got := classifyEndpointTransport("https://api.example.com"); got != "https" {
		t.Fatalf("ordinary https endpoint = %q, want https", got)
	}
	if got := classifyEndpointTransportWithNetwork("https://office-mac-remote.ts.example.net", kongd.NetworkStatus{
		DNSName: "office-mac.ts.example.net",
	}); got != "tailscale" {
		t.Fatalf("headscale peer sharing local MagicDNS suffix = %q, want tailscale", got)
	}
	if got := classifyEndpointTransportWithNetwork("https://api.example.com", kongd.NetworkStatus{
		DNSName: "office-mac.ts.example.net",
	}); got != "https" {
		t.Fatalf("non-tailnet https endpoint should stay https, got %q", got)
	}
	if got := classifyConnectedTransport("https://office-mac-remote.ts.example.net", kongd.ServerStatus{
		You: &kongd.Principal{Kind: "tailscale_owner", Transport: "tsnet", Path: "tailscale"},
	}); got != "tailscale" {
		t.Fatalf("connected tsnet principal = %q, want tailscale", got)
	}
	if got := classifyConnectedTransport("https://office-mac-remote.ts.example.net", kongd.ServerStatus{
		Network: kongd.NetworkStatus{DNSName: "office-mac-remote.ts.example.net"},
	}); got != "tailscale" {
		t.Fatalf("connected matching Network.DNSName = %q, want tailscale", got)
	}
	if got := classifyConnectedTransport("https://api.example.com", kongd.ServerStatus{
		You:     &kongd.Principal{Kind: "paired_bearer", Transport: "tcp", Path: "tcp"},
		Network: kongd.NetworkStatus{DNSName: "other.ts.example.net"},
	}); got != "https" {
		t.Fatalf("connected non-tailscale https = %q, want https", got)
	}

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.status = kongd.ServerStatus{
		Running: true,
		Network: kongd.NetworkStatus{
			SignedIn: true,
			DNSName:  "office-mac.ts.example.net",
		},
	}

	devRemoteRec := kongd.HostRecord{
		ID:        "host:office-mac",
		Label:     "office-mac",
		Endpoints: []string{"https://office-mac-remote.ts.example.net"},
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{devRemoteRec}
	a.hub.conns[devRemoteRec.ID] = &serverConnState{
		record:         devRemoteRec,
		connected:      true,
		activeEndpoint: "https://office-mac-remote.ts.example.net",
		// Simulate stale pre-connect classification to ensure hostTransportKind still resolves Tailscale.
		transportKind: "https",
		status: kongd.ServerStatus{
			Running: true,
			You:     &kongd.Principal{Kind: "tailscale_owner", Transport: "tsnet", Path: "tailscale"},
			Network: kongd.NetworkStatus{DNSName: "office-mac-remote.ts.example.net"},
		},
	}
	a.hub.mu.Unlock()

	// Verify Settings -> Devices & Network badge shows Tailscale (and NOT HTTPS).
	for idx, cat := range settingsCategories {
		if cat.id == "devices" {
			a.settings.navigate(idx)
			break
		}
	}
	settingsTester := ui.NewTester(a.settingsView, 920, 960)
	if !settingsTester.HasText("office-mac") || !settingsTester.HasText("Tailscale") {
		t.Fatal("expected office-mac with Tailscale badge in Devices settings")
	}
	if settingsTester.HasText("HTTPS") {
		t.Fatal("did not expect HTTPS badge for Headscale Tailscale host in Remote Hosts settings")
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestLocalHostDisconnectRecoveryAndLocalizedHostError(t *testing.T) {
	localState := t.TempDir()
	projDir := t.TempDir()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", localState)

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.runtimeReady = true
	a.server.connected = false
	a.server.stopRequested = true

	remoteRec := kongd.HostRecord{
		ID:        "host:office-mac",
		Label:     "office-mac",
		Endpoints: []string{"https://office-mac-remote.ts.example.net"},
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{remoteRec}
	a.hub.conns[remoteRec.ID] = &serverConnState{
		record:        remoteRec,
		connected:     true,
		transportKind: "tailscale",
	}
	a.hub.mu.Unlock()
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "p-local", Name: "Kong", RootPath: projDir}},
		Sessions: []agentsvc.Session{{ID: "s-local", ProjectID: "p-local", Title: "客户端与服务端日志位置确认", UpdatedAt: time.Now().UnixMilli()}},
	})

	// 1. Verify hostNotConnectedError formats localized strings in zh-Hans and EN (never raw "not connected to host").
	if got := a.formatAppError(hostNotConnectedError{serverID: localServerID}); got != "Kong 服务未连接" {
		t.Fatalf("zh-Hans local hostNotConnectedError = %q, want %q", got, "Kong 服务未连接")
	}
	if got := a.formatAppError(hostNotConnectedError{serverID: remoteRec.ID}); got != "未连接到 office-mac，正在重连…" {
		t.Fatalf("zh-Hans remote hostNotConnectedError = %q, want %q", got, "未连接到 office-mac，正在重连…")
	}
	a.prefs.Interface.Language = "en"
	if got := a.formatAppError(hostNotConnectedError{serverID: localServerID}); got != "Kong Server offline" {
		t.Fatalf("EN local hostNotConnectedError = %q, want %q", got, "Kong Server offline")
	}
	if got := a.formatAppError(hostNotConnectedError{serverID: remoteRec.ID}); got != "Not connected to office-mac. Reconnecting…" {
		t.Fatalf("EN remote hostNotConnectedError = %q, want %q", got, "Not connected to office-mac. Reconnecting…")
	}

	// 2. A cached local session remains visible while the disconnect toast uses the selected language.
	a.prefs.Interface.Language = "zh-Hans"
	a.queueErrorToast(hostNotConnectedError{serverID: localServerID})
	tt := ui.NewTester(a.view, 1180, 760)
	if !tt.HasText("客户端与服务端日志位置确认") {
		t.Fatalf("expected cached local session while disconnected; index=%+v texts=%v", a.agent.index, tt.Texts())
	}
	if !tt.HasText("Kong 服务未连接") {
		t.Fatal("expected localized Kong 服务未连接 error toast")
	}
	if tt.HasText("not connected to host") {
		t.Fatal("must not render raw hardcoded English 'not connected to host' toast")
	}

	// 3. Verify callCodexRPC awaits an in-flight local reconnect so archiving succeeds once connected.
	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: localState})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	waitUntil(t, 3*time.Second, func() bool {
		st, pErr := kongd.ProbeStatus(ctx, cfg.SocketPath)
		return pErr == nil && st.Running
	})

	cl, _, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-local-archive-wait",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect local server: %v", err)
	}
	defer cl.Close(ctx)

	var addedProj struct {
		Project agentsvc.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"root_path": projDir}, &addedProj); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createdSess struct {
		Session agentsvc.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": addedProj.Project.ID,
		"title":      "客户端与服务端日志位置确认",
	}, &createdSess); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}

	// Simulate local connection in flight when archive RPC starts.
	a.server.connected = false
	a.server.client = nil
	a.server.connecting = true
	a.beginLocalConnectWait()

	rpcErrCh := make(chan error, 1)
	var archivedOut struct {
		Index agentsvc.IndexSnapshot `json:"index"`
	}
	go func() {
		rCtx, rCancel := context.WithTimeout(ctx, 3*time.Second)
		defer rCancel()
		_, rErr := a.callAgentRPC(rCtx, localServerID, "agent.session.archive", map[string]any{
			"session_id": createdSess.Session.ID,
		}, &archivedOut)
		rpcErrCh <- rErr
	}()

	time.Sleep(40 * time.Millisecond)
	a.finishLocalConnectWait(cl)

	if rErr := <-rpcErrCh; rErr != nil {
		t.Fatalf("expected callCodexRPC(archive) to succeed after awaiting local connect, got: %v", rErr)
	}
	a.server.client = cl
	a.server.connected = true
	a.server.connecting = false
	if len(archivedOut.Index.ArchivedSessions) != 1 || archivedOut.Index.ArchivedSessions[0].ID != createdSess.Session.ID {
		t.Fatalf("expected archived session %q in snapshot, got %+v", createdSess.Session.ID, archivedOut.Index.ArchivedSessions)
	}
}

func TestRemoteAgentSessionCreateHealthCheckAndGenerationChange(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if !remoteAgentRPCNeedsHealthCheck("agent.session.create") {
		t.Fatal("expected agent.session.create to require remote connection health check")
	}

	var connections, firstCreates, laterCreates atomic.Int32
	var stale atomic.Bool
	status := kongd.ServerStatus{Running: true, InstanceID: "test-remote-create"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		number := connections.Add(1)
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		if err := write(kongd.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongd.ControlProtocol,
			APIRevision: kongd.CurrentAPIRevision,
			Client:      &kongd.WelcomeClient{ID: "test-client"},
		}); err != nil {
			return
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if err := json.Unmarshal(raw, &request); err != nil {
				return
			}
			var payload any = struct{}{}
			switch request.Method {
			case "server.bootstrap":
				payload = kongd.BootstrapOutput{ServerStatus: status}
			case "server.status":
				if number == 1 && stale.Load() {
					continue
				}
				payload = status
			case "agent.session.create":
				if number == 1 {
					firstCreates.Add(1)
				} else {
					laterCreates.Add(1)
				}
				payload = map[string]any{
					"session":      agentsvc.Session{ID: "sess-remote-1", ProjectID: "proj-1", Title: "Prompt"},
					"attached":     true,
					"turn_started": true,
					"turn_id":      "turn-remote-1",
				}
			}
			body, _ := json.Marshal(payload)
			if err := write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body}); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	app := newApp()
	app.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{ID: "test-remote-create", Label: "Test Mac", Endpoints: []string{server.URL}}
	app.hub.conns[host.ID] = &serverConnState{record: host}
	defer app.shutdownRemoteHub()
	app.connectRemoteHostAsync(host.ID)

	initial, err := app.awaitRemoteAgentConnection(ctx, host.ID)
	if err != nil || initial.client == nil {
		t.Fatalf("initial connection failed: %v", err)
	}
	stale.Store(true)

	var out struct {
		Session     agentsvc.Session `json:"session"`
		TurnStarted bool             `json:"turn_started"`
		TurnID      string           `json:"turn_id"`
	}
	_, sentGen, err := app.callAgentRPCWithGeneration(ctx, host.ID, "agent.session.create", map[string]any{
		"project_id": qualifyServerEntityID(host.ID, "proj-1"),
		"attach":     true,
	}, &out)
	if err != nil || !out.TurnStarted || out.TurnID != "turn-remote-1" || sentGen == initial.gen {
		t.Fatalf("create after stale reconnect = %+v gen=%d (initial=%d) err=%v", out, sentGen, initial.gen, err)
	}
	if firstCreates.Load() != 0 || laterCreates.Load() != 1 {
		t.Fatalf("create sends on stale/replacement connection = %d/%d", firstCreates.Load(), laterCreates.Load())
	}

	// Simulate another route reconnect while the create response is in flight:
	// remote create results must NOT be dropped on generation advance.
	app.hub.mu.Lock()
	app.hub.conns[host.ID].gen++
	app.hub.mu.Unlock()
	if !app.canApplyAgentCreateResult(host.ID, initial.gen, nil) {
		t.Fatal("expected succeeded remote session create to still apply after generation advance")
	}
	if !app.canApplyAgentCreateResult(host.ID, initial.gen, errors.New("network dropped")) {
		t.Fatal("expected failed remote session create to still restore draft after generation advance")
	}
	// Local server generation gating remains preserved.
	app.server.gen = 1
	if !app.canApplyAgentCreateResult(localServerID, 1, nil) {
		t.Fatal("expected local session create with matching gen to apply")
	}
	app.server.gen = 2
	if app.canApplyAgentCreateResult(localServerID, 1, nil) {
		t.Fatal("expected local session create with stale gen to stay gated")
	}
}

func TestProbeHigherRoutesSkipsNilPingOnlyCandidateWithoutPanic(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	status := kongd.ServerStatus{Running: true, InstanceID: "test-probe-ping-only", HostID: "host-probe-ping-only"}
	activeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ping" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(value any) error {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		if err := write(kongd.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongd.ControlProtocol,
			APIRevision: kongd.CurrentAPIRevision,
			Client:      &kongd.WelcomeClient{ID: "test-client"},
		}); err != nil {
			return
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request kongd.RequestMessage
			if json.Unmarshal(raw, &request) != nil {
				return
			}
			var payload any = struct{}{}
			switch request.Method {
			case "server.bootstrap":
				payload = kongd.BootstrapOutput{ServerStatus: status}
			case "server.status":
				time.Sleep(5 * time.Millisecond)
				payload = status
			}
			body, _ := json.Marshal(payload)
			if err := write(kongd.ResponseMessage{Type: "response", ID: request.ID, Payload: body}); err != nil {
				return
			}
		}
	}))
	defer activeServer.Close()

	var slowPingCalls atomic.Int32
	slowCandidate := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ping" {
			slowPingCalls.Add(1)
			time.Sleep(35 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	defer slowCandidate.Close()
	slowFP := kongd.SPKIFingerprint(slowCandidate.Certificate())

	cli, boot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:        kongd.Config{StateDir: t.TempDir()},
		Endpoint:      activeServer.URL,
		LiteBootstrap: true,
		AutoStart:     false,
	})
	if err != nil {
		t.Fatalf("connect active server: %v", err)
	}
	defer cli.Close(context.Background())

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	host := kongd.HostRecord{
		ID:             "host-probe-ping-only",
		Label:          "Probe Test Mac",
		HostID:         status.HostID,
		TLSFingerprint: slowFP,
		Endpoints:      []string{activeServer.URL, slowCandidate.URL},
	}
	a.hub.conns[host.ID] = &serverConnState{
		record:         host,
		client:         cli,
		connected:      true,
		activeEndpoint: activeServer.URL,
		activeRouteIdx: 0,
		lastRouteIdx:   0,
		transportKind:  "p2p",
		gen:            1,
		status:         boot.ServerStatus,
		routes: []endpointRouteState{
			{Endpoint: activeServer.URL, Transport: "p2p", Active: true},
			{Endpoint: slowCandidate.URL, Transport: "lan", Probing: true},
		},
	}

	// Regression for TestFlight v0.2.24/v0.2.25 crash:
	// ProbeEndpointPing returns pingRTT >= activeRTT with client == nil, err == nil.
	// probeHigherRoutesForHost must update candidate RTT metadata without selecting
	// the nil-client probe as best or calling (*kongd.Client).Close on nil.
	a.probeHigherRoutesForHost(host.ID, 1, host, len(host.Endpoints))

	if slowPingCalls.Load() != 1 {
		t.Fatalf("expected 1 /api/ping pre-check on slow candidate, got %d", slowPingCalls.Load())
	}
	a.hub.mu.RLock()
	st := a.hub.conns[host.ID]
	gotActiveIdx := st.activeRouteIdx
	gotClient := st.client
	gotCandRoute := st.routes[1]
	a.hub.mu.RUnlock()
	if gotActiveIdx != 0 || gotClient != cli {
		t.Fatalf("expected active route 0 and original client preserved, got idx=%d clientMatch=%v", gotActiveIdx, gotClient == cli)
	}
	if gotCandRoute.Probing || gotCandRoute.LastErr != "" || gotCandRoute.RTTMs < 20 || gotCandRoute.CheckedAt.IsZero() {
		t.Fatalf("expected candidate route RTT updated from ping pre-check, got %+v", gotCandRoute)
	}
}

func TestPingSingleEndpointSkipsBootstrap(t *testing.T) {
	status := kongd.ServerStatus{
		Running:    true,
		HostID:     "hostid-ping-only",
		InstanceID: "inst-ping-only",
		Version:    kongd.Version,
	}
	var bootstrapCalls atomic.Int32
	var statusCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{kongd.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		write := func(v any) error {
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, raw)
		}
		if err := write(kongd.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongd.ControlProtocol,
			APIRevision: kongd.CurrentAPIRevision,
			Client:      &kongd.WelcomeClient{ID: "ping-probe-client"},
		}); err != nil {
			return
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req kongd.RequestMessage
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			switch req.Method {
			case "server.bootstrap":
				bootstrapCalls.Add(1)
				_ = write(kongd.ResponseMessage{
					Type:  "response",
					ID:    req.ID,
					Error: kongd.NewAPIError(kongd.ErrCodeTooLarge, 413, "response exceeds max_message_bytes"),
				})
			case "server.status":
				statusCalls.Add(1)
				body, _ := json.Marshal(status)
				_ = write(kongd.ResponseMessage{Type: "response", ID: req.ID, Payload: body})
			}
		}
	}))
	defer srv.Close()

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	rec := kongd.HostRecord{
		ID:        "host:ping-no-bootstrap",
		Label:     "Large Store Host",
		HostID:    status.HostID,
		Endpoints: []string{srv.URL},
		Disabled:  true,
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})
	a.pingSingleEndpointAsync(rec.ID, 0)

	deadline := time.Now().Add(3 * time.Second)
	var snap serverConnState
	for time.Now().Before(deadline) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if len(snap.routes) == 1 && !snap.routes[0].Probing && !snap.routes[0].CheckedAt.IsZero() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(snap.routes) != 1 || snap.routes[0].LastErr != "" || snap.routes[0].RTTMs <= 0 {
		t.Fatalf("expected lightweight route speed test to succeed despite 413 on server.bootstrap, got %+v", snap.routes)
	}
	if got := bootstrapCalls.Load(); got != 0 {
		t.Fatalf("expected 0 server.bootstrap calls during route speed test, got %d", got)
	}
	if got := statusCalls.Load(); got != 1 {
		t.Fatalf("expected 1 server.status call during route speed test, got %d", got)
	}
}

func TestRemoteHostAgentIndexDeltaEvent(t *testing.T) {
	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	sid := "host:delta-remote"
	baseSnap := qualifyAgentIndex(sid, agentsvc.IndexSnapshot{
		Revision: 5,
		Projects: []agentsvc.Project{{ID: "proj-1", Name: "RemoteProj", RootPath: "/srv/app"}},
		Sessions: []agentsvc.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Initial", UpdatedAt: 100},
		},
	})
	a.hub.conns[sid] = &serverConnState{
		record:     kongd.HostRecord{ID: sid, Label: "Remote Delta"},
		connected:  true,
		gen:        3,
		agentIndex: baseSnap,
	}
	a.rebuildMergedAgentIndex()

	delta := agentsvc.IndexDelta{
		BaseRevision: 5,
		Revision:     6,
		UpsertedSessions: []agentsvc.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Updated Title", UpdatedAt: 200},
			{ID: "sess-2", ProjectID: "proj-1", Title: "New Child", UpdatedAt: 250, Lineage: agentsvc.SessionLineage{ParentSessionID: "sess-1", Kind: agentsvc.LineageKindSideChatFleeting}},
		},
	}
	raw, _ := json.Marshal(delta)
	a.handleRemoteHostEvent(sid, 3, kongd.SequencedEvent{Seq: 1, Type: "agent_index_delta", Data: raw})

	a.hub.mu.RLock()
	gotIdx := a.hub.conns[sid].agentIndex
	a.hub.mu.RUnlock()
	if gotIdx.Revision != 6 || len(gotIdx.Sessions) != 2 {
		t.Fatalf("expected rev=6 with 2 qualified sessions, got rev=%d len=%d", gotIdx.Revision, len(gotIdx.Sessions))
	}
	if gotIdx.Sessions[0].ID != qualifyServerEntityID(sid, "sess-2") ||
		gotIdx.Sessions[0].Lineage.ParentSessionID != qualifyServerEntityID(sid, "sess-1") {
		t.Fatalf("expected newest session first with qualified parent ID, got %+v", gotIdx.Sessions[0])
	}
	if gotIdx.Sessions[1].Title != "Updated Title" {
		t.Fatalf("expected sess-1 title updated, got %+v", gotIdx.Sessions[1])
	}
}
