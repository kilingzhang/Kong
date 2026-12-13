package chat

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
)

func (a *Controller) renderNativeChartBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	col := ui.Column(c.Key(blkKey + "-chart")).FillWidth().MinWidth(0).Gap(8)
	col.Children(func() {
		if strings.TrimSpace(blk.Title) != "" {
			ui.Text(c, blk.Title).FontSize(12).FontWeight(500).TextColor(ctx.P.Text)
		}
		if blk.Kind == "progress" {
			a.renderNativeProgressChart(c, ctx, blkKey, blk)
			return
		}
		a.renderNativeCartesianChart(c, ctx, blkKey, blk)
	})
}

func (a *Controller) renderNativeProgressChart(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	s := blk.Series[0]
	maxVal := 100.0
	for _, v := range s.Values {
		if v > maxVal {
			maxVal = v
		}
	}
	if maxVal <= 0 {
		maxVal = 1
	}
	col := ui.Column(c.Key(blkKey + "-prog")).FillWidth().MinWidth(0).Gap(7)
	col.Children(func() {
		for i, v := range s.Values {
			lbl := fmt.Sprintf("#%d", i+1)
			if i < len(blk.Labels) && strings.TrimSpace(blk.Labels[i]) != "" {
				lbl = blk.Labels[i]
			}
			fillColor := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, i)
			frac := float32(max(0, min(1, v/maxVal)))
			row := ui.Column(c.Key(fmt.Sprintf("%s-p-%d", blkKey, i))).FillWidth().MinWidth(0).Gap(3)
			row.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Justify(ui.SpaceBetween).Gap(8).Children(func() {
					ui.Text(c, lbl).FontSize(11.5).TextColor(ctx.P.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					ui.Text(c, formatChartNumber(v, blk.Unit)).FontSize(11.5).FontWeight(500).
						FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine()
				})
				ui.Box(c).FillWidth().Height(8).Radius(4).Background(ctx.P.Text.Alpha(0.08)).Draw(func(pt *ui.Painter, r ui.Rect) {
					w := r.W * frac
					if w > 0 && w < 3 && frac > 0 {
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

func cartesianChartBounds(blk genui.UIBlock) (pointCount int, maxVal float64) {
	for _, s := range blk.Series {
		if len(s.Values) > pointCount {
			pointCount = len(s.Values)
		}
	}
	if pointCount == 0 {
		return 0, 1
	}
	for i := 0; i < pointCount; i++ {
		if blk.Stacked && blk.Kind == "bar" {
			sum := 0.0
			for _, s := range blk.Series {
				if i < len(s.Values) && s.Values[i] > 0 {
					sum += s.Values[i]
				}
			}
			if sum > maxVal {
				maxVal = sum
			}
			continue
		}
		for _, s := range blk.Series {
			if i < len(s.Values) && s.Values[i] > maxVal {
				maxVal = s.Values[i]
			}
		}
	}
	if maxVal <= 0 {
		maxVal = 1
	}
	return pointCount, maxVal
}

func renderCartesianLegend(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock, pointCount int) {
	hoverIdx, hasHover := ctx.State.getHoverIdx(blkKey)
	if !hasHover || hoverIdx >= pointCount {
		hoverIdx = -1
	}
	ui.Row(c.Key(blkKey + "-legend")).FillWidth().Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
		for sIdx, s := range blk.Series {
			col := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx)
			ui.Row(c.Key(fmt.Sprintf("%s-lg-%d", blkKey, sIdx))).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(8, 8).Radius(2).Background(col)
				label := s.Name
				if hoverIdx >= 0 && hoverIdx < len(s.Values) {
					valStr := formatChartNumber(s.Values[hoverIdx], blk.Unit)
					if label != "" {
						label += ": " + valStr
					} else {
						label = valStr
					}
				}
				if label != "" {
					ui.Text(c, label).FontSize(11).FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine()
				}
			})
		}
		if hoverIdx >= 0 && hoverIdx < len(blk.Labels) && blk.Labels[hoverIdx] != "" {
			ui.Text(c, "("+blk.Labels[hoverIdx]+")").FontSize(11).TextColor(ctx.P.Text).SingleLine()
		}
	})
}

func (a *Controller) renderNativeCartesianChart(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	pointCount, maxVal := cartesianChartBounds(blk)
	if pointCount == 0 {
		return
	}
	renderCartesianLegend(c, ctx, blkKey, blk, pointCount)

	const plotH = float32(156)
	handle := ui.Local(c.Root(), blkKey+"-plot-handle", func() ui.Handle { return ui.Handle{} })
	plotRow := ui.Row(c.Key(blkKey + "-plot-row")).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Stretch)
	plotRow.Children(func() {
		ui.Column(c).Width(58).Height(plotH).Shrink(0).Justify(ui.SpaceBetween).AlignItems(ui.End).Children(func() {
			ui.Text(c, formatChartNumber(maxVal, blk.Unit)).FontSize(10).FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine()
			ui.Text(c, formatChartNumber(maxVal/2, blk.Unit)).FontSize(10).FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine()
			ui.Text(c, formatChartNumber(0, blk.Unit)).FontSize(10).FontFeatures("tnum").TextColor(ctx.Tones.Secondary).SingleLine()
		})
		plotBox := ui.Box(c.Key(blkKey + "-plot-box")).Bind(handle).Grow(1).MinWidth(0).Height(plotH)
		px, _, over := plotBox.PointerPosition()
		bounds := handle.Bounds(c)
		activeHover := -1
		if over && bounds.W > 4 {
			if pointCount == 1 {
				activeHover = 0
			} else if blk.Kind == "bar" {
				activeHover = max(0, min(pointCount-1, int(float64(px)/float64(bounds.W)*float64(pointCount))))
			} else {
				activeHover = max(0, min(pointCount-1, int(math.Round(float64(px)/float64(bounds.W)*float64(pointCount-1)))))
			}
			ctx.State.setHoverIdx(blkKey, activeHover)
		} else {
			ctx.State.setHoverIdx(blkKey, -1)
		}

		gridColor := ctx.P.Text.Alpha(0.08)
		if ctx.T != nil && ctx.T.Dark {
			gridColor = ctx.P.Text.Alpha(0.11)
		}
		plotBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			paintCartesianPlot(pt, r, cartesianPlotArgs{
				Ctx:         ctx,
				Block:       blk,
				PointCount:  pointCount,
				MaxVal:      maxVal,
				ActiveHover: activeHover,
				GridColor:   gridColor,
			})
		})
	})

	renderCartesianXLabels(c, ctx, blkKey, blk.Labels)
}

type cartesianPlotArgs struct {
	Ctx         nativeRenderCtx
	Block       genui.UIBlock
	PointCount  int
	MaxVal      float64
	ActiveHover int
	GridColor   ui.Color
	BaseY       float32
	TopPad      float32
	UsableH     float32
}

func paintCartesianPlot(pt *ui.Painter, r ui.Rect, args cartesianPlotArgs) {
	const topPad, botPad = float32(6), float32(6)
	args.TopPad = topPad
	args.UsableH = max(float32(1), r.H-topPad-botPad)
	args.BaseY = r.Y + r.H - botPad
	for g := 0; g <= 2; g++ {
		gy := args.BaseY - (float32(g)/2.0)*args.UsableH
		pt.Fill(ui.Rect{X: r.X, Y: gy, W: r.W, H: 0.75}, args.GridColor, 0)
	}
	if args.Block.Kind == "bar" {
		paintCartesianBars(pt, r, args)
		return
	}
	paintCartesianLines(pt, r, args)
}

func paintCartesianBars(pt *ui.Painter, r ui.Rect, args cartesianPlotArgs) {
	ctx, blk, pointCount, maxVal, activeHover := args.Ctx, args.Block, args.PointCount, args.MaxVal, args.ActiveHover
	baseY, topPad, usableH := args.BaseY, args.TopPad, args.UsableH
	groupW := r.W / float32(pointCount)
	innerGap := min(float32(10), groupW*0.22)
	groupInnerW := max(float32(2), groupW-innerGap)
	for i := 0; i < pointCount; i++ {
		gx := r.X + float32(i)*groupW + innerGap/2
		if i == activeHover {
			pt.Fill(ui.Rect{X: r.X + float32(i)*groupW, Y: r.Y, W: groupW, H: r.H}, ctx.P.Text.Alpha(0.045), 4)
		}
		if blk.Stacked {
			curY := baseY
			for sIdx, s := range blk.Series {
				if i >= len(s.Values) || s.Values[i] <= 0 {
					continue
				}
				h := float32(s.Values[i]/maxVal) * usableH
				if curY-h < r.Y+topPad {
					h = curY - (r.Y + topPad)
				}
				if h > 0 {
					pt.Fill(ui.Rect{X: gx, Y: curY - h, W: groupInnerW, H: h},
						nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx), 2)
					curY -= h
				}
			}
			continue
		}
		nSeries := max(1, len(blk.Series))
		barGap := float32(2)
		barW := max(float32(2), (groupInnerW-barGap*float32(nSeries-1))/float32(nSeries))
		for sIdx, s := range blk.Series {
			if i >= len(s.Values) {
				continue
			}
			v := max(0, s.Values[i])
			h := float32(v/maxVal) * usableH
			bx := gx + float32(sIdx)*(barW+barGap)
			if h > 0 {
				pt.Fill(ui.Rect{X: bx, Y: baseY - h, W: barW, H: h},
					nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx), 2.5)
			}
		}
	}
}

func paintCartesianLines(pt *ui.Painter, r ui.Rect, args cartesianPlotArgs) {
	ctx, blk, pointCount, maxVal, activeHover := args.Ctx, args.Block, args.PointCount, args.MaxVal, args.ActiveHover
	baseY, topPad, usableH := args.BaseY, args.TopPad, args.UsableH
	xFor := func(i int) float32 {
		if pointCount == 1 {
			return r.X + r.W/2
		}
		return r.X + float32(i)/float32(pointCount-1)*r.W
	}
	if activeHover >= 0 && activeHover < pointCount {
		hx := xFor(activeHover)
		pt.Line(hx, r.Y+topPad, hx, baseY, 1, ctx.P.Text.Alpha(0.24))
	}
	for sIdx, s := range blk.Series {
		col := nativeChartSeriesColor(ctx.T, ctx.P, s.Tone, sIdx)
		pts := make([][2]float32, 0, len(s.Values))
		for i := 0; i < len(s.Values); i++ {
			v := max(0, s.Values[i])
			x := xFor(i)
			y := baseY - float32(v/maxVal)*usableH
			pts = append(pts, [2]float32{x, y})
		}
		if len(pts) > 1 {
			pt.StrokePolyline(pts, 2, col)
		}
		for i, coord := range pts {
			dotR := float32(2.5)
			if i == activeHover {
				dotR = 4.0
			}
			pt.Fill(ui.Rect{X: coord[0] - dotR, Y: coord[1] - dotR, W: dotR * 2, H: dotR * 2}, col, dotR)
		}
	}
}

func renderCartesianXLabels(c *ui.Context, ctx nativeRenderCtx, blkKey string, labels []string) {
	if len(labels) == 0 {
		return
	}
	ui.Row(c.Key(blkKey+"-xlabels")).FillWidth().Padding(0, 0, 0, 64).Justify(ui.SpaceBetween).Children(func() {
		first := labels[0]
		mid, last := "", ""
		if len(labels) >= 3 {
			mid = labels[len(labels)/2]
		}
		if len(labels) >= 2 {
			last = labels[len(labels)-1]
		}
		ui.Text(c, first).FontSize(10).TextColor(ctx.Tones.Secondary).SingleLine()
		if mid != "" {
			ui.Text(c, mid).FontSize(10).TextColor(ctx.Tones.Secondary).SingleLine()
		}
		if last != "" {
			ui.Text(c, last).FontSize(10).TextColor(ctx.Tones.Secondary).SingleLine()
		}
	})
}

func formatChartNumber(v float64, unit string) string {
	var num string
	switch {
	case math.Abs(v-math.Round(v)) < 0.005:
		num = strconv.FormatInt(int64(math.Round(v)), 10)
	case math.Abs(v) >= 100:
		num = fmt.Sprintf("%.1f", v)
	default:
		num = fmt.Sprintf("%.2f", v)
	}
	if unit = strings.TrimSpace(unit); unit != "" {
		if unit == "%" {
			return num + "%"
		}
		return num + " " + unit
	}
	return num
}

func (a *Controller) renderNativeTableBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	sortSt := ctx.State.tableSort(blkKey)
	rows := sortNativeTableRows(blk, sortSt)
	needScroll := ctx.Compact && len(blk.Columns) > 3
	colWidths := make([]float32, len(blk.Columns))
	for i, col := range blk.Columns {
		w := max(float32(72), float32(len([]rune(col.Label))*8+28))
		if w > 180 {
			w = 180
		}
		colWidths[i] = w
	}

	renderTableInner := func() {
		tbl := ui.Column(c.Key(blkKey + "-tbl")).Border(0.5, ctx.Tones.CardBorder).Radius(8).Clip()
		if !needScroll {
			tbl.FillWidth().MinWidth(0)
		}
		tbl.Children(func() {
			a.renderNativeTableHeader(c, ctx, blkKey, blk, sortSt, needScroll, colWidths)
			for rIdx, rowData := range rows {
				ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
				rowEl := ui.Row(c.Key(fmt.Sprintf("%s-r-%d", blkKey, rIdx))).FillWidth().Padding(7, 10).Gap(8).AlignItems(ui.Center)
				if rIdx%2 == 1 {
					rowEl.Background(ctx.P.Text.Alpha(0.02))
				}
				rowEl.Children(func() {
					for colIdx, col := range blk.Columns {
						val := ""
						if colIdx < len(rowData) {
							val = rowData[colIdx]
						}
						cell := ui.Box(c.Key(fmt.Sprintf("%s-c-%d-%d", blkKey, rIdx, colIdx))).AlignItems(tableAlign(col.Align))
						if needScroll {
							cell.Width(colWidths[colIdx]).Shrink(0)
						} else {
							cell.Grow(1).MinWidth(0)
						}
						cell.Children(func() {
							ui.Text(c, val).FontSize(12).FontFeatures("tnum").TextColor(ctx.P.Text).SingleLine().Ellipsis("…")
						})
					}
				})
			}
		})
	}
	if needScroll {
		ui.ScrollHorizontal(c.Key(blkKey + "-tbl-scr")).FillWidth().MinWidth(0).Children(renderTableInner)
	} else {
		renderTableInner()
	}
}

func (a *Controller) renderNativeTableHeader(
	c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock,
	sortSt agentTableSortState, needScroll bool, colWidths []float32,
) {
	hdr := ui.Row(c.Key(blkKey + "-hdr")).FillWidth().Background(ctx.P.Text.Alpha(0.04)).
		Padding(7, 10).Gap(8).AlignItems(ui.Center)
	hdr.Children(func() {
		for colIdx, col := range blk.Columns {
			label := col.Label
			if blk.Sortable && sortSt.col == colIdx && sortSt.dir != 0 {
				if sortSt.dir == 1 {
					label += " ↑"
				} else {
					label += " ↓"
				}
			}
			cellAlign := tableAlign(col.Align)
			if blk.Sortable {
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-h-%d", blkKey, colIdx))).
					AlignItems(cellAlign).Label(label)
				if needScroll {
					btn.Width(colWidths[colIdx]).Shrink(0)
				} else {
					btn.Grow(1).MinWidth(0)
				}
				btn.Children(func() {
					ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(ctx.Tones.Secondary).SingleLine().Ellipsis("…")
				})
				btn.OnClick(func() {
					ctx.State.cycleTableSort(blkKey, colIdx)
					a.Host.InvalidateAllWindows()
				})
				continue
			}
			cell := ui.Box(c.Key(fmt.Sprintf("%s-h-%d", blkKey, colIdx))).AlignItems(cellAlign)
			if needScroll {
				cell.Width(colWidths[colIdx]).Shrink(0)
			} else {
				cell.Grow(1).MinWidth(0)
			}
			cell.Children(func() {
				ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(ctx.Tones.Secondary).SingleLine().Ellipsis("…")
			})
		}
	})
}

func sortNativeTableRows(blk genui.UIBlock, sortSt agentTableSortState) [][]string {
	rows := make([][]string, len(blk.Rows))
	copy(rows, blk.Rows)
	if !blk.Sortable || sortSt.dir == 0 || sortSt.col < 0 || sortSt.col >= len(blk.Columns) {
		return rows
	}
	colIdx, desc := sortSt.col, sortSt.dir == 2
	sort.SliceStable(rows, func(i, j int) bool {
		va, vb := "", ""
		if colIdx < len(rows[i]) {
			va = strings.TrimSpace(rows[i][colIdx])
		}
		if colIdx < len(rows[j]) {
			vb = strings.TrimSpace(rows[j][colIdx])
		}
		na, oka := parseSortableNumber(va)
		nb, okb := parseSortableNumber(vb)
		var less bool
		if oka && okb {
			less = na < nb
		} else {
			less = strings.ToLower(va) < strings.ToLower(vb)
		}
		if desc {
			return !less
		}
		return less
	})
	return rows
}

func tableAlign(align string) ui.Align {
	switch align {
	case "end":
		return ui.End
	case "center":
		return ui.Center
	default:
		return ui.Start
	}
}

func parseSortableNumber(s string) (float64, bool) {
	cleaned := strings.TrimSpace(s)
	cleaned = strings.TrimPrefix(cleaned, "$")
	cleaned = strings.TrimPrefix(cleaned, "¥")
	cleaned = strings.TrimPrefix(cleaned, "€")
	cleaned = strings.TrimSuffix(cleaned, "%")
	cleaned = strings.ReplaceAll(cleaned, ",", "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(cleaned, 64)
	return v, err == nil
}
