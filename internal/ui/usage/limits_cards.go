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

// limitLowPercent is what is left when a limit starts to stand out.
const limitLowPercent = 20

// limitCard is one account with its limits.
type limitCard struct {
	pool    kongproto.LimitPool
	account kongproto.PoolSegment // names the account; it has no window
	lines   []limitLine
	part    string // the plan all lines belong to, which their names leave out
}

// limitLine is one limit of an account.
type limitLine struct {
	key string
	win kongproto.PoolWindow // of all accounts of the provider
	seg kongproto.PoolSegment
}

type limitCardCtx struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	now     time.Time
	compact bool
	sites   int    // devices the page shows
	browser string // the device whose browser opens the provider's page
}

func limitAccountID(serverID, accountKey, email, name, workspace string) string {
	return strings.Join([]string{serverID, accountKey, email, name, workspace}, "|")
}

// usageLimitCards sorts the limits by account, in the order of the pools.
func usageLimitCards(pools []kongproto.LimitPool) []limitCard {
	var out []limitCard
	for _, pool := range pools {
		lines := make(map[string][]limitLine)
		for _, win := range pool.Windows {
			for i, seg := range win.Segments {
				id := limitAccountID(seg.ServerID, seg.AccountKey, seg.Email, seg.AccountName, seg.WorkspaceID)
				lines[id] = append(lines[id], limitLine{key: segmentKey(pool.Driver, win.PoolKey, seg, i), win: win, seg: seg})
			}
		}
		for _, item := range pool.Accounts {
			acc := item.Account
			id := limitAccountID(item.ServerID, acc.AccountKey, acc.Email, acc.AccountName, acc.WorkspaceID)
			if len(lines[id]) == 0 && !kongproto.HasDisplayableCredits(acc.Credits) {
				continue
			}
			out = append(out, limitCard{pool: pool, lines: lines[id], part: limitSharedPart(lines[id]), account: kongproto.PoolSegment{
				AccountKey: acc.AccountKey, ServerID: item.ServerID, ServerLabel: item.ServerLabel, ServerLabels: item.ServerLabels,
				Email: acc.Email, AccountName: acc.AccountName, AuthMode: acc.AuthMode, PlanType: acc.PlanType,
				SubscriptionSharing: acc.SubscriptionSharing, ResetCredits: acc.ResetCredits, Credits: acc.Credits,
			}})
			delete(lines, id)
		}
	}
	return out
}

// limitSharedPart is the plan that the names of all limits begin with, as "Go"
// in "Go · Weekly" and "Go · Monthly".
func limitSharedPart(lines []limitLine) string {
	shared := ""
	for i, line := range lines {
		part, _, found := strings.Cut(line.win.Label, " · ")
		if !found || i > 0 && part != shared {
			return ""
		}
		shared = part
	}
	if len(lines) < 2 {
		return ""
	}
	return shared
}

// renderLimitCards lays the accounts out side by side, those in one row
// equally high.
func (u *Controller) renderLimitCards(c *ui.Context, lc limitCardCtx, cards []limitCard) {
	columns := 2
	if lc.compact {
		columns = 1
	}
	for i := 0; i < len(cards); i += columns {
		ui.Row(c.Key(fmt.Sprintf("usage-limit-row-%d", i))).FillWidth().Gap(13).AlignItems(ui.Stretch).Children(func() {
			for at := i; at < i+columns; at++ {
				slot := ui.Column(c).Grow(1).Basis(0).MinWidth(0)
				if at < len(cards) {
					slot.Children(func() { u.renderLimitCard(c, lc, cards[at]) })
				}
			}
		})
	}
}

func (u *Controller) renderLimitCard(c *ui.Context, lc limitCardCtx, card limitCard) {
	p, tx := lc.p, lc.tx
	bg, border := usageCardSurface(lc.t.Dark, p, lc.compact)
	ui.Column(c).FillWidth().Grow(1).Padding(12, 8, 10, 8).Gap(4).Radius(kit.PhoneCardRadius).
		Background(bg).Border(usageCardBorderWidth(lc.compact), border).Children(func() {
		u.renderLimitCardHead(c, lc, card)
		for _, line := range card.lines {
			u.renderLimitLine(c, lc, card, line)
		}
		credits := card.account.Credits
		if !kongproto.HasDisplayableCredits(credits) {
			return
		}
		label, value, color := tx.UsageLimitsCreditsLabel(), kongproto.FormatCreditsBalance(credits.Balance), p.Text
		if credits.Unit == kongproto.SpendUnitUsd {
			label, value = tx.UsageLimitsBalanceLabel(), kit.SpendFigureText(credits.Unit, credits.Balance)
		}
		if credits.Unlimited {
			value = tx.UsageLimitsCreditsUnlimited()
		} else if kongproto.IsDepletedCredits(credits) {
			color = p.Danger
		}
		ui.Row(c).FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
			ui.Text(c, value).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(color).SingleLine()
		})
	})
}

func (u *Controller) renderLimitCardHead(c *ui.Context, lc limitCardCtx, card limitCard) {
	p, tx, account, prov := lc.p, lc.tx, card.account, card.pool.Driver
	name := u.segmentAccountName(account)
	if name == "" && lc.sites > 1 {
		name = u.segmentDisplayName(account)
	}
	ui.Row(c).FillWidth().Height(24).Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(16).Center().Shrink(0).Children(func() {
			usageProviderIcon(prov).StandardView(c, usageProviderSeriesColor(lc.t, p, prov))
		})
		ui.Text(c, cmp.Or(card.pool.Name, usageProviderDisplayName(prov))).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).
			TextColor(p.Text).SingleLine().Shrink(0)
		ui.Text(c, name).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if resets := account.ResetCredits; resets != nil && resets.AvailableCount > 0 {
			ui.Box(c).Padding(1, 6).Radius(5).Background(p.AccentContainer).Shrink(0).
				Tooltip(fmt.Sprintf("%s: %d", tx.UsageLimitsResetCredits(), resets.AvailableCount)).Children(func() {
				ui.Text(c, fmt.Sprintf("↻%d", resets.AvailableCount)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
					FontFeatures("tnum").TextColor(p.AccentOnContainer).SingleLine()
			})
		}
		if plan := cmp.Or(account.PlanType, account.AuthMode, card.part); strings.TrimSpace(plan) != "" {
			ui.Text(c, usageFormatPlanLabel(plan)).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
		}
		if !account.SubscriptionSharing {
			return
		}
		size := u.host.TouchControlSize(c, 24)
		bleed := (size - 14) / 2
		manage := ui.ButtonBase(c.Key("usage-limit-manage")).Size(size, size).Margin(0, -bleed, 0, 2-bleed).Radius(6).Center().Shrink(0).
			Label(tx.UsageManageChatGPT()).Tooltip(tx.UsageManageChatGPT())
		if kit.TouchHover(c, manage) {
			manage.Background(p.Hover)
		}
		manage.Children(func() { kit.ExternalOpenIcon.StandardView(c, p.Muted) })
		manage.OnClick(func() { u.host.OpenInternalBrowserURL(lc.browser, "https://chatgpt.com/#settings/Usage") })
	})
}

// limitColors are the colors of what is left: quiet while there is enough.
func limitColors(p kit.Palette, seg kongproto.PoolSegment) (bar, text ui.Color) {
	switch {
	case seg.RemainingPercent <= 0:
		return p.Danger, p.Danger
	case seg.RemainingPercent <= limitLowPercent:
		return p.Warning, p.Warning
	}
	return p.Text.Alpha(0.62), p.Text
}

// renderLimitLine is one limit: its name and when it starts over, what is
// left, and under them the same as a bar. A click opens the details.
func (u *Controller) renderLimitLine(c *ui.Context, lc limitCardCtx, card limitCard, line limitLine) {
	p, tx, seg := lc.p, lc.tx, line.seg
	title, about := usageCursorWindowDetails(card.pool.Driver, line.win, len(card.pool.Windows), tx)
	if card.part != "" {
		title = strings.TrimPrefix(title, card.part+" · ")
	}
	if seg.ZeroSpendCap {
		ui.Row(c.Key("seg-"+line.key)).FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
			ui.Text(c, tx.UsageLimitsZeroCap()).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine()
		})
		return
	}
	// A spend cap leads with the money. An account without a cap has no
	// percentage, bar or pace to show.
	spend := seg.Spend != nil && strings.TrimSpace(seg.Spend.Used) != ""
	endless := spend && seg.Spend.Unlimited
	barColor, textColor := limitColors(p, seg)
	remaining := tx.UsageLimitsRemaining(fmt.Sprintf("%d", seg.RemainingPercent))

	active := u.LimitPopoverOpen && u.ActiveSegKey == line.key
	btn := ui.ButtonBase(c.Key("seg-"+line.key)).FillWidth().Padding(6, 8, 7, 8).Radius(8).
		Label(title + " " + segmentValueText(tx, seg))
	if about != "" {
		btn.Tooltip(about)
	}
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) || active {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Column(c).FillWidth().Gap(7).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Baseline).Children(func() {
					first := true
					note := func(text string, color ui.Color) {
						if text == "" {
							return
						}
						if !first {
							ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Shrink(0)
						}
						first = false
						ui.Text(c, text).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(color).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
					if endless {
						note(tx.UsageLimitsSpendUnlimited(), p.Muted)
						return
					}
					if spend {
						if reached, known := seg.Spend.SpendCapReached(); known && reached {
							note(tx.UsageLimitsSpendReached(), p.Danger)
						}
						if !lc.compact {
							note(remaining, p.Muted) // on a phone the bar has to do
						}
					}
					note(usageResetCountdownText(seg.ResetsAt, lc.now, tx), p.Tertiary)
					if seg.RemainingPercent > 0 && seg.Pace.Valid && seg.Pace.Direction == kongproto.PaceAhead {
						note(tx.UsageLimitsPaceAhead(), p.Warning)
					}
				})
				if spend {
					renderSpendFigure(c, p, tx, seg.Spend)
					return
				}
				ui.Text(c, remaining).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(textColor).SingleLine().Shrink(0)
			})
			if !endless {
				u.renderLimitBar(c, p, seg, barColor)
			}
		})
	})
	btn.OnClick(func() { u.toggleSegmentPopover(line.key) })
	if active {
		u.renderPoolSegmentPopover(c, btn, usagePoolRenderCtx{
			t: lc.t, p: p, tx: tx, prov: card.pool.Driver, win: line.win, now: lc.now, about: about,
		}, seg, line.key)
	}
}

// renderLimitBar shows what is left, and as a tick what would be left at an
// even pace.
func (u *Controller) renderLimitBar(c *ui.Context, p kit.Palette, seg kongproto.PoolSegment, color ui.Color) {
	const thick = float32(5)
	bar := ui.Box(c.Key("bar")).FillWidth().Height(thick)
	left := float32(max(0, min(100, seg.RemainingPercent))) / 100
	if u.host.MotionDisabled(c) {
		left = bar.Jump("left", left)
	} else {
		left = bar.AnimateTo("left", left, kit.MotionControlAnim(u.host.MotionMode()))
	}
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		part := func(from, to float32, color ui.Color) {
			if from, to = max(from, 0), min(to, r.W); to-from > 0.5 {
				pt.Fill(ui.Rect{X: r.X + from, Y: r.Y, W: to - from, H: r.H}, color, thick/2)
			}
		}
		full := func(from, to float32) {
			part(from, to, p.Text.Alpha(0.10))
			if end := min(to, r.W*left); end > from {
				part(from, max(end, from+thick), color)
			}
		}
		if !seg.Pace.Valid || seg.RemainingPercent <= 0 {
			full(0, r.W)
			return
		}
		at := max(4, min(r.W-4, r.W*float32(seg.Pace.PaceRemainingPercent)/100))
		full(0, at-3)
		full(at+3, r.W)
		pt.Fill(ui.Rect{X: r.X + at - 1, Y: r.Y - 2, W: 2, H: r.H + 4}, p.Text.Alpha(0.5), 1)
	})
}

// spendAmountSlot marks where the amount goes inside a localized phrase, so a
// language can put its words before or after the amount.
const spendAmountSlot = "\x00"

// renderSpendFigure is the amount spent in its unit, with the cap, or the word
// "spent" for an account without one, quietly beside it.
func renderSpendFigure(c *ui.Context, p kit.Palette, tx locales.Messages, spend *kongproto.SpendCap) {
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
	ui.Row(c).Gap(4).AlignItems(ui.Baseline).Shrink(0).Children(func() {
		quiet := func(text string) {
			if text != "" {
				ui.Text(c, text).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
			}
		}
		quiet(before)
		ui.Text(c, kit.SpendFigureText(spend.Unit, spend.Used)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.Text).SingleLine()
		quiet(after)
	})
}

// poolSummary is the limit of all accounts of a provider together.
func poolSummary(tx locales.Messages, win kongproto.PoolWindow, now time.Time) string {
	if win.Spend != nil && strings.TrimSpace(win.Spend.Used) != "" {
		return kit.SpendSummaryText(tx, win.Spend)
	}
	text := tx.UsageLimitsRemaining(fmt.Sprintf("%d", win.RemainingPercent))
	if at, err := time.Parse(time.RFC3339, win.NextRefillAt); err == nil && win.NextRefillPct > 0 && at.After(now) {
		text += " · " + tx.UsageLimitsNextRefill(fmt.Sprintf("%d", win.NextRefillPct), kongproto.FormatCompactDuration(at.Sub(now)))
	}
	return text
}
