package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func renderCodexAccountSection(t *testing.T, host *fakeHost, s *Controller) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.codexAccountSettingsSection(c, p, card)
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	return tt
}

func installedCodexStatus() agentproto.DaemonStatus {
	return agentproto.DaemonStatus{
		Running:       true,
		CodexPath:     "/opt/homebrew/bin/codex",
		ServerVersion: "0.174.0",
		Account:       agentproto.AccountStatus{RequiresOpenaiAuth: true},
	}
}

func TestCodexAccountSectionSignedOut(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.codexStatus = installedCodexStatus()
	host.codexLoaded = true
	s := New(host)
	tx := locales.In("en")

	tt := renderCodexAccountSection(t, host, s)
	if !tt.HasText(tx.CodexAccountSignedOut()) ||
		!tt.HasText(tx.CodexAccountSignInAction()) {
		t.Fatalf("expected signed-out account actions, texts=%v", tt.Texts())
	}
}

func TestCodexAccountSectionWaiting(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.codexStatus = installedCodexStatus()
	host.codexStatus.AuthState = agentproto.CodexAuthState{
		Phase:           agentproto.CodexAuthPhaseWaiting,
		VerificationURL: "https://auth.openai.com/device",
		UserCode:        "ABCD-EFGH",
	}
	host.codexLoaded = true
	s := New(host)
	tx := locales.In("en")

	tt := renderCodexAccountSection(t, host, s)
	if !tt.HasText(tx.CodexAccountWaitingCodeFmt("ABCD-EFGH")) ||
		!tt.HasText(tx.CodexAccountOpenPageAction()) ||
		!tt.HasText(tx.CodexAccountCopyCodeAction()) ||
		!tt.HasText(tx.CodexBinCancelAction()) {
		t.Fatalf("expected waiting account actions, texts=%v", tt.Texts())
	}
}

func TestCodexAccountSectionSignedIn(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.codexStatus = installedCodexStatus()
	host.codexStatus.Account = agentproto.AccountStatus{
		SignedIn:           true,
		AccountLabel:       "auth@example.com",
		PlanType:           "pro",
		WorkspaceName:      "Kong Labs",
		RequiresOpenaiAuth: true,
	}
	host.codexLoaded = true
	s := New(host)
	tx := locales.In("en")

	tt := renderCodexAccountSection(t, host, s)
	if !tt.HasText(tx.CodexAccountSignedInAsFmt("auth@example.com")+" · Pro · Kong Labs") ||
		!tt.HasText(tx.CodexAccountSignOutAction()) {
		t.Fatalf("expected signed-in account details and sign-out action, texts=%v", tt.Texts())
	}
}

func TestCodexAccountSectionExpiredCode(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.codexStatus = installedCodexStatus()
	host.codexStatus.AuthState = agentproto.CodexAuthState{
		Phase:   agentproto.CodexAuthPhaseFailed,
		Message: "device code expired",
	}
	host.codexLoaded = true
	s := New(host)
	tx := locales.In("en")

	tt := renderCodexAccountSection(t, host, s)
	if !tt.HasText(tx.CodexAccountCodeExpired()) ||
		!tt.HasText(tx.CodexAccountRetryAction()) {
		t.Fatalf("expected expired-code recovery copy, texts=%v", tt.Texts())
	}
}

func TestCodexHooksSettingsSectionRendersTrustAndEnabledStates(t *testing.T) {
	t.Parallel()
	host := newFakeHost()
	host.codexStatus = installedCodexStatus()
	host.codexLoaded = true
	s := New(host)
	sid := s.SettingsPreviewServerID()
	st := s.ensureCodexHooksState(sid, 0)
	st.Loaded = true
	st.UpdatedAt = time.Now()
	st.Result = agentproto.HooksListResult{
		Driver: agentproto.EngineCodex,
		Data: []agentproto.HooksListEntry{
			{
				Cwd: "/repo",
				Hooks: []agentproto.HookInfo{
					{
						Key:         "workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0",
						EventName:   "preToolUse",
						HandlerType: "command",
						Command:     "bash check.sh",
						Matcher:     "Bash",
						Source:      "plugin",
						PluginID:    "workstation@codingspace",
						SourcePath:  "/Users/dev/.codex/plugins/workstation/hooks/hooks.json",
						Enabled:     true,
						TrustStatus: agentproto.HookTrustModified,
						CurrentHash: "sha256:a/sha256:b",
					},
					{
						Key:         "/Users/dev/.codex/hooks.json:session_start:0:0",
						EventName:   "sessionStart",
						HandlerType: "command",
						Command:     "echo hi",
						Source:      "user",
						SourcePath:  "/Users/dev/.codex/hooks.json",
						Enabled:     false,
						TrustStatus: agentproto.HookTrustTrusted,
						CurrentHash: "sha256:c",
					},
				},
			},
		},
	}

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.codexHooksSettingsSection(c, p, card)
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	for _, want := range []string{
		tx.CodexHooksHeading(),
		tx.CodexHooksSummaryPending("1", "2"),
		tx.AgentHooksTrustAll(),
		"preToolUse",
		tx.AgentHooksStatusModified(),
		"sessionStart",
		tx.AgentHooksStatusTrusted(),
		tx.AgentHooksDisabledBadge(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in codex hooks settings section; texts=%v", want, tt.Texts())
		}
	}
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, "codex-hooks-settings.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Verify initial pre-loaded Codex state shows loading rather than flashing empty.
	hostLoading := newFakeHost()
	hostLoading.codexLoaded = false
	sLoading := New(hostLoading)
	ttLoad := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := hostLoading.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		sLoading.codexHooksSettingsSection(c, p, card)
	}, 920, 320, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ttLoad.Frame()
	if !ttLoad.HasText(tx.AgentHooksLoading()) {
		t.Fatalf("expected loading label before codex status finishes loading; texts=%v", ttLoad.Texts())
	}
}
