package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
)

func TestClaudeComposerPickerFastModeSelectionAndBanners(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)

	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentsvc.AccountStatus{SignedIn: true},
		Models: []agentsvc.ModelOption{{
			ID:                     "gpt-5.4",
			Model:                  "gpt-5.4",
			DisplayName:            "GPT-5.4",
			IsDefault:              true,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        []string{"text", "image"},
		}},
	}
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed:     true,
		BinaryPath:    "/Users/dev/.local/bin/claude",
		Version:       "2.1.329",
		AuthStatus:    agentsvc.ClaudeAuthStatusAuthenticated,
		Account:       agentsvc.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		PlanLabel:     "Claude Max",
		Probed:        true,
		FastModeState: "enabled",
		SlashCommands: []string{"/compact", "/clear", "/review"},
		Models: []agentsvc.ModelOption{
			{
				ID:                     "claude-opus-4-6",
				Model:                  "claude-opus-4-6",
				DisplayName:            "Claude Opus 4.6",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high", "xhigh", "max"},
				InputModalities:        []string{"text", "image"},
				ServiceTiers:           []string{"standard", "fast"},
			},
			{
				ID:                     "claude-haiku-4-5",
				Model:                  "claude-haiku-4-5",
				DisplayName:            "Claude Haiku 4.5",
				DefaultReasoningEffort: "low",
				SupportedEfforts:       []string{"low", "medium", "high"},
				InputModalities:        []string{"text", "image"},
				ServiceTiers:           []string{"standard"},
			},
		},
	})

	proj, snap, err := h.svc.AddProject("Claude-Composer", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// 1. Open Stage 1 Effort Selector and drill into Stage 2 model picker.
	var trigger ui.AccessInfo
	var foundTrigger bool
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.Contains(info.Name, "Default Model") || strings.Contains(info.Name, "GPT-5.4")) {
			trigger = info
			foundTrigger = true
			break
		}
	}
	if !foundTrigger {
		t.Fatalf("missing model picker trigger in draft composer, texts=%v", tt.Texts())
	}
	tt.ClickAt(trigger.Bounds.X+trigger.Bounds.W/2, trigger.Bounds.Y+trigger.Bounds.H/2)
	tt.Frame()

	drill, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatalf("missing model drill-down button, texts=%v", tt.Texts())
	}
	tt.ClickAt(drill.Bounds.X+drill.Bounds.W/2, drill.Bounds.Y+drill.Bounds.H/2)
	tt.Frame()

	// Verify all 3 agents appear in Left Rail.
	for _, want := range []string{"Codex", "Claude Code", "Antigravity"} {
		if !tt.HasText(want) {
			t.Fatalf("missing agent %q in Stage 2 picker, texts=%v", want, tt.Texts())
		}
	}

	// 2. Click Claude Code in Left Rail -> displays probed Claude models.
	claudeRail, ok := tt.AccessByRole(ui.RoleButton, "Claude Code")
	if !ok {
		t.Fatalf("missing Claude Code rail button, texts=%v", tt.Texts())
	}
	tt.ClickAt(claudeRail.Bounds.X+claudeRail.Bounds.W/2, claudeRail.Bounds.Y+claudeRail.Bounds.H/2)
	tt.Frame()

	for _, want := range []string{"Claude Opus 4.6", "Claude Haiku 4.5"} {
		if !tt.HasText(want) {
			t.Fatalf("missing probed Claude model %q, texts=%v", want, tt.Texts())
		}
	}
	maybeWriteRenderSnapshot(t, "claude-picker-stage2-dark.png", tt)

	// 3. Select Claude Opus 4.6 -> switches active pane engine and remembers selection per project.
	opusOpt, ok := tt.AccessByRole(ui.RoleOption, "Claude Opus 4.6")
	if !ok {
		t.Fatalf("missing Claude Opus 4.6 option, texts=%v", tt.Texts())
	}
	tt.ClickAt(opusOpt.Bounds.X+opusOpt.Bounds.W/2, opusOpt.Bounds.Y+opusOpt.Bounds.H/2)
	tt.Frame()

	mem, hasMem := a.composerSelectionForProject(proj.ID)
	if !hasMem || mem.Engine != agentsvc.EngineClaude || mem.Model != "claude-opus-4-6" {
		t.Fatalf("expected remembered Claude selection for project, got has=%v mem=%+v", hasMem, mem)
	}

	// Verify Fast mode capability per model (Opus 4.6 supports Fast; Haiku 4.5 does not).
	if !a.modelSupportsFastForEngine(localServerID, agentsvc.EngineClaude, "claude-opus-4-6") {
		t.Fatal("expected Claude Opus 4.6 to support Fast mode")
	}
	if a.modelSupportsFastForEngine(localServerID, agentsvc.EngineClaude, "claude-haiku-4-5") {
		t.Fatal("expected Claude Haiku 4.5 not to support Fast mode")
	}

	// Verify send-block reasons for all Claude readiness states.
	tx := a.msg()
	if reason := a.agentAntigravitySendBlockReason(tx, localServerID, agentsvc.EngineClaude, "claude-opus-4-6"); reason != "" {
		t.Fatalf("expected empty send-block reason when ready, got %q", reason)
	}
	if reason := a.agentAntigravitySendBlockReason(tx, localServerID, agentsvc.EngineClaude, "retired-claude-model"); reason != tx.ClaudeSendBlockModelUnavailable() {
		t.Fatalf("expected model unavailable block reason, got %q", reason)
	}

	// Close popover and verify Composer banners for missing binary, signed out, and waiting auth.
	var pv *agentPaneView
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat {
			pv = a.agent.panes[blk.ID]
			break
		}
	}
	if pv == nil {
		t.Fatal("missing chat pane view")
	}
	pv.modelPickerOpen = false

	// State A: Missing binary banner.
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed: false,
	})
	a.applyExternalCLIBinaryState(agentsvc.CodexBinaryState{
		Driver:            agentsvc.EngineClaude,
		Installed:         false,
		CanInstallManaged: true,
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusMissingBinary()) || !tt.HasText(tx.ClaudeBannerInstallAction()) {
		t.Fatalf("expected missing Claude binary banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-missing-binary-dark.png", tt)

	// State B: Installed but signed-out banner.
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentsvc.ClaudeAuthStatusUnauthenticated,
		Account:    agentsvc.AccountStatus{SignedIn: false},
		AuthState:  agentsvc.ClaudeAuthState{Phase: agentsvc.ClaudeAuthPhaseIdle},
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusAuthRequired()) || !tt.HasText(tx.ClaudeBannerSignInAction()) {
		t.Fatalf("expected Claude sign-in banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-signin-dark.png", tt)

	// State C: Waiting auth banner.
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentsvc.ClaudeAuthStatusUnauthenticated,
		AuthState: agentsvc.ClaudeAuthState{
			Phase:            agentsvc.ClaudeAuthPhaseWaiting,
			AuthorizationURL: "https://claude.ai/oauth/authorize?state=test",
		},
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusWaitingAuth()) || !tt.HasText(tx.CodexBinCancelAction()) {
		t.Fatalf("expected Claude waiting-auth banner, texts=%v", tt.Texts())
	}

	// State D: Stale >200K prompt-cache compaction banner (Compact now / Keep).
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentsvc.ClaudeAuthStatusAuthenticated,
		Account:    agentsvc.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Probed:     true,
		Models:     agentsvc.BuiltInClaudeModels(),
	})
	sess, snap2, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Large Claude Thread",
		Engine:    agentsvc.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap2.Sessions {
		if snap2.Sessions[i].ID == sess.ID {
			snap2.Sessions[i].UpdatedAt = time.Now().Add(-2 * time.Hour).UnixMilli()
		}
	}
	a.applyAgentIndex(snap2)
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat {
			blk.SessionID = sess.ID
			break
		}
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.tokenUsage = &agentsvc.TokenUsageSnapshot{LastInputTokens: 245_000}
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerCompactAction()) || !tt.HasText(tx.ClaudeBannerKeepAction()) {
		t.Fatalf("expected stale >200K compaction banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-stale-compact-dark.png", tt)

	// State E: External MCP server OAuth banner (Sign in -> Open Link + Callback input + Finish sign-in).
	a.recordClaudeMCPAuthRequired(sess.ID, "linear")
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerMCPAuthFmt("linear")) || !tt.HasText(tx.ClaudeBannerMCPAuthSignIn()) {
		t.Fatalf("expected Claude external MCP sign-in banner, texts=%v", tt.Texts())
	}
	a.agent.claudeSettings.mcpAuthPrompts[sess.ID].authURL = "https://linear.app/oauth/authorize"
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerMCPAuthFinish()) {
		t.Fatalf("expected Claude external MCP callback finish banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-mcp-oauth-dark.png", tt)
}

func TestClaudeIntegrationsSettingsCard(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	renderSettings := func(lang string, dark bool, snapName string) {
		t.Helper()
		h := newAgentTestHarness(t, nil)
		a := newApp()
		a.motion = int(motionOff)
		a.prefs.Interface.Language = lang
		a.setTestAgentService(h.svc)
		a.agent.binaryLoaded = true
		a.agent.antigravityLoaded = true
		for i, cat := range settingsCategories {
			if cat.id == "integrations" {
				a.settings.navigate(i)
				break
			}
		}
		a.applyExternalCLIBinaryState(agentsvc.CodexBinaryState{
			Driver:           agentsvc.EngineClaude,
			Installed:        true,
			ExecutablePath:   "/Users/dev/.local/bin/claude",
			InstalledVersion: "2.1.329",
			Source:           agentsvc.BinarySourceNative,
		})
		a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{
			Installed:             true,
			BinaryPath:            "/Users/dev/.local/bin/claude",
			Version:               "2.0.50",
			AuthStatus:            agentsvc.ClaudeAuthStatusAuthenticated,
			Account:               agentsvc.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
			PlanLabel:             "Claude Max",
			Probed:                true,
			VersionUpgradeMessage: "Update Claude Code CLI (current v2.0.50) to unlock Claude Opus 4.7.",
			Config: agentsvc.ClaudeConfig{
				ActiveInstanceID:   "work",
				ConfigDir:          "/Users/dev/.claude-work",
				AutoCompactWindow:  300000,
				IdleCompactionMode: agentsvc.ClaudeIdleCompactionBeforeExpiry,
				LaunchArgs:         "--chrome",
				CustomModels:       []string{"anthropic/claude-sonnet-4"},
				Env:                map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
				Instances: []agentsvc.ClaudeAccountInstance{
					{ID: agentsvc.DefaultClaudeInstanceID, Name: "Default"},
					{
						ID:                 "work",
						Name:               "Work",
						ConfigDir:          "/Users/dev/.claude-work",
						AutoCompactWindow:  300000,
						IdleCompactionMode: agentsvc.ClaudeIdleCompactionBeforeExpiry,
						LaunchArgs:         "--chrome",
						CustomModels:       []string{"anthropic/claude-sonnet-4"},
						Env:                map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
					},
				},
			},
			Models: agentsvc.BuiltInClaudeModels(),
		})
		a.agent.claudeSettings.showAdvanced = true

		tt := testpreview.NewTester(t, a.settingsView, 960, 1240)
		tt.SetDark(dark)
		tt.SetVibrancy(false)
		tt.Frame()

		tx := a.msg()
		for _, want := range []string{
			tx.ClaudeAccountHeading(),
			tx.ClaudeAccountProfileTitle(),
			"Work",
			tx.ClaudeAccountProfileAddAction(),
			tx.ClaudeAccountProfileRemoveAction(),
			tx.ClaudeAccountStatusSignedIn(),
			"dev@example.com",
			"Claude Max",
			"Update Claude Code CLI (current v2.0.50)",
			tx.ClaudeAccountRefreshAction(),
			tx.ClaudeAccountImportAction(),
			tx.ClaudeAccountSignOutAction(),
			tx.ClaudeAccountConfigDirTitle(),
			tx.ClaudeAccountIdleCompactTitle(),
			tx.ClaudeAccountIdleCompactBeforeExpiry(),
			tx.ClaudeAccountAutoCompactTitle(),
			tx.ClaudeAccountLaunchArgsTitle(),
			tx.ClaudeAccountCustomModelsTitle(),
			tx.ClaudeAccountEnvTitle(),
		} {
			if !tt.HasText(want) {
				t.Fatalf("lang=%s missing Settings Claude card text %q, texts=%v", lang, want, tt.Texts())
			}
		}
		maybeWriteRenderSnapshot(t, snapName, tt)
	}

	renderSettings("en", true, "claude-settings-integrations-en-dark.png")
	renderSettings("zh-Hans", false, "claude-settings-integrations-zh-light.png")
}

func TestClaudeRealLocalCLIProbeSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real CLI smoke test in -short mode")
	}
	binPath, err := exec.LookPath("claude")
	if err != nil {
		// Also check standard native installer location on macOS.
		home, _ := os.UserHomeDir()
		cand := filepath.Join(home, ".local", "bin", "claude")
		if info, stErr := os.Stat(cand); stErr == nil && !info.IsDir() {
			binPath = cand
		}
	}
	if binPath == "" {
		t.Skip("claude CLI not installed locally")
	}

	for _, k := range []string{
		"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_MODEL_CATALOG",
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID",
	} {
		t.Setenv(k, "")
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if _, err := svc.ConfigureExternalCLIBinary(ctx, agentsvc.EngineClaude, agentsvc.CodexBinaryConfig{
		Mode:             agentsvc.BinaryModeCustom,
		CustomBinaryPath: binPath,
	}); err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	st, err := svc.RefreshClaudeStatus(ctx, true)
	if err != nil {
		t.Fatalf("real RefreshClaudeStatus failed: %v (status=%+v)", err, st)
	}
	if !st.Installed || !st.Probed || len(st.Models) == 0 {
		t.Fatalf("real local Claude CLI probe returned incomplete status: %+v", st)
	}
	t.Logf("real local claude probe ok: version=%s auth=%s plan=%q endpoint=%q models=%d commands=%d",
		st.Version, st.AuthStatus, st.PlanLabel, st.CustomEndpoint, len(st.Models), len(st.SlashCommands))
}
