package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
)

type agentLabelStyle = labelmotion.Style

func renderAgentMorphLabel(c *ui.Context, key, label string, fontSize float32, color ui.Color, style agentLabelStyle) ui.Element {
	return labelmotion.RenderMorphLabel(c, key, label, fontSize, color, style)
}

func agentShimmerStyle(dark bool, p kit.Palette, base ui.Color, shimmer, disableMotion bool) agentLabelStyle {
	if !shimmer {
		return agentLabelStyle{DisableMotion: disableMotion}
	}
	primary, _, _ := kit.PixelAccents(dark, p)
	return agentLabelStyle{
		DisableMotion: disableMotion,
		Shimmer:       true,
		Highlight:     labelmotion.AccentShimmerHighlight(dark, base, p.Text, primary),
		Glow:          labelmotion.AccentShimmerGlow(dark, primary),
	}
}

func agentMorphEase(t float32) float32 { return labelmotion.MorphEase(t) }
