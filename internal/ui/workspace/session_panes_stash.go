package workspace

import (
	"strings"

	"kong/internal/ui/kit"
)

// removeStashedPane drops a parked pane from its session layout, closing any
// backend the pane owns (a terminal PTY, preview state, chat pane view).
func (w *Controller) RemoveStashedPane(stashKey string, stash *kit.SessionPaneLayout, blockID string) {
	if stash == nil || blockID == "" {
		return
	}
	if stash.TiledTree != nil {
		next, removed := kit.RemoveTreeLeaf(stash.TiledTree, blockID)
		if removed {
			if next != nil && next.BlockID == kit.ChatSlotPlaceholder {
				next = nil
			}
			stash.TiledTree = next
		}
	}
	kept := stash.FloatingLayers[:0]
	for _, fl := range stash.FloatingLayers {
		if fl == nil {
			continue
		}
		next, _ := kit.RemoveTreeLeaf(fl.Layout, blockID)
		if next != nil {
			fl.Layout = next
			kept = append(kept, fl)
		}
	}
	stash.FloatingLayers = kept
	// Delete while the block is still findable in the stash so a terminal can
	// report its backend ID, then drop it from the parked layout.
	if rp := w.RightPanels[blockID]; rp != nil {
		for _, s := range rp.Surfaces {
			if s.SubBlockID != "" {
				delete(stash.Blocks, s.SubBlockID)
			}
		}
	}
	w.host.DeletePaneBlock(blockID)
	delete(stash.Blocks, blockID)
	if len(stash.Blocks) == 0 {
		delete(w.SessionLayouts, stashKey)
	}
}

// pruneParkedSideChatPanes removes parked companion panes and Right Panel side chat
// tabs whose child sessions are no longer live under the parent session, for example
// after archive or delete.
func (w *Controller) PruneParkedSideChatPanes(ownerKey string, stash *kit.SessionPaneLayout) {
	parentID, ok := strings.CutPrefix(ownerKey, "sess:")
	if !ok || stash == nil {
		return
	}
	var rpIDs []string
	for id, block := range stash.Blocks {
		if block != nil && block.Kind == kit.BlockKindRightPanel {
			rpIDs = append(rpIDs, id)
		}
	}
	for _, rpID := range rpIDs {
		rp := w.RightPanels[rpID]
		if rp == nil || len(rp.Surfaces) == 0 {
			continue
		}
		kept := make([]*RightPanelSurface, 0, len(rp.Surfaces))
		prunedAny := false
		for _, s := range rp.Surfaces {
			if s.Kind != RPKindSideChat || s.SubBlockID == "" {
				kept = append(kept, s)
				continue
			}
			sub := stash.Blocks[s.SubBlockID]
			if sub == nil && w.host.Layout() != nil {
				sub = w.host.Layout().Blocks[s.SubBlockID]
			}
			if sub == nil {
				prunedAny = true
				delete(w.RPSubBlockParents, s.SubBlockID)
				w.host.DeletePaneBlock(s.SubBlockID)
				continue
			}
			if sub.SessionID == "" {
				if kit.IsDraftSideChatBlock(sub) && sub.OwnerSessionID == parentID {
					if parent, ok := w.host.FindSession(parentID); ok && parent.ArchivedAt == nil {
						kept = append(kept, s)
						continue
					}
				}
				prunedAny = true
				delete(w.RPSubBlockParents, s.SubBlockID)
				w.host.DeletePaneBlock(s.SubBlockID)
				delete(stash.Blocks, s.SubBlockID)
				if w.host.Layout() != nil {
					delete(w.host.Layout().Blocks, s.SubBlockID)
				}
				continue
			}
			sess, found := w.host.FindSession(sub.SessionID)
			if !found || !sess.IsHiddenChild() || w.host.RootCompanionParentID(sess.ID) != parentID || sess.ArchivedAt != nil {
				prunedAny = true
				delete(w.RPSubBlockParents, s.SubBlockID)
				w.host.DeletePaneBlock(s.SubBlockID)
				delete(stash.Blocks, s.SubBlockID)
				if w.host.Layout() != nil {
					delete(w.host.Layout().Blocks, s.SubBlockID)
				}
				continue
			}
			kept = append(kept, s)
		}
		if !prunedAny {
			continue
		}
		rp.Surfaces = kept
		if len(kept) == 0 {
			rp.ActiveSurfaceID = ""
			w.RemoveStashedPane(ownerKey, stash, rpID)
			continue
		}
		activeFound := false
		for _, s := range kept {
			if s.ID == rp.ActiveSurfaceID {
				activeFound = true
				break
			}
		}
		if !activeFound {
			rp.ActiveSurfaceID = kept[len(kept)-1].ID
		}
	}
	for id, block := range stash.Blocks {
		if block == nil || block.Kind != kit.BlockKindAgentChat || w.RightPanelOwningSubBlock(id) != "" {
			continue
		}
		if w.host.PruneSideChatTabs(block.ID) {
			w.RemoveStashedPane(ownerKey, stash, id)
			continue
		}
		sess, found := w.host.FindSession(block.SessionID)
		if !found || !sess.IsHiddenChild() || w.host.RootCompanionParentID(sess.ID) != parentID || sess.ArchivedAt != nil {
			w.RemoveStashedPane(ownerKey, stash, id)
		}
	}
}

// stashSessionPanesForChatBlock parks the window's split panes for the
// session slot the chat block is leaving. It runs whenever a tab switches
// session or draft, so the incoming session starts from a clean chat pane and
// the outgoing session's splits come back exactly as they were, floats and
// split ratios included.
func (w *Controller) StashSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID, ownerKey string) {
	w.StashOwnedSessionPanesForChatBlock(win, chatBlk, chatSessionID, ownerKey, false)
}

type ownedSessionPaneSet struct {
	tiledLayer    *kit.WindowLayer
	tiledIDs      []string
	ownedIDs      map[string]bool
	ownedTiled    map[string]bool
	singleChatTab bool
}

func (w *Controller) hasSiblingChatInWindowForSession(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID string) bool {
	if chatSessionID == "" {
		return false
	}
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if id == chatBlk.ID {
			continue
		}
		if b := w.host.Layout().Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat && b.SessionID == chatSessionID {
			return true
		}
	}
	return false
}

func (w *Controller) collectOwnedSessionPanes(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID string, companionsOnly bool) ownedSessionPaneSet {
	wl := w.host.Layout()
	res := ownedSessionPaneSet{
		ownedIDs:      make(map[string]bool),
		ownedTiled:    make(map[string]bool),
		singleChatTab: w.CountPrimaryChatBlocksInWindow(win) <= 1,
	}
	for _, l := range win.Layers {
		var ids []string
		kit.CollectLeafBlockIDs(l.Layout, &ids)
		if l.Kind == kit.LayerKindTiled {
			res.tiledLayer = l
			res.tiledIDs = ids
		}
		for _, id := range ids {
			if id == chatBlk.ID {
				continue
			}
			b := wl.Blocks[id]
			if b == nil {
				continue
			}
			owned, isComp := w.BlockBelongsToChatSlot(win, b, chatBlk, chatSessionID, res.singleChatTab)
			if !owned || (companionsOnly && !isComp && !(b.Kind == kit.BlockKindRightPanel && (res.singleChatTab || w.RightPanelHasSideChat(b.ID)))) {
				continue
			}
			res.ownedIDs[id] = true
			if l.Kind == kit.LayerKindTiled {
				res.ownedTiled[id] = true
			}
		}
	}
	return res
}

func (w *Controller) stashOwnedPaneLayoutTrees(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, companionsOnly bool, stash *kit.SessionPaneLayout, owned ownedSessionPaneSet) {
	wl := w.host.Layout()
	if owned.tiledLayer != nil && len(owned.ownedTiled) > 0 {
		treeClone := kit.CloneSplitTree(owned.tiledLayer.Layout)
		for _, id := range owned.tiledIDs {
			if id != chatBlk.ID && !owned.ownedTiled[id] {
				treeClone, _ = kit.RemoveTreeLeaf(treeClone, id)
			}
		}
		if !kit.ReplaceLeafBlockID(treeClone, chatBlk.ID, kit.ChatSlotPlaceholder) && treeClone != nil {
			treeClone = &kit.SplitNode{
				ID:        wl.AllocID("split"),
				Direction: "horizontal",
				Percent:   50,
				First:     &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: kit.ChatSlotPlaceholder},
				Second:    treeClone,
			}
		}
		stash.TiledTree = treeClone

		for tid := range owned.ownedTiled {
			owned.tiledLayer.Layout, _ = kit.RemoveTreeLeaf(owned.tiledLayer.Layout, tid)
		}
		if owned.tiledLayer.Layout == nil {
			baseID := chatBlk.ID
			if companionsOnly {
				baseID = wl.CreateBlock(kit.BlockKindAgentChat).ID
			}
			owned.tiledLayer.Layout = &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: baseID}
		}
	}

	var keptLayers []*kit.WindowLayer
	for _, l := range win.Layers {
		if l.Kind != kit.LayerKindFloating {
			keptLayers = append(keptLayers, l)
			continue
		}
		var fIDs []string
		kit.CollectLeafBlockIDs(l.Layout, &fIDs)
		ownedInLayer := 0
		for _, id := range fIDs {
			if owned.ownedIDs[id] {
				ownedInLayer++
			}
		}
		switch {
		case ownedInLayer == 0:
			keptLayers = append(keptLayers, l)
		case ownedInLayer == len(fIDs):
			stash.FloatingLayers = append(stash.FloatingLayers, l)
		default:
			ownedTree := kit.CloneSplitTree(l.Layout)
			for _, id := range fIDs {
				if !owned.ownedIDs[id] {
					ownedTree, _ = kit.RemoveTreeLeaf(ownedTree, id)
				} else {
					l.Layout, _ = kit.RemoveTreeLeaf(l.Layout, id)
				}
			}
			if ownedTree != nil {
				stash.FloatingLayers = append(stash.FloatingLayers, &kit.WindowLayer{
					ID:        wl.AllocID("float"),
					Kind:      kit.LayerKindFloating,
					Bounds:    l.Bounds,
					Minimized: l.Minimized,
					Layout:    ownedTree,
				})
			}
			if l.Layout != nil {
				keptLayers = append(keptLayers, l)
			}
		}
	}
	win.Layers = keptLayers
}

func (w *Controller) detachAndParkSessionBlock(b *kit.UIBlock) {
	switch b.Kind {
	case kit.BlockKindAgentChat:
		w.host.ParkAndSavePaneDraft(b)
	case kit.BlockKindTerminal:
		// Park the client stream but leave the PTY running in the
		// background, as terminal panes always have.
		w.host.TerminalDetachView(b.ID)
	case kit.BlockKindFilePreview, kit.BlockKindExplorer:
		// A hidden preview gives up its native video player and web
		// view; rendering the pane again opens them back up.
		w.host.DetachPreviewMedia(b.ID)
	}
}

func (w *Controller) detachAndParkRightPanelOwnedBlocks(oid string, stash *kit.SessionPaneLayout) {
	wl := w.host.Layout()
	rp := w.RightPanels[oid]
	if rp == nil {
		return
	}
	for _, s := range rp.Surfaces {
		if s.Kind == RPKindRemoteDesktop {
			w.host.RDPauseIfEmbedded(oid, s.ID)
		}
		if s.SubBlockID == "" {
			continue
		}
		sub := wl.Blocks[s.SubBlockID]
		if sub == nil {
			continue
		}
		w.detachAndParkSessionBlock(sub)
		stash.Blocks[sub.ID] = sub
		delete(wl.Blocks, sub.ID)
	}
}

// Closing a parent parks only its companion panes; independent panes keep their
// current position and backend even when the parent was the last tiled chat.
func (w *Controller) StashOwnedSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, chatSessionID, ownerKey string, companionsOnly bool) {
	if w.host.Layout() == nil || win == nil || chatBlk == nil || ownerKey == "" {
		return
	}
	if w.SessionLayouts == nil {
		w.SessionLayouts = make(map[string]*kit.SessionPaneLayout)
	}
	wl := w.host.Layout()
	// Do not stash if a sibling chat block inside the same window shares this live session.
	if w.hasSiblingChatInWindowForSession(win, chatBlk, chatSessionID) {
		return
	}

	owned := w.collectOwnedSessionPanes(win, chatBlk, chatSessionID, companionsOnly)
	if len(owned.ownedIDs) == 0 {
		if !companionsOnly {
			delete(w.SessionLayouts, ownerKey)
		}
		return
	}

	stash := &kit.SessionPaneLayout{
		Blocks: make(map[string]*kit.UIBlock, len(owned.ownedIDs)),
	}
	w.stashOwnedPaneLayoutTrees(win, chatBlk, companionsOnly, stash, owned)

	for oid := range owned.ownedIDs {
		if win.ZoomedBlockID == oid {
			win.ZoomedBlockID = ""
		}
		if b := wl.Blocks[oid]; b != nil {
			if b.Kind == kit.BlockKindRightPanel {
				w.detachAndParkRightPanelOwnedBlocks(oid, stash)
			} else {
				w.detachAndParkSessionBlock(b)
			}
			stash.Blocks[oid] = b
			delete(wl.Blocks, oid)
		}
	}
	if owned.tiledLayer != nil && owned.tiledLayer.Layout != nil && owned.tiledLayer.Layout.BlockID == chatBlk.ID && win.ZoomedBlockID == chatBlk.ID {
		win.ZoomedBlockID = ""
	}
	if owned.ownedIDs[win.FocusedBlockID] {
		win.FocusedBlockID = chatBlk.ID
	}
	w.SessionLayouts[ownerKey] = stash
}

// restoreSessionPanesForChatBlock puts a session slot's parked panes back into
// the window showing that slot, rebuilding the split tree around the chat
// pane and re-adding any floating layers.
func (w *Controller) RestoreSessionPanesForChatBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, ownerKey string) {
	if w.host.Layout() == nil || win == nil || chatBlk == nil || ownerKey == "" || w.SessionLayouts == nil {
		return
	}
	stash := w.SessionLayouts[ownerKey]
	if stash == nil {
		return
	}
	w.PruneParkedSideChatPanes(ownerKey, stash)
	if len(stash.Blocks) == 0 {
		return
	}
	delete(w.SessionLayouts, ownerKey)
	wl := w.host.Layout()

	for id, blk := range stash.Blocks {
		if blk == nil {
			continue
		}
		w.RebindRestoredPaneOwner(blk, chatBlk)
		wl.Blocks[id] = blk
	}

	if stash.TiledTree != nil {
		var tiledLayer *kit.WindowLayer
		for _, l := range win.Layers {
			if l.Kind == kit.LayerKindTiled {
				tiledLayer = l
				break
			}
		}
		if tiledLayer != nil {
			sub := kit.CloneSplitTree(stash.TiledTree)
			used := make(map[string]struct{})
			kit.CollectSplitNodeIDs(tiledLayer.Layout, used)
			wl.EnsureUniqueSplitTreeIDs(sub, used)
			hasSlot := kit.ReplaceLeafBlockID(sub, kit.ChatSlotPlaceholder, chatBlk.ID)
			if hasSlot {
				if next, ok := kit.ReplaceLeafWithSubtree(tiledLayer.Layout, chatBlk.ID, sub); ok {
					tiledLayer.Layout = next
				} else {
					tiledLayer.Layout = sub
				}
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = sub
			} else {
				tiledLayer.Layout = &kit.SplitNode{
					ID:        wl.AllocID("split"),
					Direction: "horizontal",
					Percent:   50,
					First:     tiledLayer.Layout,
					Second:    sub,
				}
			}
			if win.ZoomedBlockID == chatBlk.ID {
				win.ZoomedBlockID = ""
			}
		}
	}

	if len(stash.FloatingLayers) > 0 {
		usedLayerIDs := make(map[string]struct{}, len(win.Layers))
		for _, l := range win.Layers {
			usedLayerIDs[l.ID] = struct{}{}
		}
		for _, fl := range stash.FloatingLayers {
			if fl == nil {
				continue
			}
			if _, exists := usedLayerIDs[fl.ID]; fl.ID == "" || exists {
				fl.ID = wl.AllocID("float")
			}
			usedLayerIDs[fl.ID] = struct{}{}
			win.Layers = append(win.Layers, fl)
		}
	}
}

// promoteDraftPanesToSession binds all auxiliary panes owned by a draft chat
// pane to the newly created live session ID so they move with it cleanly.
func (w *Controller) PromoteDraftPanesToSession(chatBlk *kit.UIBlock, newSessionID string) {
	if w.host.Layout() == nil || chatBlk == nil || newSessionID == "" {
		return
	}
	win := w.host.Layout().WindowContainingBlock(chatBlk.ID)
	if win == nil {
		win = w.host.Layout().ActiveWindow()
	}
	singleChat := w.CountPrimaryChatBlocksInWindow(win) <= 1
	if win != nil {
		for _, id := range kit.LeafBlockIDsInWindow(win) {
			blk := w.host.Layout().Blocks[id]
			if blk == nil || blk.ID == chatBlk.ID {
				continue
			}
			owned, comp := w.BlockBelongsToChatSlot(win, blk, chatBlk, "", singleChat)
			if !owned || comp {
				continue
			}
			w.SetAuxiliaryBlockOwner(blk, newSessionID, "")
			if blk.Kind == kit.BlockKindTerminal {
				w.host.TerminalUpdateAgentSession(blk.ID, blk.TerminalID, newSessionID)
			}
		}
	}
	prefix := "draft:" + chatBlk.ID + ":"
	activeDraftKey := w.ChatBlockOwnerKey(chatBlk, "", "")
	for k, st := range w.SessionLayouts {
		if !strings.HasPrefix(k, prefix) || st == nil {
			continue
		}
		delete(w.SessionLayouts, k)
		for bid := range st.Blocks {
			w.host.DeletePaneBlock(bid)
		}
	}
	if len(w.HiddenRightPanels) > 0 {
		sessKey := kit.SessionPaneOwnerKey(newSessionID, "", "")
		if activeHidden := w.HiddenRightPanels[activeDraftKey]; activeHidden != nil && activeHidden.Block != nil {
			delete(w.HiddenRightPanels, activeDraftKey)
			w.SetAuxiliaryBlockOwner(activeHidden.Block, newSessionID, "")
			for _, sub := range activeHidden.SubBlocks {
				if sub == nil {
					continue
				}
				w.SetAuxiliaryBlockOwner(sub, newSessionID, "")
				if sub.Kind == kit.BlockKindTerminal {
					w.host.TerminalUpdateAgentSession(sub.ID, sub.TerminalID, newSessionID)
				}
			}
			if prev := w.HiddenRightPanels[sessKey]; prev != nil && prev != activeHidden {
				w.DestroyHiddenRightPanel(sessKey)
			}
			w.HiddenRightPanels[sessKey] = activeHidden
		}
		w.DestroyHiddenRightPanelsForDraftBlock(chatBlk.ID)
	}
	if len(w.ClosedRightPanelTabs) > 0 {
		sessKey := kit.SessionPaneOwnerKey(newSessionID, "", "")
		if activeClosed := w.ClosedRightPanelTabs[activeDraftKey]; len(activeClosed) > 0 {
			delete(w.ClosedRightPanelTabs, activeDraftKey)
			merged := append(w.ClosedRightPanelTabs[sessKey], activeClosed...)
			if len(merged) > MaxClosedRightPanelTabs {
				merged = merged[len(merged)-MaxClosedRightPanelTabs:]
			}
			w.ClosedRightPanelTabs[sessKey] = merged
		}
		w.DestroyClosedRightPanelTabsForDraftBlock(chatBlk.ID)
	}
}

// parkSideChatPanesForClosingBlock parks owned companion splits when a primary
// chat pane closes and clears stale draft owner references on remaining tool panes.
func (w *Controller) ParkSideChatPanesForClosingBlock(blockID string) {
	wl := w.EnsureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	if w.IsCompanionBlock(blk) {
		return
	}
	win := wl.WindowContainingBlock(blockID)
	if blk.SessionID == "" {
		if win != nil {
			for _, id := range kit.LeafBlockIDsInWindow(win) {
				if id == blockID {
					continue
				}
				if other := wl.Blocks[id]; other != nil && kit.FirstNonEmptyString(other.OwnerChatBlockID, other.DraftChatBlockID) == blockID {
					other.OwnerChatBlockID = ""
					if other.Kind == kit.BlockKindTerminal {
						other.DraftChatBlockID = ""
					}
				}
			}
		}
		return
	}
	if win != nil {
		w.StashOwnedSessionPanesForChatBlock(win, blk, blk.SessionID, kit.SessionPaneOwnerKey(blk.SessionID, "", ""), true)
	}
}
