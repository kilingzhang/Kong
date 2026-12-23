package usage

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func usageCursorWindowDetails(
	prov kongproto.ProviderKind,
	w kongproto.PoolWindow,
	winCount int,
	tx locales.Messages,
) (string, string) {
	if prov == kongproto.ProviderCursor {
		switch w.ID {
		case "totalPercentUsed":
			if winCount == 1 {
				return tx.UsageLimitsWindowMonthly(), ""
			}
			return tx.UsageLimitsCursorOverall(), tx.UsageLimitsCursorOverallDesc()
		case "autoPercentUsed":
			return tx.UsageLimitsCursorModels(), tx.UsageLimitsCursorModelsDesc()
		case "apiPercentUsed":
			return tx.UsageLimitsCursorOtherModels(), tx.UsageLimitsCursorOtherModelsDesc()
		}
	}
	return usageWindowTitle(w, tx), ""
}

func usageWindowTitle(w kongproto.PoolWindow, tx locales.Messages) string {
	switch w.ID {
	case "autoPercentUsed":
		return tx.UsageLimitsCursorModels()
	case "apiPercentUsed":
		return tx.UsageLimitsCursorOtherModels()
	}
	if w.Spend != nil && w.Spend.Unit == kongproto.SpendUnitUsd {
		return tx.UsageLimitsWindowSpend()
	}
	switch w.PoolKey {
	case "monthly:individual":
		return tx.UsageLimitsWindowCredit()
	}
	if w.Label != "" && (w.Kind == kongproto.LimitWindowOther || strings.Contains(w.Label, "·")) {
		return w.Label
	}
	switch w.Kind {
	case kongproto.LimitWindowWeekly:
		return tx.UsageLimitsWindowWeekly()
	case kongproto.LimitWindowMonthly:
		if w.Label == "Monthly credit limit" {
			return tx.UsageLimitsWindowCredit()
		}
		return tx.UsageLimitsWindowMonthly()
	default:
		return tx.UsageLimitsWindowSession()
	}
}

func usagePaceTextAndColor(pace kongproto.PaceInfo, p kit.Palette, tx locales.Messages) (string, ui.Color) {
	switch pace.Direction {
	case kongproto.PaceAhead:
		return tx.UsageLimitsPaceAhead(), p.Warning
	case kongproto.PaceUnder:
		return tx.UsageLimitsPaceUnder(), p.Success
	default:
		return tx.UsageLimitsPaceOn(), p.Muted
	}
}

func usageCreditsBadgeColors(p kit.Palette, depleted bool) (bg, fg ui.Color) {
	if depleted {
		return p.DangerContainer, p.DangerOnContainer
	}
	return p.SuccessContainer, p.SuccessOnContainer
}

func usageFormatPlanLabel(plan string) string {
	clean := strings.TrimSpace(plan)
	if clean == "" {
		return "—"
	}
	switch strings.ToLower(clean) {
	case "plus":
		return "ChatGPT Plus"
	case "pro":
		return "ChatGPT Pro"
	case "prolite":
		return "ChatGPT Pro Lite"
	case "promax":
		return "ChatGPT Pro Max"
	case "free":
		return "Free"
	case "go":
		return "Go"
	case "team":
		return "Team"
	case "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	case "edu":
		return "Edu"
	case "oauth-personal":
		return "Google Personal"
	case "oauth-business":
		return "Google Cloud"
	default:
		return clean
	}
}

type usagePoolRenderCtx struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	prov    kongproto.ProviderKind
	win     kongproto.PoolWindow
	now     time.Time
	compact bool
}

type usageLimitsEmptyArgs struct {
	t                          *ui.Theme
	p                          kit.Palette
	tx                         locales.Messages
	compact                    bool
	antigravityAuthUnavailable bool
	onlyAPIKey                 bool
	hostErrors                 []string
}

func (u *Controller) renderUsageLimitsEmptyState(c *ui.Context, args usageLimitsEmptyArgs) {
	t, p, tx, compact := args.t, args.p, args.tx, args.compact
	antigravityAuthUnavailable, onlyAPIKey, hostErrors := args.antigravityAuthUnavailable, args.onlyAPIKey, args.hostErrors
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	card := ui.Column(c.Key("usage-limits-empty")).FillWidth().Padding(28, 24).Gap(10).Radius(kit.PhoneCardRadius).
		Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder).AlignItems(ui.Center)
	card.Children(func() {
		kit.UsageIcon.StandardView(c, p.Muted)
		ui.Text(c, tx.UsageLimitsEmptyTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		body := tx.UsageLimitsEmptyBody()
		if antigravityAuthUnavailable {
			body = tx.UsageLimitsAntigravityAuthUnavailable()
		} else if onlyAPIKey {
			body = tx.UsageLimitsApiKeyNote()
		}
		ui.Text(c, body).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(460)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			kit.SettingsButton(c, "usage-limits-switch-cost", p, tx.UsageLimitsSwitchToCost()).OnClick(func() {
				u.selectUsageMetric("cost")
			})
			kit.SettingsButton(c, "usage-limits-hubs", p, tx.UsageHubsMenu()).OnClick(func() {
				u.openUsageLimitSourcesDialog("")
			})
		})
	})
	if len(hostErrors) > 0 {
		ui.Column(c).FillWidth().Margin(12, 0, 0, 0).Padding(10, 12).Radius(10).
			Background(p.WarningContainer).Border(1, p.Warning.Alpha(0.35)).Gap(4).Selectable().Children(func() {
			for _, msg := range hostErrors {
				ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(p.WarningOnContainer)
			}
		})
	}
}

func (u *Controller) renderUsageLimitsRedeemBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	if u.HostData.RedeemErr != "" {
		kit.ApplyCollapseTransition(c, ui.Row(c.Key("usage-redeem-err-banner")).FillWidth().Padding(10, 12).Radius(10).
			Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).AlignItems(ui.Center).Gap(10)).Children(func() {
			ui.Text(c, u.HostData.RedeemErr).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
			cls := ui.ButtonBase(c.Key("usage-redeem-err-close")).Size(22, 22).Radius(6).Center().Label(tx.UsageClose())
			if kit.TouchHover(c, cls) {
				cls.Background(p.Hover)
			}
			cls.Children(func() { kit.CloseIcon.StandardView(c, p.DangerOnContainer) })
			cls.OnClick(func() { u.HostData.RedeemErr = "" })
		})
		return
	}
	if u.HostData.RedeemStatus != "" {
		kit.ApplyCollapseTransition(c, ui.Row(c.Key("usage-redeem-status-banner")).FillWidth().Padding(10, 12).Radius(10).
			Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.35)).AlignItems(ui.Center).Gap(10)).Children(func() {
			ui.Text(c, u.HostData.RedeemStatus).FontSize(kit.FontLabel).TextColor(p.AccentOnContainer).Grow(1).MinWidth(0)
			cls := ui.ButtonBase(c.Key("usage-redeem-status-close")).Size(22, 22).Radius(6).Center().Label(tx.UsageClose())
			if kit.TouchHover(c, cls) {
				cls.Background(p.Hover)
			}
			cls.Children(func() { kit.CloseIcon.StandardView(c, p.AccentOnContainer) })
			cls.OnClick(func() { u.HostData.RedeemStatus = "" })
		})
	}
}

func (u *Controller) renderUsageLimitsSection(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	compact bool,
) {
	pools, loading := u.currentLimitPools()
	now := u.HostData.LimitsNow
	if now.IsZero() {
		now = time.Now()
	}

	targetIDs := u.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		ui.Box(c).FillWidth().Padding(48, 24).Center().Children(func() {
			ui.Text(c, tx.UsageEmptyHosts()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}

	var hostErrors []string
	onlyAPIKey, antigravityAuthUnavailable := false, false
	for _, sid := range targetIDs {
		if e := u.HostData.LimitsErr[sid]; e != "" {
			hostErrors = append(hostErrors, u.host.ServerLabel(sid)+": "+e)
		}
		if snap, ok := u.Limits[sid]; ok {
			for _, acct := range snap.Accounts {
				if acct.UnavailableReason == "apiKey" {
					onlyAPIKey = true
				}
				if acct.Driver == kongproto.ProviderAntigravity && acct.UnavailableReason == "authUnavailable" {
					antigravityAuthUnavailable = true
				}
			}
			for _, se := range snap.SourceErrors {
				if msg := strings.TrimSpace(se); msg != "" {
					hostErrors = append(hostErrors, u.host.ServerLabel(sid)+": "+msg)
				}
			}
		}
	}

	hasWindows := false
	var authErrors []string
	var poolErrors []string
	for _, pool := range pools {
		if len(pool.Windows) > 0 || pool.HasCredits {
			hasWindows = true
		}
		if len(pool.AuthRequired) > 0 {
			authErrors = append(authErrors, usageAuthRequiredText(tx, pool.Driver, pool.AuthRequired))
		}
		for _, msg := range pool.Errors {
			if trimmed := strings.TrimSpace(msg); trimmed != "" {
				poolErrors = append(poolErrors, trimmed)
			}
		}
	}
	allErrors := make([]string, 0, len(authErrors)+len(hostErrors)+len(poolErrors))
	allErrors = append(allErrors, authErrors...)
	allErrors = append(allErrors, hostErrors...)
	allErrors = append(allErrors, poolErrors...)

	if !hasWindows && loading {
		cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
		cardBorderW := usageCardBorderWidth(compact)
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			ui.Box(c).FillWidth().Height(92).Radius(kit.PhoneCardRadius).Background(cardBg).Border(cardBorderW, cardBorder).Center().Children(func() {
				kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, u.host.MotionDisabled(c))
			})
			ui.Box(c).FillWidth().Height(92).Radius(kit.PhoneCardRadius).Background(cardBg).Border(cardBorderW, cardBorder)
		})
		return
	}

	if !hasWindows {
		if antigravityAuthUnavailable && len(poolErrors) == 1 {
			allErrors = append(append([]string(nil), authErrors...), hostErrors...)
		}
		u.renderUsageLimitsEmptyState(c, usageLimitsEmptyArgs{
			t:                          t,
			p:                          p,
			tx:                         tx,
			compact:                    compact,
			antigravityAuthUnavailable: antigravityAuthUnavailable,
			onlyAPIKey:                 onlyAPIKey,
			hostErrors:                 allErrors,
		})
		return
	}

	poolsGap := float32(20)
	if compact {
		poolsGap = 14
	}
	ui.Column(c.Key("usage-limits-pools")).FillWidth().Gap(poolsGap).Children(func() {
		u.renderUsageLimitsRedeemBanner(c, p, tx)
		for _, pool := range pools {
			if len(pool.Windows) == 0 && !pool.HasCredits {
				continue
			}
			prov := pool.Driver
			provColor := usageProviderSeriesColor(t, p, prov)
			ui.Column(c.Key("pool-" + string(prov))).FillWidth().Gap(10).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					usageProviderIcon(prov).StandardView(c, provColor)
					ui.Text(c, usageProviderDisplayName(prov)).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
					ui.Box(c).Grow(1)
					if pool.HasCredits && (len(pool.Accounts) > 1 || len(pool.Windows) == 0) {
						depleted := pool.TotalCreditsBalance == "0" && !pool.CreditsUnlimited
						bg, fg := usageCreditsBadgeColors(p, depleted)
						badgeTxt := tx.UsageLimitsCreditsBadge(pool.TotalCreditsBalance)
						if pool.CreditsUnlimited {
							badgeTxt = tx.UsageLimitsCreditsUnlimitedBadge()
						}
						ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Children(func() {
							ui.Text(c, badgeTxt).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(fg).SingleLine()
						})
					}
					if pool.HasChatGPTSharing {
						btn := ui.ButtonBase(c.Key("pool-chatgpt-usage-"+string(prov))).
							Height(24).Padding(0, 8).Radius(6).Gap(5).AlignItems(ui.Center).
							Label(tx.UsageManageChatGPT())
						if kit.TouchHover(c, btn) {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Text(c, tx.UsageManageChatGPT()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
							kit.ExternalOpenIcon.StandardView(c, p.Muted)
						})
						hostID := ""
						if len(targetIDs) == 1 {
							hostID = targetIDs[0]
						}
						btn.OnClick(func() { u.host.OpenInternalBrowserURL(hostID, "https://chatgpt.com/#settings/Usage") })
					}
				})
				for _, win := range pool.Windows {
					u.renderPoolWindowCard(c, usagePoolRenderCtx{
						t: t, p: p, tx: tx, prov: prov, win: win, now: now, compact: compact,
					}, len(pool.Windows))
				}
			})
		}

		if len(allErrors) > 0 {
			ui.Column(c.Key("usage-limits-errors")).FillWidth().Padding(10, 12).Radius(10).
				Background(p.WarningContainer).Border(1, p.Warning.Alpha(0.35)).Gap(4).Children(func() {
				for _, msg := range allErrors {
					ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(p.WarningOnContainer)
				}
			})
		}
	})
}

func usageAuthRequiredText(tx locales.Messages, prov kongproto.ProviderKind, hosts []string) string {
	name := usageProviderDisplayName(prov)
	if len(hosts) == 1 {
		return tx.UsageLimitsAuthExpiredOne(name, hosts[0])
	}
	return tx.UsageLimitsAuthExpiredMany(name, strings.Join(hosts, ", "))
}

func (u *Controller) renderPoolWindowCard(c *ui.Context, pc usagePoolRenderCtx, winCount int) {
	t, p, tx, prov, win, now, compact := pc.t, pc.p, pc.tx, pc.prov, pc.win, pc.now, pc.compact
	cardBg, cardBorder := usageCardSurface(t.Dark, p, compact)
	card := ui.Column(c.Key("pool-win-"+string(prov)+"-"+win.PoolKey)).FillWidth().
		Padding(14, 16).Gap(12).Radius(kit.PhoneCardRadius).Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder)

	winTitle, winDesc := usageCursorWindowDetails(prov, win, winCount, tx)

	// A monthly spend cap leads with the amount spent. An uncapped account has
	// no percentage, bar or pace to show, so its accounts are listed instead.
	spendShown := win.Spend != nil && strings.TrimSpace(win.Spend.Used) != ""
	spendUnlimited := spendShown && win.Spend.Unlimited

	renderSummary := func() {
		ui.Column(c).MinWidth(168).Shrink(0).Gap(4).Children(func() {
			ui.Text(c, winTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
			if winDesc != "" {
				ui.Text(c, winDesc).FontSize(kit.FontCaption).TextColor(p.Muted).MaxWidth(220)
			}
			if spendShown {
				renderSpendHeadline(c, p, tx, win.Spend)
			} else {
				remStr := fmt.Sprintf("%d", win.RemainingPercent)
				ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
					kit.ApplyNumericRollTransition(c, ui.Text(c, tx.UsageLimitsRemaining(remStr)).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)
				})
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if spendShown && !spendUnlimited {
					ui.Text(c, tx.UsageLimitsRemaining(fmt.Sprintf("%d", win.RemainingPercent))).
						FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
				}
				if spendShown {
					if reached, known := win.Spend.SpendCapReached(); known && reached && !spendUnlimited {
						usageTextBadge(c, p, tx.UsageLimitsSpendReached(), true)
					}
					if spendUnlimited {
						usageTextBadge(c, p, tx.UsageLimitsSpendUnlimited(), false)
					}
				}
				if win.Pace.Valid {
					paceTxt, paceCol := usagePaceTextAndColor(win.Pace, p, tx)
					ui.Text(c, paceTxt).FontSize(kit.FontLabel).TextColor(paceCol).SingleLine()
				}
				if !spendUnlimited && len(win.Segments) > 1 && win.NextRefillAt != "" && win.NextRefillPct > 0 {
					if rt, err := time.Parse(time.RFC3339, win.NextRefillAt); err == nil {
						rem := rt.Sub(now)
						if rem > 0 {
							refillTxt := tx.UsageLimitsNextRefill(fmt.Sprintf("%d", win.NextRefillPct), kongproto.FormatCompactDuration(rem))
							ui.Text(c, refillTxt).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
						}
					}
				}
			})
		})
	}

	renderBar := func() {
		if spendUnlimited {
			u.renderUnlimitedSpendAccounts(c, pc)
			return
		}
		multi := len(win.Segments) > 1
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			for idx, seg := range win.Segments {
				segKey := segmentKey(prov, win.PoolKey, seg, idx)
				u.renderPoolSegment(c, pc, seg, segKey, multi)
			}
		})
	}

	card.Children(func() {
		if compact {
			renderSummary()
			renderBar()
		} else {
			ui.Row(c).FillWidth().Gap(18).AlignItems(ui.Center).Children(func() {
				renderSummary()
				renderBar()
			})
		}
	})
}

// spendAmountSlot marks where the amount goes inside a localized phrase, so a
// language can put its words before or after the amount.
const spendAmountSlot = "\x00"

func usageTextBadge(c *ui.Context, p kit.Palette, text string, alerted bool) {
	bg, fg := usageCreditsBadgeColors(p, alerted)
	ui.Box(c).Padding(2, 6).Radius(4).Background(bg).Children(func() {
		ui.Text(c, text).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
	})
}

// renderSpendHeadline leads a spend cap with the amount spent in its unit. The
// cap, or the word "spent" for an account without one, sits beside it quietly.
func renderSpendHeadline(c *ui.Context, p kit.Palette, tx locales.Messages, spend *kongproto.SpendCap) {
	used := kit.SpendFigureText(spend.Unit, spend.Used)
	phrase := tx.UsageLimitsSpendSpent(spendAmountSlot)
	if spend.HasCap() {
		phrase = tx.UsageLimitsSpendOfCap(spendAmountSlot, kit.SpendFigureText(spend.Unit, spend.Limit))
	}
	before, after, _ := strings.Cut(phrase, spendAmountSlot)
	before, after = strings.TrimSpace(before), strings.TrimSpace(after)
	// Credits are named after their figure, as each language of the app writes them.
	if word := kit.SpendUnitWord(tx, spend.Unit); word != "" {
		after = strings.TrimSpace(word + " " + after)
	}
	ui.Row(c).Gap(6).AlignItems(ui.Baseline).Children(func() {
		if before != "" {
			ui.Text(c, before).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine()
		}
		kit.ApplyNumericRollTransition(c, ui.Text(c, used).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine(), false)
		if after != "" {
			ui.Text(c, after).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
		}
	})
}

// segmentKey identifies one account's segment of a pooled window across renders.
func segmentKey(prov kongproto.ProviderKind, poolKey string, seg kongproto.PoolSegment, idx int) string {
	return string(prov) + "|" + poolKey + "|" + seg.AccountKey + "|" + fmt.Sprintf("%d", idx)
}

func (u *Controller) segmentDisplayName(seg kongproto.PoolSegment) string {
	if seg.Email == "" {
		if len(seg.ServerLabels) > 0 {
			return strings.Join(seg.ServerLabels, ", ")
		}
		return seg.ServerLabel
	}
	if u.RevealedEmails[seg.Email] {
		return seg.Email
	}
	return kongproto.MaskEmail(seg.Email)
}

// segmentValueText is the figure shown for one account inside a window: its
// spend for a spend cap, and its remaining percentage otherwise.
func segmentValueText(tx locales.Messages, seg kongproto.PoolSegment) string {
	if seg.Spend != nil && strings.TrimSpace(seg.Spend.Used) != "" {
		return kit.SpendAmountText(tx, seg.Spend.Unit, seg.Spend.Used)
	}
	return fmt.Sprintf("%d%%", seg.RemainingPercent)
}

func (u *Controller) toggleSegmentPopover(segKey string) {
	if u.LimitPopoverOpen && u.ActiveSegKey == segKey {
		u.LimitPopoverOpen = false
		u.ActiveSegKey = ""
		return
	}
	u.ActiveSegKey = segKey
	u.LimitPopoverOpen = true
}

// renderUnlimitedSpendAccounts lists each account's spend in place of the bar.
// An uncapped account has no percentage to draw, and the rows keep the account
// details reachable.
func (u *Controller) renderUnlimitedSpendAccounts(c *ui.Context, pc usagePoolRenderCtx) {
	ui.Column(c.Key("pool-spend-" + string(pc.prov) + "-" + pc.win.PoolKey)).Grow(1).MinWidth(0).Gap(6).Children(func() {
		for idx, seg := range pc.win.Segments {
			segKey := segmentKey(pc.prov, pc.win.PoolKey, seg, idx)
			u.renderUnlimitedSpendAccountRow(c, pc, seg, segKey)
		}
	})
}

func (u *Controller) renderUnlimitedSpendAccountRow(c *ui.Context, pc usagePoolRenderCtx, seg kongproto.PoolSegment, segKey string) {
	p := pc.p
	isActive := u.LimitPopoverOpen && u.ActiveSegKey == segKey
	btn := ui.ButtonBase(c.Key("seg-" + segKey)).FillWidth().Height(32).Radius(8).
		Label(u.segmentDisplayName(seg) + " " + segmentValueText(pc.tx, seg))
	borderCol := p.Border
	if kit.TouchHover(c, btn) || isActive {
		borderCol = p.BorderStrong
	}
	btn.Background(p.SurfaceSubtle).Border(1, borderCol)
	btn.Children(func() {
		ui.Row(c).Fill().Padding(0, 10).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, u.segmentDisplayName(seg)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			ui.Text(c, segmentValueText(pc.tx, seg)).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
		})
	})
	btn.OnClick(func() { u.toggleSegmentPopover(segKey) })
	if isActive {
		u.renderPoolSegmentPopover(c, btn, pc, seg, segKey)
	}
}

type poolSegmentFillArgs struct {
	barColor    ui.Color
	fillAlpha   float32
	animRemFrac float32
	seg         kongproto.PoolSegment
	paceLineCol ui.Color
}

func paintPoolSegmentFill(pt *ui.Painter, r ui.Rect, args poolSegmentFillArgs) {
	if r.W <= 2 || r.H <= 2 {
		return
	}
	barColor, fillAlpha, animRemFrac, seg, paceLineCol :=
		args.barColor, args.fillAlpha, args.animRemFrac, args.seg, args.paceLineCol
	remFrac := max(float32(0), min(float32(1), animRemFrac))
	fillW := r.W * remFrac

	pacePct := -1
	if seg.Pace.Valid && r.W >= 24 {
		pacePct = seg.Pace.PaceRemainingPercent
	}
	paceX := float32(-1)
	if pacePct >= 0 {
		paceX = r.X + r.W*(float32(pacePct)/100.0)
		paceX = max(r.X+4, min(r.X+r.W-4, paceX))
	}

	paintFillRect := func(rect ui.Rect, col ui.Color) {
		if rect.W <= 0 {
			return
		}
		if paceX < 0 {
			pt.Fill(rect, col, 0)
			return
		}
		gapLeft := paceX - 3
		gapRight := paceX + 3
		if rect.X < gapLeft {
			w := min(rect.X+rect.W, gapLeft) - rect.X
			if w > 0 {
				pt.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: w, H: rect.H}, col, 0)
			}
		}
		if rect.X+rect.W > gapRight {
			sx := max(rect.X, gapRight)
			w := rect.X + rect.W - sx
			if w > 0 {
				pt.Fill(ui.Rect{X: sx, Y: rect.Y, W: w, H: rect.H}, col, 0)
			}
		}
	}

	if seg.RemainingPercent == 0 && seg.RefillPercent > 0 {
		hatchCol := barColor.Alpha(0.14)
		pt.Clip(r, 8, func() {
			for hx := r.X - r.H; hx < r.X+r.W+r.H; hx += 8 {
				path := (&ui.Path{}).MoveTo(hx, r.Y+r.H).LineTo(hx+r.H, r.Y)
				pt.StrokePath(path, 2.5, hatchCol)
			}
		})
	}

	if fillW > 0 {
		paintFillRect(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barColor.Alpha(fillAlpha))
	}

	if paceX >= 0 {
		// Solid ticks at the edges and a faint guide between them, so the
		// marker stays readable without striking through the account label
		// drawn across the bar.
		if guideH := r.H - 12; guideH > 0 {
			pt.Fill(ui.Rect{X: paceX - 1, Y: r.Y + 6, W: 2, H: guideH}, paceLineCol.Alpha(0.26), 0)
		}
		pt.Fill(ui.Rect{X: paceX - 1, Y: r.Y + 1, W: 2, H: 5}, paceLineCol.Alpha(0.82), 1)
		pt.Fill(ui.Rect{X: paceX - 1, Y: r.Y + r.H - 6, W: 2, H: 5}, paceLineCol.Alpha(0.82), 1)
	}
}

func (u *Controller) renderPoolSegmentBadgesAndContent(c *ui.Context, pc usagePoolRenderCtx, seg kongproto.PoolSegment, creditsBadgeTxt string, trackBg ui.Color, multi, stackedSeg bool) {
	p, now := pc.p, pc.now
	nameText := u.segmentDisplayName(seg)
	renderBadges := func() {
		if creditsBadgeTxt != "" {
			bg, fg := usageCreditsBadgeColors(p, kongproto.IsDepletedCredits(seg.Credits))
			ui.Box(c).Padding(2, 6).Radius(4).Background(bg).Children(func() {
				ui.Text(c, creditsBadgeTxt).
					FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(fg).SingleLine()
			})
		}
		if seg.ResetCredits != nil && seg.ResetCredits.AvailableCount > 0 {
			ui.Box(c).Padding(2, 5).Radius(4).Background(p.AccentContainer).Children(func() {
				ui.Text(c, fmt.Sprintf("↻%d", seg.ResetCredits.AvailableCount)).
					FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.AccentOnContainer).SingleLine()
			})
		}
		if seg.ResetsAt != "" {
			if rt, err := time.Parse(time.RFC3339, seg.ResetsAt); err == nil {
				rem := rt.Sub(now)
				durTxt := kongproto.FormatCompactDuration(rem)
				if rem <= 0 {
					durTxt = "0m"
				}
				ui.Box(c).Padding(2, 5).Radius(4).Background(trackBg.Alpha(0.88)).Children(func() {
					ui.Text(c, "↻ "+durTxt).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
				})
			}
		}
	}
	if stackedSeg {
		ui.Column(c).Fill().Padding(6, 10).Gap(4).Justify(ui.Center).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, nameText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if multi {
					ui.Text(c, segmentValueText(pc.tx, seg)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
				}
			})
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(renderBadges)
		})
		return
	}
	ui.Row(c).Fill().Padding(0, 10).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			ui.Text(c, nameText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1)
			if multi {
				ui.Text(c, segmentValueText(pc.tx, seg)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(renderBadges)
	})
}

func (u *Controller) renderPoolSegmentPopover(c *ui.Context, btn ui.Element, pc usagePoolRenderCtx, seg kongproto.PoolSegment, segKey string) {
	t, p, tx, prov, win, now := pc.t, pc.p, pc.tx, pc.prov, pc.win, pc.now
	popBg, popBorder := u.host.PopoverSurface(t, p)
	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{Key: "usage-limit-sheet-" + segKey, Open: &u.LimitPopoverOpen, Title: usageWindowTitle(win, tx),
		SheetBg: popBg, BorderCol: popBorder}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(286).Padding(12, 14).Gap(8).Radius(10).
				Background(popBg).Border(1, popBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24))
		}
		ui.Column(c).FillWidth().Gap(7).Children(func() {
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Text(c, usageWindowTitle(win, tx)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
				// The compatibility percentage of an uncapped account is not a figure to show.
				headerValue := tx.UsageLimitsRemaining(fmt.Sprintf("%d", seg.RemainingPercent))
				if seg.Spend != nil && !seg.Spend.HasCap() {
					headerValue = segmentValueText(tx, seg)
				}
				ui.Text(c, headerValue).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text)
			})
			detailRow := func(label, value string) {
				ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, label).FontSize(kit.FontLabel).TextColor(p.Muted)
					ui.Text(c, value).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				})
			}
			if seg.Email != "" {
				shownEmail := kongproto.MaskEmail(seg.Email)
				if u.RevealedEmails[seg.Email] {
					shownEmail = seg.Email
				}
				emailBtn := ui.ButtonBase(c.Key("reveal-email-"+segKey)).FillWidth().Padding(4, 6).Radius(6).
					Tooltip(tx.UsageLimitsRevealEmail()).Label(tx.UsageLimitsAccountLabel())
				if kit.TouchHover(c, emailBtn) {
					emailBtn.Background(p.Hover)
				}
				emailBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, tx.UsageLimitsAccountLabel()).FontSize(kit.FontLabel).TextColor(p.Muted)
						ui.Text(c, shownEmail).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine()
					})
				})
				emailBtn.OnClick(func() {
					u.RevealedEmails[seg.Email] = !u.RevealedEmails[seg.Email]
				})
			}
			hostVal := seg.ServerLabel
			if len(seg.ServerLabels) > 0 {
				hostVal = strings.Join(seg.ServerLabels, ", ")
			}
			detailRow(tx.UsageLimitsHostLabel(), hostVal)
			if seg.SourceLabel != "" {
				detailRow(tx.UsageLimitsViaLabel(), seg.SourceLabel)
			}
			planVal := seg.PlanType
			if planVal == "" {
				planVal = seg.AuthMode
			}
			detailRow(tx.UsageLimitsPlanLabel(), usageFormatPlanLabel(planVal))
			if seg.ResetsAt != "" {
				countdown := usageResetCountdownText(seg.ResetsAt, now, tx)
				exact := usageFormatDateTimeShort(seg.ResetsAt, tx)
				val := exact
				if countdown != "" {
					val = countdown + " · " + exact
				}
				detailRow(tx.UsageLimitsResetsLabel(), val)
			}
			if seg.Pace.Valid {
				paceTxt, _ := usagePaceTextAndColor(seg.Pace, p, tx)
				detailRow(tx.UsageLimitsEvenPaceLabel(), fmt.Sprintf("%d%% · %s", seg.Pace.PaceRemainingPercent, paceTxt))
			}
			if seg.Spend != nil {
				detailRow(tx.UsageLimitsSpendUsedLabel(), kit.SpendAmountText(tx, seg.Spend.Unit, seg.Spend.Used))
				limitVal := tx.UsageLimitsSpendUnlimited()
				if seg.Spend.HasCap() {
					limitVal = kit.SpendAmountText(tx, seg.Spend.Unit, seg.Spend.Limit)
				}
				detailRow(tx.UsageLimitsSpendLimitLabel(), limitVal)
			}
			if kongproto.HasDisplayableCredits(seg.Credits) {
				val := kongproto.FormatCreditsBalance(seg.Credits.Balance)
				if seg.Credits.Unlimited {
					val = tx.UsageLimitsCreditsUnlimited()
				}
				detailRow(tx.UsageLimitsCreditsLabel(), val)
			}
			if seg.ResetCredits != nil {
				detailRow(tx.UsageLimitsResetCredits(), fmt.Sprintf("%d", seg.ResetCredits.AvailableCount))
				if seg.ResetCredits.AvailableCount > 0 && seg.Redeemable {
					renderedOpt := false
					if len(seg.ResetCredits.Options) > 0 {
						ui.Column(c).FillWidth().Gap(6).Margin(2, 0, 0, 0).Children(func() {
							for _, opt := range seg.ResetCredits.Options {
								if opt.AvailableCount <= 0 {
									continue
								}
								renderedOpt = true
								optCopy := opt
								segCopy := seg
								lbl := optCopy.Label
								if lbl == "" {
									lbl = optCopy.CreditID
								}
								redeemHost := segCopy.RedeemServerID
								if redeemHost == "" {
									redeemHost = segCopy.ServerID
								}
								btnLabel := tx.UsageLimitsRedeemLeft(lbl, optCopy.AvailableCount)
								kit.SettingsButton(c, "usage-redeem-"+segKey+"-"+optCopy.CreditID, p, btnLabel).
									FillWidth().Disabled(u.HostData.RedeemBusy).OnClick(func() {
									u.LimitPopoverOpen = false
									u.openUsageRedeemDialog(redeemHost, prov, segCopy, &optCopy)
								})
							}
						})
					}
					if !renderedOpt {
						segCopy := seg
						redeemHost := segCopy.RedeemServerID
						if redeemHost == "" {
							redeemHost = segCopy.ServerID
						}
						ui.Box(c).FillWidth().Margin(2, 0, 0, 0).Children(func() {
							kit.SettingsButton(c, "usage-redeem-"+segKey, p, tx.UsageLimitsUseReset()).
								FillWidth().Disabled(u.HostData.RedeemBusy).OnClick(func() {
								u.LimitPopoverOpen = false
								u.openUsageRedeemDialog(redeemHost, prov, segCopy, nil)
							})
						})
					}
				}
			}
		})
	})
}

func (u *Controller) renderPoolSegment(c *ui.Context, pc usagePoolRenderCtx, seg kongproto.PoolSegment, segKey string, multi bool) {
	t, p, tx, prov := pc.t, pc.p, pc.tx, pc.prov
	if seg.ZeroSpendCap {
		ui.Box(c.Key("seg-"+segKey)).Grow(1).MinWidth(0).Height(32).Radius(8).
			Border(1, p.BorderStrong).Center().Children(func() {
			ui.Text(c, tx.UsageLimitsZeroCap()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
		})
		return
	}

	barColor := usageProviderSeriesColor(t, p, prov)
	if prov == kongproto.ProviderCodex {
		barColor = p.Accent
	}
	fillAlpha := float32(0.24)
	if !t.Dark {
		fillAlpha = 0.22
	}
	if multi {
		fillAlpha = 0.28
	}

	var creditsBadgeTxt string
	if kongproto.HasDisplayableCredits(seg.Credits) {
		if seg.Credits.Unlimited {
			creditsBadgeTxt = tx.UsageLimitsCreditsUnlimitedBadge()
		} else if multi {
			creditsBadgeTxt = tx.UsageLimitsCreditsBadgeCompact(kongproto.FormatCreditsBalance(seg.Credits.Balance))
		} else {
			creditsBadgeTxt = tx.UsageLimitsCreditsBadge(kongproto.FormatCreditsBalance(seg.Credits.Balance))
		}
	}
	labelParts := []string{u.segmentDisplayName(seg), segmentValueText(pc.tx, seg)}
	if creditsBadgeTxt != "" {
		labelParts = append(labelParts, creditsBadgeTxt)
	}

	isActive := u.LimitPopoverOpen && u.ActiveSegKey == segKey
	stackedSeg := u.host.Viewport().IsCompact()
	segH := float32(32)
	if stackedSeg {
		segH = 54
	}
	btn := ui.ButtonBase(c.Key("seg-" + segKey)).Grow(1).MinWidth(0).Height(segH).Radius(8).Clip().
		Label(strings.Join(labelParts, " "))
	trackBg := p.SurfaceSubtle
	borderCol := p.Border
	if kit.TouchHover(c, btn) || isActive {
		borderCol = p.BorderStrong
	}
	btn.Background(trackBg).Border(1, borderCol)
	targetRemFrac := float32(max(0, min(100, seg.RemainingPercent))) / 100.0
	var animRemFrac float32
	if u.host.MotionDisabled(c) {
		animRemFrac = btn.Jump("fill-frac", targetRemFrac)
	} else {
		animRemFrac = btn.AnimateTo("fill-frac", targetRemFrac, kit.MotionControlAnim(u.host.MotionMode()))
	}

	btn.Draw(func(pt *ui.Painter, r ui.Rect) {
		paintPoolSegmentFill(pt, r, poolSegmentFillArgs{
			barColor:    barColor,
			fillAlpha:   fillAlpha,
			animRemFrac: animRemFrac,
			seg:         seg,
			paceLineCol: p.Text,
		})
	})

	btn.Children(func() {
		u.renderPoolSegmentBadgesAndContent(c, pc, seg, creditsBadgeTxt, trackBg, multi, stackedSeg)
	})

	btn.OnClick(func() { u.toggleSegmentPopover(segKey) })

	if isActive {
		u.renderPoolSegmentPopover(c, btn, pc, seg, segKey)
	}
}
