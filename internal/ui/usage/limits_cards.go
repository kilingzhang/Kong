package usage

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// nth is one of a list, nothing past its end.
func nth[T any](list []T, i int) (one T) {
	if i < len(list) {
		return list[i]
	}
	return one
}

// limitCards lays the accounts out side by side, those in one row equally high.
func (pg page) limitCards(state func() limitsState) {
	columns := 2
	if pg.compact {
		columns = 1
	}
	live.From(func() int { return len(state().cards) }, func(n int) {
		for i := 0; i < n; i += columns {
			ui.Row().Key(fmt.Sprintf("usage-limit-row-%d", i)).Style(s.Width(s.Fill), s.Gap(13), s.Align(s.Stretch)).Children(func() {
				for at := i; at < i+columns; at++ {
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
						if at < n {
							pg.limitCard(state, func() limitCard { return nth(state().cards, at) })
						}
					})
				}
			})
		}
	})
}

func (pg page) limitCard(state func() limitsState, card func() limitCard) {
	p := pg.p
	ui.Column().Style(pg.card(kit.PhoneCardRadius), s.Width(s.Fill), s.Grow(1), s.Padding(12, 8, 10, 8), s.Gap(4)).Children(func() {
		live.From(func() limitHead { return pg.limitHead(state(), card()) }, func(head limitHead) {
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 8), s.Gap(8), s.Align(s.Center)).Children(func() { pg.limitCardHead(head) })
		})
		live.Each(func() []limitLine { return card().lines }, func(l limitLine) string { return l.key }, func(_ string, line func() limitLine) {
			pg.limitLine(state, card, line)
		})
		type credits struct {
			label, value string
			color        s.Color
		}
		live.From(func() credits {
			has := card().account.Credits
			if !kongproto.HasDisplayableCredits(has) {
				return credits{}
			}
			now := credits{color: p.Text}
			now.label, now.value = limitCredits(pg.tx, has)
			if !has.Unlimited && kongproto.IsDepletedCredits(has) {
				now.color = p.Danger
			}
			return now
		}, func(now credits) {
			if now.label == "" {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(8), s.Align(s.Center), s.FontSize(kit.FontBody)).Children(func() {
				ui.Text(now.label).Style(s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
				ui.Text(now.value).Style(s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(now.color), s.SingleLine(true))
			})
		})
	})
}

// limitCredits is what an account has left to spend, and what that is called.
func limitCredits(tx locales.Messages, has *kongproto.AccountCredits) (label, value string) {
	label, value = tx.UsageLimitsCreditsLabel(), kongproto.FormatCreditsBalance(has.Balance)
	if has.Unit == kongproto.SpendUnitUsd {
		label, value = tx.UsageLimitsBalanceLabel(), kit.SpendFigureText(has.Unit, has.Balance)
	}
	if has.Unlimited {
		value = tx.UsageLimitsCreditsUnlimited()
	}
	return label, value
}

// limitHead says whose limits a card shows.
type limitHead struct {
	provider          kongproto.ProviderKind
	name, owner, plan string
	resets            int
	shared            bool   // its page is where the user shares the plan
	browser           string // the device that opens the page
}

func (pg page) limitHead(st limitsState, card limitCard) limitHead {
	account := card.account
	head := limitHead{
		provider: card.pool.Driver, name: cmp.Or(card.pool.Name, kit.ProviderDisplayName(card.pool.Driver)), owner: pg.segmentAccountName(account),
		plan: strings.TrimSpace(cmp.Or(account.PlanType, account.AuthMode, card.part)), shared: account.SubscriptionSharing, browser: st.browser,
	}
	if head.owner == "" && st.sites > 1 {
		head.owner = pg.segmentDisplayName(account)
	}
	if account.ResetCredits != nil {
		head.resets = account.ResetCredits.AvailableCount
	}
	return head
}

func (pg page) limitCardHead(head limitHead) {
	p, tx := pg.p, pg.tx
	quiet := s.Of(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
	ui.Box().Style(s.Width(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		usageProviderIcon(head.provider).StandardView(usageProviderSeriesColor(pg.t, p, head.provider))
	})
	ui.Text(head.name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
	ui.Text(head.owner).Style(quiet, s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
	if head.resets > 0 {
		ui.Box().Style(s.Padding(1, 6), s.Radius(5), s.Background(p.AccentContainer), s.NoShrink(true)).Tooltip(fmt.Sprintf("%s: %d", tx.UsageLimitsResetCredits(), head.resets)).Children(func() {
			ui.Text(fmt.Sprintf("↻%d", head.resets)).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(p.AccentOnContainer), s.SingleLine(true))
		})
	}
	if head.plan != "" {
		ui.Text(usageFormatPlanLabel(head.plan)).Style(quiet, s.NoShrink(true))
	}
	if !head.shared {
		return
	}
	size := kit.WorkspaceControlSize(24)
	bleed := (size - 14) / 2
	ui.ButtonBase().Key("usage-limit-manage").Style(s.Width(size), s.Height(size), s.Margin(0, -bleed, 0, 2-bleed), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), kit.Hovered(s.Background(p.Hover))).
		Label(tx.UsageManageChatGPT()).Tooltip(tx.UsageManageChatGPT()).OnClick(func() { pg.host.OpenInternalBrowserURL(head.browser, "https://chatgpt.com/#settings/Usage") }).
		Children(func() { kit.ExternalOpenIcon.StandardView(p.Muted) })
}

// limitColors are the colors of what is left: quiet while there is enough.
func limitColors(p kit.Palette, seg kongproto.PoolSegment) (bar, text s.Color) {
	switch {
	case seg.RemainingPercent <= 0:
		return p.Danger, p.Danger
	case seg.RemainingPercent <= limitLowPercent:
		return p.Warning, p.Warning
	}
	return p.Text.Alpha(0.62), p.Text
}

type limitNote struct {
	text  string
	color s.Color
}

// limitWords are what the line of a limit says.
type limitWords struct {
	title, about string
	// notes say when it starts over, and what is out of the ordinary.
	notes []limitNote
	// before and after stand quietly around the figure.
	before, figure, after string
	color                 s.Color
	zero                  bool // nothing may be spent: there is nothing to open
	endless               bool // there is no cap, so nothing to draw a bar of
	spoken                string
}

func (pg page) limitWords(st limitsState, card limitCard, line limitLine) limitWords {
	p, tx, seg := pg.p, pg.tx, line.seg
	var words limitWords
	words.title, words.about = usageCursorWindowDetails(card.pool.Driver, line.win, len(card.pool.Windows), tx)
	if card.part != "" {
		words.title = strings.TrimPrefix(words.title, card.part+" · ")
	}
	words.spoken = words.title + " " + segmentValueText(tx, seg)
	if seg.ZeroSpendCap {
		words.zero, words.figure, words.color = true, tx.UsageLimitsZeroCap(), p.Muted
		return words
	}
	note := func(text string, color s.Color) {
		if text != "" {
			words.notes = append(words.notes, limitNote{text, color})
		}
	}
	words.figure = tx.UsageLimitsRemaining(fmt.Sprintf("%d", seg.RemainingPercent))
	_, words.color = limitColors(p, seg)
	// A spend cap leads with the money. An account without a cap has no
	// percentage, bar or pace to show.
	if seg.Spend != nil && strings.TrimSpace(seg.Spend.Used) != "" {
		left := words.figure
		words.before, words.figure, words.after = spendFigure(tx, seg.Spend)
		words.color, words.endless = p.Text, seg.Spend.Unlimited
		if words.endless {
			note(tx.UsageLimitsSpendUnlimited(), p.Muted)
			return words
		}
		if reached, known := seg.Spend.SpendCapReached(); known && reached {
			note(tx.UsageLimitsSpendReached(), p.Danger)
		}
		if !pg.compact {
			note(left, p.Muted) // on a phone the bar has to do
		}
	}
	note(usageResetCountdownText(seg.ResetsAt, st.now, tx), p.Tertiary)
	if seg.RemainingPercent > 0 && seg.Pace.Valid && seg.Pace.Direction == kongproto.PaceAhead {
		note(tx.UsageLimitsPaceAhead(), p.Warning)
	}
	return words
}

// limitLine is one limit: its name and when it starts over, what is left, and
// under them the same as a bar. A click opens the details.
func (pg page) limitLine(state func() limitsState, card func() limitCard, line func() limitLine) {
	p := pg.p
	words := live.Memo(func() limitWords { return pg.limitWords(state(), card(), line()) })
	figure := s.Of(s.FontSize(kit.FontBody), s.FontFeatures("tnum"), s.SingleLine(true))
	live.From(func() bool { return words().zero }, func(zero bool) {
		key := ui.Untrack(line).key
		if zero {
			live.From(words, func(now limitWords) {
				ui.Row().Key("seg-"+key).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(now.title).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
					ui.Text(now.figure).Style(figure, s.TextColor(now.color))
				})
			})
			return
		}
		about := live.Of(func() string { return words().about })
		btn := ui.ButtonBase().Key("seg-"+key).Style(s.Width(s.Fill), s.Padding(6, 8, 7, 8), s.Radius(8),
			s.When(live.Of(func() bool { return pg.LimitPopoverOpen && pg.ActiveSegKey == key }), s.Background(p.Hover)),
			kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Label(live.Of(func() string { return words().spoken })).Tooltip(about)
		quiet := s.Of(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true))
		btn.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
				live.From(words, func(now limitWords) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Baseline)).Children(func() {
						ui.Text(now.title).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
						ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(5), s.Align(s.Baseline)).Children(func() {
							for i, note := range now.notes {
								if i > 0 {
									ui.Text("·").Style(quiet, s.TextColor(p.Tertiary), s.NoShrink(true))
								}
								ui.Text(note.text).Style(quiet, s.TextColor(note.color), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
							}
						})
						ui.Row().Style(s.Gap(4), s.Align(s.Baseline), s.NoShrink(true)).Children(func() {
							if now.before != "" {
								ui.Text(now.before).Style(quiet, s.TextColor(p.Muted))
							}
							ui.Text(now.figure).Style(figure, s.FontWeight(kit.WeightMedium), s.TextColor(now.color))
							if now.after != "" {
								ui.Text(now.after).Style(quiet, s.TextColor(p.Muted))
							}
						})
					})
				})
				live.Show(func() bool { return !words().endless }, func() { pg.limitBar(func() kongproto.PoolSegment { return line().seg }) })
			})
		})
		pg.limitPopover(btn, ui.Untrack(card).pool.Driver, key, line, about)
	})
}

// limitBar shows what is left, and as a tick what would be left at an even pace.
func (pg page) limitBar(seg func() kongproto.PoolSegment) {
	p, dark := pg.p, pg.t.Dark
	bar := ui.Box().Key("bar").Style(s.Width(s.Fill), s.Height(kit.ShareBarHeight))
	left := kit.Moving(func() float32 { return float32(max(0, min(100, seg().RemainingPercent))) / 100 }, kit.MotionControlAnim(kit.MotionContextMode()), kit.MotionContextDisabled())
	type look struct {
		color s.Color
		pace  float32 // from 0 to 1, less for none
	}
	now := ui.NewMemo(live.Of(func() look {
		seg := seg()
		color, _ := limitColors(p, seg)
		if !seg.Pace.Valid || seg.RemainingPercent <= 0 {
			return look{color, -1}
		}
		return look{color, float32(seg.Pace.PaceRemainingPercent) / 100}
	}))
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		now := now.Peek()
		kit.DrawShareBar(pt, r, p, left.Peek(), dark, now.color)
		if now.pace >= 0 {
			at := max(4, min(r.W-4, r.W*now.pace))
			pt.Fill(ui.Rect{X: r.X + at - 1, Y: r.Y - 2, W: 2, H: r.H + 4}, p.Text.Alpha(0.6), 0)
		}
	})
	ui.Watch(left.Get, func(float32, float32) { bar.Repaint() })
	ui.Watch(now.Get, func(look, look) { bar.Repaint() })
}

// spendAmountSlot marks where the amount goes inside a localized phrase, so a
// language can put its words before or after the amount.
const spendAmountSlot = "\x00"

// spendFigure is the amount spent, with its unit and the cap, or the word "spent"
// for an account without one, around it.
func spendFigure(tx locales.Messages, spend *kongproto.SpendCap) (before, figure, after string) {
	phrase := tx.UsageLimitsSpendSpent(spendAmountSlot)
	if spend.HasCap() {
		phrase = tx.UsageLimitsSpendOfCap(spendAmountSlot, kit.SpendFigureText(spend.Unit, spend.Limit))
	}
	before, after, _ = strings.Cut(phrase, spendAmountSlot)
	// Credits are named after their figure, as each language of the app writes them.
	after = strings.TrimSpace(kit.SpendUnitWord(tx, spend.Unit) + " " + strings.TrimSpace(after))
	return strings.TrimSpace(before), kit.SpendFigureText(spend.Unit, spend.Used), after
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
