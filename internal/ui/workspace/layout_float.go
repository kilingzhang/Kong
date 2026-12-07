package workspace

import (
	"kong/internal/ui/kit"
)

func (w *Controller) InitFloatedBlockCopy(newID string, src *kit.UIBlock) {
	wl := w.EnsureLayout()
	nb := wl.Blocks[newID]
	if nb == nil || src == nil {
		return
	}
	if src.Kind == kit.BlockKindTerminal {
		w.host.InitTerminalBlockDefaults(nb, src)
		w.host.TerminalMarkPendingFocus(newID, false)
	}
}

// floatBlockToNewLayer floats a copy of src that keeps the current pane
// content.
func (w *Controller) FloatBlockToNewLayer(wl *kit.WorkspaceLayout, src *kit.UIBlock) string {
	if wl == nil || src == nil {
		return ""
	}
	newID := wl.AddFloatingLayerFrom(src.Kind, src)
	if newID == "" {
		return ""
	}
	w.InitFloatedBlockCopy(newID, src)
	return newID
}


func (w *Controller) EnsureLayout() *kit.WorkspaceLayout {
	wl := w.host.Layout()
	if wl == nil {
		wl = kit.NewWorkspaceLayout()
		w.host.SetLayout(wl)
	}
	return wl
}

func (w *Controller) ensureSecondaryInspectorVisible(win *kit.WorkspaceWindow, tiledIDs []string, primaryID string) {
	if w == nil || win == nil || !w.host.Viewport().SlideOverInspector || len(tiledIDs) <= 1 || primaryID == "" {
		return
	}
	if w.NavB.CompactInspectorLastCount == nil {
		w.NavB.CompactInspectorLastCount = make(map[string]int)
	}
	if w.NavB.CompactInspectorLastFocus == nil {
		w.NavB.CompactInspectorLastFocus = make(map[string]string)
	}
	secCount := len(tiledIDs) - 1
	prevCount := w.NavB.CompactInspectorLastCount[win.ID]
	prevFocus := w.NavB.CompactInspectorLastFocus[win.ID]
	focusSwitchedToSec := win.FocusedBlockID != "" && win.FocusedBlockID != primaryID && win.FocusedBlockID != prevFocus
	if secCount > prevCount || focusSwitchedToSec {
		w.SetSlideOverInspectorOpen(win, true)
	}
	w.NavB.CompactInspectorLastCount[win.ID] = secCount
	w.NavB.CompactInspectorLastFocus[win.ID] = win.FocusedBlockID
}
