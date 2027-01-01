package chat

import (
	citpkg "kong/internal/citation"
	"kong/internal/client/gateway"
	"sort"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/locales"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

type agentCitationSelection struct {
	Citation citpkg.Citation
	tooLong  bool
}

// textSelectionSource describes a non-chat selection origin (e.g., file preview,
// diff view, PR surface, wire inspector) so built-in actions can format citations.

// PanelSelectionState tracks the active text selection and floating translation
// popup for a right-panel or standalone split pane.
type PanelSelectionState struct {
	surfaceKey  string
	elHandle    ui.Handle
	elID        any
	Text        string
	rects       []ui.Rect
	EditorBound bool
	Source      kit.TextSelectionSource
	clearFn     func()
	TransPopup  *translationui.SelectionPopup
	TransReqSeq uint64
}

// chatSelectionContext describes the current text selection passed to built-in
// and plugin-registered selection toolbar action providers.
type ChatSelectionContext struct {
	BlockID   string
	SessionID string
	Text      string
	Citation  *agentCitationSelection
	Source    kit.TextSelectionSource
	OwnerChat *kit.UIBlock
	Bounds    ui.Rect
	Clear     func()
	// Quote takes a quote of the text into the message box of the pane it is
	// in, when that is not a chat's.
	Quote func(text string)
}

// chatSelectionAction describes one action button rendered inside the floating
// selection tool card (e.g., built-in Cite, plugin-registered Translate, etc.).
type ChatSelectionAction struct {
	ID       string
	PluginID string
	Label    string
	Tooltip  string
	Icon     *kit.IconRef
	Accent   bool
	Disabled bool
	Order    int
	OnInvoke func(c *ui.Context, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext)
}

// chatSelectionActionProvider returns a selection action to include in the
// floating selection tool card, or nil if the action is not applicable.
type ChatSelectionActionProvider func(a *Controller, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) *ChatSelectionAction

type ChatSelectionActionRegistry struct {
	defaultsRegistered bool
	Providers          []ChatSelectionActionProvider
	copied             selectionCopied
}

func (a *Controller) RegisterChatSelectionAction(prov ChatSelectionActionProvider) {
	if a == nil || prov == nil {
		return
	}
	a.EnsureDefaultChatSelectionActions()
	a.SelectionActions.Providers = append(a.SelectionActions.Providers, prov)
}

func (a *Controller) EnsureDefaultChatSelectionActions() {
	if a == nil || a.SelectionActions.defaultsRegistered {
		return
	}
	a.SelectionActions.defaultsRegistered = true
	a.SelectionActions.Providers = append(a.SelectionActions.Providers,
		builtInCiteSelectionAction,
		builtInCopySelectionAction,
		builtInTranslateSelectionAction,
		builtInSpeakSelectionAction,
		builtInSearchSelectionAction,
	)
}

func (a *Controller) collectChatSelectionActions(tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) []ChatSelectionAction {
	if a == nil {
		return nil
	}
	a.EnsureDefaultChatSelectionActions()
	actions := make([]ChatSelectionAction, 0, len(a.SelectionActions.Providers))
	for _, prov := range a.SelectionActions.Providers {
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

func builtInCiteSelectionAction(a *Controller, tx locales.Messages, blk *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	if sel.Citation != nil {
		label := tx.AgentCiteSelection()
		if sel.Citation.tooLong {
			label = tx.AgentCitationTooLong()
		}
		return &ChatSelectionAction{
			ID:       "cite",
			Label:    label,
			Tooltip:  label,
			Icon:     &kit.QuoteIcon,
			Accent:   false,
			Disabled: sel.Citation.tooLong,
			Order:    10,
			OnInvoke: func(c *ui.Context, _ *kit.UIBlock, pv *PaneView, _ ChatSelectionContext) {
				a.agentCiteSelection(c, pv)
			},
		}
	}
	if strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	if sel.Source.Kind == "hive" {
		if sel.Quote == nil {
			return nil
		}
		label := tx.AgentCiteSelection()
		return &ChatSelectionAction{
			ID: "cite", Label: label, Tooltip: label, Icon: &kit.QuoteIcon, Order: 10,
			OnInvoke: func(_ *ui.Context, _ *kit.UIBlock, _ *PaneView, selCtx ChatSelectionContext) {
				selCtx.Quote(FormatPanelSelectionQuote(selCtx.Text))
				if selCtx.Clear != nil {
					selCtx.Clear()
				}
			},
		}
	}
	targetChat := a.resolveSelectionTargetChat(blk, sel.OwnerChat)
	canSummon := targetChat == nil && blk != nil && a.Host.CanSummonWorkbenchChatForBlock(blk.ID)
	if targetChat == nil && !canSummon {
		return nil
	}
	if sel.Source.FilePath != "" {
		label := tx.AgentAddToChat()
		tooLong := sel.Source.StartLine == 0 && citpkg.RuneLen(sel.Text) > citpkg.MaxTextLength
		if tooLong {
			label = tx.AgentCitationTooLong()
		}
		return &ChatSelectionAction{
			ID:       "cite",
			Label:    label,
			Tooltip:  label,
			Icon:     &kit.AgentPaperclipIcon,
			Disabled: tooLong,
			Order:    10,
			OnInvoke: func(c *ui.Context, _ *kit.UIBlock, _ *PaneView, selCtx ChatSelectionContext) {
				dst := targetChat
				if dst == nil && blk != nil {
					dst = a.Host.SummonWorkbenchChatForBlock(blk.ID)
				}
				if dst == nil {
					return
				}
				a.AddFileToChatAndComment(c, dst, selCtx.Source, selCtx.Text, selCtx.Bounds)
				if selCtx.Clear != nil {
					selCtx.Clear()
				}
			},
		}
	}
	label := tx.AgentCiteSelection()
	return &ChatSelectionAction{
		ID:      "cite",
		Label:   label,
		Tooltip: label,
		Icon:    &kit.QuoteIcon,
		Accent:  false,
		Order:   10,
		OnInvoke: func(c *ui.Context, _ *kit.UIBlock, _ *PaneView, selCtx ChatSelectionContext) {
			dst := targetChat
			if dst == nil && blk != nil {
				dst = a.Host.SummonWorkbenchChatForBlock(blk.ID)
			}
			if dst == nil {
				return
			}
			a.citePanelSelectionToChat(c, dst, selCtx)
		},
	}
}

// joinPanelSelection joins exactly what is selected in a panel, one line per
// paragraph, with indentation intact.
func joinPanelSelection(parts []ui.SelectedText) string {
	lines := make([]string, 0, len(parts))
	for _, part := range parts {
		runes := []rune(part.Text)
		from := max(0, min(part.Start, len(runes)))
		to := max(from, min(part.End, len(runes)))
		if line := strings.TrimRight(string(runes[from:to]), " \t\r\n"); line != "" {
			lines = append(lines, strings.TrimLeft(line, "\r\n"))
		}
	}
	return strings.Join(lines, "\n")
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

func CitationSelectionFor(pv *PaneView) *agentCitationSelection {
	if pv == nil {
		return nil
	}
	return pv.Citations.citationSelection
}

func (a *Controller) ClearCitationSelectionFor(pv *PaneView) {
	if pv != nil {
		pv.Citations.citationSelection = nil
		pv.MdLayout.chatSelectionText = ""
	}
}

func (a *Controller) attachCitationSelection(c *ui.Context, blk *kit.UIBlock, pv *PaneView, sessionID string, chatCol ui.Element) {
	if pv == nil {
		return
	}
	chatCol.OnSelectionChange(func(parts []ui.SelectedText) {
		pv.MdLayout.HasChatSelection = len(parts) > 0
		pv.MdLayout.selectedTurnKeys = selectedTurnKeysForParts(pv, parts)
		previous := pv.Citations.citationSelection
		prevText := pv.MdLayout.chatSelectionText
		pv.Citations.citationSelection = a.agentCaptureCitation(c, blk, pv, sessionID, parts)
		pv.MdLayout.chatSelectionText = joinSelectedTextParts(parts)
		if previous != nil || pv.Citations.citationSelection != nil || prevText != pv.MdLayout.chatSelectionText {
			c.Invalidate()
		}
	})
}

// selectedTurnKeysForParts finds the timeline turns that hold the selected
// text. Those turns stay live while the selection exists so scrolling cannot
// collapse them and drop the selection; other turns keep their virtualization.
func selectedTurnKeysForParts(pv *PaneView, parts []ui.SelectedText) map[string]struct{} {
	if pv == nil || len(parts) == 0 || len(pv.MdLayout.turnElementKeys) == 0 {
		return nil
	}
	var keys map[string]struct{}
	add := func(id uint64) bool {
		key := pv.MdLayout.turnElementKeys[id]
		if key == "" {
			return false
		}
		if keys == nil {
			keys = make(map[string]struct{}, 1)
		}
		keys[key] = struct{}{}
		if i := strings.LastIndexByte(key, '#'); i > 0 {
			keys[key[:i]] = struct{}{} // a part stays only while its turn does
		}
		return true
	}
	for _, part := range parts {
		if add(part.ID) {
			continue
		}
		for _, ancestor := range part.Ancestors {
			if add(ancestor) {
				break
			}
		}
	}
	return keys
}

func (a *Controller) agentCaptureCitation(
	c *ui.Context,
	blk *kit.UIBlock,
	pv *PaneView,
	sessionID string,
	parts []ui.SelectedText,
) *agentCitationSelection {
	if len(parts) == 0 {
		return nil
	}
	root := parts[0].ID
	messageID := pv.Citations.CitationMessageIDs[root]
	if messageID == "" {
		for _, ancestor := range parts[0].Ancestors {
			if messageID = pv.Citations.CitationMessageIDs[ancestor]; messageID != "" {
				root = ancestor
				break
			}
		}
	}
	if messageID == "" {
		return nil
	}
	chatCol := c.Resolve(pv.MdLayout.ChatColHandle)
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
	cit.EnvironmentID = a.Host.BlockWorkspaceServerID(blk)
	if cit.EnvironmentID == "" {
		cit.EnvironmentID = gateway.LocalServerID
	}
	cit.ThreadID = sessionID
	cit.MessageID = messageID
	return &agentCitationSelection{
		Citation: cit,
		tooLong:  end-start > citpkg.MaxTextLength,
	}
}

func (a *Controller) agentCiteSelection(c *ui.Context, pv *PaneView) {
	sel := CitationSelectionFor(pv)
	if pv == nil || sel == nil || sel.tooLong {
		return
	}
	el := c.Resolve(pv.CompFocus.ComposerHandle)
	if !el.Valid() {
		return
	}
	start, end := el.TextSelection()
	runes := []rune(pv.Draft)
	start = max(0, min(start, len(runes)))
	end = max(start, min(end, len(runes)))
	citationStart := start
	text := citpkg.Serialize(sel.Citation) + " "
	if start > 0 && !unicode.IsSpace(runes[start-1]) {
		text = " " + text
		citationStart++
	}
	chatCol := c.Resolve(pv.MdLayout.ChatColHandle)
	bounds, _ := chatCol.SelectionBounds()
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: start, End: end, Text: text}
	pv.OpenNewAgentCitationComment(sel.Citation, citationStart, start, start+citpkg.RuneLen(text), bounds, string(runes[start:end]))
	a.ClearCitationSelectionFor(pv)
	chatCol.ClearSelection()
	c.Invalidate()
}

func (a *Controller) renderCitationToolbar(c *ui.Context, host ui.Element, args citationToolbarArgs) {
	t, p, tones, tx, blk, pv := args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv
	if pv == nil {
		return
	}
	if pv.TransUI.SelectionPopup != nil {
		pop := pv.TransUI.SelectionPopup
		a.Host.Translation().RenderSelectionPopupWith(c, host, translationui.SelectionPopupWithOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder,
			PopoverBorder: a.Host.AgentSurfaces(t, p).PopoverBorder,
			Tx:            tx, KeyID: blk.ID, Pop: pop,
			DisableMotion: a.Host.AgentMotionDisabled(c),
			Dismiss: func() {
				pop.CancelStream()
				pv.TransUI.SelectionPopup = nil
				c.Invalidate()
			},
			Retry: func() {
				targetNodeID := pop.TargetNodeID
				if targetNodeID == "" {
					targetNodeID = a.Host.SelectionTranslationTargetNode(blk, pv, "")
				}
				a.Host.Translation().StartPaneSelection(targetNodeID, &pv.TransUI, pop.SourceText, pop.Anchor)
			},
		})
	}
	sel := CitationSelectionFor(pv)
	selText := strings.TrimSpace(pv.MdLayout.chatSelectionText)
	if sel != nil && strings.TrimSpace(sel.Citation.Text) != "" {
		selText = sel.Citation.Text
	}
	if sel == nil && selText == "" {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	chatCol := c.Resolve(pv.MdLayout.ChatColHandle)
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
	selCtx := ChatSelectionContext{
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
	a.renderSelectionToolbarBar(c, host, selectionToolbarBarArgs{P: p, Tx: tx, Blk: blk, Pv: pv, rects: rects, selCtx: selCtx})
}

func (a *Controller) selectionHostBlockID(blockID string) string {
	if a == nil || blockID == "" {
		return blockID
	}
	if rpID := a.Host.RightPanelOwningSubBlock(blockID); rpID != "" {
		return rpID
	}
	return blockID
}

func (a *Controller) EnsurePanelSelection(blockID string) *PanelSelectionState {
	if a == nil || blockID == "" {
		return nil
	}
	hostID := a.selectionHostBlockID(blockID)
	if a.PanelSelections == nil {
		a.PanelSelections = make(map[string]*PanelSelectionState)
	}
	st := a.PanelSelections[hostID]
	if st == nil {
		st = &PanelSelectionState{}
		a.PanelSelections[hostID] = st
	}
	return st
}

func (a *Controller) clearPanelSelection(blockID string, dismissPopup bool) {
	if a == nil || blockID == "" || a.PanelSelections == nil {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	st := a.PanelSelections[hostID]
	if st == nil {
		return
	}
	st.Text = ""
	st.rects = nil
	st.EditorBound = false
	st.clearFn = nil
	st.elHandle = ui.Handle{}
	st.elID = nil
	if dismissPopup && st.TransPopup != nil {
		st.TransPopup.CancelStream()
		st.TransPopup = nil
	}
}

func (a *Controller) DestroyPanelSelection(blockID string) {
	if a == nil || blockID == "" || a.PanelSelections == nil {
		return
	}
	if st := a.PanelSelections[blockID]; st != nil {
		if st.TransPopup != nil {
			st.TransPopup.CancelStream()
			st.TransPopup = nil
		}
		delete(a.PanelSelections, blockID)
	}
}

type panelSelectionHandleKey struct{}

// attachPanelSelectable wires a MyGo Selectable() container in a right-panel or
// split pane to the shared floating selection toolbar.
func (a *Controller) AttachPanelSelectable(c *ui.Context, blockID string, source kit.TextSelectionSource, el ui.Element) {
	if a == nil || c == nil || blockID == "" || !el.Valid() {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	elID := el.ID()
	// The handle lives with the element, so the toolbar can still find the
	// selection on later frames.
	handle := ui.Local(el, panelSelectionHandleKey{}, func() ui.Handle { return ui.Handle{} })
	el.Bind(handle)
	el.OnSelectionChange(func(parts []ui.SelectedText) {
		st := a.EnsurePanelSelection(hostID)
		if st == nil {
			return
		}
		joined := joinPanelSelection(parts)
		if joined == "" {
			if !st.EditorBound && st.elID == elID && st.Text != "" {
				st.Text = ""
				st.rects = nil
				st.clearFn = nil
				c.Invalidate()
			}
			return
		}
		st.elHandle = *handle
		st.elID = elID
		st.Text = joined
		st.rects = nil
		st.EditorBound = false
		st.Source = source
		st.clearFn = func() {
			if target := c.Resolve(*handle); target.Valid() {
				target.ClearSelection()
			}
			st.Text = ""
			st.rects = nil
			st.clearFn = nil
		}
		c.Invalidate()
	})
}

// syncPanelEditorSelection mirrors a read-only editor.State text selection into
// the shared floating selection toolbar state for the enclosing split pane.
func (a *Controller) SyncPanelEditorSelection(c *ui.Context, blockID string, source kit.TextSelectionSource, ed *editor.State, edEl ui.Element) {
	if a == nil || c == nil || blockID == "" || ed == nil || ed.Buffer == nil {
		return
	}
	hostID := a.selectionHostBlockID(blockID)
	sel := ed.Selection()
	if sel.Anchor == sel.Head {
		if st := a.PanelSelections[hostID]; st != nil && st.EditorBound {
			st.Text = ""
			st.rects = nil
			st.EditorBound = false
			st.clearFn = nil
		}
		return
	}
	text := strings.Trim(ed.SelectedText(), "\r\n")
	if strings.TrimSpace(text) == "" {
		if st := a.PanelSelections[hostID]; st != nil && st.EditorBound {
			st.Text = ""
			st.rects = nil
			st.EditorBound = false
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

	st := a.EnsurePanelSelection(hostID)
	if st == nil {
		return
	}
	st.Text = text
	st.rects = rects
	st.EditorBound = true
	st.Source = src
	st.clearFn = func() {
		head := ed.Selection().Head
		ed.Select(head, head)
		st.Text = ""
		st.rects = nil
		st.EditorBound = false
		st.clearFn = nil
	}
}

func (a *Controller) resolveSelectionTargetChat(blk *kit.UIBlock, ownerChat *kit.UIBlock) *kit.UIBlock {
	if ownerChat != nil && ownerChat.Kind == kit.BlockKindAgentChat {
		return ownerChat
	}
	if a == nil || a.Host.WorkspaceLayout() == nil {
		return nil
	}
	if blk != nil && blk.OwnerChatBlockID != "" {
		if b := a.Host.WorkspaceLayout().Blocks[blk.OwnerChatBlockID]; b != nil && b.Kind == kit.BlockKindAgentChat {
			return b
		}
	}
	if blk != nil && blk.OwnerSessionID != "" {
		for _, b := range a.Host.WorkspaceLayout().Blocks {
			if b != nil && b.Kind == kit.BlockKindAgentChat && b.SessionID == blk.OwnerSessionID {
				return b
			}
		}
	}
	if win := a.Host.WorkspaceLayout().ActiveWindow(); win != nil {
		if b := a.Host.WorkspaceLayout().Blocks[win.FocusedBlockID]; b != nil && b.Kind == kit.BlockKindAgentChat {
			return b
		}
	}
	return a.PrimaryChatBlockInWindow(a.Host.WorkspaceLayout().ActiveWindow())
}

// FormatPanelSelectionQuote quotes a selection that has no file behind it.
func FormatPanelSelectionQuote(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return "> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n"
}

func (a *Controller) citePanelSelectionToChat(c *ui.Context, targetChat *kit.UIBlock, sel ChatSelectionContext) {
	if a == nil || targetChat == nil {
		return
	}
	quoted := FormatPanelSelectionQuote(sel.Text)
	if quoted == "" {
		return
	}
	a.insertIntoComposer(c, targetChat, quoted, "\n")
	if sel.Clear != nil {
		sel.Clear()
	}
}

func (a *Controller) RenderPanelSelectionOverlay(c *ui.Context, host ui.Element, args PanelSelectionOverlayArgs) {
	t, p, tones, tx, blk, ownerChat, surfaceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Blk, args.OwnerChat, args.SurfaceKey
	if a == nil || blk == nil || !host.Valid() {
		return
	}
	hostID := a.selectionHostBlockID(blk.ID)
	st := a.PanelSelections[hostID]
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
	if st.TransPopup != nil {
		pop := st.TransPopup
		a.Host.Translation().RenderSelectionPopupWith(c, host, translationui.SelectionPopupWithOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder,
			PopoverBorder: a.Host.AgentSurfaces(t, p).PopoverBorder,
			Tx:            tx, KeyID: "panel-" + hostID, Pop: pop,
			DisableMotion: a.Host.AgentMotionDisabled(c),
			Dismiss:       func() { pop.CancelStream(); st.TransPopup = nil; c.Invalidate() },
			Retry: func() {
				targetNodeID := pop.TargetNodeID
				if targetNodeID == "" {
					targetNodeID = a.Host.SelectionTranslationTargetNode(blk, nil, "")
				}
				st.TransReqSeq++
				a.Host.Translation().RunSelection(
					targetNodeID, pop.SourceText, pop.Anchor, st.TransReqSeq,
					func(p2 *translationui.SelectionPopup) { st.TransPopup = p2 },
					func() *translationui.SelectionPopup { return st.TransPopup },
				)
			},
		})
	}
	selText := strings.Trim(st.Text, "\r\n")
	if strings.TrimSpace(selText) == "" {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	var rects []ui.Rect
	if st.EditorBound {
		rects = st.rects
	} else if el := c.Resolve(st.elHandle); el.Valid() {
		rects = el.SelectionRects()
		if len(rects) == 0 {
			st.Text = ""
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
	selCtx := ChatSelectionContext{
		BlockID:   hostID,
		SessionID: blk.SessionID,
		Text:      selText,
		Source:    st.Source,
		OwnerChat: ownerChat,
		Quote:     args.Quote,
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
	a.renderSelectionToolbarBar(c, host, selectionToolbarBarArgs{P: p, Tx: tx, Blk: blk, rects: visible, selCtx: selCtx})
}

type selectionToolbarBarArgs struct {
	P      kit.Palette
	Tx     locales.Messages
	Blk    *kit.UIBlock
	Pv     *PaneView
	rects  []ui.Rect
	selCtx ChatSelectionContext
}

func (a *Controller) renderSelectionToolbarBar(c *ui.Context, host ui.Element, args selectionToolbarBarArgs) {
	p, tx, blk, pv, rects, selCtx := args.P, args.Tx, args.Blk, args.Pv, args.rects, args.selCtx
	if len(rects) == 0 {
		return
	}
	hostBounds := host.Bounds()
	if hostBounds.W <= 0 || hostBounds.H <= 0 {
		return
	}
	a.SelectionActions.copied.expire(c)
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
	const inset, gap, fontSize = 8, 5, kit.FontLabel
	touchUI := a.Host.UseTouchUI(c) || !a.Host.IsDesktopPlatform()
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
		textSize = kit.FontBody
	}
	width, iconsWidth := float32(0), float32(0)
	for i, act := range actions {
		if i > 0 {
			width++
			iconsWidth++
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: act.Label, Size: textSize, Weight: kit.WeightMedium})
		btnW := labelWidth + 2*padX
		if act.Icon != nil {
			btnW += kit.UIIconSize + gap
			iconsWidth += kit.UIIconSize + 2*padX
		} else {
			iconsWidth += btnW
		}
		width += btnW
	}
	iconsOnly := width > hostBounds.W-2*inset
	if iconsOnly {
		width = iconsWidth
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
		y = selBottom + vertGap - hostBounds.Y
		if y+height+inset > hostBounds.H {
			// If no room below selection, prefer above the native iOS Copy/Select All
			// bar (~48pt tall) when space permits; otherwise dock above composer.
			aboveNativeBar := selTop - height - 56 - hostBounds.Y
			if aboveNativeBar >= inset {
				y = aboveNativeBar
			} else {
				y = max(inset, hostBounds.H-height-inset)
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
		Absolute().Left(x).Top(y).ZIndex(30).Clip().KeepFocus().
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
				Height(height-2).Padding(0, padX).Gap(gap).Center().Shrink(0). // inside the border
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
				if !iconsOnly || act.Icon == nil {
					ui.Text(c, act.Label).FontSize(textSize).FontWeight(kit.WeightMedium).TextColor(ink).SingleLine()
				}
			})
			if !act.Disabled && act.OnInvoke != nil {
				btn.OnClick(func() {
					act.OnInvoke(c, blk, pv, selCtx)
				})
			}
		}
	})
}
