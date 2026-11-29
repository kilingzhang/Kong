package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"kong/internal/agentproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/transport/sshaskpass"
	"kong/internal/transport/sshconfig"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func TestRemoteGitBranchSidebarNoStormAndBackoff(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	var gitCalls atomic.Int32
	var sawBranchOnly atomic.Bool
	var failGit atomic.Bool

	app := newApp()
	app.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	host := kongproto.HostRecord{ID: "test-remote-git", Label: "Test Remote"}
	fg := newFakeGateway("ingress")
	fg.HandleNode(host.ID, "fs.git_info", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		gitCalls.Add(1)
		var in kongrpc.FSGitInfoInput
		if json.Unmarshal(params, &in) == nil && in.BranchOnly {
			sawBranchOnly.Store(true)
		}
		if failGit.Load() {
			return nil, errors.New("git busy")
		}
		return kongrpc.FSGitInfoOutput{IsRepo: true, Root: "/repo", Branch: "main"}, nil
	})
	app.setTestGateway(fg)
	app.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: host.ID, Label: host.Label, Online: true},
	})
	defer app.gwMgr().ShutdownRemoteHub()

	proj := agentproto.Project{ID: qualifyServerEntityID(host.ID, "proj-1"), RootPath: "/repo"}

	// 1. Sidebar cached lookup must NOT fire remote fs.git_info RPCs.
	if br, ok := app.chatCtrl().AgentCachedGitBranchForProject(proj); br != "" || ok || gitCalls.Load() != 0 {
		t.Fatalf("sidebar cached lookup should not trigger remote RPC: branch=%q ok=%v calls=%d", br, ok, gitCalls.Load())
	}

	// 2. Active pane branch lookup sends branch_only=true and caches for 60s.
	br, isRepo := app.chatCtrl().AgentGitBranchForProject(proj)
	if !isRepo || br != "main" {
		t.Fatalf("agentGitBranchForProject = (%q, %v), want (main, true)", br, isRepo)
	}
	if !sawBranchOnly.Load() || gitCalls.Load() != 1 {
		t.Fatalf("expected 1 branch_only fs.git_info call, got calls=%d branchOnly=%v", gitCalls.Load(), sawBranchOnly.Load())
	}

	// 3. Sidebar now sees the cached branch without extra RPCs.
	if br, ok := app.chatCtrl().AgentCachedGitBranchForProject(proj); !ok || br != "main" || gitCalls.Load() != 1 {
		t.Fatalf("cached sidebar lookup = (%q, %v) calls=%d, want (main, true, 1)", br, ok, gitCalls.Load())
	}

	// 4. On transient failure after TTL expiry, keep previous branch and back off.
	failGit.Store(true)
	cacheKey := qualifyServerEntityID(host.ID, "/repo")
	app.chatCtrl().State.StatCaches.GitBranchCache[cacheKey].NextCheckAt = time.Now().Add(-time.Second)
	br, isRepo = app.chatCtrl().AgentGitBranchForProject(proj)
	if !isRepo || br != "main" {
		t.Fatalf("transient error must preserve cached branch, got (%q, %v)", br, isRepo)
	}
	if gitCalls.Load() != 2 {
		t.Fatalf("expected 1 retry call, got %d", gitCalls.Load())
	}
	entry := app.chatCtrl().State.StatCaches.GitBranchCache[cacheKey]
	if entry.FailCount != 1 || time.Until(entry.NextCheckAt) < 20*time.Second {
		t.Fatalf("expected exponential backoff >= 20s after failure, got failCount=%d nextIn=%v", entry.FailCount, time.Until(entry.NextCheckAt))
	}
	// Immediate re-call during backoff must not fire another RPC.
	_, _ = app.chatCtrl().AgentGitBranchForProject(proj)
	if gitCalls.Load() != 2 {
		t.Fatalf("expected backoff to suppress immediate retry, got calls=%d", gitCalls.Load())
	}
}

func TestRemoteGitSummaryBackoffPreservesLastKnownSummary(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	var summaryCalls atomic.Int32
	var failSummary atomic.Bool

	app := newApp()
	app.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	host := kongproto.HostRecord{ID: "test-remote-summary", Label: "Test Remote"}
	fg := newFakeGateway("ingress")
	fg.HandleNode(host.ID, "fs.git_summary", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		summaryCalls.Add(1)
		if failSummary.Load() {
			return nil, errors.New("git summary timeout")
		}
		return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: "/repo", Branch: "develop"}, nil
	})
	app.setTestGateway(fg)
	app.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: host.ID, Label: host.Label, Online: true},
	})
	defer app.gwMgr().ShutdownRemoteHub()

	sum, _, errMsg := app.chatCtrl().AgentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
	if errMsg != "" || !sum.IsRepo || sum.Branch != "develop" || summaryCalls.Load() != 1 {
		t.Fatalf("initial summary = (%+v, %q) calls=%d", sum, errMsg, summaryCalls.Load())
	}

	// Expire TTL and inject transient error: previous summary stays intact and backoff engages.
	failSummary.Store(true)
	key := chat.GitSummaryCacheKey(host.ID, "/repo", "HEAD")
	app.chatCtrl().State.StatCaches.GitSummaryCache[key].NextCheckAt = time.Now().Add(-time.Second)
	sum, _, errMsg = app.chatCtrl().AgentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
	if !sum.IsRepo || sum.Branch != "develop" || errMsg == "" || summaryCalls.Load() != 2 {
		t.Fatalf("failed summary refresh = (%+v, %q) calls=%d", sum, errMsg, summaryCalls.Load())
	}
	entry := app.chatCtrl().State.StatCaches.GitSummaryCache[key]
	if entry.FailCount != 1 || time.Until(entry.NextCheckAt) < 20*time.Second {
		t.Fatalf("expected exponential backoff >= 20s, got failCount=%d nextIn=%v", entry.FailCount, time.Until(entry.NextCheckAt))
	}
	_, _, _ = app.chatCtrl().AgentGitSummaryForServer(host.ID, "/repo", "HEAD", false)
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
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"ssh://dev@gpu-box"}},
		{ID: "ts-node", Label: "TS Node", Endpoints: []string{"https://ts-node.tail.ts.net"}},
	}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{Record: a.gw.Hosts[0], Connected: true, TransportKind: "ssh"}}
	a.gw.Nodes["ts-node"] = &meshNodeState{ServerConnState: serverConnState{Record: a.gw.Hosts[1], Connected: true, TransportKind: "tailscale"}}

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-local", Name: "local-mac", RootPath: "/Users/example/kong"}},
		Sessions: []agentproto.Session{{ID: "s-local", ProjectID: "p-local", Title: "Local Thread"}},
	})
	a.gwMgr().RecordServerAgentIndex("gpu-box", agentproto.IndexSnapshot{
		Projects:         []agentproto.Project{{ID: "p-gpu", Name: "cuda-kernel", RootPath: "/home/example/cuda"}},
		Sessions:         []agentproto.Session{{ID: "s-gpu", ProjectID: "p-gpu", Title: "GPU Thread"}},
		ArchivedSessions: []agentproto.Session{{ID: "s-gpu-arch", ProjectID: "p-gpu", Title: "Archived GPU"}},
	})
	a.gwMgr().RecordServerAgentIndex("ts-node", agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-ts", Name: "api-srv", RootPath: "/srv/api"}},
		Sessions: []agentproto.Session{{ID: "s-ts", ProjectID: "p-ts", Title: "Tailscale Thread"}},
	})

	// Updating local index again must preserve remote projects, sessions, and archived sessions.
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-local", Name: "local-mac", RootPath: "/Users/example/kong"}},
		Sessions: []agentproto.Session{{ID: "s-local", ProjectID: "p-local", Title: "Local Thread Updated"}},
	})

	if len(a.chatCtrl().State.Index.Projects) != 3 {
		t.Fatalf("expected 3 merged projects, got %d: %+v", len(a.chatCtrl().State.Index.Projects), a.chatCtrl().State.Index.Projects)
	}
	if len(a.chatCtrl().State.Index.Sessions) != 3 {
		t.Fatalf("expected 3 merged sessions, got %d", len(a.chatCtrl().State.Index.Sessions))
	}
	if len(a.chatCtrl().State.Index.ArchivedSessions) != 1 || a.chatCtrl().State.Index.ArchivedSessions[0].ID != "@gpu-box/s-gpu-arch" {
		t.Fatalf("expected qualified archived session from gpu-box, got %+v", a.chatCtrl().State.Index.ArchivedSessions)
	}

	// Verify routeCodexRPC unwraps qualified IDs and qualifyCodexRawPayload re-qualifies responses.
	routedSID, wireParams := a.gwMgr().RouteAgentRPC(localServerID, map[string]any{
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
	resp := gateway.QualifyAgentRawPayload("gpu-box", json.RawMessage(`{"session":{"id":"s-new","project_id":"p-gpu"}}`))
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff) // Animation Style: Off
	a.server.Connected = true
	now := time.Now().UnixMilli()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-loc", Name: "local-repo", RootPath: "/tmp/local-repo"}},
		Sessions: []agentproto.Session{{ID: "s-loc", ProjectID: "p-loc", Title: "Fix local layout", UpdatedAt: now - 1000}},
	})

	// A local-only sidebar needs no machine label.
	tt := ui.NewTester(a.view, 1180, 760)
	if !tt.HasText("Fix local layout") {
		t.Fatalf("expected local session in single-host sidebar; index=%+v texts=%v", a.chatCtrl().State.Index, tt.Texts())
	}
	if tt.HasText("Local") {
		t.Fatal("local-only sidebar should omit the Local badge")
	}

	// Enable multi-host mode with SSH (connected), Tailscale (needs install), and TCP (offline).
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"ssh://dev@gpu-box"}},
		{ID: "ts-node", Label: "Tailnet Mac", Endpoints: []string{"https://mac.tail.ts.net"}},
		{ID: "edge-vm", Label: "Edge VM", Endpoints: []string{"tcp://10.0.0.8:9800"}},
	}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Connected:     true,
		TransportKind: "ssh",
	}}
	a.gw.Nodes["ts-node"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[1],
		TransportKind: "tailscale",
	}}
	a.gw.Nodes["edge-vm"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[2],
		LastErr:       "connection refused",
		TransportKind: "tcp",
	}}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordServerAgentIndex("gpu-box", agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "p-gpu", Name: "remote-ml", RootPath: "/home/example/ml"},
			{ID: "p-idle", Name: "Idle Repo", RootPath: "/home/example/idle"},
		},
		Sessions: []agentproto.Session{{ID: "s-gpu", ProjectID: "p-gpu", Title: "Train transformer", UpdatedAt: now}},
	})

	tt.Frame()
	engineLabel := a.settingsCtrl().EngineDisplayLabel(a.msg(), agentproto.EngineCodex)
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

	a.chatCtrl().State.SearchQuery = "Train"
	tt.Frame()
	assertBadge("Train transformer", "remote-ml", "GPU Box")
}

func TestSidebarMetaRowOpticalAlignment(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	now := time.Now().UnixMilli()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-loc", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{
			ID:        "s-loc",
			ProjectID: "p-loc",
			Title:     "UI 布局与时间显示优化",
			Branch:    "main",
			UpdatedAt: now - 60_000,
			UserSelection: agentproto.ExecutionProfile{
				Driver:             agentproto.DriverACP,
				ProviderInstanceID: "acp:antigravity",
			},
		}},
	})
	remote := kongproto.HostRecord{ID: "gih", Label: "kong-lab-pc-01", Endpoints: []string{"ssh://dev@gih"}}
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{remote}
	a.gw.Nodes[remote.ID] = &meshNodeState{ServerConnState: serverConnState{Record: remote, Connected: true, TransportKind: "ssh"}}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordServerAgentIndex(remote.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-rem", Name: "utility-x-cli", RootPath: "/srv/utility-x-cli"}},
		Sessions: []agentproto.Session{{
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
	logoRect, logoOK := tt.Find(a.settingsCtrl().EngineDisplayLabel(a.msg(), agentproto.EngineCodex))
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

	monRect, monOK := tt.Find(a.msg().SidebarMachineScope(a.gwMgr().ServerLabel(remote.ID)))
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
			agentproto.EngineCodex,
			"claude",
			agentproto.EngineAntigravity,
			"gemini",
			"grok",
			"opencode",
			"pi",
			"cursor",
			"muse",
		} {
			col := sidebarui.EngineBrandColor(eng, dark, fallback, false, false)
			if col.R == fallback.R && col.G == fallback.G && col.B == fallback.B {
				t.Fatalf("sidebarui.EngineBrandColor(%q, dark=%v) fell back to monochrome gray %+v", eng, dark, col)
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

	host := kongproto.HostRecord{ID: "remote", Label: "Remote Mac"}
	a.gw.Hosts = []kongproto.HostRecord{host}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true, TransportKind: "ssh"}}
	a.gwMgr().RecordLocalAgentIndex(env.svc.Index())
	now := time.Now().UnixMilli()
	a.gwMgr().RecordServerAgentIndex(host.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "remote-project", Name: "Remote Repo"}},
		Sessions: []agentproto.Session{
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
		if canUp, canDown := a.chatCtrl().AgentPinnedSessionMoveBounds(id); canUp || canDown {
			t.Fatalf("only pinned session on %q's host should have no move targets", id)
		}
	}
	for _, status := range []string{"running", "error", "idle"} {
		a.chatCtrl().SetAgentSessionStatus(env.s2.ID, status, "")
		tt.Frame()
		assertPinned(env.s2.Title)
		if _, _, _, _, running := a.agentSidebarShelfBuckets(); running != (status == "running") {
			t.Fatalf("unexpected running timer state for pinned session with status %q", status)
		}
	}

	click(t, tt, env.s2.Title)
	if w := a.wsCtrl().EnsureLayout(); w.Blocks[w.ActiveWindow().FocusedBlockID].SessionID != env.s2.ID {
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

	host := kongproto.HostRecord{ID: "remote", Label: "Remote Mac"}
	host2 := kongproto.HostRecord{ID: "gpu", Label: "GPU Box"}
	a.gw.Hosts = []kongproto.HostRecord{host, host2}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true, TransportKind: "ssh"}}
	a.gw.Nodes[host2.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host2, Connected: true, TransportKind: "ssh"}}
	localIdx := env.svc.Index()
	localIdx.Sessions = append(localIdx.Sessions, agentproto.Session{
		ID:        "local-settled",
		ProjectID: env.proj1.ID,
		Title:     "Iroh P2P Remote Desktop Architecture",
		SettledAt: &marker,
		UpdatedAt: localSettledUpdated,
		CreatedAt: localSettledUpdated,
		Lineage:   agentproto.SessionLineage{ForkedFromID: "parent-sess"},
	})
	a.gwMgr().RecordLocalAgentIndex(localIdx)
	a.gwMgr().RecordServerAgentIndex(host.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "remote-project", Name: "Remote Repo"}},
		Sessions: []agentproto.Session{{
			ID:        "remote-settled",
			ProjectID: "remote-project",
			Title:     "Remote Settled",
			SettledAt: &marker,
			UpdatedAt: remoteSettledUpdated,
			CreatedAt: remoteSettledUpdated,
		}},
	})
	a.gwMgr().RecordServerAgentIndex(host2.ID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "gpu-project", Name: "GPU Repo"}},
		Sessions: []agentproto.Session{{
			ID:        "remote-settled-short",
			ProjectID: "gpu-project",
			Title:     "Remote Quick Task",
			SettledAt: &marker,
			UpdatedAt: remoteSettled2Updated,
			CreatedAt: remoteSettled2Updated,
		}},
	})
	a.chatCtrl().State.SidebarShelves.SettledExpanded = true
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	a.subsystems.devices.RemoteHosts.ProbeLoaded = true
	a.subsystems.devices.RemoteHosts.SSHCaps = sshconfig.ClientCapabilities{
		Available:       true,
		SupportsSetEnv:  true,
		VersionRaw:      "OpenSSH_9.8p1",
		TermGuardActive: true,
	}

	for idx, cat := range settingsui.Categories {
		if cat.ID == "devices" {
			a.settings.Navigate(idx)
			break
		}
	}

	tt := ui.NewTester(a.settingsView, 920, 1400)
	if !tt.HasText("No devices added") {
		t.Fatal("expected empty devices card")
	}

	// Open Add Device modal and check cleartext warning on non-loopback tcp:// endpoint.
	a.subsystems.devices.OpenAddRemoteHostModal()
	a.subsystems.devices.RemoteHosts.DraftLabel = "Staging Box"
	a.subsystems.devices.RemoteHosts.DraftEndpoints = []string{"tcp://203.0.113.42:9800"}
	tt.Frame()
	if !tt.HasText("Add Device") {
		t.Fatal("expected Add Device dialog title")
	}
	if !tt.HasText("Unencrypted endpoint over a non-local network. Prefer ssh:// or https:// (Tailscale) to protect credentials and traffic.") {
		t.Fatal("expected cleartext endpoint warning banner for non-loopback tcp://")
	}

	// Switching to ssh:// clears the warning.
	a.subsystems.devices.RemoteHosts.DraftEndpoints = []string{"ssh://ubuntu@203.0.113.42"}
	tt.Frame()
	if tt.HasText("Unencrypted endpoint over a non-local network. Prefer ssh:// or https:// (Tailscale) to protect credentials and traffic.") {
		t.Fatal("ssh:// endpoint should not trigger cleartext warning")
	}
	a.subsystems.devices.RemoteHosts.EditorOpen = false

	// Verify ~/.ssh/config import modal with deduplication.
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "already", Label: "prod-1", Endpoints: []string{"ssh://prod-1"}},
	}
	a.subsystems.devices.RemoteHosts.SSHImport.ImportOpen = true
	a.subsystems.devices.RemoteHosts.SSHImport.ImportLoading = false
	a.subsystems.devices.RemoteHosts.SSHImport.ImportSelected = make(map[string]bool)
	a.subsystems.devices.RemoteHosts.SSHImport.DiscoveredSSH = []sshconfig.DiscoveredHost{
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
	remoteHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(remoteHome, "existing-proj"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, localClient, localBoot, _ := startIsolatedTestKongdWithShell(t, nil, nil)
	_, remoteClient, _, remoteState := startIsolatedTestKongdWithShell(t, []string{"tcp://127.0.0.1:0"}, nil)
	const gpuSID = "host:gpu-box"
	rec, remoteStatus := peerTestKongdNodes(t, localClient, remoteClient, gpuSID, "GPU Box")
	ctx := context.Background()

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.server.Client = localClient
	a.server.Connected = true
	a.server.Status = localBoot.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(localClient), localServerID, "Local", "local", 0)

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes[gpuSID] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{ID: rec.ID, HostID: remoteStatus.HostID, Label: "GPU Box", Online: true},
		ServerConnState: serverConnState{
			Record:        rec,
			Connected:     true,
			TransportKind: "tcp",
			Status:        remoteStatus,
		},
	}
	a.gw.Mu.Unlock()

	if !a.gwMgr().UsesGatewayFS(gpuSID) || a.gwMgr().CanOpenInLocalHostShell(gpuSID) {
		t.Fatal("expected usesGatewayFS(gpu-box) == true and canOpenInLocalHostShell == false when HostID differs")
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
	stagedAtts, stagedMedia, err := a.gwMgr().StageRemoteTurnAttachments(
		ctx,
		gpuSID,
		[]string{attLocal},
		[]agentproto.MediaInput{{Kind: "image", Path: imgLocal, Name: "diagram.png", MimeType: "image/png"}},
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
	a.openRemoteProjectPicker(gpuSID, "")
	a.subsystems.devices.LoadRemoteFolderPickerDir(remoteHome)

	waitUntil(t, 2*time.Second, func() bool {
		return !a.subsystems.devices.FolderPicker.Loading && a.subsystems.devices.FolderPicker.CurrentPath == remoteHome
	})
	tt.Frame()
	if !tt.HasText("Open Folder on GPU Box") || !tt.HasText("existing-proj") {
		t.Fatal("expected RemoteFolderPicker to list existing-proj")
	}

	a.subsystems.devices.FolderPicker.NewFolderOpen = true
	a.subsystems.devices.FolderPicker.NewFolderName = "fresh-service"
	a.subsystems.devices.CreateRemotePickerSubfolder()
	newDirPath := filepath.Join(remoteHome, "fresh-service")
	waitUntil(t, 2*time.Second, func() bool {
		return !a.subsystems.devices.FolderPicker.CreatingDir && !a.subsystems.devices.FolderPicker.Loading && a.subsystems.devices.FolderPicker.CurrentPath == newDirPath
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
		for _, p := range a.chatCtrl().State.Index.Projects {
			if strings.HasPrefix(p.ID, "@"+gpuSID+"/") && p.RootPath == canonicalNewDir {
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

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
	handler := a.subsystems.devices.SSHPrompts.HandlerForHost("gpu-box", "GPU Box")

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

			waitUntil(t, time.Second, func() bool { return a.subsystems.devices.SSHPrompts.PendingCount() == 1 })
			tt.Frame()
			if !tt.HasText(tc.wantTitle) {
				t.Fatalf("missing prompt title %q for %s", tc.wantTitle, tc.name)
			}
			if tc.typeText != "" {
				tt.Type(tc.typeText)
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
			waitUntil(t, time.Second, func() bool { return a.subsystems.devices.SSHPrompts.PendingCount() == 1 })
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
	remoteProjDir := t.TempDir()

	evCh := make(chan kongrpc.SequencedEvent, 32)
	_, localClient, localBoot, _ := startIsolatedTestKongdWithShell(t, nil, nil)
	_, remoteClient, _, _ := startIsolatedTestKongdWithShell(t, []string{"tcp://127.0.0.1:0"}, func(ev kongrpc.SequencedEvent) {
		select {
		case evCh <- ev:
		default:
		}
	})
	const remoteSID = "host:remote-mac"
	const connGen uint64 = 1
	rec, remoteStatus := peerTestKongdNodes(t, localClient, remoteClient, remoteSID, "remote-mac")

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Client = localClient
	a.server.Connected = true
	a.server.Status = localBoot.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(localClient), localServerID, "Local", "local", 0)

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes[remoteSID] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{ID: rec.ID, HostID: remoteStatus.HostID, Label: "remote-mac", Online: true},
		ServerConnState: serverConnState{
			Record:        rec,
			Gen:           connGen,
			Connected:     true,
			TransportKind: "tcp",
			Status:        remoteStatus,
		},
	}
	a.gw.Mu.Unlock()

	a.gwMgr().RecordServerAgentIndex(remoteSID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-07", Name: "07", RootPath: remoteProjDir}},
		Sessions: []agentproto.Session{{ID: "s-07", ProjectID: "p-07", Title: "在吗", UpdatedAt: 300}},
	})

	tt := ui.NewTester(a.view, 1280, 800)
	a.chatCtrl().BindActivePaneToSession("@host:remote-mac/s-07")
	tt.Frame()

	// Click "分屏打开终端" once on the remote chat pane.
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(a.chatCtrl().PrimaryChatBlockInWindow(win).ID) {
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
	if !strings.HasPrefix(termBlk.TerminalID, "@host:remote-mac/term-") {
		t.Fatalf("expected pre-assigned qualified TerminalID immediately on attach start, got %q", termBlk.TerminalID)
	}

	// Even if terminal_index_changed or reconnect reconciliation fires BEFORE bindTerminalConn finishes,
	// it must recognize termBlk's pre-assigned TerminalID and never split a duplicate second terminal pane.
	_, rawPreID := splitServerEntityID(termBlk.TerminalID)
	inFlightPayload, _ := json.Marshal(map[string]any{
		"terminals": []kongproto.SessionInfo{{
			ID:             rawPreID,
			ProjectID:      "p-07",
			AgentSessionID: "s-07",
			Cwd:            remoteProjDir,
		}},
	})
	a.gwMgr().HandleMeshNodeEvent(remoteSID, kongrpc.SequencedEvent{
		Type: "terminal_index_changed",
		Data: inFlightPayload,
	})
	a.onRemoteTerminalServerConnected(remoteSID, []kongproto.SessionInfo{{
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
				a.gwMgr().HandleMeshNodeEvent(remoteSID, ev)
			default:
				goto drained
			}
		}
	drained:
		tt.Frame()
		v := a.term.View(termBlkID)
		attached = v != nil && v.Term != nil && !v.Attaching
		if attached {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !attached {
		t.Fatalf("timed out waiting for remote terminal block %s to attach (errMsg=%q)", termBlkID, a.term.View(termBlkID).ErrMsg)
	}

	// Drain any trailing events after attach and verify still only 1 terminal block exists.
	time.Sleep(50 * time.Millisecond)
	for {
		select {
		case ev := <-evCh:
			a.gwMgr().HandleMeshNodeEvent(remoteSID, ev)
		default:
			goto doneDrain
		}
	}
doneDrain:
	tt.Frame()

	var termIDs []string
	for _, bid := range kit.LeafBlockIDsInWindow(win) {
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

	if got := gateway.ClassifyEndpointTransport("https://mac.tail123.ts.net"); got != "tailscale" {
		t.Fatalf("official ts.net endpoint = %q, want tailscale", got)
	}
	if got := gateway.ClassifyEndpointTransport("https://api.example.com"); got != "https" {
		t.Fatalf("ordinary https endpoint = %q, want https", got)
	}
	if got := gateway.ClassifyEndpointTransportWithNetwork("https://office-mac-remote.ts.example.net", kongproto.NetworkStatus{
		DNSName: "office-mac.ts.example.net",
	}); got != "tailscale" {
		t.Fatalf("headscale peer sharing local MagicDNS suffix = %q, want tailscale", got)
	}
	if got := gateway.ClassifyEndpointTransportWithNetwork("https://api.example.com", kongproto.NetworkStatus{
		DNSName: "office-mac.ts.example.net",
	}); got != "https" {
		t.Fatalf("non-tailnet https endpoint should stay https, got %q", got)
	}
	if got := gateway.ClassifyConnectedTransport("https://office-mac-remote.ts.example.net", kongproto.ServerStatus{
		You: &kongproto.Principal{Kind: "tailscale_owner", Transport: "tsnet", Path: "tailscale"},
	}); got != "tailscale" {
		t.Fatalf("connected tsnet principal = %q, want tailscale", got)
	}
	if got := gateway.ClassifyConnectedTransport("https://office-mac-remote.ts.example.net", kongproto.ServerStatus{
		Network: kongproto.NetworkStatus{DNSName: "office-mac-remote.ts.example.net"},
	}); got != "tailscale" {
		t.Fatalf("connected matching Network.DNSName = %q, want tailscale", got)
	}
	if got := gateway.ClassifyConnectedTransport("https://api.example.com", kongproto.ServerStatus{
		You:     &kongproto.Principal{Kind: "paired_bearer", Transport: "tcp", Path: "tcp"},
		Network: kongproto.NetworkStatus{DNSName: "other.ts.example.net"},
	}); got != "https" {
		t.Fatalf("connected non-tailscale https = %q, want https", got)
	}

	a := newApp()
	a.prefs.Interface.OnboardingCompleted = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{
		Running: true,
		Network: kongproto.NetworkStatus{
			SignedIn: true,
			DNSName:  "office-mac.ts.example.net",
		},
	}

	devRemoteRec := kongproto.HostRecord{
		ID:        "host:office-mac",
		Label:     "office-mac",
		Endpoints: []string{"https://office-mac-remote.ts.example.net"},
	}
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{devRemoteRec}
	a.gw.Nodes[devRemoteRec.ID] = &meshNodeState{ServerConnState: serverConnState{
		Record:         devRemoteRec,
		Connected:      true,
		ActiveEndpoint: "https://office-mac-remote.ts.example.net",
		// Simulate stale pre-connect classification to ensure hostTransportKind still resolves Tailscale.
		TransportKind: "https",
		Status: kongproto.ServerStatus{
			Running: true,
			You:     &kongproto.Principal{Kind: "tailscale_owner", Transport: "tsnet", Path: "tailscale"},
			Network: kongproto.NetworkStatus{DNSName: "office-mac-remote.ts.example.net"},
		},
	}}
	a.gw.Mu.Unlock()

	// Verify Settings -> Devices & Network badge shows Tailscale (and NOT HTTPS).
	for idx, cat := range settingsui.Categories {
		if cat.ID == "devices" {
			a.settings.Navigate(idx)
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.winLifecycle.runtimeReady = true
	a.server.Connected = false
	a.server.ConnLife.StopRequested = true

	remoteRec := kongproto.HostRecord{
		ID:        "host:office-mac",
		Label:     "office-mac",
		Endpoints: []string{"https://office-mac-remote.ts.example.net"},
	}
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{remoteRec}
	a.gw.Nodes[remoteRec.ID] = &meshNodeState{ServerConnState: serverConnState{
		Record:        remoteRec,
		Connected:     true,
		TransportKind: "tailscale",
	}}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p-local", Name: "Kong", RootPath: projDir}},
		Sessions: []agentproto.Session{{ID: "s-local", ProjectID: "p-local", Title: "客户端与服务端日志位置确认", UpdatedAt: time.Now().UnixMilli()}},
	})

	// 1. Verify hostNotConnectedError formats localized strings in zh-Hans and EN (never raw "not connected to host").
	if got := a.gwMgr().FormatAppError(hostNotConnectedError{ServerID: localServerID}); got != "Kong 服务未连接" {
		t.Fatalf("zh-Hans local hostNotConnectedError = %q, want %q", got, "Kong 服务未连接")
	}
	if got := a.gwMgr().FormatAppError(hostNotConnectedError{ServerID: remoteRec.ID}); got != "未连接到 office-mac，正在重连…" {
		t.Fatalf("zh-Hans remote hostNotConnectedError = %q, want %q", got, "未连接到 office-mac，正在重连…")
	}
	a.prefs.Interface.Language = "en"
	if got := a.gwMgr().FormatAppError(hostNotConnectedError{ServerID: localServerID}); got != "Kong Server offline" {
		t.Fatalf("EN local hostNotConnectedError = %q, want %q", got, "Kong Server offline")
	}
	if got := a.gwMgr().FormatAppError(hostNotConnectedError{ServerID: remoteRec.ID}); got != "Not connected to office-mac. Reconnecting…" {
		t.Fatalf("EN remote hostNotConnectedError = %q, want %q", got, "Not connected to office-mac. Reconnecting…")
	}

	// 2. A cached local session remains visible while the disconnect toast uses the selected language.
	a.prefs.Interface.Language = "zh-Hans"
	a.shell().QueueErrorToast(hostNotConnectedError{ServerID: localServerID})
	tt := ui.NewTester(a.view, 1180, 760)
	if !tt.HasText("客户端与服务端日志位置确认") {
		t.Fatalf("expected cached local session while disconnected; index=%+v texts=%v", a.chatCtrl().State.Index, tt.Texts())
	}
	if !tt.HasText("Kong 服务未连接") {
		t.Fatal("expected localized Kong 服务未连接 error toast")
	}
	if tt.HasText("not connected to host") {
		t.Fatal("must not render raw hardcoded English 'not connected to host' toast")
	}

	// 3. Verify callCodexRPC awaits an in-flight local reconnect so archiving succeeds once connected.
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: localState})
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
		st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath)
		return pErr == nil && st.Running
	})

	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-local-archive-wait",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect local server: %v", err)
	}
	defer cl.Close(ctx)

	var addedProj struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"root_path": projDir}, &addedProj); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createdSess struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": addedProj.Project.ID,
		"title":      "客户端与服务端日志位置确认",
	}, &createdSess); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}

	// Simulate local connection in flight when archive RPC starts.
	a.server.Connected = false
	a.server.Client = nil
	a.server.Connecting = true
	a.gwMgr().BeginLocalConnectWait()

	rpcErrCh := make(chan error, 1)
	var archivedOut struct {
		Index agentproto.IndexSnapshot `json:"index"`
	}
	go func() {
		rCtx, rCancel := context.WithTimeout(ctx, 3*time.Second)
		defer rCancel()
		_, rErr := a.gwMgr().CallAgentRPC(rCtx, localServerID, "agent.session.archive", map[string]any{
			"session_id": createdSess.Session.ID,
		}, &archivedOut)
		rpcErrCh <- rErr
	}()

	time.Sleep(40 * time.Millisecond)
	a.gwMgr().FinishLocalConnectWait(cl)

	if rErr := <-rpcErrCh; rErr != nil {
		t.Fatalf("expected callCodexRPC(archive) to succeed after awaiting local connect, got: %v", rErr)
	}
	a.server.Client = cl
	a.server.Connected = true
	a.server.Connecting = false
	if len(archivedOut.Index.ArchivedSessions) != 1 || archivedOut.Index.ArchivedSessions[0].ID != createdSess.Session.ID {
		t.Fatalf("expected archived session %q in snapshot, got %+v", createdSess.Session.ID, archivedOut.Index.ArchivedSessions)
	}
}

func TestRemoteHostAgentIndexDeltaEvent(t *testing.T) {
	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	defer a.gwMgr().ShutdownRemoteHub()

	sid := "host:delta-remote"
	baseSnap := gateway.QualifyAgentIndex(sid, agentproto.IndexSnapshot{
		Revision: 5,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "RemoteProj", RootPath: "/srv/app"}},
		Sessions: []agentproto.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Initial", UpdatedAt: 100},
		},
	})
	a.gw.Nodes[sid] = &meshNodeState{ServerConnState: serverConnState{
		Record:     kongproto.HostRecord{ID: sid, Label: "Remote Delta"},
		Connected:  true,
		Gen:        3,
		AgentIndex: baseSnap,
	}}
	a.gwMgr().RebuildMergedAgentIndex()

	delta := agentproto.IndexDelta{
		BaseRevision: 5,
		Revision:     6,
		UpsertedSessions: []agentproto.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Updated Title", UpdatedAt: 200},
			{ID: "sess-2", ProjectID: "proj-1", Title: "New Child", UpdatedAt: 250, Lineage: agentproto.SessionLineage{ParentSessionID: "sess-1", Kind: agentproto.LineageKindSideChatFleeting}},
		},
	}
	raw, _ := json.Marshal(delta)
	a.gwMgr().HandleMeshNodeEvent(sid, kongrpc.SequencedEvent{Seq: 1, Type: "agent_index_delta", Data: raw})

	a.gw.Mu.RLock()
	gotIdx := a.gw.Nodes[sid].AgentIndex
	a.gw.Mu.RUnlock()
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

func TestRemoteMutationOmittedIndexPreservesPeerSessions(t *testing.T) {
	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: t.TempDir()}
	defer a.gwMgr().ShutdownRemoteHub()

	const sid = "host:peer-dev"
	fg := newFakeGateway("host:local-ingress")
	fg.HandleNode(sid, "agent.session.settle", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return json.RawMessage("{}"), nil
	})
	a.setTestGateway(fg)
	a.gw.Nodes[sid] = &meshNodeState{ServerConnState: serverConnState{
		Record:    kongproto.HostRecord{ID: sid, Label: "Dev"},
		Connected: true,
		Gen:       1,
	}}

	snap := agentproto.IndexSnapshot{
		Revision: 10,
		Projects: []agentproto.Project{{ID: "proj-dev", Name: "Kong", RootPath: "/Users/dev/Kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-1", ProjectID: "proj-dev", Title: "Target", UpdatedAt: 200},
			{ID: "sess-2", ProjectID: "proj-dev", Title: "Sibling", UpdatedAt: 100},
		},
	}
	a.gwMgr().RecordServerAgentIndex(sid, snap)

	assertPeerIntact := func(stage string) {
		t.Helper()
		a.gw.Mu.RLock()
		got := a.gw.Nodes[sid].AgentIndex
		a.gw.Mu.RUnlock()
		if got.Revision != 10 || len(got.Projects) != 1 || len(got.Sessions) != 2 {
			t.Fatalf("%s: expected peer index preserved (rev=10, 1 proj, 2 sessions), got rev=%d proj=%d sess=%d",
				stage, got.Revision, len(got.Projects), len(got.Sessions))
		}
		if got.Projects[0].ID != qualifyServerEntityID(sid, "proj-dev") {
			t.Fatalf("%s: unexpected peer project %+v", stage, got.Projects[0])
		}
	}

	// Nil, empty, and stale mutation snapshots must never clear or roll back peer state.
	a.gwMgr().RecordMutationAgentIndex(sid, nil)
	assertPeerIntact("nil mutation index")
	a.gwMgr().RecordMutationAgentIndex(sid, &agentproto.IndexSnapshot{})
	assertPeerIntact("empty mutation index")
	a.gwMgr().RecordMutationAgentIndex(sid, &agentproto.IndexSnapshot{
		Revision: 5,
		Projects: []agentproto.Project{{ID: "proj-stale", Name: "Stale", RootPath: "/tmp/stale"}},
	})
	assertPeerIntact("stale mutation index")

	// Simulating server stripRedundantIndexForDeltaConn returning "{}" on agent.session.settle:
	// sibling sessions on the peer must remain intact in the merged sidebar index.
	qSess1 := qualifyServerEntityID(sid, "sess-1")
	qSess2 := qualifyServerEntityID(sid, "sess-2")
	a.chatCtrl().AgentSetSessionSettled(qSess1, true)
	if fg.CallCount("agent.session.settle") != 1 {
		t.Fatalf("expected 1 agent.session.settle RPC, got %d", fg.CallCount("agent.session.settle"))
	}
	assertPeerIntact("post-settle omitted index")
	if _, ok := a.chatCtrl().AgentFindSession(qSess2); !ok {
		t.Fatalf("expected sibling session %q to remain visible after remote settle omitted index", qSess2)
	}

	// Remote agent_index_delta replacing profiles must sync remoteDevices profile cache.
	_ = a.settingsCtrl().RemoteDeviceSettings(sid)
	profileDelta := agentproto.IndexDelta{
		BaseRevision:     10,
		Revision:         11,
		ProfilesReplaced: true,
		Profiles:         []agentproto.ExecutionProfile{{ID: "prof-fast", Driver: agentproto.EngineCodex, Model: "gpt-5.4"}},
	}
	rawDelta, _ := json.Marshal(profileDelta)
	a.gwMgr().HandleMeshNodeEvent(sid, kongrpc.SequencedEvent{Seq: 1, Type: "agent_index_delta", Data: rawDelta})
	if st := a.settingsCtrl().RemoteDevices[sid]; st == nil || !st.ExtCatalogState.ProfilesLoaded || len(st.Profiles) != 1 || st.Profiles[0].ID != "prof-fast" {
		t.Fatalf("expected remoteDevices[%q] profiles updated from agent_index_delta, got %+v", sid, st)
	}
}
