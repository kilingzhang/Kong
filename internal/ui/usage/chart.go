package usage

import (
	"math"
	"sort"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type usageChartPoint struct {
	key        string
	label      string
	byProvider map[kongproto.ProviderKind]float64
	total      float64
}

func usageBuildChartSeries(
	win kongproto.Window,
	merged kongproto.MergedUsage,
	metric string,
	tx locales.Messages,
) ([]usageChartPoint, []kongproto.ProviderKind) {
	isCost := metric != "tokens"
	var keys []string
	if win.Resolution == kongproto.ResolutionHour {
		keys = kongproto.EnumerateHourStarts(win.SinceTime, win.UntilTime)
	} else {
		keys = kongproto.EnumerateDays(win.SinceDay, win.UntilDay)
	}
	points := make([]usageChartPoint, 0, len(keys))
	for _, k := range keys {
		lbl := usageFormatDayLabel(k, tx)
		if win.Resolution == kongproto.ResolutionHour {
			lbl = usageFormatHourLabel(k, tx)
		}
		pt := usageChartPoint{
			key:        k,
			label:      lbl,
			byProvider: make(map[kongproto.ProviderKind]float64, len(merged.ActiveProviders)),
		}
		if per, ok := merged.Periods[k]; ok {
			if isCost {
				pt.total = per.CostUSD
			} else {
				pt.total = float64(per.Totals.Total())
			}
			for prov, pp := range per.ByProvider {
				v := float64(pp.Totals.Total())
				if isCost {
					v = pp.CostUSD
				}
				pt.byProvider[prov] = v
			}
		}
		points = append(points, pt)
	}

	seriesOrder := append([]kongproto.ProviderKind(nil), merged.ActiveProviders...)
	sort.SliceStable(seriesOrder, func(i, j int) bool {
		pi := merged.Providers[seriesOrder[i]]
		pj := merged.Providers[seriesOrder[j]]
		vi := float64(pi.Totals.Total())
		vj := float64(pj.Totals.Total())
		if isCost {
			vi = pi.CostUSD
			vj = pj.CostUSD
		}
		if math.Abs(vi-vj) > 1e-9 {
			return vi > vj
		}
		return seriesOrder[i] < seriesOrder[j]
	})
	return points, seriesOrder
}

func niceChartScale(peak float64, tickCount int) (float64, []float64) {
	if tickCount < 2 {
		tickCount = 4
	}
	if peak <= 0 || math.IsNaN(peak) || math.IsInf(peak, 0) {
		ticks := make([]float64, tickCount+1)
		return 1, ticks
	}
	rawStep := peak / float64(tickCount)
	pow := math.Pow(10, math.Floor(math.Log10(rawStep)))
	norm := rawStep / pow
	niceNorm := 10.0
	switch {
	case norm <= 1:
		niceNorm = 1
	case norm <= 2:
		niceNorm = 2
	case norm <= 5:
		niceNorm = 5
	}
	step := niceNorm * pow
	top := step * float64(tickCount)
	ticks := make([]float64, tickCount+1)
	for i := 0; i <= tickCount; i++ {
		ticks[i] = float64(i) * step
	}
	return top, ticks
}

func monotoneTangents(xs, ys []float64) []float64 {
	n := len(xs)
	m := make([]float64, n)
	if n < 2 {
		return m
	}
	d := make([]float64, n-1)
	for i := 0; i < n-1; i++ {
		dx := xs[i+1] - xs[i]
		if dx != 0 {
			d[i] = (ys[i+1] - ys[i]) / dx
		}
	}
	m[0] = d[0]
	m[n-1] = d[n-2]
	for i := 1; i < n-1; i++ {
		if d[i-1]*d[i] <= 0 {
			m[i] = 0
		} else {
			m[i] = (d[i-1] + d[i]) * 0.5
		}
	}
	for i := 0; i < n-1; i++ {
		if d[i] == 0 {
			m[i] = 0
			m[i+1] = 0
			continue
		}
		a := m[i] / d[i]
		b := m[i+1] / d[i]
		sq := a*a + b*b
		if sq > 9 {
			tau := 3.0 / math.Sqrt(sq)
			m[i] = tau * a * d[i]
			m[i+1] = tau * b * d[i]
		}
	}
	return m
}

func buildMonotoneSplinePaths(xs, ys []float64, baseY float64) (line *ui.Path, area *ui.Path) {
	line = &ui.Path{}
	area = &ui.Path{}
	line.Cap(ui.RoundCap).Join(ui.RoundJoin)
	n := len(xs)
	if n == 0 {
		return line, area
	}
	if n == 1 {
		line.MoveTo(float32(xs[0]), float32(ys[0])).LineTo(float32(xs[0])+0.5, float32(ys[0]))
		area.MoveTo(float32(xs[0]), float32(baseY)).LineTo(float32(xs[0]), float32(ys[0])).LineTo(float32(xs[0])+0.5, float32(ys[0])).LineTo(float32(xs[0])+0.5, float32(baseY)).Close()
		return line, area
	}
	tangents := monotoneTangents(xs, ys)
	line.MoveTo(float32(xs[0]), float32(ys[0]))
	area.MoveTo(float32(xs[0]), float32(baseY)).LineTo(float32(xs[0]), float32(ys[0]))
	for i := 0; i < n-1; i++ {
		dx := (xs[i+1] - xs[i]) / 3.0
		c1x := float32(xs[i] + dx)
		c1y := float32(ys[i] + tangents[i]*dx)
		c2x := float32(xs[i+1] - dx)
		c2y := float32(ys[i+1] - tangents[i+1]*dx)
		ex := float32(xs[i+1])
		ey := float32(ys[i+1])
		line.CubeTo(c1x, c1y, c2x, c2y, ex, ey)
		area.CubeTo(c1x, c1y, c2x, c2y, ex, ey)
	}
	area.LineTo(float32(xs[n-1]), float32(baseY)).Close()
	return line, area
}

func formatChartTick(v float64, isCost bool) string {
	if isCost {
		if v == 0 {
			return "$0"
		}
		if v < 1 {
			return kongproto.FormatUSD(v)
		}
		if math.Abs(v-math.Round(v)) < 0.005 {
			return "$" + kongproto.FormatCount(int64(math.Round(v)))
		}
		return kongproto.FormatUSD(v)
	}
	if v == 0 {
		return "0"
	}
	return kongproto.FormatTokens(int64(math.Round(v)))
}

// chart is a line for each provider over the time of a window.
type chart struct {
	page
	cost   bool // counts money, not tokens
	points []usageChartPoint
	lines  []chartLine
	ticks  []float64
	top    float64 // the number at the highest tick
	placed ui.Rect // where the lines are drawn
}

type chartLine struct {
	provider kongproto.ProviderKind
	color    s.Color
	y        []float64 // over the points, none where there is nothing to draw
	line     *ui.Path
	area     *ui.Path
}

const (
	chartHeight = float32(196)
	chartAxisW  = float32(54)
	chartTop    = float32(8) // room over the highest tick, and under the lowest
	chartBottom = float32(6)
)

// chart draws the numbers of sum, those of a single provider in the accent color.
func (pg page) chart(key string, win kongproto.Window, sum kongproto.MergedUsage, metric string, single bool) {
	points, series := usageBuildChartSeries(win, sum, metric, pg.tx)
	quiet := s.Of(s.FontSize(kit.FontCaption), s.TextColor(pg.p.Muted), s.SingleLine(true))
	if len(points) == 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(180), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(pg.tx.UsageChartNoData()).Style(s.FontSize(kit.FontBody), s.TextColor(pg.p.Muted))
		})
		return
	}
	ch := &chart{page: pg, cost: metric != "tokens", points: points}
	peak := 0.0
	for _, prov := range series {
		color := usageProviderSeriesColor(pg.t, pg.p, prov)
		if single {
			color = pg.p.Accent
		}
		ch.lines = append(ch.lines, chartLine{provider: prov, color: color})
		for _, point := range points {
			peak = max(peak, point.byProvider[prov])
		}
	}
	ch.top, ch.ticks = niceChartScale(peak, 4)

	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Width(chartAxisW), s.Height(chartHeight), s.NoShrink(true), s.Padding(chartTop-6, 0, chartBottom-6, 0), s.Justify(s.SpaceBetween), s.Align(s.End)).Children(func() {
				for i := len(ch.ticks) - 1; i >= 0; i-- {
					ui.Text(formatChartTick(ch.ticks[i], ch.cost)).Style(quiet, s.FontFeatures("tnum"))
				}
			})
			ch.plot(key + "-plot")
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, chartAxisW+8), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(points[0].label).Style(quiet)
			if len(points) >= 3 {
				ui.Text(points[len(points)/2].label).Style(quiet)
			}
			if len(points) >= 2 {
				ui.Text(points[len(points)-1].label).Style(quiet)
			}
		})
	})
}

// pointed tells show where the mouse is over plot, or where a finger presses it,
// and with in false once it is gone.
func pointed(plot ui.Element, show func(x, y float32, in bool)) {
	plot.OnPointerMove(func(x, y float32) { show(x, y, true) })
	plot.OnHover(func(in bool) {
		if !in {
			show(0, 0, false)
		}
	})
	plot.OnPointer(func(ev ui.PointerEvent) {
		lifted := ev.Kind == ui.PointerCancel || ev.Kind == ui.PointerRelease && ev.Pointer == ui.PointerTouch
		show(ev.X, ev.Y, !lifted)
	})
}

type chartSpot struct {
	at ui.Point
	in bool
}

func (ch *chart) plot(key string) {
	plot := ui.Box().Key(key).DragAxis(s.Horizontal).Style(s.Grow(1), s.MinWidth(0), s.Height(chartHeight))
	spot := ui.NewSignal(chartSpot{})
	pointed(plot, func(x, y float32, in bool) { spot.Set(chartSpot{ui.Point{X: x, Y: y}, in}) })
	marked := ui.NewMemo(func() int {
		here, w := spot.Get(), plot.Size().Get().Width
		if !here.in || w <= 20 {
			return -1
		}
		last := len(ch.points) - 1
		return max(0, min(last, int(math.Round(float64(here.at.X/w)*float64(last)))))
	})
	plot.Draw(func(pt *ui.Painter, r ui.Rect) { ch.paint(pt, r, marked.Peek()) })
	ui.Watch(marked.Get, func(int, int) { plot.Repaint() })
	plot.Children(func() {
		ui.Show(func() bool { return marked.Get() >= 0 }, func() { ch.tooltip(plot, spot, marked) })
	})
}

// tooltip is what the marked point stands for, beside the pointer.
func (ch *chart) tooltip(plot ui.Element, spot *ui.Signal[chartSpot], marked ui.Reader[int]) {
	p := ch.p
	ground, border := ch.host.PopoverSurface(ch.t, p)
	const width = float32(176)
	height := float32(42 + len(ch.lines)*20)
	if len(ch.lines) > 1 {
		height += 24
	}
	tip := ui.Column().Style(s.Position(s.Absolute), s.Width(width), s.Padding(8, 10), s.Gap(4), s.Radius(10), s.Background(ground), s.BorderWidth(1), s.BorderColor(border), s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.22)}),
		s.Left(func() float32 {
			x := spot.Get().at.X
			if x+14+width > plot.Size().Get().Width {
				return max(4, x-width-14)
			}
			return x + 14
		}),
		s.Top(func() float32 { return max(chartTop, min(chartHeight-height-4, spot.Get().at.Y-16)) })).
		PassThrough(true).IgnoreInput(true)
	if !kit.MotionContextDisabled() {
		tip.Style(ui.Animate(&ui.Transition{
			Position: true, Pose: true, Opacity: true, Animation: ui.Animation{Duration: 95 * time.Millisecond, Ease: kit.MotionEaseOut}, ExitDuration: 75 * time.Millisecond,
		}), s.Enter(s.Scale(0.96), s.Opacity(0)), s.Exit(s.Opacity(0)))
	}
	amount := func(v float64) string {
		if ch.cost {
			return kongproto.FormatUSD(v)
		}
		return kongproto.FormatTokens(int64(math.Round(v)))
	}
	text := s.Of(s.FontSize(kit.FontCaption), s.SingleLine(true))
	// It keeps the last point it stood for while it fades.
	point := func(tell func(usageChartPoint) string) func() string {
		last := ""
		return func() string {
			if i := marked.Get(); i >= 0 {
				last = tell(ch.points[i])
			}
			return last
		}
	}
	tip.Children(func() {
		ui.Text(point(func(at usageChartPoint) string { return at.label })).Style(text, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		for _, line := range ch.lines {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(2), s.NoShrink(true), s.Background(line.color))
				ui.Text(kit.ProviderDisplayName(line.provider)).Style(text, s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0))
				ui.Text(point(func(at usageChartPoint) string { return amount(at.byProvider[line.provider]) })).Style(text, s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(p.Text))
			})
		}
		if len(ch.lines) < 2 {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(p.Border), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(ch.tx.UsageChartTotal()).Style(text, s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted))
			ui.Text(point(func(at usageChartPoint) string { return amount(at.total) })).Style(text, s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(p.Text))
		})
	})
}

// place shapes the lines for a plot at r.
func (ch *chart) place(r ui.Rect) {
	if ch.placed == r {
		return
	}
	ch.placed = r
	ground, high := float64(r.Y+r.H-chartBottom), float64(r.H-chartTop-chartBottom)
	xs := make([]float64, len(ch.points))
	for i := range xs {
		xs[i] = float64(ch.x(r, i))
	}
	for l := range ch.lines {
		line := &ch.lines[l]
		ys, some := make([]float64, len(ch.points)), false
		for i, point := range ch.points {
			v := point.byProvider[line.provider]
			some = some || v > 0
			ys[i] = ground - max(0, min(1, v/ch.top))*high
		}
		if some || len(ch.lines) == 1 {
			line.y = ys
			line.line, line.area = buildMonotoneSplinePaths(xs, ys, ground)
		}
	}
}

func (ch *chart) x(r ui.Rect, i int) float32 {
	if len(ch.points) == 1 {
		return r.X + r.W/2
	}
	return r.X + r.W*float32(i)/float32(len(ch.points)-1)
}

func (ch *chart) paint(pt *ui.Painter, r ui.Rect, marked int) {
	ch.place(r)
	p := ch.p
	grid := p.Text.Alpha(0.08)
	if ch.t.Dark {
		grid = p.Text.Alpha(0.10)
	}
	high := r.H - chartTop - chartBottom
	for i := range ch.ticks {
		y := r.Y + r.H - chartBottom - high*float32(i)/float32(len(ch.ticks)-1)
		pt.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 0.75}, grid, 0)
	}
	for _, line := range ch.lines {
		if line.y != nil {
			pt.FillPath(line.area, line.color.Alpha(0.12))
			pt.StrokePath(line.line, 2, line.color)
		}
	}
	if marked < 0 {
		return
	}
	x := ch.x(r, marked)
	pt.Fill(ui.Rect{X: x - 0.5, Y: r.Y + chartTop, W: 1, H: high}, p.Text.Alpha(0.28), 0)
	for _, line := range ch.lines {
		if line.y != nil {
			y := float32(line.y[marked])
			pt.FillPath((&ui.Path{}).Circle(x, y, 4.2), p.SurfaceRaised)
			pt.FillPath((&ui.Path{}).Circle(x, y, 3), line.color)
		}
	}
}
