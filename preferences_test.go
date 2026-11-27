package main

import (
	"fmt"
	"strings"
)

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
)

func TestPreferencesPersistAcrossApplicationInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)
	gw := newFakeGateway("host:prefs-roundtrip")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	a.material = 0
	a.density = 1
	a.motion = 2
	a.prefs.Interface.Layout = 2
	a.prefs.Interface.Scheme = 2
	a.prefs.Notifications.Position = 0
	a.prefs.Themes.LightID = "lilac-study"
	a.preferencesChanged()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json to disk, stat err=%v", err)
	}
	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	if b.material != 0 || b.density != 1 || b.motion != 2 || b.prefs.Interface.Layout != 2 || b.prefs.Interface.Scheme != 2 || b.prefs.Notifications.Position != 0 {
		t.Fatal("persisted MeshProfile settings were not restored")
	}
}
func TestInvalidPreferencesAreReportedWithoutOverwriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)
	bad := []byte(`{"version":1,"interface":`)
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPreferences(path); err == nil {
		t.Fatal("corrupt settings silently accepted by readPreferences")
	}
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatalf("stateless loadPreferences should not fail on unused legacy file: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(bad) {
		t.Fatal("corrupt document overwritten")
	}
}
func TestInterfaceChoicesHaveVisibleEffects(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	dark := false
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.view(c); dark = c.Theme().Dark }, 1100, 760)
	a.prefs.Interface.Layout = 0
	tt.Frame()
	if _, ok := tt.Find("Settings…"); !ok {
		t.Fatal("top toolbar missing")
	}
	a.prefs.Interface.Layout = 2
	tt.Frame()
	if searchIn, ok := tt.Find("Search Sessions"); !ok || searchIn.X < 600 {
		t.Fatalf("right sidebar Search input not placed at right: ok=%v bounds=%+v", ok, searchIn)
	}
	var sidebarNewBtn ui.AccessInfo
	foundSidebarNew := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().SidebarNewChat() && info.Bounds.X > 800 {
			sidebarNewBtn = info
			foundSidebarNew = true
			break
		}
	}
	if !foundSidebarNew || sidebarNewBtn.Bounds.X <= 800 {
		t.Fatalf("right sidebar New chat button not placed at right: found=%v bounds=%+v", foundSidebarNew, sidebarNewBtn.Bounds)
	}
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	if !dark {
		t.Fatal("dark appearance not applied")
	}
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.HighlightActive = true
	tt.Frame()

}

func TestTerminalPreferencesPreserveWindowsShellModesAndRemotePathHelpers(t *testing.T) {
	for _, mode := range []string{"system", "zsh", "bash", "powershell", "cmd", "custom"} {
		tp := defaultTerminalPreferences()
		tp.ShellMode = mode
		tp.normalize()
		if tp.ShellMode != mode {
			t.Fatalf("ShellMode %q reset to %q", mode, tp.ShellMode)
		}
	}
	if rel, ok := remoteRelativeSlashPath("/Users/dev/Kong", "/Users/dev/Kong/internal/kongd/git_ops.go"); !ok || rel != "internal/kongd/git_ops.go" {
		t.Fatalf("posix remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if rel, ok := remoteRelativeSlashPath(`F:\AI\Apps\ComfyUI-aki`, `f:\AI\Apps\ComfyUI-aki\web\app.ts`); !ok || rel != "web/app.ts" {
		t.Fatalf("windows remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if got := joinRemotePath(`C:\Users\dev`, "work"); got != `C:\Users\dev\work` {
		t.Fatalf("joinRemotePath windows = %q", got)
	}
	if got := joinRemotePath("/Users/dev", "Kong"); got != "/Users/dev/Kong" {
		t.Fatalf("joinRemotePath posix = %q", got)
	}
	if got := remotePathBase(`C:\Users\dev\Kong\`); got != "Kong" {
		t.Fatalf("remotePathBase windows = %q", got)
	}
}

func TestBootstrapWithCustomIrohRelaysPreservesFavoriteModelsAndComposerSelections(t *testing.T) {
	relays := []kongd.CustomIrohRelay{
		{ID: "r-sz", Name: "Relay SZ", URL: "https://203.0.113.10:7842/", Enabled: true},
	}
	gw := newFakeGateway("host:restart-preserve")
	savedMP := kongd.DefaultMeshProfile()
	savedMP.Revision = 42
	savedMP.Composer = kongd.MeshComposerPrefs{
		LastProjectID: "proj-kong",
		Projects: map[string]kongd.MeshComposerProjectSelection{
			"proj-kong": {
				Engine: "antigravity",
				Model:  "gemini-4-neon",
				Effort: "high",
			},
		},
	}
	savedMP.Network = kongd.MeshNetworkConfig{
		IrohRelays:              relays,
		IrohRelaysUpdatedAtUnix: 1795594006,
	}
	savedNC := kongd.DefaultNodeConfig(kongd.ServerSettings{
		IrohRelays:   relays,
		IrohRelayURL: "https://203.0.113.10:7842/",
	})
	savedNC.Revision = 7
	savedNC.Integrations.FavoriteModels = []string{
		"antigravity:gemini-4-neon",
		"codex:gpt-6.1-sol",
	}
	gw.bootstrap.MeshProfile = &savedMP
	gw.bootstrap.NodeConfig = &savedNC
	gw.bootstrap.ServerStatus.Settings.IrohRelays = relays
	gw.bootstrap.ServerStatus.Settings.IrohRelayURL = "https://203.0.113.10:7842/"

	meshSetCalls := 0
	nodeSetCalls := 0
	gw.Handle("config.mesh.set", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		meshSetCalls++
		var in kongd.MeshProfileSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		next := in.Profile
		kongd.NormalizeMeshProfile(&next)
		next.Revision = gw.bootstrap.MeshProfile.Revision + 1
		cp := next
		gw.bootstrap.MeshProfile = &cp
		return next, nil
	})
	gw.Handle("config.node.set", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		nodeSetCalls++
		var in kongd.NodeConfigSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		next := in.Config
		kongd.NormalizeNodeConfig(&next)
		next.Revision = gw.bootstrap.NodeConfig.Revision + 1
		cp := next
		gw.bootstrap.NodeConfig = &cp
		return next, nil
	})

	// 1. Simulate a fresh restart connecting to a gateway that has custom Iroh relays.
	restarted := newApp()
	if err := restarted.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	boot, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	restarted.applyConnectedGateway(gw, boot, localServerID, "Local", "local", 0)

	if meshSetCalls != 0 || nodeSetCalls != 0 {
		t.Fatalf("expected 0 config set calls during restart bootstrap, got mesh=%d node=%d (gw profile=%+v)", meshSetCalls, nodeSetCalls, gw.bootstrap.MeshProfile)
	}
	if !slices.Equal(restarted.favoriteModelsForServer(localServerID), savedNC.Integrations.FavoriteModels) {
		t.Fatalf("favorites lost after restart: got %v, want %v", restarted.favoriteModelsForServer(localServerID), savedNC.Integrations.FavoriteModels)
	}
	if got := restarted.rememberedNewSessionProjectID(); got != "proj-kong" {
		t.Fatalf("last project lost after restart: got %q, want proj-kong", got)
	}
	sel, ok := restarted.composerSelectionForProject("proj-kong")
	if !ok || sel.Engine != "antigravity" || sel.Model != "gemini-4-neon" || sel.Effort != "high" {
		t.Fatalf("composer selection lost after restart: ok=%v sel=%+v", ok, sel)
	}

	// 2. Subsequent user edits persist and survive a second restart.
	restarted.toggleFavoriteEngineModel("claude", "claude-opus-4-6")
	restarted.setComposerSelectionForProject("proj-kong", "claude", "claude-opus-4-6", "medium")
	if meshSetCalls < 1 || nodeSetCalls < 1 {
		t.Fatalf("expected user edits to persist via config.mesh.set & config.node.set, mesh=%d node=%d", meshSetCalls, nodeSetCalls)
	}

	secondRestart := newApp()
	if err := secondRestart.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	boot2, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	beforeMesh := meshSetCalls
	beforeNode := nodeSetCalls
	secondRestart.applyConnectedGateway(gw, boot2, localServerID, "Local", "local", 0)
	if meshSetCalls != beforeMesh || nodeSetCalls != beforeNode {
		t.Fatalf("expected no config set on second restart, got +mesh=%d +node=%d", meshSetCalls-beforeMesh, nodeSetCalls-beforeNode)
	}
	if !secondRestart.isFavoriteEngineModel("claude", "claude-opus-4-6") || !secondRestart.isFavoriteEngineModel("antigravity", "gemini-4-neon") {
		t.Fatalf("favorites did not survive second restart: %v", secondRestart.favoriteModelsForServer(localServerID))
	}
	sel2, ok := secondRestart.composerSelectionForProject("proj-kong")
	if !ok || sel2.Engine != "claude" || sel2.Model != "claude-opus-4-6" || sel2.Effort != "medium" {
		t.Fatalf("updated composer selection did not survive second restart: ok=%v sel=%+v", ok, sel2)
	}
}

func TestMeshProfileNotOverwrittenBeforeBootstrapLoads(t *testing.T) {
	relays := []kongd.CustomIrohRelay{
		{ID: "r-gz", Name: "Relay GZ", URL: "https://198.51.100.20:7842/", Enabled: true},
	}
	gw := newFakeGateway("host:pre-bootstrap-guard")
	savedMP := kongd.DefaultMeshProfile()
	savedMP.Revision = 10
	savedMP.Composer.LastProjectID = "proj-alpha"
	savedMP.Composer.Projects = map[string]kongd.MeshComposerProjectSelection{
		"proj-alpha": {Engine: "antigravity", Model: "gemini-4-neon", Effort: "high"},
	}
	savedNC := kongd.DefaultNodeConfig(kongd.ServerSettings{})
	savedNC.Revision = 4
	savedNC.Integrations.FavoriteModels = []string{"antigravity:gemini-4-neon"}
	gw.bootstrap.MeshProfile = &savedMP
	gw.bootstrap.NodeConfig = &savedNC

	meshSetCalls := 0
	nodeSetCalls := 0
	gw.Handle("config.mesh.set", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		meshSetCalls++
		return savedMP, nil
	})
	gw.Handle("config.node.set", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		nodeSetCalls++
		return savedNC, nil
	})

	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	// Gateway attached, but applyBootstrapV2 has NOT run yet (e.g. cold connect or Lite bootstrap).
	a.setActiveGateway(gw, localServerID, "Local", "local", 0)
	a.server.connected = true
	a.acceptServerStatus(kongd.ServerStatus{
		Settings: kongd.ServerSettings{
			IrohRelays:   relays,
			IrohRelayURL: "https://198.51.100.20:7842/",
		},
	})
	a.preferencesChanged()

	if meshSetCalls != 0 || nodeSetCalls != 0 {
		t.Fatalf("expected 0 config set calls before bootstrap loads, got mesh=%d node=%d", meshSetCalls, nodeSetCalls)
	}
	if !slices.Equal(gw.bootstrap.NodeConfig.Integrations.FavoriteModels, []string{"antigravity:gemini-4-neon"}) {
		t.Fatalf("server NodeConfig favorites were clobbered: %v", gw.bootstrap.NodeConfig.Integrations.FavoriteModels)
	}
}

func TestRemoteDeviceModelCatalogsRecoverFromFailureAndRestoreCrossDeviceSelections(t *testing.T) {
	const remoteNodeID = "host:peer-d3a49483b041a1963293253f83f9bd99"
	const remoteRawProjID = "proj-9298adb281fc9a12"
	remoteProjID := qualifyServerEntityID(remoteNodeID, remoteRawProjID)

	gw := newFakeGateway("hostid:d578e8aac6faba342630ced4719f92d8")
	savedMP := kongd.DefaultMeshProfile()
	savedMP.Revision = 5
	savedMP.Composer = kongd.MeshComposerPrefs{
		Projects: map[string]kongd.MeshComposerProjectSelection{
			remoteRawProjID: {
				Engine:             "claude",
				Model:              "codemaker/deepseek-flash[1m]",
				Effort:             "max",
				ProviderInstanceID: "claude:default",
			},
			"@host:peer-d578e8aac6faba342630ced4719f92d8/proj-local-mac": {
				Engine: "antigravity",
				Model:  "gemini-4-carbon",
			},
		},
	}
	localNC := kongd.DefaultNodeConfig(kongd.ServerSettings{})
	localNC.Integrations.FavoriteModels = []string{"codex:local-only-mac"}
	remoteNC := kongd.DefaultNodeConfig(kongd.ServerSettings{})
	remoteNC.Integrations.FavoriteModels = []string{
		"antigravity:gemini-4-neon",
		"claude:codemaker/deepseek-flash[1m]",
	}
	gw.bootstrap.MeshProfile = &savedMP
	gw.bootstrap.NodeConfig = &localNC
	gw.bootstrap.ServerStatus.HostID = "hostid:d578e8aac6faba342630ced4719f92d8"
	gw.bootstrap.MeshNodes = []kongd.MeshNodeSummary{
		{
			ID:         remoteNodeID,
			HostID:     "hostid:d3a49483b041a1963293253f83f9bd99",
			Label:      "kong-lab-pc-01",
			Online:     true,
			NodeConfig: &remoteNC,
			AgentIndex: agentsvc.IndexSnapshot{
				Projects: []agentsvc.Project{
					{ID: remoteRawProjID, Name: "RemoteRepo", RootPath: "/srv/remote"},
				},
			},
		},
	}

	var agyRefreshAttempts atomic.Int32
	var extListAttempts atomic.Int32

	gw.Handle("provider.status", func(_ context.Context, nodeID string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		switch agentsvc.NormalizeEngine(in.Driver) {
		case agentsvc.EngineCodex:
			if nodeID != remoteNodeID {
				return agentsvc.BuildCodexProviderStatusSnapshot(agentsvc.DaemonStatus{Running: true, CodexPath: "/usr/local/bin/codex"}), nil
			}
			return agentsvc.BuildCodexProviderStatusSnapshot(agentsvc.DaemonStatus{
				Running:   true,
				CodexPath: "/usr/bin/codex",
				Models: []agentsvc.ModelOption{
					{Model: "gpt-remote-only", DisplayName: "GPT Remote Only", SupportedEfforts: []string{"low", "high"}},
				},
			}), nil
		case agentsvc.EngineAntigravity:
			if nodeID != remoteNodeID {
				return agentsvc.BuildAntigravityProviderStatusSnapshot(agentsvc.AntigravityStatus{}), nil
			}
			// Cold-start remote server: installed & signed in, empty cached models.
			return agentsvc.BuildAntigravityProviderStatusSnapshot(agentsvc.AntigravityStatus{
				Installed: true,
				Account:   agentsvc.AccountStatus{SignedIn: true},
			}), nil
		case agentsvc.EngineClaude:
			if nodeID != remoteNodeID {
				return agentsvc.BuildClaudeProviderStatusSnapshot("", agentsvc.ClaudeStatus{}), nil
			}
			return agentsvc.BuildClaudeProviderStatusSnapshot("", agentsvc.ClaudeStatus{
				Installed: true,
				Probed:    false,
			}), nil
		default:
			return agentsvc.ProviderStatusSnapshot{Driver: in.Driver}, nil
		}
	})
	gw.Handle("provider.refresh", func(_ context.Context, nodeID string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		switch agentsvc.NormalizeEngine(in.Driver) {
		case agentsvc.EngineAntigravity:
			if nodeID != remoteNodeID {
				return agentsvc.BuildAntigravityProviderStatusSnapshot(agentsvc.AntigravityStatus{}), nil
			}
			if agyRefreshAttempts.Add(1) == 1 {
				return nil, errors.New("transient p2p timeout")
			}
			return agentsvc.BuildAntigravityProviderStatusSnapshot(agentsvc.AntigravityStatus{
				Installed: true,
				Account:   agentsvc.AccountStatus{SignedIn: true},
				Models: []agentsvc.ModelOption{
					{Model: "gemini-4-neon", DisplayName: "Gemini 4 Neon", IsDefault: true},
				},
			}), nil
		case agentsvc.EngineClaude:
			if nodeID != remoteNodeID {
				return agentsvc.BuildClaudeProviderStatusSnapshot("", agentsvc.ClaudeStatus{}), nil
			}
			return agentsvc.BuildClaudeProviderStatusSnapshot("", agentsvc.ClaudeStatus{
				Installed: true,
				Probed:    true,
				Models: []agentsvc.ModelOption{
					{Model: "codemaker/deepseek-flash[1m]", DisplayName: "DeepSeek Flash 1M"},
				},
			}), nil
		default:
			return agentsvc.ProviderStatusSnapshot{Driver: in.Driver}, nil
		}
	})
	gw.Handle("provider.binary.list", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		if nodeID != remoteNodeID {
			return map[string]agentsvc.CodexBinaryState{}, nil
		}
		if extListAttempts.Add(1) == 1 {
			return nil, errors.New("transient p2p timeout")
		}
		return map[string]agentsvc.CodexBinaryState{
			agentsvc.EngineCursor: {Driver: agentsvc.EngineCursor, Installed: true},
		}, nil
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	boot, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a.applyConnectedGateway(gw, boot, localServerID, "Local", "local", 0)

	// 1. Cross-device composer selection lookup restores remote project's selection saved locally on the peer,
	//    and restores a local project's selection saved while controlled remotely from another peer.
	sel, ok := a.composerSelectionForProject(remoteProjID)
	if !ok || sel.Engine != "claude" || sel.Model != "codemaker/deepseek-flash[1m]" || sel.Effort != "max" {
		t.Fatalf("expected cross-device fallback selection for remote project, got ok=%v sel=%+v", ok, sel)
	}
	localSel, ok := a.composerSelectionForProject("proj-local-mac")
	if !ok || localSel.Engine != "antigravity" || localSel.Model != "gemini-4-carbon" {
		t.Fatalf("expected peer-qualified fallback selection for local project, got ok=%v sel=%+v", ok, localSel)
	}

	// 2. Custom Claude favorite is NOT prematurely hidden on remote server while Probed==false.
	//    Calling favoriteComposerModelRows also triggers the first (failing) cli.runtime.list probe.
	a.applyClaudeStatus(remoteNodeID, agentsvc.ClaudeStatus{Installed: true, Probed: false})
	favs := a.favoriteComposerModelRows(a.msg(), remoteNodeID, true, agentsvc.EngineCodex)
	foundCustomClaude := false
	for _, r := range favs {
		if r.Engine == agentsvc.EngineClaude && r.Value == "codemaker/deepseek-flash[1m]" {
			foundCustomClaude = true
			break
		}
	}
	if !foundCustomClaude {
		t.Fatalf("expected unprobed remote Claude custom favorite to stay visible, got %+v", favs)
	}

	// Wait for the first failing cli.runtime.list goroutine to finish and verify it did NOT
	// falsely lock extBinariesServerLoaded=true or leave extBinariesServerLoading stuck.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.ensureExtCLIMaps()
		if extListAttempts.Load() >= 1 && !a.agent.binExtB.extBinariesServerLoading[remoteNodeID] {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.agent.binExtB.extBinariesServerLoaded[remoteNodeID] {
		t.Fatal("failed cli.runtime.list must NOT mark extBinariesServerLoaded=true")
	}

	// 3. Selecting the remote project immediately triggers model catalog refreshes:
	//    - Codex models populate immediately.
	//    - cli.runtime.list retries (attempt #2) and succeeds.
	//    - Antigravity fails its first models.refresh, then retrying via scope switch recovers.
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	a.agentSelectProjectForPane(blkID, remoteProjID)

	if cxMods := a.codexModelsForServer(remoteNodeID); len(cxMods) != 1 || cxMods[0].Model != "gpt-remote-only" {
		t.Fatalf("expected remote codex models loaded on project select, got %+v", cxMods)
	}
	// Remote Codex validation uses the remote node's catalog (not local daemon).
	if got := a.agentValidComposerModelForServer(remoteNodeID, "gpt-remote-only"); got != "gpt-remote-only" {
		t.Fatalf("expected remote Codex model validation to keep gpt-remote-only, got %q", got)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.ensureExtCLIMaps()
		if a.agent.binExtB.extBinariesServerLoaded[remoteNodeID] {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !a.agent.binExtB.extBinariesServerLoaded[remoteNodeID] || !a.agent.binExtB.extBinariesByServer[remoteNodeID][agentsvc.EngineCursor].Installed {
		t.Fatalf("expected cli.runtime.list retry on project select to succeed, loaded=%v map=%+v", a.agent.binExtB.extBinariesServerLoaded[remoteNodeID], a.agent.binExtB.extBinariesByServer[remoteNodeID])
	}

	// Retry Antigravity via scope switch -> second attempt succeeds!
	a.ensureModelCatalogForScopeAsync(remoteNodeID, agentsvc.EngineAntigravity)
	if agyMods := a.antigravityModelsForServer(remoteNodeID); len(agyMods) != 1 || agyMods[0].Model != "gemini-4-neon" {
		t.Fatalf("expected Antigravity retry after transient refresh failure to populate models, got %+v (attempts=%d)", agyMods, agyRefreshAttempts.Load())
	}
}

func (a *app) setComposerSelectionForProject(projectID, engine, model, effort string) {
	a.setComposerSelectionForProjectFull(projectID, composerProjectSelection{
		Engine: engine,
		Model:  model,
		Effort: effort,
	})
}

func (a *app) isFavoriteEngineModel(engine, slug string) bool {
	return a.isFavoriteEngineModelForServer(localServerID, engine, slug)
}

func (a *app) toggleFavoriteEngineModel(engine, slug string) {
	a.toggleFavoriteEngineModelForServer(localServerID, engine, slug)
}

func (a *app) isFavoriteModel(slug string) bool {
	return a.isFavoriteEngineModel("codex", slug)
}

func (a *app) toggleFavoriteModel(slug string) {
	a.toggleFavoriteEngineModel("codex", slug)
}

func preferencesPath() string {
	dir := clientDataDir()
	if dir == "" {
		return ""
	}
	if path := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); path != "" {
		return path
	}
	return filepath.Join(dir, "preferences.json")
}

func readPreferences(path string) (Preferences, error) {
	p := defaultPreferences()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(data, &p); err != nil {
		return defaultPreferences(), fmt.Errorf("read preferences: %w", err)
	}
	if p.Version != 1 {
		return defaultPreferences(), fmt.Errorf("unsupported preferences version %d", p.Version)
	}
	if !strings.Contains(string(data), `"runtimeUpdatePolicy"`) && p.Integrations.AutoUpdateEngines {
		p.Integrations.RuntimeUpdatePolicy = "auto"
	}
	p.Interface.normalize()
	p.Network.normalize()
	p.Integrations.normalize()
	p.Updates.normalize()
	p.Terminal.normalize()
	p.Composer.normalize()
	p.Usage.normalize()
	p.Developer.normalize()
	p.Archive.normalize()
	p.Translation.normalize()
	return p, nil
}
