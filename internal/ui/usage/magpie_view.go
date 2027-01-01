package usage

import (
	"cmp"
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

// magpieScene is what the Magpie tab shows.
type magpieScene struct {
	tx       locales.Messages
	question kongproto.MagpieUsageInput // the one the numbers below answer
	usage    kongproto.MagpieUsage      // of the selected devices together
	whole    kongproto.MagpieUsage      // the same, before a row was picked
	running  int                        // devices in usage
	measure  magpieMeasure
}

func (pg page) magpieScene() magpieScene {
	m := &pg.Magpie
	sc := magpieScene{tx: pg.tx, question: m.shown, measure: m.measure}
	sc.usage, sc.running = pg.magpieSum(m.shown)
	sc.whole, _ = pg.magpieSum(magpieUnpicked(m.shown))
	return sc
}

// title says what the bars count.
func (sc magpieScene) title() string {
	name := sc.measure.name(sc.tx)
	switch sc.usage.Bucket {
	case kongproto.MagpieBucketHour:
		return sc.tx.UsageMagpiePerHour(name)
	case kongproto.MagpieBucketWeek:
		return sc.tx.UsageMagpiePerWeek(name)
	}
	return sc.tx.UsageMagpiePerDay(name)
}

// followMagpie asks the devices again when it is time to, and turns to the
// newest question once it is answered.
func (u *Controller) followMagpie() {
	m := &u.Magpie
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
}

func (pg page) magpie() {
	u, m, tx := pg.Controller, &pg.Magpie, pg.tx
	live.Sync(func() {
		live.Again(magpieReadEvery)
		u.followMagpie()
	})
	scene := live.Memo(pg.magpieScene)
	some := func() bool { return scene().running > 0 }
	// Numbers of another period are only stale when the new ones take a while.
	stale := s.When(kit.LoadingLasts(func() bool { return m.shown != u.magpieQuestion() && some() }), s.Opacity(0.45))

	const gap = float32(13)
	beside := func(parts func()) {
		if pg.compact {
			parts()
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(gap), s.Align(s.Stretch)).Children(parts)
	}
	ui.Column().Key("usage-magpie").Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		beside(func() {
			pg.magpieMain(scene, stale)
			live.Show(func() bool { return len(u.magpieHostIDs(u.host.AllHostIDs())) > 1 }, func() {
				place := s.Of(s.Width(272), s.NoShrink(true))
				if pg.compact {
					place = s.Width(s.Fill)
				}
				pg.magpieList("usage-magpie-devices", tx.UsageMagpieDevices(), scene, func() []magpieRow { return u.magpieDevices(scene()) }, place)
			})
		})
		live.Show(some, func() {
			beside(func() {
				place := s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
				if pg.compact {
					place = s.Width(s.Fill)
				}
				for _, l := range []struct {
					list       magpieList
					key, title string
				}{
					{magpieModels, "usage-magpie-models", tx.UsageMagpieModels()},
					{magpieProviders, "usage-magpie-providers", tx.UsageMagpieProviders()},
					{magpieApps, "usage-magpie-apps", tx.UsageMagpieApps()},
				} {
					pg.magpieList(l.key, l.title, scene, func() []magpieRow { return u.magpieRows(scene(), l.list) }, place, stale)
				}
			})
		})
	})
}

// magpieMain is the card with the four figures, which choose what the whole tab
// counts, and the bars. The figures show the marked bar alone.
func (pg page) magpieMain(scene func() magpieScene, stale s.Attr) {
	m, p := &pg.Magpie, pg.p
	card := ui.Column().Key("usage-magpie-main").Style(pg.card(kit.PhoneCardRadius), s.Overflow(s.Clip))
	plotH := float32(236)
	if pg.compact {
		card.Style(s.Width(s.Fill))
		plotH = 184
	} else {
		card.Style(s.Grow(1), s.MinWidth(0))
	}
	spot := ui.NewSignal(-1) // the bar under the mouse
	marked := live.Of(func() int {
		at, n := spot.Get(), len(scene().usage.Points)
		if kit.UsesTouchControls() {
			at = m.marked - 1
		}
		if scene().running == 0 {
			return -1
		}
		return min(at, n-1)
	})
	totals := live.Of(func() kongproto.MagpieTotals {
		if at := marked(); at >= 0 {
			return scene().usage.Points[at].MagpieTotals
		}
		return scene().usage.Totals
	})
	card.Children(func() {
		figures := ui.Row().Key("usage-magpie-figures").Style(s.Width(s.Fill), s.NoShrink(true))
		at := kit.Moving(func() float32 { return float32(m.measure) }, kit.MotionSelectionGlideAnim(kit.MotionContextMode()), kit.MotionContextDisabled())
		figures.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, p.Border, 0)
			w := r.W / float32(magpieMeasures)
			pt.Fill(ui.Rect{X: r.X + w*at.Peek(), Y: r.Y + r.H - 2, W: w, H: 2}, p.Accent, 0)
		})
		ui.Watch(at.Get, func(float32, float32) { figures.Repaint() })
		figures.Children(func() {
			for i := range magpieMeasures {
				pg.magpieFigure(i, scene, totals)
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 12, 16), stale).Children(func() {
			ui.Row().Key("usage-magpie-head").Style(s.Width(s.Fill), s.Height(44), s.Gap(8), s.Align(s.Center)).Children(func() { pg.magpieHead(scene, marked) })
			memory := &struct{ waited bool }{}
			live.From(func() bool { return scene().running > 0 }, func(some bool) {
				if some {
					pg.magpieChart(scene, spot, marked, plotH, memory.waited)
				} else {
					memory.waited = true
					pg.magpieNothing(scene, plotH)
				}
			})
		})
	})
}

func (pg page) magpieFigure(i magpieMeasure, scene func() magpieScene, totals func() kongproto.MagpieTotals) {
	m, p := &pg.Magpie, pg.p
	name := i.name(pg.tx)
	chosen := live.Of(func() bool { return m.measure == i })
	btn := ui.ButtonBase().Key("usage-magpie-figure-"+string(rune('0'+i))).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Align(s.Stretch),
		s.When(live.Of(func() bool { return m.measure != i }), kit.Hovered(s.Background(p.Hover))), s.Pressed(s.Background(p.Pressed))).
		Label(name).AccessSelected(chosen).OnClick(func() {
		kit.PlayTouchHapticSelection()
		m.measure = i
	})
	if i > 0 {
		btn.Style(s.BorderWidth(0, 0, 0, 1), s.BorderColor(p.Border))
	}
	size, padX, padY := kit.FontDisplay, float32(16), float32(13)
	if pg.compact {
		size, padX, padY = kit.FontHeading, 10, 11
	}
	value := live.Of(func() string {
		if scene().running == 0 {
			return "–"
		}
		return i.text(pg.tx, totals())
	})
	share := func() string { // of the requests that failed
		all := totals()
		if i != magpieFailed || pg.compact || scene().running == 0 || all.Failed == 0 {
			return ""
		}
		return kongproto.FormatPercent(float64(all.Failed) / float64(max(all.Requests, 1)))
	}
	btn.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(padY, padX), s.Gap(3)).Children(func() {
			ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.When(chosen, s.TextColor(p.Text)))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Baseline), s.FontFeatures("tnum")).Children(func() {
				ui.Text(value).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
				live.Show(func() bool { return share() != "" }, func() {
					ui.Text(live.Of(share)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				})
			})
		})
	})
}

// magpieHead is the line over the bars: what they count, how to go back, and
// what a click on the marked bar does.
func (pg page) magpieHead(scene func() magpieScene, marked func() int) {
	u, m, p, tx := pg.Controller, &pg.Magpie, pg.p, pg.tx
	size := kit.WorkspaceControlSize(24)
	opened := func() string {
		if n := len(m.opened); n > 0 {
			return m.opened[n-1].title(tx)
		}
		return ""
	}
	live.Show(func() bool { return len(m.opened) > 0 }, func() {
		ui.ButtonBase().Key("usage-magpie-back").Style(s.Width(size), s.Height(size), s.Margin(0, -4, 0, -9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Label(tx.UsageMagpieBack()).Tooltip(tx.UsageMagpieBack()).OnClick(func() {
			kit.PlayTouchHapticSelection()
			u.closeMagpieSpan()
		}).Children(func() { kit.BackIcon.StandardView(p.Muted) })
		ui.Text(live.Of(opened)).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
	})
	live.Show(func() bool { return scene().running > 0 }, func() {
		ui.Text(live.Of(func() string { return scene().title() })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
	})
	live.From(func() magpiePick { return m.pick }, func(pick magpiePick) {
		if pick.list == 0 {
			return
		}
		strong := s.Background(p.Accent.Alpha(0.24))
		ui.ButtonBase().Key("usage-magpie-picked").Style(s.Height(24), s.Padding(0, 9, 0, 10), s.Radius(12), s.Gap(6), s.Direction(s.Horizontal), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Background(p.Accent.Alpha(0.14)), kit.Hovered(strong), s.Pressed(strong)).
			Label(tx.UsageMagpieUnpick(pick.name)).Tooltip(tx.UsageMagpieUnpick(pick.name)).OnClick(func() {
			kit.PlayTouchHapticSelection()
			u.pickMagpieRow(pick)
		}).Children(func() {
			ui.Text(pick.name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			kit.CloseIcon.View(9, p.Accent)
		})
	})
	ui.Box().Style(s.Grow(1))
	span := func() (magpieSpan, bool) {
		if at := marked(); at >= 0 {
			return scene().span(at)
		}
		return magpieSpan{}, false
	}
	live.Show(func() bool { _, ok := span(); return ok }, func() {
		if !kit.UsesTouchControls() {
			ui.Text(tx.UsageMagpieClickToOpen()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Tertiary), s.SingleLine(true), s.NoShrink(true))
			return
		}
		text := live.Of(func() string {
			if at, _ := span(); at.since != at.until {
				return tx.UsageMagpieOpenWeek()
			}
			return tx.UsageMagpieOpenDay()
		})
		open := ui.ButtonBase().Key("usage-magpie-open").Style(s.Height(size), s.Margin(0, -4, 0, 0), s.Gap(2), s.Direction(s.Horizontal), s.Align(s.Center), s.NoShrink(true)).Label(text).OnClick(func() {
			if at, ok := span(); ok {
				kit.PlayTouchHapticSelection()
				u.openMagpieSpan(at)
			}
		})
		kit.ApplyTouchPressScale(open, 0.95, kit.MotionContextDisabled())
		open.Children(func() {
			ui.Text(text).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			kit.ForwardIcon.StandardView(p.Accent)
		})
	})
}

// magpieNothing stands where the bars go while there are none.
func (pg page) magpieNothing(scene func() magpieScene, height float32) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	type nothing struct {
		waiting   bool
		why       string
		configure string // the device that can be told where its Magpie is
	}
	live.From(func() nothing {
		if !u.magpieAnswered(u.magpieQuestion()) {
			return nothing{waiting: true}
		}
		now := nothing{why: tx.UsageMagpieNone()}
		switch ids := u.magpieHostIDs(u.usageSelectedHostIDs()); len(ids) {
		case 0:
			now.why = tx.UsageEmptyHosts()
		case 1:
			now.why, _ = u.magpieState(tx, ids[0], scene().question)
			if u.magpieSettable(ids[0]) {
				now.configure = ids[0]
			}
		}
		return now
	}, func(now nothing) {
		place := s.Of(s.Width(s.Fill), s.Height(height), s.Align(s.Center), s.Justify(s.Center))
		if now.waiting {
			kit.ShowLoadingLate(ui.Box().Key("usage-magpie-loading").Style(place)).Children(func() {
				kit.RenderPixelOrbitSpinner(16, pg.t.Dark, p, kit.MotionContextDisabled())
			})
			return
		}
		ui.Column().Key("usage-magpie-none").Style(place, s.Gap(12)).Children(func() {
			kit.RenderEmptyMark(p)
			ui.Text(now.why).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(360))
			if now.configure != "" {
				kit.SettingsButton("usage-magpie-set-address", p, tx.UsageMagpieAddress()).OnClick(func() { u.openMagpieAddress(now.configure) })
			}
		})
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

func (sc magpieScene) tip(name string, t kongproto.MagpieTotals) string {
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

func (u *Controller) magpieRows(sc magpieScene, list magpieList) []magpieRow {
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

// magpieDevices are the lines of the devices with a Magpie, those that say
// nothing at the end.
func (u *Controller) magpieDevices(sc magpieScene) []magpieRow {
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
	return append(rows, silent...)
}

// magpieList is a card with the most important rows, and the others once they
// are asked for.
func (pg page) magpieList(key, title string, scene func() magpieScene, of func() []magpieRow, look ...s.Attr) {
	m, p, tx := &pg.Magpie, pg.p, pg.tx
	rows := live.Memo(of)
	limit := func() int {
		most := 7
		if pg.compact {
			most = 5
		}
		all := rows()
		if len(all) == most+1 {
			most++ // the last one takes no more room than the button for it
		}
		for i, r := range all {
			if r.picked {
				most = max(most, i+1)
			}
		}
		return most
	}
	ui.Column().Key(key).Style(pg.card(kit.PhoneCardRadius), s.Padding(12, 8, 8, 8)).Style(look...).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(20), s.Padding(0, 8), s.Margin(0, 0, 6, 0), s.Gap(8), s.Align(s.Center), s.FontSize(kit.FontLabel)).Children(func() {
			ui.Text(title).Style(s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
			ui.Text(live.Of(func() string { return scene().measure.name(tx) })).Style(s.TextColor(p.Tertiary), s.SingleLine(true))
		})
		live.Show(func() bool { return len(rows()) == 0 }, func() {
			ui.Text(live.Of(func() string {
				if scene().measure == magpieFailed {
					return tx.UsageMagpieNoFailures()
				}
				return tx.UsageEmptyActivity()
			})).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.Margin(5, 8))
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			live.Each(func() []magpieRow {
				all := rows()
				if m.unfolded[title] {
					return all
				}
				return all[:min(limit(), len(all))]
			}, func(r magpieRow) string { return r.key }, func(_ string, row func() magpieRow) { pg.magpieRow(scene, row) })
		})
		live.Show(func() bool { return len(rows()) > limit() }, func() {
			text := live.Of(func() string {
				if m.unfolded[title] {
					return tx.AgentToolShowLess()
				}
				return tx.UsageMagpieShowAll(len(rows()))
			})
			more := ui.ButtonBase().Key("usage-magpie-more").Style(s.Height(kit.WorkspaceControlSize(28)), s.Padding(0, 8), s.Direction(s.Horizontal), s.Align(s.Center), s.AlignSelf(s.Start), s.TextColor(p.Muted), kit.Hovered(s.TextColor(p.Text)), s.Pressed(s.TextColor(p.Text)))
			more.Label(text).OnClick(func() {
				if m.unfolded == nil {
					m.unfolded = make(map[string]bool)
				}
				m.unfolded[title] = !m.unfolded[title]
			}).Children(func() { ui.Text(text).Style(s.FontSize(kit.FontLabel), s.SingleLine(true)) })
		})
	})
}

func (pg page) magpieRow(scene func() magpieScene, now func() magpieRow) {
	p := pg.p
	height := float32(30)
	if pg.compact {
		height = 42
	}
	row := ui.ButtonBase().Key("row-"+ui.Untrack(now).key).Style(s.Width(s.Fill), s.Height(height), s.Padding(0, magpieRowInset), s.Radius(6), s.Gap(7), s.Direction(s.Horizontal), s.Align(s.Center),
		s.When(live.Of(func() bool { return now().onClick != nil }), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))),
		s.When(live.Of(func() bool { return now().faded }), s.Opacity(0.5))).
		Label(live.Of(func() string { return strings.TrimSpace(now().name + " " + now().value) })).Tooltip(live.Of(func() string { return now().tip })).
		AccessSelected(live.Of(func() bool { return now().picked })).
		OnClick(func() {
			if r := now(); r.onClick != nil {
				kit.PlayTouchHapticSelection()
				r.onClick()
			}
		})
	tint := ui.NewMemo(live.Of(func() s.Color {
		switch r := now(); {
		case r.picked:
			return p.Accent.Alpha(0.24)
		case scene().measure == magpieFailed && r.value != "":
			return p.Danger.Alpha(0.14)
		}
		return p.Text.Alpha(0.065)
	}))
	share := kit.Moving(func() float32 { return now().share }, kit.MotionControlAnim(kit.MotionContextMode()), kit.MotionContextDisabled())
	row.Draw(func(pt *ui.Painter, at ui.Rect) {
		// One that ends before the name does would only smudge the edge.
		if wide := at.W * min(share.Peek(), 1); wide > magpieRowInset {
			pt.FillRadii(ui.Rect{X: at.X, Y: at.Y, W: wide, H: at.H}, [4]float32{6, 3, 3, 6}, tint.Peek())
		}
	})
	ui.Watch(tint.Get, func(s.Color, s.Color) { row.Repaint() })
	ui.Watch(share.Get, func(float32, float32) { row.Repaint() })
	type words struct {
		name, note, value string
		picked            bool
	}
	line, quiet := s.Of(s.SingleLine(true), s.Ellipsis("…")), s.Of(s.FontSize(kit.FontLabel), s.TextColor(p.Tertiary))
	row.Children(func() {
		live.From(func() words { r := now(); return words{r.name, r.note, r.value, r.picked} }, func(r words) {
			name := ui.Text(r.name).Style(line, s.FontSize(kit.FontBody), s.TextColor(p.Text), s.Shrink(1), s.MinWidth(0))
			if r.picked {
				name.Style(s.FontWeight(kit.WeightMedium))
			}
			if r.value == "" {
				name.Style(s.TextColor(p.Muted), s.NoShrink(true), s.MaxWidth(150))
				ui.Text(r.note).Style(line, quiet, s.TextAlign(s.End), s.Grow(1), s.Shrink(1), s.MinWidth(0))
				return
			}
			ui.Text(r.note).Style(line, quiet, s.Grow(1), s.Shrink(3), s.MinWidth(0))
			ui.Text(r.value).Style(s.SingleLine(true), s.FontSize(kit.FontBody), s.FontFeatures("tnum"), s.TextColor(p.Text), s.NoShrink(true))
		})
	})
}
