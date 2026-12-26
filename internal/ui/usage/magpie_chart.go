package usage

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	magpieAxisHeight  = float32(20) // the dates under the bars
	magpieValueHeight = float32(18) // the number over the marked bar
)

// magpieBars moves the bars from the heights they had to the ones they get.
type magpieBars struct {
	epoch    int
	from, to []float32
}

// heights are the bars now, as shares of the plot.
func (b *magpieBars) heights(el ui.Element, want []float32, anim ui.Animation, still bool) []float32 {
	move := func() []float32 {
		at := float32(b.epoch)
		if still {
			at = el.Jump("bars", at)
		} else {
			at = el.AnimateTo("bars", at, anim)
		}
		part := max(0, at-float32(b.epoch-1))
		now := make([]float32, len(b.to))
		for i, to := range b.to {
			now[i] = max(0, b.from[i]+(to-b.from[i])*part)
		}
		return now
	}
	now := move()
	if slices.Equal(b.to, want) {
		return now
	}
	if len(now) != len(want) {
		now = make([]float32, len(want)) // another period grows from the ground
	}
	el.Jump("bars", float32(b.epoch))
	b.epoch++
	b.from, b.to = now, want
	return move()
}

// magpieTicks are the lines of the axis: round numbers from nothing to just
// over peak, as few as two steps and no more than four.
func magpieTicks(peak float64, whole bool) []float64 {
	if peak <= 0 {
		peak = 1
	}
	base := math.Pow(10, math.Floor(math.Log10(peak))-1)
	step, steps := 0.0, 0.0
	for _, by := range []float64{1, 2, 2.5, 5, 10, 20, 25, 50} {
		size := by * base
		if whole && size != math.Trunc(size) {
			continue
		}
		if n := math.Ceil(peak/size - 1e-9); n <= 4 && (step == 0 || n >= 2 && n*size < step*steps) {
			step, steps = size, max(n, 2)
		}
	}
	ticks := make([]float64, int(steps)+1)
	for i := range ticks {
		ticks[i] = float64(i) * step
	}
	return ticks
}

// magpiePointLabel is the short name of a bar, for the axis.
func magpiePointLabel(tx locales.Messages, bucket kongproto.MagpieBucket, start string) string {
	if bucket == kongproto.MagpieBucketHour {
		return usageFormatHourLabel(start, tx)
	}
	return usageFormatDayLabel(start, tx)
}

// span is the days a bar covers inside the shown period, false for an hour.
func (sc *magpieScene) span(i int) (magpieSpan, bool) {
	start := sc.usage.Points[i].Start
	switch sc.usage.Bucket {
	case kongproto.MagpieBucketDay:
		return magpieSpan{start, start}, true
	case kongproto.MagpieBucketWeek:
		first, err := time.Parse(time.DateOnly, start)
		last := first.AddDate(0, 0, 6).Format(time.DateOnly)
		return magpieSpan{max(start, sc.question.SinceDay), min(last, sc.question.UntilDay)}, err == nil
	}
	return magpieSpan{}, false
}

func (s magpieSpan) title(tx locales.Messages) string {
	if s.since == s.until {
		return usageFormatDayLabel(s.since, tx)
	}
	return tx.UsageDateRange(usageFormatDayLabel(s.since, tx), usageFormatDayLabel(s.until, tx))
}

// pointTitle names a bar in full.
func (sc *magpieScene) pointTitle(i int) string {
	if span, ok := sc.span(i); ok {
		return span.title(sc.tx)
	}
	return usageFormatDateTimeShort(sc.usage.Points[i].Start, sc.tx)
}

// renderMagpieChart draws the bars and returns the one under the pointer, or
// the one a finger left marked, -1 for none.
func (u *Controller) renderMagpieChart(c *ui.Context, sc *magpieScene, height float32) int {
	m, p, points := &u.Magpie, sc.p, sc.usage.Points
	peak := 0.0
	for _, pt := range points {
		peak = max(peak, m.measure.of(pt.MagpieTotals))
	}
	counted := m.measure == magpieRequests || m.measure == magpieFailed
	ticks := magpieTicks(peak, counted)
	top := ticks[len(ticks)-1]
	want := make([]float32, len(points))
	for i, pt := range points {
		want[i] = float32(m.measure.of(pt.MagpieTotals) / top)
	}
	tickText := make([]string, len(ticks))
	tickW := make([]float32, len(ticks))
	gutter := float32(0)
	for i, v := range ticks {
		if counted {
			tickText[i] = kongproto.FormatCount(int64(v + 0.5))
		} else {
			tickText[i] = formatChartTick(v, m.measure == magpieCost)
		}
		tickW[i] = usageTextW(c, tickText[i], kit.FontCaption, kit.WeightRegular)
		gutter = max(gutter, tickW[i])
	}
	gutter += 10

	plot := kit.KeepSidewaysDrag(ui.Box(c.Key("usage-magpie-plot"))).Bind(&m.plot).FillWidth().Height(height).
		Role(ui.RoleImage).Label(sc.title())
	n := float32(len(points))
	hover := -1
	px, _, over := plot.PointerPosition()
	if width := m.plot.Bounds(c).W - gutter; over && width > 0 && px >= gutter && n > 0 {
		hover = min(len(points)-1, int((px-gutter)/width*n))
	}
	finger := u.host.UsesTouchUI(c)
	if finger {
		if hover >= 0 {
			m.marked = hover + 1
		} else {
			hover = min(m.marked, len(points)) - 1
		}
	}

	anim, still := kit.MotionControlAnim(u.host.MotionMode()), u.host.MotionDisabled(c)
	heights := m.bars.heights(plot, want, anim, still)
	dim := float32(0)
	if hover >= 0 {
		dim = 1
	}
	if still {
		dim = plot.Jump("dim", dim)
	} else {
		dim = plot.AnimateTo("dim", dim, anim)
	}

	labels := make([]string, len(points))
	labelW := make([]float32, len(points))
	widest := float32(0)
	for i, pt := range points {
		labels[i] = magpiePointLabel(sc.tx, sc.usage.Bucket, pt.Start)
		labelW[i] = usageTextW(c, labels[i], kit.FontCaption, kit.WeightRegular)
		widest = max(widest, labelW[i])
	}
	title, value := "", ""
	var titleW, valueW float32
	if hover >= 0 {
		title, value = sc.pointTitle(hover), m.measure.text(sc.tx, points[hover].MagpieTotals)
		titleW = usageTextW(c, title, kit.FontCaption, kit.WeightRegular)
		valueW = usageTextW(c, value, kit.FontLabel, kit.WeightRegular)
	}

	color := p.Accent
	if m.measure == magpieFailed {
		color = p.Danger
	}
	plot.Draw(func(pt *ui.Painter, r ui.Rect) {
		x, w := r.X+gutter, r.W-gutter
		ground := r.Y + r.H - magpieAxisHeight
		full := ground - r.Y - magpieValueHeight
		for i := range ticks {
			y := ground - full*float32(i)/float32(len(ticks)-1)
			line := p.BorderStrong.Alpha(0.45)
			if i == 0 {
				line = p.BorderStrong
			}
			pt.Fill(ui.Rect{X: x, Y: y - 0.5, W: w, H: 1}, line, 0)
			pt.Text(x-10-tickW[i], y-kit.FontCaption*0.68, tickText[i], kit.FontCaption, p.Tertiary)
		}
		if n == 0 {
			return
		}
		slot := w / n
		barW := min(slot*0.66, 34)
		middle := func(i int) float32 { return x + slot*(float32(i)+0.5) }
		// Names may reach into the card's margin, so they stay under their bar.
		within := func(at, wide float32) float32 { return max(x-8, min(at-wide/2, x+w+8-wide)) }
		for i, h := range heights {
			alpha := 0.92 - 0.60*dim
			if i == hover {
				alpha = 1
			}
			barH := full * min(h, 1)
			if want[i] > 0 {
				barH = max(barH, 2)
			}
			radius := min(3, barW/2, barH)
			pt.FillRadii(ui.Rect{X: middle(i) - barW/2, Y: ground - barH, W: barW, H: barH},
				[4]float32{radius, radius, 0, 0}, color.Alpha(alpha))
		}
		// The dates count back from the last bar, as many as fit.
		dateY := ground + 6
		titleX := float32(0)
		if hover >= 0 {
			titleX = within(middle(hover), titleW)
		}
		step := 1
		for float32(step)*slot < widest+16 {
			step++
		}
		for i := len(points) - 1; i >= 0; i -= step {
			at := within(middle(i), labelW[i])
			if hover >= 0 && at < titleX+titleW+10 && at+labelW[i] > titleX-10 {
				continue
			}
			pt.Text(at, dateY, labels[i], kit.FontCaption, p.Tertiary)
		}
		if hover >= 0 {
			pt.Text(titleX, dateY, title, kit.FontCaption, p.Text)
			y := ground - full*min(heights[hover], 1) - magpieValueHeight
			pt.Text(within(middle(hover), valueW), y, value, kit.FontLabel, p.Text)
		}
	})
	if hover >= 0 && !finger {
		if span, ok := sc.span(hover); ok {
			plot.OnClick(func() { u.openMagpieSpan(span) })
		}
	}
	return hover
}
