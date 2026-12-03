package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/locales"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// renderCodexSystemNotice centers a system-level hint between two rules
// so it reads as a timeline divider rather than as message text. The rules
// are a full DIP tall like ui.Divider: a 0.5 DIP hairline can snap away at
// 1x scale when its edges round to the same pixel.
func renderAgentSystemNotice(c *ui.Context, key, text string, tones kit.AgentTones) {
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
		ui.Text(c, text).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
	})
}

// renderCodexHistoryEarlierControl replaces the static truncation banner with
// a divider control that pages older turns into the timeline on demand.
func (a *Controller) renderAgentHistoryEarlierControl(c *ui.Context, sessionID string, sv *SessionView, tones kit.AgentTones, p kit.Palette, tx locales.Messages) {
	loading := sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil
	label := tx.AgentHistoryLoadEarlier()
	if loading {
		label = tx.AgentHistoryLoadingEarlier()
	}
	key := "chat-history-earlier-" + sessionID
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
		btn := ui.ButtonBase(c.Key(key+"-btn")).Height(kit.WorkspaceControlSize(c, 24)).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).Justify(ui.Center).Label(label)
		if btn.Hovered() && !loading {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			color := tones.Secondary
			if btn.Hovered() && !loading {
				color = p.Text
			}
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if loading {
				return
			}
			if a.AgentOlderUnsupported(sessionID, sv) {
				a.Host.QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadOlderSession(sessionID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *Controller) renderAgentTurnOmittedControl(c *ui.Context, args agentTurnOmittedArgs) {
	sessionID, turnID, om, sv, tones, p, tx :=
		args.SessionID, args.turnID, args.om, args.Sv, args.Tones, args.P, args.Tx
	if om == nil || om.Count <= 0 {
		return
	}
	label := tx.AgentTurnLoadEarlierSteps(om.Count)
	if om.Busy {
		label = tx.AgentTurnLoadingEarlierSteps()
	}
	key := "chat-turn-omitted-" + sessionID + "-" + turnID
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
		btn := ui.ButtonBase(c.Key(key+"-btn")).Height(kit.WorkspaceControlSize(c, 24)).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).Justify(ui.Center).Label(label)
		if btn.Hovered() && !om.Busy {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			color := tones.Secondary
			if btn.Hovered() && !om.Busy {
				color = p.Text
			}
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if om.Busy {
				return
			}
			if a.agentPullUnsupported(sessionID, sv) {
				a.Host.QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadTurnItems(sessionID, turnID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *Controller) RenderAgentItemPullStatus(c *ui.Context, args AgentItemPullStatusArgs) {
	t, p, tones, tx, sessionID, sv, item, key :=
		args.T, args.P, args.Tones, args.Tx, args.SessionID, args.Sv, args.Item, args.Key
	if item == nil || !item.DetailMeta.DetailTruncated {
		return
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	if item.DetailMeta.DetailLoading {
		ui.Row(c.Key(key + "-loading")).MinHeight(kit.WorkspaceControlSize(c, 22)).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(11, 11).Center().Shrink(0).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			})
			ui.Text(c, tx.AgentItemLoadingFull()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		return
	}
	label := tx.AgentItemLoadFull()
	btn := ui.ButtonBase(c.Key(key+"-btn")).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 9).Radius(11).
		AlignItems(ui.Center).Justify(ui.Center).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	} else {
		btn.Background(tones.CardBg)
	}
	btn.Border(0.5, tones.CardBorder)
	btn.Children(func() {
		color := tones.Secondary
		if btn.Hovered() || btn.Pressed() {
			color = p.Text
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(color).SingleLine()
	})
	btn.OnClick(func() {
		if sessionID == "" || item.ID == "" {
			return
		}
		if a.agentPullUnsupported(sessionID, sv) {
			a.Host.QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
			return
		}
		item.DetailMeta.DetailError = false
		a.AgentPullItemDetail(sessionID, item.TurnID, item.ID)
	})
}

type agentPillNotice struct {
	key        string
	status     string
	message    string
	occurrence string
}

func (a *Controller) RenderAgentNoticeBanner(c *ui.Context, p kit.Palette, key, status, msg string) {
	a.renderAgentPillNotice(c, p, agentPillNotice{key: key, status: status, message: msg}, nil)
}

func (a *Controller) renderAgentPillNotice(c *ui.Context, p kit.Palette, notice agentPillNotice, renderActions func()) {
	banner := ui.Row(c.Key(notice.key)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	dismiss := kit.NoticeDismissAction(banner, kit.FirstNonEmptyString(notice.occurrence, notice.message))
	if dismiss == nil {
		return
	}
	tone := kit.ResolvePillTone(notice.status, p)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "banner-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(notice.message)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0).Selectable()
		if renderActions != nil {
			renderActions()
		}
		kit.NoticeCloseButton(c, p, a.Host.Tx(c).AgentDismissNotice(), p.Muted, dismiss)
	})
}

func (a *Controller) renderAgentConnectionNotice(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string) {
	key := "chat-connection-notice-" + serverID
	if serverID == gateway.LocalServerID {
		if a.gwMgr.ServerConnectionLost() {
			a.RenderAgentNoticeBanner(c, p, key, "warning", tx.AgentReconnectingGeneric())
		}
	} else if conn, ok := a.gwMgr.RemoteConnSnapshot(serverID); !ok || !conn.Connected {
		msg := tx.AgentReconnectingGeneric()
		if !conn.Connecting {
			msg = tx.RemoteHostNotConnected(a.gwMgr.ServerLabel(serverID))
		}
		a.RenderAgentNoticeBanner(c, p, key, "warning", msg)
	}
}

func (a *Controller) renderCodexMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	hasControlBackend := a.gwMgr.HasControlBackendFor(gateway.LocalServerID)
	binSt := a.Host.CurrentCodexBinaryState()
	active := kit.BinaryPhaseActive(binSt.Phase)
	if !hasControlBackend || (!binSt.CanInstallManaged && !active) {
		a.RenderAgentNoticeBanner(c, p, "codex-missing-bin-notice", "warning", tx.CodexStatusMissingBinary())
		return
	}

	msg := tx.CodexStatusMissingBinary()
	occurrence := string(binSt.Phase)
	if active {
		msg = msg + " · " + kit.CodexBinStatusSummary(tx, binSt)
	} else if errMsg := kit.CodexBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentproto.BinaryPhaseFailed {
		msg = errMsg
		occurrence = errMsg
	}

	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "missing-bin-banner", status: "warning", message: msg, occurrence: occurrence,
	}, func() {
		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("codex-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).
				Label(tx.CodexBinCancelAction()).
				Disabled(a.State.BinCodex.BinaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.Host.CancelCodexBinaryInstallAsync)
			return
		}

		label := tx.CodexBinInstallAction()
		if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
			label = tx.CodexBinRetryAction()
		}
		installBtn := ui.ButtonBase(c.Key("codex-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).
			Label(label).
			Disabled(a.State.BinCodex.BinaryReqBusy || active)
		if installBtn.Pressed() {
			installBtn.Background(p.Accent.Alpha(0.85))
			if !a.Host.AgentMotionDisabled(c) && !kit.UsesTouchControls(c) {
				installBtn.Scale(0.96, 0.96)
			}
		}
		installBtn.Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		installBtn.OnClick(func() {
			a.Host.InstallCodexBinaryAsync(false)
		})
	})
}

func formatAgentReconnectNotice(tx locales.Messages, sv *SessionView) string {
	if sv == nil || sv.Hydration.RetryNotice == "" {
		return ""
	}
	if sv.Hydration.RetryAttempt > 0 && sv.Hydration.RetryMax > 0 {
		return tx.AgentReconnectingProgressFmt(strconv.Itoa(sv.Hydration.RetryAttempt), strconv.Itoa(sv.Hydration.RetryMax))
	}
	if _, _, detail, isReconnect := agentchat.ParseReconnectProgress(sv.Hydration.RetryNotice); isReconnect {
		if detail == "" {
			return tx.AgentReconnectingGeneric()
		}
		return tx.AgentReconnectingDetailFmt(detail)
	}
	return tx.AgentReconnectingDetailFmt(sv.Hydration.RetryNotice)
}

// renderCodexSessionLoading shows the first-load state while session history is
// being hydrated, including which automatic retry attempt is running.
func (a *Controller) renderAgentSessionLoading(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, sessID string, sv *SessionView) {
	label := tx.AgentSessionLoading()
	if sv.Hydration.HydrateAttempt > 0 {
		label = tx.AgentSessionLoadingRetryFmt(strconv.Itoa(sv.Hydration.HydrateAttempt+1), strconv.Itoa(AgentAttachMaxAttempts))
	}
	ui.Column(c.Key("chat-session-loading-"+sessID)).FillWidth().Padding(48, 16, 24, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(20, 20).Center().Children(func() {
			kit.RenderSessionLoadingSprite(c, sessID, 20, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		})
		ui.Text(c, label).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
	})
}

func (a *Controller) renderAgentTurnErrorBanner(c *ui.Context, tones kit.AgentTones, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, sessID string, sv *SessionView) {
	if sv == nil || !sv.HasVisibleTurnError() {
		return
	}
	tone := kit.ResolvePillTone("error", p)
	summary := agentchat.SummarizeTurnError(tx, sv.TurnError)
	if sv.Hydration.HydrateError {
		summary = tx.AgentSessionLoadFailed()
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	copyItemID := "__turn_error__" + sv.LatestTurnID
	copied := agentItemCopyState(c, sv, copyItemID)
	canRetry := a.agentCanRetryTurnError(blk, sessID, sv)
	verURL := kongproto.ValidateAntigravityVerificationURL(sv.TurnErrorActionURL)
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}

	banner := ui.Row(c.Key("turn-error-banner-"+sessID)).FillWidth().MinHeight(36).Padding(8, 10, 8, 12).Gap(10).AlignItems(ui.Start).MinWidth(0)
	if summary == "" {
		banner.AlignItems(ui.Center)
	}
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		glyphWrap := ui.Box(c).Shrink(0)
		if summary != "" {
			glyphWrap.Padding(2, 0, 0, 0)
		}
		glyphWrap.Children(func() {
			kit.RenderPillStatusGlyph(c, "turn-err-glyph-"+sessID, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, disableMotion)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			if summary != "" {
				ui.Text(c, summary).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).MinWidth(0)
				ui.Text(c, pathfmt.ShortenHomeInText(sv.TurnError)).FontSize(11.5).TextColor(tones.Secondary).MinWidth(0)
			} else {
				ui.Text(c, pathfmt.ShortenHomeInText(sv.TurnError)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).MinWidth(0)
			}
			if rawReset := strings.TrimSpace(sv.TurnErrorResetAt); rawReset != "" {
				if resetAt, pErr := time.Parse(time.RFC3339, rawReset); pErr == nil {
					if rem := resetAt.Sub(c.Now()); rem > 0 {
						if !c.WindowHidden() {
							if tick := claudeCountdownTickInterval(rem); tick > 0 {
								c.After(tick)
							}
						}
						ui.Text(c, tx.ClaudeRateLimitResetsInFmt(FormatAgentWorkDuration(rem.Milliseconds()))).
							FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.WarningOnContainer).SingleLine()
					}
				}
			}
		})
		if verURL != "" {
			verifyBtn := ui.ButtonBase(c.Key("turn-err-verify-"+sessID)).Height(24).Padding(0, 10).Radius(12).
				Gap(4).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
				Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.32)).
				Label(tx.AgentVerifyGoogleAccount())
			verifyBtn.Children(func() {
				ui.Text(c, tx.AgentVerifyGoogleAccount()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnContainer).SingleLine()
				kit.ExternalOpenIcon.StandardView(c, p.AccentOnContainer).Shrink(0)
			})
			verifyBtn.OnClick(func() {
				sid, _ := kit.SplitServerEntityID(sessID)
				if sid == gateway.LocalServerID && blockID != "" {
					sid = a.Host.BlockWorkspaceServerIDByID(blockID)
				}
				a.AgentOpenInternalURL(blockID, sid, verURL)
			})
		}
		if canRetry {
			retryBtn := ui.ButtonBase(c.Key("turn-err-retry-"+sessID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).
				Label(tx.AgentRetryAction())
			retryBtn.Children(func() {
				ui.Text(c, tx.AgentRetryAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(func() { a.agentRetryTurnError(blockID, sessID) })
		}
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			renderTurnCopyButton(c, agentTurnCopyOpts{
				Tones: tones, P: p,
				btnKey: "turn-err-copy-" + sessID, swapKey: "turn-err-copy-swap-" + sessID,
				copyLabel: tx.AgentCopyError(), copiedLabel: tx.AgentCopiedError(), textToCopy: sv.TurnError,
				copied: copied, DisableMotion: disableMotion, Sv: sv, ItemID: copyItemID,
			})
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, func() {
				sv.DismissTurnError()
				a.Host.InvalidateAllWindows()
			})
		})
	})
}

func claudeCountdownTickInterval(rem time.Duration) time.Duration {
	if rem <= 0 {
		return 0
	}
	if rem <= time.Hour {
		if rem < time.Second {
			return rem
		}
		return time.Second
	}
	return 15 * time.Second
}

func (a *Controller) claudePoolCooldownResetAt(blk *kit.UIBlock, pv *PaneView, now time.Time) (time.Time, string, bool) {
	if a == nil || blk == nil {
		return time.Time{}, "", false
	}
	if a.effectivePaneEngine(blk, pv) != agentproto.EngineClaude {
		return time.Time{}, "", false
	}
	sid := a.Host.BlockWorkspaceServerID(blk)
	if sid == gateway.LocalServerID {
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	snap, has := a.Host.UsageLimitSnapshot(sid)
	if !has || len(snap.Accounts) == 0 {
		return time.Time{}, "", false
	}
	effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
	_, _, _, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	instSlug := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(instID)), "claude:")

	var allClaude []kongproto.ProviderAccountLimits
	var matchedClaude []kongproto.ProviderAccountLimits
	for _, acc := range snap.Accounts {
		if acc.Driver != kongproto.ProviderClaude {
			continue
		}
		allClaude = append(allClaude, acc)
		if instSlug != "" && (strings.EqualFold(strings.TrimSpace(acc.AccountKey), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.AccountKey), "claude:"+instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.SourceID), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.HubAccountID), instSlug) ||
			strings.EqualFold(strings.TrimSpace(acc.SourceLabel), instSlug)) {
			matchedClaude = append(matchedClaude, acc)
		}
	}
	pool := allClaude
	if len(matchedClaude) > 0 {
		pool = matchedClaude
	}
	if len(pool) == 0 {
		return time.Time{}, "", false
	}
	raw := kongproto.HubPoolResetAt(pool, effModel, now)
	if raw == "" {
		return time.Time{}, "", false
	}
	resetAt, err := time.Parse(time.RFC3339, raw)
	if err != nil || !resetAt.After(now) {
		return time.Time{}, "", false
	}
	return resetAt, effModel, true
}

func (a *Controller) RenderAgentClaudePoolCooldownBanner(c *ui.Context, tones kit.AgentTones, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sv *SessionView) {
	if a == nil || blk == nil {
		return
	}
	// Avoid duplicating the countdown if the turn error banner is already showing a live reset countdown.
	if sv != nil && sv.TurnError != "" && strings.TrimSpace(sv.TurnErrorResetAt) != "" {
		return
	}
	now := c.Now()
	resetAt, _, ok := a.claudePoolCooldownResetAt(blk, pv, now)
	if !ok {
		return
	}
	rem := resetAt.Sub(now)
	if rem <= 0 {
		return
	}
	bannerKey := "claude-pool-cooldown-" + kit.FirstNonEmptyString(blk.SessionID, blk.ID)
	banner := ui.Row(c.Key(bannerKey)).FillWidth().MinHeight(34).Padding(7, 12).Gap(9).AlignItems(ui.Center).MinWidth(0)
	dismiss := kit.NoticeDismissAction(banner, resetAt.UnixMilli())
	if dismiss == nil {
		return
	}
	if !c.WindowHidden() {
		if tick := claudeCountdownTickInterval(rem); tick > 0 {
			c.After(tick)
		}
	}
	tone := kit.ResolvePillTone("warning", p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	kit.ApplyPillSurface(banner, c, p, 17, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-pool-glyph-"+kit.FirstNonEmptyString(blk.SessionID, blk.ID), tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, disableMotion)
		ui.Text(c, tx.ClaudePoolCooldownFmt(FormatAgentWorkDuration(rem.Milliseconds()))).
			FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), p.Muted, dismiss)
	})
}

type AgentTurnSegment = agentchat.TurnSegment
