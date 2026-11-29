package main

import (
	"slices"
	"strings"
)

const chatSlotPlaceholder = "__chat_slot__"

// sessionPaneLayout parks the split panes a window showed for one session
// slot while the window displays another session or draft. The chat pane that
// changed session stays in the window; every other split pane travels here and
// comes back when the window returns to that session.
type sessionPaneLayout struct {
	TiledTree      *SplitNode
	FloatingLayers []*WindowLayer
	Blocks         map[string]*UIBlock
}

func isDraftSideChatBlock(blk *UIBlock) bool {
	return blk != nil && blk.Kind == blockKindAgentChat && blk.Companion && blk.SessionID == "" && blk.OwnerSessionID != ""
}

func (a *app) findBlockIncludingHidden(blockID string) *UIBlock {
	if a == nil || blockID == "" {
		return nil
	}
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			return blk
		}
	}
	for _, hidden := range a.paneMaps.hiddenRightPanels {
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
	for _, stash := range a.paneMaps.sessionLayouts {
		if stash != nil && stash.Blocks[blockID] != nil {
			return stash.Blocks[blockID]
		}
	}
	return nil
}

func leafBlockIDsInWindow(win *WorkspaceWindow) []string {
	if win == nil {
		return nil
	}
	var out []string
	for _, l := range win.Layers {
		collectLeafBlockIDs(l.Layout, &out)
	}
	return out
}

func (a *app) closeBlockInWindow(win *WorkspaceWindow, blockID string) {
	if a.layout == nil || win == nil || blockID == "" {
		return
	}
	wl := a.layout
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := removeTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == layerKindTiled {
				chatBlk := wl.createBlock(blockKindAgentChat)
				layer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: chatBlk.ID}
				win.FocusedBlockID = chatBlk.ID
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		} else {
			layer.Layout = next
		}
		if wl.onDeleteBlock != nil {
			wl.onDeleteBlock(blockID)
		}
		delete(wl.Blocks, blockID)
		if win.ZoomedBlockID == blockID {
			win.ZoomedBlockID = ""
		}
		if win.FocusedBlockID == blockID {
			var rem []string
			if next != nil {
				collectLeafBlockIDs(layer.Layout, &rem)
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					if !l.Minimized {
						collectLeafBlockIDs(l.Layout, &rem)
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

// sessionPaneOwnerKey names the session slot whose split panes are parked:
// a live session by ID, or a draft by its chat pane and target project.
func sessionPaneOwnerKey(sessionID, chatBlockID, draftProjectID string) string {
	if sessionID != "" {
		return "sess:" + sessionID
	}
	return "draft:" + chatBlockID + ":" + draftProjectID
}

func (a *app) chatBlockOwnerKey(blk *UIBlock, overrideSessionID, overrideDraftProjID string) string {
	if overrideSessionID != "" {
		return sessionPaneOwnerKey(overrideSessionID, "", "")
	}
	if blk == nil {
		return ""
	}
	projID := overrideDraftProjID
	if projID == "" {
		if pv := a.agent.panes[blk.ID]; pv != nil && pv.targetProjectID != "" {
			projID = pv.targetProjectID
		} else if a.agent.sidebarSearch.selectedProjectID != "" {
			projID = a.agent.sidebarSearch.selectedProjectID
		} else if defProj, ok := a.agentDefaultProject(); ok {
			projID = defProj.ID
		}
	}
	return sessionPaneOwnerKey("", blk.ID, projID)
}

// isCompanionBlock reports whether blk is a child-session companion chat split
// (side chat or subagent) rather than an independent top-level chat pane.
func (a *app) isCompanionBlock(blk *UIBlock) bool {
	if blk == nil || blk.Kind != blockKindAgentChat {
		return false
	}
	if blk.Companion || len(blk.SideChatTabs) > 0 {
		return true
	}
	if a != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
			return true
		}
	}
	return false
}

func (a *app) countPrimaryChatBlocksInWindow(win *WorkspaceWindow) int {
	if a == nil || win == nil || a.layout == nil {
		return 0
	}
	count := 0
	for _, layer := range win.Layers {
		if layer == nil || layer.Minimized {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if b := a.layout.Blocks[id]; b != nil && b.Kind == blockKindAgentChat && !a.isCompanionBlock(b) {
				count++
			}
		}
	}
	return count
}

// blockOwnerSlot returns the normalized owning root session (or draft chat pane)
// for any auxiliary or companion pane, plus whether blk is a companion chat and
// whether blk participates in session-scoped layout ownership.
func (a *app) blockOwnerSlot(blk *UIBlock) (ownerSessionID, ownerChatBlockID string, isCompanion, isAuxiliary bool) {
	if blk == nil {
		return "", "", false, false
	}
	isCompanion = a.isCompanionBlock(blk)
	if blk.Kind == blockKindAgentChat && !isCompanion {
		return "", "", false, false
	}
	ownerSess := firstNonEmptyString(blk.OwnerSessionID, blk.AgentSessionID)
	if isCompanion && ownerSess == "" && a != nil {
		if blk.SessionID != "" {
			if root := a.companion().RootCompanionParentID(blk.SessionID); root != "" && root != blk.SessionID {
				ownerSess = root
			}
		}
		if ownerSess == "" {
			for _, tabID := range blk.SideChatTabs {
				if root := a.companion().RootCompanionParentID(tabID); root != "" && root != tabID {
					ownerSess = root
					break
				}
			}
		}
	}
	if ownerSess != "" && a != nil {
		if root := a.companion().RootCompanionParentID(ownerSess); root != "" {
			ownerSess = root
		}
	}
	ownerDraft := firstNonEmptyString(blk.OwnerChatBlockID, blk.DraftChatBlockID)
	if ownerSess != "" {
		ownerDraft = ""
	}
	return ownerSess, ownerDraft, isCompanion, true
}

func (a *app) setAuxiliaryBlockOwner(blk *UIBlock, ownerSessionID, ownerChatBlockID string) {
	if blk == nil || (blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk)) {
		return
	}
	if ownerSessionID != "" && a != nil {
		if root := a.companion().RootCompanionParentID(ownerSessionID); root != "" {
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
	if blk.Kind == blockKindTerminal {
		blk.AgentSessionID = blk.OwnerSessionID
		blk.DraftChatBlockID = blk.OwnerChatBlockID
	}
}

func (a *app) clearAuxiliaryBlockOwner(blk *UIBlock) {
	if blk == nil {
		return
	}
	blk.OwnerSessionID = ""
	blk.OwnerChatBlockID = ""
	if blk.Kind == blockKindTerminal {
		blk.AgentSessionID = ""
		blk.DraftChatBlockID = ""
	}
}

// bindAuxiliaryBlockOwnerFromAnchor assigns blk to the root session (or draft
// chat pane) owning anchorBlk, falling back to the window's primary chat pane.
func (a *app) bindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk *UIBlock) {
	if blk == nil || (blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk)) {
		return
	}
	curSess, curDraft, _, _ := a.blockOwnerSlot(blk)
	if curSess != "" || curDraft != "" {
		a.setAuxiliaryBlockOwner(blk, curSess, curDraft)
		return
	}
	if anchorBlk == nil && a.layout != nil {
		win := a.layout.windowContainingBlock(blk.ID)
		if win == nil {
			win = a.layout.activeWindow()
		}
		anchorBlk = a.primaryChatBlockInWindow(win)
	}
	if anchorBlk == nil {
		return
	}
	blk.ServerID = serverIDForBlock(anchorBlk)
	if anchorBlk.Kind == blockKindAgentChat && !a.isCompanionBlock(anchorBlk) {
		a.setAuxiliaryBlockOwner(blk, anchorBlk.SessionID, anchorBlk.ID)
		return
	}
	ownerSess, ownerDraft, _, _ := a.blockOwnerSlot(anchorBlk)
	if ownerSess != "" || ownerDraft != "" {
		a.setAuxiliaryBlockOwner(blk, ownerSess, ownerDraft)
		return
	}
	if a.layout != nil {
		if win := a.layout.windowContainingBlock(anchorBlk.ID); win != nil {
			if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
				a.setAuxiliaryBlockOwner(blk, chatBlk.SessionID, chatBlk.ID)
			}
		}
	}
}

// rebindAuxiliaryBlockOwnerFromAnchor updates an existing auxiliary pane's owner
// and server identity when reused from a new anchor block.
func (a *app) rebindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk *UIBlock) {
	if blk == nil || anchorBlk == nil || (blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk)) {
		return
	}
	a.clearAuxiliaryBlockOwner(blk)
	a.bindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk)
}

// owningChatBlockInWindow resolves the primary chat pane in win that owns blk
// without creating or switching workspace windows.
func (a *app) owningChatBlockInWindow(win *WorkspaceWindow, blk *UIBlock) *UIBlock {
	if a == nil || win == nil || blk == nil || a.layout == nil {
		return nil
	}
	if blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk) {
		if a.layout.windowContainingBlock(blk.ID) == win {
			return blk
		}
		return nil
	}
	ownerSess, ownerDraft, _, isAux := a.blockOwnerSlot(blk)
	if !isAux {
		return nil
	}
	if ownerDraft != "" {
		if draft := a.layout.Blocks[ownerDraft]; draft != nil && draft.Kind == blockKindAgentChat &&
			a.layout.windowContainingBlock(draft.ID) == win {
			return draft
		}
	}
	if ownerSess != "" {
		return a.chatBlockForSessionInWindow(win, ownerSess)
	}
	return nil
}

// blockMatchesAnchorOwner reports whether an existing auxiliary pane candidate
// (such as a FilePreview or Explorer) belongs to the same session owner as
// sourceBlockID so single-chat windows reuse one pane while multi-chat windows
// keep per-session panes isolated.
func (a *app) blockMatchesAnchorOwner(candidate *UIBlock, sourceBlockID string, win *WorkspaceWindow) bool {
	if candidate == nil || a == nil {
		return false
	}
	if a.countPrimaryChatBlocksInWindow(win) <= 1 {
		return true
	}
	wl := a.ensureLayout()
	var anchor *UIBlock
	if sourceBlockID != "" {
		anchor = wl.Blocks[sourceBlockID]
	}
	if anchor == nil && win != nil {
		anchor = wl.Blocks[win.FocusedBlockID]
	}
	if anchor == nil {
		anchor = a.primaryChatBlockInWindow(win)
	}
	var wantSess, wantDraft string
	if anchor != nil {
		if anchor.Kind == blockKindAgentChat && !a.isCompanionBlock(anchor) {
			if anchor.SessionID != "" {
				wantSess = a.companion().RootCompanionParentID(anchor.SessionID)
			} else {
				wantDraft = anchor.ID
			}
		} else {
			wantSess, wantDraft, _, _ = a.blockOwnerSlot(anchor)
		}
	}
	candSess, candDraft, _, _ := a.blockOwnerSlot(candidate)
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
func (a *app) blockBelongsToChatSlot(win *WorkspaceWindow, blk, chatBlk *UIBlock, chatSessionID string, singleChatTab bool) (owned bool, isCompanion bool) {
	ownerSess, ownerDraft, comp, isAux := a.blockOwnerSlot(blk)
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

func (a *app) rebindRestoredPaneOwner(blk, chatBlk *UIBlock) {
	if blk == nil || chatBlk == nil {
		return
	}
	a.setAuxiliaryBlockOwner(blk, chatBlk.SessionID, chatBlk.ID)
	if blk.Kind == blockKindAgentChat && a.isCompanionBlock(blk) {
		blk.Companion = true
	}
}

// removeStashedPane drops a parked pane from its session layout, closing any
// backend the pane owns (a terminal PTY, preview state, chat pane view).
func (a *app) removeStashedPane(stashKey string, stash *sessionPaneLayout, blockID string) {
	if stash == nil || blockID == "" {
		return
	}
	if stash.TiledTree != nil {
		next, removed := removeTreeLeaf(stash.TiledTree, blockID)
		if removed {
			if next != nil && next.BlockID == chatSlotPlaceholder {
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
		next, _ := removeTreeLeaf(fl.Layout, blockID)
		if next != nil {
			fl.Layout = next
			kept = append(kept, fl)
		}
	}
	stash.FloatingLayers = kept
	// Delete while the block is still findable in the stash so a terminal can
	// report its backend ID, then drop it from the parked layout.
	if rp := a.paneMaps.rightPanels[blockID]; rp != nil {
		for _, s := range rp.surfaces {
			if s.SubBlockID != "" {
				delete(stash.Blocks, s.SubBlockID)
			}
		}
	}
	a.deletePaneBlock(blockID)
	delete(stash.Blocks, blockID)
	if len(stash.Blocks) == 0 {
		delete(a.paneMaps.sessionLayouts, stashKey)
	}
}

// pruneParkedSideChatPanes removes parked companion panes and Right Panel side chat
// tabs whose child sessions are no longer live under the parent session, for example
// after archive or delete.
func (a *app) pruneParkedSideChatPanes(ownerKey string, stash *sessionPaneLayout) {
	parentID, ok := strings.CutPrefix(ownerKey, "sess:")
	if !ok || stash == nil {
		return
	}
	var rpIDs []string
	for id, block := range stash.Blocks {
		if block != nil && block.Kind == blockKindRightPanel {
			rpIDs = append(rpIDs, id)
		}
	}
	for _, rpID := range rpIDs {
		rp := a.paneMaps.rightPanels[rpID]
		if rp == nil || len(rp.surfaces) == 0 {
			continue
		}
		kept := make([]*rightPanelSurface, 0, len(rp.surfaces))
		prunedAny := false
		for _, s := range rp.surfaces {
			if s.Kind != rpKindSideChat || s.SubBlockID == "" {
				kept = append(kept, s)
				continue
			}
			sub := stash.Blocks[s.SubBlockID]
			if sub == nil && a.layout != nil {
				sub = a.layout.Blocks[s.SubBlockID]
			}
			if sub == nil {
				prunedAny = true
				delete(a.paneMaps.rpSubBlockParents, s.SubBlockID)
				a.deletePaneBlock(s.SubBlockID)
				continue
			}
			if sub.SessionID == "" {
				if isDraftSideChatBlock(sub) && sub.OwnerSessionID == parentID {
					if parent, ok := a.agentFindSession(parentID); ok && parent.ArchivedAt == nil {
						kept = append(kept, s)
						continue
					}
				}
				prunedAny = true
				delete(a.paneMaps.rpSubBlockParents, s.SubBlockID)
				a.deletePaneBlock(s.SubBlockID)
				delete(stash.Blocks, s.SubBlockID)
				if a.layout != nil {
					delete(a.layout.Blocks, s.SubBlockID)
				}
				continue
			}
			sess, found := a.agentFindSession(sub.SessionID)
			if !found || !sess.IsHiddenChild() || a.companion().RootCompanionParentID(sess.ID) != parentID || sess.ArchivedAt != nil {
				prunedAny = true
				delete(a.paneMaps.rpSubBlockParents, s.SubBlockID)
				a.deletePaneBlock(s.SubBlockID)
				delete(stash.Blocks, s.SubBlockID)
				if a.layout != nil {
					delete(a.layout.Blocks, s.SubBlockID)
				}
				continue
			}
			kept = append(kept, s)
		}
		if !prunedAny {
			continue
		}
		rp.surfaces = kept
		if len(kept) == 0 {
			rp.activeSurfaceID = ""
			a.removeStashedPane(ownerKey, stash, rpID)
			continue
		}
		activeFound := false
		for _, s := range kept {
			if s.ID == rp.activeSurfaceID {
				activeFound = true
				break
			}
		}
		if !activeFound {
			rp.activeSurfaceID = kept[len(kept)-1].ID
		}
	}
	for id, block := range stash.Blocks {
		if block == nil || block.Kind != blockKindAgentChat || a.rightPanelOwningSubBlock(id) != "" {
			continue
		}
		if a.companion().PruneSideChatTabs(block.ID) {
			a.removeStashedPane(ownerKey, stash, id)
			continue
		}
		sess, found := a.agentFindSession(block.SessionID)
		if !found || !sess.IsHiddenChild() || a.companion().RootCompanionParentID(sess.ID) != parentID || sess.ArchivedAt != nil {
			a.removeStashedPane(ownerKey, stash, id)
		}
	}
}

// stashSessionPanesForChatBlock parks the window's split panes for the
// session slot the chat block is leaving. It runs whenever a tab switches
// session or draft, so the incoming session starts from a clean chat pane and
// the outgoing session's splits come back exactly as they were, floats and
// split ratios included.
func (a *app) stashSessionPanesForChatBlock(win *WorkspaceWindow, chatBlk *UIBlock, chatSessionID, ownerKey string) {
	a.stashOwnedSessionPanesForChatBlock(win, chatBlk, chatSessionID, ownerKey, false)
}

type ownedSessionPaneSet struct {
	tiledLayer    *WindowLayer
	tiledIDs      []string
	ownedIDs      map[string]bool
	ownedTiled    map[string]bool
	singleChatTab bool
}

func (a *app) hasSiblingChatInWindowForSession(win *WorkspaceWindow, chatBlk *UIBlock, chatSessionID string) bool {
	if chatSessionID == "" {
		return false
	}
	for _, id := range leafBlockIDsInWindow(win) {
		if id == chatBlk.ID {
			continue
		}
		if b := a.layout.Blocks[id]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == chatSessionID {
			return true
		}
	}
	return false
}

func (a *app) collectOwnedSessionPanes(win *WorkspaceWindow, chatBlk *UIBlock, chatSessionID string, companionsOnly bool) ownedSessionPaneSet {
	wl := a.layout
	res := ownedSessionPaneSet{
		ownedIDs:      make(map[string]bool),
		ownedTiled:    make(map[string]bool),
		singleChatTab: a.countPrimaryChatBlocksInWindow(win) <= 1,
	}
	for _, l := range win.Layers {
		var ids []string
		collectLeafBlockIDs(l.Layout, &ids)
		if l.Kind == layerKindTiled {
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
			owned, isComp := a.blockBelongsToChatSlot(win, b, chatBlk, chatSessionID, res.singleChatTab)
			if !owned || (companionsOnly && !isComp && !(b.Kind == blockKindRightPanel && (res.singleChatTab || a.rightPanelHasSideChat(b.ID)))) {
				continue
			}
			res.ownedIDs[id] = true
			if l.Kind == layerKindTiled {
				res.ownedTiled[id] = true
			}
		}
	}
	return res
}

func (a *app) stashOwnedPaneLayoutTrees(win *WorkspaceWindow, chatBlk *UIBlock, companionsOnly bool, stash *sessionPaneLayout, owned ownedSessionPaneSet) {
	wl := a.layout
	if owned.tiledLayer != nil && len(owned.ownedTiled) > 0 {
		treeClone := cloneSplitTree(owned.tiledLayer.Layout)
		for _, id := range owned.tiledIDs {
			if id != chatBlk.ID && !owned.ownedTiled[id] {
				treeClone, _ = removeTreeLeaf(treeClone, id)
			}
		}
		if !replaceLeafBlockID(treeClone, chatBlk.ID, chatSlotPlaceholder) && treeClone != nil {
			treeClone = &SplitNode{
				ID:        wl.allocID("split"),
				Direction: "horizontal",
				Percent:   50,
				First:     &SplitNode{ID: wl.allocID("leaf"), BlockID: chatSlotPlaceholder},
				Second:    treeClone,
			}
		}
		stash.TiledTree = treeClone

		for tid := range owned.ownedTiled {
			owned.tiledLayer.Layout, _ = removeTreeLeaf(owned.tiledLayer.Layout, tid)
		}
		if owned.tiledLayer.Layout == nil {
			baseID := chatBlk.ID
			if companionsOnly {
				baseID = wl.createBlock(blockKindAgentChat).ID
			}
			owned.tiledLayer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: baseID}
		}
	}

	var keptLayers []*WindowLayer
	for _, l := range win.Layers {
		if l.Kind != layerKindFloating {
			keptLayers = append(keptLayers, l)
			continue
		}
		var fIDs []string
		collectLeafBlockIDs(l.Layout, &fIDs)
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
			ownedTree := cloneSplitTree(l.Layout)
			for _, id := range fIDs {
				if !owned.ownedIDs[id] {
					ownedTree, _ = removeTreeLeaf(ownedTree, id)
				} else {
					l.Layout, _ = removeTreeLeaf(l.Layout, id)
				}
			}
			if ownedTree != nil {
				stash.FloatingLayers = append(stash.FloatingLayers, &WindowLayer{
					ID:        wl.allocID("float"),
					Kind:      layerKindFloating,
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

func (a *app) detachAndParkSessionBlock(b *UIBlock) {
	switch b.Kind {
	case blockKindAgentChat:
		if pv := a.agent.panes[b.ID]; pv != nil {
			if b.SessionID != "" {
				applyAgentPaneDraftToSession(a.agent.ensureSessionView(b.SessionID), pv)
			}
			a.savePersistedPaneDraft(b, pv, "")
		}
	case blockKindTerminal:
		// Park the client stream but leave the PTY running in the
		// background, as terminal panes always have.
		a.term.DetachView(b.ID)
	case blockKindFilePreview:
		// A hidden preview gives up its native video player and web
		// view; rendering the pane again opens them back up.
		a.explorer().DetachPreviewMedia(b.ID)
	}
}

func (a *app) detachAndParkRightPanelOwnedBlocks(oid string, stash *sessionPaneLayout) {
	wl := a.layout
	rp := a.paneMaps.rightPanels[oid]
	if rp == nil {
		return
	}
	for _, s := range rp.surfaces {
		if s.Kind == rpKindRemoteDesktop {
			a.remoteDesktop().PauseIfEmbedded(oid, s.ID)
		}
		if s.SubBlockID == "" {
			continue
		}
		sub := wl.Blocks[s.SubBlockID]
		if sub == nil {
			continue
		}
		a.detachAndParkSessionBlock(sub)
		stash.Blocks[sub.ID] = sub
		delete(wl.Blocks, sub.ID)
	}
}

// Closing a parent parks only its companion panes; independent panes keep their
// current position and backend even when the parent was the last tiled chat.
func (a *app) stashOwnedSessionPanesForChatBlock(win *WorkspaceWindow, chatBlk *UIBlock, chatSessionID, ownerKey string, companionsOnly bool) {
	if a.layout == nil || win == nil || chatBlk == nil || ownerKey == "" {
		return
	}
	if a.paneMaps.sessionLayouts == nil {
		a.paneMaps.sessionLayouts = make(map[string]*sessionPaneLayout)
	}
	wl := a.layout
	// Do not stash if a sibling chat block inside the same window shares this live session.
	if a.hasSiblingChatInWindowForSession(win, chatBlk, chatSessionID) {
		return
	}

	owned := a.collectOwnedSessionPanes(win, chatBlk, chatSessionID, companionsOnly)
	if len(owned.ownedIDs) == 0 {
		if !companionsOnly {
			delete(a.paneMaps.sessionLayouts, ownerKey)
		}
		return
	}

	stash := &sessionPaneLayout{
		Blocks: make(map[string]*UIBlock, len(owned.ownedIDs)),
	}
	a.stashOwnedPaneLayoutTrees(win, chatBlk, companionsOnly, stash, owned)

	for oid := range owned.ownedIDs {
		if win.ZoomedBlockID == oid {
			win.ZoomedBlockID = ""
		}
		if b := wl.Blocks[oid]; b != nil {
			if b.Kind == blockKindRightPanel {
				a.detachAndParkRightPanelOwnedBlocks(oid, stash)
			} else {
				a.detachAndParkSessionBlock(b)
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
	a.paneMaps.sessionLayouts[ownerKey] = stash
}

// restoreSessionPanesForChatBlock puts a session slot's parked panes back into
// the window showing that slot, rebuilding the split tree around the chat
// pane and re-adding any floating layers.
func (a *app) restoreSessionPanesForChatBlock(win *WorkspaceWindow, chatBlk *UIBlock, ownerKey string) {
	if a.layout == nil || win == nil || chatBlk == nil || ownerKey == "" || a.paneMaps.sessionLayouts == nil {
		return
	}
	stash := a.paneMaps.sessionLayouts[ownerKey]
	if stash == nil {
		return
	}
	a.pruneParkedSideChatPanes(ownerKey, stash)
	if len(stash.Blocks) == 0 {
		return
	}
	delete(a.paneMaps.sessionLayouts, ownerKey)
	wl := a.layout

	for id, blk := range stash.Blocks {
		if blk == nil {
			continue
		}
		a.rebindRestoredPaneOwner(blk, chatBlk)
		wl.Blocks[id] = blk
	}

	if stash.TiledTree != nil {
		var tiledLayer *WindowLayer
		for _, l := range win.Layers {
			if l.Kind == layerKindTiled {
				tiledLayer = l
				break
			}
		}
		if tiledLayer != nil {
			sub := cloneSplitTree(stash.TiledTree)
			used := make(map[string]struct{})
			collectSplitNodeIDs(tiledLayer.Layout, used)
			wl.ensureUniqueSplitTreeIDs(sub, used)
			hasSlot := replaceLeafBlockID(sub, chatSlotPlaceholder, chatBlk.ID)
			if hasSlot {
				if next, ok := replaceLeafWithSubtree(tiledLayer.Layout, chatBlk.ID, sub); ok {
					tiledLayer.Layout = next
				} else {
					tiledLayer.Layout = sub
				}
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = sub
			} else {
				tiledLayer.Layout = &SplitNode{
					ID:        wl.allocID("split"),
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
				fl.ID = wl.allocID("float")
			}
			usedLayerIDs[fl.ID] = struct{}{}
			win.Layers = append(win.Layers, fl)
		}
	}
}

// promoteDraftPanesToSession binds all auxiliary panes owned by a draft chat
// pane to the newly created live session ID so they move with it cleanly.
func (a *app) promoteDraftPanesToSession(chatBlk *UIBlock, newSessionID string) {
	if a.layout == nil || chatBlk == nil || newSessionID == "" {
		return
	}
	win := a.layout.windowContainingBlock(chatBlk.ID)
	if win == nil {
		win = a.layout.activeWindow()
	}
	singleChat := a.countPrimaryChatBlocksInWindow(win) <= 1
	if win != nil {
		for _, id := range leafBlockIDsInWindow(win) {
			blk := a.layout.Blocks[id]
			if blk == nil || blk.ID == chatBlk.ID {
				continue
			}
			owned, comp := a.blockBelongsToChatSlot(win, blk, chatBlk, "", singleChat)
			if !owned || comp {
				continue
			}
			a.setAuxiliaryBlockOwner(blk, newSessionID, "")
			if blk.Kind == blockKindTerminal {
				a.term.UpdateAgentSession(blk.ID, blk.TerminalID, newSessionID)
			}
		}
	}
	prefix := "draft:" + chatBlk.ID + ":"
	activeDraftKey := a.chatBlockOwnerKey(chatBlk, "", "")
	for k, st := range a.paneMaps.sessionLayouts {
		if !strings.HasPrefix(k, prefix) || st == nil {
			continue
		}
		delete(a.paneMaps.sessionLayouts, k)
		for bid := range st.Blocks {
			a.deletePaneBlock(bid)
		}
	}
	if len(a.paneMaps.hiddenRightPanels) > 0 {
		sessKey := sessionPaneOwnerKey(newSessionID, "", "")
		if activeHidden := a.paneMaps.hiddenRightPanels[activeDraftKey]; activeHidden != nil && activeHidden.Block != nil {
			delete(a.paneMaps.hiddenRightPanels, activeDraftKey)
			a.setAuxiliaryBlockOwner(activeHidden.Block, newSessionID, "")
			for _, sub := range activeHidden.SubBlocks {
				if sub == nil {
					continue
				}
				a.setAuxiliaryBlockOwner(sub, newSessionID, "")
				if sub.Kind == blockKindTerminal {
					a.term.UpdateAgentSession(sub.ID, sub.TerminalID, newSessionID)
				}
			}
			if prev := a.paneMaps.hiddenRightPanels[sessKey]; prev != nil && prev != activeHidden {
				a.destroyHiddenRightPanel(sessKey)
			}
			a.paneMaps.hiddenRightPanels[sessKey] = activeHidden
		}
		a.destroyHiddenRightPanelsForDraftBlock(chatBlk.ID)
	}
	if len(a.paneMaps.closedRightPanelTabs) > 0 {
		sessKey := sessionPaneOwnerKey(newSessionID, "", "")
		if activeClosed := a.paneMaps.closedRightPanelTabs[activeDraftKey]; len(activeClosed) > 0 {
			delete(a.paneMaps.closedRightPanelTabs, activeDraftKey)
			merged := append(a.paneMaps.closedRightPanelTabs[sessKey], activeClosed...)
			if len(merged) > maxClosedRightPanelTabs {
				merged = merged[len(merged)-maxClosedRightPanelTabs:]
			}
			a.paneMaps.closedRightPanelTabs[sessKey] = merged
		}
		a.destroyClosedRightPanelTabsForDraftBlock(chatBlk.ID)
	}
}

// parkSideChatPanesForClosingBlock parks owned companion splits when a primary
// chat pane closes and clears stale draft owner references on remaining tool panes.
func (a *app) parkSideChatPanesForClosingBlock(blockID string) {
	wl := a.ensureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if a.isCompanionBlock(blk) {
		return
	}
	win := wl.windowContainingBlock(blockID)
	if blk.SessionID == "" {
		if win != nil {
			for _, id := range leafBlockIDsInWindow(win) {
				if id == blockID {
					continue
				}
				if other := wl.Blocks[id]; other != nil && firstNonEmptyString(other.OwnerChatBlockID, other.DraftChatBlockID) == blockID {
					other.OwnerChatBlockID = ""
					if other.Kind == blockKindTerminal {
						other.DraftChatBlockID = ""
					}
				}
			}
		}
		return
	}
	if win != nil {
		a.stashOwnedSessionPanesForChatBlock(win, blk, blk.SessionID, sessionPaneOwnerKey(blk.SessionID, "", ""), true)
	}
}
