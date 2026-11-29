package main

import (
	"fmt"
	citpkg "kong/internal/citation"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/locales"

	"kong/internal/pathfmt"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

type agentCitationSelection struct {
	citation citpkg.Citation
	tooLong  bool
}

// textSelectionSource describes a non-chat selection origin (e.g., file preview,
// diff view, PR surface, wire inspector) so built-in actions can format citations.

// panelSelectionState tracks the active text selection and floating translation
// popup for a right-panel or standalone split pane.
type panelSelectionState struct {
	surfaceKey  string
	elHandle    ui.Handle
	elID        any
	text        string
	rects       []ui.Rect
	editorBound bool
	source      kit.TextSelectionSource
	clearFn     func()
	transPopup  *translationui.SelectionPopup
	transReqSeq uint64
}

// chatSelectionContext describes the current text selection passed to built-in
// and plugin-registered selection toolbar action providers.
type chatSelectionContext struct {
	BlockID   string
	SessionID string
	Text      string
	Citation  *agentCitationSelection
	Source    kit.TextSelectionSource
	OwnerChat *UIBlock
	Bounds    ui.Rect
	Clear     func()
}

// chatSelectionAction describes one action button rendered inside the floating
// selection tool card (e.g., built-in Cite, plugin-registered Translate, etc.).
type chatSelectionAction struct {
	ID       string
	PluginID string
	Label    string
	Tooltip  string
	Icon     *kit.IconRef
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
	if a == nil || a.subsystems.selectionActions.defaultsRegistered {
		return
	}
	a.subsystems.selectionActions.defaultsRegistered = true
	a.subsystems.selectionActions.providers = append(a.subsystems.selectionActions.providers,
		builtInCiteSelectionAction,
		builtInTranslateSelectionAction,
		builtInSpeakSelectionAction,
	)
}

func (a *app) collectChatSelectionActions(tx locales.Messages, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext) []chatSelectionAction {
	if a == nil {
		return nil
	}
	a.ensureDefaultChatSelectionActions()
	actions := make([]chatSelectionAction, 0, len(a.subsystems.selectionActions.providers))
	for _, prov := range a.subsystems.selectionActions.providers {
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

func builtInCiteSelectionAction(a *app, tx locales.Messages, blk *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if sel.Citation != nil {
		label := tx.AgentCiteSelection()
		if sel.Citation.tooLong {
			label = tx.AgentCitationTooLong()
		}
		return &chatSelectionAction{
			ID:       "cite",
			Label:    label,
			Tooltip:  label,
			Icon:     &kit.QuoteIcon,
			Accent:   false,
			Disabled: sel.Citation.tooLong,
			Order:    10,
			OnInvoke: func(c *ui.Context, _ *UIBlock, pv *agentPaneView, _ chatSelectionContext) {
				a.agentCiteSelection(c, pv)
			},
		}
	}
	if strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	targetChat := a.resolveSelectionTargetChat(blk, sel.OwnerChat)
	if targetChat == nil {
		return nil
	}
	label := tx.AgentCiteSelection()
	return &chatSelectionAction{
		ID:      "cite",
		Label:   label,
		Tooltip: label,
		Icon:    &kit.QuoteIcon,
		Accent:  false,
		Order:   10,
		OnInvoke: func(c *ui.Context, _ *UIBlock, _ *agentPaneView, selCtx chatSelectionContext) {
			a.citePanelSelectionToChat(c, targetChat, selCtx)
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
	return pv.citations.citationSelection
}

func (a *app) clearCitationSelectionFor(pv *agentPaneView) {
	if pv != nil {
		pv.citations.citationSelection = nil
		pv.mdLayout.chatSelectionText = ""
	}
}

func (a *app) attachCitationSelection(c *ui.Context, blk *UIBlock, pv *agentPaneView, sessionID string, chatCol ui.Element) {
	if pv == nil {
		return
	}
	chatCol.OnSelectionChange(func(parts []ui.SelectedText) {
		pv.mdLayout.hasChatSelection = len(parts) > 0
		previous := pv.citations.citationSelection
		prevText := pv.mdLayout.chatSelectionText
		pv.citations.citationSelection = a.agentCaptureCitation(c, blk, pv, sessionID, parts)
		pv.mdLayout.chatSelectionText = joinSelectedTextParts(parts)
		if previous != nil || pv.citations.citationSelection != nil || prevText != pv.mdLayout.chatSelectionText {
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
	messageID := pv.citations.citationMessageIDs[root]
	if messageID == "" {
		for _, ancestor := range parts[0].Ancestors {
			if messageID = pv.citations.citationMessageIDs[ancestor]; messageID != "" {
				root = ancestor
				break
			}
		}
	}
	if messageID == "" {
		return nil
	}
	chatCol := c.Resolve(pv.mdLayout.chatColHandle)
	if !chatCol.Valid() {
		return nil
	}
	source, start, end, ok := chatCol.SubtreeSelectionRange(root)
	if !ok {
		return nil
	}
	cit, ok := citpkg.Selector(source, start, end)
	if !ok {
		return nil
	}
	cit.Version = citpkg.Version
	cit.EnvironmentID = a.blockWorkspaceServerID(blk)
	if cit.EnvironmentID == "" {
		cit.EnvironmentID = localServerID
	}
	cit.ThreadID = sessionID
	cit.MessageID = messageID
	return &agentCitationSelection{
		citation: cit,
		tooLong:  end-start > citpkg.MaxTextLength,
	}
}

func (a *app) agentCiteSelection(c *ui.Context, pv *agentPaneView) {
	sel := citationSelectionFor(pv)
	if pv == nil || sel == nil || sel.tooLong {
		return
	}
	el := c.Resolve(pv.compFocus.composerHandle)
	if !el.Valid() {
		return
	}
	start, end := el.TextSelection()
	runes := []rune(pv.draft)
	start = max(0, min(start, len(runes)))
	end = max(start, min(end, len(runes)))
	citationStart := start
	text := citpkg.Serialize(sel.citation) + " "
	if start > 0 && !unicode.IsSpace(runes[start-1]) {
		text = " " + text
		citationStart++
	}
	chatCol := c.Resolve(pv.mdLayout.chatColHandle)
	bounds, _ := chatCol.SelectionBounds()
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: start, End: end, Text: text}
	pv.openNewAgentCitationComment(sel.citation, citationStart, start, start+citpkg.RuneLen(text), bounds, string(runes[start:end]))
	a.clearCitationSelectionFor(pv)
	chatCol.ClearSelection()
	c.Invalidate()
}

func (a *app) renderCitationToolbar(c *ui.Context, host ui.Element, args citationToolbarArgs) {
	t, p, tones, tx, blk, pv := args.t, args.p, args.tones, args.tx, args.blk, args.pv
	if pv == nil {
		return
	}
	if pv.transUI.SelectionPopup != nil {
		pop := pv.transUI.SelectionPopup
		a.translation().RenderSelectionPopupWith(c, host, translationui.SelectionPopupWithOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder,
			PopoverBorder: a.agentSurfaces(t, p).PopoverBorder,
			Tx:            tx, KeyID: blk.ID, Pop: pop,
			DisableMotion: a.agentMotionDisabled(c),
			Dismiss: func() {
				pop.CancelStream()
				pv.transUI.SelectionPopup = nil
				c.Invalidate()
			},
			Retry: func() {
				targetNodeID := pop.TargetNodeID
				if targetNodeID == "" {
					targetNodeID = a.selectionTranslationTargetNode(blk, pv, "")
				}
				a.translation().StartPaneSelection(targetNodeID, &pv.transUI, pop.SourceText, pop.Anchor)
			},
		})
	}
	sel := citationSelectionFor(pv)
	selText := strings.TrimSpace(pv.mdLayout.chatSelectionText)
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
	chatCol := c.Resolve(pv.mdLayout.chatColHandle)
	rects := chatCol.SelectionRects()
	if len(rects) == 0 {
		return
	}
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
		Source:    kit.TextSelectionSource{Kind: "chat"},
		Bounds: ui.Rect{
			X: selMinX,
			Y: selTop,
			W: max(float32(1), selMaxX-selMinX),
			H: max(float32(1), selBottom-selTop),
		},
	}
	a.renderSelectionToolbarBar(c, host, selectionToolbarBarArgs{p: p, tx: tx, blk: blk, pv: pv, rects: rects, selCtx: selCtx})
}

func (a *app) selectionHostBlockID(blockID string) string {
	if a == nil || blockID == "" {
		return blockID
	}
	if rpID := a.wsCtrl().RightPanelOwningSubBlock(blockID); rpID != "" {
		return rpID
	}
	return blockID
}

func (a *app) ensurePanelSelection(blockID string) *panelSelectionState {
	if a == nil || blockID == "" {
		return nil
	}
	hostID := a.selectionHostBlockID(blockID)
	if a.paneMaps.panelSelections == nil {
		a.paneMaps.panelSelections = make(map[string]*panelSelectionState)
	}
	st := a.paneMaps.panelSelections[hostID]
	if st == nil {
		st = &panelSelectionState{}
		a.paneMaps.panelSelections[hostID] = st
	}
	return st
}

func (a *app) clearPanelSelection(blockID string, dismissPopup bool) {
	if a == nil || blockID == "" || a.paneMaps.panelSelections == nil {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	st := a.paneMaps.panelSelections[hostID]
	if st == nil {
		return
	}
	st.text = ""
	st.rects = nil
	st.editorBound = false
	st.clearFn = nil
	st.elHandle = ui.Handle{}
	st.elID = nil
	if dismissPopup && st.transPopup != nil {
		st.transPopup.CancelStream()
		st.transPopup = nil
	}
}

func (a *app) destroyPanelSelection(blockID string) {
	if a == nil || blockID == "" || a.paneMaps.panelSelections == nil {
		return
	}
	if st := a.paneMaps.panelSelections[blockID]; st != nil {
		if st.transPopup != nil {
			st.transPopup.CancelStream()
			st.transPopup = nil
		}
		delete(a.paneMaps.panelSelections, blockID)
	}
}

// attachPanelSelectable wires a MyGo Selectable() container in a right-panel or
// split pane to the shared floating selection toolbar.
func (a *app) attachPanelSelectable(c *ui.Context, blockID string, source kit.TextSelectionSource, el ui.Element) {
	if a == nil || c == nil || blockID == "" || !el.Valid() {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	elID := el.ID()
	var localHandle ui.Handle
	el.Bind(&localHandle)
	el.OnSelectionChange(func(parts []ui.SelectedText) {
		st := a.ensurePanelSelection(hostID)
		if st == nil {
			return
		}
		joined := joinSelectedTextParts(parts)
		if joined == "" {
			if !st.editorBound && st.elID == elID && st.text != "" {
				st.text = ""
				st.rects = nil
				st.clearFn = nil
				c.Invalidate()
			}
			return
		}
		st.elHandle = localHandle
		st.elID = elID
		st.text = joined
		st.rects = nil
		st.editorBound = false
		st.source = source
		st.clearFn = func() {
			if target := c.Resolve(localHandle); target.Valid() {
				target.ClearSelection()
			}
			st.text = ""
			st.rects = nil
			st.clearFn = nil
		}
		c.Invalidate()
	})
}

// syncPanelEditorSelection mirrors a read-only editor.State text selection into
// the shared floating selection toolbar state for the enclosing split pane.
func (a *app) syncPanelEditorSelection(c *ui.Context, blockID string, source kit.TextSelectionSource, ed *editor.State, edEl ui.Element) {
	if a == nil || c == nil || blockID == "" || ed == nil || ed.Buffer == nil {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	sel := ed.Selection()
	if sel.Anchor == sel.Head {
		if st := a.paneMaps.panelSelections[hostID]; st != nil && st.editorBound {
			st.text = ""
			st.rects = nil
			st.editorBound = false
			st.clearFn = nil
		}
		return
	}
	text := strings.TrimSpace(ed.SelectedText())
	if text == "" {
		if st := a.paneMaps.panelSelections[hostID]; st != nil && st.editorBound {
			st.text = ""
			st.rects = nil
			st.editorBound = false
			st.clearFn = nil
		}
		return
	}
	edBounds := edEl.Bounds()
	if edBounds.W <= 0 || edBounds.H <= 0 {
		return
	}
	startOff, endOff := sel.Anchor, sel.Head
	if startOff > endOff {
		startOff, endOff = endOff, startOff
	}
	startPos := ed.Buffer.Pos(startOff)
	endPos := ed.Buffer.Pos(endOff)
	src := source
	src.StartLine = startPos.Line + 1
	src.EndLine = endPos.Line + 1
	if endOff > startOff && endPos.Col == 0 && src.EndLine > src.StartLine {
		src.EndLine--
	}

	rStart, okStart := ed.Rect(startOff)
	rEnd, okEnd := ed.Rect(endOff)
	if endOff > startOff && okEnd && endPos.Col == 0 {
		if rPrev, okPrev := ed.Rect(endOff - 1); okPrev {
			rEnd = rPrev
		}
	}
	var rects []ui.Rect
	addRect := func(r ui.Rect, ok bool) {
		if !ok || r.H <= 0 {
			return
		}
		abs := ui.Rect{
			X: edBounds.X + r.X,
			Y: edBounds.Y + r.Y,
			W: max(float32(2), r.W),
			H: r.H,
		}
		if abs.Y+abs.H < edBounds.Y || abs.Y > edBounds.Y+edBounds.H {
			return
		}
		rects = append(rects, abs)
	}
	if okStart && okEnd && rStart.Y == rEnd.Y {
		span := ui.Rect{
			X: edBounds.X + min(rStart.X, rEnd.X),
			Y: edBounds.Y + rStart.Y,
			W: max(float32(4), max(rStart.X+rStart.W, rEnd.X+rEnd.W)-min(rStart.X, rEnd.X)),
			H: max(rStart.H, rEnd.H),
		}
		if span.Y+span.H >= edBounds.Y && span.Y <= edBounds.Y+edBounds.H {
			rects = append(rects, span)
		}
	} else {
		addRect(rStart, okStart)
		addRect(rEnd, okEnd)
	}

	st := a.ensurePanelSelection(hostID)
	if st == nil {
		return
	}
	st.text = text
	st.rects = rects
	st.editorBound = true
	st.source = src
	st.clearFn = func() {
		head := ed.Selection().Head
		ed.Select(head, head)
		st.text = ""
		st.rects = nil
		st.editorBound = false
		st.clearFn = nil
	}
}

func (a *app) resolveSelectionTargetChat(blk *UIBlock, ownerChat *UIBlock) *UIBlock {
	if ownerChat != nil && ownerChat.Kind == blockKindAgentChat {
		return ownerChat
	}
	if a == nil || a.layout == nil {
		return nil
	}
	if blk != nil && blk.OwnerChatBlockID != "" {
		if b := a.layout.Blocks[blk.OwnerChatBlockID]; b != nil && b.Kind == blockKindAgentChat {
			return b
		}
	}
	if blk != nil && blk.OwnerSessionID != "" {
		for _, b := range a.layout.Blocks {
			if b != nil && b.Kind == blockKindAgentChat && b.SessionID == blk.OwnerSessionID {
				return b
			}
		}
	}
	if win := a.layout.ActiveWindow(); win != nil {
		if b := a.layout.Blocks[win.FocusedBlockID]; b != nil && b.Kind == blockKindAgentChat {
			return b
		}
	}
	for _, b := range a.layout.Blocks {
		if b != nil && b.Kind == blockKindAgentChat {
			return b
		}
	}
	return nil
}

func formatPanelSelectionCitation(sel chatSelectionContext, projectRoot string) string {
	text := strings.TrimSpace(sel.Text)
	if text == "" {
		return ""
	}
	if sel.Source.FilePath != "" {
		displayPath := kit.FirstNonEmptyString(kit.RelPath(projectRoot, sel.Source.FilePath), pathfmt.ShortenHome(sel.Source.FilePath))
		header := displayPath
		if sel.Source.StartLine > 0 {
			if sel.Source.EndLine > sel.Source.StartLine {
				header = fmt.Sprintf("%s:%d-%d", displayPath, sel.Source.StartLine, sel.Source.EndLine)
			} else {
				header = fmt.Sprintf("%s:%d", displayPath, sel.Source.StartLine)
			}
		}
		lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(sel.Source.FilePath)), ".")
		switch lang {
		case "markdown":
			lang = "md"
		case "htm":
			lang = "html"
		}
		if sel.Source.Kind == "diff" && lang == "" {
			lang = "diff"
		}
		var b strings.Builder
		b.WriteString(header)
		b.WriteString("\n```")
		if lang != "" {
			b.WriteString(lang)
		}
		b.WriteByte('\n')
		b.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("```\n")
		return b.String()
	}
	lines := strings.Split(text, "\n")
	var b strings.Builder
	for _, ln := range lines {
		b.WriteString("> ")
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	return b.String()
}

func (a *app) citePanelSelectionToChat(c *ui.Context, targetChat *UIBlock, sel chatSelectionContext) {
	if a == nil || targetChat == nil {
		return
	}
	pv := a.agent.ensurePaneView(targetChat.ID)
	if pv == nil {
		return
	}
	_, root, _, _ := a.wsCtrl().AgentBlockEffectiveServerAndRoot(targetChat)
	formatted := formatPanelSelectionCitation(sel, root)
	if formatted == "" {
		return
	}
	el := c.Resolve(pv.compFocus.composerHandle)
	runes := []rune(pv.draft)
	start, end := len(runes), len(runes)
	if el.Valid() {
		start, end = el.TextSelection()
		start = max(0, min(start, len(runes)))
		end = max(start, min(end, len(runes)))
	}
	insert := formatted
	if start > 0 && runes[start-1] != '\n' {
		insert = "\n" + insert
	}
	if el.Valid() {
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: start, End: end, Text: insert}
		el.Focus()
	} else {
		pv.draft = string(runes[:start]) + insert + string(runes[end:])
	}
	if sel.Clear != nil {
		sel.Clear()
	}
	if a.layout != nil {
		if win := a.layout.ActiveWindow(); win != nil {
			win.FocusedBlockID = targetChat.ID
		}
	}
	c.Invalidate()
}

func (a *app) renderPanelSelectionOverlay(c *ui.Context, host ui.Element, args panelSelectionOverlayArgs) {
	t, p, tones, tx, blk, ownerChat, surfaceKey :=
		args.t, args.p, args.tones, args.tx, args.blk, args.ownerChat, args.surfaceKey
	if a == nil || blk == nil || !host.Valid() {
		return
	}
	hostID := a.selectionHostBlockID(blk.ID)
	st := a.paneMaps.panelSelections[hostID]
	if st == nil {
		return
	}
	if surfaceKey != "" && st.surfaceKey != "" && st.surfaceKey != surfaceKey {
		a.clearPanelSelection(hostID, true)
		st.surfaceKey = surfaceKey
		return
	}
	if surfaceKey != "" {
		st.surfaceKey = surfaceKey
	}
	if st.transPopup != nil {
		pop := st.transPopup
		a.translation().RenderSelectionPopupWith(c, host, translationui.SelectionPopupWithOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder,
			PopoverBorder: a.agentSurfaces(t, p).PopoverBorder,
			Tx:            tx, KeyID: "panel-" + hostID, Pop: pop,
			DisableMotion: a.agentMotionDisabled(c),
			Dismiss:       func() { pop.CancelStream(); st.transPopup = nil; c.Invalidate() },
			Retry: func() {
				targetNodeID := pop.TargetNodeID
				if targetNodeID == "" {
					targetNodeID = a.selectionTranslationTargetNode(blk, nil, "")
				}
				st.transReqSeq++
				a.translation().RunSelection(
					targetNodeID, pop.SourceText, pop.Anchor, st.transReqSeq,
					func(p2 *translationui.SelectionPopup) { st.transPopup = p2 },
					func() *translationui.SelectionPopup { return st.transPopup },
				)
			},
		})
	}
	selText := strings.TrimSpace(st.text)
	if selText == "" {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	var rects []ui.Rect
	if st.editorBound {
		rects = st.rects
	} else if el := c.Resolve(st.elHandle); el.Valid() {
		rects = el.SelectionRects()
		if len(rects) == 0 {
			st.text = ""
			st.clearFn = nil
			return
		}
	}
	if len(rects) == 0 {
		return
	}
	visible := make([]ui.Rect, 0, len(rects))
	for _, r := range rects {
		if r.Y+r.H < hostBounds.Y || r.Y > hostBounds.Y+hostBounds.H {
			continue
		}
		visible = append(visible, r)
	}
	if len(visible) == 0 {
		return
	}
	selMinX, selMaxX := visible[0].X, visible[0].X+visible[0].W
	selTop, selBottom := visible[0].Y, visible[0].Y+visible[0].H
	for _, r := range visible[1:] {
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
		BlockID:   hostID,
		SessionID: blk.SessionID,
		Text:      selText,
		Source:    st.source,
		OwnerChat: ownerChat,
		Bounds: ui.Rect{
			X: selMinX,
			Y: selTop,
			W: max(float32(1), selMaxX-selMinX),
			H: max(float32(1), selBottom-selTop),
		},
		Clear: func() {
			if st.clearFn != nil {
				st.clearFn()
			} else {
				a.clearPanelSelection(hostID, false)
			}
		},
	}
	a.renderSelectionToolbarBar(c, host, selectionToolbarBarArgs{p: p, tx: tx, blk: blk, rects: visible, selCtx: selCtx})
}

type selectionToolbarBarArgs struct {
	p      kit.Palette
	tx     locales.Messages
	blk    *UIBlock
	pv     *agentPaneView
	rects  []ui.Rect
	selCtx chatSelectionContext
}

func (a *app) renderSelectionToolbarBar(c *ui.Context, host ui.Element, args selectionToolbarBarArgs) {
	p, tx, blk, pv, rects, selCtx := args.p, args.tx, args.blk, args.pv, args.rects, args.selCtx
	if len(rects) == 0 {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	actions := a.collectChatSelectionActions(tx, blk, pv, selCtx)
	if len(actions) == 0 {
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
	const inset, gap, fontSize = 8, 5, 11.5
	touchUI := a.wsCtrl().UseTouchUI(c) || !a.wsCtrl().IsDesktopPlatform()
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
			btnW += kit.UIIconSize + gap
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
		if !a.viewport.DockedComposer && pv != nil && pv.composerH > 0 {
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
	barKeyID := selCtx.BlockID
	if barKeyID == "" && blk != nil {
		barKeyID = blk.ID
	}
	bar := ui.Row(c.Key("selection-toolbar-"+barKeyID)).
		Height(height).Radius(radius).AlignItems(ui.Center).
		Absolute().Left(x).Top(y).ZIndex(30).Clip().
		Background(p.SurfaceRaised).
		Border(1, p.Text.Alpha(.14)).
		Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, .18))
	bar.Children(func() {
		for i, act := range actions {
			act := act
			if i > 0 {
				ui.Box(c.Key("sel-div-" + barKeyID + "-" + act.ID)).
					Width(0.5).Height(max(float32(10), height-10)).
					Background(p.Text.Alpha(.14)).Shrink(0)
			}
			key := "sel-act-" + act.ID + "-" + barKeyID
			if act.ID == "cite" {
				key = "cite-selection-" + barKeyID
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
					act.Icon.StandardView(c, ink)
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
