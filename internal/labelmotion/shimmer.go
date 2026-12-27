package labelmotion

import (
	"sort"

	"github.com/egoist/mygo/ui"
)

const (
	// shimmerStep is the least width of the strips the label is drawn in, each
	// in one color, and shimmerSteps how many the highlight is wide at least,
	// from its middle to where it is a good half as bright: a wide label has a
	// wide highlight, and would else be drawn in more than a hundred strips.
	shimmerStep  = float32(4)
	shimmerSteps = 6
	// shimmerRate is how often the highlight moves in a second. At 30 the whole
	// window looked slow while an agent worked, so it moves as often as anything
	// that glides does; a faster display still draws no more frames than this.
	shimmerRate = 60
	// shimmerGlowReach is how far around the label its glow is drawn: beyond, it
	// is too faint to see, and what stands beside the label, as a loader does,
	// is left alone.
	shimmerGlowReach = float32(5)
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

// paintShimmer draws the label with the highlight running over it. A Mac plays
// the highlight by itself where the window can hand it one
// (Painter.AnimationSweep): then the label is only painted at rest, and lit all
// over for it to show through the light, and what runs costs nothing. Else it is
// drawn strip by strip, in the colors the highlight gives each. A shader over the
// whole label would need the GPU, whose memory a window otherwise gives back
// while only small things move in it.
func paintShimmer(p *ui.Painter, box ui.Rect, span ui.Span, width float32, base ui.Color, style Style) {
	margin := float32(0)
	if style.Glow.A != 0 {
		margin = shimmerGlowReach
	}
	draw := func(x, to float32, color ui.Color, shadow ui.TextShadow) {
		strip := span
		strip.Color, strip.Shadow = color, shadow
		p.Clip(ui.Rect{X: box.X + x, Y: box.Y - margin, W: to - x, H: box.H + 2*margin}, 0, func() {
			p.RichText(box.X, box.Y, 0, strip)
		})
	}
	end := box.W + margin
	band, layer := shimmerBand(p, box.X, width, style)
	switch layer {
	case 0:
		draw(-margin, end, base, ui.TextShadow{})
		return
	case 1:
		draw(-margin, end, base, band.shadow(1))
		return
	case 2:
		draw(-margin, end, band.lit(1, base), band.shadow(1))
		return
	}
	step := max(shimmerStep, float32(int(band.sigma/shimmerSteps)))
	// Strips beside each other in one color, as all past the highlight are, are
	// one.
	for x := -margin; x < end; {
		color, shadow := band.colorAt(x+step/2, base), band.shadowAt(x+step/2)
		to := x + step
		for to < end && band.colorAt(to+step/2, base) == color && band.shadowAt(to+step/2) == shadow {
			to += step
		}
		draw(x, to, color, shadow)
		x = to
	}
}

// shimmerBand returns the highlight as it is now over the label at left, and
// asks for its next frame, with layer less than 0. Else the label is to be
// painted for the system to run the highlight over it: at rest for 0, with its
// whole glow for 1, and lit all over too for 2.
func shimmerBand(p *ui.Painter, left, width float32, style Style) (band agentShimmerBand, layer int) {
	band = agentShimmerBandAt(shimmerAt(p.Now()), width, style)
	if !band.active {
		p.AnimationFrameRate(shimmerRate)
		return band, -1
	}
	lights := [][]float32{shimmerGlowLight, shimmerColorLight}
	if style.Glow.A == 0 {
		lights = lights[1:]
	}
	x, layer := p.AnimationSweep(ShimmerPeriod, shimmerRate, left+band.from, left+band.to, shimmerReach*band.sigma, lights...)
	band.bandX = x - left
	if layer > 0 {
		layer += 2 - len(lights)
	}
	return band, layer
}

// shimmerReach is how many times its sigma the highlight reaches to either side.
const shimmerReach = 2.2

// shimmerGlowLight and shimmerColorLight are how strongly the highlight brings
// in the glow and its color, from one side to the other.
var shimmerGlowLight, shimmerColorLight = func() (glow, color []float32) {
	const n = 65
	band := agentShimmerBand{active: true, sigma: 1}
	for i := range n {
		w := band.weightAt(shimmerReach * (2*float32(i)/(n-1) - 1))
		glow, color = append(glow, shimmerGlowOf(w)), append(color, shimmerColorOf(w))
	}
	return glow, color
}()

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
