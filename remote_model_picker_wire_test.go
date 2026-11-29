//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type wireMockProviderDriver struct {
	name         string
	codexStatus  agentproto.DaemonStatus
	claudeStatus agentproto.ClaudeStatus
	agyStatus    agentproto.AntigravityStatus
}

func (d *wireMockProviderDriver) Name() string { return d.name }

func (d *wireMockProviderDriver) OpenSession(context.Context, agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	return nil, agentsvc.ErrUnsupportedCapability
}

func (d *wireMockProviderDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	switch agentproto.NormalizeEngine(d.name) {
	case agentproto.EngineCodex:
		return d.codexStatus.Models, nil
	case agentproto.EngineClaude:
		return d.claudeStatus.Models, nil
	case agentproto.EngineAntigravity:
		return d.agyStatus.Models, nil
	default:
		return nil, nil
	}
}

func (d *wireMockProviderDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}

func (d *wireMockProviderDriver) Close() error { return nil }

func (d *wireMockProviderDriver) Status(context.Context, agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	switch agentproto.NormalizeEngine(d.name) {
	case agentproto.EngineCodex:
		return agentproto.BuildCodexProviderStatusSnapshot(d.codexStatus), nil
	case agentproto.EngineClaude:
		return agentproto.BuildClaudeProviderStatusSnapshot("claude:default", d.claudeStatus), nil
	case agentproto.EngineAntigravity:
		return agentproto.BuildAntigravityProviderStatusSnapshot(d.agyStatus), nil
	default:
		return agentproto.ProviderStatusSnapshot{Driver: d.name}, nil
	}
}

func (d *wireMockProviderDriver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	return d.Status(ctx, opts)
}

func (d *wireMockProviderDriver) Configure(ctx context.Context, _ json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.Status(ctx, agentproto.ProviderStatusOptions{})
}

func (d *wireMockProviderDriver) BinaryStatus(context.Context) (agentproto.ProviderBinaryState, error) {
	switch agentproto.NormalizeEngine(d.name) {
	case agentproto.EngineCodex:
		return agentproto.ProviderBinaryState{
			Driver:    agentproto.EngineCodex,
			Installed: strings.TrimSpace(d.codexStatus.CodexPath) != "" || len(d.codexStatus.Models) > 0,
			Phase:     agentproto.BinaryPhaseIdle,
		}, nil
	case agentproto.EngineAntigravity:
		return agentproto.ProviderBinaryState{
			Driver:    agentproto.EngineAntigravity,
			Installed: d.agyStatus.Installed,
			Phase:     agentproto.BinaryPhaseIdle,
		}, nil
	default:
		return agentproto.ProviderBinaryState{Driver: d.name, Phase: agentproto.BinaryPhaseIdle}, nil
	}
}

func (d *wireMockProviderDriver) ConfigureBinary(ctx context.Context, _ agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) CheckBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) AutoCheckBinary(ctx context.Context, _ bool) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) StartBinaryInstall(ctx context.Context, _ agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) StartBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) CancelBinaryOp(ctx context.Context, _ string) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *wireMockProviderDriver) UninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

type wireRecordedRPCCall struct {
	NodeID string
	Method string
}

type wireRecordingGatewayClient struct {
	gateway.Client
	mu    sync.Mutex
	calls []wireRecordedRPCCall
}

func (r *wireRecordingGatewayClient) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	r.mu.Lock()
	r.calls = append(r.calls, wireRecordedRPCCall{NodeID: nodeID, Method: method})
	r.mu.Unlock()
	return r.Client.CallNode(ctx, nodeID, method, params, out)
}

func (r *wireRecordingGatewayClient) hasCall(nodeID, method string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if c.NodeID == nodeID && c.Method == method {
			return true
		}
	}
	return false
}

func startWireModelPickerTestServer(
	t *testing.T, hostname string, drivers map[string]agentsvc.ProviderDriver,
) (*kongd.Server, *kongrpc.Client, string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kng2srv-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	seedDeviceSettings(t, dir, kongproto.ServerSettings{
		LANEnabled:       false,
		P2PEnabled:       false,
		TailscaleEnabled: false,
		TailscaleMode:    "off",
		Serve:            false,
		Hostname:         hostname,
		ControlURL:       "https://controlplane.tailscale.com",
	})
	sockPath := filepath.Join(dir, "s.sock")
	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:       dir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
		DisableMCPHTTP: true,
	}, log.New(io.Discard, "", 0), kongd.WithServerDeps(kongd.ServerDeps{
		AgentDrivers: drivers,
	}))
	if err != nil {
		t.Fatalf("NewServer(%s): %v", hostname, err)
	}
	runCtx, cancelSrv := context.WithCancel(context.Background())
	doneSrv := make(chan error, 1)
	go func() { doneSrv <- srv.Run(runCtx) }()

	connectCtx, cancelConnect := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancelConnect()
	var cli *kongrpc.Client
	for range 80 {
		c, cErr := kongrpc.ConnectControl(connectCtx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: sockPath,
				Endpoint:   "unix://" + sockPath,
			},
		})
		if cErr == nil {
			cli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		cancelSrv()
		<-doneSrv
		t.Fatalf("timed out connecting to kongd(%s)", hostname)
	}
	t.Cleanup(func() {
		cli.Close(context.Background())
		srv.Shutdown()
		cancelSrv()
		<-doneSrv
	})

	var st kongproto.ServerStatus
	if _, err := cli.Call(connectCtx, "server.status", nil, &st); err != nil {
		t.Fatalf("server.status(%s): %v", hostname, err)
	}
	var tcpEP string
	for _, ln := range st.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			tcpEP = ln.Endpoint
			break
		}
	}
	if tcpEP == "" {
		for _, ln := range st.Listeners {
			if ln.Transport == "tcp" && len(ln.Addresses) > 0 {
				tcpEP = "tcp://" + ln.Addresses[0]
				break
			}
		}
	}
	if tcpEP == "" {
		t.Fatalf("kongd(%s) missing TCP listener: %+v", hostname, st.Listeners)
	}
	return srv, cli, dir, tcpEP
}

func makeWireLocalAndMagicDrivers() (map[string]agentsvc.ProviderDriver, map[string]agentsvc.ProviderDriver) {
	localDrivers := map[string]agentsvc.ProviderDriver{
		agentproto.DriverCodex: &wireMockProviderDriver{
			name: agentproto.DriverCodex,
			codexStatus: agentproto.DaemonStatus{
				Running:   true,
				CodexPath: "/srv/local/bin/codex",
				Account:   agentproto.AccountStatus{SignedIn: true},
				Models: []agentproto.ModelOption{
					{
						ID:                     "local-gpt",
						Model:                  "local-gpt",
						DisplayName:            "Local GPT",
						IsDefault:              true,
						DefaultReasoningEffort: "medium",
						SupportedEfforts:       []string{"low", "medium", "high"},
					},
				},
			},
		},
		agentproto.DriverClaude: &wireMockProviderDriver{
			name: agentproto.DriverClaude,
			claudeStatus: agentproto.ClaudeStatus{
				Installed:  true,
				BinaryPath: "/srv/local/bin/claude",
				Version:    "2.1.329",
				AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
				Account:    agentproto.AccountStatus{SignedIn: true},
				Probed:     true,
				Models: []agentproto.ModelOption{
					{ID: "local-claude", Model: "local-claude", DisplayName: "Local Claude", IsDefault: true},
				},
			},
		},
		agentsvc.DriverAntigravity: &wireMockProviderDriver{
			name: agentsvc.DriverAntigravity,
			agyStatus: agentproto.AntigravityStatus{
				Installed:  true,
				Running:    true,
				BinaryPath: "/srv/local/bin/agy",
				Account:    agentproto.AccountStatus{SignedIn: true, AccountLabel: "mac@example.com"},
				Models: []agentproto.ModelOption{
					{ID: "gemini-4-carbon", Model: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", IsDefault: true},
				},
			},
		},
	}

	magicDrivers := map[string]agentsvc.ProviderDriver{
		agentproto.DriverCodex: &wireMockProviderDriver{
			name: agentproto.DriverCodex,
			codexStatus: agentproto.DaemonStatus{
				Running:   true,
				CodexPath: "/srv/magic/bin/codex",
				Account:   agentproto.AccountStatus{SignedIn: true},
				Models: []agentproto.ModelOption{
					{
						ID:                     "magic-gpt",
						Model:                  "magic-gpt",
						DisplayName:            "Magic GPT",
						IsDefault:              true,
						DefaultReasoningEffort: "high",
						SupportedEfforts:       []string{"low", "high"},
					},
					{
						ID:          "magic-gpt-mini",
						Model:       "magic-gpt-mini",
						DisplayName: "Magic GPT Mini",
					},
				},
			},
		},
		agentproto.DriverClaude: &wireMockProviderDriver{
			name: agentproto.DriverClaude,
			claudeStatus: agentproto.ClaudeStatus{
				Installed:  true,
				BinaryPath: "/srv/magic/bin/claude",
				Version:    "2.1.329",
				AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
				Account:    agentproto.AccountStatus{SignedIn: true},
				Probed:     true,
				Models: []agentproto.ModelOption{
					{ID: "magic-deepseek", Model: "magic-deepseek", DisplayName: "Magic DeepSeek", IsDefault: true},
				},
			},
		},
		agentsvc.DriverAntigravity: &wireMockProviderDriver{
			name:      agentsvc.DriverAntigravity,
			agyStatus: agentproto.AntigravityStatus{Installed: false},
		},
	}
	return localDrivers, magicDrivers
}

func openWireModelPickerSplit(t *testing.T, tt *testpreview.Tester, a *app) {
	t.Helper()
	tt.Frame()
	var trigger ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.Contains(info.Name, a.msg().AgentModelDefault()) ||
			strings.Contains(info.Name, "Magic GPT") ||
			strings.Contains(info.Name, "Local GPT")) {
			trigger = info
			break
		}
	}
	if trigger.Role != ui.RoleButton {
		t.Fatalf("missing composer model trigger button, texts=%v", tt.Texts())
	}
	tt.ClickAt(trigger.Bounds.X+trigger.Bounds.W/2, trigger.Bounds.Y+trigger.Bounds.H/2)
	tt.Frame()
	var drill ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.Contains(info.Name, a.msg().AgentModelDefault()) ||
			strings.Contains(info.Name, "Magic GPT") ||
			strings.Contains(info.Name, "Local GPT")) {
			if info.Bounds.Y != trigger.Bounds.Y || info.Bounds.X != trigger.Bounds.X {
				drill = info
				break
			}
		}
	}
	if drill.Role != ui.RoleButton {
		t.Fatalf("missing model drill-down button inside effort popover, texts=%v", tt.Texts())
	}
	tt.ClickAt(drill.Bounds.X+drill.Bounds.W/2, drill.Bounds.Y+drill.Bounds.H/2)
	tt.Frame()
}

func TestRealTwoServerRemoteModelPickerAndFavoritesIsolation(t *testing.T) {
	for _, k := range []string{
		"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_MODEL_CATALOG",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	localDrivers, magicDrivers := makeWireLocalAndMagicDrivers()
	srvLocal, cliLocal, dirLocal, _ := startWireModelPickerTestServer(t, "local-mac", localDrivers)
	srvMagic, cliMagic, _, tcpMagic := startWireModelPickerTestServer(t, "build-pc", magicDrivers)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Seed strictly separate per-node favorites on Local and on build-pc.
	localFavs := []string{
		"antigravity:gemini-4-carbon",
		"codex:local-gpt",
		"codex:__default__",
		"claude:local-claude",
		"orchestration:orchestrator",
	}
	magicInitFavs := []string{
		"claude:magic-deepseek",
	}
	localNC := srvLocal.RedactedNodeConfig()
	localNC.OnboardingCompleted = true
	localNC.Integrations.FavoriteModels = slices.Clone(localFavs)
	if _, err := cliLocal.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: localNC}, nil); err != nil {
		t.Fatalf("local config.node.set: %v", err)
	}
	magicNC := srvMagic.RedactedNodeConfig()
	magicNC.OnboardingCompleted = true
	magicNC.Integrations.FavoriteModels = slices.Clone(magicInitFavs)
	if _, err := cliMagic.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: magicNC}, nil); err != nil {
		t.Fatalf("magic config.node.set: %v", err)
	}

	localRepo := filepath.Join(t.TempDir(), "LocalApp")
	magicRepo := filepath.Join(t.TempDir(), "DeepFace")
	if err := os.MkdirAll(localRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(magicRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	var addedLocal, addedMagic struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cliLocal.Call(ctx, "agent.project.add", map[string]any{"root_path": localRepo}, &addedLocal); err != nil {
		t.Fatalf("local agent.project.add: %v", err)
	}
	if _, err := cliMagic.Call(ctx, "agent.project.add", map[string]any{"root_path": magicRepo}, &addedMagic); err != nil {
		t.Fatalf("magic agent.project.add: %v", err)
	}

	// Connect srvLocal -> srvMagic via real PeerHub.
	const magicNodeID = "host:build-pc"
	tokMagic, _, err := cliMagic.MintPairedClient(ctx, "Local Mac")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	if _, err := cliLocal.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        magicNodeID,
			Label:     "build-pc",
			Endpoints: []string{tcpMagic},
			Token:     tokMagic,
		},
	}); err != nil {
		t.Fatalf("hosts.put build-pc: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	magicOnline := false
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cliLocal.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == magicNodeID && n.Online && len(n.AgentIndex.Projects) > 0 {
					magicOnline = true
					break
				}
			}
		}
		if magicOnline {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !magicOnline {
		var finalList kongrpc.MeshNodesListOutput
		_, _ = cliLocal.Call(ctx, "mesh.nodes.list", nil, &finalList)
		raw, _ := json.Marshal(finalList)
		t.Fatalf("build-pc did not come online with DeepFace project in srvLocal PeerHub; nodes=%s", string(raw))
	}

	// Verify MeshProfile sync does NOT cross-contaminate NodeConfig.Integrations.FavoriteModels.
	mp := srvLocal.MeshProfileSnapshot()
	mp.Interface.FontSize = 15
	if _, err := cliLocal.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	if got := srvMagic.RedactedNodeConfig().Integrations.FavoriteModels; !slices.Equal(got, magicInitFavs) {
		t.Fatalf("MeshProfile sync overwrote/leaked build-pc favorites: got %v, want %v", got, magicInitFavs)
	}

	// Attach UI app to srvLocal via real Control WebSocket wrapped in wireRecordingGatewayClient.
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.motion = int(kit.MotionOff)
	a.server.Gen = 1
	uiSock := filepath.Join(dirLocal, "s.sock")
	uiCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirLocal,
			SocketPath: uiSock,
			Endpoint:   "unix://" + uiSock,
		},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			a.gwMgr().HandleGatewaySequencedEvent(1, ev)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl UI client: %v", err)
	}
	t.Cleanup(func() { uiCli.Close(context.Background()) })

	gwRec := &wireRecordingGatewayClient{Client: gateway.WrapKongdClient(uiCli)}
	boot, err := gwRec.Bootstrap(ctx)
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	a.prefs.Interface.Language = "en"
	a.gwMgr().ApplyConnectedGateway(gwRec, boot, localServerID, "Local", "local", 0)
	a.prefs.Interface.Language = "en"

	// Wait for local catalogs before switching so local Favorites are populated too.
	waitLocalDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitLocalDeadline) {
		cxSt, cxOK := a.chatCtrl().CodexStatusForServer(localServerID)
		clSt, clOK := a.settingsCtrl().ClaudeStatusForServer(localServerID)
		agySt, agyOK := a.chatCtrl().AntigravityStatusForServer(localServerID)
		if cxOK && clOK && agyOK && len(cxSt.Models) > 0 && clSt.Probed && agySt.Installed &&
			!a.chatCtrl().CodexLoadingForServer(localServerID) && !a.settingsCtrl().ClaudeLoadingForServer(localServerID) && !a.chatCtrl().AntigravityLoadingForServer(localServerID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Select "build-pc · DeepFace" on the active workspace pane.
	remoteProjID := qualifyServerEntityID(magicNodeID, addedMagic.Project.ID)
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, remoteProjID)

	// Wait until remote RPCs (provider.status, provider.refresh, provider.binary.list, config.node.get) finish cleanly.
	waitRemoteDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitRemoteDeadline) {
		cxSt, cxOK := a.chatCtrl().CodexStatusForServer(magicNodeID)
		clSt, clOK := a.settingsCtrl().ClaudeStatusForServer(magicNodeID)
		_, agyOK := a.chatCtrl().AntigravityStatusForServer(magicNodeID)
		a.gwMgr().EnsureExtCLIMaps()
		extDone := a.chatCtrl().State.BinExtB.ExtBinariesServerLoaded[magicNodeID] && !a.chatCtrl().State.BinExtB.ExtBinariesServerLoading[magicNodeID]
		_, ncOK := a.gwMgr().NodeConfigFor(magicNodeID)
		if cxOK && clOK && agyOK && len(cxSt.Models) == 2 && clSt.Probed && extDone && ncOK &&
			!a.chatCtrl().CodexLoadingForServer(magicNodeID) && !a.settingsCtrl().ClaudeLoadingForServer(magicNodeID) && !a.chatCtrl().AntigravityLoadingForServer(magicNodeID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	for _, wantMethod := range []string{"provider.status", "provider.binary.list"} {
		if !gwRec.hasCall(magicNodeID, wantMethod) {
			t.Fatalf("expected wire RPC %s targeting node %s; recorded calls=%+v", wantMethod, magicNodeID, gwRec.calls)
		}
	}

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	openWireModelPickerSplit(t, tt, a)

	// A. Verify left rail on build-pc: Codex & Claude Code ONLY (NO Antigravity).
	if !tt.HasText(a.msg().ComposerEngineCodex()) || !tt.HasText(a.msg().ComposerEngineClaude()) {
		t.Fatalf("expected Codex and Claude Code in build-pc rail, texts=%v", tt.Texts())
	}
	if tt.HasText(a.msg().ComposerEngineAntigravity()) {
		t.Fatalf("uninstalled Antigravity leaked into build-pc picker rail, texts=%v", tt.Texts())
	}

	// B. Click Codex rail tab and verify Codex selectable list on build-pc shows magic models ONLY.
	codexTabB, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerEngineCodex())
	if !ok {
		t.Fatalf("missing Codex rail button on build-pc, texts=%v", tt.Texts())
	}
	tt.ClickAt(codexTabB.Bounds.X+codexTabB.Bounds.W/2, codexTabB.Bounds.Y+codexTabB.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Magic GPT") || !tt.HasText("Magic GPT Mini") {
		t.Fatalf("expected build-pc Codex models in picker, texts=%v", tt.Texts())
	}
	if tt.HasText("Local GPT") || tt.HasText("Gemini 4 Carbon") || tt.HasText("Local Claude") {
		t.Fatalf("local Mac model leaked into build-pc Codex list, texts=%v", tt.Texts())
	}

	// C. Switch to Claude Code on build-pc -> shows magic-deepseek ONLY (no local, no hardcoded built-ins).
	claudeTab, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerEngineClaude())
	if !ok {
		t.Fatalf("missing Claude Code rail button on build-pc, texts=%v", tt.Texts())
	}
	tt.ClickAt(claudeTab.Bounds.X+claudeTab.Bounds.W/2, claudeTab.Bounds.Y+claudeTab.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Magic DeepSeek") {
		t.Fatalf("expected Magic DeepSeek under build-pc Claude Code, texts=%v", tt.Texts())
	}
	if tt.HasText("Local Claude") || tt.HasText("Claude Haiku 4.5") {
		t.Fatalf("non-remote Claude model leaked into build-pc Claude list, texts=%v", tt.Texts())
	}

	// D. Switch to Favorites on build-pc -> shows strictly build-pc's NodeConfig favorites (Magic DeepSeek only!).
	favTab, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelFavorites())
	if !ok {
		t.Fatalf("missing Favorites rail button, texts=%v", tt.Texts())
	}
	tt.ClickAt(favTab.Bounds.X+favTab.Bounds.W/2, favTab.Bounds.Y+favTab.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Magic DeepSeek") {
		t.Fatalf("expected build-pc favorite Magic DeepSeek, texts=%v", tt.Texts())
	}
	if opt, ok := tt.AccessByRole(ui.RoleOption, a.msg().AgentModelDefault()); ok {
		t.Fatalf("local default-model favorite leaked into build-pc Favorites: %+v", opt)
	}
	for _, forbidden := range []string{"Local GPT", "Local Claude", "Gemini 4 Carbon", a.msg().SchedOrcCapsuleLabel()} {
		if tt.HasText(forbidden) {
			t.Fatalf("local favorite %q leaked into build-pc Favorites list, texts=%v", forbidden, tt.Texts())
		}
	}

	// E. Click star on Magic GPT in build-pc Codex list -> persists over PeerHub to srvMagic.NodeConfig ONLY!
	codexTab, ok := tt.AccessByRole(ui.RoleButton, a.msg().ComposerEngineCodex())
	if !ok {
		t.Fatalf("missing Codex rail button, texts=%v", tt.Texts())
	}
	tt.ClickAt(codexTab.Bounds.X+codexTab.Bounds.W/2, codexTab.Bounds.Y+codexTab.Bounds.H/2)
	tt.Frame()
	magicOpt, ok := tt.AccessByRole(ui.RoleOption, "Magic GPT")
	if !ok {
		t.Fatalf("missing Magic GPT option, texts=%v", tt.Texts())
	}
	starBtn, ok := starButtonAtY(tt.AccessAll(), a.msg().AgentModelFavoriteAdd(), magicOpt.Bounds.Y+magicOpt.Bounds.H/2)
	if !ok {
		t.Fatalf("missing favorite star button for Magic GPT at %v", magicOpt.Bounds)
	}
	tt.ClickAt(starBtn.Bounds.X+starBtn.Bounds.W/2, starBtn.Bounds.Y+starBtn.Bounds.H/2)
	tt.Frame()

	pushDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(pushDeadline) {
		if slices.Contains(srvMagic.RedactedNodeConfig().Integrations.FavoriteModels, "codex:magic-gpt") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !gwRec.hasCall(magicNodeID, "config.node.set") {
		t.Fatalf("expected starring on build-pc to send config.node.set to %s; calls=%+v", magicNodeID, gwRec.calls)
	}
	wantMagicFavs := []string{"claude:magic-deepseek", "codex:magic-gpt"}
	if got := srvMagic.RedactedNodeConfig().Integrations.FavoriteModels; !slices.Equal(got, wantMagicFavs) {
		t.Fatalf("build-pc persisted favorites = %v, want %v", got, wantMagicFavs)
	}
	if got := srvLocal.RedactedNodeConfig().Integrations.FavoriteModels; !slices.Equal(got, localFavs) {
		t.Fatalf("starring on build-pc mutated local Mac favorites: got %v, want %v", got, localFavs)
	}

	// Switch to Favorites tab on build-pc -> now displays BOTH build-pc favorites.
	tt.ClickAt(favTab.Bounds.X+favTab.Bounds.W/2, favTab.Bounds.Y+favTab.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Magic DeepSeek") || !tt.HasText("Magic GPT") {
		t.Fatalf("expected updated build-pc Favorites in UI, texts=%v", tt.Texts())
	}

	// F. Switch project back to LocalApp -> sees Antigravity + strictly local favorites (zero build-pc leakage).
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelPickerOpen = false
	pv.PickerUI.ModelListOpen = false
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, addedLocal.Project.ID)
	openWireModelPickerSplit(t, tt, a)
	if !tt.HasText(a.msg().ComposerEngineAntigravity()) {
		t.Fatalf("expected Antigravity visible when switched back to LocalApp, texts=%v", tt.Texts())
	}
	favTabLocal, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelFavorites())
	if !ok {
		t.Fatalf("missing Favorites tab on LocalApp, texts=%v", tt.Texts())
	}
	tt.ClickAt(favTabLocal.Bounds.X+favTabLocal.Bounds.W/2, favTabLocal.Bounds.Y+favTabLocal.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Local GPT") || !tt.HasText("Gemini 4 Carbon") {
		t.Fatalf("expected local favorites on LocalApp, texts=%v", tt.Texts())
	}
	if tt.HasText("Magic GPT") || tt.HasText("Magic DeepSeek") {
		t.Fatalf("build-pc favorite leaked into LocalApp Favorites, texts=%v", tt.Texts())
	}
}
