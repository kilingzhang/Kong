package workspace

import (
	"kong/internal/ui/kit"
	"slices"
	"strings"
)

func NewRightPanelPane() *RightPanelPane {
	return &RightPanelPane{
		AddMenuHighlightIdx: -1,
		HighlightIdx:        -1,
	}
}

func (w *Controller) EnsureRightPanelPane(blockID string) *RightPanelPane {
	if w.RightPanels == nil {
		w.RightPanels = make(map[string]*RightPanelPane)
	}
	rp := w.RightPanels[blockID]
	if rp == nil {
		rp = NewRightPanelPane()
		w.RightPanels[blockID] = rp
	}
	return rp
}

func (w *Controller) DestroyRightPanelSurfaceResources(rpBlockID string, s *RightPanelSurface) {
	if w == nil || s == nil {
		return
	}
	if s.Kind == RPKindRemoteDesktop {
		w.host.RDCloseIfEmbedded(rpBlockID, s.ID, true)
	}
	w.host.SimDevDetachView(&s.DevView)
	w.host.BrowserDestroyPage(s.Page)
	if s.SubBlockID != "" {
		subID := s.SubBlockID
		delete(w.RPSubBlockParents, subID)
		var subBlk *kit.UIBlock
		if wl := w.host.Layout(); wl != nil {
			subBlk = wl.Blocks[subID]
		}
		if subBlk == nil {
			for _, hidden := range w.HiddenRightPanels {
				if hidden != nil && hidden.SubBlocks[subID] != nil {
					subBlk = hidden.SubBlocks[subID]
					break
				}
			}
		}
		if subBlk != nil && subBlk.Kind == kit.BlockKindWireInspector {
			w.host.CloseWireInspectorBlock(subBlk)
		}
		w.host.DeletePaneBlock(subID)
		if wl := w.host.Layout(); wl != nil {
			delete(wl.Blocks, subID)
		}
		for _, hidden := range w.HiddenRightPanels {
			if hidden != nil {
				delete(hidden.SubBlocks, subID)
			}
		}
		s.SubBlockID = ""
	}
}

func (w *Controller) DestroyRightPanelPane(blockID string) {
	if w == nil || blockID == "" {
		return
	}
	rp := w.RightPanels[blockID]
	if rp != nil {
		for _, s := range rp.Surfaces {
			w.DestroyRightPanelSurfaceResources(blockID, s)
		}
	}
	w.host.DestroyPanelSelection(blockID)
	delete(w.RightPanels, blockID)
}

func (w *Controller) RightPanelOwningSubBlock(subBlockID string) string {
	if w == nil || subBlockID == "" || w.RPSubBlockParents == nil {
		return ""
	}
	return w.RPSubBlockParents[subBlockID]
}

func (w *Controller) RegisterRightPanelSubBlock(rpBlockID string, kind string, ownerChat *kit.UIBlock) *kit.UIBlock {
	wl := w.EnsureLayout()
	subBlk := wl.CreateBlock(kind)
	rpBlk := wl.Blocks[rpBlockID]
	if ownerChat != nil {
		sid, _, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		subBlk.ServerID = sid
		if hasProj {
			subBlk.ProjectID = proj.ID
		}
		w.BindAuxiliaryBlockOwnerFromAnchor(subBlk, ownerChat)
	}
	if rpBlk != nil {
		if subBlk.ServerID == "" || ownerChat == nil {
			subBlk.ServerID = kit.ServerIDForBlock(rpBlk)
		}
		if subBlk.ProjectID == "" && rpBlk.ProjectID != "" {
			subBlk.ProjectID = rpBlk.ProjectID
		}
		if rpBlk.WorkbenchKey != "" {
			subBlk.WorkbenchKey = rpBlk.WorkbenchKey
			subBlk.WorkbenchMode = rpBlk.WorkbenchMode
			if kind != kit.BlockKindAgentChat && subBlk.ExplorerRoot == "" && rpBlk.ExplorerRoot != "" {
				subBlk.ExplorerRoot = rpBlk.ExplorerRoot
			}
		}
	}
	if w.RPSubBlockParents == nil {
		w.RPSubBlockParents = make(map[string]string)
	}
	w.RPSubBlockParents[subBlk.ID] = rpBlockID
	return subBlk
}

// ActiveRightPanelSubBlock returns the block behind a Right Panel's active tab.
func (w *Controller) ActiveRightPanelSubBlock(rpBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil || rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel || w.host.Layout() == nil {
		return nil
	}
	rp := w.RightPanels[rpBlk.ID]
	if rp == nil || rp.ActiveSurfaceID == "" {
		return nil
	}
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID && s.SubBlockID != "" {
			return w.host.Layout().Blocks[s.SubBlockID]
		}
	}
	return nil
}

// ActiveRightPanelSideChatBlock returns the block of the chat a Right Panel
// shows: a side chat, or a chat beside the Tasks page.
func (w *Controller) ActiveRightPanelSideChatBlock(rpBlk *kit.UIBlock) *kit.UIBlock {
	if sub := w.ActiveRightPanelSubBlock(rpBlk); sub != nil && sub.Kind == kit.BlockKindAgentChat {
		return sub
	}
	return nil
}

// ActiveRightPanelBrowserPage returns the page of a Right Panel's active
// browser tab, or nil when another kind of tab is active.
func (w *Controller) ActiveRightPanelBrowserPage(rpBlk *kit.UIBlock) any {
	if w == nil || rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
		return nil
	}
	rp := w.RightPanels[rpBlk.ID]
	if rp == nil || rp.ActiveSurfaceID == "" {
		return nil
	}
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID && s.Kind == RPKindBrowser {
			return s.Page
		}
	}
	return nil
}

func (w *Controller) RightPanelHasSideChat(rpBlockID string) bool {
	if w == nil || rpBlockID == "" {
		return false
	}
	rp := w.RightPanels[rpBlockID]
	if rp == nil {
		return false
	}
	for _, s := range rp.Surfaces {
		if s.Kind == RPKindSideChat {
			return true
		}
	}
	return false
}

func (w *Controller) FindRightPanelSideChat(sideChatID string) (*kit.WorkspaceWindow, *kit.UIBlock, *RightPanelPane, *RightPanelSurface, *kit.UIBlock) {
	if w == nil || sideChatID == "" || w.host.Layout() == nil {
		return nil, nil, nil, nil, nil
	}
	wl := w.host.Layout()
	for _, win := range wl.Windows {
		for _, id := range kit.LeafBlockIDsInWindow(win) {
			rpBlk := wl.Blocks[id]
			if rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
				continue
			}
			rp := w.RightPanels[rpBlk.ID]
			if rp == nil {
				continue
			}
			for _, s := range rp.Surfaces {
				if s.Kind != RPKindSideChat || s.SubBlockID == "" {
					continue
				}
				if sub := wl.Blocks[s.SubBlockID]; sub != nil && sub.SessionID == sideChatID {
					return win, rpBlk, rp, s, sub
				}
			}
		}
	}
	return nil, nil, nil, nil, nil
}

// PruneStaleRightPanelSideChats closes the tabs of chats that are gone.
func (w *Controller) PruneStaleRightPanelSideChats() {
	if w == nil || w.host.Layout() == nil || len(w.RightPanels) == 0 {
		return
	}
	wl := w.host.Layout()
	for _, win := range wl.Windows {
		for _, id := range kit.LeafBlockIDsInWindow(win) {
			rpBlk := wl.Blocks[id]
			if rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
				continue
			}
			rp := w.RightPanels[rpBlk.ID]
			if rp == nil || len(rp.Surfaces) == 0 {
				continue
			}
			var stale []string
			for _, s := range rp.Surfaces {
				if s.Kind != RPKindSideChat && s.Kind != RPKindChat || s.SubBlockID == "" {
					continue
				}
				sub := wl.Blocks[s.SubBlockID]
				if sub == nil {
					continue
				}
				if s.Kind == RPKindChat && sub.SessionID == "" {
					continue // a new chat
				}
				if s.Kind == RPKindChat {
					if sess, ok := w.host.FindSession(sub.SessionID); !ok || sess.ArchivedAt != nil {
						stale = append(stale, s.ID)
					}
					continue
				}
				if sub.SessionID == "" {
					if kit.IsDraftSideChatBlock(sub) {
						parent, ok := w.host.FindSession(sub.OwnerSessionID)
						if !ok || parent.ArchivedAt != nil {
							stale = append(stale, s.ID)
						}
					}
					continue
				}
				sess, ok := w.host.FindSession(sub.SessionID)
				if !ok || sess.ArchivedAt != nil || !sess.IsSideChat() {
					stale = append(stale, s.ID)
				}
			}
			if len(stale) == 0 {
				continue
			}
			for _, surfID := range stale {
				w.CloseRightPanelSurfaceInternal(rpBlk.ID, rp, surfID, false)
			}
		}
	}
	w.pruneHiddenRightPanels()
}

func (w *Controller) rightPanelHiddenOwnerKey(win *kit.WorkspaceWindow, rpBlk, anchorBlk *kit.UIBlock) string {
	if anchorBlk == nil && rpBlk != nil && win != nil {
		anchorBlk = w.OwningChatBlockInWindow(win, rpBlk)
		if anchorBlk == nil {
			anchorBlk = w.host.PrimaryChatBlockInWindow(win)
		}
	}
	if anchorBlk != nil {
		sessID := anchorBlk.SessionID
		if sessID != "" {
			if root := w.host.RootCompanionParentID(sessID); root != "" {
				sessID = root
			}
		}
		return w.ChatBlockOwnerKey(anchorBlk, sessID, "")
	}
	if rpBlk != nil {
		ownerSess, ownerDraft, _, _ := w.BlockOwnerSlot(rpBlk)
		if ownerSess != "" {
			return kit.SessionPaneOwnerKey(ownerSess, "", "")
		}
		if ownerDraft != "" {
			return kit.SessionPaneOwnerKey("", ownerDraft, "")
		}
		return "rp:" + rpBlk.ID
	}
	return ""
}

func (w *Controller) HiddenRightPanelTabCount(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) int {
	if w == nil || win == nil || chatBlk == nil || len(w.HiddenRightPanels) == 0 {
		return 0
	}
	ownerKey := w.rightPanelHiddenOwnerKey(win, nil, chatBlk)
	if ownerKey == "" {
		return 0
	}
	hidden := w.HiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return 0
	}
	rp := w.RightPanels[hidden.Block.ID]
	if rp == nil {
		return 0
	}
	return len(rp.Surfaces)
}

func (w *Controller) DestroyHiddenRightPanel(ownerKey string) {
	if w == nil || ownerKey == "" || w.HiddenRightPanels == nil {
		return
	}
	hidden := w.HiddenRightPanels[ownerKey]
	if hidden == nil {
		return
	}
	delete(w.HiddenRightPanels, ownerKey)
	if hidden.Block == nil {
		return
	}
	wl := w.host.Layout()
	for subID, sub := range hidden.SubBlocks {
		if wl != nil && sub != nil && wl.Blocks[subID] == nil {
			wl.Blocks[subID] = sub
		}
	}
	w.host.DeletePaneBlock(hidden.Block.ID)
	for subID := range hidden.SubBlocks {
		delete(w.RPSubBlockParents, subID)
		w.host.DeletePaneBlock(subID)
		if wl != nil {
			delete(wl.Blocks, subID)
		}
	}
}

func (w *Controller) DestroyHiddenRightPanelsForDraftBlock(chatBlockID string) {
	if w == nil || chatBlockID == "" || len(w.HiddenRightPanels) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	var keys []string
	for k := range w.HiddenRightPanels {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		w.DestroyHiddenRightPanel(k)
	}
}

func (w *Controller) pruneHiddenRightPanel(ownerKey string) {
	if w == nil || ownerKey == "" || w.HiddenRightPanels == nil {
		return
	}
	hidden := w.HiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		delete(w.HiddenRightPanels, ownerKey)
		return
	}
	if parentID, ok := strings.CutPrefix(ownerKey, "sess:"); ok && parentID != "" {
		if _, exists := w.host.FindSession(parentID); !exists {
			w.DestroyHiddenRightPanel(ownerKey)
			return
		}
	}
	rp := w.RightPanels[hidden.Block.ID]
	if rp == nil || len(rp.Surfaces) == 0 {
		w.DestroyHiddenRightPanel(ownerKey)
		return
	}
	parentID, hasParent := strings.CutPrefix(ownerKey, "sess:")
	var stale []string
	for _, s := range rp.Surfaces {
		if s.Kind != RPKindSideChat || s.SubBlockID == "" {
			continue
		}
		sub := hidden.SubBlocks[s.SubBlockID]
		if sub == nil && w.host.Layout() != nil {
			sub = w.host.Layout().Blocks[s.SubBlockID]
		}
		if sub == nil {
			stale = append(stale, s.ID)
			continue
		}
		if sub.SessionID == "" {
			if !kit.IsDraftSideChatBlock(sub) {
				stale = append(stale, s.ID)
				continue
			}
			parent, found := w.host.FindSession(sub.OwnerSessionID)
			if !found || parent.ArchivedAt != nil || (hasParent && parentID != "" && sub.OwnerSessionID != parentID) {
				stale = append(stale, s.ID)
			}
			continue
		}
		sess, found := w.host.FindSession(sub.SessionID)
		if !found || sess.ArchivedAt != nil || !sess.IsSideChat() || (hasParent && parentID != "" && w.host.RootCompanionParentID(sess.ID) != parentID) {
			stale = append(stale, s.ID)
		}
	}
	for _, surfID := range stale {
		w.CloseRightPanelSurfaceInternal(hidden.Block.ID, rp, surfID, false)
	}
}

func (w *Controller) pruneHiddenRightPanels() {
	if w == nil || len(w.HiddenRightPanels) == 0 {
		return
	}
	keys := make([]string, 0, len(w.HiddenRightPanels))
	for k := range w.HiddenRightPanels {
		keys = append(keys, k)
	}
	for _, k := range keys {
		w.pruneHiddenRightPanel(k)
	}
}

func (w *Controller) parkRightPanelSurfaces(wl *kit.WorkspaceLayout, rpID string, store map[string]*kit.UIBlock) {
	if w == nil || wl == nil || rpID == "" {
		return
	}
	rp := w.RightPanels[rpID]
	if rp == nil {
		return
	}
	for _, s := range rp.Surfaces {
		if s.Kind == RPKindRemoteDesktop {
			w.host.RDPauseIfEmbedded(rpID, s.ID)
		}
		if s.Kind == RPKindDevice {
			w.host.SimDevPauseView(s.DevView)
		}
		if s.SubBlockID == "" {
			continue
		}
		sub := wl.Blocks[s.SubBlockID]
		if sub == nil {
			continue
		}
		w.detachAndParkSessionBlock(sub)
		if sub.Kind == kit.BlockKindWireInspector {
			w.host.CloseWireInspectorBlock(sub)
		}
		if store != nil {
			store[sub.ID] = sub
		}
		delete(wl.Blocks, sub.ID)
	}
}

func (w *Controller) hideRightPanelBlock(win *kit.WorkspaceWindow, rpBlk, anchorBlk *kit.UIBlock) bool {
	if w == nil || win == nil || rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
		return false
	}
	rp := w.RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) == 0 {
		return false
	}
	splitPct := float32(kit.GoldenSplitPct)
	removedFromLayer := false
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer == nil || layer.Layout == nil {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		if !slices.Contains(ids, rpBlk.ID) {
			continue
		}
		if layer.Kind == kit.LayerKindTiled && len(ids) <= 1 {
			return false
		}
		if parent := kit.FindSplitParent(layer.Layout, rpBlk.ID); parent != nil && parent.Direction == "horizontal" && parent.Percent >= 15 && parent.Percent <= 85 {
			splitPct = parent.Percent
		}
		next, removed := kit.RemoveTreeLeaf(layer.Layout, rpBlk.ID)
		if !removed {
			return false
		}
		if next == nil {
			if layer.Kind == kit.LayerKindTiled {
				return false
			}
			win.Layers = slices.Delete(win.Layers, i, i+1)
		} else {
			layer.Layout = next
		}
		removedFromLayer = true
		break
	}
	if !removedFromLayer {
		return false
	}

	wl := w.EnsureLayout()
	hidden := &HiddenRightPanel{
		Block:     rpBlk,
		SubBlocks: make(map[string]*kit.UIBlock),
		SplitPct:  splitPct,
	}
	w.parkRightPanelSurfaces(wl, rpBlk.ID, hidden.SubBlocks)
	delete(wl.Blocks, rpBlk.ID)

	ownerKey := w.rightPanelHiddenOwnerKey(win, rpBlk, anchorBlk)
	if w.HiddenRightPanels == nil {
		w.HiddenRightPanels = make(map[string]*HiddenRightPanel)
	}
	if prev := w.HiddenRightPanels[ownerKey]; prev != nil && prev.Block != nil && prev.Block.ID != rpBlk.ID {
		w.DestroyHiddenRightPanel(ownerKey)
	}
	w.HiddenRightPanels[ownerKey] = hidden
	w.shutWorkflowTalk(rp.Surfaces...)

	wasFocused := win.FocusedBlockID == rpBlk.ID
	if win.ZoomedBlockID == rpBlk.ID {
		win.ZoomedBlockID = ""
	}
	if anchorBlk != nil && anchorBlk.ID != rpBlk.ID && wl.Blocks[anchorBlk.ID] != nil {
		win.FocusedBlockID = anchorBlk.ID
		if wasFocused && anchorBlk.Kind == kit.BlockKindAgentChat {
			w.host.FocusChatComposer(anchorBlk.ID)
		}
	} else if wasFocused {
		var rem []string
		for _, l := range win.Layers {
			if l != nil && !l.Minimized {
				kit.CollectLeafBlockIDs(l.Layout, &rem)
			}
		}
		if len(rem) > 0 {
			win.FocusedBlockID = rem[0]
		}
	}
	return true
}

func (w *Controller) restoreHiddenRightPanel(win *kit.WorkspaceWindow, anchorBlk *kit.UIBlock) string {
	if w == nil || win == nil || anchorBlk == nil || len(w.HiddenRightPanels) == 0 {
		return ""
	}
	ownerKey := w.rightPanelHiddenOwnerKey(win, nil, anchorBlk)
	if ownerKey == "" {
		return ""
	}
	w.pruneHiddenRightPanel(ownerKey)
	hidden := w.HiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return ""
	}
	rp := w.RightPanels[hidden.Block.ID]
	if rp == nil || len(rp.Surfaces) == 0 {
		w.DestroyHiddenRightPanel(ownerKey)
		return ""
	}
	wl := w.EnsureLayout()
	pct := hidden.SplitPct
	if pct < 15 || pct > 85 {
		pct = kit.GoldenSplitPct
	}
	placed := false
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		if next, ok := kit.SplitTreeLeafDirectional(layer.Layout, kit.SplitTreeLeafOpts{TargetBlockID: anchorBlk.ID, NewBlockID: hidden.Block.ID, Direction: "horizontal", SplitID: wl.AllocID("split"), FirstLeafID: wl.AllocID("leaf"), SecondLeafID: wl.AllocID("leaf"), Percent: pct}); ok {
			layer.Layout = next
			layer.Minimized = false
			placed = true
			break
		}
	}
	if !placed {
		return ""
	}
	delete(w.HiddenRightPanels, ownerKey)

	rpBlk := hidden.Block
	wl.Blocks[rpBlk.ID] = rpBlk
	sid, _, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(anchorBlk)
	rpBlk.ServerID = sid
	if hasProj {
		rpBlk.ProjectID = proj.ID
	}
	w.RebindRestoredPaneOwner(rpBlk, anchorBlk)

	for subID, sub := range hidden.SubBlocks {
		if sub == nil {
			continue
		}
		wl.Blocks[subID] = sub
		w.RebindRestoredPaneOwner(sub, anchorBlk)
	}

	wl.ActiveWindowID = win.ID
	win.FocusedBlockID = rpBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != rpBlk.ID {
		win.ZoomedBlockID = ""
	}
	w.FocusActiveRightPanelSurface(rpBlk.ID)
	w.host.SyncAgentAttachments()
	w.host.RecordWorkspaceNav()
	w.host.InvalidateAllWindows()
	return rpBlk.ID
}

func (w *Controller) FindOwnedRightPanelBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil || win == nil {
		return nil
	}
	wl := w.EnsureLayout()
	singleChat := w.CountPrimaryChatBlocksInWindow(win) <= 1
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			cand := wl.Blocks[id]
			if cand == nil || cand.Kind != kit.BlockKindRightPanel {
				continue
			}
			if chatBlk == nil || singleChat {
				return cand
			}
			if owned, _ := w.BlockBelongsToChatSlot(win, cand, chatBlk, chatBlk.SessionID, singleChat); owned {
				return cand
			}
		}
	}
	return nil
}

func (w *Controller) ToggleWorkspaceRightPanel(blockID string) string {
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(blockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return ""
	}
	chatBlk := w.ResolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if page := wl.PageBlock(win); page != nil {
		anchorBlk = page
	}
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return ""
	}
	if blk := wl.Blocks[blockID]; blk != nil && blk.Kind == kit.BlockKindRightPanel {
		if kit.IsStandaloneWorkbenchBlock(blk) {
			return ""
		}
		if owner := w.OwningChatBlockInWindow(win, blk); owner != nil {
			anchorBlk = owner
		}
		if w.hideRightPanelBlock(win, blk, anchorBlk) {
			w.host.SyncAgentAttachments()
			w.host.RecordWorkspaceNav()
			w.host.InvalidateAllWindows()
			return ""
		}
		if win.ZoomedBlockID == blk.ID {
			win.ZoomedBlockID = ""
		}
		wl.CloseBlock(blk.ID)
		if anchorBlk != nil && anchorBlk.ID != blk.ID {
			win.FocusedBlockID = anchorBlk.ID
		}
		w.host.SyncAgentAttachments()
		w.host.RecordWorkspaceNav()
		w.host.InvalidateAllWindows()
		return ""
	}
	if existing := w.FindOwnedRightPanelBlock(win, anchorBlk); existing != nil {
		if w.host.Viewport().SlideOverInspector && !w.IsSlideOverInspectorOpen(win) {
			// It slid off the pane, and slides back.
			w.SetSlideOverInspectorOpen(win, true)
			win.FocusedBlockID = existing.ID
			w.host.RecordWorkspaceNav()
			w.host.InvalidateAllWindows()
			return existing.ID
		}
		if w.hideRightPanelBlock(win, existing, anchorBlk) {
			w.host.SyncAgentAttachments()
			w.host.RecordWorkspaceNav()
			w.host.InvalidateAllWindows()
			return ""
		}
		if win.ZoomedBlockID == existing.ID {
			win.ZoomedBlockID = ""
		}
		wl.CloseBlock(existing.ID)
		win.FocusedBlockID = anchorBlk.ID
		w.host.SyncAgentAttachments()
		w.host.RecordWorkspaceNav()
		w.host.InvalidateAllWindows()
		return ""
	}
	return w.EnsureWorkspaceRightPanelOpen(anchorBlk.ID)
}

func (w *Controller) EnsureWorkspaceRightPanelOpen(blockID string) string {
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(blockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return ""
	}
	if wb := w.WorkbenchContainingBlock(blockID); wb != nil {
		if !w.IsWorkbenchActive(wb.Key) {
			w.ActivateWorkbench(wb.Key)
			win = wl.WindowContainingBlock(wb.BlockID)
		}
		if wb.BlockID != "" && wl.Blocks[wb.BlockID] != nil {
			if win != nil {
				wl.ActiveWindowID = win.ID
				win.FocusedBlockID = wb.BlockID
				if win.ZoomedBlockID != "" && win.ZoomedBlockID != wb.BlockID {
					win.ZoomedBlockID = ""
				}
			}
			w.EnsureRightPanelPane(wb.BlockID)
			w.EnterPhoneThreadView()
			w.host.RecordWorkspaceNav()
			w.host.InvalidateAllWindows()
			return wb.BlockID
		}
	}
	chatBlk := w.ResolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return ""
	}
	w.EnterPhoneThreadView()
	if existing := w.FindOwnedRightPanelBlock(win, anchorBlk); existing != nil {
		wl.ActiveWindowID = win.ID
		for _, l := range win.Layers {
			if l == nil {
				continue
			}
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, existing.ID) {
				l.Minimized = false
				break
			}
		}
		sid, _, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(anchorBlk)
		existing.ServerID = sid
		if hasProj {
			existing.ProjectID = proj.ID
		}
		win.FocusedBlockID = existing.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != existing.ID {
			win.ZoomedBlockID = ""
		}
		w.EnsureRightPanelPane(existing.ID)
		w.host.RecordWorkspaceNav()
		w.host.InvalidateAllWindows()
		return existing.ID
	}
	if restoredID := w.restoreHiddenRightPanel(win, anchorBlk); restoredID != "" {
		return restoredID
	}

	// Place right panel at the right of the window's chat split.
	wl.ActiveWindowID = win.ID
	newID := wl.SplitBlockSideWithPercent(anchorBlk.ID, "right", kit.BlockKindRightPanel, kit.GoldenSplitPct)
	if newID == "" {
		return ""
	}
	rpBlk := wl.Blocks[newID]
	if rpBlk != nil {
		sid, _, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(anchorBlk)
		rpBlk.ServerID = sid
		if hasProj {
			rpBlk.ProjectID = proj.ID
		}
		w.BindAuxiliaryBlockOwnerFromAnchor(rpBlk, anchorBlk)
		w.EnsureRightPanelPane(rpBlk.ID)
	}
	win.FocusedBlockID = newID
	w.host.RecordWorkspaceNav()
	w.host.InvalidateAllWindows()
	return newID
}

// EnsureRightPanelSplitViewerWidth widens rpID's horizontal split share so
// the Explorer opens directly in split-pane file viewer mode (>= 600pt when space allows).
func (w *Controller) EnsureRightPanelSplitViewerWidth(rpID string) {
	if w == nil || rpID == "" {
		return
	}
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(rpID)
	if win == nil {
		return
	}
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != rpID {
		win.ZoomedBlockID = ""
	}
	wantRP := float32(62)
	fullW := w.host.Viewport().WindowW
	if fullW <= 0 {
		if mw := w.host.Window(); mw != nil && !mw.IsDestroyed() {
			if px, _ := mw.Size(); px > 0 {
				fullW = float32(px)
			}
		}
	}
	if fullW > 0 {
		availW := fullW - w.SideWidth(fullW)
		// If keeping the sidebar open leaves too little width for split mode at <=75%,
		// collapse the sidebar so both chat and the split-pane viewer fit cleanly.
		if availW < 820 && w.SideWidth(fullW) > w.SideColumnTaken() && fullW >= 780 {
			w.host.SetCollapsed(true)
			availW = fullW - w.SideWidth(fullW)
		}
		if availW > 0 {
			if minForSplit := (624 / availW) * 100; minForSplit > wantRP {
				wantRP = minForSplit
			}
		}
	}
	if wantRP > 80 {
		wantRP = 80
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		parent := kit.FindSplitParent(layer.Layout, rpID)
		if parent == nil || parent.Direction != "horizontal" {
			continue
		}
		if kit.SplitNodeContainsBlock(parent.First, rpID) {
			if parent.Percent < wantRP {
				parent.Percent = wantRP
			}
		} else if kit.SplitNodeContainsBlock(parent.Second, rpID) {
			if maxFirst := 100 - wantRP; parent.Percent > maxFirst {
				parent.Percent = maxFirst
			}
		}
		break
	}
}
