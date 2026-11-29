//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
)

func TestCodexSyncExtensionSkillRootsDirtyCheckAndClear(t *testing.T) {
	stateDir := t.TempDir()
	viewA := filepath.Join(t.TempDir(), "artideck-artifacts_only", "skills")
	viewB := filepath.Join(t.TempDir(), "artideck-full_workflow", "skills")
	if err := os.MkdirAll(viewA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(viewB, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		setCalls [][]string
	)
	tr := &codexMockTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "skills/extraRoots/set" {
			var p struct {
				ExtraRoots []string `json:"extraRoots"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			setCalls = append(setCalls, slices.Clone(p.ExtraRoots))
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/mock/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	defer svc.Close()

	bridge := agentsvc.ExportNewStubProjectionExtBridge(nil, nil, []string{viewA})
	svc.SetExtensionBridge(bridge)

	// 1. Initial EnsureProcessReady pushes viewA once.
	if err := drv.EnsureProcessReady(context.Background()); err != nil {
		t.Fatalf("EnsureProcessReady: %v", err)
	}
	// 2. Repeating SyncCodexExtensionSkillRoots with unchanged roots sends 0 additional RPCs.
	svc.SyncCodexExtensionSkillRoots(context.Background(), "")
	mu.Lock()
	if len(setCalls) != 1 || !slices.Equal(setCalls[0], []string{viewA}) {
		mu.Unlock()
		t.Fatalf("expected 1 SetExtraRoots(%v), got %v", []string{viewA}, setCalls)
	}
	mu.Unlock()

	// 3. Changing active view + InvalidateAllExtensionCaches pushes viewB.
	bridge.SetSkillViews(viewB)
	svc.InvalidateAllExtensionCaches()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(setCalls)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(setCalls) != 2 || !slices.Equal(setCalls[1], []string{viewB}) {
		mu.Unlock()
		t.Fatalf("expected 2nd SetExtraRoots(%v), got %v", []string{viewB}, setCalls)
	}
	mu.Unlock()

	// 4. Disabling extensions clears extraRoots with an empty slice [].
	bridge.SetActive(false)
	bridge.SetSkillViews()
	svc.SyncCodexExtensionSkillRoots(context.Background(), "")
	mu.Lock()
	defer mu.Unlock()
	if len(setCalls) != 3 || len(setCalls[2]) != 0 {
		t.Fatalf("expected 3rd SetExtraRoots([]), got %v", setCalls)
	}
}

func TestListSkillsForEngineAndAntigravityDriver(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	claudeCfgDir := filepath.Join(homeDir, ".claude")

	writeSkillMD(t, filepath.Join(claudeCfgDir, "skills"), "claude-only", "claude-only", "Claude native skill")
	writeSkillMD(t, filepath.Join(repoDir, ".gemini", "skills"), "gemini-only", "gemini-only", "Gemini repo skill")
	writeSkillMD(t, filepath.Join(repoDir, ".agents", "skills"), "shared-agents", "shared-agents", "Universal skill")

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{Service: svc}))
	defer svc.Close()

	svc.RegisterDriver(claude.NewDriver(claude.Options{Service: svc, DefaultConfigDir: claudeCfgDir}))

	proj, _, err := svc.AddProject("EngineScoped", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	// Verify AntigravityDriver is registered and resolved by DriverForProfile.
	agyDrv, ok := svc.DriverForProfile(agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"})
	if !ok || agyDrv == nil || agyDrv.Name() != agentsvc.DriverAntigravity {
		t.Fatalf("expected AntigravityDriver for acp:antigravity profile, got (%v, %v)", agyDrv, ok)
	}

	// Antigravity engine sees gemini-only + shared-agents, NOT claude-only.
	agySkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, agentproto.EngineAntigravity, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(antigravity): %v", err)
	}
	hasSkill := func(list []agentproto.SkillMeta, name string) bool {
		for _, sk := range list {
			if sk.Name == name {
				return true
			}
		}
		return false
	}
	if !hasSkill(agySkills, "gemini-only") || !hasSkill(agySkills, "shared-agents") || hasSkill(agySkills, "claude-only") {
		t.Fatalf("unexpected Antigravity scoped skills: %+v", agySkills)
	}

	// Without a registered Claude driver, L1 falls back to universal .agents/skills.
	bareClaudeSkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, agentproto.EngineClaude, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(claude, bare): %v", err)
	}
	if !hasSkill(bareClaudeSkills, "shared-agents") || hasSkill(bareClaudeSkills, "claude-only") || hasSkill(bareClaudeSkills, "gemini-only") {
		t.Fatalf("unexpected bare Claude scoped skills: %+v", bareClaudeSkills)
	}

	// With a registered Claude driver, Claude engine sees claude-only + shared-agents, NOT gemini-only.
	svc.RegisterDriver(&stubClaudeSkillDriver{svc: svc})
	clSkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, agentproto.EngineClaude, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(claude): %v", err)
	}
	if !hasSkill(clSkills, "claude-only") || !hasSkill(clSkills, "shared-agents") || hasSkill(clSkills, "gemini-only") {
		t.Fatalf("unexpected Claude scoped skills: %+v", clSkills)
	}
	agyCached, err := svc.ListSkillsForEngine(context.Background(), proj.ID, agentproto.EngineAntigravity, false)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(antigravity, cached): %v", err)
	}
	if hasSkill(agyCached, "claude-only") {
		t.Fatalf("did not expect claude-only in Antigravity skills: %+v", agyCached)
	}

	// Verify server-side ResolveInlinePromptSkills resolves $artideck, $artideck:interface-craft, and CJK-adjacent $artideck帮我画图.
	extRoot := filepath.Join(t.TempDir(), "artideck-skills")
	artDir := writeSkillMD(t, extRoot, "artifacts", "artifacts", "Artifacts skill")
	icDir := writeSkillMD(t, extRoot, "interface-craft", "interface-craft", "Interface craft")
	svc.SetExtensionBridge(agentsvc.ExportNewStubProjectionExtBridge(
		[]agentsvc.ExtensionSkillDirSpec{{
			PluginID:     "artideck",
			Dir:          extRoot,
			Scope:        "extension:artideck",
			IncludeNames: []string{"artifacts", "interface-craft"},
		}}, nil, nil,
	))
	resolved := svc.ResolveInlinePromptSkills(proj.ID, repoDir, "$artideck帮我画图 and $artideck:interface-craft", nil)
	if len(resolved) != 2 ||
		resolved[0].Name != "artifacts" || resolved[0].Path != filepath.Join(artDir, "SKILL.md") ||
		resolved[1].Name != "interface-craft" || resolved[1].Path != filepath.Join(icDir, "SKILL.md") {
		t.Fatalf("unexpected ResolveInlinePromptSkills result: %+v", resolved)
	}
}

type stubClaudeSkillDriver struct {
	svc *agentsvc.Service
}

func (d *stubClaudeSkillDriver) Name() string { return agentproto.DriverClaude }

func (d *stubClaudeSkillDriver) OpenSession(context.Context, agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	return nil, agentsvc.ErrUnsupportedCapability
}

func (d *stubClaudeSkillDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, agentsvc.ErrUnsupportedCapability
}

func (d *stubClaudeSkillDriver) ListSkills(_ context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	out := []agentproto.SkillMeta{{
		Name:        "claude-only",
		Description: "Claude native skill",
		Scope:       "user",
		Enabled:     true,
	}}
	return append(out, d.svc.ListUniversalAgentsSkills(cwd)...), nil
}

func (d *stubClaudeSkillDriver) Close() error { return nil }
