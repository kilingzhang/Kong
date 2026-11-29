package workspace

import (
	"slices"

	"kong/internal/ui/kit"
)

func (w *Controller) FindBlockIncludingHidden(blockID string) *kit.UIBlock {
	if w == nil || blockID == "" {
		return nil
	}
	if w.host.Layout() != nil {
		if blk := w.host.Layout().Blocks[blockID]; blk != nil {
			return blk
		}
	}
	for _, hidden := range w.HiddenRightPanels {
		if hidden == nil {
			continue
		}
		if hidden.Block != nil && hidden.Block.ID == blockID {
			return hidden.Block
		}
		if sub := hidden.SubBlocks[blockID]; sub != nil {
			return sub
		}
	}
	for _, stash := range w.SessionLayouts {
		if stash != nil && stash.Blocks[blockID] != nil {
			return stash.Blocks[blockID]
		}
	}
	return nil
}

func (w *Controller) CloseBlockInWindow(win *kit.WorkspaceWindow, blockID string) {
	if w.host.Layout() == nil || win == nil || blockID == "" {
		return
	}
	wl := w.host.Layout()
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := kit.RemoveTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == kit.LayerKindTiled {
				chatBlk := wl.CreateBlock(kit.BlockKindAgentChat)
				layer.Layout = &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: chatBlk.ID}
				win.FocusedBlockID = chatBlk.ID
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		} else {
			layer.Layout = next
		}
		if wl.OnDeleteBlock != nil {
			wl.OnDeleteBlock(blockID)
		}
		delete(wl.Blocks, blockID)
		if win.ZoomedBlockID == blockID {
			win.ZoomedBlockID = ""
		}
		if win.FocusedBlockID == blockID {
			var rem []string
			if next != nil {
				kit.CollectLeafBlockIDs(layer.Layout, &rem)
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					if !l.Minimized {
						kit.CollectLeafBlockIDs(l.Layout, &rem)
					}
				}
			}
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return
	}
}

func (w *Controller) ChatBlockOwnerKey(blk *kit.UIBlock, overrideSessionID, overrideDraftProjID string) string {
	if overrideSessionID != "" {
		return kit.SessionPaneOwnerKey(overrideSessionID, "", "")
	}
	if blk == nil {
		return ""
	}
	projID := overrideDraftProjID
	if projID == "" {
		if targetPID := w.host.PaneTargetProjectID(blk.ID); targetPID != "" {
			projID = targetPID
		} else if w.host.SelectedProjectID() != "" {
			projID = w.host.SelectedProjectID()
		} else if defProj, ok := w.host.DefaultProject(); ok {
			projID = defProj.ID
		}
	}
	return kit.SessionPaneOwnerKey("", blk.ID, projID)
}

// isCompanionBlock reports whether blk is a child-session companion chat split
// (side chat or subagent) rather than an independent top-level chat pane.
func (w *Controller) IsCompanionBlock(blk *kit.UIBlock) bool {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return false
	}
	if blk.Companion || len(blk.SideChatTabs) > 0 {
		return true
	}
	if w != nil && blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok && sess.IsHiddenChild() {
			return true
		}
	}
	return false
}

func (w *Controller) CountPrimaryChatBlocksInWindow(win *kit.WorkspaceWindow) int {
	if w == nil || win == nil || w.host.Layout() == nil {
		return 0
	}
	count := 0
	for _, layer := range win.Layers {
		if layer == nil || layer.Minimized {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if b := w.host.Layout().Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(b) {
				count++
			}
		}
	}
	return count
}

// blockOwnerSlot returns the normalized owning root session (or draft chat pane)
// for any auxiliary or companion pane, plus whether blk is a companion chat and
// whether blk participates in session-scoped layout ownership.
func (w *Controller) BlockOwnerSlot(blk *kit.UIBlock) (ownerSessionID, ownerChatBlockID string, isCompanion, isAuxiliary bool) {
	if blk == nil {
		return "", "", false, false
	}
	isCompanion = w.IsCompanionBlock(blk)
	if blk.Kind == kit.BlockKindAgentChat && !isCompanion {
		return "", "", false, false
	}
	ownerSess := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.AgentSessionID)
	if isCompanion && ownerSess == "" && w != nil {
		if blk.SessionID != "" {
			if root := w.host.RootCompanionParentID(blk.SessionID); root != "" && root != blk.SessionID {
				ownerSess = root
			}
		}
		if ownerSess == "" {
			for _, tabID := range blk.SideChatTabs {
				if root := w.host.RootCompanionParentID(tabID); root != "" && root != tabID {
					ownerSess = root
					break
				}
			}
		}
	}
	if ownerSess != "" && w != nil {
		if root := w.host.RootCompanionParentID(ownerSess); root != "" {
			ownerSess = root
		}
	}
	ownerDraft := kit.FirstNonEmptyString(blk.OwnerChatBlockID, blk.DraftChatBlockID)
	if ownerSess != "" {
		ownerDraft = ""
	}
	return ownerSess, ownerDraft, isCompanion, true
}

func (w *Controller) SetAuxiliaryBlockOwner(blk *kit.UIBlock, ownerSessionID, ownerChatBlockID string) {
	if blk == nil || (blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk)) {
		return
	}
	if ownerSessionID != "" && w != nil {
		if root := w.host.RootCompanionParentID(ownerSessionID); root != "" {
			ownerSessionID = root
		}
	}
	if ownerSessionID != "" {
		blk.OwnerSessionID = ownerSessionID
		blk.OwnerChatBlockID = ""
	} else {
		blk.OwnerSessionID = ""
		blk.OwnerChatBlockID = ownerChatBlockID
	}
	if blk.Kind == kit.BlockKindTerminal {
		blk.AgentSessionID = blk.OwnerSessionID
		blk.DraftChatBlockID = blk.OwnerChatBlockID
	}
}

func (w *Controller) ClearAuxiliaryBlockOwner(blk *kit.UIBlock) {
	if blk == nil {
		return
	}
	blk.OwnerSessionID = ""
	blk.OwnerChatBlockID = ""
	if blk.Kind == kit.BlockKindTerminal {
		blk.AgentSessionID = ""
		blk.DraftChatBlockID = ""
	}
}

// bindAuxiliaryBlockOwnerFromAnchor assigns blk to the root session (or draft
// chat pane) owning anchorBlk, falling back to the window's primary chat pane.
func (w *Controller) BindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk *kit.UIBlock) {
	if blk == nil || (blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk)) {
		return
	}
	curSess, curDraft, _, _ := w.BlockOwnerSlot(blk)
	if curSess != "" || curDraft != "" {
		w.SetAuxiliaryBlockOwner(blk, curSess, curDraft)
		return
	}
	if anchorBlk == nil && w.host.Layout() != nil {
		win := w.host.Layout().WindowContainingBlock(blk.ID)
		if win == nil {
			win = w.host.Layout().ActiveWindow()
		}
		anchorBlk = w.host.PrimaryChatBlockInWindow(win)
	}
	if anchorBlk == nil {
		return
	}
	blk.ServerID = kit.ServerIDForBlock(anchorBlk)
	if anchorBlk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(anchorBlk) {
		w.SetAuxiliaryBlockOwner(blk, anchorBlk.SessionID, anchorBlk.ID)
		return
	}
	ownerSess, ownerDraft, _, _ := w.BlockOwnerSlot(anchorBlk)
	if ownerSess != "" || ownerDraft != "" {
		w.SetAuxiliaryBlockOwner(blk, ownerSess, ownerDraft)
		return
	}
	if w.host.Layout() != nil {
		if win := w.host.Layout().WindowContainingBlock(anchorBlk.ID); win != nil {
			if chatBlk := w.host.PrimaryChatBlockInWindow(win); chatBlk != nil {
				w.SetAuxiliaryBlockOwner(blk, chatBlk.SessionID, chatBlk.ID)
			}
		}
	}
}

// rebindAuxiliaryBlockOwnerFromAnchor updates an existing auxiliary pane's owner
// and server identity when reused from a new anchor block.
func (w *Controller) RebindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk *kit.UIBlock) {
	if blk == nil || anchorBlk == nil || (blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk)) {
		return
	}
	w.ClearAuxiliaryBlockOwner(blk)
	w.BindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk)
}

// owningChatBlockInWindow resolves the primary chat pane in win that owns blk
// without creating or switching workspace windows.
func (w *Controller) OwningChatBlockInWindow(win *kit.WorkspaceWindow, blk *kit.UIBlock) *kit.UIBlock {
	if w == nil || win == nil || blk == nil || w.host.Layout() == nil {
		return nil
	}
	if blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk) {
		if w.host.Layout().WindowContainingBlock(blk.ID) == win {
			return blk
		}
		return nil
	}
	ownerSess, ownerDraft, _, isAux := w.BlockOwnerSlot(blk)
	if !isAux {
		return nil
	}
	if ownerDraft != "" {
		if draft := w.host.Layout().Blocks[ownerDraft]; draft != nil && draft.Kind == kit.BlockKindAgentChat &&
			w.host.Layout().WindowContainingBlock(draft.ID) == win {
			return draft
		}
	}
	if ownerSess != "" {
		return w.host.ChatBlockForSessionInWindow(win, ownerSess)
	}
	return nil
}

// blockMatchesAnchorOwner reports whether an existing auxiliary pane candidate
// (such as a FilePreview or Explorer) belongs to the same session owner as
// sourceBlockID so single-chat windows reuse one pane while multi-chat windows
// keep per-session panes isolated.
func (w *Controller) BlockMatchesAnchorOwner(candidate *kit.UIBlock, sourceBlockID string, win *kit.WorkspaceWindow) bool {
	if candidate == nil || w == nil {
		return false
	}
	if w.CountPrimaryChatBlocksInWindow(win) <= 1 {
		return true
	}
	wl := w.EnsureLayout()
	var anchor *kit.UIBlock
	if sourceBlockID != "" {
		anchor = wl.Blocks[sourceBlockID]
	}
	if anchor == nil && win != nil {
		anchor = wl.Blocks[win.FocusedBlockID]
	}
	if anchor == nil {
		anchor = w.host.PrimaryChatBlockInWindow(win)
	}
	var wantSess, wantDraft string
	if anchor != nil {
		if anchor.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(anchor) {
			if anchor.SessionID != "" {
				wantSess = w.host.RootCompanionParentID(anchor.SessionID)
			} else {
				wantDraft = anchor.ID
			}
		} else {
			wantSess, wantDraft, _, _ = w.BlockOwnerSlot(anchor)
		}
	}
	candSess, candDraft, _, _ := w.BlockOwnerSlot(candidate)
	if wantSess != "" || candSess != "" {
		return wantSess != "" && candSess == wantSess
	}
	if wantDraft != "" || candDraft != "" {
		return wantDraft != "" && candDraft == wantDraft
	}
	return true
}

// blockBelongsToChatSlot decides uniformly across all block kinds whether blk
// should be parked and restored with chatBlk / chatSessionID on session switch.
func (w *Controller) BlockBelongsToChatSlot(win *kit.WorkspaceWindow, blk, chatBlk *kit.UIBlock, chatSessionID string, singleChatTab bool) (owned bool, isCompanion bool) {
	ownerSess, ownerDraft, comp, isAux := w.BlockOwnerSlot(blk)
	if !isAux {
		return false, false
	}
	if chatSessionID != "" {
		if ownerSess != "" {
			return ownerSess == chatSessionID, comp
		}
		if ownerDraft != "" {
			return false, comp
		}
		return !comp && singleChatTab, comp
	}
	if ownerDraft != "" {
		return chatBlk != nil && ownerDraft == chatBlk.ID, comp
	}
	if ownerSess != "" {
		return false, comp
	}
	return !comp && singleChatTab, comp
}

func (w *Controller) RebindRestoredPaneOwner(blk, chatBlk *kit.UIBlock) {
	if blk == nil || chatBlk == nil {
		return
	}
	w.SetAuxiliaryBlockOwner(blk, chatBlk.SessionID, chatBlk.ID)
	if blk.Kind == kit.BlockKindAgentChat && w.IsCompanionBlock(blk) {
		blk.Companion = true
	}
}

