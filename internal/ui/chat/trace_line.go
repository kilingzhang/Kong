package chat

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// traceSet is how the lines of an agent's steps are set.
type traceSet uint8

const (
	// tracePlain is for a line of its own in the chat.
	tracePlain traceSet = iota
	// traceLive is for a line beneath the one that says what the agent does now.
	traceLive
	// traceRail is for a line along the rail of an opened history.
	traceRail
)

const (
	// traceRowHigh is how high a plain line is, before a finger has to hit it.
	traceRowHigh = 26
	// traceMarkSize is how large the dot of a line is.
	traceMarkSize = 6
)

// traceFont is the size of the words of a line.
func (l look) traceFont(set traceSet) float32 {
	if set == tracePlain {
		return l.Host.ScaledDocFont(kit.FontReading)
	}
	return l.Host.ScaledDocFont(kit.FontBody)
}

// traceLine is a line of a trace: a button that reaches a little beyond its
// words, so that the words line up with the text above it.
func (l look) traceLine(set traceSet, says func() string) ui.Element {
	row := ui.ButtonBase().Style(s.MinWidth(0), s.Radius(7), s.Gap(4), s.Justify(s.Start)).Label(says)
	switch set {
	case traceLive:
		return row.Style(s.MinHeight(kit.TraceRowSize(24)), s.Padding(2, 6, 2, 4), s.Margin(0, -6, 0, -4))
	case traceRail:
		return row.Style(s.MinHeight(kit.TraceRowSize(23)), s.Padding(2, 6), s.Margin(0, -6, 0, -6))
	}
	return row.Style(s.MinHeight(kit.TraceRowSize(traceRowHigh)), s.Padding(3, 8, 3, 6), s.MarginLeft(-6))
}

// lit has a line light up under a pointer while can does, and tells when it is.
func (l look) lit(row ui.Element, can func() bool) func() bool {
	row.Style(s.When(live.Of(can), kit.Hovered(s.Background(l.P.Hover)), s.Pressed(s.Background(l.P.Pressed))))
	over, down := kit.Over(row), kit.Down(row)
	return live.Of(func() bool { return can() && (over() || down()) })
}

// traceTones are the colors of the words of a line and of what stands beside
// them.
func (l look) traceTones(set traceSet, lit func() bool) (words, beside func() s.Color) {
	words = func() s.Color {
		if set == traceLive {
			return l.P.Text.Alpha(kit.MapBoolFloat(lit(), 0.84, 0.60))
		}
		return kit.AgentTraceLabelColor(l.T.Dark, l.P, lit())
	}
	return words, func() s.Color { return kit.AgentTraceMetaColor(l.T.Dark, l.P, lit()) }
}

// traceWords are the words of a line. A light runs over them while shines does.
func (l look) traceWords(key string, set traceSet, text func() string, tone func() s.Color, shines func() bool) ui.Element {
	still := kit.MotionContextDisabled()
	return labelmotion.RenderMorphLabel(key, text, l.traceFont(set), func() labelmotion.Style {
		st := kit.AgentShimmerStyle(l.T.Dark, l.P, tone(), shines(), still)
		st.Color = tone()
		return st
	})
}

// traceTime is how long something of a line already takes, once that is a
// second.
func (l look) traceTime(set traceSet, ms func() int64, tone func() s.Color) {
	live.Show(func() bool { return ms() >= 1000 }, func() {
		ui.Text(live.Of(func() string { return FormatAgentWorkDuration(ms()) })).
			Style(s.FontSize(l.traceFont(set)), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true), s.PaddingLeft(3))
	})
}

// traceChevron shows whether the line is open.
func traceChevron(set traceSet, open func() bool, tone func() s.Color) {
	if set == tracePlain {
		kit.RenderAgentTraceChevron(open, tone)
		return
	}
	kit.RenderAgentTraceCompactChevron(open, tone)
}

// traceGutter is the room left of a line, for a mark that moves no words.
func traceGutter(mark func()) {
	ui.Row().Style(s.Position(s.Absolute), s.Left(-9), s.Top(0), s.Bottom(0), s.Width(12), s.Justify(s.Center)).
		IgnoreInput(true).AccessHidden(true).Children(mark)
}

// traceDot is the mark of a line in this set: on the rail where there is one.
func (l look) traceDot(set traceSet, tone, light s.Color, busy bool) {
	dot := func() { kit.RenderPixelStateDot(traceMarkSize, tone, light, busy, kit.MotionContextDisabled()) }
	switch {
	case set == traceRail:
		ui.Row().Style(s.Position(s.Absolute), s.Left(-14), s.Top(0), s.Bottom(0), s.Width(12), s.Justify(s.Center)).
			IgnoreInput(true).AccessHidden(true).Children(func() {
			ui.Row().Style(s.Width(10), s.Height(10), s.Radius(5), s.Justify(s.Center), s.Background(l.P.Canvas)).Children(dot)
		})
	case set == traceLive && busy:
		ui.Row().Style(s.Width(20), s.Height(18), s.Justify(s.Center), s.NoShrink(true)).Children(dot)
	default:
		traceGutter(dot)
	}
}

// busyDot marks work that goes on beside what the agent does now.
func (l look) busyDot(set traceSet) {
	primary, _, tertiary := kit.PixelAccents(l.T.Dark, l.P)
	l.traceDot(set, primary, tertiary, true)
}

// failedDot marks work that failed.
func (l look) failedDot(set traceSet) {
	l.traceDot(set, l.P.Danger, l.P.Danger.Mix(l.P.Warning, 0.25), false)
}

// traceBadge is a word or two in a small colored box behind a line.
func traceBadge(text string, back, tone s.Color) ui.Element {
	box := ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(back), s.NoShrink(true))
	box.Children(func() {
		ui.Text(text).Style(s.FontSize(kit.FontMicro), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true))
	})
	return box
}

// ticks is the time, anew each second while on does and the window shows.
func ticks(on func() bool) func() time.Time {
	hidden := ui.Current().WindowHidden()
	return live.Every(time.Second, func() bool { return !hidden.Get() && on() })
}

// foldLine is a line of a trace that opens what stands beneath it.
type foldLine struct {
	chatPane
	// Key names the line in the chat.
	Key string
	Set traceSet
	// Label is what the line says. Says tells it in full to who cannot see the
	// line, nil when that is the same.
	Label, Says func() string
	// Shines says that the line is about work that goes on.
	Shines func() bool
	// Can says whether there is anything to open, nil when there always is.
	Can  func() bool
	Open func() bool
	Turn func(open bool)
	// Before stands before the words, and After behind them in the tone it is
	// given. Both may be nil.
	Before func()
	After  func(tone func() s.Color)
	// Small has a smaller chevron, and Tint colors the words while it lasts.
	Small bool
	Tint  func(s.Color) s.Color
}

func (f foldLine) render() ui.Element {
	live.Else(&f.Can, true)
	live.Else(&f.Shines, false)
	if f.Says == nil {
		f.Says = f.Label
	}
	row := f.traceLine(f.Set, f.Says).Expanded(f.Open).Style(s.MaxWidth(s.Percent(100)), s.Shrink(1), s.AlignSelf(s.Start))
	words, beside := f.traceTones(f.Set, f.lit(row, f.Can))
	if plain := words; f.Tint != nil {
		words = func() s.Color { return f.Tint(plain()) }
	}
	chevron := f.Set
	if f.Small {
		chevron = traceLive
	}
	kit.ApplyTouchPressScale(row, 0.985, kit.MotionContextDisabled())
	row.Children(func() {
		if f.Before != nil {
			f.Before()
		}
		f.traceWords(f.Key, f.Set, f.Label, words, f.Shines)
		if f.After != nil {
			f.After(beside)
		}
		live.Show(f.Can, func() { traceChevron(chevron, f.Open, beside) })
	})
	return row.OnClick(func() {
		if !f.Can() {
			return
		}
		kit.PlayTouchHapticSelection()
		f.Pv.holdPlace()
		f.Turn(!f.Open())
	})
}

// traceBody is what stands beneath a line once it is open, along a rail.
func (l look) traceBody(key string, open func() bool, body func()) (moves func() bool) {
	return kit.Reveal(key, kit.MotionContextDisabled(), open, func() {
		ui.Column().Style(s.Padding(3, 0, 4, 16), s.MinWidth(0)).Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.H > 6 {
				pt.Fill(ui.Rect{X: r.X + 5, Y: r.Y + 3, W: 1, H: r.H - 6}, l.Tones.Rail, 0.5)
			}
		}).Children(body)
	})
}

// traceLoader runs before a line that says what the agent does now.
func (cp chatPane) traceLoader(set traceSet) {
	size := float32(16)
	if font := cp.Host.ScaledDocFont(kit.FontReading); font > 14.5 {
		size = max(size, float32(math.Round(float64(font*1.15))))
	}
	sprite := func() ui.Element {
		return kit.RenderSessionLoadingSprite(cp.sid(), size, cp.T.Dark, cp.P, kit.MotionContextDisabled())
	}
	if set != traceLive {
		sprite().Style(s.MarginRight(3))
		return
	}
	ui.Row().Style(s.Width(20), s.Height(18), s.Justify(s.Center), s.NoShrink(true)).Children(func() { sprite() })
}
