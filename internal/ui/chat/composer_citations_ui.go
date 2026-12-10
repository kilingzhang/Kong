package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"math"
	"slices"
	"strconv"
	"unicode"
)

type agentComposerCitation struct {
	Start, End  int
	Label       string
	Text        string
	chromeWidth float32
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

func (a *Controller) renderAgentComposerCitations(
	c *ui.Context, body, in ui.Element, args AgentComposerDeckArgs,
) []agentComposerCitation {
	t, p, tx, blk, pv := args.T, args.P, args.Tx, args.Blk, args.Pv
	matches := CollectAgentPromptReferences(pv.Draft)
	if len(matches) == 0 {
		pv.Citations.ComposerCitationRects = pv.Citations.ComposerCitationRects[:0]
		return nil
	}

	const gap float32 = 3
	fontSize := a.Host.ContentFontSize()
	iconSize := min(float32(14), fontSize)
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
		chromeWidth := iconSize + gap
		if match.Session != nil {
			text = "· " + match.Session.displayTitle(tx)
		} else if !match.Citation.IsFile() {
			chromeWidth = 2*iconSize + 3*gap
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: 500})
		width := min(maxWidth, chromeWidth+float32(math.Ceil(float64(labelWidth))))
		chip := agentComposerCitation{Start: start, End: end, Label: label, Text: text, chromeWidth: chromeWidth}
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
	ink := p.AccentOnContainer
	bounds := body.LayoutBounds()
	inputBounds := in.LayoutBounds()
	for i, match := range matches {
		if i >= len(pv.Citations.ComposerCitationRects) {
			break
		}
		rect := pv.Citations.ComposerCitationRects[i]
		chip := chips[i]
		if rect.W < chip.chromeWidth || rect.H <= 0 {
			continue
		}
		label := chip.Label
		key := blk.ID + "-" + strconv.Itoa(i)
		ui.Row(c.Key("composer-inline-citation-"+key)).
			Absolute().Left(inputBounds.X-bounds.X+rect.X).Top(inputBounds.Y-bounds.Y+rect.Y).Size(rect.W, rect.H).
			AlignItems(ui.Center).Gap(gap).ZIndex(1).Children(func() {
			link := ui.ButtonBase(c.Key("composer-citation-open-" + key)).
				FillHeight().MinWidth(0).Grow(1).Gap(gap).AlignItems(ui.Center).Radius(3).
				Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			link.Children(func() {
				switch {
				case match.Session != nil:
					kit.EngineBrandIcon(match.Session.AgentType).DrawView(c, iconSize, ink, 0, false).Shrink(0)
				case match.Citation.IsFile():
					fileCitationIcon(match.Citation).View(c, iconSize, ink).Shrink(0)
				default:
					ui.Image(c, kit.CitationQuoteSVG).Size(iconSize, iconSize).Shrink(0).TextColor(ink)
				}
				text := ui.Text(c, chip.Text).FontSize(fontSize).FontWeight(500).TextColor(ink).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if link.Hovered() || link.FocusVisible() {
					text.Underline().UnderlineOffset(2)
				}
			})
			if match.Session != nil {
				a.configureAgentSessionReferenceLink(link, match.Session, label)
				return
			}
			if match.Citation.IsFile() {
				if m, isMedia := AgentCitationToMedia(match.Citation); isMedia {
					tip := fileCitationTooltip(match.Citation)
					if agentMediaHasRichPreview(m) {
						tip = tx.AgentPreviewFileTooltip(label)
					}
					link.Tooltip(tip).OnClick(func() {
						a.Host.PreviewComposerMedia(blk.ID, args.ProjectRoot, -1, m, label)
					})
					return
				}
				link.Tooltip(fileCitationTooltip(match.Citation)).OnClick(func() { a.openFileCitation(blk.ID, match.Citation) })
				return
			}
			link.Tooltip(label).OnClick(func() { a.agentRevealCitation(c, blk, pv, match.Citation, nil) })

			editLabel := tx.AgentCitationAddComment()
			if citation.Comment(match.Citation) != "" {
				editLabel = tx.AgentCitationEditComment()
			}
			edit := ui.ButtonBase(c.Key("composer-citation-comment-" + key)).
				Width(iconSize + gap).FillHeight().Shrink(0).Center().Radius(3).
				Cursor(ui.CursorPointer).Label(editLabel).Tooltip(editLabel)
			if edit.Hovered() || edit.FocusVisible() {
				edit.Background(p.Accent.Alpha(0.12))
			}
			edit.Children(func() {
				ui.Image(c, kit.CitationEditSVG).Size(iconSize-1, iconSize-1).TextColor(ink)
			})
			anchor := rect
			anchor.X, anchor.Y = in.LocalToWindow(rect.X, rect.Y)
			edit.OnClick(func() {
				pv.openAgentCitationComment(match.Citation, chip.Start, anchor)
				c.Invalidate()
			})
		})
	}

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
