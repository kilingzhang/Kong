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
		ui.Text(c, text).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
	})
}

// renderCodexHistoryEarlierControl replaces the static truncation banner with
// a divider control that pages older turns into the timeline on demand.
func (a *Controller) renderAgentHistoryEarlierControl(c *ui.Context, sessionID string, sv *SessionView, tones kit.AgentTones, p kit.Palette, tx locales.Messages) {
	loading := sv.OlderPull.StepsTurnID == "" && (sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil)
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
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(color).SingleLine()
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
			ui.Text(c, tx.AgentItemLoadingFull()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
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
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(color).SingleLine()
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
	// dismiss forgets what the notice says. Without it, closing hides the
	// notice until its text or occurrence changes.
	dismiss func()
}

func agentNoticeToneForStatus(status string) kit.NoticeTone {
	switch status {
	case "warning", "blocked":
		return kit.NoticeToneWarning
	case "error", "danger":
		return kit.NoticeToneDanger
	case "success", "done":
		return kit.NoticeToneSuccess
	case "accent":
		return kit.NoticeToneAccent
	default:
		return kit.NoticeToneNeutral
	}
}

func (a *Controller) RenderAgentNoticeBanner(c *ui.Context, p kit.Palette, key, status, msg string) {
	a.renderAgentPillNotice(c, p, agentPillNotice{key: key, status: status, message: msg}, nil)
}

func (a *Controller) renderAgentPillNotice(c *ui.Context, p kit.Palette, notice agentPillNotice, renderActions func()) {
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	tones := a.Host.AgentChatTones(t, p)
	tx := a.Host.Tx(c)
	disableMotion := a.Host.AgentMotionDisabled(c)
	stacked := renderActions != nil && (a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c))

	var banner ui.Element
	if stacked {
		banner = ui.Column(c.Key(notice.key))
	} else {
		banner = ui.Row(c.Key(notice.key))
	}
	dismiss := notice.dismiss
	if dismiss == nil {
		dismiss = kit.NoticeDismissAction(banner, kit.FirstNonEmptyString(notice.occurrence, notice.message))
	}
	if dismiss == nil {
		return
	}
	tone := kit.ResolvePillTone(notice.status, p)
	rowH := kit.NoticeRowHeight(c)
	radius := rowH / 2
	if stacked {
		radius = 16
	}
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       agentNoticeToneForStatus(notice.status),
		Radius:     radius,
	})
	msgText := pathfmt.ShortenHomeInText(notice.message)
	if !stacked {
		padEnd := float32(5)
		if kit.UsesTouchControls(c) {
			padEnd = 4
		}
		banner.FillWidth().MinHeight(rowH).Padding(4, padEnd, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
		banner.Children(func() {
			kit.RenderPillStatusGlyph(c, "banner-glyph", tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
			ui.Text(c, msgText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
			if renderActions != nil {
				renderActions()
			}
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		return
	}
	banner.FillWidth().Padding(5, 6, 6, 12).Gap(5).MinWidth(0)
	banner.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			kit.RenderPillStatusGlyph(c, "banner-glyph", tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
			ui.Text(c, msgText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
			renderActions()
		})
	})
}

func (a *Controller) renderAgentConnectionNotice(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string, sv *SessionView, hostStripVisible bool) {
	if hostStripVisible {
		return
	}
	key := "chat-connection-notice-" + serverID
	if serverID != gateway.LocalServerID {
		hostLabel := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabel(serverID))
		conn, ok := a.gwMgr.RemoteConnSnapshot(serverID)
		if !ok {
			a.renderAgentConnectionBanner(c, p, key, tx.RemoteHostNotConnected(hostLabel), "", false)
			return
		}
		switch {
		case conn.Refused:
			a.renderAgentConnectionBanner(c, p, key, tx.DevicesNotYoursFmt(hostLabel), "", true)
			return
		case conn.Connected:
			// The host is reachable; a provider retry may still be active below.
		case conn.Connecting:
			a.renderAgentConnectionBanner(c, p, key, tx.ChatHostConnectingBannerFmt(hostLabel), "", false)
			return
		case conn.Record.Disabled:
			return
		default:
			a.renderAgentConnectionBanner(c, p, key, tx.RemoteHostNotConnected(hostLabel), "", false)
			return
		}
	} else if a.gwMgr.ServerConnectionLost() {
		a.renderAgentConnectionBanner(c, p, key, tx.AgentReconnectingGeneric(), "", false)
		return
	} else if a.gwMgr.ServerConnecting() {
		hostLabel := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ConnectServerLabel())
		a.renderAgentConnectionBanner(c, p, key, tx.ChatHostConnectingBannerFmt(hostLabel), "", false)
		return
	}

	label, tooltip := formatAgentReconnectNotice(tx, sv)
	if label == "" {
		return
	}
	a.renderAgentConnectionBanner(c, p, key, label, tooltip, false)
}

// renderAgentConnectionBanner is the single live connection surface above the
// composer. It stays non-dismissible because hiding it would hide the reason a
// send cannot proceed.
func (a *Controller) renderAgentConnectionBanner(c *ui.Context, p kit.Palette, key, msg, tooltip string, danger bool) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	tones := a.Host.AgentChatTones(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	rowH := kit.NoticeRowHeight(c)
	status := "warning"
	if danger {
		status = "error"
	}
	toned := kit.ResolvePillTone(status, p)
	banner := ui.Row(c.Key(key)).FillWidth().MinHeight(rowH).
		Padding(4, 12, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       agentNoticeToneForStatus(status),
		Radius:     rowH / 2,
	})
	if tooltip != "" {
		banner.Tooltip(pathfmt.ShortenHomeInText(tooltip))
	}
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "banner-glyph", toned.GlyphKind, toned.IndicatorColor, t.Dark, p, disableMotion)
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).
			TextColor(style.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()
	})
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
		disableMotion := a.Host.AgentMotionDisabled(c)
		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "codex-banner-cancel-btn",
				Label:         tx.CodexBinCancelAction(),
				Variant:       kit.NoticeActionNeutral,
				Disabled:      a.State.BinCodex.BinaryReqBusy,
				DisableMotion: disableMotion,
				OnClick:       a.Host.CancelCodexBinaryInstallAsync,
			})
			return
		}

		label := tx.CodexBinInstallAction()
		if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
			label = tx.CodexBinRetryAction()
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "codex-banner-install-btn",
			Label:         label,
			Variant:       kit.NoticeActionAccentTint,
			Disabled:      a.State.BinCodex.BinaryReqBusy || active,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.InstallCodexBinaryAsync(false)
			},
		})
	})
}

func formatAgentReconnectNotice(tx locales.Messages, sv *SessionView) (label, tooltip string) {
	if sv == nil || sv.Hydration.RetryNotice == "" {
		return "", ""
	}
	attempt, maxAttempts, detail, isReconnect := agentchat.ParseReconnectProgress(sv.Hydration.RetryNotice)
	if sv.Hydration.RetryAttempt > 0 {
		attempt = sv.Hydration.RetryAttempt
	}
	if sv.Hydration.RetryMax > 0 {
		maxAttempts = sv.Hydration.RetryMax
	}
	if attempt > 0 && maxAttempts > 0 {
		label = tx.AgentReconnectingProgressFmt(strconv.Itoa(attempt), strconv.Itoa(maxAttempts))
		if detail != "" {
			tooltip = tx.AgentReconnectingDetailFmt(detail)
		}
		return label, tooltip
	}
	if isReconnect {
		label = tx.AgentReconnectingGeneric()
		if detail != "" {
			tooltip = tx.AgentReconnectingDetailFmt(detail)
		}
		return label, tooltip
	}
	return tx.AgentReconnectingGeneric(), tx.AgentReconnectingDetailFmt(sv.Hydration.RetryNotice)
}

func isStaleSettledReconnectError(status, errMsg string) bool {
	if strings.TrimSpace(errMsg) == "" {
		return false
	}
	if status != "idle" && status != "completed" {
		return false
	}
	_, _, _, isReconnect := agentchat.ParseReconnectProgress(errMsg)
	return isReconnect
}

// renderAgentSessionLoading shows the first-load state while session history
// is being hydrated.
func (a *Controller) renderAgentSessionLoading(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, sessID string, sv *SessionView) {
	label := tx.AgentSessionLoading()
	kit.ShowLoadingLate(c, ui.Column(c.Key("chat-session-loading-"+sessID)).FillWidth().Padding(48, 16, 24, 16).Gap(10).AlignItems(ui.Center)).Children(func() {
		ui.Box(c).Size(20, 20).Center().Children(func() {
			kit.RenderSessionLoadingSprite(c, sessID, 20, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		})
		ui.Text(c, label).FontSize(kit.FontBody).TextColor(tones.Secondary).TextAlign(ui.Center)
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
		if len(sv.Items) > 0 {
			summary = tx.AgentSessionRefreshFailed()
		}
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

	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	stacked := (verURL != "" || canRetry) && (a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c))

	var banner ui.Element
	if stacked {
		banner = ui.Column(c.Key("turn-error-banner-"+sessID)).FillWidth().Padding(7, 8, 7, 12).Gap(6).MinWidth(0)
	} else {
		banner = ui.Row(c.Key("turn-error-banner-"+sessID)).FillWidth().MinHeight(kit.NoticeRowHeight(c)).Padding(7, 8, 7, 12).Gap(9).AlignItems(ui.Start).MinWidth(0)
		if summary == "" {
			banner.AlignItems(ui.Center)
		}
	}
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       kit.NoticeToneDanger,
		Radius:     16,
	})

	renderGlyph := func() {
		glyphWrap := ui.Box(c).Shrink(0)
		if summary != "" {
			glyphWrap.Padding(2, 0, 0, 0)
		}
		glyphWrap.Children(func() {
			kit.RenderPillStatusGlyph(c, "turn-err-glyph-"+sessID, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
		})
	}
	renderMessageCol := func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			if summary != "" {
				ui.Text(c, summary).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(style.Text).MinWidth(0)
				ui.Text(c, pathfmt.ShortenHomeInText(sv.TurnError)).FontSize(kit.FontLabel).TextColor(tones.Secondary).MinWidth(0)
			} else {
				ui.Text(c, pathfmt.ShortenHomeInText(sv.TurnError)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(style.Text).MinWidth(0)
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
							FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.WarningOnContainer).SingleLine()
					}
				}
			}
		})
	}
	renderActionButtons := func() {
		if verURL != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "turn-err-verify-" + sessID,
				Label:         tx.AgentVerifyGoogleAccount(),
				Variant:       kit.NoticeActionAccentTint,
				TrailingIcon:  &kit.ExternalOpenIcon,
				DisableMotion: disableMotion,
				OnClick: func() {
					sid, _ := kit.SplitServerEntityID(sessID)
					if sid == gateway.LocalServerID && blockID != "" {
						sid = a.Host.BlockWorkspaceServerIDByID(blockID)
					}
					a.AgentOpenInternalURL(blockID, sid, verURL)
				},
			})
		}
		if canRetry {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "turn-err-retry-" + sessID,
				Label:         tx.AgentRetryAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick:       func() { a.agentRetryTurnError(blockID, sessID) },
			})
		}
	}
	renderCopy := func() {
		renderTurnCopyButton(c, agentTurnCopyOpts{
			Tones: tones, P: p,
			btnKey: "turn-err-copy-" + sessID, swapKey: "turn-err-copy-swap-" + sessID,
			copyLabel: tx.AgentCopyError(), copiedLabel: tx.AgentCopiedError(), textToCopy: sv.TurnError,
			copied: copied, DisableMotion: disableMotion, Sv: sv, ItemID: copyItemID,
		})
	}
	renderClose := func() {
		kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, func() {
			sv.DismissTurnError()
			a.Host.InvalidateAllWindows()
		})
	}

	banner.Children(func() {
		if !stacked {
			renderGlyph()
			renderMessageCol()
			renderActionButtons()
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderCopy()
				renderClose()
			})
			return
		}
		header := ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start)
		if summary == "" {
			header.AlignItems(ui.Center)
		}
		header.Children(func() {
			renderGlyph()
			renderMessageCol()
			renderClose()
		})
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
			renderActionButtons()
			renderCopy()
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

func isClaudeRateLimitTurnError(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"rate limit",
		"rate_limit",
		"too many requests",
		"429",
		"cooling down",
		"hit your 5-hour limit",
		"hit your weekly limit",
		"usage limit",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func (a *Controller) claudePoolCooldownResetAt(blk *kit.UIBlock, pv *PaneView, now time.Time) (time.Time, string, bool) {
	if a == nil || blk == nil {
		return time.Time{}, "", false
	}
	if a.effectivePaneEngine(blk, pv) != agentproto.EngineClaude {
		return time.Time{}, "", false
	}
	sid := a.paneExecutionServerID(blk, pv)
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
		if a.effectivePaneEngine(blk, pv) == agentproto.EngineClaude && sv != nil && sv.HasVisibleTurnError() && isClaudeRateLimitTurnError(sv.TurnError) {
			a.Host.EnsureUsageLimitsForServer(a.paneExecutionServerID(blk, pv))
		}
		return
	}
	rem := resetAt.Sub(now)
	if rem <= 0 {
		return
	}
	rowH := kit.NoticeRowHeight(c)
	padEnd := float32(5)
	if kit.UsesTouchControls(c) {
		padEnd = 4
	}
	bannerKey := "claude-pool-cooldown-" + kit.FirstNonEmptyString(blk.SessionID, blk.ID)
	banner := ui.Row(c.Key(bannerKey)).FillWidth().MinHeight(rowH).Padding(4, padEnd, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
	dismiss := kit.NoticeDismissAction(banner, resetAt.UnixMilli())
	if dismiss == nil {
		return
	}
	if !c.WindowHidden() {
		if tick := claudeCountdownTickInterval(rem); tick > 0 {
			c.After(tick)
		}
	}
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	tone := kit.ResolvePillTone("warning", p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       kit.NoticeToneWarning,
		Radius:     rowH / 2,
	})
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-pool-glyph-"+kit.FirstNonEmptyString(blk.SessionID, blk.ID), tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
		ui.Text(c, tx.ClaudePoolCooldownFmt(FormatAgentWorkDuration(rem.Milliseconds()))).
			FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(style.Text).Grow(1).MinWidth(0)
		kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
	})
}

type AgentTurnSegment = agentchat.TurnSegment
