package workspace

import (
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// StandaloneWorkbenchState tracks an independent directory or host workbench
// and its background keep-alive state across switches.
type StandaloneWorkbenchState struct {
	Key              string
	Mode             string // kit.WorkbenchModeDir or kit.WorkbenchModeHost
	ServerID         string
	RootPath         string
	ProjectID        string
	BlockID          string // Primary RightPanel UIBlock.ID
	DockedChatID     string // On-demand AI chat UIBlock.ID
	ChatOpen         bool
	ChatSplitPct     float32
	ParkedDockedChat *kit.UIBlock
	Layout           *kit.SessionPaneLayout
	FocusedBlockID   string
	ZoomedBlockID    string
}

type parkedPrimaryWin struct {
	TiledTree      *kit.SplitNode
	FloatingLayers []*kit.WindowLayer
	Blocks         map[string]*kit.UIBlock
	FocusedBlockID string
	ZoomedBlockID  string
}

// WorkbenchTitle returns the concise display title for wb.
func (w *Controller) WorkbenchTitle(wb *StandaloneWorkbenchState) string {
	if wb == nil {
		return ""
	}
	if wb.Mode == kit.WorkbenchModeHost {
		if w != nil && w.host != nil {
			if lbl := strings.TrimSpace(w.host.MobileServerLabel(wb.ServerID)); lbl != "" {
				return lbl
			}
		}
		return kit.NormalizeServerID(wb.ServerID)
	}
	clean := strings.TrimSpace(wb.RootPath)
	if clean == "" || clean == "~" {
		return clean
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return clean
	}
	return base
}

// WorkbenchContainingBlock returns the standalone workbench owning blk (whether active or parked).
func (w *Controller) WorkbenchContainingBlock(blockID string) *StandaloneWorkbenchState {
	if w == nil || blockID == "" || len(w.Workbenches) == 0 {
		return nil
	}
	for _, wb := range w.Workbenches {
		if wb == nil {
			continue
		}
		if wb.BlockID == blockID || wb.DockedChatID == blockID {
			return wb
		}
		if wb.ParkedDockedChat != nil && wb.ParkedDockedChat.ID == blockID {
			return wb
		}
		if wb.Layout != nil && wb.Layout.Blocks[blockID] != nil {
			return wb
		}
	}
	if wl := w.host.Layout(); wl != nil {
		if blk := wl.Blocks[blockID]; blk != nil && blk.WorkbenchKey != "" {
			return w.Workbenches[blk.WorkbenchKey]
		}
	}
	if rpID := w.RightPanelOwningSubBlock(blockID); rpID != "" {
		for _, cand := range w.Workbenches {
			if cand != nil && cand.BlockID == rpID {
				return cand
			}
		}
	}
	return nil
}

// ActiveWorkbench returns the standalone workbench currently shown in win, if any.
func (w *Controller) ActiveWorkbench(win *kit.WorkspaceWindow) *StandaloneWorkbenchState {
	if w == nil || win == nil || len(w.ActiveWorkbenchKey) == 0 {
		return nil
	}
	key := w.ActiveWorkbenchKey[win.ID]
	if key == "" {
		return nil
	}
	return w.Workbenches[key]
}

// ActiveWorkbenches returns open workbenches in open order.
func (w *Controller) ActiveWorkbenches() []*StandaloneWorkbenchState {
	if w == nil || len(w.Workbenches) == 0 {
		return nil
	}
	out := make([]*StandaloneWorkbenchState, 0, len(w.Workbenches))
	seen := make(map[string]bool, len(w.Workbenches))
	for _, key := range w.WorkbenchOrder {
		if wb := w.Workbenches[key]; wb != nil && !seen[key] {
			seen[key] = true
			out = append(out, wb)
		}
	}
	for key, wb := range w.Workbenches {
		if wb != nil && !seen[key] {
			out = append(out, wb)
		}
	}
	return out
}

// IsWorkbenchActive reports whether wb is currently visible in any workspace window.
func (w *Controller) IsWorkbenchActive(key string) bool {
	if w == nil || key == "" {
		return false
	}
	for _, activeKey := range w.ActiveWorkbenchKey {
		if activeKey == key {
			return true
		}
	}
	return false
}

// WorkbenchOpenTerminalCount returns the number of terminal tabs/blocks owned by wb.
func (w *Controller) WorkbenchOpenTerminalCount(wb *StandaloneWorkbenchState) int {
	if w == nil || wb == nil {
		return 0
	}
	count := 0
	if rp := w.RightPanels[wb.BlockID]; rp != nil {
		for _, s := range rp.Surfaces {
			if s != nil && s.Kind == RPKindTerminal {
				count++
			}
		}
	}
	return count
}

// WorkbenchHasRemoteDesktop reports whether wb holds an open remote desktop surface.
func (w *Controller) WorkbenchHasRemoteDesktop(wb *StandaloneWorkbenchState) bool {
	if w == nil || wb == nil {
		return false
	}
	if rp := w.RightPanels[wb.BlockID]; rp != nil {
		for _, s := range rp.Surfaces {
			if s != nil && s.Kind == RPKindRemoteDesktop {
				return true
			}
		}
	}
	return false
}

// WorkbenchChatActivity returns (running, unread) for wb's bound AI session, if any.
func (w *Controller) WorkbenchChatActivity(wb *StandaloneWorkbenchState) (running, unread bool) {
	if w == nil || wb == nil || wb.DockedChatID == "" {
		return false, false
	}
	var blk *kit.UIBlock
	if wl := w.host.Layout(); wl != nil {
		blk = wl.Blocks[wb.DockedChatID]
	}
	if blk == nil && wb.ParkedDockedChat != nil && wb.ParkedDockedChat.ID == wb.DockedChatID {
		blk = wb.ParkedDockedChat
	}
	if blk == nil && wb.Layout != nil {
		blk = wb.Layout.Blocks[wb.DockedChatID]
	}
	if blk == nil || blk.SessionID == "" {
		return false, false
	}
	return w.host.SessionActivity(blk.SessionID)
}

func (w *Controller) ensureWorkbenchMaps() {
	if w.Workbenches == nil {
		w.Workbenches = make(map[string]*StandaloneWorkbenchState)
	}
	if w.ActiveWorkbenchKey == nil {
		w.ActiveWorkbenchKey = make(map[string]string)
	}
	if w.ParkedPrimaryChats == nil {
		w.ParkedPrimaryChats = make(map[string]*parkedPrimaryWin)
	}
}

// OpenDirWorkbench opens or focuses an independent workbench scoped to (serverID, rootPath).
func (w *Controller) OpenDirWorkbench(serverID, rootPath, initialKind string) string {
	if w == nil || w.host == nil {
		return ""
	}
	w.ensureWorkbenchMaps()
	sid := kit.NormalizeServerID(serverID)
	cleanRoot := kit.CleanWorkbenchRoot(sid, rootPath)
	if cleanRoot == "" {
		return ""
	}
	key := kit.WorkbenchKeyForDir(sid, cleanRoot)
	var matchedProj agentproto.Project
	hasProj := false
	if p, ok := w.host.MatchProjectByRoot(sid, cleanRoot); ok {
		matchedProj = p
		hasProj = true
	}

	if existing := w.Workbenches[key]; existing != nil {
		if hasProj && existing.ProjectID == "" {
			w.syncWorkbenchProjectID(existing, matchedProj.ID)
		}
		w.ActivateWorkbench(key)
		if initialKind != "" {
			arg := ""
			if initialKind == RPKindRemoteDesktop && sid != kit.LocalServerID {
				arg = sid
			}
			w.OpenRightPanelSurface(existing.BlockID, initialKind, arg)
		}
		return existing.BlockID
	}

	return w.createAndActivateWorkbench(key, kit.WorkbenchModeDir, sid, cleanRoot, matchedProj.ID, initialKind)
}

// OpenHostWorkbench opens or focuses an independent workbench directly on machine serverID.
func (w *Controller) OpenHostWorkbench(serverID, initialKind string) string {
	if w == nil || w.host == nil {
		return ""
	}
	w.ensureWorkbenchMaps()
	sid := kit.NormalizeServerID(serverID)
	key := kit.WorkbenchKeyForHost(sid)
	if existing := w.Workbenches[key]; existing != nil {
		w.ActivateWorkbench(key)
		if initialKind != "" {
			if initialKind == RPKindFiles {
				if rpBlk := w.FindBlockIncludingHidden(existing.BlockID); rpBlk != nil && strings.TrimSpace(rpBlk.ExplorerRoot) == "" {
					rpBlk.ExplorerRoot = "~"
					existing.RootPath = "~"
				}
			}
			arg := ""
			if initialKind == RPKindRemoteDesktop && sid != kit.LocalServerID {
				arg = sid
			}
			w.OpenRightPanelSurface(existing.BlockID, initialKind, arg)
		}
		return existing.BlockID
	}

	root := ""
	if initialKind == RPKindFiles {
		root = "~"
	} else if initialKind == "" {
		initialKind = RPKindTerminal
	}
	return w.createAndActivateWorkbench(key, kit.WorkbenchModeHost, sid, root, "", initialKind)
}

func (w *Controller) syncWorkbenchProjectID(wb *StandaloneWorkbenchState, projectID string) {
	if wb == nil || projectID == "" {
		return
	}
	wb.ProjectID = projectID
	if blk := w.FindBlockIncludingHidden(wb.BlockID); blk != nil && blk.ProjectID == "" {
		blk.ProjectID = projectID
	}
	if wb.DockedChatID != "" {
		if chat := w.FindBlockIncludingHidden(wb.DockedChatID); chat != nil && chat.ProjectID == "" {
			chat.ProjectID = projectID
		}
	}
}

func (w *Controller) createAndActivateWorkbench(key, mode, serverID, rootPath, projectID, initialKind string) string {
	wl := w.EnsureLayout()
	win := wl.ShowSessions()
	if win == nil {
		win = wl.AddWindow(kit.BlockKindRightPanel)
	}
	w.prepareWindowForWorkbench(win)

	rpBlk := wl.CreateBlock(kit.BlockKindRightPanel)
	rpBlk.WorkbenchKey = key
	rpBlk.WorkbenchMode = mode
	rpBlk.ServerID = serverID
	rpBlk.ProjectID = projectID
	rpBlk.ExplorerRoot = rootPath

	win.Layers = []*kit.WindowLayer{{
		ID:     wl.AllocID("layer"),
		Kind:   kit.LayerKindTiled,
		Bounds: [4]float32{0, 0, 1, 1},
		Layout: &kit.SplitNode{
			ID:      wl.AllocID("leaf"),
			BlockID: rpBlk.ID,
		},
	}}
	win.FocusedBlockID = rpBlk.ID
	win.ZoomedBlockID = ""
	wl.ActiveWindowID = win.ID

	wb := &StandaloneWorkbenchState{
		Key:          key,
		Mode:         mode,
		ServerID:     serverID,
		RootPath:     rootPath,
		ProjectID:    projectID,
		BlockID:      rpBlk.ID,
		ChatSplitPct: kit.GoldenSplitPct,
	}
	w.Workbenches[key] = wb
	w.WorkbenchOrder = append(w.WorkbenchOrder, key)
	w.ActiveWorkbenchKey[win.ID] = key
	w.EnsureRightPanelPane(rpBlk.ID)

	if initialKind == "" && mode == kit.WorkbenchModeDir {
		initialKind = RPKindFiles
	}
	if initialKind != "" {
		arg := ""
		if initialKind == RPKindRemoteDesktop && serverID != kit.LocalServerID {
			arg = serverID
		}
		w.OpenRightPanelSurface(rpBlk.ID, initialKind, arg)
	}
	w.EnterPhoneThreadView()
	w.host.RecordWorkspaceNav()
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return rpBlk.ID
}

// ActivateWorkbench switches the workspace window to workbench key, parking whatever was active.
func (w *Controller) ActivateWorkbench(key string) bool {
	if w == nil || key == "" {
		return false
	}
	w.ensureWorkbenchMaps()
	wb := w.Workbenches[key]
	if wb == nil {
		return false
	}
	wl := w.EnsureLayout()
	// Already active in some window? Just focus that window/block cleanly.
	for winID, curKey := range w.ActiveWorkbenchKey {
		if curKey != key {
			continue
		}
		for _, win := range wl.Windows {
			if win != nil && win.ID == winID {
				wl.ActiveWindowID = win.ID
				focusID := wb.FocusedBlockID
				if focusID == "" || wl.Blocks[focusID] == nil {
					focusID = wb.BlockID
				}
				win.FocusedBlockID = focusID
				w.FocusActiveRightPanelSurface(wb.BlockID)
				w.EnterPhoneThreadView()
				w.host.RecordWorkspaceNav()
				w.host.InvalidateAllWindows()
				return true
			}
		}
	}

	win := wl.ShowSessions()
	if win == nil {
		win = wl.AddWindow(kit.BlockKindRightPanel)
	}
	w.prepareWindowForWorkbench(win)

	if wb.Layout != nil {
		for id, b := range wb.Layout.Blocks {
			if b != nil {
				wl.Blocks[id] = b
			}
		}
		var nextLayers []*kit.WindowLayer
		if wb.Layout.TiledTree != nil {
			nextLayers = append(nextLayers, &kit.WindowLayer{
				ID:     wl.AllocID("layer"),
				Kind:   kit.LayerKindTiled,
				Bounds: [4]float32{0, 0, 1, 1},
				Layout: wb.Layout.TiledTree,
			})
		}
		for _, fl := range wb.Layout.FloatingLayers {
			if fl != nil && fl.Layout != nil {
				nextLayers = append(nextLayers, fl)
			}
		}
		win.Layers = nextLayers
		wb.Layout = nil
	} else if rpBlk := wl.Blocks[wb.BlockID]; rpBlk != nil {
		win.Layers = []*kit.WindowLayer{{
			ID:     wl.AllocID("layer"),
			Kind:   kit.LayerKindTiled,
			Bounds: [4]float32{0, 0, 1, 1},
			Layout: &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: rpBlk.ID},
		}}
	}

	focusID := wb.FocusedBlockID
	if focusID == "" || wl.Blocks[focusID] == nil {
		focusID = wb.BlockID
	}
	win.FocusedBlockID = focusID
	win.ZoomedBlockID = wb.ZoomedBlockID
	wl.ActiveWindowID = win.ID
	w.ActiveWorkbenchKey[win.ID] = key

	if focusID == wb.DockedChatID && wb.DockedChatID != "" {
		w.host.FocusChatComposer(wb.DockedChatID)
	} else {
		w.FocusActiveRightPanelSurface(wb.BlockID)
	}
	w.EnterPhoneThreadView()
	w.host.RecordWorkspaceNav()
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return true
}

func (w *Controller) prepareWindowForWorkbench(win *kit.WorkspaceWindow) {
	if w == nil || win == nil {
		return
	}
	if activeKey := w.ActiveWorkbenchKey[win.ID]; activeKey != "" {
		if activeWB := w.Workbenches[activeKey]; activeWB != nil {
			w.parkStandaloneWorkbench(win, activeWB)
		} else {
			delete(w.ActiveWorkbenchKey, win.ID)
		}
		return
	}
	w.parkPrimaryWindowForWorkbench(win)
}

func (w *Controller) parkStandaloneWorkbench(win *kit.WorkspaceWindow, wb *StandaloneWorkbenchState) {
	if w == nil || win == nil || wb == nil {
		return
	}
	wl := w.EnsureLayout()
	wb.FocusedBlockID = win.FocusedBlockID
	wb.ZoomedBlockID = win.ZoomedBlockID
	if wb.ChatOpen && wb.DockedChatID != "" {
		for _, layer := range win.Layers {
			if layer == nil || layer.Kind != kit.LayerKindTiled {
				continue
			}
			if parent := kit.FindSplitParent(layer.Layout, wb.DockedChatID); parent != nil && parent.Direction == "horizontal" && parent.Percent >= 15 && parent.Percent <= 85 {
				wb.ChatSplitPct = parent.Percent
			}
		}
	}

	stash := &kit.SessionPaneLayout{
		Blocks: make(map[string]*kit.UIBlock),
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		if layer.Kind == kit.LayerKindTiled {
			stash.TiledTree = layer.Layout
		} else {
			stash.FloatingLayers = append(stash.FloatingLayers, layer)
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			b := wl.Blocks[id]
			if b == nil {
				continue
			}
			if b.Kind == kit.BlockKindRightPanel {
				w.parkRightPanelSurfaces(wl, b.ID, stash.Blocks)
			} else {
				w.detachAndParkSessionBlock(b)
			}
			stash.Blocks[b.ID] = b
			delete(wl.Blocks, b.ID)
		}
	}
	win.Layers = nil
	win.ZoomedBlockID = ""
	wb.Layout = stash
	delete(w.ActiveWorkbenchKey, win.ID)
}

func (w *Controller) parkPrimaryWindowForWorkbench(win *kit.WorkspaceWindow) {
	if w == nil || win == nil {
		return
	}
	wl := w.EnsureLayout()
	parked := &parkedPrimaryWin{
		Blocks:         make(map[string]*kit.UIBlock),
		FocusedBlockID: win.FocusedBlockID,
		ZoomedBlockID:  win.ZoomedBlockID,
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		if layer.Kind == kit.LayerKindTiled {
			parked.TiledTree = layer.Layout
		} else {
			parked.FloatingLayers = append(parked.FloatingLayers, layer)
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			b := wl.Blocks[id]
			if b == nil {
				continue
			}
			if b.Kind == kit.BlockKindRightPanel {
				w.parkRightPanelSurfaces(wl, b.ID, parked.Blocks)
			} else {
				w.detachAndParkSessionBlock(b)
			}
			parked.Blocks[b.ID] = b
			delete(wl.Blocks, b.ID)
		}
	}
	win.Layers = nil
	win.ZoomedBlockID = ""
	w.ParkedPrimaryChats[win.ID] = parked
}

func (w *Controller) restorePrimaryWindowFromPark(win *kit.WorkspaceWindow) bool {
	if w == nil || win == nil {
		return false
	}
	wl := w.EnsureLayout()
	parked := w.ParkedPrimaryChats[win.ID]
	if parked != nil {
		delete(w.ParkedPrimaryChats, win.ID)
		for id, b := range parked.Blocks {
			if b != nil {
				wl.Blocks[id] = b
			}
		}
		var nextLayers []*kit.WindowLayer
		if parked.TiledTree != nil {
			nextLayers = append(nextLayers, &kit.WindowLayer{
				ID:     wl.AllocID("layer"),
				Kind:   kit.LayerKindTiled,
				Bounds: [4]float32{0, 0, 1, 1},
				Layout: parked.TiledTree,
			})
		}
		for _, fl := range parked.FloatingLayers {
			if fl != nil && fl.Layout != nil {
				nextLayers = append(nextLayers, fl)
			}
		}
		win.Layers = nextLayers
		win.FocusedBlockID = parked.FocusedBlockID
		win.ZoomedBlockID = parked.ZoomedBlockID
		if win.FocusedBlockID == "" || wl.Blocks[win.FocusedBlockID] == nil {
			for _, id := range kit.LeafBlockIDsInWindow(win) {
				win.FocusedBlockID = id
				break
			}
		}
		w.PruneStaleRightPanelSideChats()
		return true
	}
	chatBlk := wl.CreateBlock(kit.BlockKindAgentChat)
	win.Layers = []*kit.WindowLayer{{
		ID:     wl.AllocID("layer"),
		Kind:   kit.LayerKindTiled,
		Bounds: [4]float32{0, 0, 1, 1},
		Layout: &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: chatBlk.ID},
	}}
	win.FocusedBlockID = chatBlk.ID
	win.ZoomedBlockID = ""
	return false
}

// ParkActiveWorkbenchForSessionSwitch parks any active workbench in win and restores win's primary session layout.
func (w *Controller) ParkActiveWorkbenchForSessionSwitch(win *kit.WorkspaceWindow) bool {
	if w == nil || win == nil {
		return false
	}
	key := w.ActiveWorkbenchKey[win.ID]
	if key == "" {
		return false
	}
	if wb := w.Workbenches[key]; wb != nil {
		w.parkStandaloneWorkbench(win, wb)
	} else {
		delete(w.ActiveWorkbenchKey, win.ID)
	}
	w.restorePrimaryWindowFromPark(win)
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return true
}

// CloseWorkbench explicitly destroys a standalone workbench and releases its live backends.
func (w *Controller) CloseWorkbench(key string) bool {
	if w == nil || key == "" {
		return false
	}
	wb := w.Workbenches[key]
	if wb == nil {
		return false
	}
	delete(w.Workbenches, key)
	w.WorkbenchOrder = slices.DeleteFunc(w.WorkbenchOrder, func(k string) bool { return k == key })
	wl := w.EnsureLayout()

	// Locate active window if wb is currently foregrounded.
	var activeWin *kit.WorkspaceWindow
	for winID, curKey := range w.ActiveWorkbenchKey {
		if curKey == key {
			delete(w.ActiveWorkbenchKey, winID)
			for _, win := range wl.Windows {
				if win != nil && win.ID == winID {
					activeWin = win
					break
				}
			}
		}
	}

	destroyBlocks := func(blocks map[string]*kit.UIBlock) {
		for id, b := range blocks {
			if b != nil && wl.Blocks[id] == nil {
				wl.Blocks[id] = b
			}
		}
		for id, b := range blocks {
			if b == nil {
				continue
			}
			if b.Kind == kit.BlockKindRightPanel {
				w.DestroyRightPanelPane(b.ID)
			} else if w.RightPanelOwningSubBlock(id) == "" {
				w.host.DeletePaneBlock(id)
			}
			delete(wl.Blocks, id)
		}
	}

	if activeWin != nil {
		activeBlocks := make(map[string]*kit.UIBlock)
		for _, id := range kit.LeafBlockIDsInWindow(activeWin) {
			if b := wl.Blocks[id]; b != nil {
				activeBlocks[id] = b
			}
		}
		destroyBlocks(activeBlocks)
		activeWin.Layers = nil
		activeWin.ZoomedBlockID = ""
		w.restorePrimaryWindowFromPark(activeWin)
	}

	if wb.Layout != nil {
		destroyBlocks(wb.Layout.Blocks)
		wb.Layout = nil
	}
	if wb.ParkedDockedChat != nil {
		w.host.DeletePaneBlock(wb.ParkedDockedChat.ID)
		delete(wl.Blocks, wb.ParkedDockedChat.ID)
		wb.ParkedDockedChat = nil
	}
	if w.ClosedRightPanelTabs != nil && wb.BlockID != "" {
		delete(w.ClosedRightPanelTabs, "rp:"+wb.BlockID)
	}

	w.host.RecordWorkspaceNav()
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return true
}

// SummonWorkbenchChat opens or reveals the on-demand right AI split for workbench key.
func (w *Controller) SummonWorkbenchChat(key string) string {
	if w == nil || key == "" {
		return ""
	}
	wb := w.Workbenches[key]
	if wb == nil {
		return ""
	}
	if !w.IsWorkbenchActive(key) {
		w.ActivateWorkbench(key)
	}
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(wb.BlockID)
	if win == nil {
		return ""
	}
	if wb.ChatOpen && wb.DockedChatID != "" && wl.Blocks[wb.DockedChatID] != nil {
		wl.FocusWorkspaceBlock(win, wb.DockedChatID)
		w.host.FocusChatComposer(wb.DockedChatID)
		w.host.InvalidateAllWindows()
		return wb.DockedChatID
	}

	var chatBlk *kit.UIBlock
	if wb.ParkedDockedChat != nil {
		chatBlk = wb.ParkedDockedChat
		wb.ParkedDockedChat = nil
		wl.Blocks[chatBlk.ID] = chatBlk
	} else {
		chatBlk = wl.CreateBlock(kit.BlockKindAgentChat)
		chatBlk.WorkbenchKey = wb.Key
		chatBlk.WorkbenchMode = wb.Mode
		chatBlk.ServerID = wb.ServerID
		chatBlk.ProjectID = wb.ProjectID
		chatBlk.ExplorerRoot = wb.RootPath
		if wb.BlockID != "" {
			if rpBlk := wl.Blocks[wb.BlockID]; rpBlk != nil && rpBlk.ExplorerRoot != "" && chatBlk.ExplorerRoot == "" {
				chatBlk.ExplorerRoot = rpBlk.ExplorerRoot
			}
		}
	}

	splitPct := wb.ChatSplitPct
	if splitPct < 15 || splitPct > 85 {
		splitPct = kit.GoldenSplitPct
	}
	wl.ActiveWindowID = win.ID
	if !wl.SplitExistingBlockWithPercent(wb.BlockID, "horizontal", chatBlk.ID, splitPct) {
		wb.ParkedDockedChat = chatBlk
		delete(wl.Blocks, chatBlk.ID)
		return ""
	}
	wb.ChatOpen = true
	wb.DockedChatID = chatBlk.ID
	win.FocusedBlockID = chatBlk.ID
	win.ZoomedBlockID = ""
	w.host.FocusChatComposer(chatBlk.ID)
	w.host.RecordWorkspaceNav()
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return chatBlk.ID
}

// HideWorkbenchChat collapses the docked AI split while preserving its draft, session, and split ratio.
func (w *Controller) HideWorkbenchChat(key string) bool {
	if w == nil || key == "" {
		return false
	}
	wb := w.Workbenches[key]
	if wb == nil || !wb.ChatOpen || wb.DockedChatID == "" {
		return false
	}
	wl := w.EnsureLayout()
	chatBlk := wl.Blocks[wb.DockedChatID]
	if chatBlk == nil {
		wb.ChatOpen = false
		return false
	}
	win := wl.WindowContainingBlock(chatBlk.ID)
	if win == nil {
		wb.ChatOpen = false
		return false
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		if parent := kit.FindSplitParent(layer.Layout, chatBlk.ID); parent != nil && parent.Direction == "horizontal" && parent.Percent >= 15 && parent.Percent <= 85 {
			wb.ChatSplitPct = parent.Percent
		}
		if next, removed := kit.RemoveTreeLeaf(layer.Layout, chatBlk.ID); removed {
			if next != nil {
				layer.Layout = next
			}
			break
		}
	}
	w.host.ParkAndSavePaneDraft(chatBlk)
	delete(wl.Blocks, chatBlk.ID)
	wb.ParkedDockedChat = chatBlk
	wb.ChatOpen = false
	if win.ZoomedBlockID == chatBlk.ID {
		win.ZoomedBlockID = ""
	}
	win.FocusedBlockID = wb.BlockID
	w.FocusActiveRightPanelSurface(wb.BlockID)
	w.host.RecordWorkspaceNav()
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
	return true
}

// ToggleWorkbenchChat summons or collapses the on-demand AI split for key.
func (w *Controller) ToggleWorkbenchChat(key string) bool {
	if w == nil || key == "" {
		return false
	}
	wb := w.Workbenches[key]
	if wb == nil {
		return false
	}
	if wb.ChatOpen {
		return w.HideWorkbenchChat(key)
	}
	return w.SummonWorkbenchChat(key) != ""
}

// PromoteWorkbenchChatToSession moves wb's bound docked chat session into full Session View
// while keeping the workbench itself alive in the background.
func (w *Controller) PromoteWorkbenchChatToSession(key string) bool {
	if w == nil || key == "" {
		return false
	}
	wb := w.Workbenches[key]
	if wb == nil || wb.DockedChatID == "" {
		return false
	}
	blk := w.FindBlockIncludingHidden(wb.DockedChatID)
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sessID := blk.SessionID
	w.HideWorkbenchChat(key)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win != nil {
		w.ParkActiveWorkbenchForSessionSwitch(win)
	}
	w.host.BindWorkspaceSession(sessID, "")
	return true
}

