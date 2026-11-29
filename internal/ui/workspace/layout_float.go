package workspace

import (
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strings"
)

func (w *Controller) InitFloatedBlockCopy(newID string, src *kit.UIBlock) {
	wl := w.EnsureLayout()
	nb := wl.Blocks[newID]
	if nb == nil || src == nil {
		return
	}
	switch src.Kind {
	case kit.BlockKindTerminal:
		w.host.InitTerminalBlockDefaults(nb, src)
		w.host.TerminalMarkPendingFocus(newID, false)
	case kit.BlockKindExplorer:
		w.host.InitExplorerSplit(nb.ID, src.ID)
	case kit.BlockKindFilePreview:
		w.host.InitFilePreviewFloat(nb.ID, src.ID)
	}
}

// floatBlockToNewLayer floats a copy of src that keeps the current pane
// content, including the file preview's loaded path and diff payload.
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

func (w *Controller) WindowTabMeta(tx locales.Messages, win *kit.WorkspaceWindow) (string, kit.IconRef) {
	if win != nil {
		wl := w.EnsureLayout()
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
			if blk.Kind == kit.BlockKindTerminal {
				return w.host.TerminalBlockTitle(tx, blk), kit.TerminalIcon
			}
			if blk.SessionID != "" {
				if sess, ok := w.host.FindSession(blk.SessionID); ok {
					if title := strings.TrimSpace(sess.Title); title != "" {
						return title, kit.TerminalIcon
					}
				}
			}
		}
		for _, layer := range win.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk := wl.Blocks[id]; blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID != "" {
					if sess, ok := w.host.FindSession(blk.SessionID); ok {
						if title := strings.TrimSpace(sess.Title); title != "" {
							return title, kit.TerminalIcon
						}
					}
				}
			}
		}
		for _, layer := range win.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk := wl.Blocks[id]; blk != nil && blk.Kind == kit.BlockKindTerminal {
					return w.host.TerminalBlockTitle(tx, blk), kit.TerminalIcon
				}
			}
		}
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == kit.BlockKindFilePreview && blk.FilePath != "" {
			return filepath.Base(blk.FilePath), w.BlockIcon(blk)
		}
		return tx.LayoutTabPrefix(win.Index), kit.WorkspaceIcon
	}
	return tx.AgentPaneTitle(), kit.WorkspaceIcon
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
