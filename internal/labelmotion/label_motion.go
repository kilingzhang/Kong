package labelmotion

import (
	"math"
	"runtime"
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
	MorphDur        = 260 * time.Millisecond
	DigitStagger    = 30 * time.Millisecond
	ShimmerPeriod   = 2000 * time.Millisecond
	shimmerGlowBlur = float32(7.0)
)

// codexLabelMorphElapsed is the last label transition's progress, for render
// tests that need to capture a frame mid-roll.
var LastMorphElapsed time.Duration

type agentLabelMorphState struct {
	initialized bool
	prev        string
	cur         string
	at          time.Time
}

type Style struct {
	DisableMotion bool
	Shimmer       bool
	Lightweight   bool
	Weight        int
	Highlight     ui.Color
	Glow          ui.Color
}

func isTouchLightweight(c *ui.Context) bool {
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		return true
	}
	return c != nil && (c.Preferences().Pointer == ui.PointerCoarse || c.Preferences().NoHover)
}

type Token struct {
	text   string
	digits bool
}

// splitCodexLabelTokens cuts a changed label segment into runs of digits and
// everything else, so digits can roll while words beside them crossfade.
func SplitTokens(s string) []Token {
	if s == "" {
		return nil
	}
	var out []Token
	var b strings.Builder
	digits := false
	started := false
	flush := func() {
		if !started {
			return
		}
		out = append(out, Token{text: b.String(), digits: digits})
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

func MorphEase(p float32) float32 {
	p = clamp01(p)
	inv := 1 - p
	return 1 - inv*inv*inv
}

type agentShimmerBand struct {
	active bool
	// bandX is where the middle of the highlight is, which goes from from to to
	// in a ShimmerPeriod.
	bandX, from, to float32
	sigma           float32
	highlight       ui.Color
	glow            ui.Color
}

func newAgentShimmerBand(c *ui.Context, text string, fontSize float32, style Style) agentShimmerBand {
	if !style.Shimmer || style.DisableMotion || c.Instant() {
		return agentShimmerBand{}
	}
	total, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: style.Weight, Features: "tnum"})
	return agentShimmerBandAt(shimmerAt(c.Now()), total, style)
}

// shimmerAt is where in ShimmerPeriod the highlight is, the same in every label.
func shimmerAt(now time.Time) time.Duration {
	at := time.Duration(now.UnixNano() % int64(ShimmerPeriod))
	if at < 0 {
		at += ShimmerPeriod
	}
	return at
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
		bandX:     startX + phase*(endX-startX),
		from:      startX,
		to:        endX,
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
func (sb agentShimmerBand) lit(lift float32, base ui.Color) ui.Color {
	if lift == 0 {
		return base
	}
	return base.Mix(sb.highlight, lift*0.95)
}

// shadow is the glow as far in as gw tells.
func (sb agentShimmerBand) shadow(gw float32) ui.TextShadow {
	if gw == 0 || !sb.active || sb.glow.A == 0 {
		return ui.TextShadow{}
	}
	return ui.NewTextShadow(0, 0, shimmerGlowBlur, sb.glow.Alpha(gw))
}

func (sb agentShimmerBand) colorAt(xCenter float32, base ui.Color) ui.Color {
	return sb.lit(shimmerColorOf(sb.weightAt(xCenter)), base)
}

func (sb agentShimmerBand) shadowAt(xCenter float32) ui.TextShadow {
	return sb.shadow(shimmerGlowOf(sb.weightAt(xCenter)))
}

// renderCodexMorphLabel draws a single-line label whose changed segment
// animates: digits roll, changed words crossfade cleanly at word boundaries,
// and untouched prefix/suffix stay in place. While running, style.Shimmer
// sweeps continuously without blinking off during digit rolls.
func RenderMorphLabel(c *ui.Context, key, text string, fontSize float32, color ui.Color, style Style) ui.Element {
	row := ui.Row(c.Key(key)).AlignItems(ui.Center).MinWidth(0)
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
			renderAgentShimmerText(c, text, fontSize, color, style)
			return
		}
		txt := ui.Text(c, text).FontSize(fontSize).TextColor(color).FontFeatures("tnum").SingleLine().Ellipsis("…").
			Shrink(1).MinWidth(0)
		if style.Weight > 0 {
			txt.FontWeight(style.Weight)
		}
	}
	if style.DisableMotion || c.Instant() || st.prev == "" || st.prev == text {
		if !style.Shimmer || style.Glow.A == 0 {
			row.ClipX()
		}
		row.Children(plain)
		return row
	}
	row.ClipX()

	elapsed := now.Sub(st.at)
	if elapsed < 0 {
		elapsed = 0
	}
	LastMorphElapsed = elapsed
	prefix, suffix, oldMid, newMid, ok := agentLabelParts(st.prev, text)
	if !ok {
		row.Children(plain)
		return row
	}
	lightweight := style.Lightweight || isTouchLightweight(c)
	weight := style.Weight
	prefix, suffix, oldMid, newMid = agentSnapLabelWordBounds(prefix, suffix, oldMid, newMid)
	shimmer := agentShimmerBand{}
	if !lightweight {
		shimmer = newAgentShimmerBand(c, text, fontSize, style)
	}

	oldTokens := SplitTokens(oldMid)
	newTokens := SplitTokens(newMid)
	if len(oldTokens) != len(newTokens) || len(newTokens) == 0 {
		if elapsed < MorphDur {
			c.AnimationFrame()
			p := MorphEase(float32(elapsed) / float32(MorphDur))
			row.Children(func() {
				x := float32(0)
				if prefix != "" {
					x += renderAgentSegmentText(c, prefix, x, fontSize, weight, color, shimmer)
				}
				x += renderAgentBlurToken(c, oldMid, newMid, agentMorphTokenStyle{Progress: p, XStart: x, FontSize: fontSize, Weight: weight, Color: color, Shimmer: shimmer, Lightweight: lightweight})
				if suffix != "" {
					renderAgentSegmentText(c, suffix, x, fontSize, weight, color, shimmer)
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
	total := MorphDur + time.Duration(units-1)*DigitStagger
	if elapsed >= total {
		row.Children(plain)
		return row
	}
	c.AnimationFrame()
	row.Children(func() {
		x := float32(0)
		if prefix != "" {
			x += renderAgentSegmentText(c, prefix, x, fontSize, weight, color, shimmer)
		}
		unitIdx := 0
		for i := range oldTokens {
			oldTok, newTok := oldTokens[i], newTokens[i]
			if oldTok.text == newTok.text {
				x += renderAgentSegmentText(c, newTok.text, x, fontSize, weight, color, shimmer)
				continue
			}
			if oldTok.digits && newTok.digits && len([]rune(oldTok.text)) == len([]rune(newTok.text)) {
				or, nr := []rune(oldTok.text), []rune(newTok.text)
				for k := range or {
					if or[k] == nr[k] {
						x += renderAgentSegmentText(c, string(nr[k]), x, fontSize, weight, color, shimmer)
						continue
					}
					delay := time.Duration(unitIdx) * DigitStagger
					p := MorphEase(float32(elapsed-delay) / float32(MorphDur))
					x += renderAgentRollingDigit(c, or[k], nr[k], agentMorphTokenStyle{Progress: p, XStart: x, FontSize: fontSize, Weight: weight, Color: color, Shimmer: shimmer, Lightweight: lightweight})
					unitIdx++
				}
				continue
			}
			delay := time.Duration(unitIdx) * DigitStagger
			p := MorphEase(float32(elapsed-delay) / float32(MorphDur))
			x += renderAgentBlurToken(c, oldTok.text, newTok.text, agentMorphTokenStyle{Progress: p, XStart: x, FontSize: fontSize, Weight: weight, Color: color, Shimmer: shimmer, Lightweight: lightweight})
			unitIdx++
		}
		if suffix != "" {
			renderAgentSegmentText(c, suffix, x, fontSize, weight, color, shimmer)
		}
	})
	return row
}

func agentExactSpanAdvance(c *ui.Context, text string, fontSize float32, weight int) (width, height float32) {
	if text == "" {
		return 0, 0
	}
	guardW, guardH := c.MeasureText(0, ui.Span{Text: "||", Size: fontSize, Weight: weight, Features: "tnum"})
	wrappedW, wrappedH := c.MeasureText(0, ui.Span{Text: "|" + text + "|", Size: fontSize, Weight: weight, Features: "tnum"})
	w := wrappedW - guardW
	if w < 0 {
		w = 0
	}
	return w, max(guardH, wrappedH)
}

func renderAgentSegmentText(c *ui.Context, text string, xStart, fontSize float32, weight int, color ui.Color, shimmer agentShimmerBand) float32 {
	fullW, _ := agentExactSpanAdvance(c, text, fontSize, weight)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		ui.Box(c).Width(fullW).Shrink(0)
		return fullW
	}
	leadTrim := strings.TrimLeft(text, " ")
	leadW := float32(0)
	if len(leadTrim) < len(text) {
		leadW, _ = agentExactSpanAdvance(c, text[:len(text)-len(leadTrim)], fontSize, weight)
	}
	if !shimmer.active {
		ui.Box(c).Width(fullW).Padding(0, 0, 0, leadW).Shrink(0).Children(func() {
			txt := ui.Text(c, trimmed).FontSize(fontSize).TextColor(color).FontFeatures("tnum").SingleLine().Shrink(0)
			if weight > 0 {
				txt.FontWeight(weight)
			}
		})
		return fullW
	}
	runes := []rune(trimmed)
	spans := make([]ui.Span, 0, len(runes))
	x := xStart + leadW
	for _, r := range runes {
		s := string(r)
		w, _ := agentExactSpanAdvance(c, s, fontSize, weight)
		xc := x + w/2
		col := shimmer.colorAt(xc, color)
		sh := shimmer.shadowAt(xc)
		spans = append(spans, ui.Span{Text: s, Size: fontSize, Weight: weight, Color: col, Shadow: sh, Features: "tnum"})
		x += w
	}
	ui.Box(c).Width(fullW).Padding(0, 0, 0, leadW).Shrink(0).Children(func() {
		ui.RichText(c, spans...).SingleLine().Shrink(0)
	})
	return fullW
}

type agentMorphTokenStyle struct {
	Progress    float32
	XStart      float32
	FontSize    float32
	Weight      int
	Color       ui.Color
	Shimmer     agentShimmerBand
	Lightweight bool
}

// renderCodexBlurToken crossfades one changed word or number run while smoothly
// interpolating its width so trailing text glides without jumping.
func renderAgentBlurToken(c *ui.Context, oldText, newText string, st agentMorphTokenStyle) float32 {
	p, xStart, fontSize, weight, color, shimmer := st.Progress, st.XStart, st.FontSize, st.Weight, st.Color, st.Shimmer
	if p >= 0.999 {
		return renderAgentSegmentText(c, newText, xStart, fontSize, weight, color, shimmer)
	}
	oldW, oldH := agentExactSpanAdvance(c, oldText, fontSize, weight)
	newW, newH := agentExactSpanAdvance(c, newText, fontSize, weight)
	slotH := max(oldH, newH)
	if slotH < fontSize {
		slotH = float32(math.Ceil(float64(fontSize * 1.28)))
	}
	w := oldW + (newW-oldW)*p
	if w < 1 {
		w = 1
	}
	xc := xStart + w/2
	col := shimmer.colorAt(xc, color)
	sh := shimmer.shadowAt(xc)
	// Both words keep their whole width, past the slot, where it clips them:
	// held to it they would end in an ellipsis while it moves.
	box := ui.Box(c).Width(w).Height(slotH).Shrink(0).ClipX()
	box.Children(func() {
		alphaOut := clamp01(1 - p*1.45)
		if alphaOut > 0.01 && oldText != "" {
			oldEl := ui.RichText(c, ui.Span{Text: oldText, Size: fontSize, Weight: weight, Color: col, Shadow: sh, Features: "tnum"}).
				SingleLine().Absolute().Left(0).Top(0).Width(oldW + 1).Opacity(alphaOut).IgnoreInput(true).AccessHidden(true)
			if !st.Lightweight {
				if sig := 1.15 * p; sig > 0.05 {
					oldEl.Blur(sig)
				}
			}
		}
		alphaIn := clamp01((p - 0.14) / 0.86)
		if alphaIn < 0.001 {
			alphaIn = 0.001
		}
		newEl := ui.RichText(c, ui.Span{Text: newText, Size: fontSize, Weight: weight, Color: col, Shadow: sh, Features: "tnum"}).
			SingleLine().Absolute().Left(0).Top(0).Width(newW + 1).Opacity(alphaIn)
		if !st.Lightweight {
			if sig := 1.15 * (1 - p); sig > 0.05 {
				newEl.Blur(sig)
			}
		}
	})
	return w
}

func ShimmerHighlight(dark bool, color ui.Color) ui.Color {
	if dark {
		return color.Mix(ui.RGBA(255, 255, 255, 1), 0.78)
	}
	return color.Mix(ui.RGBA(0, 0, 0, 1), 0.45)
}

// AccentShimmerHighlight returns the luminous peak color of the running label
// sweep, harmonizing with the active theme's primary accent.
func AccentShimmerHighlight(dark bool, base, textCol, accent ui.Color) ui.Color {
	if dark {
		if accent.A == 0 {
			return ShimmerHighlight(true, base)
		}
		return ui.RGBA(255, 255, 255, 1).Mix(accent, 0.20)
	}
	if textCol.A == 0 {
		textCol = ui.RGBA(20, 22, 32, 1)
	}
	if accent.A == 0 {
		return ShimmerHighlight(false, base)
	}
	return textCol.Mix(accent, 0.44).Alpha(0.98)
}

// AccentShimmerGlow returns the soft optical bloom tint cast behind the lit
// characters of an in-progress label.
func AccentShimmerGlow(dark bool, accent ui.Color) ui.Color {
	if accent.A == 0 {
		return ui.Color{}
	}
	if dark {
		return accent.Alpha(0.84)
	}
	return accent.Alpha(0.30)
}

func renderAgentRollingDigit(c *ui.Context, oldDigit, newDigit rune, st agentMorphTokenStyle) float32 {
	p, xStart, fontSize, weight, color, shimmer := st.Progress, st.XStart, st.FontSize, st.Weight, st.Color, st.Shimmer
	oldS, newS := string(oldDigit), string(newDigit)
	wOld, hOld := c.MeasureText(0, ui.Span{Text: oldS, Size: fontSize, Weight: weight, Features: "tnum"})
	wNew, hNew := c.MeasureText(0, ui.Span{Text: newS, Size: fontSize, Weight: weight, Features: "tnum"})
	slotW := max(wOld, wNew)
	if slotW < fontSize*0.45 {
		slotW = fontSize * 0.58
	}
	slotH := max(hOld, hNew)
	if slotH < fontSize {
		slotH = float32(math.Ceil(float64(fontSize * 1.28)))
	}
	xc := xStart + slotW/2
	col := shimmer.colorAt(xc, color)
	sh := shimmer.shadowAt(xc)
	// Clip without MaskLinearGradient to keep rolling digits off the CPU
	// software ClipMask rasterizer during long streaming turns.
	box := ui.Box(c).Width(slotW).Height(slotH).Clip().Shrink(0)
	box.Children(func() {
		travel := slotH * 0.72
		oldY := -travel * p
		newY := travel * (1 - p)
		if newDigit < oldDigit {
			oldY = travel * p
			newY = -travel * (1 - p)
		}
		if alpha := 1 - p; alpha > 0.01 {
			oldEl := ui.RichText(c, ui.Span{Text: oldS, Size: fontSize, Weight: weight, Color: col, Shadow: sh, Features: "tnum"}).
				SingleLine().Absolute().Left(0).Top(0).
				Translate(0, oldY).Opacity(alpha).IgnoreInput(true).AccessHidden(true)
			if !st.Lightweight {
				if sig := 0.8 * p; sig > 0.05 {
					oldEl.Blur(sig)
				}
			}
		}
		newEl := ui.RichText(c, ui.Span{Text: newS, Size: fontSize, Weight: weight, Color: col, Shadow: sh, Features: "tnum"}).
			SingleLine().Absolute().Left(0).Top(0).
			Translate(0, newY).Opacity(p).IgnoreInput(true).AccessHidden(true)
		if !st.Lightweight {
			if sig := 0.8 * (1 - p); sig > 0.05 {
				newEl.Blur(sig)
			}
		}
	})
	return slotW
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
