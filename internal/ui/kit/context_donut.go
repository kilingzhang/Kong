package kit

import (
	"fmt"
	"math"
	"strconv"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
)

// AgentContextArcSeg holds the normalized angular span of one donut slice.
type AgentContextArcSeg struct {
	Start  float32
	End    float32
	Active bool
}

// AgentContextCategory describes one token breakdown category in the context popover.
type AgentContextCategory struct {
	ID    string
	Label string
	Val   int64
	Color style.Color
	Glyph int
}

// AgentContextHasBreakdown reports whether tu carries per-category token breakdown counts.
func AgentContextHasBreakdown(tu *agentproto.TokenUsageSnapshot) bool {
	if tu == nil {
		return false
	}
	return tu.LastInputTokens > 0 || tu.LastCachedInputTokens > 0 || tu.LastOutputTokens > 0 || tu.LastReasoningOutputTokens > 0
}

// AgentContextCategories builds the four ordered token breakdown categories for the context donut.
func AgentContextCategories(dark bool, p Palette, tx locales.Messages, tu *agentproto.TokenUsageSnapshot, used int64) [4]AgentContextCategory {
	def := Colors(dark)
	pickCol := func(c, fallback style.Color) style.Color {
		if c.A > 0 {
			return c
		}
		return fallback
	}
	var cached, uncached, output, reasoning int64
	if AgentContextHasBreakdown(tu) {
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
	return [4]AgentContextCategory{
		{ID: "cached", Label: tx.AgentContextCached(), Val: cached, Color: pickCol(p.Info, def.Info), Glyph: 0},
		{ID: "uncached", Label: tx.AgentContextUncached(), Val: uncached, Color: pickCol(p.Accent, def.Accent), Glyph: 1},
		{ID: "output", Label: tx.AgentContextOutput(), Val: output, Color: pickCol(p.Success, def.Success), Glyph: 2},
		{ID: "reasoning", Label: tx.AgentContextReasoning(), Val: reasoning, Color: pickCol(p.PixelSecondary, def.PixelSecondary), Glyph: 3},
	}
}

// ComputeAgentContextSegments lays out angular spans for each non-zero token category.
func ComputeAgentContextSegments(cats [4]AgentContextCategory, used int64, occFrac float32) [4]AgentContextArcSeg {
	var segs [4]AgentContextArcSeg
	if used <= 0 || occFrac <= 0 {
		return segs
	}
	totalSpan := occFrac * 2 * math.Pi
	if totalSpan > 2*math.Pi {
		totalSpan = 2 * math.Pi
	}
	nActive := 0
	for i := range cats {
		if cats[i].Val > 0 {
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
		if cats[i].Val > 0 {
			widths[i] = minW
			remAvail -= minW
			remTokens += cats[i].Val
		}
	}
	if remAvail > 0 && remTokens > 0 {
		for i := range cats {
			if cats[i].Val > 0 {
				widths[i] += remAvail * float32(float64(cats[i].Val)/float64(remTokens))
			}
		}
	}
	cursor := float32(0)
	for i := range cats {
		if cats[i].Val <= 0 {
			continue
		}
		segs[i] = AgentContextArcSeg{
			Start:  cursor,
			End:    cursor + widths[i],
			Active: widths[i] > 0.002,
		}
		cursor += widths[i] + gap
	}
	return segs
}

// AgentFormatWindowShare formats val/limit as a rounded whole-percentage label.
func AgentFormatWindowShare(val, limit int64) string {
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

func formatCacheHitRate(cached, input int64) (string, bool) {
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

// AgentContextCacheHitDisplay returns the formatted cache hit percentage text and currency flag.
func AgentContextCacheHitDisplay(tu *agentproto.TokenUsageSnapshot) (text string, isCurrent bool, ok bool) {
	if tu == nil {
		return "—", false, false
	}
	if tu.LastInputTokens > 0 {
		if s, has := formatCacheHitRate(tu.LastCachedInputTokens, tu.LastInputTokens); has {
			return s, true, true
		}
	}
	if tu.InputTokens > 0 {
		if s, has := formatCacheHitRate(tu.CachedInputTokens, tu.InputTokens); has {
			return s, false, true
		}
	}
	return "—", false, false
}

// FormatAgentTokensPerSec formats streaming throughput in tokens/sec.
func FormatAgentTokensPerSec(tps float64) (string, bool) {
	if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return "", false
	}
	if tps >= 100 {
		return strconv.Itoa(int(math.Round(tps))), true
	}
	return fmt.Sprintf("%.1f", tps), true
}

func buildAnnularSectorPath(cx, cy, rIn, rOut, a0, a1 float32) *ui.Path {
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

// AgentHitTestDonutSegment returns the hovered slice index under (px, py), or -1.
func AgentHitTestDonutSegment(px, py, size, rIn, rOut float32, segs [4]AgentContextArcSeg) int {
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
		if s.Active && ang >= s.Start && ang <= s.End {
			return i
		}
	}
	bestIdx := -1
	bestDist := float32(0.035)
	for i, s := range segs {
		if !s.Active {
			continue
		}
		var edgeDist float32
		if ang < s.Start {
			edgeDist = s.Start - ang
		} else if ang > s.End {
			edgeDist = ang - s.End
		}
		if edgeDist < bestDist {
			bestDist = edgeDist
			bestIdx = i
		}
	}
	return bestIdx
}

// AgentSegsFromAnim converts animated [4][2]float32 angle pairs into AgentContextArcSeg values.
func AgentSegsFromAnim(animSegs [4][2]float32) [4]AgentContextArcSeg {
	var out [4]AgentContextArcSeg
	for i, p := range animSegs {
		out[i] = AgentContextArcSeg{
			Start:  p[0],
			End:    p[1],
			Active: p[1]-p[0] > 0.004,
		}
	}
	return out
}

func segmentRadii(rIn, rOut, lift, w float32, hasHover bool) (float32, float32) {
	segIn := rIn - 0.8*lift
	segOut := rOut + 2.6*lift
	if hasHover && lift < 0.05 {
		dim := min(max((1.0-w)/0.70, 0), 1)
		segOut -= 0.55 * dim
	}
	return segIn, segOut
}

// AgentStippledDonutOpts configures DrawAgentStippledDonut rendering.
type AgentStippledDonutOpts struct {
	R             ui.Rect
	Dark          bool
	P             Palette
	Tones         AgentTones
	Cats          [4]AgentContextCategory
	AnimSegs      [4][2]float32
	Weights       [4]float32
	Lifts         [4]float32
	HoveredIdx    int
	SweepProgress float32
	FallbackFrac  float32
	FallbackCol   style.Color
}

// DrawAgentStippledDonut draws the stippled pixel-lattice context occupancy donut.
func DrawAgentStippledDonut(pt *ui.Painter, o AgentStippledDonutOpts) {
	r, dark, p, tones, cats, animSegs, weights, lifts, hoveredIdx, sweepProgress, fallbackFrac, fallbackCol :=
		o.R, o.Dark, o.P, o.Tones, o.Cats, o.AnimSegs, o.Weights, o.Lifts, o.HoveredIdx, o.SweepProgress, o.FallbackFrac, o.FallbackCol
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	const rIn = float32(37.0)
	const rOut = float32(58.5)

	wellFill := style.RGBA(0, 0, 0, 0.28)
	innerRim := style.RGBA(255, 255, 255, 0.09)
	outerRim := style.RGBA(255, 255, 255, 0.13)
	if !dark {
		wellFill = tones.Rail.Alpha(0.24)
		innerRim = p.Text.Alpha(0.11)
		outerRim = p.Text.Alpha(0.13)
	}
	pt.FillPath(buildAnnularSectorPath(cx, cy, rIn, rOut, 0, 2*math.Pi), wellFill)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rIn), 0.85, innerRim)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rOut), 0.85, outerRim)

	segs := AgentSegsFromAnim(animSegs)
	var maxActiveEnd float32
	for _, s := range segs {
		if s.Active && s.End > maxActiveEnd {
			maxActiveEnd = s.End
		}
	}
	useFallbackArc := maxActiveEnd <= 0.004 && fallbackFrac > 0.002
	var fallbackEnd float32
	if useFallbackArc {
		fallbackEnd = min(fallbackFrac, 1.0) * 2 * math.Pi
		maxActiveEnd = fallbackEnd
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		pt.FillPath(buildAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), fallbackCol.Alpha(fillAlpha))
	}

	for i, s := range segs {
		if !s.Active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := segmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		if lift > 0.02 {
			fillAlpha += 0.085 * lift
			haloPath := buildAnnularSectorPath(cx, cy, max(segIn-1.0, rIn-2.0), segOut+1.4, s.Start, s.End)
			pt.StrokePath(haloPath, 3.0, cats[i].Color.Alpha(0.18*lift))
		}
		pt.FillPath(buildAnnularSectorPath(cx, cy, segIn, segOut, s.Start, s.End), cats[i].Color.Alpha(min(fillAlpha*w, 0.30)))
	}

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
				if !s.Active || ang < s.Start+0.008 || ang > s.End-0.008 {
					continue
				}
				segIn, segOut := segmentRadii(rIn, rOut, lifts[i], weights[i], hoveredIdx >= 0)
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
				pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, cats[hitIdx].Color.Alpha(min(alpha, 1.0)), 0.45)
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
		pt.StrokePath(buildAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), 0.95, fallbackCol.Alpha(strokeAlpha))
	}

	for i, s := range segs {
		if !s.Active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := segmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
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
		pt.StrokePath(buildAnnularSectorPath(cx, cy, segIn, segOut, s.Start, s.End), strokeW, cats[i].Color.Alpha(min(alpha, 0.98)))
	}
}

// DrawAgentContextCategoryGlyph draws the pixel micro-icon for one token category row.
func DrawAgentContextCategoryGlyph(pt *ui.Painter, r ui.Rect, glyph int, col style.Color) {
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
