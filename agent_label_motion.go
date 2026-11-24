package main

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// Timeline status labels change while a turn runs: "Thinking for 4s" ticks
// every second, tool summaries grow a step at a time. The source app treats
// those as a text slot rather than a hard swap: shared text stays still,
// changed digits roll like an odometer, changed words crossfade through a
// short blur, and running labels sweep a highlight.
const (
	agentLabelMorphDur     = 260 * time.Millisecond
	agentLabelDigitStagger = 30 * time.Millisecond
	agentShimmerPeriod     = 2200 * time.Millisecond
)

// codexLabelMorphElapsed is the last label transition's progress, for render
// tests that need to capture a frame mid-roll.
var agentLabelMorphElapsed time.Duration

type agentLabelMorphState struct {
	initialized bool
	prev        string
	cur         string
	at          time.Time
}

type agentLabelStyle struct {
	DisableMotion bool
	Shimmer       bool
	Highlight     ui.Color
}

type agentLabelToken struct {
	text   string
	digits bool
}

// splitCodexLabelTokens cuts a changed label segment into runs of digits and
// everything else, so digits can roll while words beside them crossfade.
func splitAgentLabelTokens(s string) []agentLabelToken {
	if s == "" {
		return nil
	}
	var out []agentLabelToken
	var b strings.Builder
	digits := false
	started := false
	flush := func() {
		if !started {
			return
		}
		out = append(out, agentLabelToken{text: b.String(), digits: digits})
		b.Reset()
		started = false
	}
	for _, r := range s {
		d := r >= '0' && r <= '9'
		if started && d != digits {
			flush()
		}
		started = true
		digits = d
		b.WriteRune(r)
	}
	flush()
	return out
}

// codexLabelParts separates the shared prefix and suffix of two labels from
// the run that changed. Only that run is animated, as the source app does.
func agentLabelParts(prev, cur string) (prefix, suffix, oldMid, newMid string, ok bool) {
	if prev == "" || prev == cur {
		return
	}
	p, c := []rune(prev), []rune(cur)
	if len(p) > 96 || len(c) > 96 {
		return
	}
	i := 0
	for i < len(p) && i < len(c) && p[i] == c[i] {
		i++
	}
	j := 0
	for j < len(p)-i && j < len(c)-i && p[len(p)-1-j] == c[len(c)-1-j] {
		j++
	}
	oldMid = string(p[i : len(p)-j])
	newMid = string(c[i : len(c)-j])
	if oldMid == "" && newMid == "" {
		return
	}
	return string(p[:i]), string(p[len(p)-j:]), oldMid, newMid, true
}

func isAlphabeticWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '-' || r == '/' || (r >= 0x00C0 && r < 0x2E80)
}

// codexSnapLabelWordBounds expands oldMid/newMid outward to alphabetic word
// boundaries so morphs never split an English word or path mid-token (e.g.
// "Th" + "inking"/"ought") while still keeping digit runs ("3" + "s") intact.
func agentSnapLabelWordBounds(prefix, suffix, oldMid, newMid string) (string, string, string, string) {
	pr := []rune(prefix)
	sr := []rune(suffix)
	or := []rune(oldMid)
	nr := []rune(newMid)

	firstMidAlpha := func() bool {
		return (len(or) > 0 && isAlphabeticWordRune(or[0])) || (len(nr) > 0 && isAlphabeticWordRune(nr[0]))
	}
	for len(pr) > 0 && isAlphabeticWordRune(pr[len(pr)-1]) && firstMidAlpha() {
		r := pr[len(pr)-1]
		pr = pr[:len(pr)-1]
		or = append([]rune{r}, or...)
		nr = append([]rune{r}, nr...)
	}

	lastMidAlpha := func() bool {
		return (len(or) > 0 && isAlphabeticWordRune(or[len(or)-1])) || (len(nr) > 0 && isAlphabeticWordRune(nr[len(nr)-1]))
	}
	for len(sr) > 0 && isAlphabeticWordRune(sr[0]) && lastMidAlpha() {
		r := sr[0]
		sr = sr[1:]
		or = append(or, r)
		nr = append(nr, r)
	}
	return string(pr), string(sr), string(or), string(nr)
}

func agentMorphEase(p float32) float32 {
	p = clamp01(p)
	inv := 1 - p
	return 1 - inv*inv*inv
}

type agentShimmerBand struct {
	active    bool
	band      float32
	spanWidth float32
	highlight ui.Color
}

func newAgentShimmerBand(c *ui.Context, text string, fontSize float32, style agentLabelStyle) agentShimmerBand {
	if !style.Shimmer || style.DisableMotion || c.Instant() {
		return agentShimmerBand{}
	}
	total, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Features: "tnum"})
	if total < 1 {
		return agentShimmerBand{}
	}
	phase := float32(c.Now().UnixNano()%int64(agentShimmerPeriod)) / float32(agentShimmerPeriod)
	return agentShimmerBand{
		active:    true,
		band:      -0.35 + phase*1.7,
		spanWidth: max(total, 72),
		highlight: style.Highlight,
	}
}

func (sb agentShimmerBand) colorAt(xCenter float32, base ui.Color) ui.Color {
	if !sb.active || sb.spanWidth < 1 {
		return base
	}
	center := xCenter / sb.spanWidth
	d := (center - sb.band) / 0.18
	weight := float32(math.Exp(-float64(d * d)))
	return base.Mix(sb.highlight, weight*0.85)
}

// renderCodexMorphLabel draws a single-line label whose changed segment
// animates: digits roll, changed words crossfade cleanly at word boundaries,
// and untouched prefix/suffix stay in place. While running, style.Shimmer
// sweeps continuously without blinking off during digit rolls.
func renderAgentMorphLabel(c *ui.Context, key, text string, fontSize float32, color ui.Color, style agentLabelStyle) ui.Element {
	row := ui.Row(c.Key(key)).AlignItems(ui.Center).MinWidth(0).ClipX()
	st := ui.Local(row, "morph", func() agentLabelMorphState { return agentLabelMorphState{} })
	now := c.Now()
	if !st.initialized {
		st.initialized = true
		st.cur = text
	} else if st.cur != text {
		st.prev = st.cur
		st.cur = text
		st.at = now
	}

	plain := func() {
		if style.Shimmer && !style.DisableMotion && !c.Instant() {
			renderAgentShimmerText(c, text, fontSize, color, style.Highlight)
			return
		}
		ui.Text(c, text).FontSize(fontSize).TextColor(color).FontFeatures("tnum").SingleLine().Ellipsis("…").
			Shrink(1).MinWidth(0)
	}
	if style.DisableMotion || c.Instant() || st.prev == "" || st.prev == text {
		row.Children(plain)
		return row
	}

	elapsed := now.Sub(st.at)
	if elapsed < 0 {
		elapsed = 0
	}
	agentLabelMorphElapsed = elapsed
	prefix, suffix, oldMid, newMid, ok := agentLabelParts(st.prev, text)
	if !ok {
		row.Children(plain)
		return row
	}
	prefix, suffix, oldMid, newMid = agentSnapLabelWordBounds(prefix, suffix, oldMid, newMid)
	shimmer := newAgentShimmerBand(c, text, fontSize, style)

	oldTokens := splitAgentLabelTokens(oldMid)
	newTokens := splitAgentLabelTokens(newMid)
	if len(oldTokens) != len(newTokens) || len(newTokens) == 0 {
		if elapsed < agentLabelMorphDur {
			c.AnimationFrame()
			p := agentMorphEase(float32(elapsed) / float32(agentLabelMorphDur))
			row.Children(func() {
				x := float32(0)
				if prefix != "" {
					x += renderAgentSegmentText(c, prefix, x, fontSize, color, shimmer)
				}
				x += renderAgentBlurToken(c, oldMid, newMid, p, x, fontSize, color, shimmer)
				if suffix != "" {
					renderAgentSegmentText(c, suffix, x, fontSize, color, shimmer)
				}
			})
			return row
		}
		row.Children(plain)
		return row
	}

	units := 0
	for i := range oldTokens {
		oldTok, newTok := oldTokens[i], newTokens[i]
		if oldTok.text == newTok.text {
			continue
		}
		if oldTok.digits && newTok.digits && len([]rune(oldTok.text)) == len([]rune(newTok.text)) {
			or, nr := []rune(oldTok.text), []rune(newTok.text)
			for k := range or {
				if or[k] != nr[k] {
					units++
				}
			}
			continue
		}
		units++
	}
	if units == 0 {
		row.Children(plain)
		return row
	}
	total := agentLabelMorphDur + time.Duration(units-1)*agentLabelDigitStagger
	if elapsed >= total {
		row.Children(plain)
		return row
	}
	c.AnimationFrame()
	row.Children(func() {
		x := float32(0)
		if prefix != "" {
			x += renderAgentSegmentText(c, prefix, x, fontSize, color, shimmer)
		}
		unitIdx := 0
		for i := range oldTokens {
			oldTok, newTok := oldTokens[i], newTokens[i]
			if oldTok.text == newTok.text {
				x += renderAgentSegmentText(c, newTok.text, x, fontSize, color, shimmer)
				continue
			}
			if oldTok.digits && newTok.digits && len([]rune(oldTok.text)) == len([]rune(newTok.text)) {
				or, nr := []rune(oldTok.text), []rune(newTok.text)
				for k := range or {
					if or[k] == nr[k] {
						x += renderAgentSegmentText(c, string(nr[k]), x, fontSize, color, shimmer)
						continue
					}
					delay := time.Duration(unitIdx) * agentLabelDigitStagger
					p := agentMorphEase(float32(elapsed-delay) / float32(agentLabelMorphDur))
					x += renderAgentRollingDigit(c, or[k], nr[k], p, x, fontSize, color, shimmer)
					unitIdx++
				}
				continue
			}
			delay := time.Duration(unitIdx) * agentLabelDigitStagger
			p := agentMorphEase(float32(elapsed-delay) / float32(agentLabelMorphDur))
			x += renderAgentBlurToken(c, oldTok.text, newTok.text, p, x, fontSize, color, shimmer)
			unitIdx++
		}
		if suffix != "" {
			renderAgentSegmentText(c, suffix, x, fontSize, color, shimmer)
		}
	})
	return row
}

func agentExactSpanAdvance(c *ui.Context, text string, fontSize float32) (width, height float32) {
	if text == "" {
		return 0, 0
	}
	guardW, guardH := c.MeasureText(0, ui.Span{Text: "||", Size: fontSize, Features: "tnum"})
	wrappedW, wrappedH := c.MeasureText(0, ui.Span{Text: "|" + text + "|", Size: fontSize, Features: "tnum"})
	w := wrappedW - guardW
	if w < 0 {
		w = 0
	}
	return w, max(guardH, wrappedH)
}

func renderAgentSegmentText(c *ui.Context, text string, xStart, fontSize float32, color ui.Color, shimmer agentShimmerBand) float32 {
	fullW, _ := agentExactSpanAdvance(c, text, fontSize)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		ui.Box(c).Width(fullW).Shrink(0)
		return fullW
	}
	leadTrim := strings.TrimLeft(text, " ")
	leadW := float32(0)
	if len(leadTrim) < len(text) {
		leadW, _ = agentExactSpanAdvance(c, text[:len(text)-len(leadTrim)], fontSize)
	}
	if !shimmer.active {
		ui.Box(c).Width(fullW).Padding(0, 0, 0, leadW).Shrink(0).Children(func() {
			ui.Text(c, trimmed).FontSize(fontSize).TextColor(color).FontFeatures("tnum").SingleLine().Shrink(0)
		})
		return fullW
	}
	runes := []rune(trimmed)
	spans := make([]ui.Span, 0, len(runes))
	x := xStart + leadW
	for _, r := range runes {
		s := string(r)
		w, _ := agentExactSpanAdvance(c, s, fontSize)
		col := shimmer.colorAt(x+w/2, color)
		spans = append(spans, ui.Span{Text: s, Size: fontSize, Color: col, Features: "tnum"})
		x += w
	}
	ui.Box(c).Width(fullW).Padding(0, 0, 0, leadW).Shrink(0).Children(func() {
		ui.RichText(c, spans...).SingleLine().Shrink(0)
	})
	return fullW
}

// renderCodexBlurToken crossfades one changed word or number run while smoothly
// interpolating its width so trailing text glides without jumping.
func renderAgentBlurToken(c *ui.Context, oldText, newText string, p, xStart, fontSize float32, color ui.Color, shimmer agentShimmerBand) float32 {
	if p >= 0.999 {
		return renderAgentSegmentText(c, newText, xStart, fontSize, color, shimmer)
	}
	oldW, oldH := agentExactSpanAdvance(c, oldText, fontSize)
	newW, newH := agentExactSpanAdvance(c, newText, fontSize)
	slotH := max(oldH, newH)
	if slotH < fontSize {
		slotH = float32(math.Ceil(float64(fontSize * 1.28)))
	}
	w := oldW + (newW-oldW)*p
	if w < 1 {
		w = 1
	}
	col := shimmer.colorAt(xStart+w/2, color)
	box := ui.Box(c).Width(w).Height(slotH).Shrink(0)
	box.Children(func() {
		alphaOut := clamp01(1 - p*1.45)
		if alphaOut > 0.01 && oldText != "" {
			oldEl := ui.Text(c, oldText).FontSize(fontSize).TextColor(col).FontFeatures("tnum").
				SingleLine().Absolute().Left(0).Top(0).Opacity(alphaOut).IgnoreInput(true).AccessHidden(true)
			if sig := 1.15 * p; sig > 0.05 {
				oldEl.Blur(sig)
			}
		}
		alphaIn := clamp01((p - 0.14) / 0.86)
		if alphaIn < 0.001 {
			alphaIn = 0.001
		}
		newEl := ui.Text(c, newText).FontSize(fontSize).TextColor(col).FontFeatures("tnum").
			SingleLine().Absolute().Left(0).Top(0).Opacity(alphaIn)
		if sig := 1.15 * (1 - p); sig > 0.05 {
			newEl.Blur(sig)
		}
	})
	return w
}

// renderCodexShimmerText sweeps a subtle band across the label. Each rune is a
// span whose color follows the band, so the label stays one text layout.
func renderAgentShimmerText(c *ui.Context, text string, fontSize float32, color, highlight ui.Color) {
	band := newAgentShimmerBand(c, text, fontSize, agentLabelStyle{Shimmer: true, Highlight: highlight})
	if !band.active {
		ui.Text(c, text).FontSize(fontSize).TextColor(color).FontFeatures("tnum").SingleLine().Ellipsis("…").
			Shrink(1).MinWidth(0)
		return
	}
	runes := []rune(text)
	spans := make([]ui.Span, 0, min(len(runes), 16))
	x := float32(0)
	for _, r := range runes {
		s := string(r)
		w, _ := c.MeasureText(0, ui.Span{Text: s, Size: fontSize, Features: "tnum"})
		col := band.colorAt(x+w/2, color)
		if n := len(spans); n > 0 && spans[n-1].Color == col {
			spans[n-1].Text += s
		} else {
			spans = append(spans, ui.Span{Text: s, Size: fontSize, Color: col, Features: "tnum"})
		}
		x += w
	}
	rt := ui.RichText(c, spans...).SingleLine().Shrink(1).MinWidth(0)
	if x > 460 {
		rt.Ellipsis("…")
	}
	c.AnimationFrame()
}

func agentShimmerHighlight(dark bool, color ui.Color) ui.Color {
	if dark {
		return color.Mix(ui.RGBA(255, 255, 255, 1), 0.34)
	}
	return color.Mix(ui.RGBA(0, 0, 0, 1), 0.24)
}

func renderAgentRollingDigit(c *ui.Context, oldDigit, newDigit rune, p, xStart, fontSize float32, color ui.Color, shimmer agentShimmerBand) float32 {
	oldS, newS := string(oldDigit), string(newDigit)
	wOld, hOld := c.MeasureText(0, ui.Span{Text: oldS, Size: fontSize, Features: "tnum"})
	wNew, hNew := c.MeasureText(0, ui.Span{Text: newS, Size: fontSize, Features: "tnum"})
	slotW := max(wOld, wNew)
	if slotW < fontSize*0.45 {
		slotW = fontSize * 0.58
	}
	slotH := max(hOld, hNew)
	if slotH < fontSize {
		slotH = float32(math.Ceil(float64(fontSize * 1.28)))
	}
	col := shimmer.colorAt(xStart+slotW/2, color)
	box := ui.Box(c).Width(slotW).Height(slotH).Clip().Shrink(0)
	box.MaskLinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: ui.RGBA(0, 0, 0, 0), At: 0.0},
		{Color: ui.RGBA(0, 0, 0, 1), At: 0.14},
		{Color: ui.RGBA(0, 0, 0, 1), At: 0.86},
		{Color: ui.RGBA(0, 0, 0, 0), At: 1.0},
	}})
	box.Children(func() {
		travel := slotH * 0.72
		oldY := -travel * p
		newY := travel * (1 - p)
		if newDigit < oldDigit {
			oldY = travel * p
			newY = -travel * (1 - p)
		}
		if alpha := 1 - p; alpha > 0.01 {
			oldEl := ui.Text(c, oldS).FontSize(fontSize).TextColor(col).FontFeatures("tnum").
				SingleLine().Absolute().Left(0).Top(0).
				Translate(0, oldY).Opacity(alpha).IgnoreInput(true).AccessHidden(true)
			if sig := 0.8 * p; sig > 0.05 {
				oldEl.Blur(sig)
			}
		}
		newEl := ui.Text(c, newS).FontSize(fontSize).TextColor(col).FontFeatures("tnum").
			SingleLine().Absolute().Left(0).Top(0).
			Translate(0, newY).Opacity(p).IgnoreInput(true).AccessHidden(true)
		if sig := 0.8 * (1 - p); sig > 0.05 {
			newEl.Blur(sig)
		}
	})
	return slotW
}
