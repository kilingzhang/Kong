package main

import (
	"unicode"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

type agentCitationSelection struct {
	citation assistantCitation
	tooLong  bool
}

func citationSelectionFor(pv *agentPaneView) *agentCitationSelection {
	if pv == nil {
		return nil
	}
	return pv.citationSelection
}

func (a *app) clearCitationSelectionFor(pv *agentPaneView) {
	if pv != nil {
		pv.citationSelection = nil
	}
}

func (a *app) attachCitationSelection(c *ui.Context, blk *UIBlock, pv *agentPaneView, sessionID string, chatCol ui.Element) {
	if pv == nil {
		return
	}
	chatCol.OnSelectionChange(func(parts []ui.SelectedText) {
		pv.hasChatSelection = len(parts) > 0
		previous := pv.citationSelection
		pv.citationSelection = a.agentCaptureCitation(c, blk, pv, sessionID, parts)
		if previous != nil || pv.citationSelection != nil {
			c.Invalidate()
		}
	})
}

func (a *app) agentCaptureCitation(
	c *ui.Context,
	blk *UIBlock,
	pv *agentPaneView,
	sessionID string,
	parts []ui.SelectedText,
) *agentCitationSelection {
	if len(parts) == 0 {
		return nil
	}
	root := parts[0].ID
	messageID := pv.citationMessageIDs[root]
	if messageID == "" {
		for _, ancestor := range parts[0].Ancestors {
			if messageID = pv.citationMessageIDs[ancestor]; messageID != "" {
				root = ancestor
				break
			}
		}
	}
	if messageID == "" {
		return nil
	}
	chatCol := c.Resolve(pv.chatColHandle)
	if !chatCol.Valid() {
		return nil
	}
	source, start, end, ok := chatCol.SubtreeSelectionRange(root)
	if !ok {
		return nil
	}
	citation, ok := assistantCitationSelector(source, start, end)
	if !ok {
		return nil
	}
	citation.Version = assistantCitationVersion
	citation.EnvironmentID = a.blockWorkspaceServerID(blk)
	if citation.EnvironmentID == "" {
		citation.EnvironmentID = localServerID
	}
	citation.ThreadID = sessionID
	citation.MessageID = messageID
	return &agentCitationSelection{
		citation: citation,
		tooLong:  end-start > assistantCitationMaxTextLength,
	}
}

func (a *app) agentCiteSelection(c *ui.Context, pv *agentPaneView) {
	sel := citationSelectionFor(pv)
	if pv == nil || sel == nil || sel.tooLong {
		return
	}
	el := c.Resolve(pv.composerHandle)
	if !el.Valid() {
		return
	}
	start, end := el.TextSelection()
	runes := []rune(pv.draft)
	start = max(0, min(start, len(runes)))
	end = max(start, min(end, len(runes)))
	citationStart := start
	text := serializeAssistantCitation(sel.citation) + " "
	if start > 0 && !unicode.IsSpace(runes[start-1]) {
		text = " " + text
		citationStart++
	}
	chatCol := c.Resolve(pv.chatColHandle)
	bounds, _ := chatCol.SelectionBounds()
	pv.pendingTextReplace = &agentPendingReplace{Start: start, End: end, Text: text}
	pv.openNewAgentCitationComment(sel.citation, citationStart, start, start+assistantCitationRuneLen(text), bounds, string(runes[start:end]))
	a.clearCitationSelectionFor(pv)
	chatCol.ClearSelection()
	c.Invalidate()
}

func (a *app) renderCitationToolbar(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	blk *UIBlock,
	pv *agentPaneView,
	host ui.Element,
) {
	sel := citationSelectionFor(pv)
	if pv == nil || sel == nil {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	chatCol := c.Resolve(pv.chatColHandle)
	rects := chatCol.SelectionRects()
	if len(rects) == 0 {
		return
	}
	rect := rects[len(rects)-1]
	selMinX, selMaxX := rects[0].X, rects[0].X+rects[0].W
	selTop, selBottom := rects[0].Y, rects[0].Y+rects[0].H
	for _, r := range rects[1:] {
		if r.X < selMinX {
			selMinX = r.X
		}
		if r.X+r.W > selMaxX {
			selMaxX = r.X + r.W
		}
		if r.Y < selTop {
			selTop = r.Y
		}
		if r.Y+r.H > selBottom {
			selBottom = r.Y + r.H
		}
	}
	label := tx.AgentCiteSelection()
	if sel.tooLong {
		label = tx.AgentCitationTooLong()
	}
	const inset, gap, fontSize = 8, 5, 11.5
	touchUI := a.useTouchUI(c) || !a.isDesktopPlatform()
	vertGap := float32(gap)
	height := float32(24)
	padX := float32(inset)
	radius := float32(8)
	textSize := float32(fontSize)
	if touchUI {
		// Leave clearance below the 10pt iOS selection handle knob so the
		// floating Cite pill never covers the draggable end handle, and match
		// Kong's 36pt floating pill proportions instead of a boxy right-edge card.
		vertGap = 18
		height = mobileFloatingPillH
		padX = 12
		radius = height / 2
		textSize = 13
	}
	labelWidth, _ := c.MeasureText(0, ui.Span{Text: label, Size: textSize, Weight: 500})
	width := labelWidth + 2*padX + uiIconSize + gap
	x := max(inset, min(rect.X+rect.W-hostBounds.X, hostBounds.W-width-inset))
	y := rect.Y + rect.H + vertGap - hostBounds.Y
	if y+height+inset > hostBounds.H {
		y = rect.Y - height - vertGap - hostBounds.Y
	}
	if touchUI {
		// Anchor horizontally to the center of the selected text span rather
		// than slamming against the far-right screen edge.
		selCenterX := (selMinX+selMaxX)/2 - hostBounds.X
		x = max(inset, min(selCenterX-width/2, hostBounds.W-width-inset))
		// Place cleanly below the selection handle, keeping above composer/IME.
		bottomReserve := float32(inset)
		if !a.viewport.DockedComposer && pv.composerH > 0 {
			bottomReserve = max(float32(inset), pv.composerH+12)
		}
		y = selBottom + vertGap - hostBounds.Y
		if y+height+bottomReserve > hostBounds.H {
			// If no room below selection, prefer above the native iOS Copy/Select All
			// bar (~48pt tall) when space permits; otherwise dock above composer.
			aboveNativeBar := selTop - height - 56 - hostBounds.Y
			if aboveNativeBar >= inset {
				y = aboveNativeBar
			} else {
				y = max(inset, hostBounds.H-height-bottomReserve)
			}
		}
	}
	y = max(inset, min(y, max(inset, hostBounds.H-height-inset)))
	btn := ui.ButtonBase(c.Key("cite-selection-"+blk.ID)).
		Height(height).Padding(0, padX).Radius(radius).Gap(gap).
		Absolute().Left(x).Top(y).ZIndex(30).
		Label(label).Tooltip(label).Disabled(sel.tooLong)
	background := p.SurfaceRaised
	if btn.Pressed() {
		background = p.Pressed.Over(background)
	} else if btn.Hovered() {
		background = p.Hover.Over(background)
	}
	btn.Background(background).Border(1, p.Text.Alpha(.14)).Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, .18))
	ink := p.AccentOnContainer
	if sel.tooLong {
		ink = p.Text
	}
	btn.Children(func() {
		quoteIcon.standardView(c, ink)
		ui.Text(c, label).FontSize(textSize).FontWeight(500).TextColor(ink).SingleLine()
	})
	if !sel.tooLong {
		btn.OnClick(func() {
			a.agentCiteSelection(c, pv)
		})
	}
}
