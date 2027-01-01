package answerview

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// chartLabelSize is the size of axis labels.
	chartLabelSize = 10.5
	// chartPlotPad keeps the top tick's label and the line's dots
	// inside the plot.
	chartPlotPad = 7
	// chartGap is the room between the value axis and the plot.
	chartGap = 6
)

func (d part) chart(blk genui.UIBlock) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		d.blockTitle(blk.Title)
		if blk.Kind == "progress" {
			d.progress(blk)
			return
		}
		if n, lo, hi := chartRange(blk); n > 0 {
			// A low plot has room for fewer values on its axis.
			ui.DynamicOn(func() bool { return d.plotHeight() < 150 }, func(low bool) {
				steps := 4
				if low {
					steps = 3
				}
				d.newChart(blk, n, lo, hi, steps).draw()
			})
		}
	})
}

func (v View) seriesColor(tone string, i int) s.Color {
	if normalizeTone(tone) != "neutral" {
		return v.tone(tone)
	}
	switch i % 6 {
	case 0:
		return v.P.Accent
	case 1:
		return v.tone("positive")
	case 2:
		return v.tone("warn")
	case 3:
		if v.T.Dark {
			return s.RGB(173, 123, 249)
		}
		return s.RGB(146, 79, 247)
	case 4:
		return v.tone("negative")
	}
	if v.T.Dark {
		return s.RGB(100, 210, 255)
	}
	return s.RGB(0, 136, 204)
}

// progressMax is the value a progress bar is full at: 100 for
// percentages and plain scores, else the largest value.
func progressMax(blk genui.UIBlock) float64 {
	maxVal := 0.0
	for _, one := range blk.Series {
		for _, v := range one.Values {
			maxVal = max(maxVal, v)
		}
	}
	unit := strings.TrimSpace(blk.Unit)
	if unit == "%" || (unit == "" && maxVal <= 100) {
		return 100
	}
	if maxVal <= 0 {
		return 1
	}
	return maxVal
}

func (v View) progress(blk genui.UIBlock) {
	if len(blk.Series) == 0 {
		return
	}
	series, full := blk.Series[0], progressMax(blk)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(9), s.FontSize(v.fs(kit.FontLabel))).Children(func() {
		for i, value := range series.Values {
			label := fmt.Sprintf("#%d", i+1)
			if i < len(blk.Labels) && strings.TrimSpace(blk.Labels[i]) != "" {
				label = blk.Labels[i]
			}
			fill, frac := v.seriesColor(series.Tone, i), float32(max(0, min(1, value/full)))
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Start)).Children(func() {
					ui.Text(label).Style(s.TextColor(v.P.Text), s.Grow(1), s.Basis(0), s.MinWidth(0), s.MaxLines(2))
					ui.Text(formatChartNumber(value, blk.Unit)).Style(s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"),
						s.TextColor(v.Tones.Secondary), s.SingleLine(true), s.NoShrink(true))
				})
				ui.Box().Style(s.Width(s.Fill), s.Height(8), s.Radius(4), s.Background(v.P.Text.Alpha(0.08))).Draw(func(pt *ui.Painter, r ui.Rect) {
					if frac > 0 {
						pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(3, r.W*frac), H: r.H}, fill, r.H/2)
					}
				})
			})
		}
	})
}

// chartRange is the span of values a bar or line chart plots. Bars
// always have zero inside it, so they grow from a real baseline; stacked
// bars add their positive and their negative parts apart. Lines start near
// their values when those sit far from zero, so a trend between 118 and 180
// uses the plot's height rather than its top third.
func chartRange(blk genui.UIBlock) (pointCount int, lo, hi float64) {
	for _, one := range blk.Series {
		pointCount = max(pointCount, len(one.Values))
	}
	dataLo, dataHi := math.Inf(1), math.Inf(-1)
	for i := 0; i < pointCount; i++ {
		if blk.Stacked && blk.Kind == "bar" {
			pos, neg := 0.0, 0.0
			for _, one := range blk.Series {
				if i < len(one.Values) {
					if v := one.Values[i]; v > 0 {
						pos += v
					} else {
						neg += v
					}
				}
			}
			dataHi, dataLo = max(dataHi, pos), min(dataLo, neg)
			continue
		}
		for _, one := range blk.Series {
			if i < len(one.Values) {
				dataHi, dataLo = max(dataHi, one.Values[i]), min(dataLo, one.Values[i])
			}
		}
	}
	if dataLo > dataHi {
		return pointCount, 0, 0
	}
	lo, hi = min(0, dataLo), max(0, dataHi)
	if blk.Kind == "line" {
		// Values spanning less than half their distance from zero.
		switch {
		case dataLo > 0 && dataHi-dataLo < dataHi*0.5:
			lo = dataLo
		case dataHi < 0 && dataHi-dataLo < -dataLo*0.5:
			hi = dataHi
		}
	}
	return pointCount, lo, hi
}

// chartTicks picks round axis values covering lo..hi with about
// count steps: 0, 25, 50, 75, 100 rather than 0, 23.4, 46.8.
func chartTicks(lo, hi float64, count int) (ticks []float64, step float64) {
	if count < 1 {
		count = 1
	}
	if hi <= lo {
		hi = lo + 1
	}
	raw := (hi - lo) / float64(count)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step = mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*mag*(1+1e-9) {
			step = m * mag
			break
		}
	}
	start := math.Floor(lo/step+1e-9) * step
	end := math.Ceil(hi/step-1e-9) * step
	for v := start; v <= end+step*1e-6; v += step {
		ticks = append(ticks, math.Round(v/step)*step)
	}
	return ticks, step
}

// chartPlot maps values to the plot's height.
type chartPlot struct {
	lo, hi float64
	top    float32
	usable float32
}

func newChartPlot(lo, hi float64, height float32) chartPlot {
	return chartPlot{lo: lo, hi: hi, top: chartPlotPad, usable: max(1, height-2*chartPlotPad)}
}

// y is the vertical position of v, from the plot's top.
func (p chartPlot) y(v float64) float32 {
	if p.hi <= p.lo {
		return p.top + p.usable
	}
	return p.top + float32((p.hi-v)/(p.hi-p.lo))*p.usable
}

// chartPointX is the horizontal center of point i of n in a plot w
// wide: bars sit in the middle of equal slots, line points run edge to edge.
func chartPointX(bar bool, i, n int, w float32) float32 {
	if bar {
		return (float32(i) + 0.5) * w / float32(max(1, n))
	}
	if n <= 1 {
		return w / 2
	}
	return float32(i) / float32(n-1) * w
}

// chartPointAt is the point nearest x in a plot w wide.
func chartPointAt(bar bool, x float32, n int, w float32) int {
	if n <= 1 || w <= 0 {
		return 0
	}
	if bar {
		return max(0, min(n-1, int(x/w*float32(n))))
	}
	return max(0, min(n-1, int(math.Round(float64(x/w*float32(n-1))))))
}

// chartLabelGap is the least room between two axis labels.
const chartLabelGap = 8

// chartLabelLeft is where a label width wide starts under the point
// at x, kept inside a plot w wide.
func chartLabelLeft(x, width, w float32) float32 {
	return max(0, min(w-width, x-width/2))
}

// chartXLabels picks which point labels the axis shows, given how
// wide each one draws: every step-th point from the first, at the smallest
// step whose labels fit side by side without touching, so the labels keep
// a regular rhythm, and the last point too when it fits after them.
func chartXLabels(bar bool, widths []float32, n int, w float32) []int {
	n = min(n, len(widths))
	if n == 0 || w <= 0 {
		return nil
	}
	if n == 1 {
		return []int{0}
	}
	fits := func(picked []int) bool {
		prevRight := float32(math.Inf(-1))
		for _, i := range picked {
			left := chartLabelLeft(chartPointX(bar, i, n, w), widths[i], w)
			if left < prevRight+chartLabelGap {
				return false
			}
			prevRight = left + widths[i]
		}
		return true
	}
	for step := 1; step < n; step++ {
		var picked []int
		for i := 0; i < n; i += step {
			picked = append(picked, i)
		}
		if !fits(picked) {
			continue
		}
		if last := n - 1; picked[len(picked)-1] != last && fits(append(picked, last)) {
			picked = append(picked, last)
		}
		return picked
	}
	// Even two labels crowd each other: the first alone says where the
	// series starts.
	return []int{0}
}

// chartTickLabels are the value axis's labels, top last. A percent
// sign follows every value; any other unit only the top one, as "2,000 k",
// so the axis stays narrow.
func chartTickLabels(ticks []float64, step float64, unit string) []string {
	unit = strings.TrimSpace(unit)
	labels := make([]string, len(ticks))
	for i, v := range ticks {
		tickUnit := ""
		if unit == "%" || i == len(ticks)-1 {
			tickUnit = unit
		}
		labels[i] = formatChartAxisNumber(v, step, tickUnit)
	}
	return labels
}

func (v View) plotHeight() float32 {
	if h := v.PlotHeight(); h > 0 {
		return h
	}
	if v.compact() {
		return 144
	}
	return 168
}

// chart is a bar or line chart as it is drawn.
type chart struct {
	part
	blk genui.UIBlock
	bar bool
	// n is how many points it plots.
	n int
	// ticks are the values its axis names, with labels.
	ticks  []float64
	labels []string
	// gutter is the width of the value axis.
	gutter float32
	colors []s.Color
	// plotW tells the plot's width, active the point inspected, -1 for none.
	plotW  func() float32
	active func() int
}

func (d part) newChart(blk genui.UIBlock, n int, lo, hi float64, steps int) *chart {
	ticks, step := chartTicks(lo, hi, steps)
	ch := &chart{part: d, blk: blk, bar: blk.Kind == "bar", n: n, ticks: ticks, labels: chartTickLabels(ticks, step, blk.Unit), gutter: 14}
	for _, label := range ch.labels {
		// Tabular figures run a little wider than the measured text.
		ch.gutter = max(ch.gutter, measure(label, d.fs(chartLabelSize), kit.WeightRegular)*1.06+6)
	}
	ch.gutter = min(ch.gutter, d.fs(72))
	for i, series := range blk.Series {
		ch.colors = append(ch.colors, d.seriesColor(series.Tone, i))
	}
	return ch
}

func (ch *chart) scale() chartPlot {
	return newChartPlot(ch.ticks[0], ch.ticks[len(ch.ticks)-1], ch.plotHeight())
}

func (ch *chart) draw() {
	size := ch.fs(chartLabelSize)
	// The legend stands above the plot, which tells it the point inspected.
	ch.active = live.Just(-1)
	legend := ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.GapX(12), s.GapY(4), s.MinHeight(16), s.FontSize(ch.fs(kit.FontLabel)))
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(chartGap), s.Align(s.Start)).Children(func() {
		ui.Box().Style(s.Width(ch.gutter), s.Height(ch.plotHeight), s.NoShrink(true)).Children(func() {
			// Labels hang from the axis's right edge, so a label longer
			// than estimated grows into the margin rather than losing
			// digits.
			for i, value := range ch.ticks {
				ui.Text(ch.labels[i]).Style(s.FontSize(size), s.FontFeatures("tnum"), s.TextColor(ch.Tones.Secondary), s.SingleLine(true),
					s.Position(s.Absolute), s.Right(2), s.Top(func() float32 { return ch.scale().y(value) - size*0.67 }))
			}
		})
		ch.plot()
	})
	legend.Children(ch.legend)
	ch.xLabels(size)
}

// plot draws the chart's field, where a pointer or a tap picks a point.
func (ch *chart) plot() {
	box := ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(ch.plotHeight)).Label(strings.TrimSpace(ch.blk.Title))
	box.Children(func() {
		room := kit.Space()
		ch.plotW = func() float32 {
			if w := room().Width; w > 1 {
				return w
			}
			return max(1, ch.Width()-ch.gutter-chartGap)
		}
	})
	at := func(x float32) int { return chartPointAt(ch.bar, x, ch.n, ch.plotW()) }

	// A tapped point stays picked in the card and in full screen alike;
	// the hover belongs to the chart the mouse is over.
	picked, hovered := kept(&ch.State.points, ch.name, -1), kept(&ch.State.points, ch.key("-hover"), -1)
	over := live.Just(false)
	if !ch.Touch {
		over = kit.Over(box)
		box.OnPointerMove(func(x, _ float32) { hovered.Set(at(x)) })
	}
	ch.active = func() int {
		if i := hovered.Get(); over() && i >= 0 && i < ch.n {
			return i
		}
		if i := picked.Get(); i < ch.n {
			return i
		}
		return -1
	}
	// A tap keeps a point inspected, which is how touch reads values; a
	// second tap on it lets it go.
	pressed := float32(0)
	box.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			pressed = ev.X
		}
	})
	box.OnClick(func() {
		i := at(pressed)
		if i == picked.Peek() {
			i = -1
		}
		picked.Set(i)
		kit.PlayTouchHapticSelection()
	})

	grid, zero := ch.P.Text.Alpha(0.08), ch.P.Text.Alpha(0.22)
	if ch.T.Dark {
		grid, zero = ch.P.Text.Alpha(0.11), ch.P.Text.Alpha(0.3)
	}
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		args := chartPaintArgs{blk: ch.blk, n: ch.n, plot: ch.scale(), active: ch.active(), ink: ch.P.Text, colors: ch.colors}
		for _, value := range ch.ticks {
			col := grid
			if value == 0 {
				col = zero
			}
			pt.Fill(ui.Rect{X: r.X, Y: r.Y + args.plot.y(value) - 0.375, W: r.W, H: 0.75}, col, 0)
		}
		if ch.bar {
			paintBars(pt, r, args)
			return
		}
		paintLines(pt, r, args)
	})
	ui.Watch(ch.active, func(_, _ int) { box.Repaint() })
}

// legend names the series and, for the inspected point, shows its label and
// every series' value. The row keeps its place while nothing is inspected, so
// the plot does not move under a finger that picks a point.
func (ch *chart) legend() {
	point := func() string {
		if i := ch.active(); i >= 0 && i < len(ch.blk.Labels) {
			return strings.TrimSpace(ch.blk.Labels[i])
		}
		return ""
	}
	ui.Show(func() bool { return point() != "" }, func() {
		ui.Text(point).Style(s.FontWeight(kit.WeightStrong), s.TextColor(ch.P.Text), s.SingleLine(true))
	})
	for k, series := range ch.blk.Series {
		said := func() string {
			label := strings.TrimSpace(series.Name)
			if i := ch.active(); i >= 0 && i < len(series.Values) {
				return strings.TrimSpace(label + " " + formatChartNumber(series.Values[i], ch.blk.Unit))
			}
			return label
		}
		ui.Show(func() bool { return said() != "" }, func() {
			ui.Row().Style(s.Gap(5), s.MinWidth(0)).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(ch.colors[k]), s.NoShrink(true))
				ui.Text(said).Style(s.FontFeatures("tnum"), s.TextColor(ch.Tones.Secondary), s.SingleLine(true), s.MinWidth(0))
			})
		})
	}
}

// xLabels names the points under the plot, those there is room for.
func (ch *chart) xLabels(size float32) {
	names := ch.blk.Labels[:min(ch.n, len(ch.blk.Labels))]
	if len(names) == 0 {
		return
	}
	// Each label is as wide as its text; a long one ends in an ellipsis.
	widths := make([]float32, len(names))
	for i, name := range names {
		widths[i] = min(measure(name, size, kit.WeightRegular)+4, ch.fs(96))
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(size*1.35)).Children(func() {
		live.From(func() []int { return chartXLabels(ch.bar, widths, len(names), ch.plotW()) }, func(picked []int) {
			for _, i := range picked {
				ui.Text(names[i]).Style(s.FontSize(size), s.TextColor(ch.Tones.Secondary), s.SingleLine(true), s.TextAlign(s.Center),
					s.Position(s.Absolute), s.Top(0), s.Width(widths[i]), s.Left(func() float32 {
						w := ch.plotW()
						return ch.gutter + chartGap + chartLabelLeft(chartPointX(ch.bar, i, len(names), w), widths[i], w)
					}))
			}
		})
	})
}

type chartPaintArgs struct {
	blk    genui.UIBlock
	n      int
	plot   chartPlot
	active int
	ink    s.Color
	// colors are the series' own.
	colors []s.Color
}

func paintBars(pt *ui.Painter, r ui.Rect, args chartPaintArgs) {
	blk, n, plot := args.blk, args.n, args.plot
	slotW := r.W / float32(n)
	innerGap := min(12, slotW*0.24)
	inner := max(2, slotW-innerGap)
	fillBar := func(x, w float32, from, to float64, colr s.Color, radius float32) {
		y0, y1 := r.Y+plot.y(from), r.Y+plot.y(to)
		top, h := min(y0, y1), float32(math.Abs(float64(y1-y0)))
		if h < 1 && to != from {
			h = 1
			if to > from {
				top = y0 - 1
			}
		}
		if h > 0 {
			pt.Fill(ui.Rect{X: x, Y: top, W: w, H: h}, colr, min(radius, w/2, h/2))
		}
	}
	for i := 0; i < n; i++ {
		x := r.X + float32(i)*slotW + innerGap/2
		if i == args.active {
			pt.Fill(ui.Rect{X: r.X + float32(i)*slotW, Y: r.Y, W: slotW, H: r.H}, args.ink.Alpha(0.05), 4)
		}
		if blk.Stacked {
			pos, neg := 0.0, 0.0
			for k, one := range blk.Series {
				if i >= len(one.Values) || one.Values[i] == 0 {
					continue
				}
				v := one.Values[i]
				colr := args.colors[k]
				if v > 0 {
					fillBar(x, inner, pos, pos+v, colr, 2)
					pos += v
				} else {
					fillBar(x, inner, neg, neg+v, colr, 2)
					neg += v
				}
			}
			continue
		}
		series := max(1, len(blk.Series))
		const barGap = 2
		barW := max(2, (inner-barGap*float32(series-1))/float32(series))
		for k, one := range blk.Series {
			if i < len(one.Values) {
				fillBar(x+float32(k)*(barW+barGap), barW, 0, one.Values[i],
					args.colors[k], 3)
			}
		}
	}
}

func paintLines(pt *ui.Painter, r ui.Rect, args chartPaintArgs) {
	blk, n, plot := args.blk, args.n, args.plot
	if args.active >= 0 && args.active < n {
		hx := r.X + chartPointX(false, args.active, n, r.W)
		pt.Line(hx, r.Y+plot.top, hx, r.Y+plot.top+plot.usable, 1, args.ink.Alpha(0.24))
	}
	// Dots on every point while they stay apart; a dense series shows
	// only the inspected one.
	dots := n <= 1 || r.W/float32(n-1) >= 10
	for k, one := range blk.Series {
		colr := args.colors[k]
		pts := make([][2]float32, 0, len(one.Values))
		for i, v := range one.Values {
			pts = append(pts, [2]float32{r.X + chartPointX(false, i, n, r.W), r.Y + plot.y(v)})
		}
		if len(pts) > 1 {
			pt.StrokePolyline(pts, 2, colr)
		}
		for i, p := range pts {
			radius := float32(2.5)
			switch {
			case i == args.active:
				radius = 4
			case !dots:
				continue
			}
			pt.Fill(ui.Rect{X: p[0] - radius, Y: p[1] - radius, W: radius * 2, H: radius * 2}, colr, radius)
		}
	}
}

// formatChartNumber shows a value as a reader would write it: grouped
// thousands, at most two decimals, and the unit.
func formatChartNumber(v float64, unit string) string {
	decimals := 2
	if math.Abs(v) >= 100 {
		decimals = 1
	}
	return withChartUnit(groupChartDigits(trimChartDecimals(strconv.FormatFloat(v, 'f', decimals, 64))), unit)
}

// formatChartAxisNumber shows an axis value briefly: 12k, 1.5M, and as many
// decimals as the step between values needs.
func formatChartAxisNumber(v, step float64, unit string) string {
	abs := math.Abs(v)
	suffix := ""
	scale := 1.0
	switch {
	case abs >= 1e9:
		suffix, scale = "B", 1e9
	case abs >= 1e6:
		suffix, scale = "M", 1e6
	case abs >= 1e4:
		suffix, scale = "k", 1e3
	}
	// As many decimals as the step has: 0.25 steps need two, 0.5 one.
	decimals := 0
	if s := step / scale; s > 0 {
		for decimals < 4 {
			scaled := s * math.Pow(10, float64(decimals))
			if math.Abs(scaled-math.Round(scaled)) < 1e-6*max(1, scaled) {
				break
			}
			decimals++
		}
	}
	num := strconv.FormatFloat(v/scale, 'f', decimals, 64)
	if suffix == "" {
		num = groupChartDigits(num)
	}
	return withChartUnit(trimChartDecimals(num)+suffix, unit)
}

// withChartUnit joins a number and its unit: a word with a space (2,000 k),
// a unit starting with a sign without one (50%, 12°C, 9/10).
func withChartUnit(num, unit string) string {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return num
	}
	if r, _ := utf8.DecodeRuneInString(unit); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
		return num + unit
	}
	return num + " " + unit
}

// trimChartDecimals drops trailing zeros after a decimal point: 3.50 is 3.5,
// 2.00 is 2.
func trimChartDecimals(num string) string {
	if !strings.Contains(num, ".") {
		return num
	}
	num = strings.TrimRight(num, "0")
	return strings.TrimSuffix(num, ".")
}

// groupChartDigits separates thousands with commas: 1234567.5 is
// 1,234,567.5.
func groupChartDigits(num string) string {
	sign := ""
	if strings.HasPrefix(num, "-") {
		sign, num = "-", num[1:]
	}
	whole, frac, hasFrac := strings.Cut(num, ".")
	if len(whole) > 3 {
		var b strings.Builder
		lead := len(whole) % 3
		if lead > 0 {
			b.WriteString(whole[:lead])
		}
		for i := lead; i < len(whole); i += 3 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(whole[i : i+3])
		}
		whole = b.String()
	}
	if sign == "-" && whole == "0" && (!hasFrac || strings.Trim(frac, "0") == "") {
		sign = ""
	}
	if hasFrac {
		return sign + whole + "." + frac
	}
	return sign + whole
}
