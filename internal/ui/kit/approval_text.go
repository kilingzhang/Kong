package kit

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

type approvalTextLimits struct {
	MaxLength     int
	MaxNamedRuns  int
	TailLength    int
	TailNamedRuns int
}

func defaultApprovalTextLimits() approvalTextLimits {
	return approvalTextLimits{
		MaxLength:     100_000,
		MaxNamedRuns:  2_000,
		TailLength:    4_000,
		TailNamedRuns: 200,
	}
}

type approvalTextSegment struct {
	Text  string
	Named bool
}

type approvalTextResult struct {
	Head         []approvalTextSegment
	OmittedRunes int
	Tail         []approvalTextSegment
	HasUndrawn   bool
}

func isDefaultIgnorableRune(r rune) bool {
	switch {
	case r == 0x034F, r == 0x061C, r == 0x3164, r == 0xFEFF, r == 0xFFA0:
		return true
	case r >= 0x115F && r <= 0x1160:
		return true
	case r >= 0x17B4 && r <= 0x17B5:
		return true
	case r >= 0x180B && r <= 0x180F:
		return true
	case r >= 0x200B && r <= 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2060 && r <= 0x206F:
		return true
	case r >= 0xFE00 && r <= 0xFE0F:
		return true
	case r >= 0xFFF0 && r <= 0xFFF8:
		return true
	case r >= 0x1BCA0 && r <= 0x1BCA3:
		return true
	case r >= 0x1D173 && r <= 0x1D17A:
		return true
	case r >= 0xE0000 && r <= 0xE0FFF:
		return true
	default:
		return false
	}
}

func isKeycapBaseRune(r rune) bool {
	return (r >= '0' && r <= '9') || r == '#' || r == '*'
}

func isEmojiLikeRune(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF:
		return true
	case r >= 0x231A && r <= 0x23FA:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x2B05 && r <= 0x2B55:
		return true
	case r == 0x20E3 || r == 0xFE0F || r == 0x200D:
		return true
	case r >= 0xE0020 && r <= 0xE007F:
		return true
	default:
		return false
	}
}

func isInsideEmojiSequence(runes []rune, idx int) bool {
	r := runes[idx]
	switch r {
	case 0x200D:
		return idx > 0 && idx+1 < len(runes) && isEmojiLikeRune(runes[idx-1]) && isEmojiLikeRune(runes[idx+1])
	case 0xFE0E, 0xFE0F:
		if idx == 0 {
			return false
		}
		prev := runes[idx-1]
		if isKeycapBaseRune(prev) {
			return r == 0xFE0F && idx+1 < len(runes) && runes[idx+1] == 0x20E3
		}
		return isEmojiLikeRune(prev) && prev != 0x200D && prev != 0xFE0E && prev != 0xFE0F
	default:
		if r >= 0xE0020 && r <= 0xE007F && idx > 0 {
			return isEmojiLikeRune(runes[idx-1])
		}
		return false
	}
}

func isUndrawnApprovalRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	if r <= 0x08 || (r >= 0x0B && r <= 0x1F) || (r >= 0x7F && r <= 0x9F) {
		return true
	}
	if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) {
		return true
	}
	return isDefaultIgnorableRune(r)
}

func namedUndrawnToken(r rune) string {
	switch r {
	case '\r':
		return `\r`
	case '\b':
		return `\b`
	case 0x1b:
		return `\e`
	default:
		return fmt.Sprintf("U+%04X", r)
	}
}

func classifyApprovalRunes(runes []rune) ([]approvalTextSegment, int, bool) {
	if len(runes) == 0 {
		return nil, 0, false
	}
	segs := make([]approvalTextSegment, 0, 8)
	var plain strings.Builder
	namedCount := 0
	hasUndrawn := false
	flushPlain := func() {
		if plain.Len() > 0 {
			segs = append(segs, approvalTextSegment{Text: plain.String()})
			plain.Reset()
		}
	}
	for i, r := range runes {
		if isUndrawnApprovalRune(r) && !isInsideEmojiSequence(runes, i) {
			flushPlain()
			hasUndrawn = true
			namedCount++
			segs = append(segs, approvalTextSegment{Text: namedUndrawnToken(r), Named: true})
			continue
		}
		plain.WriteRune(r)
	}
	flushPlain()
	return segs, namedCount, hasUndrawn
}

func approvalTextParts(text string, lim approvalTextLimits) approvalTextResult {
	if lim.MaxLength <= 0 {
		lim = defaultApprovalTextLimits()
	}
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return approvalTextResult{}
	}

	isNamedAt := func(idx int) bool {
		return isUndrawnApprovalRune(runes[idx]) && !isInsideEmojiSequence(runes, idx)
	}

	totalNamed := 0
	hasUndrawn := false
	for i := range runes {
		if isNamedAt(i) {
			totalNamed++
			hasUndrawn = true
		}
	}

	if n <= lim.MaxLength && totalNamed <= lim.MaxNamedRuns {
		head, _, _ := classifyApprovalRunes(runes)
		return approvalTextResult{Head: head, HasUndrawn: hasUndrawn}
	}

	tailMaxLen := min(max(1, lim.TailLength), max(1, lim.MaxLength-1))
	tailMaxNamed := min(max(1, lim.TailNamedRuns), max(1, lim.MaxNamedRuns-1))
	headMaxLen := max(1, lim.MaxLength-tailMaxLen)
	headMaxNamed := max(1, lim.MaxNamedRuns-tailMaxNamed)

	headEnd := 0
	headNamed := 0
	for headEnd < n && headEnd < headMaxLen {
		if isNamedAt(headEnd) {
			if headNamed+1 > headMaxNamed {
				break
			}
			headNamed++
		}
		headEnd++
	}
	if headEnd == 0 && n > 0 {
		headEnd = 1
	}

	tailStart := n
	tailLen := 0
	tailNamed := 0
	for tailStart > headEnd && tailLen < tailMaxLen {
		idx := tailStart - 1
		if isNamedAt(idx) {
			if tailNamed+1 > tailNamedRunsOrMax(tailMaxNamed) {
				break
			}
			tailNamed++
		}
		tailStart = idx
		tailLen++
	}

	head, _, _ := classifyApprovalRunes(runes[:headEnd])
	tail, _, _ := classifyApprovalRunes(runes[tailStart:])
	return approvalTextResult{
		Head:         head,
		OmittedRunes: tailStart - headEnd,
		Tail:         tail,
		HasUndrawn:   hasUndrawn,
	}
}

func tailNamedRunsOrMax(v int) int {
	return v
}

// ApprovalTextNeedsSpecialRender reports whether text contains undrawn control/BiDi runes or exceeds length limits.
func ApprovalTextNeedsSpecialRender(text string) bool {
	if text == "" {
		return false
	}
	runes := []rune(text)
	lim := defaultApprovalTextLimits()
	if len(runes) > lim.MaxLength {
		return true
	}
	for i, r := range runes {
		if isUndrawnApprovalRune(r) && !isInsideEmojiSequence(runes, i) {
			return true
		}
	}
	return false
}

// ApprovalTextRenderOpts configures RenderApprovalText output.
type ApprovalTextRenderOpts struct {
	Key       string
	Text      string
	Font      string
	FontSize  float32
	TextColor ui.Color
}

// RenderApprovalText renders command or approval text while visibly escaping control/BiDi runes.
func RenderApprovalText(
	c *ui.Context, p Palette, tones AgentTones, tx locales.Messages, opts ApprovalTextRenderOpts,
) ui.Element {
	key, text, font, fontSize, textColor := opts.Key, opts.Text, opts.Font, opts.FontSize, opts.TextColor
	res := approvalTextParts(text, defaultApprovalTextLimits())
	if !res.HasUndrawn && res.OmittedRunes == 0 {
		el := ui.Text(c.Key(key), text).FontSize(fontSize).TextColor(textColor).Grow(1).Shrink(1).MinWidth(0)
		if font != "" {
			el.Font(font)
		}
		return el
	}
	buildSpans := func(segs []approvalTextSegment) []ui.Span {
		spans := make([]ui.Span, 0, len(segs))
		for _, seg := range segs {
			if seg.Named {
				spans = append(spans, ui.Span{
					Text:            seg.Text,
					Font:            font,
					Size:            max(9.5, fontSize-0.5),
					Weight:          600,
					Color:           p.WarningOnContainer,
					Background:      p.WarningContainer,
					BorderWidth:     0.75,
					BorderColor:     p.Warning.Alpha(0.45),
					Radius:          4,
					PaddingX:        3,
					PaddingY:        0.5,
					NoLetterSpacing: true,
				})
				continue
			}
			spans = append(spans, ui.Span{
				Text:  seg.Text,
				Font:  font,
				Size:  fontSize,
				Color: textColor,
			})
		}
		return spans
	}
	if res.OmittedRunes == 0 {
		rt := ui.RichText(c.Key(key), buildSpans(res.Head)...).FontSize(fontSize).Grow(1).Shrink(1).MinWidth(0)
		if font != "" {
			rt.Font(font)
		}
		return rt
	}
	col := ui.Column(c.Key(key)).Grow(1).Shrink(1).MinWidth(0).Gap(5).Children(func() {
		headRT := ui.RichText(c.Key(key+"-head"), buildSpans(res.Head)...).FontSize(fontSize).FillWidth().MinWidth(0)
		if font != "" {
			headRT.Font(font)
		}
		ui.Row(c.Key(key+"-omit")).FillWidth().Padding(3, 8).Radius(5).Gap(6).AlignItems(ui.Center).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
			InfoIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentApprovalMiddleOmitted(res.OmittedRunes)).FontSize(FontCaption).FontWeight(WeightMedium).
				TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
		})
		if len(res.Tail) > 0 {
			tailRT := ui.RichText(c.Key(key+"-tail"), buildSpans(res.Tail)...).FontSize(fontSize).FillWidth().MinWidth(0)
			if font != "" {
				tailRT.Font(font)
			}
		}
	})
	return col
}
