package chat

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// PanelSelectionState is what is selected in a pane that is not a chat, such as
// a file or the Git panel, and its translation.
type PanelSelectionState struct {
	// surface names what the pane shows: another file is another surface.
	surface string
	Text    string
	Source  kit.TextSelectionSource
	// in is the element or the editor the text is selected in.
	in any
	// rects is where it shows in the window, and clear selects nothing there.
	rects       func() []ui.Rect
	clear       func()
	TransPopup  *translationui.SelectionPopup
	TransReqSeq uint64
}

func (st *PanelSelectionState) forget() {
	st.Text, st.in, st.rects, st.clear = "", nil, nil, nil
}

func (a *Controller) selectionHostBlockID(blockID string) string {
	if rpID := a.Host.RightPanelOwningSubBlock(blockID); blockID != "" && rpID != "" {
		return rpID
	}
	return blockID
}

// EnsurePanelSelection is the selection of blockID's pane.
func (a *Controller) EnsurePanelSelection(blockID string) *PanelSelectionState {
	if blockID == "" {
		return nil
	}
	id := a.selectionHostBlockID(blockID)
	st := a.PanelSelections[id]
	if st == nil {
		st = &PanelSelectionState{}
		a.PanelSelections[id] = st
	}
	return st
}

func (a *Controller) DestroyPanelSelection(blockID string) {
	if st := a.PanelSelections[blockID]; st != nil {
		st.TransPopup.CancelStream()
		delete(a.PanelSelections, blockID)
	}
}

// Selecting reports whether text is selected in blockID's pane.
func (a *Controller) Selecting(blockID string) bool {
	st := a.PanelSelections[a.selectionHostBlockID(blockID)]
	return st != nil && st.Text != ""
}

// PanelSelection returns the text selected in blockID's pane and where it came
// from, when that is a file.
func (a *Controller) PanelSelection(blockID string) (kit.TextSelectionSource, string, bool) {
	st := a.PanelSelections[a.selectionHostBlockID(blockID)]
	if st == nil || st.Text == "" || st.Source.FilePath == "" {
		return kit.TextSelectionSource{}, "", false
	}
	return st.Source, st.Text, true
}

// selectedIn notes what is selected in one of the things blockID's pane shows,
// nothing without a text. What was selected in another one of them stays then.
func (a *Controller) selectedIn(blockID string, in any, text string, source kit.TextSelectionSource, rects func() []ui.Rect, clear func()) {
	st := a.EnsurePanelSelection(blockID)
	switch {
	case text != "":
		st.Text, st.Source, st.in, st.rects, st.clear = text, source, in, rects, clear
	case st.in != nil && st.in == in:
		st.forget()
	default:
		return
	}
	live.Changed()
}

// AttachPanelSelectable offers what is selected in el, a Selectable part of
// blockID's pane, to be quoted and so on.
func (a *Controller) AttachPanelSelectable(blockID string, source kit.TextSelectionSource, el ui.Element) {
	if blockID == "" {
		return
	}
	ui.WatchFunc(el.SelectedTexts, func(parts, _ []ui.SelectedText) {
		a.selectedIn(blockID, el, joinPanelSelection(parts), source, func() []ui.Rect { return shownRectsOf(el.SelectedTexts()) }, el.ClearSelection)
	}, slices.Equal)
	ui.OnCleanup(func() { a.selectedIn(blockID, el, "", source, nil, nil) })
}

// SyncPanelEditorSelection offers what is selected in an editor of blockID's
// pane as AttachPanelSelectable does.
func (a *Controller) SyncPanelEditorSelection(blockID string, source kit.TextSelectionSource, ed *editor.State, view ui.Element) {
	if blockID == "" {
		return
	}
	ui.Watch(ed.Selection, func(sel, _ editor.Selection) {
		from, to := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		text := ""
		if from < to && ed.Buffer != nil {
			text = strings.Trim(ed.SelectedText(), "\r\n")
		}
		if strings.TrimSpace(text) == "" {
			a.selectedIn(blockID, ed, "", source, nil, nil)
			return
		}
		first, last := ed.Buffer.Pos(from), ed.Buffer.Pos(to)
		src := source
		src.StartLine, src.EndLine = first.Line+1, last.Line+1
		if last.Col == 0 && src.EndLine > src.StartLine {
			src.EndLine--
		}
		a.selectedIn(blockID, ed, text, src, func() []ui.Rect { return editorRects(ed, view, from, to) }, func() {
			head := ed.Selection().Head
			ed.Select(head, head)
		})
	})
	ui.OnCleanup(func() { a.selectedIn(blockID, ed, "", source, nil, nil) })
}

// editorRects is where the two ends of what is selected in an editor show, as
// one when they are in the same line.
func editorRects(ed *editor.State, view ui.Element, from, to int) []ui.Rect {
	start, startShows := ed.Rect(from)
	end, endShows := ed.Rect(to)
	if endShows && ed.Buffer.Pos(to).Col == 0 {
		if before, ok := ed.Rect(to - 1); ok {
			end = before
		}
	}
	var ends []ui.Rect
	if startShows && endShows && start.Y == end.Y {
		whole := around([]ui.Rect{start, end})
		ends = append(ends, ui.Rect{X: whole.X, Y: whole.Y, W: max(4, whole.W), H: whole.H})
	} else {
		for _, one := range []struct {
			ui.Rect
			shows bool
		}{{start, startShows}, {end, endShows}} {
			if one.shows && one.H > 0 {
				ends = append(ends, ui.Rect{X: one.X, Y: one.Y, W: max(2, one.W), H: one.H})
			}
		}
	}
	box := view.LayoutBounds()
	var out []ui.Rect
	for _, r := range ends {
		if r.Y+r.H >= 0 && r.Y <= box.H {
			out = append(out, ui.Rect{X: box.X + r.X, Y: box.Y + r.Y, W: r.W, H: r.H})
		}
	}
	return out
}

// PanelSelectionOverlayArgs is the pane that RenderPanelSelectionOverlay draws
// over.
type PanelSelectionOverlayArgs struct {
	Blk       *kit.UIBlock
	OwnerChat *kit.UIBlock
	// Surface names what the pane shows, and another one forgets what was
	// selected. It may be nil.
	Surface func() string
	// Quote takes a quote of the selected text, for a pane with a message box
	// of its own.
	Quote func(text string)
}

// RenderPanelSelectionOverlay draws over host, a pane, what can be done with the
// text selected in it, and its translation.
func (a *Controller) RenderPanelSelectionOverlay(host ui.Element, args PanelSelectionOverlayArgs) {
	blk := args.Blk
	if blk == nil {
		return
	}
	id := a.selectionHostBlockID(blk.ID)
	live.Sync(func() {
		st := a.PanelSelections[id]
		if st == nil || args.Surface == nil {
			return
		}
		now := args.Surface()
		if now == "" || now == st.surface {
			return
		}
		if st.surface != "" {
			st.forget()
			st.TransPopup.CancelStream()
			st.TransPopup = nil
		}
		st.surface = now
	})
	state := func() PanelSelectionState {
		if st := a.PanelSelections[id]; st != nil {
			return *st
		}
		return PanelSelectionState{}
	}
	clear := func() {
		if st := a.PanelSelections[id]; st != nil && st.clear != nil {
			st.clear()
			st.forget()
		}
	}
	selectionBar{
		look: a.lookHere(), Blk: blk, Key: "panel-" + id,
		Now: func() ChatSelectionContext {
			st := state()
			text := strings.Trim(st.Text, "\r\n")
			if strings.TrimSpace(text) == "" {
				return ChatSelectionContext{}
			}
			return ChatSelectionContext{
				BlockID: id, SessionID: blk.SessionID, Text: text, Source: st.Source, OwnerChat: args.OwnerChat,
				Exact: func() string { return text }, Clear: clear, Quote: args.Quote,
			}
		},
		Rects: func() []ui.Rect {
			if rects := state().rects; rects != nil {
				return rects()
			}
			return nil
		},
		Popup: func() *translationui.SelectionPopup { return state().TransPopup },
		Shut: func() {
			st := a.EnsurePanelSelection(id)
			st.TransPopup.CancelStream()
			st.TransPopup = nil
		},
		Again: func() {
			st := a.EnsurePanelSelection(id)
			pop := st.TransPopup
			node := pop.TargetNodeID
			if node == "" {
				node = a.Host.SelectionTranslationTargetNode(blk, nil, "")
			}
			a.translatePanelSelection(st, node, pop.SourceText, pop.Anchor)
		},
	}.render(host)
}
