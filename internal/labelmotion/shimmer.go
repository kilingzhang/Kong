package labelmotion

import (
	"sort"

	"github.com/egoist/mygo/ui"
)

const (
	// shimmerStep is the width of the strips the label is drawn in, each in
	// one color. The highlight is many times wider, so no step shows.
	shimmerStep = float32(4)
	// shimmerRate is how often the highlight moves in a second. A window in
	// which nothing else does then draws half as many frames.
	shimmerRate = 30
)

type shimmerTextKey struct{}

// shimmerText is what the label measured last, and what fits of it.
type shimmerText struct {
	text     string
	fontSize float32
	weight   int
	width    float32
	room     float32
	fitting  string
}

// fit returns as much of the label as room holds, with an ellipsis when that
// is not all of it.
func (t *shimmerText) fit(p *ui.Painter, room float32, span ui.Span) string {
	if t.width <= room+0.5 {
		return t.text
	}
	if t.fitting == "" || t.room != room {
		runes := []rune(t.text)
		n := sort.Search(len(runes), func(n int) bool {
			span.Text = string(runes[:n+1]) + "…"
			w, _ := p.MeasureText(0, span)
			return w > room
		})
		t.room, t.fitting = room, string(runes[:n])+"…"
	}
	return t.fitting
}

// paintShimmer draws the label strip by strip, in the colors the highlight
// gives each. A shader over the whole label would need the GPU, whose memory
// a window otherwise gives back while only small things move in it.
func paintShimmer(p *ui.Painter, box ui.Rect, span ui.Span, width float32, base ui.Color, style Style) {
	band := agentShimmerBandAt(p.Now(), width, style)
	margin := float32(0)
	if style.Glow.A != 0 {
		margin = shimmerGlowBlur
	}
	for x := -margin; x < box.W+margin; x += shimmerStep {
		strip := span
		strip.Color, strip.Shadow = band.colorAt(x+shimmerStep/2, base), band.shadowAt(x+shimmerStep/2)
		p.Clip(ui.Rect{X: box.X + x, Y: box.Y - margin, W: shimmerStep, H: box.H + 2*margin}, 0, func() {
			p.RichText(box.X, box.Y, 0, strip)
		})
	}
	p.AnimationFrameRate(shimmerRate)
}

func renderAgentShimmerText(c *ui.Context, text string, fontSize float32, color ui.Color, style Style) {
	span := ui.Span{Text: text, Size: fontSize, Weight: style.Weight, Features: "tnum"}
	label := ui.RichText(c, span).TextColor(color).SingleLine().Shrink(1).MinWidth(0)
	measured := ui.Local(label, shimmerTextKey{}, func() shimmerText { return shimmerText{} })
	if measured.text != text || measured.fontSize != fontSize || measured.weight != style.Weight {
		width, _ := c.MeasureText(0, span)
		*measured = shimmerText{text: text, fontSize: fontSize, weight: style.Weight, width: width}
	}
	width := measured.width
	if width > 460 {
		label.Ellipsis("…")
	}
	if width < 1 || c.WindowHidden() {
		return
	}
	if style.Lightweight || isTouchLightweight(c) {
		if style.Highlight.A > 0 {
			label.TextColor(color.Mix(style.Highlight, 0.20))
		}
		return
	}
	label.TextColor(ui.Color{}).DrawOver(func(p *ui.Painter, box ui.Rect) {
		shown := span
		shown.Text = measured.fit(p, box.W, span)
		paintShimmer(p, box, shown, width, color, style)
	})
}
