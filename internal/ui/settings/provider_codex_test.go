package settings

import (
	"testing"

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
