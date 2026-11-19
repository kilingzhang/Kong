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
	label := tx.AgentCiteSelection()
	if sel.tooLong {
		label = tx.AgentCitationTooLong()
	}
	const inset, gap, fontSize = 8, 5, 11.5
	height := float32(24)
	labelWidth, _ := c.MeasureText(0, ui.Span{Text: label, Size: fontSize, Weight: 500})
	width := labelWidth + 2*inset + uiIconSize + gap
	x := max(inset, min(rect.X+rect.W-hostBounds.X, hostBounds.W-width-inset))
	y := rect.Y + rect.H + gap - hostBounds.Y
	if y+height+inset > hostBounds.H {
		y = rect.Y - height - gap - hostBounds.Y
	}
	if a.useTouchUI(c) || !a.isDesktopPlatform() {
		height = 44
		x = max(inset, hostBounds.W-width-inset)
		// Place above composer clearance so cite-selection never covers composer-send.
		bottomReserve := float32(inset)
		if !a.viewport.DockedComposer && pv.composerH > 0 {
			bottomReserve = max(float32(inset), pv.composerH+12)
		}
		if y+height+bottomReserve > hostBounds.H {
			y = max(inset, hostBounds.H-height-bottomReserve)
		}
	}
	y = max(inset, min(y, max(inset, hostBounds.H-height-inset)))
	btn := ui.ButtonBase(c.Key("cite-selection-"+blk.ID)).
		Height(height).Padding(0, inset).Radius(8).Gap(gap).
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
		ui.Text(c, label).FontSize(fontSize).FontWeight(500).TextColor(ink).SingleLine()
	})
	if !sel.tooLong {
		btn.OnClick(func() {
			a.agentCiteSelection(c, pv)
		})
	}
}
