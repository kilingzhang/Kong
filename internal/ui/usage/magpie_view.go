package usage

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// magpieScene is one build of the Magpie tab.
type magpieScene struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	compact bool

	question kongproto.MagpieUsageInput // the one the numbers below answer
	usage    kongproto.MagpieUsage      // of the selected devices together
	whole    kongproto.MagpieUsage      // the same, before a row was picked
	running  int                        // devices in usage
	measure  magpieMeasure
}

// title says what the bars count.
func (sc *magpieScene) title() string {
	name := sc.measure.name(sc.tx)
	switch sc.usage.Bucket {
	case kongproto.MagpieBucketHour:
		return sc.tx.UsageMagpiePerHour(name)
	case kongproto.MagpieBucketWeek:
		return sc.tx.UsageMagpiePerWeek(name)
	}
	return sc.tx.UsageMagpiePerDay(name)
}

func (u *Controller) renderMagpieTab(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, compact bool) {
	m := &u.Magpie
	c.After(magpieReadEvery)
	question := u.magpieQuestion()
	due := len(m.waiting) == 0 && time.Since(m.askedAt) >= magpieReadEvery
	for _, sid := range u.host.AllHostIDs() {
		conn, _, _ := u.host.HostReady(sid)
		_, answered := m.answers[question][sid]
		due = due || conn && !answered && !m.waiting[magpieAsk{question, sid}]
	}
	if due {
		u.fetchMagpie(false)
	}
	if u.magpieAnswered(question) {
		m.shown = question
	}
	sc := &magpieScene{t: t, p: p, tx: tx, compact: compact, question: m.shown, measure: m.measure}
	sc.usage, sc.running = u.magpieSum(m.shown)
	sc.whole, _ = u.magpieSum(magpieUnpicked(m.shown))

	gap := float32(13)
	page := ui.Column(c.Key("usage-magpie")).FillWidth().Gap(gap)
	// Numbers of another period are only stale when the new ones take a while.
	fade := float32(1)
	if kit.LoadingLasts(c, page, m.shown != question && sc.running > 0) {
		fade = 0.45
	}
	page.Children(func() {
		main := func() { u.renderMagpieMain(c, sc, fade) }
		devices := func(el ui.Element) { u.renderMagpieDevices(c, sc, el) }
		several := len(u.magpieHostIDs(u.host.AllHostIDs())) > 1
		if compact {
			main()
			if several {
				devices(ui.Column(c.Key("usage-magpie-devices")).FillWidth())
			}
		} else {
			ui.Row(c).FillWidth().Gap(gap).AlignItems(ui.Stretch).Children(func() {
				main()
				if several {
					devices(ui.Column(c.Key("usage-magpie-devices")).Width(272).Shrink(0))
				}
			})
		}
		if sc.running == 0 {
			return
		}
		lists := func() {
			for _, l := range []struct {
				list       magpieList
				key, title string
			}{
				{magpieModels, "usage-magpie-models", tx.UsageMagpieModels()},
				{magpieProviders, "usage-magpie-providers", tx.UsageMagpieProviders()},
				{magpieApps, "usage-magpie-apps", tx.UsageMagpieApps()},
			} {
				card := ui.Column(c.Key(l.key)).Opacity(fade)
				if compact {
					card.FillWidth()
				} else {
					card.Grow(1).Basis(0).MinWidth(0)
				}
				u.renderMagpieList(c, sc, card, l.title, u.magpieRows(sc, l.list))
			}
		}
		if compact {
			lists()
			return
		}
		ui.Row(c).FillWidth().Gap(gap).AlignItems(ui.Stretch).Children(lists)
	})
}

func (sc *magpieScene) card(el ui.Element) ui.Element {
	bg, border := usageCardSurface(sc.t.Dark, sc.p, sc.compact)
	return el.Radius(kit.PhoneCardRadius).Background(bg).Border(usageCardBorderWidth(sc.compact), border)
}

// renderMagpieMain is the card with the four figures, which choose what the
// whole tab counts, and the bars. The figures show the marked bar alone.
func (u *Controller) renderMagpieMain(c *ui.Context, sc *magpieScene, fade float32) {
	m, p := &u.Magpie, sc.p
	card := sc.card(ui.Column(c.Key("usage-magpie-main"))).Clip()
	if sc.compact {
		card.FillWidth()
	} else {
		card.Grow(1).MinWidth(0)
	}
	card.Children(func() {
		figures := ui.Row(c.Key("usage-magpie-figures")).FillWidth().Shrink(0)
		plotH := float32(236)
		if sc.compact {
			plotH = 184
		}
		var totals kongproto.MagpieTotals
		hover := -1
		body := ui.Column(c).FillWidth().Padding(0, 16, 12, 16).Opacity(fade)
		body.Children(func() {
			head := ui.Row(c.Key("usage-magpie-head")).FillWidth().Height(44).Gap(8).AlignItems(ui.Center)
			if sc.running == 0 {
				u.renderMagpieNothing(c, sc, plotH)
			} else {
				hover = u.renderMagpieChart(c, sc, plotH)
			}
			head.Children(func() { u.renderMagpieHead(c, sc, hover) })
		})
		totals = sc.usage.Totals
		if hover >= 0 {
			totals = sc.usage.Points[hover].MagpieTotals
		}

		anim, still := kit.MotionSelectionGlideAnim(u.host.MotionMode()), u.host.MotionDisabled(c)
		at := float32(m.measure)
		if still {
			at = figures.Jump("measure", at)
		} else {
			at = figures.AnimateTo("measure", at, anim)
		}
		figures.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, p.Border, 0)
			w := r.W / float32(magpieMeasures)
			pt.Fill(ui.Rect{X: r.X + w*at, Y: r.Y + r.H - 2, W: w, H: 2}, p.Accent, 0)
		})
		figures.Children(func() {
			for i := range magpieMeasures {
				u.renderMagpieFigure(c, sc, i, totals)
			}
		})
	})
}

func (u *Controller) renderMagpieFigure(c *ui.Context, sc *magpieScene, i magpieMeasure, totals kongproto.MagpieTotals) {
	m, p := &u.Magpie, sc.p
	value, note := "–", ""
	if sc.running > 0 {
		value = i.text(sc.tx, totals)
		if i == magpieFailed && totals.Failed > 0 && !sc.compact {
			note = kongproto.FormatPercent(float64(totals.Failed) / float64(max(totals.Requests, 1)))
		}
	}
	btn := ui.ButtonBase(c.Key("usage-magpie-figure-" + string(rune('0'+i)))).Grow(1).Basis(0).MinWidth(0).
		AlignItems(ui.Stretch).Label(i.name(sc.tx)).Selected(m.measure == i).Background(ui.Color{})
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) && m.measure != i {
		btn.Background(p.Hover)
	}
	if i > 0 {
		btn.BorderWidth(0, 0, 0, 1).BorderColor(p.Border)
	}
	size, padX, padY := kit.FontDisplay, float32(16), float32(13)
	if sc.compact {
		size, padX, padY = kit.FontHeading, 10, 11
	}
	btn.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Padding(padY, padX).Gap(3).Children(func() {
			label := ui.Text(c, i.name(sc.tx)).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
			if m.measure == i {
				label.TextColor(p.Text)
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, value).FontSize(size).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				if note != "" {
					ui.Text(c, note).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
		})
	})
	btn.OnClick(func() {
		u.host.TouchHapticSelection(c)
		m.measure = i
	})
}

// renderMagpieHead is the line over the bars: what they count, how to go back,
// and what a click on the marked bar does.
func (u *Controller) renderMagpieHead(c *ui.Context, sc *magpieScene, hover int) {
	m, p, tx := &u.Magpie, sc.p, sc.tx
	size := u.host.TouchControlSize(c, 24)
	if len(m.opened) > 0 {
		back := ui.ButtonBase(c.Key("usage-magpie-back")).Size(size, size).Margin(0, -4, 0, -9).Radius(6).Center().
			Label(tx.UsageMagpieBack()).Tooltip(tx.UsageMagpieBack())
		if back.Pressed() {
			back.Background(p.Pressed)
		} else if kit.TouchHover(c, back) {
			back.Background(p.Hover)
		}
		back.Children(func() { kit.BackIcon.StandardView(c, p.Muted) })
		back.OnClick(func() {
			u.host.TouchHapticSelection(c)
			u.closeMagpieSpan()
		})
		ui.Text(c, m.opened[len(m.opened)-1].title(tx)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
	}
	if sc.running > 0 {
		ui.Text(c, sc.title()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	}
	if m.pick.list != 0 {
		chip := ui.ButtonBase(c.Key("usage-magpie-picked")).Height(24).Padding(0, 9, 0, 10).Radius(12).Gap(6).AlignItems(ui.Center).
			Shrink(1).MinWidth(0).Background(p.Accent.Alpha(0.14)).Label(tx.UsageMagpieUnpick(m.pick.name)).Tooltip(tx.UsageMagpieUnpick(m.pick.name))
		if chip.Pressed() || kit.TouchHover(c, chip) {
			chip.Background(p.Accent.Alpha(0.24))
		}
		chip.Children(func() {
			ui.Text(c, m.pick.name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			kit.CloseIcon.View(c, 9, p.Accent)
		})
		chip.OnClick(func() {
			u.host.TouchHapticSelection(c)
			u.pickMagpieRow(m.pick)
		})
	}
	ui.Box(c).Grow(1)
	if hover < 0 {
		return
	}
	span, ok := sc.span(hover)
	if !ok {
		return
	}
	if !u.host.UsesTouchUI(c) {
		ui.Text(c, tx.UsageMagpieClickToOpen()).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Shrink(0)
		return
	}
	text := tx.UsageMagpieOpenDay()
	if span.since != span.until {
		text = tx.UsageMagpieOpenWeek()
	}
	open := ui.ButtonBase(c.Key("usage-magpie-open")).Height(size).Margin(0, -4, 0, 0).Gap(2).AlignItems(ui.Center).Shrink(0).Label(text)
	kit.ApplyTouchPressScale(c, open, 0.95, u.host.MotionDisabled(c))
	open.Children(func() {
		ui.Text(c, text).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
		kit.ForwardIcon.StandardView(c, p.Accent)
	})
	open.OnClick(func() {
		u.host.TouchHapticSelection(c)
		u.openMagpieSpan(span)
	})
}

// renderMagpieNothing stands where the bars go while there are none.
func (u *Controller) renderMagpieNothing(c *ui.Context, sc *magpieScene, height float32) {
	p, tx := sc.p, sc.tx
	if !u.magpieAnswered(u.magpieQuestion()) {
		kit.ShowLoadingLate(c, ui.Box(c.Key("usage-magpie-loading")).FillWidth().Height(height).Center()).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, sc.t.Dark, p, u.host.MotionDisabled(c))
		})
		return
	}
	ids := u.magpieHostIDs(u.usageSelectedHostIDs())
	text := tx.UsageMagpieNone()
	if len(ids) == 0 {
		text = tx.UsageEmptyHosts()
	} else if len(ids) == 1 {
		text, _ = u.magpieState(tx, ids[0], sc.question)
	}
	ui.Column(c.Key("usage-magpie-none")).FillWidth().Height(height).Center().Gap(12).Children(func() {
		kit.RenderEmptyMark(c, p)
		ui.Text(c, text).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(360)
		if len(ids) == 1 && u.magpieSettable(ids[0]) {
			kit.SettingsButton(c, "usage-magpie-set-address", p, tx.UsageMagpieAddress()).OnClick(func() { u.openMagpieAddress(ids[0]) })
		}
	})
}

// magpieState says how the Magpie of a device is, and whether it runs.
func (u *Controller) magpieState(tx locales.Messages, sid string, q kongproto.MagpieUsageInput) (string, bool) {
	answer, answered := u.Magpie.answers[q][sid]
	return u.magpieStateOf(tx, sid, answer, answered)
}

func (u *Controller) magpieStateOf(tx locales.Messages, sid string, answer magpieAnswer, answered bool) (string, bool) {
	conn, _, _ := u.host.HostReady(sid)
	switch {
	case answer.usage.State == kongproto.MagpieRunning:
		return tx.UsageMagpieRunning(answer.usage.Version), true
	case !conn:
		return tx.UsageHostStatusOffline(), false
	case !answered:
		return tx.UsageMagpieReading(), false
	case answer.err != "":
		return answer.err, false
	}
	return magpieReason(tx, answer.usage), false
}

// magpieRowInset is where the text of a row starts.
const magpieRowInset = float32(8)

// magpieRow is one line of a list: a name, a number, and how much of the
// biggest one it is, drawn behind them.
type magpieRow struct {
	key, name, note, value, tip string
	share                       float32
	picked, faded               bool
	onClick                     func()
}

func (sc *magpieScene) tip(name string, t kongproto.MagpieTotals) string {
	tx := sc.tx
	lines := []string{
		name,
		magpieCost.text(tx, t) + " · " + tx.UsageMagpieRequestCount(int(t.Requests), kongproto.FormatCount(t.Requests)),
		tx.UsageMagpieTokenParts(kongproto.FormatTokens(t.InputTokens+t.CacheWriteTokens), kongproto.FormatTokens(t.CachedInputTokens), kongproto.FormatTokens(t.OutputTokens)),
	}
	if t.Failed > 0 {
		lines[1] += " · " + tx.UsageMagpieFailedCount(kongproto.FormatCount(t.Failed))
	}
	return strings.Join(lines, "\n")
}

func (u *Controller) magpieRows(sc *magpieScene, list magpieList) []magpieRow {
	m := &u.Magpie
	from := sc.usage
	if m.pick.list == list {
		from = sc.whole // the others stay to choose from
	}
	rows := slices.Clone(list.rows(from))
	slices.SortStableFunc(rows, func(a, b kongproto.MagpieUsageRow) int {
		return cmp.Compare(sc.measure.of(b.MagpieTotals), sc.measure.of(a.MagpieTotals))
	})
	var out []magpieRow
	for _, r := range rows {
		n := sc.measure.of(r.MagpieTotals)
		if n == 0 && sc.measure == magpieFailed {
			break
		}
		pick := magpiePick{list, r.ID, r.Name}
		tip := r.Name
		if r.Provider != "" {
			tip += " · " + r.Provider
		}
		row := magpieRow{
			key: r.ID, name: r.Name, value: sc.measure.text(sc.tx, r.MagpieTotals), tip: sc.tip(tip, r.MagpieTotals),
			picked: m.pick == pick, faded: m.pick.list == list && m.pick != pick,
			onClick: func() { u.pickMagpieRow(pick) },
		}
		if !strings.EqualFold(r.Provider, r.Name) {
			row.note = r.Provider
		}
		if most := sc.measure.of(rows[0].MagpieTotals); most > 0 {
			row.share = float32(n / most)
		}
		out = append(out, row)
	}
	return out
}

func (u *Controller) renderMagpieDevices(c *ui.Context, sc *magpieScene, card ui.Element) {
	var rows, silent []magpieRow
	most := 0.0
	devices := u.magpieHostIDs(u.host.AllHostIDs())
	for _, sid := range devices {
		most = max(most, sc.measure.of(u.Magpie.answers[sc.question][sid].usage.Totals))
	}
	selected := u.magpieHostIDs(u.usageSelectedHostIDs())
	for _, sid := range devices {
		name := u.host.ServerLabel(sid)
		state, running := u.magpieState(sc.tx, sid, sc.question)
		row := magpieRow{key: sid, name: name, faded: !slices.Contains(selected, sid)}
		if !running {
			row.note, row.tip = state, name+"\n"+state
			if u.magpieSettable(sid) {
				row.onClick = func() { u.openMagpieAddress(sid) }
			}
			silent = append(silent, row)
			continue
		}
		totals := u.Magpie.answers[sc.question][sid].usage.Totals
		row.value, row.tip = sc.measure.text(sc.tx, totals), sc.tip(name+" · "+state, totals)
		if most > 0 {
			row.share = float32(sc.measure.of(totals) / most)
		}
		row.picked = len(selected) == 1 && selected[0] == sid
		row.onClick = func() { u.pickMagpieDevice(sid) }
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b magpieRow) int { return cmp.Compare(b.share, a.share) })
	u.renderMagpieList(c, sc, card, sc.tx.UsageMagpieDevices(), append(rows, silent...))
}

func (u *Controller) renderMagpieList(c *ui.Context, sc *magpieScene, card ui.Element, title string, rows []magpieRow) {
	m, p, tx := &u.Magpie, sc.p, sc.tx
	limit := 7
	if sc.compact {
		limit = 5
	}
	if len(rows) == limit+1 {
		limit++ // the last one takes no more room than the button for it
	}
	open := m.unfolded[title]
	for i, r := range rows {
		if r.picked {
			limit = max(limit, i+1)
		}
	}
	sc.card(card).Padding(12, 8, 8, 8).Children(func() {
		ui.Row(c).FillWidth().Height(20).Padding(0, 8).Margin(0, 0, 6, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Grow(1)
			ui.Text(c, sc.measure.name(tx)).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine()
		})
		if len(rows) == 0 {
			empty := tx.UsageEmptyActivity()
			if sc.measure == magpieFailed {
				empty = tx.UsageMagpieNoFailures()
			}
			ui.Text(c, empty).FontSize(kit.FontBody).TextColor(p.Muted).Margin(5, 8)
			return
		}
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			for i, r := range rows {
				if i < limit || open {
					u.renderMagpieRow(c, sc, r)
				}
			}
		})
		if len(rows) <= limit {
			return
		}
		text := tx.UsageMagpieShowAll(len(rows))
		if open {
			text = tx.AgentToolShowLess()
		}
		more := ui.ButtonBase(c.Key("usage-magpie-more")).Height(u.host.TouchControlSize(c, 28)).Padding(0, 8).
			AlignItems(ui.Center).AlignSelf(ui.Start).Label(text)
		color := p.Muted
		if more.Pressed() || kit.TouchHover(c, more) {
			color = p.Text
		}
		more.Children(func() { ui.Text(c, text).FontSize(kit.FontLabel).TextColor(color).SingleLine() })
		more.OnClick(func() {
			if m.unfolded == nil {
				m.unfolded = make(map[string]bool)
			}
			m.unfolded[title] = !open
		})
	})
}

func (u *Controller) renderMagpieRow(c *ui.Context, sc *magpieScene, r magpieRow) {
	p := sc.p
	height := float32(30)
	if sc.compact {
		height = 42
	}
	row := ui.ButtonBase(c.Key("row-"+r.key)).FillWidth().Height(height).Padding(0, magpieRowInset).Radius(6).Gap(7).
		AlignItems(ui.Center).Label(strings.TrimSpace(r.name + " " + r.value)).Tooltip(r.tip).Selected(r.picked).Background(ui.Color{})
	tint := p.Text.Alpha(0.065)
	if r.picked {
		tint = p.Accent.Alpha(0.24)
	} else if sc.measure == magpieFailed && r.value != "" {
		tint = p.Danger.Alpha(0.14)
	}
	if r.onClick != nil {
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if kit.TouchHover(c, row) {
			row.Background(p.Hover)
		}
		row.OnClick(func() {
			u.host.TouchHapticSelection(c)
			r.onClick()
		})
	}
	share := r.share
	if u.host.MotionDisabled(c) {
		share = row.Jump("share", share)
	} else {
		share = row.AnimateTo("share", share, kit.MotionControlAnim(u.host.MotionMode()))
	}
	row.Draw(func(pt *ui.Painter, at ui.Rect) {
		// One that ends before the name does would only smudge the edge.
		if at.W *= min(share, 1); at.W > magpieRowInset {
			pt.FillRadii(at, [4]float32{6, 3, 3, 6}, tint)
		}
	})
	if r.faded {
		row.Opacity(0.5)
	}
	quiet := r.value == ""
	row.Children(func() {
		name := ui.Text(c, r.name).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if r.picked {
			name.FontWeight(kit.WeightMedium)
		}
		if quiet {
			name.TextColor(p.Muted).Shrink(0).MaxWidth(150)
			ui.Text(c, r.note).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Ellipsis("…").TextAlign(ui.End).Grow(1).Shrink(1).MinWidth(0)
			return
		}
		ui.Text(c, r.note).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Ellipsis("…").Grow(1).Shrink(3).MinWidth(0)
		ui.Text(c, r.value).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
	})
}
