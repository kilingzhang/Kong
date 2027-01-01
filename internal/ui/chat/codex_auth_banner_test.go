package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

func renderCodexBanner(t *testing.T, ctrl *Controller) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func() {
		u := setup{testPane(ctrl, &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat}, 760)}
		u.notices("setup", func() []notice { return u.codex(gateway.LocalServerID) })
	}, 760, 260, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

func codexAuthBannerStatus(auth agentproto.CodexAuthState) agentproto.DaemonStatus {
	return agentproto.DaemonStatus{
		Running:       true,
		CodexPath:     "/opt/homebrew/bin/codex",
		ServerVersion: "0.174.0",
		Account:       agentproto.AccountStatus{},
		AuthState:     auth,
	}
}

func TestCodexComposerBannerShowsFailureWithoutAccountProbe(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	tx := locales.In("en")
	ctrl.ApplyCodexStatus(gateway.LocalServerID, codexAuthBannerStatus(agentproto.CodexAuthState{
		Phase:   agentproto.CodexAuthPhaseFailed,
		Message: "device code expired",
	}))

	tt := renderCodexBanner(t, ctrl)
	if !tt.HasText(tx.CodexAccountCodeExpired()) || !tt.HasText(tx.CodexAccountRetryAction()) {
		t.Fatalf("expected expired-code recovery banner, texts=%v", tt.Texts())
	}
}

func TestCodexComposerBannerShowsDeviceCodeActions(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	tx := locales.In("en")
	ctrl.ApplyCodexStatus(gateway.LocalServerID, codexAuthBannerStatus(agentproto.CodexAuthState{
		Phase:           agentproto.CodexAuthPhaseWaiting,
		VerificationURL: "https://auth.openai.com/device",
		UserCode:        "ABCD-EFGH",
	}))

	tt := renderCodexBanner(t, ctrl)
	if !tt.HasText(tx.CodexAccountWaitingCodeFmt("ABCD-EFGH")) ||
		!tt.HasText(tx.CodexAccountOpenPageAction()) ||
		!tt.HasText(tx.CodexAccountCopyCodeAction()) ||
		!tt.HasText(tx.CodexBinCancelAction()) {
		t.Fatalf("expected device-code actions, texts=%v", tt.Texts())
	}
}
