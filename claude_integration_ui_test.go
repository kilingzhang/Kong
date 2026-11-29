package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	companionui "kong/internal/ui/chat/companion"
	settingsui "kong/internal/ui/settings"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/claude"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestClaudeComposerPickerFastModeSelectionAndBanners(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", "/usr/bin:/bin")
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{Installed: false})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{Driver: agentproto.EngineAntigravity, Installed: false})

	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{{
			ID:                     "gpt-5.4",
			Model:                  "gpt-5.4",
			DisplayName:            "GPT-5.4",
			IsDefault:              true,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        []string{"text", "image"},
		}},
	}
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:     true,
		BinaryPath:    "/Users/dev/.local/bin/claude",
		Version:       "2.1.329",
		AuthStatus:    agentproto.ClaudeAuthStatusAuthenticated,
		Account:       agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		PlanLabel:     "Claude Max",
		Probed:        true,
		FastModeState: "enabled",
		SlashCommands: []string{"/compact", "/clear", "/review"},
		Models: []agentproto.ModelOption{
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
	a.chatCtrl().ApplyAgentIndex(snap)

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

	// Verify installed agents appear in Left Rail and uninstalled Antigravity stays hidden.
	for _, want := range []string{"Codex", "Claude Code"} {
		if !tt.HasText(want) {
			t.Fatalf("missing agent %q in Stage 2 picker, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("Antigravity") {
		t.Fatalf("expected uninstalled Antigravity to be hidden in Stage 2 picker, texts=%v", tt.Texts())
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

	mem, hasMem := a.gwMgr().ComposerSelectionForProject(proj.ID)
	if !hasMem || mem.Engine != agentproto.EngineClaude || mem.Model != "claude-opus-4-6" {
		t.Fatalf("expected remembered Claude selection for project, got has=%v mem=%+v", hasMem, mem)
	}

	// Verify Fast mode capability per model (Opus 4.6 supports Fast; Haiku 4.5 does not).
	if !a.settingsCtrl().ModelSupportsFastForEngine(localServerID, agentproto.EngineClaude, "claude-opus-4-6") {
		t.Fatal("expected Claude Opus 4.6 to support Fast mode")
	}
	if a.settingsCtrl().ModelSupportsFastForEngine(localServerID, agentproto.EngineClaude, "claude-haiku-4-5") {
		t.Fatal("expected Claude Haiku 4.5 not to support Fast mode")
	}

	// Verify send-block reasons for all Claude readiness states.
	tx := a.msg()
	if reason := a.settingsCtrl().AntigravitySendBlockReason(tx, localServerID, agentproto.EngineClaude, "claude-opus-4-6"); reason != "" {
		t.Fatalf("expected empty send-block reason when ready, got %q", reason)
	}
	if reason := a.settingsCtrl().AntigravitySendBlockReason(tx, localServerID, agentproto.EngineClaude, "retired-claude-model"); reason != tx.ClaudeSendBlockModelUnavailable() {
		t.Fatalf("expected model unavailable block reason, got %q", reason)
	}

	// Close popover and verify Composer banners for missing binary, signed out, and waiting auth.
	var pv *chat.PaneView
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat {
			pv = a.chatCtrl().State.Panes[blk.ID]
			break
		}
	}
	if pv == nil {
		t.Fatal("missing chat pane view")
	}
	pv.PickerUI.ModelPickerOpen = false

	// State A: Missing binary banner.
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed: false,
	})
	a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineClaude,
		Installed:         false,
		CanInstallManaged: true,
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusMissingBinary()) || !tt.HasText(tx.ClaudeBannerInstallAction()) {
		t.Fatalf("expected missing Claude binary banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-missing-binary-dark.png", tt)

	// State B: Installed but signed-out banner.
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentproto.ClaudeAuthStatusUnauthenticated,
		Account:    agentproto.AccountStatus{SignedIn: false},
		AuthState:  agentproto.ClaudeAuthState{Phase: agentproto.ClaudeAuthPhaseIdle},
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusAuthRequired()) || !tt.HasText(tx.ClaudeBannerSignInAction()) {
		t.Fatalf("expected Claude sign-in banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-signin-dark.png", tt)

	// State C: Waiting auth banner.
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentproto.ClaudeAuthStatusUnauthenticated,
		AuthState: agentproto.ClaudeAuthState{
			Phase:            agentproto.ClaudeAuthPhaseWaiting,
			AuthorizationURL: "https://claude.ai/oauth/authorize?state=test",
		},
	})
	tt.Frame()
	if !tt.HasText(tx.ClaudeStatusWaitingAuth()) || !tt.HasText(tx.CodexBinCancelAction()) {
		t.Fatalf("expected Claude waiting-auth banner, texts=%v", tt.Texts())
	}

	// State D: Stale >200K prompt-cache compaction banner (Compact now / Keep).
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		BinaryPath: "/Users/dev/.local/bin/claude",
		AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
		Account:    agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Probed:     true,
		Models:     agentproto.BuiltInClaudeModels(),
	})
	sess, snap2, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Large Claude Thread",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap2.Sessions {
		if snap2.Sessions[i].ID == sess.ID {
			snap2.Sessions[i].UpdatedAt = time.Now().Add(-2 * time.Hour).UnixMilli()
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap2)
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat {
			blk.SessionID = sess.ID
			break
		}
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{LastInputTokens: 245_000}
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerCompactAction()) || !tt.HasText(tx.ClaudeBannerKeepAction()) {
		t.Fatalf("expected stale >200K compaction banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-stale-compact-dark.png", tt)

	// State E: External MCP server OAuth banner (concurrent servers keyed by session+server, plus Reconnect).
	a.chatCtrl().RecordClaudeMCPAuthRequired(sess.ID, "linear")
	a.chatCtrl().RecordClaudeMCPAuthRequired(sess.ID, "notion")
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerMCPAuthFmt("linear")) || !tt.HasText(tx.ClaudeBannerMCPAuthFmt("notion")) || !tt.HasText(tx.ClaudeBannerMCPAuthSignIn()) || !tt.HasText(tx.ClaudeBannerMCPReconnectAction()) {
		t.Fatalf("expected concurrent Claude external MCP sign-in + reconnect banners, texts=%v", tt.Texts())
	}
	a.chatCtrl().State.ClaudePrompts.McpAuthPrompts[chat.ClaudeMCPAuthPromptKey(sess.ID, "linear")].AuthURL = "https://linear.app/oauth/authorize"
	tt.Frame()
	if !tt.HasText(tx.ClaudeBannerMCPAuthFinish()) {
		t.Fatalf("expected Claude external MCP callback finish banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "claude-banner-mcp-oauth-dark.png", tt)

	// Verify effortSelectOptionsForEngine honors EffortLabels.
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		Probed:     true,
		AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
		Models: []agentproto.ModelOption{{
			ID:               "claude-opus-4-6",
			Model:            "claude-opus-4-6",
			DisplayName:      "Claude Opus 4.6",
			SupportedEfforts: []string{"low", "medium", "high", "max"},
			EffortLabels:     map[string]string{"max": "Max (capped to High)"},
			ServiceTiers:     []string{"standard", "fast"},
			ContextWindows:   []string{"200k", "1m"},
		}},
	})
	effOpts := a.settingsCtrl().EffortSelectOptionsForEngine(tx, localServerID, agentproto.EngineClaude, "claude-opus-4-6")
	foundCapped := false
	for _, opt := range effOpts {
		if opt.Value == "max" && opt.Label == "Max (capped to High)" {
			foundCapped = true
			break
		}
	}
	if !foundCapped {
		t.Fatalf("expected capped effort label from EffortLabels, got %+v", effOpts)
	}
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
		a.motion = int(kit.MotionOff)
		a.prefs.Interface.Language = lang
		a.setTestAgentService(h.svc)
		a.chatCtrl().State.BinCodex.BinaryLoaded = true
		a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
		for i, cat := range settingsui.Categories {
			if cat.ID == "agents" {
				a.settings.Navigate(i)
				break
			}
		}
		a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
			Driver:           agentproto.EngineClaude,
			Installed:        true,
			ExecutablePath:   "/Users/dev/.local/bin/claude",
			InstalledVersion: "2.1.329",
			Source:           agentproto.BinarySourceNative,
		})
		a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
			Installed:             true,
			BinaryPath:            "/Users/dev/.local/bin/claude",
			Version:               "2.0.50",
			AuthStatus:            agentproto.ClaudeAuthStatusAuthenticated,
			Account:               agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
			PlanLabel:             "Claude Max",
			Probed:                true,
			VersionUpgradeMessage: "Update Claude Code CLI (current v2.0.50) to unlock Claude Opus 4.7.",
			Config: agentproto.ClaudeConfig{
				ActiveInstanceID:   "work",
				ConfigDir:          "/Users/dev/.claude-work",
				AutoCompactWindow:  300000,
				IdleCompactionMode: agentproto.ClaudeIdleCompactionBeforeExpiry,
				LaunchArgs:         "--chrome",
				CustomModels:       []string{"anthropic/claude-sonnet-4"},
				Env:                map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
				Instances: []agentproto.ClaudeAccountInstance{
					{ID: agentproto.DefaultClaudeInstanceID, Name: "Default"},
					{
						ID:                 "work",
						Name:               "Work",
						ConfigDir:          "/Users/dev/.claude-work",
						AutoCompactWindow:  300000,
						IdleCompactionMode: agentproto.ClaudeIdleCompactionBeforeExpiry,
						LaunchArgs:         "--chrome",
						CustomModels:       []string{"anthropic/claude-sonnet-4"},
						Env:                map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
					},
				},
			},
			Models: agentproto.BuiltInClaudeModels(),
		})
		a.settings.NavigateSubpage("agent_claude")

		tt := testpreview.NewTester(t, a.settingsView, 960, 1600)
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
		if tt.HasText(tx.ClaudeAccountImportAction()) {
			t.Fatalf("lang=%s unexpected duplicate Claude Import button %q", lang, tx.ClaudeAccountImportAction())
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
	drv := claude.NewDriver(claude.Options{Service: svc})
	svc.RegisterDriver(drv)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if _, err := svc.ConfigureExternalCLIBinary(ctx, agentproto.EngineClaude, agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: binPath,
	}); err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	st, err := drv.RefreshClaudeStatus(ctx, true)
	if err != nil {
		t.Fatalf("real RefreshClaudeStatus failed: %v (status=%+v)", err, st)
	}
	if !st.Installed || !st.Probed || len(st.Models) == 0 {
		t.Fatalf("real local Claude CLI probe returned incomplete status: %+v", st)
	}
	t.Logf("real local claude probe ok: version=%s auth=%s plan=%q endpoint=%q models=%d commands=%d",
		st.Version, st.AuthStatus, st.PlanLabel, st.CustomEndpoint, len(st.Models), len(st.SlashCommands))
}

func TestClaudeExecutionProfilesPopoverExtras(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", "/usr/bin:/bin")
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed:  true,
		Probed:     true,
		AuthStatus: agentproto.ClaudeAuthStatusAuthenticated,
		Models: []agentproto.ModelOption{{
			ID:                     "claude-opus-4-6",
			Model:                  "claude-opus-4-6",
			DisplayName:            "Claude Opus 4.6",
			IsDefault:              true,
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "high", "max"},
			ContextWindows:         []string{"200k", "1m"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		}},
		Config: agentproto.ClaudeConfig{
			ActiveInstanceID: "default",
			Instances: []agentproto.ClaudeAccountInstance{
				{ID: "default", Name: "Personal"},
				{ID: "work", Name: "Work"},
			},
		},
	})

	a.settings.Navigate(settingsui.CategoryIndex("integrations"))
	a.settings.Nav.Subpage = "agent_profiles"
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		a.settings.RenderBody(c, p, card)
	}, 960, 720)
	tt.Frame()

	// Open the Planner profile popover (defaults to claude-opus-4-6).
	var plannerPill ui.AccessInfo
	foundPill := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "Claude Opus 4.6") {
			plannerPill = info
			foundPill = true
			break
		}
	}
	if !foundPill {
		t.Fatalf("expected planner profile pill, access=%v", tt.AccessAll())
	}
	tt.ClickAt(plannerPill.Bounds.X+plannerPill.Bounds.W/2, plannerPill.Bounds.Y+plannerPill.Bounds.H/2)
	tt.Frame()

	clickBtn := func(name string) {
		t.Helper()
		btn, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("expected button %q in execution profile popover, texts=%v", name, tt.Texts())
		}
		tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.Frame()
	}

	clickBtn("1M Context")
	clickBtn("Thinking")
	clickBtn("Ultracode")
	clickBtn("Work")

	var planner *agentproto.ExecutionProfile
	for i := range a.chatCtrl().State.Profiles {
		if a.chatCtrl().State.Profiles[i].ID == agentproto.ProfileSlotPlanner {
			planner = &a.chatCtrl().State.Profiles[i]
			break
		}
	}
	if planner == nil {
		t.Fatalf("expected planner profile to be persisted, profiles=%+v", a.chatCtrl().State.Profiles)
	}
	if planner.ContextWindow != "1m" {
		t.Fatalf("expected ContextWindow=1m, got %q", planner.ContextWindow)
	}
	if planner.AlwaysThinking == nil || *planner.AlwaysThinking {
		t.Fatalf("expected AlwaysThinking=false after toggling off, got %v", planner.AlwaysThinking)
	}
	if !planner.Ultracode {
		t.Fatalf("expected Ultracode=true")
	}
	if planner.ProviderInstanceID != "claude:work" {
		t.Fatalf("expected ProviderInstanceID=claude:work, got %q", planner.ProviderInstanceID)
	}
	if !tt.HasText("1M") || !tt.HasText("Ultracode") {
		t.Fatalf("expected planner pill to reflect 1M and Ultracode badges, texts=%v", tt.Texts())
	}
}

func TestClaudeProjectMemoryAndSessionDraftOverrides(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	prefsFile := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsFile)

	gw := newFakeGateway("host:claude-proj-mem")
	a := newApp()
	a.setTestGateway(gw)
	a.persistSettings = true
	claudeSt := agentproto.ClaudeStatus{
		Installed: true,
		Probed:    true,
		Models: []agentproto.ModelOption{{
			ID:                     "claude-opus-4-6",
			Model:                  "claude-opus-4-6",
			DisplayName:            "Claude Opus 4.6",
			ContextWindows:         []string{"200k", "1m"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		}},
	}
	a.settingsCtrl().ApplyClaudeStatus(localServerID, claudeSt)

	thinkOff := false
	ultraOn := true
	a.gwMgr().SetComposerSelectionForProjectFull("proj-claude", prefs.ComposerProjectSelection{
		Engine:             agentproto.EngineClaude,
		Model:              "claude-opus-4-6",
		Effort:             "high",
		ContextWindow:      "1m",
		AlwaysThinking:     &thinkOff,
		Ultracode:          ultraOn,
		ProviderInstanceID: "claude:work",
	})

	// Reload preferences from server MeshProfile into a fresh stateless app.
	b := newApp()
	b.setTestGateway(gw)
	b.settingsCtrl().ApplyClaudeStatus(localServerID, claudeSt)
	sel, ok := b.gwMgr().ComposerSelectionForProject("proj-claude")
	if !ok || sel.ContextWindow != "1m" || sel.AlwaysThinking == nil || *sel.AlwaysThinking || !sel.Ultracode || sel.ProviderInstanceID != "claude:work" {
		t.Fatalf("reloaded prefs.ComposerProjectSelection mismatch: ok=%v sel=%+v", ok, sel)
	}

	pv := &chat.PaneView{}
	b.chatCtrl().ApplyComposerSelectionFromProject(pv, "proj-claude")
	if pv.PickerUI.ContextWindowOverride != "1m" || pv.AlwaysThinkingOverride == nil || *pv.AlwaysThinkingOverride ||
		pv.UltracodeOverride == nil || !*pv.UltracodeOverride || pv.ProviderInstanceOverride != "claude:work" {
		t.Fatalf("applyComposerSelectionFromProject did not restore Claude extras: ctx=%q think=%v ultra=%v inst=%q",
			pv.PickerUI.ContextWindowOverride, pv.AlwaysThinkingOverride, pv.UltracodeOverride, pv.ProviderInstanceOverride)
	}

	// Verify agentSessionView saved* + agentchat.PersistedDraft round-trip.
	pv.Draft = "hello claude"
	sv := &chat.SessionView{}
	chat.ApplyAgentPaneDraftToSession(sv, pv)
	if sv.SavedPane.SavedContextWindowOverride != "1m" || sv.SavedPane.SavedAlwaysThinkingOverride == nil || *sv.SavedPane.SavedAlwaysThinkingOverride ||
		sv.SavedPane.SavedUltracodeOverride == nil || !*sv.SavedPane.SavedUltracodeOverride || sv.SavedPane.SavedProviderInstanceOverride != "claude:work" {
		t.Fatalf("applyAgentPaneDraftToSession did not save Claude extras")
	}

	pd, ok := chat.BuildPersistedComposerDraftFromSessionView("sess-c1", sv, 12345)
	if !ok || pd.ContextWindowOverride != "1m" || pd.AlwaysThinkingOverride == nil || *pd.AlwaysThinkingOverride ||
		pd.UltracodeOverride == nil || !*pd.UltracodeOverride || pd.ProviderInstanceOverride != "claude:work" {
		t.Fatalf("buildPersistedComposerDraftFromSessionView mismatch: ok=%v pd=%+v", ok, pd)
	}

	pv2 := &chat.PaneView{}
	chat.ApplyPersistedDraftToPane(pd, pv2)
	if pv2.PickerUI.ContextWindowOverride != "1m" || pv2.AlwaysThinkingOverride == nil || *pv2.AlwaysThinkingOverride ||
		pv2.UltracodeOverride == nil || !*pv2.UltracodeOverride || pv2.ProviderInstanceOverride != "claude:work" {
		t.Fatalf("applyPersistedDraftToPane did not restore Claude extras")
	}
}

func TestClaudePoolCooldownBannerAndSubagentStopButton(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	now := time.Now().UTC().Truncate(time.Second)
	resetStr := now.Add(15 * time.Minute).Format(time.RFC3339)

	// Pool has Opus 100% exhausted on seven_day_opus, Sonnet unaffected.
	a.usage.Limits[localServerID] = kongproto.LimitsSnapshot{
		ReadAt: now.Format(time.RFC3339),
		Accounts: []kongproto.ProviderAccountLimits{{
			Driver:     kongproto.ProviderClaude,
			AccountKey: "default",
			Windows: []kongproto.LimitWindow{
				{ID: "seven_day_opus", UsedPercent: 100, ResetsAt: resetStr},
			},
		}},
	}

	blk := &UIBlock{ID: "blk-claude-cd", Kind: blockKindAgentChat}
	pv := &chat.PaneView{
		PickerUI: chat.PaneModelPickerState{
			EngineOverride: agentproto.EngineClaude,
			ModelOverride:  "claude-opus-4-6",
		},
	}
	sv := &chat.SessionView{}

	// 1. Pool cooldown banner renders for claude-opus-4-6.
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := a.agentChatTones(c.Theme(), p)
		tx := a.tx(c)
		a.chatCtrl().RenderAgentClaudePoolCooldownBanner(c, tones, p, tx, blk, pv, sv)
	}, 720, 200)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "All Claude accounts are cooling down") {
		t.Fatalf("expected pool cooldown text for exhausted claude-opus-4-6, got %v", tt.Texts())
	}
	// Switch to Sonnet -> seven_day_opus does NOT limit Sonnet, so banner disappears.
	pv.PickerUI.ModelOverride = "claude-sonnet-4-6"
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "All Claude accounts are cooling down") {
		t.Fatalf("expected no pool cooldown banner for non-limited claude-sonnet-4-6, got %v", tt.Texts())
	}

	// 2. Running Claude subagent row exposes Stop button; completed row does not.
	activeItem := &chat.AgentRenderItem{
		ID:     "toolu_sub_9",
		Kind:   "subagent",
		Status: agentproto.SubagentStatusRunning,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "claude:task-sub-9",
			Title:      "Explorer",
			Status:     agentproto.SubagentStatusRunning,
		}},
	}
	doneItem := &chat.AgentRenderItem{
		ID:     "toolu_sub_done",
		Kind:   "subagent",
		Status: agentproto.SubagentStatusCompleted,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "claude:task-sub-done",
			Title:      "DoneWorker",
			Status:     agentproto.SubagentStatusCompleted,
		}},
	}
	ttSubActive := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := a.agentChatTones(c.Theme(), p)
		tx := a.tx(c)
		a.companion().RenderSubagentRow(c, companionui.SubagentRowArgs{Theme: c.Theme(), Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Item: chat.ToCompanionRenderItem(activeItem)})
	}, 720, 200)
	ttSubActive.Frame()
	if _, ok := ttSubActive.AccessByRole(ui.RoleButton, "Stop"); !ok {
		t.Fatalf("expected Stop button on running Claude subagent row, access=%v", ttSubActive.AccessAll())
	}

	ttSubDone := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := a.agentChatTones(c.Theme(), p)
		tx := a.tx(c)
		a.companion().RenderSubagentRow(c, companionui.SubagentRowArgs{Theme: c.Theme(), Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Item: chat.ToCompanionRenderItem(doneItem)})
	}, 720, 200)
	ttSubDone.Frame()
	if _, ok := ttSubDone.AccessByRole(ui.RoleButton, "Stop"); ok {
		t.Fatalf("did not expect Stop button on completed Claude subagent row")
	}
}
