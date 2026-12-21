package chat

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
)

const (
	// nativeChartLabelSize is the size of axis labels.
	nativeChartLabelSize = 10.5
	// nativeChartPlotPad keeps the top tick's label and the line's dots
	// inside the plot.
	nativeChartPlotPad = 7
)

func (a *Controller) renderNativeChartBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	col := ui.Column(c.Key(keys.el("-chart"))).FillWidth().MinWidth(0).Gap(8)
	col.Children(func() {
		renderNativeBlockTitle(c, ctx, blk.Title)
		if blk.Kind == "progress" {
			renderNativeProgressChart(c, ctx, keys, blk)
			return
		}
		a.renderNativeCartesianChart(c, ctx, keys, blk)
	})
}

// nativeProgressMax is the value a progress bar is full at: 100 for
// percentages and plain scores, else the largest value.
func nativeProgressMax(blk genui.UIBlock) float64 {
	maxVal := 0.0
	for _, s := range blk.Series {
		for _, v := range s.Values {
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

func renderNativeProgressChart(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	if len(blk.Series) == 0 {
		return
	}
	s := blk.Series[0]
	maxVal := nativeProgressMax(blk)
	ui.Column(c.Key(keys.el("-prog"))).FillWidth().MinWidth(0).Gap(9).Children(func() {
		for i, v := range s.Values {
			lbl := fmt.Sprintf("#%d", i+1)
			if i < len(blk.Labels) && strings.TrimSpace(blk.Labels[i]) != "" {
				lbl = blk.Labels[i]
			}
			fillColor := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, i)
			frac := float32(max(0, min(1, v/maxVal)))
			ui.Column(c.Key(fmt.Sprintf("%s-p-%d", keys.Elem, i))).FillWidth().MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Start).Children(func() {
					ui.Text(c, lbl).FontSize(ctx.fs(12)).TextColor(ctx.P.Text).Grow(1).Basis(0).MinWidth(0).MaxLines(2).Ellipsis("…")
					ui.Text(c, formatChartNumber(v, blk.Unit)).FontSize(ctx.fs(12)).FontWeight(500).
						FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine().Shrink(0)
				})
				ui.Box(c).FillWidth().Height(8).Radius(4).Background(ctx.P.Text.Alpha(0.08)).Draw(func(pt *ui.Painter, r ui.Rect) {
					w := r.W * frac
					if frac > 0 && w < 3 {
						w = 3
					}
					if w > 0 {
						pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, fillColor, r.H/2)
					}
				})
			})
		}
	})
}

// nativeChartRange is the span of values a bar or line chart plots. Bars
// always have zero inside it, so they grow from a real baseline; stacked
// bars add their positive and their negative parts apart. Lines start near
// their values when those sit far from zero, so a trend between 118 and 180
// uses the plot's height rather than its top third.
func nativeChartRange(blk genui.UIBlock) (pointCount int, lo, hi float64) {
	for _, s := range blk.Series {
		pointCount = max(pointCount, len(s.Values))
	}
	dataLo, dataHi := math.Inf(1), math.Inf(-1)
	for i := 0; i < pointCount; i++ {
		if blk.Stacked && blk.Kind == "bar" {
			pos, neg := 0.0, 0.0
			for _, s := range blk.Series {
				if i < len(s.Values) {
					if v := s.Values[i]; v > 0 {
						pos += v
					} else {
						neg += v
					}
				}
			}
			dataHi, dataLo = max(dataHi, pos), min(dataLo, neg)
			continue
		}
		for _, s := range blk.Series {
			if i < len(s.Values) {
				dataHi, dataLo = max(dataHi, s.Values[i]), min(dataLo, s.Values[i])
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

// nativeChartTicks picks round axis values covering lo..hi with about
// count steps: 0, 25, 50, 75, 100 rather than 0, 23.4, 46.8.
func nativeChartTicks(lo, hi float64, count int) (ticks []float64, step float64) {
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

// nativeChartPlot maps values to the plot's height.
type nativeChartPlot struct {
	lo, hi float64
	top    float32
	usable float32
}

func newNativeChartPlot(lo, hi float64, height float32) nativeChartPlot {
	return nativeChartPlot{lo: lo, hi: hi, top: nativeChartPlotPad, usable: max(1, height-2*nativeChartPlotPad)}
}

// y is the vertical position of v, from the plot's top.
func (p nativeChartPlot) y(v float64) float32 {
	if p.hi <= p.lo {
		return p.top + p.usable
	}
	return p.top + float32((p.hi-v)/(p.hi-p.lo))*p.usable
}

// nativeChartPointX is the horizontal center of point i of n in a plot w
// wide: bars sit in the middle of equal slots, line points run edge to edge.
func nativeChartPointX(bar bool, i, n int, w float32) float32 {
	if bar {
		return (float32(i) + 0.5) * w / float32(max(1, n))
	}
	if n <= 1 {
		return w / 2
	}
	return float32(i) / float32(n-1) * w
}

// nativeChartPointAt is the point nearest x in a plot w wide.
func nativeChartPointAt(bar bool, x float32, n int, w float32) int {
	if n <= 1 || w <= 0 {
		return 0
	}
	if bar {
		return max(0, min(n-1, int(x/w*float32(n))))
	}
	return max(0, min(n-1, int(math.Round(float64(x/w*float32(n-1))))))
}

// nativeChartLabelGap is the least room between two axis labels.
const nativeChartLabelGap = 8

// nativeChartLabelLeft is where a label width wide starts under the point
// at x, kept inside a plot w wide.
func nativeChartLabelLeft(x, width, w float32) float32 {
	return max(0, min(w-width, x-width/2))
}

// nativeChartXLabels picks which point labels the axis shows, given how
// wide each one draws: every step-th point from the first, at the smallest
// step whose labels fit side by side without touching, so the labels keep
// a regular rhythm, and the last point too when it fits after them.
func nativeChartXLabels(bar bool, widths []float32, n int, w float32) []int {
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
			left := nativeChartLabelLeft(nativeChartPointX(bar, i, n, w), widths[i], w)
			if left < prevRight+nativeChartLabelGap {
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

// nativeChartTickLabels are the value axis's labels, top last. A percent
// sign follows every value; any other unit only the top one, as "2,000 k",
// so the axis stays narrow.
func nativeChartTickLabels(ticks []float64, step float64, unit string) []string {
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

func (a *Controller) renderNativeCartesianChart(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	pointCount, lo, hi := nativeChartRange(blk)
	if pointCount == 0 {
		return
	}
	bar := blk.Kind == "bar"
	plotH := ctx.PlotHeight
	if plotH <= 0 {
		plotH = 168
		if ctx.compact() {
			plotH = 144
		}
	}
	tickCount := 4
	if plotH < 150 {
		tickCount = 3
	}
	ticks, step := nativeChartTicks(lo, hi, tickCount)
	lo, hi = ticks[0], ticks[len(ticks)-1]
	tickLabels := nativeChartTickLabels(ticks, step, blk.Unit)
	labelSize := ctx.fs(nativeChartLabelSize)
	gutter := float32(14)
	for _, label := range tickLabels {
		// Tabular figures run a little wider than the measured text.
		gutter = max(gutter, nativeMeasure(c, label, labelSize, 400)*1.06+6)
	}
	gutter = min(gutter, ctx.fs(72))
	const gap = 6

	// A tapped point stays picked in the card and in full screen alike;
	// the hover belongs to the chart the mouse is over.
	plotKey, hoverKey := keys.State+"-plot", keys.el("-plot")
	handle := ui.Local(c.Root(), keys.el("-plot-handle"), func() ui.Handle { return ui.Handle{} })
	plotW := handle.Bounds(c).W
	if plotW <= 1 {
		plotW = max(1, ctx.Width-gutter-gap)
	}
	plot := newNativeChartPlot(lo, hi, plotH)

	// The point under the mouse, or else the one a finger tapped.
	active := -1
	if idx, ok := ctx.State.getHoverIdx(hoverKey); ok && idx < pointCount {
		active = idx
	} else if idx, ok := ctx.State.pickedIndex(plotKey); ok && idx < pointCount {
		active = idx
	}
	renderNativeChartLegend(c, ctx, keys, blk, active)

	ui.Row(c.Key(keys.el("-plot-row"))).FillWidth().MinWidth(0).Gap(gap).AlignItems(ui.Start).Children(func() {
		ui.Box(c.Key(keys.el("-yaxis"))).Width(gutter).Height(plotH).Shrink(0).Children(func() {
			// Labels hang from the axis's right edge, so a label longer
			// than estimated grows into the margin rather than losing
			// digits.
			for i, v := range ticks {
				ui.Text(c, tickLabels[i]).FontSize(labelSize).FontFeatures("tnum").
					TextColor(ctx.Tones.Secondary).SingleLine().
					Absolute().Right(2).Top(plot.y(v) - labelSize*0.67)
			}
		})
		plotBox := ui.Box(c.Key(keys.el("-plot"))).Bind(handle).Grow(1).Basis(0).MinWidth(0).Height(plotH).
			Label(strings.TrimSpace(blk.Title))
		px, _, over := plotBox.PointerPosition()
		if over && !ctx.Touch {
			ctx.State.setHoverIdx(hoverKey, nativeChartPointAt(bar, px, pointCount, plotW))
		} else {
			ctx.State.setHoverIdx(hoverKey, -1)
		}
		// A tap keeps a point inspected, which is how touch reads values;
		// a second tap on it lets it go.
		plotBox.OnClick(func() {
			ctx.State.pickIdx(plotKey, nativeChartPointAt(bar, px, pointCount, plotW))
			a.Host.TouchHapticSelection(c)
			a.Host.InvalidateAllWindows()
		})
		gridColor := ctx.P.Text.Alpha(0.08)
		zeroColor := ctx.P.Text.Alpha(0.22)
		if ctx.T != nil && ctx.T.Dark {
			gridColor = ctx.P.Text.Alpha(0.11)
			zeroColor = ctx.P.Text.Alpha(0.3)
		}
		plotBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			for _, v := range ticks {
				colr := gridColor
				if v == 0 {
					colr = zeroColor
				}
				pt.Fill(ui.Rect{X: r.X, Y: r.Y + plot.y(v) - 0.375, W: r.W, H: 0.75}, colr, 0)
			}
			args := nativeChartPaintArgs{ctx: ctx, blk: blk, n: pointCount, plot: plot, active: active}
			if bar {
				paintNativeBars(pt, r, args)
				return
			}
			paintNativeLines(pt, r, args)
		})
	})
	renderNativeChartXLabels(c, ctx, keys, blk.Labels, nativeChartXAxis{
		bar: bar, n: pointCount, plotW: plotW, offset: gutter + gap,
	})
}

// renderNativeChartLegend names the series and, for the inspected point,
// shows its label and every series' value. The row keeps its place while
// nothing is inspected, so the plot does not move under a finger that
// picks a point.
func renderNativeChartLegend(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock, active int) {
	ui.Row(c.Key(keys.el("-legend"))).FillWidth().MinWidth(0).Wrap().GapX(12).GapY(4).AlignItems(ui.Center).MinHeight(16).Children(func() {
		if active >= 0 && active < len(blk.Labels) && strings.TrimSpace(blk.Labels[active]) != "" {
			ui.Text(c, blk.Labels[active]).FontSize(ctx.fs(11.5)).FontWeight(600).TextColor(ctx.P.Text).SingleLine()
		}
		for sIdx, s := range blk.Series {
			label := strings.TrimSpace(s.Name)
			if active >= 0 && active < len(s.Values) {
				val := formatChartNumber(s.Values[active], blk.Unit)
				if label != "" {
					label += " " + val
				} else {
					label = val
				}
			}
			if label == "" {
				continue
			}
			colr := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx)
			ui.Row(c.Key(fmt.Sprintf("%s-lg-%d", keys.Elem, sIdx))).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Box(c).Size(8, 8).Radius(2).Background(colr).Shrink(0)
				ui.Text(c, label).FontSize(ctx.fs(11.5)).FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine().Ellipsis("…")
			})
		}
	})
}

// nativeChartXAxis is where a chart's points sit across its plot.
type nativeChartXAxis struct {
	bar bool
	// n is how many points the plot shows.
	n int
	// plotW is the plot's width; offset is how far it starts from the
	// chart's edge, past the value axis.
	plotW, offset float32
}

func renderNativeChartXLabels(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, labels []string, axis nativeChartXAxis) {
	if len(labels) == 0 {
		return
	}
	bar, n, plotW, offset := axis.bar, axis.n, axis.plotW, axis.offset
	n = min(n, len(labels))
	// Each label is as wide as its text; a long one ends in an ellipsis.
	labelSize := ctx.fs(nativeChartLabelSize)
	widths := make([]float32, n)
	for i, l := range labels[:n] {
		widths[i] = min(nativeMeasure(c, l, labelSize, 400)+4, ctx.fs(96))
	}
	picked := nativeChartXLabels(bar, widths, n, plotW)
	ui.Box(c.Key(keys.el("-xlabels"))).FillWidth().Height(labelSize * 1.35).Children(func() {
		for _, i := range picked {
			left := nativeChartLabelLeft(nativeChartPointX(bar, i, n, plotW), widths[i], plotW)
			ui.Text(c, labels[i]).FontSize(labelSize).TextColor(ctx.Tones.Secondary).
				SingleLine().Ellipsis("…").TextAlign(ui.Center).
				Absolute().Left(offset + left).Width(widths[i]).Top(0)
		}
	})
}

type nativeChartPaintArgs struct {
	ctx    nativeRenderCtx
	blk    genui.UIBlock
	n      int
	plot   nativeChartPlot
	active int
}

func paintNativeBars(pt *ui.Painter, r ui.Rect, args nativeChartPaintArgs) {
	ctx, blk, n, plot := args.ctx, args.blk, args.n, args.plot
	slotW := r.W / float32(n)
	innerGap := min(12, slotW*0.24)
	inner := max(2, slotW-innerGap)
	fillBar := func(x, w float32, from, to float64, colr ui.Color, radius float32) {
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
			pt.Fill(ui.Rect{X: r.X + float32(i)*slotW, Y: r.Y, W: slotW, H: r.H}, ctx.P.Text.Alpha(0.05), 4)
		}
		if blk.Stacked {
			pos, neg := 0.0, 0.0
			for sIdx, s := range blk.Series {
				if i >= len(s.Values) || s.Values[i] == 0 {
					continue
				}
				v := s.Values[i]
				colr := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx)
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
		for sIdx, s := range blk.Series {
			if i < len(s.Values) {
				fillBar(x+float32(sIdx)*(barW+barGap), barW, 0, s.Values[i],
					nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx), 3)
			}
		}
	}
}

func paintNativeLines(pt *ui.Painter, r ui.Rect, args nativeChartPaintArgs) {
	ctx, blk, n, plot := args.ctx, args.blk, args.n, args.plot
	if args.active >= 0 && args.active < n {
		hx := r.X + nativeChartPointX(false, args.active, n, r.W)
		pt.Line(hx, r.Y+plot.top, hx, r.Y+plot.top+plot.usable, 1, ctx.P.Text.Alpha(0.24))
	}
	// Dots on every point while they stay apart; a dense series shows
	// only the inspected one.
	dots := n <= 1 || r.W/float32(n-1) >= 10
	for sIdx, s := range blk.Series {
		colr := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx)
		pts := make([][2]float32, 0, len(s.Values))
		for i, v := range s.Values {
			pts = append(pts, [2]float32{r.X + nativeChartPointX(false, i, n, r.W), r.Y + plot.y(v)})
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

func withChartUnit(num, unit string) string {
	unit = strings.TrimSpace(unit)
	switch {
	case unit == "":
		return num
	case unit == "%":
		return num + "%"
	default:
		return num + " " + unit
	}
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
