package main

import (
	"sort"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

type agentCitationSelection struct {
	citation assistantCitation
	tooLong  bool
}

// chatSelectionContext describes the current chat timeline text selection passed
// to built-in and plugin-registered selection toolbar action providers.
type chatSelectionContext struct {
	BlockID   string
	SessionID string
	Text      string
	Citation  *agentCitationSelection
	Bounds    ui.Rect
}

// chatSelectionAction describes one action button rendered inside the floating
// selection tool card (e.g., built-in Cite, plugin-registered Translate, etc.).
type chatSelectionAction struct {
	ID       string
	PluginID string
	Label    string
	Tooltip  string
	Icon     *iconRef
	Accent   bool
	Disabled bool
	Order    int
	OnInvoke func(c *ui.Context, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext)
}

// chatSelectionActionProvider returns a selection action to include in the
// floating selection tool card, or nil if the action is not applicable.
type chatSelectionActionProvider func(a *app, tx locales.Messages, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext) *chatSelectionAction

type chatSelectionActionRegistry struct {
	defaultsRegistered bool
	providers          []chatSelectionActionProvider
}

func (a *app) ensureDefaultChatSelectionActions() {
	if a == nil || a.extUI.selectionActions.defaultsRegistered {
		return
	}
	a.extUI.selectionActions.defaultsRegistered = true
	a.extUI.selectionActions.providers = append(a.extUI.selectionActions.providers,
		builtInCiteSelectionAction,
		builtInTranslateSelectionAction,
	)
}

// registerChatSelectionAction registers a plugin or feature action provider into
// the floating chat text-selection tool card.
func (a *app) registerChatSelectionAction(provider chatSelectionActionProvider) {
	if a == nil || provider == nil {
		return
	}
	a.ensureDefaultChatSelectionActions()
	a.extUI.selectionActions.providers = append(a.extUI.selectionActions.providers, provider)
}

func (a *app) collectChatSelectionActions(tx locales.Messages, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext) []chatSelectionAction {
	if a == nil {
		return nil
	}
	a.ensureDefaultChatSelectionActions()
	actions := make([]chatSelectionAction, 0, len(a.extUI.selectionActions.providers))
	for _, prov := range a.extUI.selectionActions.providers {
		if prov == nil {
			continue
		}
		if act := prov(a, tx, blk, pv, sel); act != nil && strings.TrimSpace(act.Label) != "" {
			actions = append(actions, *act)
		}
	}
	sort.SliceStable(actions, func(i, j int) bool {
		return actions[i].Order < actions[j].Order
	})
	return actions
}

func builtInCiteSelectionAction(a *app, tx locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if sel.Citation == nil {
		return nil
	}
	label := tx.AgentCiteSelection()
	if sel.Citation.tooLong {
		label = tx.AgentCitationTooLong()
	}
	return &chatSelectionAction{
		ID:       "cite",
		Label:    label,
		Tooltip:  label,
		Icon:     &quoteIcon,
		Accent:   true,
		Disabled: sel.Citation.tooLong,
		Order:    10,
		OnInvoke: func(c *ui.Context, _ *UIBlock, pv *agentPaneView, _ chatSelectionContext) {
			a.agentCiteSelection(c, pv)
		},
	}
}

func joinSelectedTextParts(parts []ui.SelectedText) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, part := range parts {
		txt := strings.TrimSpace(part.Text)
		if txt == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(txt)
	}
	return strings.TrimSpace(b.String())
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
		pv.chatSelectionText = ""
	}
}

func (a *app) attachCitationSelection(c *ui.Context, blk *UIBlock, pv *agentPaneView, sessionID string, chatCol ui.Element) {
	if pv == nil {
		return
	}
	chatCol.OnSelectionChange(func(parts []ui.SelectedText) {
		pv.hasChatSelection = len(parts) > 0
		previous := pv.citationSelection
		prevText := pv.chatSelectionText
		pv.citationSelection = a.agentCaptureCitation(c, blk, pv, sessionID, parts)
		pv.chatSelectionText = joinSelectedTextParts(parts)
		if previous != nil || pv.citationSelection != nil || prevText != pv.chatSelectionText {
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
	if pv == nil {
		return
	}
	if pv.transSelectionPopup != nil {
		a.renderSelectionTranslationPopup(c, t, p, tones, tx, blk, pv, host)
	}
	sel := citationSelectionFor(pv)
	selText := strings.TrimSpace(pv.chatSelectionText)
	if sel != nil && strings.TrimSpace(sel.citation.Text) != "" {
		selText = sel.citation.Text
	}
	if sel == nil && selText == "" {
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
	selCtx := chatSelectionContext{
		BlockID:   blk.ID,
		SessionID: blk.SessionID,
		Text:      selText,
		Citation:  sel,
		Bounds: ui.Rect{
			X: selMinX,
			Y: selTop,
			W: max(float32(1), selMaxX-selMinX),
			H: max(float32(1), selBottom-selTop),
		},
	}
	actions := a.collectChatSelectionActions(tx, blk, pv, selCtx)
	if len(actions) == 0 {
		return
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
		// floating selection pill never covers the draggable end handle, and match
		// Kong's 36pt floating pill proportions instead of a boxy right-edge card.
		vertGap = 18
		height = mobileFloatingPillH
		padX = 12
		radius = height / 2
		textSize = 13
	}
	width := float32(0)
	for i, act := range actions {
		if i > 0 {
			width += 1
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: act.Label, Size: textSize, Weight: 500})
		btnW := labelWidth + 2*padX
		if act.Icon != nil {
			btnW += uiIconSize + gap
		}
		width += btnW
	}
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
	bar := ui.Row(c.Key("selection-toolbar-"+blk.ID)).
		Height(height).Radius(radius).AlignItems(ui.Center).
		Absolute().Left(x).Top(y).ZIndex(30).Clip().
		Background(p.SurfaceRaised).
		Border(1, p.Text.Alpha(.14)).
		Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, .18))
	bar.Children(func() {
		for i, act := range actions {
			act := act
			if i > 0 {
				ui.Box(c.Key("sel-div-"+blk.ID+"-"+act.ID)).
					Width(0.5).Height(max(float32(10), height-10)).
					Background(p.Text.Alpha(.14)).Shrink(0)
			}
			key := "sel-act-" + act.ID + "-" + blk.ID
			if act.ID == "cite" {
				key = "cite-selection-" + blk.ID
			}
			tip := act.Tooltip
			if tip == "" {
				tip = act.Label
			}
			btn := ui.ButtonBase(c.Key(key)).
				Height(height).Padding(0, padX).Gap(gap).Center().Shrink(0).
				Label(act.Label).Tooltip(tip).Disabled(act.Disabled)
			btnBg := p.SurfaceRaised
			if btn.Pressed() {
				btnBg = p.Pressed.Over(btnBg)
			} else if btn.Hovered() {
				btnBg = p.Hover.Over(btnBg)
			}
			btn.Background(btnBg)
			ink := p.Text
			if act.Accent && !act.Disabled {
				ink = p.AccentOnContainer
			}
			btn.Children(func() {
				if act.Icon != nil {
					act.Icon.standardView(c, ink)
				}
				ui.Text(c, act.Label).FontSize(textSize).FontWeight(500).TextColor(ink).SingleLine()
			})
			if !act.Disabled && act.OnInvoke != nil {
				btn.OnClick(func() {
					act.OnInvoke(c, blk, pv, selCtx)
				})
			}
		}
	})
}
