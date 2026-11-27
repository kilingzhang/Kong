//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildClaudeProbeEnvPreservesConfiguredAnthropicAndStripsLeakedHost(t *testing.T) {
	baseEnv := []string{
		"HOME=/Users/tester",
		"PATH=/usr/bin",
		"ANTHROPIC_BASE_URL=https://leaked-host.example/v1",
		"ANTHROPIC_AUTH_TOKEN=leaked-token",
		"CLAUDE_CODE_MODEL_CATALOG=leaked-catalog",
		"CLAUDECODE=1",
	}
	configured := map[string]string{
		"ANTHROPIC_BASE_URL":   "https://gateway.example/api",
		"ANTHROPIC_AUTH_TOKEN": "configured-secret",
	}
	out := buildClaudeProbeEnvWithConfigured(baseEnv, configured, "/Users/tester/.claude", "")
	envMap := make(map[string]string, len(out))
	for _, kv := range out {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["ANTHROPIC_BASE_URL"] != "https://gateway.example/api" {
		t.Fatalf("expected configured ANTHROPIC_BASE_URL to survive probe env, got %q", envMap["ANTHROPIC_BASE_URL"])
	}
	if envMap["ANTHROPIC_AUTH_TOKEN"] != "configured-secret" {
		t.Fatalf("expected configured ANTHROPIC_AUTH_TOKEN to survive probe env, got %q", envMap["ANTHROPIC_AUTH_TOKEN"])
	}
	if _, leaked := envMap["CLAUDE_CODE_MODEL_CATALOG"]; leaked {
		t.Fatal("expected leaked CLAUDE_CODE_MODEL_CATALOG to be stripped")
	}
	if _, leaked := envMap["CLAUDECODE"]; leaked {
		t.Fatal("expected leaked CLAUDECODE to be stripped")
	}
	if envMap["MISE_OFFLINE"] != "1" {
		t.Fatalf("expected MISE_OFFLINE=1, got %q", envMap["MISE_OFFLINE"])
	}
	if _, hasDir := envMap["CLAUDE_CONFIG_DIR"]; hasDir {
		t.Fatalf("expected CLAUDE_CONFIG_DIR to remain unset for default ~/.claude, got %q", envMap["CLAUDE_CONFIG_DIR"])
	}
}

func TestDiscoverClaudeSkillsPluginsUserInvocationOnlyAndOverrides(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	pluginDir := t.TempDir()

	// 1. User skill with disable-model-invocation: true + multiline YAML description.
	manualDir := filepath.Join(cfgDir, "skills", "deploy")
	if err := os.MkdirAll(manualDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manualDir, "SKILL.md"), []byte("---\nname: deploy\ndescription: |\n  Deploy service\n  to staging\ndisable-model-invocation: true\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Inline plugin passed via `--plugin-dir` (#39896).
	if err := os.MkdirAll(filepath.Join(pluginDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, ".claude-plugin", "plugin.json"), []byte(`{"name":"acme","skills":"skills"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "audit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "skills", "audit", "SKILL.md"), []byte("---\nname: audit\ndescription: Security audit\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Disabled skill via settings.json `skillOverrides: {"blocked": "off"}`.
	blockedDir := filepath.Join(cwd, ".claude", "skills", "blocked")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, "SKILL.md"), []byte("---\nname: blocked\ndescription: hidden\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte("// jsonc\n{\"skillOverrides\": {\"blocked\": \"off\"},}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverClaudeSkillsWithOptions(ClaudeSkillDiscoveryOptions{
		ConfigDir:  cfgDir,
		Cwd:        cwd,
		LaunchArgs: `--plugin-dir "` + pluginDir + `"`,
	})
	byName := make(map[string]SkillMeta, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	dep, ok := byName["deploy"]
	if !ok || !dep.UserInvocationOnly || !strings.Contains(dep.Description, "Deploy service") {
		t.Fatalf("expected deploy skill with UserInvocationOnly=true and multiline desc, got %+v", dep)
	}
	if _, ok := byName["acme:audit"]; !ok {
		t.Fatalf("expected --plugin-dir skill acme:audit, got %+v", skills)
	}
	if _, exists := byName["blocked"]; exists {
		t.Fatal("expected settings.json skillOverrides off to hide blocked skill")
	}
}

func TestInspectClaudeTranscriptHeaderLargeImageAndUnseenTail(t *testing.T) {
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(projDir, "sess-bigimg.jsonl")

	// Craft a first prompt carrying a >5 MiB base64 image (#41446) — old 4 MiB bufio.Scanner dropped this!
	hugeBase64 := strings.Repeat("A", 5*1024*1024)
	var buf bytes.Buffer
	buf.WriteString(`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`)
	buf.WriteString(hugeBase64)
	buf.WriteString(`"}},{"type":"text","text":"Explain this screenshot"}]}}` + "\n")
	buf.WriteString(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Sure!"}]}}` + "\n")
	buf.WriteString(`{"type":"summary","customTitle":"Screenshot Analysis"}` + "\n")
	if err := os.WriteFile(sessFile, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	sum, ok := inspectClaudeTranscriptHeader(sessFile, "sess-bigimg", 1700000000000)
	if !ok {
		t.Fatal("expected streaming header scanner to import session with >5 MiB first-prompt image (#41446)")
	}
	if sum.Cwd != "/tmp/repo" || sum.Title != "Screenshot Analysis" || sum.Model != "claude-opus-4-6" {
		t.Fatalf("unexpected header summary: %+v", sum)
	}

	// Test TranscriptHasUnseenMessages (#38528): no unseen yet when a1 is known.
	known := map[string]struct{}{"u1": {}, "a1": {}}
	if TranscriptHasUnseenMessages(cfgDir, "sess-bigimg", known) {
		t.Fatal("expected no unseen messages before external terminal append")
	}
	// Simulate user running `claude --resume` in a terminal and appending a new message.
	f, err := os.OpenFile(sessFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"user","uuid":"u2-terminal","cwd":"/tmp/repo","message":{"role":"user","content":"Follow up from terminal"}}` + "\n")
	_ = f.Close()
	if !TranscriptHasUnseenMessages(cfgDir, "sess-bigimg", known) {
		t.Fatal("expected TranscriptHasUnseenMessages to detect terminal append (#38528)")
	}
}

func TestResolveClaudeResumeSessionAtUnwindsRejectedToolUse(t *testing.T) {
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"run rm"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"rm -rf x"}}]}}`,
		`{"type":"user","uuid":"tr1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","is_error":true,"content":"The user doesn't want to proceed with this tool use."}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projDir, "sess-unwind.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := ResolveClaudeResumeSessionAt(cfgDir, "sess-unwind", 1)
	if head != "u1" {
		t.Fatalf("expected rejected tool_result to unwind paired assistant a1 back to u1, got %q", head)
	}
}

func TestEffortCapFamilyAliasAndPerSourceOverride(t *testing.T) {
	sources := []ClaudeSettingsEffortSource{
		{
			TopLevelMax: "medium",
			PerModelMax: map[string]string{
				"opus": "max", // per-model uncapped overrides this source's top-level "medium"
			},
		},
		{
			TopLevelMax: "high",
		},
	}
	models := applyClaudeEffortCaps(BuiltInClaudeModels(), "", nil, sources...)
	for _, m := range models {
		if m.Model == "claude-opus-4-6" {
			// Source 1 gave opus "max" (uncapped), Source 2 gave top-level "high" -> effective cap is "high".
			if m.EffortLabels["max"] != "Max (capped to High)" {
				t.Fatalf("expected opus cap high (source 1 override + source 2 high), got %+v", m.EffortLabels)
			}
		}
		if m.Model == "claude-sonnet-4-6" {
			// Source 1 top-level "medium", Source 2 "high" -> lowest wins ("medium").
			if m.EffortLabels["high"] != "High (capped to Medium)" {
				t.Fatalf("expected sonnet cap medium, got %+v", m.EffortLabels)
			}
		}
	}
}

func TestPerInstanceProbeCacheIsolation(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	workDir := t.TempDir()
	svc.claude.mu.Lock()
	svc.claude.cfg = normalizeClaudeConfig(ClaudeConfig{
		ActiveInstanceID: "default",
		Instances: []ClaudeAccountInstance{
			{ID: "default", Name: "Default"},
			{ID: "bedrock", Name: "Bedrock", ConfigDir: workDir},
		},
	})
	svc.claude.probesByInstance["default"] = &claudeInstanceProbeEntry{
		status: ClaudeStatus{
			Models:      BuiltInClaudeModels(),
			ModelRoutes: map[string]string{"claude-opus-4-6": "claude-opus-4-6"},
		},
	}
	svc.claude.probesByInstance["bedrock"] = &claudeInstanceProbeEntry{
		status: ClaudeStatus{
			Models:      BuiltInClaudeModels(),
			ModelRoutes: map[string]string{"claude-opus-4-6": "us.anthropic.claude-opus-4-6-v1:0"},
		},
	}
	svc.claude.mu.Unlock()

	_, defRoutes := svc.ClaudeModelCatalogAndRoutesForInstance("claude:default")
	_, bedRoutes := svc.ClaudeModelCatalogAndRoutesForInstance("claude:bedrock")
	if defRoutes["claude-opus-4-6"] != "claude-opus-4-6" || bedRoutes["claude-opus-4-6"] != "us.anthropic.claude-opus-4-6-v1:0" {
		t.Fatalf("expected isolated per-instance routes, default=%+v bedrock=%+v", defRoutes, bedRoutes)
	}

	// Verify channel-aware Homebrew upgrade guidance.
	msg := FormatClaudeVersionUpgradeMessageForChannel("2.0.5", BinarySourceHomebrew, "2.0.9")
	if !strings.Contains(msg, "claude-code@latest") {
		t.Fatalf("expected Homebrew stable cask guidance, got %q", msg)
	}
	_ = context.Background()
	_ = json.RawMessage(nil)
}

func TestClaudeCatalog14ModelsEffortNormalizationAndCompatibility(t *testing.T) {
	models := BuiltInClaudeModels()
	if len(models) < 14 {
		t.Fatalf("expected all 14 T3 Code manifest models, got %d", len(models))
	}
	// opus-4-7 maps xhigh -> max.
	eff, promptEff := NormalizeClaudeEffortForModel("claude-opus-4-7", "xhigh")
	if eff != "max" || promptEff != "" {
		t.Fatalf("expected opus-4-7 xhigh -> max, got eff=%q promptEffort=%q", eff, promptEff)
	}
	// sonnet-4-6 maps max -> high and has NO fastMode.
	effS, _ := NormalizeClaudeEffortForModel("claude-sonnet-4-6", "max")
	if effS != "high" {
		t.Fatalf("expected sonnet-4-6 max -> high, got %q", effS)
	}
	if m, ok := FindModelOption(models, "claude-sonnet-4-6"); !ok || m.SupportsFast() {
		t.Fatalf("expected sonnet-4-6 to exist and NOT support fast tier, ok=%v tiers=%v", ok, m.ServiceTiers)
	}
	// ResolveClaudeUpdateRequiredModels must list models requiring newer CLI version.
	req := ResolveClaudeUpdateRequiredModels("2.1.70")
	if len(req) == 0 {
		t.Fatal("expected update-required models for Claude CLI 2.1.70")
	}
}

func TestReadClaudeTranscriptParentUUIDBranchUniqueIDsAndEOFTitles(t *testing.T) {
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-branch")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Branch 1: u1 -> a1 -> u2_dead (rolled back)
	// Active branch: u1 -> a1 -> u2_live -> a2_live (with 2 thinking blocks + 2 text blocks)
	var lines []string
	lines = append(lines,
		`{"type":"user","uuid":"u1","cwd":"/tmp/branch","message":{"role":"user","content":"first prompt"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"first reply"}]}}`,
		`{"type":"user","uuid":"u2_dead","parentUuid":"a1","message":{"role":"user","content":"ROLLED_BACK_BRANCH"}}`,
		`{"type":"user","uuid":"u2_live","parentUuid":"a1","message":{"role":"user","content":"live second prompt"}}`,
		`{"type":"assistant","uuid":"a2_live","parentUuid":"u2_live","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"thinking","thinking":"t1"},{"type":"text","text":"p1"},{"type":"thinking","thinking":"t2"},{"type":"text","text":"p2"}]}}`,
	)
	// Pad >85 summary lines so customTitle is beyond line 80 to prove full-file scan!
	for i := 0; i < 85; i++ {
		lines = append(lines, `{"type":"progress","uuid":"p-pad"}`)
	}
	lines = append(lines, `{"type":"summary","customTitle":"Renamed At EOF"}`)

	sessFile := filepath.Join(projDir, "11111111-2222-3333-4444-555555555555.jsonl")
	if err := os.WriteFile(sessFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "11111111-2222-3333-4444-555555555555")
	if len(turns) != 2 {
		t.Fatalf("expected 2 turns on active branch (excluding rolled-back u2_dead), got %d", len(turns))
	}
	seenIDs := make(map[string]bool)
	for _, tr := range turns {
		for _, it := range tr.Items {
			if strings.Contains(it.Text, "ROLLED_BACK_BRANCH") {
				t.Fatal("rolled-back branch was resurrected")
			}
			if seenIDs[it.ID] {
				t.Fatalf("duplicate TurnItem.ID detected: %q", it.ID)
			}
			seenIDs[it.ID] = true
		}
	}

	sum, ok := inspectClaudeTranscriptHeader(sessFile, "11111111-2222-3333-4444-555555555555", 1700000000000)
	if !ok || sum.Title != "Renamed At EOF" {
		t.Fatalf("expected EOF customTitle beyond line 80 to be discovered, ok=%v sum=%+v", ok, sum)
	}
}

func TestDiscoverClaudeSkillsInstalledOptInAndShadowing(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	instDir := t.TempDir()

	// Installed plugin WITHOUT enabledPlugins opt-in -> MUST NOT load (default false).
	if err := os.MkdirAll(filepath.Join(instDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, ".claude-plugin", "plugin.json"), []byte(`{"name":"optin"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(instDir, "skills", "secret"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, "skills", "secret", "SKILL.md"), []byte("---\ndescription: needs opt-in\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfgDir, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	ipJSON := `{"plugins":{"optin@market":[{"scope":"user","installPath":` + mustJSONStr(instDir) + `}]}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "installed_plugins.json"), []byte(ipJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	// Extended non-boolean enabledPlugins entry must NOT break settings parsing.
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"enabledPlugins":{"other":{"nested":true}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Higher-precedence user skill with user-invocable: false must shadow lower-precedence project skill!
	if err := os.MkdirAll(filepath.Join(cfgDir, "skills", "shadowed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "skills", "shadowed", "SKILL.md"), []byte("---\nuser-invocable: false\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, ".claude", "skills", "shadowed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".claude", "skills", "shadowed", "SKILL.md"), []byte("---\ndescription: project fallback\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverClaudeSkillsWithOptions(ClaudeSkillDiscoveryOptions{ConfigDir: cfgDir, Cwd: cwd})
	for _, sk := range skills {
		if sk.Name == "optin:secret" {
			t.Fatal("installed plugin loaded without explicit enabledPlugins opt-in")
		}
		if sk.Name == "shadowed" {
			t.Fatal("lower-precedence project skill was not shadowed by user-invocable: false user skill")
		}
	}
}

func TestDiscoverClaudeSkillsMarketplaceRootEntry(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "claude-home")
	marketplaceDir := filepath.Join(tmp, "marketplace")
	marketplaceJSON := `{
		"name": "shared-root",
		"plugins": [
			{"name": "collection-a", "source": "./", "skills": ["./skills/skill-one"]},
			{"name": "collection-b", "source": "./", "skills": ["./skills/skill-two"]}
		]
	}`
	instA := filepath.Join(cfgDir, "plugins", "cache", "shared-root", "collection-a", "abc123")
	instB := filepath.Join(cfgDir, "plugins", "cache", "shared-root", "collection-b", "abc123")
	for _, root := range []string{marketplaceDir, instA, instB} {
		for _, pair := range [][2]string{{"skill-one", "# One"}, {"skill-two", "# Two"}} {
			dir := filepath.Join(root, "skills", pair[0])
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\ndescription: "+pair[1]+"\n---\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(root, ".claude-plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".claude-plugin", "marketplace.json"), []byte(marketplaceJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "known_marketplaces.json"), []byte(`{
		"shared-root": {"installLocation": `+mustJSONStr(marketplaceDir)+`}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "plugins", "installed_plugins.json"), []byte(`{
		"version": 2,
		"plugins": {
			"collection-a@shared-root": [{"scope": "user", "installPath": `+mustJSONStr(instA)+`}],
			"collection-b@shared-root": [{"scope": "user", "installPath": `+mustJSONStr(instB)+`}]
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{
		"enabledPlugins": {"collection-a@shared-root": true, "collection-b@shared-root": true}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverClaudeSkillsWithOptions(ClaudeSkillDiscoveryOptions{ConfigDir: cfgDir})
	var names []string
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	if len(names) != 2 || names[0] != "collection-a:skill-one" || names[1] != "collection-b:skill-two" {
		t.Fatalf("expected [collection-a:skill-one collection-b:skill-two], got %v", names)
	}
}

func mustJSONStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestReadClaudeTranscriptFollowsLogicalParentAcrossCompactions(t *testing.T) {
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-compact")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "aaaaaaaa-bbbb-4ccc-8ddd-111111111111"
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"` + sid + `","cwd":"/tmp/compact","timestamp":"2026-11-25T18:00:00Z","message":{"role":"user","content":"first prompt"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"` + sid + `","timestamp":"2026-11-25T18:00:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"first reply"}]}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"cb1","parentUuid":null,"logicalParentUuid":"a1","sessionId":"` + sid + `","timestamp":"2026-11-25T18:01:00Z"}`,
		`{"type":"attachment","uuid":"att1","parentUuid":"cb1","sessionId":"` + sid + `","timestamp":"2026-11-25T18:01:00Z"}`,
		`{"type":"user","uuid":"cs1","parentUuid":"att1","isCompactSummary":true,"sessionId":"` + sid + `","timestamp":"2026-11-25T18:01:01Z","message":{"role":"user","content":"compact summary 1"}}`,
		`{"type":"user","uuid":"u2_dead","parentUuid":"cs1","sessionId":"` + sid + `","timestamp":"2026-11-25T18:02:00Z","message":{"role":"user","content":"ROLLED_BACK_AFTER_COMPACT"}}`,
		`{"type":"user","uuid":"u2","parentUuid":"cs1","sessionId":"` + sid + `","timestamp":"2026-11-25T18:03:00Z","message":{"role":"user","content":"second prompt"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","sessionId":"` + sid + `","timestamp":"2026-11-25T18:03:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"second reply"}]}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"cb2","parentUuid":null,"logicalParentUuid":"a2","sessionId":"` + sid + `","timestamp":"2026-11-25T18:04:00Z"}`,
		`{"type":"user","uuid":"cs2","parentUuid":"cb2","isCompactSummary":true,"sessionId":"` + sid + `","timestamp":"2026-11-25T18:04:01Z","message":{"role":"user","content":"compact summary 2"}}`,
		`{"type":"assistant","uuid":"a2_post","parentUuid":"cs2","sessionId":"` + sid + `","timestamp":"2026-11-25T18:04:10Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"continued after second compact"}]}}`,
		`{"type":"user","uuid":"u3","parentUuid":"a2_post","sessionId":"` + sid + `","timestamp":"2026-11-25T18:05:00Z","message":{"role":"user","content":"third prompt"}}`,
		`{"type":"assistant","uuid":"a3","parentUuid":"u3","sessionId":"` + sid + `","timestamp":"2026-11-25T18:05:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"third reply"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projDir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, sid)
	if len(turns) != 3 {
		t.Fatalf("expected 3 turns across 2 compactions, got %d (%+v)", len(turns), turns)
	}
	if turns[0].Items[0].Text != "first prompt" || turns[1].Items[0].Text != "second prompt" || turns[2].Items[0].Text != "third prompt" {
		t.Fatalf("unexpected turn user texts: %q, %q, %q", turns[0].Items[0].Text, turns[1].Items[0].Text, turns[2].Items[0].Text)
	}
	compactions := 0
	sawPostCompact := false
	for _, tr := range turns {
		for _, it := range tr.Items {
			if it.Kind == "compaction" {
				compactions++
			}
			if it.Text == "continued after second compact" {
				sawPostCompact = true
			}
			if strings.Contains(it.Text, "ROLLED_BACK_AFTER_COMPACT") || strings.Contains(it.Text, "compact summary") {
				t.Fatalf("unexpected hidden/rolled-back item leaked into turns: %+v", it)
			}
		}
	}
	if compactions != 2 || !sawPostCompact {
		t.Fatalf("expected 2 compaction markers and post-compact reply, got compactions=%d sawPost=%v", compactions, sawPostCompact)
	}
}

func TestReadClaudeTranscriptRecoversParallelToolUseAndResults(t *testing.T) {
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-parallel")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "bbbbbbbb-cccc-4ddd-8eee-222222222222"
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"` + sid + `","cwd":"/tmp/parallel","timestamp":"2026-11-26T01:00:00Z","message":{"role":"user","content":"run parallel tools"}}`,
		// Pattern A: spine goes a1 -> a2 -> tr2, while tr1 forks off a1 as an off-spine leaf.
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:01Z","message":{"id":"msg-p1","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"echo one"}}]}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"a1","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:02Z","message":{"id":"msg-p1","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu-2","name":"Read","input":{"file_path":"a.txt"}}]}}`,
		`{"type":"user","uuid":"tr1","parentUuid":"a1","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":"out-1"}]}}`,
		`{"type":"user","uuid":"tr2","parentUuid":"a2","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-2","content":"out-2"}]}}`,
		// Dead branches must remain excluded.
		`{"type":"user","uuid":"u_dead","parentUuid":"tr2","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:04Z","message":{"role":"user","content":"DEAD_BRANCH"}}`,
		`{"type":"assistant","uuid":"a_dead","parentUuid":"a2","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:04Z","message":{"id":"msg-dead","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu-dead","name":"Bash","input":{"command":"echo dead"}}]}}`,
		`{"type":"user","uuid":"tr_dead","parentUuid":"a_dead","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-dead","content":"out-dead"}]}}`,
		// Pattern B: a3 -> a4 share msg-p2, spine continues a3 -> tr3 -> u2 while a4 -> tr4 is an off-spine sibling branch appearing after tr3.
		`{"type":"assistant","uuid":"a3","parentUuid":"tr2","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:05Z","message":{"id":"msg-p2","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu-3","name":"Bash","input":{"command":"echo three"}}]}}`,
		`{"type":"assistant","uuid":"a4","parentUuid":"a3","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:06Z","message":{"id":"msg-p2","role":"assistant","model":"claude-opus-4-6","content":[{"type":"tool_use","id":"tu-4","name":"Bash","input":{"command":"echo four"}}]}}`,
		`{"type":"user","uuid":"tr3","parentUuid":"a3","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:07Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-3","content":"out-3"}]}}`,
		`{"type":"user","uuid":"tr4","parentUuid":"a4","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:08Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-4","content":"out-4"}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"tr3","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:09Z","message":{"role":"user","content":"second turn"}}`,
		`{"type":"assistant","uuid":"a_end","parentUuid":"u2","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:10Z","message":{"id":"msg-end","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"all done"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projDir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	turns, heads := ReadClaudeTranscriptTurns(cfgDir, sid)
	if len(turns) != 2 {
		t.Fatalf("expected 2 turns, got %d (%+v)", len(turns), turns)
	}
	if len(heads) != 2 || heads[0] != "tr3" || heads[1] != "a_end" {
		t.Fatalf("expected spine-only heads [tr3 a_end], got %+v", heads)
	}
	if got := ResolveClaudeResumeSessionAt(cfgDir, sid, 1); got != "tr3" {
		t.Fatalf("expected ResolveClaudeResumeSessionAt(..., 1) == tr3, got %q", got)
	}
	outputs := make(map[string]string)
	for _, tr := range turns {
		for _, it := range tr.Items {
			if strings.Contains(it.Text, "DEAD_BRANCH") || it.ID == "tu-dead" {
				t.Fatalf("dead branch item leaked into turns: %+v", it)
			}
			if it.ID != "" && (it.Kind == "command" || it.Kind == "mcp_tool") {
				outputs[it.ID] = it.Output
			}
		}
	}
	for _, want := range []struct{ id, out string }{
		{"tu-1", "out-1"},
		{"tu-2", "out-2"},
		{"tu-3", "out-3"},
		{"tu-4", "out-4"},
	} {
		if outputs[want.id] != want.out {
			t.Fatalf("tool %s output = %q, want %q (all=%+v)", want.id, outputs[want.id], want.out, outputs)
		}
	}
}
