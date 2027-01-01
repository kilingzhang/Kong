package usage

import (
	"cmp"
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
	if strings.Contains(w.Label, "·") {
		return usageWindowLabel(w.Label, tx)
	}
	if w.Spend != nil && w.Spend.Unit == kongproto.SpendUnitUsd {
		return tx.UsageLimitsWindowSpend()
	}
	switch w.PoolKey {
	case "monthly:individual":
		return tx.UsageLimitsWindowCredit()
	}
	if w.Label != "" && w.Kind == kongproto.LimitWindowOther {
		return usageWindowLabel(w.Label, tx)
	}
	switch w.Kind {
	case kongproto.LimitWindowDaily:
		return tx.UsageLimitsWindowDaily()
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

// usageWindowLabel puts the time spans of a window's own label, such as
// "Weekly · Fable" or "API · Monthly", in the user's language.
func usageWindowLabel(label string, tx locales.Messages) string {
	parts := strings.Split(label, " · ")
	for i, part := range parts {
		switch part {
		case "Session":
			parts[i] = tx.UsageLimitsWindowSession()
		case "Daily":
			parts[i] = tx.UsageLimitsWindowDaily()
		case "Weekly":
			parts[i] = tx.UsageLimitsWindowWeekly()
		case "Monthly":
			parts[i] = tx.UsageLimitsWindowMonthly()
		case "Credits":
			parts[i] = tx.UsageLimitsCreditsLabel()
		}
	}
	return strings.Join(parts, " · ")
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
	t     *ui.Theme
	p     kit.Palette
	tx    locales.Messages
	prov  kongproto.ProviderKind
	win   kongproto.PoolWindow
	now   time.Time
	about string // what the limit covers, when its name does not say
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
		kit.RenderEmptyMark(c, p)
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
		ui.Column(c).FillWidth().Padding(48, 24).Center().Gap(12).Children(func() {
			kit.RenderEmptyMark(c, p)
			ui.Text(c, tx.UsageEmptyHosts()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}

	var hostErrors []string
	onlyAPIKey, antigravityAuthUnavailable := false, false
	hiddenProviders := u.usageHiddenProvidersSet()
	for _, sid := range targetIDs {
		if e := u.HostData.LimitsErr[sid]; e != "" {
			hostErrors = append(hostErrors, u.host.ServerLabel(sid)+": "+e)
		}
		if snap, ok := u.Limits[sid]; ok {
			for _, acct := range snap.Accounts {
				if hiddenProviders[acct.Driver] {
					continue
				}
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
		ui.Box(c).FillWidth().Height(160).Radius(kit.PhoneCardRadius).Background(cardBg).Border(usageCardBorderWidth(compact), cardBorder).Center().Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, u.host.MotionDisabled(c))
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

	lc := limitCardCtx{t: t, p: p, tx: tx, now: now, compact: compact, sites: len(targetIDs)}
	if len(targetIDs) == 1 {
		lc.browser = targetIDs[0]
	}
	ui.Column(c.Key("usage-limits-pools")).FillWidth().Gap(13).Children(func() {
		u.renderUsageLimitsRedeemBanner(c, p, tx)
		u.renderLimitCards(c, lc, usageLimitCards(pools))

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
	name := kit.ProviderDisplayName(prov)
	if len(hosts) == 1 {
		return tx.UsageLimitsAuthExpiredOne(name, hosts[0])
	}
	return tx.UsageLimitsAuthExpiredMany(name, strings.Join(hosts, ", "))
}

// segmentKey identifies one account's segment of a pooled window across renders.
func segmentKey(prov kongproto.ProviderKind, poolKey string, seg kongproto.PoolSegment, idx int) string {
	return string(prov) + "|" + poolKey + "|" + seg.AccountKey + "|" + fmt.Sprintf("%d", idx)
}

func (u *Controller) segmentDisplayName(seg kongproto.PoolSegment) string {
	if name := u.segmentAccountName(seg); name != "" {
		return name
	}
	if len(seg.ServerLabels) > 0 {
		return strings.Join(seg.ServerLabels, ", ")
	}
	return seg.ServerLabel
}

// segmentAccountName is the email or the name of an account, empty when it has
// none. An email stays masked until it is clicked.
func (u *Controller) segmentAccountName(seg kongproto.PoolSegment) string {
	name := cmp.Or(seg.Email, seg.AccountName)
	if kongproto.ValidEmailAddress(name) == "" || u.RevealedEmails[name] {
		return name
	}
	return kongproto.MaskEmail(name)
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

func (u *Controller) renderPoolSegmentPopover(c *ui.Context, btn ui.Element, pc usagePoolRenderCtx, seg kongproto.PoolSegment, segKey string) {
	t, p, tx, prov, win, now := pc.t, pc.p, pc.tx, pc.prov, pc.win, pc.now
	popBg, popBorder := u.host.PopoverSurface(t, p)
	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{Key: "usage-limit-sheet-" + segKey, Open: &u.LimitPopoverOpen, Title: usageWindowTitle(win, tx),
		SheetBg: popBg, BorderCol: popBorder}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(320).Padding(12, 14).Gap(8).Radius(10).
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
			if pc.about != "" {
				ui.Text(c, pc.about).FontSize(kit.FontLabel).TextColor(p.Muted)
			}
			detailRow := func(label, value string) {
				ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, label).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
					ui.Text(c, value).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
			}
			email := kongproto.ValidEmailAddress(cmp.Or(seg.Email, seg.AccountName))
			if email == "" && seg.AccountName != "" {
				detailRow(tx.UsageLimitsAccountLabel(), seg.AccountName)
			}
			if email != "" {
				emailBtn := ui.ButtonBase(c.Key("reveal-email-"+segKey)).AlignSelf(ui.Stretch).Padding(4, 6).Margin(-4, -6).Radius(6).
					Tooltip(tx.UsageLimitsRevealEmail()).Label(tx.UsageLimitsAccountLabel())
				if kit.TouchHover(c, emailBtn) {
					emailBtn.Background(p.Hover)
				}
				emailBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, tx.UsageLimitsAccountLabel()).FontSize(kit.FontLabel).TextColor(p.Muted)
						ui.Text(c, u.segmentAccountName(seg)).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine()
					})
				})
				emailBtn.OnClick(func() {
					u.RevealedEmails[email] = !u.RevealedEmails[email]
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
			if len(win.Segments) > 1 {
				detailRow(tx.UsageLimitsTogether(len(win.Segments)), poolSummary(tx, win, now))
			}
			if kongproto.HasDisplayableCredits(seg.Credits) {
				label, val := tx.UsageLimitsCreditsLabel(), kongproto.FormatCreditsBalance(seg.Credits.Balance)
				if seg.Credits.Unit == kongproto.SpendUnitUsd {
					label, val = tx.UsageLimitsBalanceLabel(), kit.SpendFigureText(seg.Credits.Unit, seg.Credits.Balance)
				}
				if seg.Credits.Unlimited {
					val = tx.UsageLimitsCreditsUnlimited()
				}
				detailRow(label, val)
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
