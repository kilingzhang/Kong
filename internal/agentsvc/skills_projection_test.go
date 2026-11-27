//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

type stubProjectionExtBridge struct {
	mu           sync.Mutex
	active       bool
	skillSpecs   []ExtensionSkillDirSpec
	claudeViews  []string
	skillViews   []string
}

func (b *stubProjectionExtBridge) HasActiveExtensions() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active
}
func (b *stubProjectionExtBridge) EnabledSkillDirs(string, string) []ExtensionSkillDirSpec {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.skillSpecs)
}
func (b *stubProjectionExtBridge) ClaudePluginViewDirs(string, string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.claudeViews)
}
func (b *stubProjectionExtBridge) SkillViewDirs(string, string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.skillViews)
}
func (b *stubProjectionExtBridge) RunBeforeTurnStart(context.Context, ExtensionBeforeTurnInput) ([]ExtensionContextBlock, error) {
	return nil, nil
}
func (b *stubProjectionExtBridge) NotifyStepObserved(ExtensionStepInput)       {}
func (b *stubProjectionExtBridge) NotifyApprovalRequest(ExtensionApprovalInput) {}
func (b *stubProjectionExtBridge) NotifyTurnSettled(ExtensionSettledInput)     {}
func (b *stubProjectionExtBridge) EnsureSessionMonitors(string, string, string) {}

func writeSkillMD(t *testing.T, root, folder, name, desc string) string {
	t.Helper()
	dir := filepath.Join(root, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAntigravitySkillConfigProjectionAndDirtyCheck(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	extSkillsRoot := filepath.Join(t.TempDir(), "artideck-skills")
	writeSkillMD(t, extSkillsRoot, "artifacts", "artifacts", "Artifacts skill")
	writeSkillMD(t, extSkillsRoot, "interface-craft", "interface-craft", "Interface craft skill")
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "global-agents", "global-agents", "Universal skill")

	userSkillsJSON := filepath.Join(homeDir, ".gemini", "config", "skills.json")
	if err := os.MkdirAll(filepath.Dir(userSkillsJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSkillsJSON, []byte(`{"entries":[]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	bridge := &stubProjectionExtBridge{
		active: true,
		skillSpecs: []ExtensionSkillDirSpec{{
			PluginID:     "artideck",
			Dir:          extSkillsRoot,
			Scope:        "extension:artideck",
			IncludeNames: []string{"interface-craft", "artifacts"},
		}},
	}
	svc.SetExtensionBridge(bridge)

	// Materialize Antigravity profile config/skills.json.
	svc.syncAntigravitySkillConfig(true)
	skillsJSONPath := filepath.Join(svc.antigravityProfileRootDir(), "config", "skills.json")
	raw, err := os.ReadFile(skillsJSONPath)
	if err != nil {
		t.Fatalf("read skills.json: %v", err)
	}
	var doc antigravitySkillsJSONDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal skills.json: %v\n%s", err, raw)
	}
	if len(doc.Inherits) != 1 || doc.Inherits[0].Path != userSkillsJSON {
		t.Fatalf("expected user skills.json in inherits, got %+v", doc.Inherits)
	}
	if len(doc.Entries) != 2 {
		t.Fatalf("expected 2 entries (~/.agents/skills + artideck), got %+v", doc.Entries)
	}
	if doc.Entries[0].Path != filepath.Join(homeDir, ".agents", "skills") || len(doc.Entries[0].IncludeOnly) != 0 {
		t.Fatalf("unexpected first entry: %+v", doc.Entries[0])
	}
	if doc.Entries[1].Path != extSkillsRoot || !slices.Equal(doc.Entries[1].IncludeOnly, []string{"artifacts", "interface-craft"}) {
		t.Fatalf("unexpected artideck entry: %+v", doc.Entries[1])
	}

	// Switch to full_workflow ("*") and invalidate -> include_only must disappear immediately.
	bridge.mu.Lock()
	bridge.skillSpecs[0].IncludeNames = []string{"*"}
	bridge.mu.Unlock()
	svc.InvalidateAllExtensionCaches()

	rawAfter, err := os.ReadFile(skillsJSONPath)
	if err != nil {
		t.Fatalf("read updated skills.json: %v", err)
	}
	var docAfter antigravitySkillsJSONDoc
	if err := json.Unmarshal(rawAfter, &docAfter); err != nil {
		t.Fatalf("unmarshal updated skills.json: %v", err)
	}
	if len(docAfter.Entries) != 2 || len(docAfter.Entries[1].IncludeOnly) != 0 {
		t.Fatalf("expected full_workflow entry without include_only, got %+v", docAfter.Entries)
	}
}

func TestUniversalAgentsSkillsDiscoveryAndClaudePluginView(t *testing.T) {
	stateDir := t.TempDir()
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	claudeCfgDir := filepath.Join(homeDir, ".claude")

	// Native Claude skill shadows same-name skill from ~/.agents/skills.
	writeSkillMD(t, filepath.Join(claudeCfgDir, "skills"), "shared-skill", "shared-skill", "Claude native version")
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "shared-skill", "shared-skill", "Global .agents version")
	writeSkillMD(t, filepath.Join(homeDir, ".agents", "skills"), "user-universal", "user-universal", "User .agents skill")
	writeSkillMD(t, filepath.Join(repoDir, ".agents", "skills"), "repo-universal", "repo-universal", "Repo .agents skill")

	extSkillsRoot := filepath.Join(t.TempDir(), "ext-skills")
	writeSkillMD(t, extSkillsRoot, "artifacts", "artifacts", "Artideck artifacts")
	claudeExtView := filepath.Join(stateDir, "extensions-runtime", "claude-plugin-view", "artideck-artifacts_only")
	if err := os.MkdirAll(filepath.Join(claudeExtView, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	svc.claude.mu.Lock()
	svc.claude.cfg.ConfigDir = claudeCfgDir
	svc.claude.mu.Unlock()

	bridge := &stubProjectionExtBridge{
		active: true,
		skillSpecs: []ExtensionSkillDirSpec{{
			PluginID:     "artideck",
			Dir:          extSkillsRoot,
			Scope:        "extension:artideck",
			IncludeNames: []string{"artifacts"},
		}},
		claudeViews: []string{claudeExtView},
		skillViews:  []string{filepath.Join(claudeExtView, "skills")},
	}
	svc.SetExtensionBridge(bridge)

	// 1. Universal discovery (Pi/ACP SkillCatalogProvider) includes repo + user .agents + extensions.
	univ, err := svc.ListUniversalSkills(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("ListUniversalSkills: %v", err)
	}
	univNames := make(map[string]bool)
	for _, sk := range univ {
		univNames[sk.Name] = true
	}
	if !univNames["repo-universal"] || !univNames["user-universal"] || !univNames["artifacts"] {
		t.Fatalf("expected repo + user .agents + extension skills, got %+v", univ)
	}

	// 2. Antigravity local listing includes ~/.agents/skills + repo .agents/skills + extensions.
	agySkills := svc.listLocalAndAntigravitySkills(repoDir)
	agyNames := make(map[string]bool)
	for _, sk := range agySkills {
		agyNames[sk.Name] = true
	}
	if !agyNames["repo-universal"] || !agyNames["user-universal"] || !agyNames["artifacts"] {
		t.Fatalf("expected Antigravity listing to include universal .agents + extension skills, got %+v", agySkills)
	}

	// 3. Claude skill listing keeps Claude-native shared-skill description and adds non-shadowed .agents + extension skills.
	claudeSkills, err := svc.ListClaudeSkills(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("ListClaudeSkills: %v", err)
	}
	byName := make(map[string]SkillMeta)
	for _, sk := range claudeSkills {
		byName[sk.Name] = sk
	}
	if byName["shared-skill"].Description != "Claude native version" {
		t.Fatalf("expected Claude native skill to win over .agents, got %+v", byName["shared-skill"])
	}
	if _, ok := byName["repo-universal"]; !ok {
		t.Fatalf("expected repo-universal in Claude skills, got %+v", claudeSkills)
	}
	if _, ok := byName["user-universal"]; !ok {
		t.Fatalf("expected user-universal in Claude skills, got %+v", claudeSkills)
	}

	// 4. ClaudeRuntimePluginDirs exposes extension plugin view + synthesized .agents view without shadowed skills.
	pluginDirs := svc.ClaudeRuntimePluginDirs(repoDir)
	if len(pluginDirs) != 2 || pluginDirs[0] != claudeExtView {
		t.Fatalf("expected [extView, agentsView], got %v", pluginDirs)
	}
	agentsView := pluginDirs[1]
	if _, err := os.Stat(filepath.Join(agentsView, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatalf("missing .claude-plugin/plugin.json in agents view: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentsView, "skills", "repo-universal", "SKILL.md")); err != nil {
		t.Fatalf("missing repo-universal in agents view: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentsView, "skills", "user-universal", "SKILL.md")); err != nil {
		t.Fatalf("missing user-universal in agents view: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(agentsView, "skills", "shared-skill")); !os.IsNotExist(err) {
		t.Fatalf("shadowed native Claude skill must not be duplicated into agents view, err=%v", err)
	}

	// 5. CodexExtensionSkillRoots returns synthesized skill-only views.
	codexRoots := svc.CodexExtensionSkillRoots(repoDir)
	if len(codexRoots) != 1 || codexRoots[0] != filepath.Join(claudeExtView, "skills") {
		t.Fatalf("unexpected CodexExtensionSkillRoots: %v", codexRoots)
	}
}

func TestProbeClaudeCapabilitiesForwardsPluginDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake claude script test")
	}
	tmp := t.TempDir()
	argsLog := filepath.Join(tmp, "argv.txt")
	fakeClaude := filepath.Join(tmp, "fake-claude")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsLog + `"
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"commands":[{"name":"artideck:artifacts","description":"Create interactive artifacts"}],"models":[{"value":"claude-sonnet-4-6","displayName":"Claude Sonnet 4.6"}]}}}\n' "$req_id"
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	pluginView := filepath.Join(tmp, "artideck-artifacts_only")
	if err := os.MkdirAll(pluginView, 0o755); err != nil {
		t.Fatal(err)
	}

	probe, err := probeClaudeCapabilitiesWithOptions(
		context.Background(),
		fakeClaude,
		filepath.Join(tmp, "cfg"),
		tmp,
		[]string{"PATH=" + os.Getenv("PATH")},
		nil,
		[]string{pluginView},
	)
	if err != nil {
		t.Fatalf("probeClaudeCapabilitiesWithOptions: %v", err)
	}
	rawArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	if !strings.Contains(string(rawArgs), "--plugin-dir\n"+pluginView) {
		t.Fatalf("expected --plugin-dir %s in claude probe argv, got:\n%s", pluginView, rawArgs)
	}
	if !slices.Contains(probe.SlashCommands, "artideck:artifacts") {
		t.Fatalf("expected artideck:artifacts in probed SlashCommands, got %v", probe.SlashCommands)
	}
}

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
	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	tr.onSend = func(_ context.Context, req protocol.Request) (protocol.Response, error) {
		if req.Method == "skills/extraRoots/set" {
			var p struct {
				ExtraRoots []string `json:"extraRoots"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			setCalls = append(setCalls, slices.Clone(p.ExtraRoots))
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := New(Options{
		StateDir: stateDir,
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/mock/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	bridge := &stubProjectionExtBridge{
		active:     true,
		skillViews: []string{viewA},
	}
	svc.SetExtensionBridge(bridge)

	// 1. Initial EnsureCodexProcess pushes viewA once.
	if _, err := svc.EnsureCodexProcess(context.Background()); err != nil {
		t.Fatalf("EnsureCodexProcess: %v", err)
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
	bridge.mu.Lock()
	bridge.skillViews = []string{viewB}
	bridge.mu.Unlock()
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
	bridge.mu.Lock()
	bridge.active = false
	bridge.skillViews = nil
	bridge.mu.Unlock()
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

	svc, err := New(Options{
		StateDir:       stateDir,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	svc.claude.mu.Lock()
	svc.claude.cfg.ConfigDir = claudeCfgDir
	svc.claude.mu.Unlock()

	proj, _, err := svc.AddProject("EngineScoped", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	// Verify AntigravityDriver is registered and resolved by DriverForProfile.
	agyDrv, ok := svc.DriverForProfile(ExecutionProfile{Driver: DriverACP, ProviderInstanceID: "acp:antigravity"})
	if !ok || agyDrv == nil || agyDrv.Name() != DriverAntigravity {
		t.Fatalf("expected AntigravityDriver for acp:antigravity profile, got (%v, %v)", agyDrv, ok)
	}

	// Antigravity engine sees gemini-only + shared-agents, NOT claude-only.
	agySkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, EngineAntigravity, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(antigravity): %v", err)
	}
	hasSkill := func(list []SkillMeta, name string) bool {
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

	// Claude engine sees claude-only + shared-agents, NOT gemini-only.
	clSkills, err := svc.ListSkillsForEngine(context.Background(), proj.ID, EngineClaude, true)
	if err != nil {
		t.Fatalf("ListSkillsForEngine(claude): %v", err)
	}
	if !hasSkill(clSkills, "claude-only") || !hasSkill(clSkills, "shared-agents") || hasSkill(clSkills, "gemini-only") {
		t.Fatalf("unexpected Claude scoped skills: %+v", clSkills)
	}

	// Verify server-side ResolveInlinePromptSkills resolves $artideck, $artideck:interface-craft, and CJK-adjacent $artideck帮我画图.
	extRoot := filepath.Join(t.TempDir(), "artideck-skills")
	artDir := writeSkillMD(t, extRoot, "artifacts", "artifacts", "Artifacts skill")
	icDir := writeSkillMD(t, extRoot, "interface-craft", "interface-craft", "Interface craft")
	svc.SetExtensionBridge(&stubProjectionExtBridge{
		active: true,
		skillSpecs: []ExtensionSkillDirSpec{{
			PluginID:     "artideck",
			Dir:          extRoot,
			Scope:        "extension:artideck",
			IncludeNames: []string{"artifacts", "interface-craft"},
		}},
	})
	resolved := svc.ResolveInlinePromptSkills(proj.ID, repoDir, "$artideck帮我画图 and $artideck:interface-craft", nil)
	if len(resolved) != 2 ||
		resolved[0].Name != "artifacts" || resolved[0].Path != filepath.Join(artDir, "SKILL.md") ||
		resolved[1].Name != "interface-craft" || resolved[1].Path != filepath.Join(icDir, "SKILL.md") {
		t.Fatalf("unexpected ResolveInlinePromptSkills result: %+v", resolved)
	}
}


