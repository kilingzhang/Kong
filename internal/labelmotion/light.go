package labelmotion

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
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

// glow is the light behind lit letters, none when its color is not set.
type glow struct{ color s.Color }

type agentShimmerBand struct {
	active bool
	// bandX is where the middle of the highlight is, which goes from from to
	// to in a ShimmerPeriod.
	bandX, from, to, sigma float32
	highlight, glow        s.Color
}

func agentShimmerBandAt(at time.Duration, total float32, style Style) agentShimmerBand {
	if total < 1 {
		return agentShimmerBand{}
	}
	phase := float32(at) / float32(ShimmerPeriod)
	spanWidth := max(total, 64)
	sigma := max(float32(16), min(float32(78), spanWidth*0.22))
	// Sweep cleanly across the full label then leave a calm ~360ms dark breath
	// before the next beam enters from the left.
	startX := -1.6 * sigma
	endX := spanWidth + 2.8*sigma
	return agentShimmerBand{
		active:    true,
		from:      startX,
		to:        endX,
		bandX:     startX + phase*(endX-startX),
		sigma:     sigma,
		highlight: style.Highlight,
		glow:      style.Glow,
	}
}

func (sb agentShimmerBand) weightAt(xCenter float32) float32 {
	if !sb.active || sb.sigma < 1 {
		return 0
	}
	d := (xCenter - sb.bandX) / sb.sigma
	return float32(math.Exp(-float64(d * d)))
}

// shimmerColorOf and shimmerGlowOf are how far the highlight brings in its color
// and its glow where it weighs w.
func shimmerColorOf(w float32) float32 {
	if w < 0.01 {
		return 0
	}
	return float32(math.Pow(float64(w), 0.82))
}

func shimmerGlowOf(w float32) float32 {
	if w <= 0.14 {
		return 0
	}
	gw := clamp01((w - 0.14) / 0.86)
	return gw * gw
}

// lit is base as far in the highlight's color as lift tells.
func (sb agentShimmerBand) lit(lift float32, base s.Color) s.Color {
	if lift == 0 {
		return base
	}
	return base.Mix(sb.highlight, lift*0.95)
}

// shadow is the glow as far in as gw tells.
func (sb agentShimmerBand) shadow(gw float32) glow {
	if gw == 0 || !sb.active || sb.glow.A == 0 {
		return glow{}
	}
	return glow{sb.glow.Alpha(gw)}
}

func (sb agentShimmerBand) colorAt(xCenter float32, base s.Color) s.Color {
	return sb.lit(shimmerColorOf(sb.weightAt(xCenter)), base)
}

func (sb agentShimmerBand) shadowAt(xCenter float32) glow {
	return sb.shadow(shimmerGlowOf(sb.weightAt(xCenter)))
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

// paintLit draws a label with the highlight running over it, and asks for its
// next frame. draw draws all of the label in one color and glow. A Mac plays the
// highlight by itself where the window can hand it one
// (ui.Painter.AnimationSweep): then the label is only painted at rest, and lit
// all over for it to show through the light, and what runs costs nothing. Else
// it is drawn strip by strip, in the color and glow the highlight gives each.
func paintLit(p *ui.Painter, box ui.Rect, band agentShimmerBand, base s.Color, draw func(c s.Color, g glow)) {
	lights, margin := [][]float32{shimmerGlowLight, shimmerColorLight}, shimmerGlowReach
	if band.glow.A == 0 {
		lights, margin = lights[1:], 0
	}
	x, layer := p.AnimationSweep(ShimmerPeriod, shimmerRate, box.X+band.from, box.X+band.to, shimmerReach*band.sigma, lights...)
	if layer >= 0 {
		var g glow
		if layer > 0 {
			g = band.shadow(1)
		}
		if layer == len(lights) {
			base = band.lit(1, base)
		}
		p.Clip(ui.Rect{X: box.X - margin, Y: box.Y - margin, W: box.W + 2*margin, H: box.H + 2*margin}, 0, func() { draw(base, g) })
		return
	}
	band.bandX = x - box.X
	end := box.W + margin
	step := max(shimmerStep, float32(int(band.sigma/shimmerSteps)))
	// Strips beside each other in one color, as all past the highlight are, are
	// one.
	for x := -margin; x < end; {
		color, shadow := band.colorAt(x+step/2, base), band.shadowAt(x+step/2)
		to := x + step
		for to < end && band.colorAt(to+step/2, base) == color && band.shadowAt(to+step/2) == shadow {
			to += step
		}
		p.Clip(ui.Rect{X: box.X + x, Y: box.Y - margin, W: to - x, H: box.H + 2*margin}, 0, func() { draw(color, shadow) })
		x = to
	}
}

func ShimmerHighlight(dark bool, color s.Color) s.Color {
	if dark {
		return color.Mix(s.RGBA(255, 255, 255, 1), 0.78)
	}
	return color.Mix(s.RGBA(0, 0, 0, 1), 0.45)
}

// AccentShimmerHighlight returns the luminous peak color of the running label
// sweep, harmonizing with the active theme's primary accent.
func AccentShimmerHighlight(dark bool, base, textCol, accent s.Color) s.Color {
	if dark {
		if accent.A == 0 {
			return ShimmerHighlight(true, base)
		}
		return s.RGBA(255, 255, 255, 1).Mix(accent, 0.20)
	}
	if textCol.A == 0 {
		textCol = s.RGBA(20, 22, 32, 1)
	}
	if accent.A == 0 {
		return ShimmerHighlight(false, base)
	}
	return textCol.Mix(accent, 0.44).Alpha(0.98)
}

// AccentShimmerGlow returns the soft optical bloom tint cast behind the lit
// characters of an in-progress label.
func AccentShimmerGlow(dark bool, accent s.Color) s.Color {
	if accent.A == 0 {
		return s.Color{}
	}
	if dark {
		return accent.Alpha(0.84)
	}
	return accent.Alpha(0.30)
}
