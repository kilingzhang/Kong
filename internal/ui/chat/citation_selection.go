package chat

import (
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/client/gateway"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// agentCitationSelection is a quote of what is selected in a message.
type agentCitationSelection struct {
	Citation citpkg.Citation
	tooLong  bool
}

// CitationSelectionFor is the quote that can be made of what is selected in
// the pane, nil for none.
func CitationSelectionFor(pv *PaneView) *agentCitationSelection {
	return pv.Citations.citationSelection
}

// ClearCitationSelectionFor takes what is offered for the selected text away.
// The text stays selected.
func (a *Controller) ClearCitationSelectionFor(pv *PaneView) {
	pv.Citations.citationSelection = nil
	pv.Citations.selectedText = ""
}

// followSelection offers for the text selected in messages, which shows those
// of the pane, to be quoted and so on, over host.
func (cp chatPane) followSelection(host, messages ui.Element) {
	pv := cp.Pv
	ui.WatchFunc(messages.SelectedTexts, func(parts, _ []ui.SelectedText) {
		if len(parts) == 0 && !pv.Citations.Selecting {
			return
		}
		pv.Citations.Selecting = len(parts) > 0
		pv.Citations.citationSelection = cp.captureCitation(parts)
		pv.Citations.selectedText = joinPanelSelection(parts)
		live.Changed()
	}, slices.Equal)
	ui.OnCleanup(func() {
		pv.Citations.Selecting = false
		cp.ClearCitationSelectionFor(pv)
	})

	shut := func() {
		pv.TransUI.SelectionPopup.CancelStream()
		pv.TransUI.SelectionPopup = nil
	}
	selectionBar{
		look: cp.look, Blk: cp.Blk, Pv: pv, Key: cp.Blk.ID,
		Now: func() ChatSelectionContext {
			sel := pv.Citations.citationSelection
			now := ChatSelectionContext{
				BlockID: cp.Blk.ID, SessionID: cp.Blk.SessionID, Text: strings.TrimSpace(pv.Citations.selectedText), Citation: sel,
				Source: kit.TextSelectionSource{Kind: "chat"},
				Exact:  func() string { return joinPanelSelection(messages.SelectedTexts()) },
				Clear: func() {
					cp.ClearCitationSelectionFor(pv)
					messages.ClearSelection()
				},
			}
			if sel != nil && strings.TrimSpace(sel.Citation.Text) != "" {
				now.Text = sel.Citation.Text
			}
			return now
		},
		Rects: func() []ui.Rect { return shownRectsOf(messages.SelectedTexts()) },
		Popup: func() *translationui.SelectionPopup { return pv.TransUI.SelectionPopup },
		Shut:  shut,
		Again: func() {
			pop := pv.TransUI.SelectionPopup
			node := pop.TargetNodeID
			if node == "" {
				node = cp.Host.SelectionTranslationTargetNode(cp.Blk, pv, "")
			}
			cp.Host.Translation().StartPaneSelection(node, &pv.TransUI, pop.SourceText, pop.Anchor)
		},
	}.render(host)
}

// captureCitation is the quote of a selection, of the message that it begins
// in.
func (cp chatPane) captureCitation(parts []ui.SelectedText) *agentCitationSelection {
	if len(parts) == 0 || !parts[0].Element.Valid() {
		return nil
	}
	for el, messageID := range cp.Pv.quotable {
		words := quoteTextOf(el)
		holds := func(part ui.SelectedText) bool {
			return slices.ContainsFunc(words.parts, func(one ui.SelectedText) bool { return one.Element == part.Element })
		}
		if !holds(parts[0]) {
			continue
		}
		within := slices.DeleteFunc(slices.Clone(parts), func(part ui.SelectedText) bool { return !holds(part) })
		start, end, ok := words.rangeOf(within)
		if !ok {
			return nil
		}
		cit, ok := citpkg.Selector(words.text, start, end)
		if !ok {
			return nil
		}
		cit.Version = citpkg.Version
		cit.EnvironmentID = kit.FirstNonEmptyString(cp.Host.BlockWorkspaceServerID(cp.Blk), gateway.LocalServerID)
		cit.ThreadID = cp.Blk.SessionID
		cit.MessageID = messageID
		return &agentCitationSelection{Citation: cit, tooLong: end-start > citpkg.MaxTextLength}
	}
	return nil
}

// agentCiteSelection puts a quote of what is selected into the message box, and
// asks for a comment on it beside bounds.
func (a *Controller) agentCiteSelection(pv *PaneView, bounds ui.Rect) {
	sel, box := pv.Citations.citationSelection, pv.composer()
	if sel == nil || sel.tooLong || box == nil {
		return
	}
	start, end := box.TextSelection()
	runes := []rune(pv.Draft)
	start = max(0, min(start, len(runes)))
	end = max(start, min(end, len(runes)))
	at, text := start, citpkg.Serialize(sel.Citation)+" "
	if start > 0 && !unicode.IsSpace(runes[start-1]) {
		at, text = at+1, " "+text
	}
	replaced := string(runes[start:end])
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: start, End: end, Text: text}
	pv.OpenNewAgentCitationComment(sel.Citation, at, start, start+citpkg.RuneLen(text), bounds, replaced)
	a.ClearCitationSelectionFor(pv)
	pv.Messages.ClearSelection()
}

// joinPanelSelection joins exactly what is selected, one line per paragraph,
// with indentation intact.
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
