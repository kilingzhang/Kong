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
	"strings"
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
	assertBadge("Fix local layout", "local-repo", "Local")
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
	assertBadge("Fix local layout", "local-repo", "Local")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-en-classic.png")
	a.material = 0

	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(true)
	tt.Frame()
	assertBadge("Fix local layout", "local-repo", "本机")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-zh.png")
	a.material = 1
	tt.Frame()
	assertBadge("Fix local layout", "local-repo", "本机")
	assertBadge("Train transformer", "remote-ml", "GPU Box")
	save("sidebar-machine-labels-zh-classic.png")
	a.material = 0

	a.agent.searchQuery = "Train"
	tt.Frame()
	assertBadge("Train transformer", "remote-ml", "GPU Box")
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

	host := kongd.HostRecord{ID: "remote", Label: "Remote Mac"}
	a.hub.hosts = []kongd.HostRecord{host}
	a.hub.conns[host.ID] = &serverConnState{record: host, connected: true, transportKind: "ssh"}
	a.recordLocalAgentIndex(env.svc.Index())
	marker := time.Now().UnixMilli()
	a.recordServerAgentIndex(host.ID, agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: "remote-project", Name: "Remote Repo"}},
		Sessions: []agentsvc.Session{{
			ID: "remote-settled", ProjectID: "remote-project", Title: "Remote Settled", SettledAt: &marker,
		}},
	})
	a.agent.settledExpanded = true
	tt.Frame()

	row, ok := findSidebarButton(tt, "Remote Settled")
	if !ok {
		t.Fatalf("expected the settled session row, texts=%v", tt.Texts())
	}
	machine, ok := tt.Find(host.Label)
	if !ok || machine.Y < row.Y || machine.Y+machine.H > row.Y+row.H {
		t.Fatalf("expected plain machine label inside the settled row: row=%+v machine=%+v", row, machine)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, host.Label); ok {
		t.Fatalf("found machine group button %q in the settled row", host.Label)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "settled-plain-machine-label.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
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

	// 2. A cached local session keeps its label while the disconnect toast uses the selected language.
	a.prefs.Interface.Language = "zh-Hans"
	a.queueErrorToast(hostNotConnectedError{serverID: localServerID})
	tt := ui.NewTester(a.view, 1180, 760)
	if !tt.HasText("本机") || !tt.HasText("客户端与服务端日志位置确认") {
		t.Fatalf("expected cached local session with 本机 badge while disconnected; index=%+v texts=%v", a.agent.index, tt.Texts())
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
