package usage

import (
	"math"
	"sort"
	"time"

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

type usageChartSpec struct {
	key              string
	metric           string
	singleSeriesOnly bool
}

type usageChartTooltipArgs struct {
	uv     usageViewCtx
	spec   usageChartSpec
	ptItem usageChartPoint
	series []kongproto.ProviderKind
	bounds ui.Rect
	px     float32
	py     float32
}

type usageChartSeriesCacheKey struct {
	key string
}

type usageChartSeriesCache struct {
	gen           uint64
	summaryGen    uint64
	metric        string
	resolution    kongproto.Resolution
	sinceTime     time.Time
	untilTime     time.Time
	sinceDay      string
	untilDay      string
	periodsLen    int
	activeProvLen int
	totalTokens   int64
	costUSD       float64
	points        []usageChartPoint
	series        []kongproto.ProviderKind
	maxVal        float64
	ticks         []float64
	plotRect      ui.Rect
	plotSeriesGen uint64
	plotSingle    bool
	xs            []float64
	ysByProv      map[kongproto.ProviderKind][]float64
	pathsByProv   map[kongproto.ProviderKind][2]*ui.Path
}

type usageChartPlotArgs struct {
	uv       usageViewCtx
	spec     usageChartSpec
	points   []usageChartPoint
	series   []kongproto.ProviderKind
	ticks    []float64
	maxVal   float64
	hoverIdx int
	cache    *usageChartSeriesCache
}

func (u *Controller) renderUsageChartTooltip(c *ui.Context, args usageChartTooltipArgs) {
	uv, spec, ptItem, series, bounds, px, py :=
		args.uv, args.spec, args.ptItem, args.series, args.bounds, args.px, args.py
	t, p, tx := uv.t, uv.p, uv.tx
	isCost := spec.metric != "tokens"
	const plotTop = float32(8)
	tipW := float32(176)
	tipH := float32(42 + len(series)*20)
	if len(series) > 1 {
		tipH += 24
	}
	tipX := px + 14
	if tipX+tipW > bounds.W {
		tipX = max(4, px-tipW-14)
	}
	tipY := max(plotTop, min(bounds.H-tipH-4, py-16))

	popBg, popBorder := u.host.PopoverSurface(t, p)
	tip := ui.Column(c.Key(spec.key+"-tooltip")).Absolute().Left(tipX).Top(tipY).
		Width(tipW).Padding(8, 10).Gap(4).Radius(10).
		Background(popBg).Border(1, popBorder).
		Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22)).IgnoreInput(true)
	if !u.host.MotionDisabled(c) {
		tip.Transition(ui.ElementTransition{
			Position: true, Duration: 95 * time.Millisecond, ExitDuration: 75 * time.Millisecond, Ease: kit.MotionEaseOut,
			Enter: &ui.Motion{Scale: 0.96, Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
		})
	}
	tip.Children(func() {
		ui.Text(c, ptItem.label).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		for _, prov := range series {
			val := ptItem.byProvider[prov]
			col := usageProviderSeriesColor(t, p, prov)
			if spec.singleSeriesOnly {
				col = p.Accent
			}
			valStr := kongproto.FormatTokens(int64(math.Round(val)))
			if isCost {
				valStr = kongproto.FormatUSD(val)
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(2).Shrink(0).Background(col)
				ui.Text(c, kit.ProviderDisplayName(prov)).FontSize(kit.FontCaption).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine()
				ui.Text(c, valStr).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.Text).SingleLine()
			})
		}
		if len(series) > 1 {
			totStr := kongproto.FormatTokens(int64(math.Round(ptItem.total)))
			if isCost {
				totStr = kongproto.FormatUSD(ptItem.total)
			}
			ui.Row(c).FillWidth().Padding(4, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, tx.UsageChartTotal()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted)
				ui.Text(c, totStr).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text)
			})
		}
	})
}

func (u *Controller) paintUsageChartPlot(pt *ui.Painter, r ui.Rect, args usageChartPlotArgs) {
	uv, spec, points, series, ticks, maxVal, hoverIdx :=
		args.uv, args.spec, args.points, args.series, args.ticks, args.maxVal, args.hoverIdx
	t, p := uv.t, uv.p
	const plotTop = float64(8)
	const plotBottomPad = float64(6)
	gridColor := p.Text.Alpha(0.08)
	if t.Dark {
		gridColor = p.Text.Alpha(0.10)
	}
	crossColor := p.Text.Alpha(0.28)
	usableH := max(1, float64(r.H)-plotTop-plotBottomPad)
	baseY := float64(r.Y+r.H) - plotBottomPad

	for i := 0; i < len(ticks); i++ {
		gy := float32(baseY - (float64(i)/float64(len(ticks)-1))*usableH)
		pt.Fill(ui.Rect{X: r.X, Y: gy, W: r.W, H: 0.75}, gridColor, 0)
	}

	n := len(points)
	sc := args.cache
	if sc == nil || sc.plotSeriesGen != sc.gen || sc.plotRect != r || sc.plotSingle != spec.singleSeriesOnly || sc.pathsByProv == nil {
		xs := make([]float64, n)
		for i := 0; i < n; i++ {
			if n == 1 {
				xs[i] = float64(r.X + r.W*0.5)
			} else {
				xs[i] = float64(r.X) + (float64(i)/float64(n-1))*float64(r.W)
			}
		}
		ysByProv := make(map[kongproto.ProviderKind][]float64, len(series))
		pathsByProv := make(map[kongproto.ProviderKind][2]*ui.Path, len(series))
		for _, prov := range series {
			ys := make([]float64, n)
			anyNonZero := false
			for i, ptItem := range points {
				val := ptItem.byProvider[prov]
				if val > 0 {
					anyNonZero = true
				}
				frac := 0.0
				if maxVal > 0 {
					frac = max(0, min(1, val/maxVal))
				}
				ys[i] = baseY - frac*usableH
			}
			if !anyNonZero && len(series) > 1 {
				continue
			}
			linePath, areaPath := buildMonotoneSplinePaths(xs, ys, baseY)
			ysByProv[prov] = ys
			pathsByProv[prov] = [2]*ui.Path{linePath, areaPath}
		}
		if sc == nil {
			sc = &usageChartSeriesCache{}
		}
		sc.xs = xs
		sc.ysByProv = ysByProv
		sc.pathsByProv = pathsByProv
		sc.plotRect = r
		sc.plotSeriesGen = sc.gen
		sc.plotSingle = spec.singleSeriesOnly
	}

	for _, prov := range series {
		paths, ok := sc.pathsByProv[prov]
		if !ok {
			continue
		}
		col := usageProviderSeriesColor(t, p, prov)
		if spec.singleSeriesOnly {
			col = p.Accent
		}
		pt.FillPath(paths[1], col.Alpha(0.12))
		pt.StrokePath(paths[0], 2.0, col)
	}

	if hoverIdx >= 0 && hoverIdx < n {
		cx := float32(sc.xs[hoverIdx])
		pt.Fill(ui.Rect{X: cx - 0.5, Y: r.Y + float32(plotTop), W: 1, H: float32(usableH)}, crossColor, 0)
		for _, prov := range series {
			ys, ok := sc.ysByProv[prov]
			if !ok {
				continue
			}
			cy := float32(ys[hoverIdx])
			col := usageProviderSeriesColor(t, p, prov)
			if spec.singleSeriesOnly {
				col = p.Accent
			}
			pt.FillPath((&ui.Path{}).Circle(cx, cy, 4.2), p.SurfaceRaised)
			pt.FillPath((&ui.Path{}).Circle(cx, cy, 3.0), col)
		}
	}
}

func (u *Controller) renderUsageProviderChart(c *ui.Context, uv usageViewCtx, spec usageChartSpec) {
	p, tx := uv.p, uv.tx
	isCost := spec.metric != "tokens"
	sc := ui.Local(c.Root(), usageChartSeriesCacheKey{key: spec.key}, func() usageChartSeriesCache {
		return usageChartSeriesCache{}
	})
	totTokens := uv.merged.Totals.Total()
	if sc.gen == 0 ||
		sc.summaryGen != u.HostData.SummaryGen ||
		sc.metric != spec.metric ||
		sc.resolution != uv.win.Resolution ||
		!sc.sinceTime.Equal(uv.win.SinceTime) ||
		!sc.untilTime.Equal(uv.win.UntilTime) ||
		sc.sinceDay != uv.win.SinceDay ||
		sc.untilDay != uv.win.UntilDay ||
		sc.periodsLen != len(uv.merged.Periods) ||
		sc.activeProvLen != len(uv.merged.ActiveProviders) ||
		sc.totalTokens != totTokens ||
		sc.costUSD != uv.merged.CostUSD {
		points, series := usageBuildChartSeries(uv.win, uv.merged, spec.metric, tx)
		peak := 0.0
		for _, pt := range points {
			for _, prov := range series {
				if v := pt.byProvider[prov]; v > peak {
					peak = v
				}
			}
		}
		maxVal, ticks := niceChartScale(peak, 4)
		sc.gen++
		sc.summaryGen = u.HostData.SummaryGen
		sc.metric = spec.metric
		sc.resolution = uv.win.Resolution
		sc.sinceTime = uv.win.SinceTime
		sc.untilTime = uv.win.UntilTime
		sc.sinceDay = uv.win.SinceDay
		sc.untilDay = uv.win.UntilDay
		sc.periodsLen = len(uv.merged.Periods)
		sc.activeProvLen = len(uv.merged.ActiveProviders)
		sc.totalTokens = totTokens
		sc.costUSD = uv.merged.CostUSD
		sc.points = points
		sc.series = series
		sc.maxVal = maxVal
		sc.ticks = ticks
	}
	points, series, maxVal, ticks := sc.points, sc.series, sc.maxVal, sc.ticks
	if len(points) == 0 {
		ui.Box(c).FillWidth().Height(180).Center().Children(func() {
			ui.Text(c, tx.UsageChartNoData()).FontSize(kit.FontBody).TextColor(p.Muted)
		})
		return
	}

	const plotTop = float32(8)
	const plotBottomPad = float32(6)
	const plotHeight = float32(196)
	const yAxisWidth = float32(54)

	ui.Column(c.Key(spec.key)).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(yAxisWidth).Height(plotHeight).Shrink(0).Padding(plotTop-6, 0, plotBottomPad-6, 0).Justify(ui.SpaceBetween).AlignItems(ui.End).Children(func() {
				for i := len(ticks) - 1; i >= 0; i-- {
					ui.Text(c, formatChartTick(ticks[i], isCost)).
						FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
				}
			})

			// Two charts show at once while the phone turns from Cost to
			// Tokens, so each has a handle of its own.
			plotBox := kit.KeepSidewaysDrag(ui.Box(c.Key(spec.key + "-plot"))).Grow(1).MinWidth(0).Height(plotHeight)
			plotHandle := ui.Local(plotBox, "plot", func() ui.Handle { return ui.Handle{} })
			plotBox.Bind(plotHandle)
			px, py, over := plotBox.PointerPosition()
			hoverIdx := -1
			bounds := plotHandle.Bounds(c)
			if over && bounds.W > 4 && len(points) > 0 {
				if len(points) == 1 {
					hoverIdx = 0
				} else {
					frac := max(0, min(1, float64(px)/float64(bounds.W)))
					hoverIdx = max(0, min(len(points)-1, int(math.Round(frac*float64(len(points)-1)))))
				}
				if !spec.singleSeriesOnly {
					u.ChartHoverIdx = hoverIdx
					u.ChartHoverPt = ui.Point{X: px, Y: py}
				}
			} else if !over && !spec.singleSeriesOnly {
				u.ChartHoverIdx = -1
			}

			plotBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				u.paintUsageChartPlot(pt, r, usageChartPlotArgs{
					uv: uv, spec: spec, points: points, series: series,
					ticks: ticks, maxVal: maxVal, hoverIdx: hoverIdx, cache: sc,
				})
			})
			if hoverIdx >= 0 && hoverIdx < len(points) && bounds.W > 20 {
				plotBox.Children(func() {
					u.renderUsageChartTooltip(c, usageChartTooltipArgs{
						uv: uv, spec: spec, ptItem: points[hoverIdx], series: series,
						bounds: bounds, px: px, py: py,
					})
				})
			}
		})

		ui.Row(c).FillWidth().Padding(0, 0, 0, yAxisWidth+8).Justify(ui.SpaceBetween).Children(func() {
			startLbl := points[0].label
			midLbl, endLbl := "", ""
			if len(points) >= 3 {
				midLbl = points[len(points)/2].label
			}
			if len(points) >= 2 {
				endLbl = points[len(points)-1].label
			}
			ui.Text(c, startLbl).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			if midLbl != "" {
				ui.Text(c, midLbl).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			}
			if endLbl != "" {
				ui.Text(c, endLbl).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			}
		})
	})
}
