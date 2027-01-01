package usage

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func usagePaceText(pace kongproto.PaceInfo, tx locales.Messages) string {
	switch pace.Direction {
	case kongproto.PaceAhead:
		return tx.UsageLimitsPaceAhead()
	case kongproto.PaceUnder:
		return tx.UsageLimitsPaceUnder()
	}
	return tx.UsageLimitsPaceOn()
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

// limitsTime is the moment the page tells how long it is until a limit starts
// over.
func (u *Controller) limitsTime() time.Time {
	if u.HostData.LimitsNow.IsZero() {
		return time.Now().Truncate(time.Minute)
	}
	return u.HostData.LimitsNow
}

type limitsKind int

const (
	limitsNoDevices limitsKind = iota
	limitsLoading
	limitsNone
	limitsCards
)

// limitsState is what the tab of the limits shows.
type limitsState struct {
	kind    limitsKind
	cards   []limitCard
	why     string // there are none
	errors  []string
	now     time.Time
	sites   int    // devices the page shows
	browser string // the device whose browser opens the provider's page
}

func (pg page) limitsState() limitsState {
	u, tx := pg.Controller, pg.tx
	ids := u.usageSelectedHostIDs()
	st := limitsState{now: u.limitsTime(), sites: len(ids), why: tx.UsageLimitsEmptyBody()}
	switch len(ids) {
	case 0:
		return st
	case 1:
		st.browser = ids[0]
	}
	var hosts, auth, others []string
	noSignIn := false // Antigravity's cannot be read
	hidden := u.usageHiddenProvidersSet()
	for _, sid := range ids {
		if e := u.HostData.LimitsErr[sid]; e != "" {
			hosts = append(hosts, u.host.ServerLabel(sid)+": "+e)
		}
		snap, ok := u.Limits[sid]
		if !ok {
			continue
		}
		for _, acct := range snap.Accounts {
			switch {
			case hidden[acct.Driver]:
			case acct.Driver == kongproto.ProviderAntigravity && acct.UnavailableReason == "authUnavailable":
				noSignIn = true
			case acct.UnavailableReason == "apiKey":
				st.why = tx.UsageLimitsApiKeyNote()
			}
		}
		for _, e := range snap.SourceErrors {
			if e = strings.TrimSpace(e); e != "" {
				hosts = append(hosts, u.host.ServerLabel(sid)+": "+e)
			}
		}
	}
	if noSignIn {
		st.why = tx.UsageLimitsAntigravityAuthUnavailable()
	}
	pools, loading := u.currentLimitPools()
	some := false
	for _, pool := range pools {
		some = some || len(pool.Windows) > 0 || pool.HasCredits
		if len(pool.AuthRequired) > 0 {
			auth = append(auth, usageAuthRequiredText(tx, pool.Driver, pool.AuthRequired))
		}
		for _, e := range pool.Errors {
			if e = strings.TrimSpace(e); e != "" {
				others = append(others, e)
			}
		}
	}
	switch {
	case some:
		st.kind, st.cards = limitsCards, usageLimitCards(pools)
	case loading:
		st.kind = limitsLoading
	default:
		st.kind = limitsNone
		if noSignIn && len(others) == 1 {
			others = nil // the words over it say the same
		}
	}
	st.errors = slices.Concat(auth, hosts, others)
	return st
}

// limits shows what is left of every account.
func (pg page) limits() {
	u, p := pg.Controller, pg.p
	state := live.Memo(pg.limitsState)
	live.From(func() limitsKind { return state().kind }, func(kind limitsKind) {
		switch kind {
		case limitsNoDevices:
			pg.noDevices()
		case limitsLoading:
			ui.Box().Style(pg.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Height(160), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				kit.RenderPixelOrbitSpinner(16, pg.t.Dark, p, kit.MotionContextDisabled())
			})
		case limitsNone:
			ui.Column().Key("usage-limits-empty").Style(pg.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Padding(28, 24), s.Gap(10), s.Align(s.Center)).Children(func() {
				kit.RenderEmptyMark(p)
				ui.Text(pg.tx.UsageLimitsEmptyTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(live.Of(func() string { return state().why })).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(460))
				kit.SettingsButton("usage-limits-switch-cost", p, pg.tx.UsageLimitsSwitchToCost()).OnClick(func() { u.selectUsageMetric("cost") })
			})
			pg.limitErrors(state, s.Margin(12, 0, 0, 0))
		case limitsCards:
			ui.Column().Key("usage-limits-pools").Style(s.Width(s.Fill), s.Gap(13)).Children(func() {
				pg.redeemNews()
				pg.limitCards(state)
				pg.limitErrors(state)
			})
		}
	})
}

func (pg page) limitErrors(state func() limitsState, look ...s.Attr) {
	p := pg.p
	live.From(func() []string { return state().errors }, func(errors []string) {
		if len(errors) == 0 {
			return
		}
		ui.Column().Key("usage-limits-errors").Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Background(p.WarningContainer), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Gap(4)).Style(look...).Selectable().Children(func() {
			for _, e := range errors {
				ui.Text(e).Style(s.FontSize(kit.FontLabel), s.TextColor(p.WarningOnContainer))
			}
		})
	})
}

// redeemNews says what came of a reset that was used, until it is put away.
func (pg page) redeemNews() {
	p, data := pg.p, &pg.HostData
	news := func(key string, text *string, ground, line, ink s.Color, shows func() bool) {
		live.Each(func() []string {
			if *text == "" || !shows() {
				return nil
			}
			return []string{*text}
		}, func(string) string { return key }, func(_ string, now func() string) {
			kit.ApplyCollapseTransition(ui.Row().Key(key+"-banner").Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Background(ground), s.BorderWidth(1), s.BorderColor(line.Alpha(0.35)), s.Align(s.Center), s.Gap(10))).Children(func() {
				ui.Text(now).Style(s.FontSize(kit.FontLabel), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).Selectable()
				ui.ButtonBase().Key(key+"-close").Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), kit.Hovered(s.Background(p.Hover))).
					Label(pg.tx.UsageClose()).OnClick(func() { *text = "" }).Children(func() { kit.CloseIcon.StandardView(ink) })
			})
		})
	}
	news("usage-redeem-err", &data.RedeemErr, p.DangerContainer, p.Danger, p.DangerOnContainer, func() bool { return true })
	news("usage-redeem-status", &data.RedeemStatus, p.AccentContainer, p.Accent, p.AccentOnContainer, func() bool { return data.RedeemErr == "" })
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
	return cmp.Or(u.segmentAccountName(seg), segmentHosts(seg))
}

// segmentHosts are the devices an account was found on.
func segmentHosts(seg kongproto.PoolSegment) string {
	return cmp.Or(strings.Join(seg.ServerLabels, ", "), seg.ServerLabel)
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

// limitDetail is a line of a limit's details.
type limitDetail struct{ label, value string }

// limitDetails are all there is to say about a limit but the account's email.
func limitDetails(tx locales.Messages, line limitLine, now time.Time) (out []limitDetail) {
	seg, win := line.seg, line.win
	add := func(label, value string) { out = append(out, limitDetail{label, value}) }
	if seg.AccountName != "" && limitEmail(seg) == "" {
		add(tx.UsageLimitsAccountLabel(), seg.AccountName)
	}
	add(tx.UsageLimitsHostLabel(), segmentHosts(seg))
	if seg.SourceLabel != "" {
		add(tx.UsageLimitsViaLabel(), seg.SourceLabel)
	}
	add(tx.UsageLimitsPlanLabel(), usageFormatPlanLabel(cmp.Or(seg.PlanType, seg.AuthMode)))
	if seg.ResetsAt != "" {
		at := usageFormatDateTimeShort(seg.ResetsAt, tx)
		if in := usageResetCountdownText(seg.ResetsAt, now, tx); in != "" {
			at = in + " · " + at
		}
		add(tx.UsageLimitsResetsLabel(), at)
	}
	if seg.Pace.Valid {
		add(tx.UsageLimitsEvenPaceLabel(), fmt.Sprintf("%d%% · %s", seg.Pace.PaceRemainingPercent, usagePaceText(seg.Pace, tx)))
	}
	if seg.Spend != nil {
		add(tx.UsageLimitsSpendUsedLabel(), kit.SpendAmountText(tx, seg.Spend.Unit, seg.Spend.Used))
		most := tx.UsageLimitsSpendUnlimited()
		if seg.Spend.HasCap() {
			most = kit.SpendAmountText(tx, seg.Spend.Unit, seg.Spend.Limit)
		}
		add(tx.UsageLimitsSpendLimitLabel(), most)
	}
	if len(win.Segments) > 1 {
		add(tx.UsageLimitsTogether(len(win.Segments)), poolSummary(tx, win, now))
	}
	if kongproto.HasDisplayableCredits(seg.Credits) {
		add(limitCredits(tx, seg.Credits))
	}
	if seg.ResetCredits != nil {
		add(tx.UsageLimitsResetCredits(), fmt.Sprintf("%d", seg.ResetCredits.AvailableCount))
	}
	return out
}

func limitEmail(seg kongproto.PoolSegment) string {
	return kongproto.ValidEmailAddress(cmp.Or(seg.Email, seg.AccountName))
}

// limitReset is a reset the user can have for an account.
type limitReset struct {
	key, label string
	option     *kongproto.ResetCreditOption // of several kinds, nil for the only one
}

func limitResets(tx locales.Messages, seg kongproto.PoolSegment) []limitReset {
	if seg.ResetCredits == nil || seg.ResetCredits.AvailableCount <= 0 || !seg.Redeemable {
		return nil
	}
	var out []limitReset
	for _, opt := range seg.ResetCredits.Options {
		if opt.AvailableCount > 0 {
			out = append(out, limitReset{"-" + opt.CreditID, tx.UsageLimitsRedeemLeft(cmp.Or(opt.Label, opt.CreditID), opt.AvailableCount), &opt})
		}
	}
	if out == nil {
		out = []limitReset{{label: tx.UsageLimitsUseReset()}}
	}
	return out
}

// limitPopover opens the details of a limit at its line.
func (pg page) limitPopover(btn ui.Element, prov kongproto.ProviderKind, key string, line func() limitLine, about func() string) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	ground, border := u.host.PopoverSurface(pg.t, p)
	open := live.Via(
		func() bool { return u.LimitPopoverOpen && u.ActiveSegKey == key },
		func(on bool) {
			u.LimitPopoverOpen = on
			if on {
				u.ActiveSegKey = key
			}
		})
	btn.OnClick(func() { open.Set(!open.Peek()) })
	row := func(at limitDetail) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.SpaceBetween), s.FontSize(kit.FontLabel)).Children(func() {
			ui.Text(at.label).Style(s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
			ui.Text(at.value).Style(s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		})
	}
	details := func() {
		now := live.Read(line)
		seg, title := now.seg, usageWindowTitle(now.win, tx)
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text)).Children(func() {
			ui.Text(title)
			// The compatibility percentage of an uncapped account is not a figure to show.
			left := tx.UsageLimitsRemaining(fmt.Sprintf("%d", seg.RemainingPercent))
			if seg.Spend != nil && !seg.Spend.HasCap() {
				left = segmentValueText(tx, seg)
			}
			ui.Text(left).Style(s.FontFeatures("tnum"))
		})
		if more := live.Read(about); more != "" {
			ui.Text(more).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		}
		if email := limitEmail(seg); email != "" {
			ui.ButtonBase().Key("reveal-email-"+key).Style(s.AlignSelf(s.Stretch), s.Padding(4, 6), s.Margin(-4, -6), s.Radius(6), kit.Hovered(s.Background(p.Hover))).
				Tooltip(tx.UsageLimitsRevealEmail()).Label(tx.UsageLimitsAccountLabel()).OnClick(func() { u.RevealedEmails[email] = !u.RevealedEmails[email] }).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.SpaceBetween), s.FontSize(kit.FontLabel)).Children(func() {
					ui.Text(tx.UsageLimitsAccountLabel()).Style(s.TextColor(p.Muted))
					ui.Text(live.Of(func() string { return u.segmentAccountName(seg) })).Style(s.TextColor(p.Text), s.SingleLine(true))
				})
			})
		}
		for _, at := range limitDetails(tx, now, live.Read(u.limitsTime)) {
			row(at)
		}
		resets := limitResets(tx, seg)
		if len(resets) == 0 {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(2, 0, 0, 0)).Children(func() {
			for _, reset := range resets {
				kit.SettingsButton("usage-redeem-"+key+reset.key, p, reset.label).Style(s.Width(s.Fill)).Disabled(live.Of(func() bool { return u.HostData.RedeemBusy })).OnClick(func() {
					u.LimitPopoverOpen = false
					u.openUsageRedeemDialog(cmp.Or(seg.RedeemServerID, seg.ServerID), prov, seg, reset.option)
				})
			}
		})
	}
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
		Key: "usage-limit-sheet-" + key, Open: open, Title: usageWindowTitle(ui.Untrack(line).win, tx), SheetBg: ground, BorderCol: border,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Style(s.Width(320), s.Padding(12, 14), s.Gap(8), s.Radius(10), s.Background(ground), s.BorderWidth(1), s.BorderColor(border), s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, 0.24)}))
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() { live.View(details) })
	})
}
