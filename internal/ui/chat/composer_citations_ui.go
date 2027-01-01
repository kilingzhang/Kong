package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"math"
	"slices"
	"strings"
	"unicode"
)

type agentComposerCitation struct {
	Start, End  int
	Label       string
	Text        string
	chromeWidth float32
	width       float32
}

// Snap an interior endpoint outward so mouse selections and word navigation
// never leave an editable caret within the serialized citation.
func (chip agentComposerCitation) selection(anchor, caret int) (int, int) {
	if anchor == caret && chip.Start < caret && caret < chip.End {
		return chip.End, chip.End
	}
	from, to := min(anchor, caret), max(anchor, caret)
	if chip.Start < from && from < chip.End {
		from = chip.Start
	}
	if chip.Start < to && to < chip.End {
		to = chip.End
	}
	if anchor > caret {
		return to, from
	}
	return from, to
}

func handleComposerCitationKey(k ui.TextKey, draft string, chips []agentComposerCitation) bool {
	text := k.Text()
	if text != draft {
		chips = make([]agentComposerCitation, 0, len(chips))
		for _, match := range CollectAgentPromptReferences(text) {
			start, end := AssistantCitationByteRangeToRune(text, match.Start, match.End)
			chips = append(chips, agentComposerCitation{Start: start, End: end})
		}
	}
	anchor, caret := k.Selection()
	for _, chip := range chips {
		from, to := chip.selection(anchor, caret)
		if from != anchor || to != caret {
			k.SetSelection(from, to)
			anchor, caret = from, to
		}
	}

	mods := k.Mods &^ ui.Shift
	if mods == 0 || mods == ui.Alt || mods == ui.Ctrl {
		extend := k.Mods&ui.Shift != 0
		word := mods != 0
		var runes []rune
		if word {
			runes = []rune(text)
		}
		for _, chip := range chips {
			after := caret == chip.End || word && caret > chip.End && composerCitationWordGap(runes[chip.End:caret])
			before := caret == chip.Start || word && caret < chip.Start && composerCitationWordGap(runes[caret:chip.Start])
			switch k.Key {
			case ui.KeyLeft, ui.KeyRight:
				if anchor != caret && !extend {
					break
				}
				next := caret
				if k.Key == ui.KeyLeft && after {
					next = chip.Start
				}
				if k.Key == ui.KeyRight && before {
					next = chip.End
				}
				if next != caret {
					if !extend {
						anchor = next
					}
					k.SetSelection(anchor, next)
					return true
				}
			case ui.KeyBackspace, ui.KeyDelete:
				if anchor == caret && (k.Key == ui.KeyBackspace && after ||
					k.Key == ui.KeyDelete && before) {
					// The editor deletes this selection as its normal, undoable edit.
					k.SetSelection(min(chip.Start, caret), max(chip.End, caret))
					return false
				}
			}
		}
	}
	return false
}

func composerCitationWordGap(runes []rune) bool {
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return false
		}
	}
	return true
}

func composerImageCitationEditable(m agentproto.MediaInput) bool {
	if m.Kind != agentproto.MediaKindLocalImage && m.Kind != agentproto.MediaKindImage {
		return false
	}
	if strings.TrimSpace(m.Path) != "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:image/")
}

func composerAudioCitationPlayable(m agentproto.MediaInput) bool {
	if m.Kind != agentproto.MediaKindLocalAudio && m.Kind != agentproto.MediaKindAudio {
		return false
	}
	return strings.TrimSpace(AgentMediaItemSource(m)) != ""
}

func (a *Controller) renderAgentComposerCitations(
	c *ui.Context, body, in ui.Element, args AgentComposerDeckArgs,
) []agentComposerCitation {
	t, tx, pv := args.T, args.Tx, args.Pv
	matches := CollectAgentPromptReferences(pv.Draft)
	if len(matches) == 0 {
		pv.Citations.ComposerCitationRects = pv.Citations.ComposerCitationRects[:0]
		return nil
	}

	const gap float32 = 3
	fontSize := a.Host.ContentFontSize()
	iconSize := min(float32(14), fontSize)
	editBtnW := iconSize + gap
	if a.Host.UseTouchUI(c) {
		editBtnW = max(editBtnW, 22)
	}
	maxWidth := float32(260)
	if width := in.Bounds().W; width > 0 {
		maxWidth = min(maxWidth, width)
	}
	metrics := (ui.Font{Family: t.Font, Size: fontSize}).Metrics()
	chips := make([]agentComposerCitation, 0, len(matches))
	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	for _, match := range matches {
		start, end := AssistantCitationByteRangeToRune(pv.Draft, match.Start, match.End)
		label := a.agentPromptReferenceLabel(tx, match)
		text := label
		chromeWidth := iconSize + editBtnW + 2*gap
		if match.Session != nil {
			text = "· " + match.Session.displayTitle(tx)
			chromeWidth = iconSize + gap
		} else if match.Citation.IsFile() {
			if m, isMedia := AgentCitationToMedia(match.Citation); isMedia && (composerImageCitationEditable(m) || (a.Host.Voice() != nil && composerAudioCitationPlayable(m))) {
				chromeWidth = iconSize + 2*editBtnW + 3*gap
			}
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: kit.WeightMedium})
		width := min(maxWidth, chromeWidth+float32(math.Ceil(float64(labelWidth))))
		chip := agentComposerCitation{Start: start, End: end, Label: label, Text: text, chromeWidth: chromeWidth, width: width}
		chips = append(chips, chip)
		from, to = chip.selection(from, to)
		// The first rune reserves the inline box. The serialized tail stays
		// in the draft and contributes neither visible text nor line height.
		in.TextRanges(
			ui.TextRange{Start: start, End: start + 1, ObjectWidth: width, ObjectHeight: metrics.Ascent, ObjectDescent: metrics.Descent},
			ui.TextRange{Start: start + 1, End: end, Size: 0.0001, Hidden: true},
		)
	}
	if from != anchor || to != caret {
		in.SetTextSelection(from, to)
	}

	// ButtonBase supplies keyboard focus and accessibility for both actions.
	// It takes its position from the previous layout and stays out of text flow.
	a.renderAgentComposerCitationButtons(c, body, in, agentComposerCitationButtonsArgs{
		Args:     args,
		Matches:  matches,
		Chips:    chips,
		IconSize: iconSize,
		EditBtnW: editBtnW,
		Gap:      gap,
		FontSize: fontSize,
	})

	in.Draw(func(_ *ui.Painter, inputBox ui.Rect) {
		changed := len(pv.Citations.ComposerCitationRects) != len(chips)
		pv.Citations.ComposerCitationRects = slices.Grow(pv.Citations.ComposerCitationRects[:0], len(chips))[:len(chips)]
		for i, chip := range chips {
			var bounds ui.Rect
			for _, rect := range in.TextRangeRects(chip.Start, chip.Start+1) {
				if rect.W > 1 {
					// Inactive panes can paint into a layer with a different origin.
					rect.X -= inputBox.X
					rect.Y -= inputBox.Y
					bounds = rect
					break
				}
			}
			if pv.Citations.ComposerCitationRects[i] != bounds {
				pv.Citations.ComposerCitationRects[i] = bounds
				changed = true
			}
		}
		if changed {
			c.Invalidate()
		}
	})
	return chips
}
