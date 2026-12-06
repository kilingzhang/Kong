package chat

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *Controller) renderCodexComposerBanner(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	blk *kit.UIBlock, serverID string,
) {
	st, loaded := a.CodexStatusForServer(serverID)
	if !loaded {
		return
	}
	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}
	if strings.TrimSpace(st.CodexPath) == "" && !st.Running && strings.TrimSpace(st.ServerVersion) == "" {
		if serverID == gateway.LocalServerID {
			a.renderCodexMissingBinaryBanner(c, p, tx)
		} else {
			a.RenderAgentNoticeBanner(c, p, "codex-missing-bin-"+serverID, "warning", tx.CodexStatusMissingBinary())
		}
		return
	}
	switch st.AuthState.Phase {
	case agentproto.CodexAuthPhaseStarting, agentproto.CodexAuthPhaseWaiting:
		a.renderCodexWaitingAuthBanner(c, p, tx, blkKey, serverID, st)
		return
	}
	if st.AuthState.Phase == agentproto.CodexAuthPhaseFailed ||
		st.AuthState.Phase == agentproto.CodexAuthPhaseCancelled ||
		(st.Account.RequiresOpenaiAuth && !st.Account.SignedIn) {
		a.renderCodexSignInBanner(c, p, tx, blkKey, serverID, st)
	}
	if blk != nil && blk.SessionID != "" {
		if sv := a.State.Sessions[blk.SessionID]; sv != nil && sv.Startup.Phase != "" {
			msg := tx.CodexStartingResume()
			if sv.Startup.Phase == "mcp" && strings.TrimSpace(sv.Startup.Detail) != "" {
				msg = tx.CodexStartingMcpFmt(strings.TrimSpace(sv.Startup.Detail))
			}
			a.renderAgentPillNotice(c, p, agentPillNotice{
				key:        "codex-startup-phase-" + blkKey + "-" + blk.SessionID,
				status:     "info",
				message:    msg,
				occurrence: sv.Startup.Phase + "|" + sv.Startup.Detail,
			}, nil)
		}
	}
}

func (a *Controller) renderCodexSignInBanner(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	blkKey, serverID string, st agentproto.DaemonStatus,
) {
	msg := tx.CodexStatusAuthRequired()
	if st.AuthState.Phase == agentproto.CodexAuthPhaseFailed {
		msg = kit.CodexAuthErrorMessage(tx, st.AuthState.Message)
	} else if st.AuthState.Phase == agentproto.CodexAuthPhaseCancelled {
		msg = tx.CodexAccountSignInCancelled()
	}
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key:        "codex-signin-banner-" + blkKey + "-" + serverID,
		status:     "warning",
		message:    msg,
		occurrence: st.AuthState.Phase,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		label := tx.CodexAccountSignInAction()
		if st.AuthState.Phase == agentproto.CodexAuthPhaseFailed || st.AuthState.Phase == agentproto.CodexAuthPhaseCancelled {
			label = tx.CodexAccountRetryAction()
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "codex-banner-login-" + blkKey,
			Label:         label,
			Variant:       kit.NoticeActionAccentSolid,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.RunCodexAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentproto.EngineCodex}, 30*time.Second)
			},
		})
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "codex-banner-refresh-" + blkKey,
			Label:         tx.CodexAccountRefreshAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.RefreshCodexStatusForServerAsync(serverID)
			},
		})
	})
}

func (a *Controller) renderCodexWaitingAuthBanner(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	blkKey, serverID string, st agentproto.DaemonStatus,
) {
	authURL := strings.TrimSpace(st.AuthState.VerificationURL)
	userCode := strings.TrimSpace(st.AuthState.UserCode)
	msg := tx.CodexAccountStarting()
	if st.AuthState.Phase == agentproto.CodexAuthPhaseWaiting {
		if userCode != "" {
			msg = tx.CodexAccountWaitingCodeFmt(userCode)
		} else {
			msg = tx.CodexAccountWaiting()
		}
	}
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key:        "codex-wait-auth-banner-" + blkKey + "-" + serverID,
		status:     "info",
		message:    msg,
		occurrence: string(st.AuthState.Phase) + "|" + authURL + "|" + userCode,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		if authURL != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "codex-wait-open-" + blkKey,
				Label:         tx.CodexAccountOpenPageAction(),
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.AgentOpenInternalURL(anchorBlockForBanner(blkKey), serverID, authURL)
				},
			})
		}
		if userCode != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "codex-wait-copy-code-" + blkKey,
				Label:         tx.CodexAccountCopyCodeAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick: func() {
					c.Services().WriteClipboard(userCode)
				},
			})
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "codex-wait-cancel-" + blkKey,
			Label:         tx.CodexBinCancelAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.RunCodexAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineCodex}, 10*time.Second)
			},
		})
	})
}
