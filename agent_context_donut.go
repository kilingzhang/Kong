package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
)

type agentContextArcSeg struct {
	start  float32
	end    float32
	active bool
}

func agentContextHasBreakdown(tu *agentproto.TokenUsageSnapshot) bool {
	if tu == nil {
		return false
	}
	return tu.LastInputTokens > 0 || tu.LastCachedInputTokens > 0 || tu.LastOutputTokens > 0 || tu.LastReasoningOutputTokens > 0
}

func agentContextCategories(dark bool, p kit.Palette, tx locales.Messages, tu *agentproto.TokenUsageSnapshot, used int64) [4]agentContextCategory {
	def := kit.Colors(dark)
	pickCol := func(c, fallback ui.Color) ui.Color {
		if c.A > 0 {
			return c
		}
		return fallback
	}
	var cached, uncached, output, reasoning int64
	if agentContextHasBreakdown(tu) {
		rawIn := max(tu.LastInputTokens, 0)
		cached = min(max(tu.LastCachedInputTokens, 0), rawIn)
		uncached = max(rawIn-cached, 0)
		rawOut := max(tu.LastOutputTokens, 0)
		reasoning = min(max(tu.LastReasoningOutputTokens, 0), rawOut)
		output = max(rawOut-reasoning, 0)
		if accounted := cached + uncached + output + reasoning; used > accounted {
			uncached += used - accounted
		}
	}
	return [4]agentContextCategory{
		{id: "cached", label: tx.AgentContextCached(), val: cached, color: pickCol(p.Info, def.Info), glyph: 0},
		{id: "uncached", label: tx.AgentContextUncached(), val: uncached, color: pickCol(p.Accent, def.Accent), glyph: 1},
		{id: "output", label: tx.AgentContextOutput(), val: output, color: pickCol(p.Success, def.Success), glyph: 2},
		{id: "reasoning", label: tx.AgentContextReasoning(), val: reasoning, color: pickCol(p.PixelSecondary, def.PixelSecondary), glyph: 3},
	}
}

func computeAgentContextSegments(cats [4]agentContextCategory, used int64, occFrac float32) [4]agentContextArcSeg {
	var segs [4]agentContextArcSeg
	if used <= 0 || occFrac <= 0 {
		return segs
	}
	totalSpan := occFrac * 2 * math.Pi
	if totalSpan > 2*math.Pi {
		totalSpan = 2 * math.Pi
	}
	nActive := 0
	for i := range cats {
		if cats[i].val > 0 {
			nActive++
		}
	}
	if nActive == 0 {
		return segs
	}
	gaps := nActive - 1
	if occFrac >= 0.995 && nActive > 1 {
		gaps = nActive
	}
	gap := float32(0.032)
	if float32(gaps)*gap > totalSpan*0.35 {
		gap = totalSpan * 0.35 / float32(max(1, gaps))
	}
	avail := totalSpan - float32(gaps)*gap
	if avail <= 0 {
		return segs
	}
	minW := min(float32(0.075), avail/float32(nActive)*0.65)
	var widths [4]float32
	remAvail := avail
	remTokens := int64(0)
	for i := range cats {
		if cats[i].val > 0 {
			widths[i] = minW
			remAvail -= minW
			remTokens += cats[i].val
		}
	}
	if remAvail > 0 && remTokens > 0 {
		for i := range cats {
			if cats[i].val > 0 {
				widths[i] += remAvail * float32(float64(cats[i].val)/float64(remTokens))
			}
		}
	}
	cursor := float32(0)
	for i := range cats {
		if cats[i].val <= 0 {
			continue
		}
		segs[i] = agentContextArcSeg{
			start:  cursor,
			end:    cursor + widths[i],
			active: widths[i] > 0.002,
		}
		cursor += widths[i] + gap
	}
	return segs
}

func agentFormatWindowShare(val, limit int64) string {
	if val <= 0 || limit <= 0 {
		return "0%"
	}
	pct := int(math.Round(float64(val) / float64(limit) * 100))
	if pct == 0 {
		return "<1%"
	}
	if pct > 100 {
		pct = 100
	}
	return strconv.Itoa(pct) + "%"
}

func formatAgentCacheHitRate(cached, input int64) (string, bool) {
	if input <= 0 {
		return "", false
	}
	c := min(max(cached, 0), input)
	if c == 0 {
		return "0%", true
	}
	if c >= input {
		return "100%", true
	}
	pct := float64(c) / float64(input) * 100
	if pct < 1.0 {
		return "<1%", true
	}
	if pct >= 99.0 {
		v := min(pct, 99.9)
		return fmt.Sprintf("%.1f%%", v), true
	}
	return strconv.Itoa(int(math.Round(pct))) + "%", true
}

func agentContextCacheHitDisplay(tu *agentproto.TokenUsageSnapshot) (text string, isCurrent bool, ok bool) {
	if tu == nil {
		return "—", false, false
	}
	if tu.LastInputTokens > 0 {
		s, has := formatAgentCacheHitRate(tu.LastCachedInputTokens, tu.LastInputTokens)
		if has {
			return s, true, true
		}
	}
	if tu.InputTokens > 0 {
		s, has := formatAgentCacheHitRate(tu.CachedInputTokens, tu.InputTokens)
		if has {
			return s, false, true
		}
	}
	return "—", false, false
}

func formatAgentTokensPerSec(tps float64) (string, bool) {
	if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return "", false
	}
	if tps >= 100 {
		return strconv.Itoa(int(math.Round(tps))), true
	}
	return fmt.Sprintf("%.1f", tps), true
}

func buildAgentAnnularSectorPath(cx, cy, rIn, rOut, a0, a1 float32) *ui.Path {
	span := a1 - a0
	if span <= 0.001 {
		return &ui.Path{}
	}
	steps := max(4, int(math.Ceil(float64(span)/0.09)))
	path := &ui.Path{}
	for i := 0; i <= steps; i++ {
		ang := float64(a0 + span*float32(i)/float32(steps))
		x := cx + rOut*float32(math.Sin(ang))
		y := cy - rOut*float32(math.Cos(ang))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	for i := steps; i >= 0; i-- {
		ang := float64(a0 + span*float32(i)/float32(steps))
		x := cx + rIn*float32(math.Sin(ang))
		y := cy - rIn*float32(math.Cos(ang))
		path.LineTo(x, y)
	}
	return path.Close()
}

func agentHitTestDonutSegment(px, py, size, rIn, rOut float32, segs [4]agentContextArcSeg) int {
	dx := px - size*0.5
	dy := py - size*0.5
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	if dist < rIn-4.5 || dist > rOut+5.5 {
		return -1
	}
	ang := float32(math.Atan2(float64(dx), float64(-dy)))
	if ang < 0 {
		ang += 2 * math.Pi
	}
	for i, s := range segs {
		if s.active && ang >= s.start && ang <= s.end {
			return i
		}
	}
	bestIdx := -1
	bestDist := float32(0.035)
	for i, s := range segs {
		if !s.active {
			continue
		}
		var edgeDist float32
		if ang < s.start {
			edgeDist = s.start - ang
		} else if ang > s.end {
			edgeDist = ang - s.end
		}
		if edgeDist < bestDist {
			bestDist = edgeDist
			bestIdx = i
		}
	}
	return bestIdx
}

func agentSegsFromAnim(animSegs [4][2]float32) [4]agentContextArcSeg {
	var out [4]agentContextArcSeg
	for i, p := range animSegs {
		out[i] = agentContextArcSeg{
			start:  p[0],
			end:    p[1],
			active: p[1]-p[0] > 0.004,
		}
	}
	return out
}

func agentSegmentRadii(rIn, rOut, lift, w float32, hasHover bool) (float32, float32) {
	segIn := rIn - 0.8*lift
	segOut := rOut + 2.6*lift
	if hasHover && lift < 0.05 {
		dim := min(max((1.0-w)/0.70, 0), 1)
		segOut -= 0.55 * dim
	}
	return segIn, segOut
}

type agentStippledDonutOpts struct {
	r             ui.Rect
	dark          bool
	p             kit.Palette
	tones         agentTones
	cats          [4]agentContextCategory
	animSegs      [4][2]float32
	weights       [4]float32
	lifts         [4]float32
	hoveredIdx    int
	sweepProgress float32
	fallbackFrac  float32
	fallbackCol   ui.Color
}

func drawAgentStippledDonut(pt *ui.Painter, o agentStippledDonutOpts) {
	r, dark, p, tones, cats, animSegs, weights, lifts, hoveredIdx, sweepProgress, fallbackFrac, fallbackCol :=
		o.r, o.dark, o.p, o.tones, o.cats, o.animSegs, o.weights, o.lifts, o.hoveredIdx, o.sweepProgress, o.fallbackFrac, o.fallbackCol
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	const rIn = float32(37.0)
	const rOut = float32(58.5)

	// Recessed 360-degree annular well with crisp inner and outer guide rims.
	wellFill := ui.RGBA(0, 0, 0, 0.28)
	innerRim := ui.RGBA(255, 255, 255, 0.09)
	outerRim := ui.RGBA(255, 255, 255, 0.13)
	if !dark {
		wellFill = tones.Rail.Alpha(0.24)
		innerRim = p.Text.Alpha(0.11)
		outerRim = p.Text.Alpha(0.13)
	}
	pt.FillPath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, 2*math.Pi), wellFill)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rIn), 0.85, innerRim)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rOut), 0.85, outerRim)

	segs := agentSegsFromAnim(animSegs)
	var maxActiveEnd float32
	for _, s := range segs {
		if s.active && s.end > maxActiveEnd {
			maxActiveEnd = s.end
		}
	}
	// When a provider reports total occupancy without category breakdown, render a single
	// neutral occupancy arc so the donut reflects usage without mislabeling it as uncached.
	useFallbackArc := maxActiveEnd <= 0.004 && fallbackFrac > 0.002
	var fallbackEnd float32
	if useFallbackArc {
		fallbackEnd = min(fallbackFrac, 1.0) * 2 * math.Pi
		maxActiveEnd = fallbackEnd
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		pt.FillPath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), fallbackCol.Alpha(fillAlpha))
	}

	// Wedge ambient tint bed and subtle outward glow behind the lifted active slice.
	for i, s := range segs {
		if !s.active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := agentSegmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		if lift > 0.02 {
			fillAlpha += 0.085 * lift
			haloPath := buildAgentAnnularSectorPath(cx, cy, max(segIn-1.0, rIn-2.0), segOut+1.4, s.start, s.end)
			pt.StrokePath(haloPath, 3.0, cats[i].color.Alpha(0.18*lift))
		}
		pt.FillPath(buildAgentAnnularSectorPath(cx, cy, segIn, segOut, s.start, s.end), cats[i].color.Alpha(min(fillAlpha*w, 0.30)))
	}

	// Fine pixel-matrix lattice inside active wedges plus structured architectural free-arc micro-dots.
	const pitch = float32(2.45)
	const halfCells = 25
	baseDotMin, baseDotSpan := float32(0.36), float32(0.58)
	freeAlpha := float32(0.24)
	if !dark {
		baseDotMin, baseDotSpan = 0.54, 0.44
		freeAlpha = 0.22
	}
	sweepingWave := sweepProgress > 0.02 && sweepProgress < 0.99 && maxActiveEnd > 0.05
	for iy := -halfCells; iy <= halfCells; iy++ {
		dy := float32(iy) * pitch
		py := cy + dy
		for ix := -halfCells; ix <= halfCells; ix++ {
			dx := float32(ix) * pitch
			dist := float32(math.Hypot(float64(dx), float64(dy)))
			if dist < rIn+0.5 || dist > rOut+3.2 {
				continue
			}
			ang := float32(math.Atan2(float64(dx), float64(-dy)))
			if ang < 0 {
				ang += 2 * math.Pi
			}
			h := uint32(ix*73856093) ^ uint32(iy*19349663) ^ 0x9e3779b9
			jitter := float32(h&255) / 255.0

			hitIdx := -1
			var hitIn, hitOut float32
			for i, s := range segs {
				if !s.active || ang < s.start+0.008 || ang > s.end-0.008 {
					continue
				}
				segIn, segOut := agentSegmentRadii(rIn, rOut, lifts[i], weights[i], hoveredIdx >= 0)
				if dist >= segIn+1.4 && dist <= segOut-1.4 {
					hitIdx = i
					hitIn = segIn
					hitOut = segOut
					break
				}
			}
			px := cx + dx
			if hitIdx >= 0 {
				lift := lifts[hitIdx]
				threshold := uint32(10)
				if hoveredIdx == hitIdx || lift > 0.35 {
					threshold = 12
				}
				if (h % 12) >= threshold {
					continue
				}
				uRad := float32(0.5)
				if span := hitOut - hitIn; span > 1 {
					uRad = min(max((dist-hitIn)/span, 0), 1)
				}
				rimBoost := float32(1.0) + 0.30*(1.0-float32(math.Sin(float64(uRad)*math.Pi)))
				frontierBoost := float32(0)
				if sweepingWave && ang <= maxActiveEnd && (maxActiveEnd-ang) < 0.28 {
					frontierBoost = (1.0 - (maxActiveEnd-ang)/0.28) * 0.42
				}
				w := weights[hitIdx]
				alpha := (baseDotMin + baseDotSpan*jitter) * rimBoost * (1.0 + frontierBoost) * min(max(w, 0.24), 1.38)
				sz := float32(1.32) + 0.46*jitter + 0.22*lift + 0.24*frontierBoost
				pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, cats[hitIdx].color.Alpha(min(alpha, 1.0)), 0.45)
			} else if useFallbackArc && ang >= 0.008 && ang <= fallbackEnd-0.008 && dist >= rIn+1.4 && dist <= rOut-1.4 {
				if (h % 12) >= 10 {
					continue
				}
				uRad := min(max((dist-rIn)/(rOut-rIn), 0), 1)
				rimBoost := float32(1.0) + 0.30*(1.0-float32(math.Sin(float64(uRad)*math.Pi)))
				alpha := (baseDotMin + baseDotSpan*jitter) * rimBoost
				sz := float32(1.32) + 0.46*jitter
				pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, fallbackCol.Alpha(min(alpha, 1.0)), 0.45)
			} else if dist >= rIn+1.6 && dist <= rOut-1.6 && ang > maxActiveEnd+0.022 {
				if (h % 7) < 2 {
					sz := float32(1.05)
					pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, tones.Tertiary.Alpha(freeAlpha*(0.62+0.38*jitter)), 0.4)
				}
			}
		}
	}

	if useFallbackArc {
		strokeAlpha := float32(0.58)
		if !dark {
			strokeAlpha = 0.66
		}
		pt.StrokePath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), 0.95, fallbackCol.Alpha(strokeAlpha))
	}

	// Crisp perimeter contours on top of the pixel lattice; lifted slice steps forward in width and opacity.
	for i, s := range segs {
		if !s.active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := agentSegmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
		strokeW := float32(0.95) + 0.60*lift
		alpha := float32(0.58)
		if !dark {
			alpha = 0.66
		}
		if lift > 0.02 || hoveredIdx == i {
			alpha = alpha + (0.98-alpha)*max(lift, 0.3)
		} else if hoveredIdx >= 0 {
			alpha *= max(w, 0.26)
		}
		pt.StrokePath(buildAgentAnnularSectorPath(cx, cy, segIn, segOut, s.start, s.end), strokeW, cats[i].color.Alpha(min(alpha, 0.98)))
	}
}

func drawAgentContextCategoryGlyph(pt *ui.Painter, r ui.Rect, glyph int, col ui.Color) {
	switch glyph {
	case 0: // Cached: 2x2 pixel memory chip blocks
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 1.0, W: 3.1, H: 3.1}, col, 0.65)
		pt.Fill(ui.Rect{X: r.X + 4.9, Y: r.Y + 1.0, W: 3.1, H: 3.1}, col.Alpha(0.65), 0.65)
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 4.9, W: 3.1, H: 3.1}, col.Alpha(0.65), 0.65)
		pt.Fill(ui.Rect{X: r.X + 4.9, Y: r.Y + 4.9, W: 3.1, H: 3.1}, col, 0.65)
	case 1: // Uncached: forward chevron arrow
		pt.Fill(ui.Rect{X: r.X + 1.2, Y: r.Y + 1.2, W: 2.0, H: 2.0}, col.Alpha(0.86), 0.45)
		pt.Fill(ui.Rect{X: r.X + 3.4, Y: r.Y + 2.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 5.6, Y: r.Y + 3.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 3.4, Y: r.Y + 4.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 1.2, Y: r.Y + 5.8, W: 2.0, H: 2.0}, col.Alpha(0.86), 0.45)
	case 2: // Output: ascending 3-bar pixel equalizer
		pt.Fill(ui.Rect{X: r.X + 0.9, Y: r.Y + 4.7, W: 1.9, H: 3.3}, col.Alpha(0.72), 0.5)
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 2.9, W: 1.9, H: 5.1}, col.Alpha(0.88), 0.5)
		pt.Fill(ui.Rect{X: r.X + 6.1, Y: r.Y + 1.0, W: 1.9, H: 7.0}, col, 0.5)
	default: // Reasoning: 3-point diamond sparkle constellation
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 0.9, W: 2.0, H: 2.0}, col, 0.55)
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 3.6, W: 2.0, H: 2.0}, col.Alpha(0.78), 0.55)
		pt.Fill(ui.Rect{X: r.X + 6.0, Y: r.Y + 3.6, W: 2.0, H: 2.0}, col.Alpha(0.78), 0.55)
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 6.2, W: 2.0, H: 2.0}, col, 0.55)
	}
}
