package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
	"net/url"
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
func renderAgentSystemNotice(c *ui.Context, key, text string, tones agentTones) {
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
		ui.Text(c, text).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Selectable()
		ui.Box(c).Grow(1).MinWidth(12).Shrink(1).Height(1).Background(tones.CardBorder)
	})
}

// renderCodexHistoryEarlierControl replaces the static truncation banner with
// a divider control that pages older turns into the timeline on demand.
func (a *app) renderAgentHistoryEarlierControl(c *ui.Context, sessionID string, sv *agentSessionView, tones agentTones, p kit.Palette, tx locales.Messages) {
	label := tx.AgentHistoryLoadEarlier()
	if sv.olderPull.olderBusy {
		label = tx.AgentHistoryLoadingEarlier()
	}
	key := "chat-history-earlier-" + sessionID
	ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
		btn := ui.ButtonBase(c.Key(key+"-btn")).Height(kit.WorkspaceControlSize(c, 24)).Padding(0, 10).Radius(12).
			AlignItems(ui.Center).Justify(ui.Center).Label(label)
		if btn.Hovered() && !sv.olderPull.olderBusy {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			color := tones.Secondary
			if btn.Hovered() && !sv.olderPull.olderBusy {
				color = p.Text
			}
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if sv.olderPull.olderBusy {
				return
			}
			if a.agentOlderUnsupported(sessionID, sv) {
				a.shell().QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadOlderSession(sessionID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *app) renderAgentTurnOmittedControl(c *ui.Context, args agentTurnOmittedArgs) {
	sessionID, turnID, om, sv, tones, p, tx :=
		args.sessionID, args.turnID, args.om, args.sv, args.tones, args.p, args.tx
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
				a.shell().QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
				return
			}
			a.agentLoadTurnItems(sessionID, turnID)
		})
		ui.Box(c).Grow(1).Height(1).Shrink(0).Background(tones.CardBorder)
	})
}

func (a *app) renderAgentItemPullStatus(c *ui.Context, args agentItemPullStatusArgs) {
	t, p, tones, tx, sessionID, sv, item, key :=
		args.t, args.p, args.tones, args.tx, args.sessionID, args.sv, args.item, args.key
	if item == nil || !item.detailMeta.DetailTruncated {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	if item.detailMeta.DetailLoading {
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
			a.shell().QueueToast("info", tx.AgentHistoryNeedsServerUpdate(), "")
			return
		}
		item.detailMeta.DetailError = false
		a.agentPullItemDetail(sessionID, item.TurnID, item.ID)
	})
}

func (a *app) renderAgentNoticeBanner(c *ui.Context, p kit.Palette, status, msg string) {
	tone := kit.ResolvePillTone(status, p)
	banner := ui.Row(c).FillWidth().MinHeight(36).Padding(8, 12, 8, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "banner-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0).Selectable()
	})
}

func (a *app) renderCodexMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	hasControlBackend := a.hasControlBackendFor(localServerID)
	binSt := a.currentCodexBinaryState()
	active := kit.BinaryPhaseActive(binSt.Phase)
	if !hasControlBackend || (!binSt.CanInstallManaged && !active) {
		a.renderAgentNoticeBanner(c, p, "warning", tx.CodexStatusMissingBinary())
		return
	}

	tone := kit.ResolvePillTone("warning", p)
	msg := tx.CodexStatusMissingBinary()
	if active {
		msg = msg + " · " + kit.CodexBinStatusSummary(tx, binSt)
	} else if errMsg := kit.CodexBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentproto.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "missing-bin-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0).Selectable()

		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("codex-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).
				Label(tx.CodexBinCancelAction()).
				Disabled(a.agent.binCodex.binaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.cancelCodexBinaryInstallAsync)
			return
		}

		label := tx.CodexBinInstallAction()
		if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
			label = tx.CodexBinRetryAction()
		}
		installBtn := ui.ButtonBase(c.Key("codex-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).
			Label(label).
			Disabled(a.agent.binCodex.binaryReqBusy || active)
		if installBtn.Pressed() {
			installBtn.Background(p.Accent.Alpha(0.85))
			if !a.agentMotionDisabled(c) {
				installBtn.Scale(0.96, 0.96)
			}
		}
		installBtn.Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		installBtn.OnClick(func() {
			a.installCodexBinaryAsync(false)
		})
	})
}

func formatAgentReconnectNotice(tx locales.Messages, sv *agentSessionView) string {
	if sv == nil || sv.hydration.retryNotice == "" {
		return ""
	}
	if sv.hydration.retryAttempt > 0 && sv.hydration.retryMax > 0 {
		return tx.AgentReconnectingProgressFmt(strconv.Itoa(sv.hydration.retryAttempt), strconv.Itoa(sv.hydration.retryMax))
	}
	if _, _, detail, isReconnect := agentchat.ParseReconnectProgress(sv.hydration.retryNotice); isReconnect {
		if detail == "" {
			return tx.AgentReconnectingGeneric()
		}
		return tx.AgentReconnectingDetailFmt(detail)
	}
	return tx.AgentReconnectingDetailFmt(sv.hydration.retryNotice)
}

func summarizeAgentTurnError(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	host, isLocal := extractCodexErrorURLHost(trimmed)
	statusText := extractCodexErrorHTTPStatus(trimmed)
	if statusText != "" && host != "" {
		if isLocal {
			return tx.AgentErrLocalGatewayStatusFmt(statusText, host)
		}
		return tx.AgentErrUpstreamStatusFmt(statusText, host)
	}
	if isLocal && host != "" {
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "connection refused") ||
			strings.Contains(lower, "econnrefused") ||
			strings.Contains(lower, "connect error") ||
			strings.Contains(lower, "error sending request") ||
			strings.Contains(lower, "connection reset") ||
			strings.Contains(lower, "broken pipe") {
			return tx.AgentErrLocalGatewayUnreachableFmt(host)
		}
	}
	return ""
}

func extractCodexErrorURLHost(s string) (host string, isLocal bool) {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, "http://")
	if idx < 0 {
		idx = strings.Index(lower, "https://")
	}
	if idx < 0 {
		return "", false
	}
	rest := s[idx:]
	end := len(rest)
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case ' ', '\t', '\r', '\n', ',', ';', ')', ']', '"', '\'':
			end = i
			i = len(rest)
		}
	}
	rawURL := strings.TrimRight(rest[:end], ".")
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	hn := strings.ToLower(u.Hostname())
	local := hn == "127.0.0.1" || hn == "localhost" || hn == "::1"
	return u.Host, local
}

func extractCodexErrorHTTPStatus(s string) string {
	lower := strings.ToLower(s)
	for _, marker := range []string{"unexpected status ", "status code ", "http status ", "http "} {
		pos := strings.Index(lower, marker)
		if pos < 0 {
			continue
		}
		after := strings.TrimSpace(s[pos+len(marker):])
		if len(after) < 3 || (after[0] != '4' && after[0] != '5') || after[1] < '0' || after[1] > '9' || after[2] < '0' || after[2] > '9' {
			continue
		}
		end := len(after)
		for i := 3; i < len(after); i++ {
			switch after[i] {
			case ':', ',', ';', '\r', '\n', '(':
				end = i
				i = len(after)
			}
		}
		cand := strings.TrimSpace(after[:end])
		if len(cand) > 40 {
			cand = after[:3]
		}
		return cand
	}
	return ""
}

// renderCodexSessionLoading shows the first-load state while session history is
// being hydrated, including which automatic retry attempt is running.
func (a *app) renderAgentSessionLoading(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, sessID string, sv *agentSessionView) {
	label := tx.AgentSessionLoading()
	if sv.hydration.hydrateAttempt > 0 {
		label = tx.AgentSessionLoadingRetryFmt(strconv.Itoa(sv.hydration.hydrateAttempt+1), strconv.Itoa(agentAttachMaxAttempts))
	}
	ui.Column(c.Key("chat-session-loading-"+sessID)).FillWidth().Padding(48, 16, 24, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(20, 20).Center().Children(func() {
			kit.RenderSessionLoadingSprite(c, sessID, 20, c.Theme().Dark, p, a.agentMotionDisabled(c))
		})
		ui.Text(c, label).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
	})
}

func (a *app) renderAgentTurnErrorBanner(c *ui.Context, tones agentTones, p kit.Palette, tx locales.Messages, blk *UIBlock, sessID string, sv *agentSessionView) {
	if sv == nil || sv.turnError == "" {
		return
	}
	tone := kit.ResolvePillTone("error", p)
	summary := summarizeAgentTurnError(tx, sv.turnError)
	if sv.hydration.hydrateError {
		summary = tx.AgentSessionLoadFailed()
	}
	disableMotion := a.agentMotionDisabled(c)
	copied := agentItemCopyState(c, sv, "__turn_error__")
	canRetry := a.agentCanRetryTurnError(blk, sessID, sv)
	verURL := kongproto.ValidateAntigravityVerificationURL(sv.turnErrorActionURL)
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}

	banner := ui.Row(c.Key("turn-error-banner-"+sessID)).FillWidth().MinHeight(36).Padding(8, 10, 8, 12).Gap(10).AlignItems(ui.Start).MinWidth(0)
	if summary == "" {
		banner.AlignItems(ui.Center)
	}
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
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
				ui.Text(c, pathfmt.ShortenHomeInText(sv.turnError)).FontSize(11.5).TextColor(tones.Secondary).MinWidth(0)
			} else {
				ui.Text(c, pathfmt.ShortenHomeInText(sv.turnError)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).MinWidth(0)
			}
			if rawReset := strings.TrimSpace(sv.turnErrorResetAt); rawReset != "" {
				if resetAt, pErr := time.Parse(time.RFC3339, rawReset); pErr == nil {
					if rem := resetAt.Sub(c.Now()); rem > 0 {
						if !c.WindowHidden() {
							if tick := claudeCountdownTickInterval(rem); tick > 0 {
								c.After(tick)
							}
						}
						ui.Text(c, tx.ClaudeRateLimitResetsInFmt(formatAgentWorkDuration(rem.Milliseconds()))).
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
			verifyBtn.OnClick(func() { c.Services().OpenURL(verURL) })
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
		renderTurnCopyButton(c, agentTurnCopyOpts{
			tones: tones, p: p,
			btnKey: "turn-err-copy-" + sessID, swapKey: "turn-err-copy-swap-" + sessID,
			copyLabel: tx.AgentCopyError(), copiedLabel: tx.AgentCopiedError(), textToCopy: sv.turnError,
			copied: copied, disableMotion: disableMotion, sv: sv, itemID: "__turn_error__",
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

func (a *app) claudePoolCooldownResetAt(blk *UIBlock, pv *agentPaneView, now time.Time) (time.Time, string, bool) {
	if a == nil || blk == nil {
		return time.Time{}, "", false
	}
	if a.effectivePaneEngine(blk, pv) != agentproto.EngineClaude {
		return time.Time{}, "", false
	}
	sid := a.blockWorkspaceServerID(blk)
	if sid == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = splitServerEntityID(proj.ID)
		}
	}
	snap, has := a.usage.Limits[sid]
	if !has || len(snap.Accounts) == 0 {
		return time.Time{}, "", false
	}
	effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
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

func (a *app) renderAgentClaudePoolCooldownBanner(c *ui.Context, tones agentTones, p kit.Palette, tx locales.Messages, blk *UIBlock, pv *agentPaneView, sv *agentSessionView) {
	if a == nil || blk == nil {
		return
	}
	// Avoid duplicating the countdown if the turn error banner is already showing a live reset countdown.
	if sv != nil && sv.turnError != "" && strings.TrimSpace(sv.turnErrorResetAt) != "" {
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
	if !c.WindowHidden() {
		if tick := claudeCountdownTickInterval(rem); tick > 0 {
			c.After(tick)
		}
	}
	tone := kit.ResolvePillTone("warning", p)
	disableMotion := a.agentMotionDisabled(c)
	bannerKey := "claude-pool-cooldown-" + firstNonEmptyString(blk.SessionID, blk.ID)
	banner := ui.Row(c.Key(bannerKey)).FillWidth().MinHeight(34).Padding(7, 12).Gap(9).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 17, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-pool-glyph-"+firstNonEmptyString(blk.SessionID, blk.ID), tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, disableMotion)
		ui.Text(c, tx.ClaudePoolCooldownFmt(formatAgentWorkDuration(rem.Milliseconds()))).
			FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(tone.TitleColor).Grow(1).MinWidth(0)
	})
}

type agentTurnSegment struct {
	turnID           string
	userItem         *agentRenderItem
	compactionItem   *agentRenderItem
	notificationItem *agentRenderItem
	traceItems       []*agentRenderItem
	answerItem       *agentRenderItem
	isActive         bool
	isPostAnswerTail bool
}
