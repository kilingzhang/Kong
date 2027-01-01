package usage

import (
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	magpieAxisHeight  = float32(20) // the dates under the bars
	magpieValueHeight = float32(18) // the number over the marked bar
)

// magpieBars are the heights of the bars, as shares of the plot. They move from
// what they were to what they get.
type magpieBars struct {
	from, to []float32
	part     *ui.Animated // of the way
}

func (b *magpieBars) heights() []float32 {
	now, part := make([]float32, len(b.to)), max(0, b.part.Peek())
	for i, to := range b.to {
		now[i] = max(0, b.from[i]+(to-b.from[i])*part)
	}
	return now
}

func (b *magpieBars) turn(want []float32) {
	if slices.Equal(b.to, want) {
		return
	}
	now := b.heights()
	if len(now) != len(want) {
		now = make([]float32, len(want)) // another period grows from the ground
	}
	b.from, b.to = now, want
	if kit.MotionContextDisabled() {
		b.part.Jump(1)
		return
	}
	b.part.Jump(0)
	b.part.Set(1)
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
func (sc magpieScene) span(i int) (magpieSpan, bool) {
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

func (span magpieSpan) title(tx locales.Messages) string {
	if span.since == span.until {
		return usageFormatDayLabel(span.since, tx)
	}
	return tx.UsageDateRange(usageFormatDayLabel(span.since, tx), usageFormatDayLabel(span.until, tx))
}

// pointTitle names a bar in full.
func (sc magpieScene) pointTitle(i int) string {
	if span, ok := sc.span(i); ok {
		return span.title(sc.tx)
	}
	return usageFormatDateTimeShort(sc.usage.Points[i].Start, sc.tx)
}

// magpieBarNumbers is what the bars are drawn from.
type magpieBarNumbers struct {
	points  []kongproto.MagpieUsagePoint
	bucket  kongproto.MagpieBucket
	measure magpieMeasure
}

func (n magpieBarNumbers) same(o magpieBarNumbers) bool {
	return n.bucket == o.bucket && n.measure == o.measure && slices.Equal(n.points, o.points)
}

// magpieAxis is what stands around the bars, laid out.
type magpieAxis struct {
	ticks  []*ui.TextLayout
	gutter float32 // left of the bars, for the ticks
	names  []*ui.TextLayout
	widest float32 // of the names
	bars   []float32
	color  s.Color
}

func (pg page) magpieAxis(n magpieBarNumbers) magpieAxis {
	peak := 0.0
	for _, pt := range n.points {
		peak = max(peak, n.measure.of(pt.MagpieTotals))
	}
	small := s.Of(s.FontSize(kit.FontCaption))
	ax := magpieAxis{color: pg.p.Accent}
	if n.measure == magpieFailed {
		ax.color = pg.p.Danger
	}
	counted := n.measure == magpieRequests || n.measure == magpieFailed
	ticks := magpieTicks(peak, counted)
	for _, v := range ticks {
		text := formatChartTick(v, n.measure == magpieCost)
		if counted {
			text = kongproto.FormatCount(int64(v + 0.5))
		}
		tick := ui.ShapeText(text, small, 0)
		ax.ticks, ax.gutter = append(ax.ticks, tick), max(ax.gutter, tick.Width)
	}
	ax.gutter += 10
	for _, pt := range n.points {
		name := ui.ShapeText(magpiePointLabel(pg.tx, n.bucket, pt.Start), small, 0)
		ax.names, ax.widest = append(ax.names, name), max(ax.widest, name.Width)
		ax.bars = append(ax.bars, float32(n.measure.of(pt.MagpieTotals)/ticks[len(ticks)-1]))
	}
	return ax
}

// magpieChart draws the bars. The one under the mouse, or that a finger left
// marked, is the one marked tells, -1 for none, which spot has a part in. With
// grow they come up from the ground.
func (pg page) magpieChart(scene func() magpieScene, spot *ui.Signal[int], marked func() int, height float32, grow bool) {
	u, m, p := pg.Controller, &pg.Magpie, pg.p
	finger := kit.UsesTouchControls()
	numbers := ui.NewMemoFunc(live.Of(func() magpieBarNumbers {
		sc := scene()
		return magpieBarNumbers{sc.usage.Points, sc.usage.Bucket, sc.measure}
	}), magpieBarNumbers.same)
	axis := ui.NewMemoFunc(func() magpieAxis { return pg.magpieAxis(numbers.Get()) }, func(_, _ magpieAxis) bool { return false })

	plot := ui.Box().Key("usage-magpie-plot").DragAxis(s.Horizontal).Style(s.Width(s.Fill), s.Height(height)).
		Role(ui.RoleImage).Label(live.Of(func() string { return scene().title() }))
	pointed(plot, func(x, _ float32, in bool) {
		at, n := -1, len(numbers.Peek().points)
		gutter := axis.Peek().gutter
		if w := plot.LayoutBounds().W - gutter; in && w > 0 && x >= gutter && n > 0 {
			at = min(n-1, int((x-gutter)/w*float32(n)))
		}
		spot.Set(at)
		if finger && at >= 0 {
			m.marked = at + 1
		}
	})
	if !finger {
		plot.OnClick(func() {
			if at := marked(); at >= 0 {
				if span, ok := ui.Untrack(scene).span(at); ok {
					u.openMagpieSpan(span)
				}
			}
		})
	}

	anim := kit.MotionControlAnim(kit.MotionContextMode())
	bars := &magpieBars{to: axis.Peek().bars, part: ui.NewAnimated(1, anim)}
	bars.from = bars.to
	if grow {
		bars.to = nil
	}
	dim := kit.Moving(func() float32 { return kit.BoolToFloat(marked() >= 0) }, anim, kit.MotionContextDisabled())
	ui.WatchFunc(axis.Get, func(ax, _ magpieAxis) {
		bars.turn(ax.bars)
		plot.Repaint()
	}, func(_, _ magpieAxis) bool { return false })
	type mark struct {
		at           int
		title, value string
	}
	named := ui.NewMemo(live.Of(func() mark {
		at, sc := marked(), scene()
		if at < 0 {
			return mark{at: -1}
		}
		return mark{at, sc.pointTitle(at), sc.measure.text(pg.tx, sc.usage.Points[at].MagpieTotals)}
	}))
	ui.Watch(named.Get, func(mark, mark) { plot.Repaint() })
	for _, moving := range []*ui.Animated{bars.part, dim} {
		ui.Watch(moving.Get, func(float32, float32) { plot.Repaint() })
	}
	plot.Draw(func(pt *ui.Painter, r ui.Rect) {
		ax, now, heights := axis.Peek(), named.Peek(), bars.heights()
		x, w := r.X+ax.gutter, r.W-ax.gutter
		ground := r.Y + r.H - magpieAxisHeight
		full := ground - r.Y - magpieValueHeight
		for i, tick := range ax.ticks {
			y := ground - full*float32(i)/float32(len(ax.ticks)-1)
			line := p.BorderStrong.Alpha(0.45)
			if i == 0 {
				line = p.BorderStrong
			}
			pt.Fill(ui.Rect{X: x, Y: y - 0.5, W: w, H: 1}, line, 0)
			pt.Text(tick, x-10-tick.Width, y-kit.FontCaption*0.68, p.Tertiary)
		}
		n := min(len(ax.names), len(heights))
		if n == 0 {
			return
		}
		slot := w / float32(n)
		barW := min(slot*0.66, 34)
		middle := func(i int) float32 { return x + slot*(float32(i)+0.5) }
		// Names may reach into the card's margin, so they stay under their bar.
		within := func(at, wide float32) float32 { return max(x-8, min(at-wide/2, x+w+8-wide)) }
		for i, h := range heights {
			alpha := 0.92 - 0.60*dim.Peek()
			if i == now.at {
				alpha = 1
			}
			barH := full * min(h, 1)
			if ax.bars[i] > 0 {
				barH = max(barH, 2)
			}
			radius := min(3, barW/2, barH)
			pt.FillRadii(ui.Rect{X: middle(i) - barW/2, Y: ground - barH, W: barW, H: barH}, [4]float32{radius, radius, 0, 0}, ax.color.Alpha(alpha))
		}
		dateY := ground + 6
		var title *ui.TextLayout
		titleX := float32(0)
		if now.at >= 0 && now.at < n {
			title = pt.ShapeText(now.title, s.FontSize(kit.FontCaption), 0)
			titleX = within(middle(now.at), title.Width)
		}
		// The dates count back from the last bar, as many as fit.
		step := 1
		for float32(step)*slot < ax.widest+16 {
			step++
		}
		for i := n - 1; i >= 0; i -= step {
			name := ax.names[i]
			at := within(middle(i), name.Width)
			if title != nil && at < titleX+title.Width+10 && at+name.Width > titleX-10 {
				continue
			}
			pt.Text(name, at, dateY, p.Tertiary)
		}
		if title != nil {
			pt.Text(title, titleX, dateY, p.Text)
			value := pt.ShapeText(now.value, s.FontSize(kit.FontLabel), 0)
			pt.Text(value, within(middle(now.at), value.Width), ground-full*min(heights[now.at], 1)-magpieValueHeight, p.Text)
		}
	})
}
