package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/labelmotion"
)

type agentLabelStyle = labelmotion.Style

func agentLabelMorphElapsedValue() time.Duration { return labelmotion.LastMorphElapsed }

func renderAgentMorphLabel(c *ui.Context, key, label string, fontSize float32, color ui.Color, style agentLabelStyle) ui.Element {
	return labelmotion.RenderMorphLabel(c, key, label, fontSize, color, style)
}

func agentShimmerHighlight(dark bool, base ui.Color) ui.Color {
	return labelmotion.ShimmerHighlight(dark, base)
}

func agentMorphEase(t float32) float32 { return labelmotion.MorphEase(t) }
