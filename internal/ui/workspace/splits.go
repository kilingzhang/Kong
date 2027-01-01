package workspace

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"slices"
	"strings"
)

func (w *Controller) ResolveWorkspaceChatBlock(win *kit.WorkspaceWindow, blockID string) *kit.UIBlock {
	if w == nil {
		return nil
	}
	wl := w.EnsureLayout()
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return nil
	}
	if blockID != "" {
		if blk := wl.Blocks[blockID]; blk != nil {
			if blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk) {
				return blk
			}
			if owner := w.OwningChatBlockInWindow(win, blk); owner != nil {
				return owner
			}
		}
	}
	if win.FocusedBlockID != "" && win.FocusedBlockID != blockID {
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
			if blk.Kind == kit.BlockKindAgentChat && !w.IsCompanionBlock(blk) {
				return blk
			}
			if owner := w.OwningChatBlockInWindow(win, blk); owner != nil {
				return owner
			}
		}
	}
	return w.host.PrimaryChatBlockInWindow(win)
}

func (w *Controller) AgentBlockEffectiveServerAndRoot(blk *kit.UIBlock) (serverID, rootPath string, proj agentproto.Project, hasProj bool) {
	serverID = kit.LocalServerID
	if w == nil {
		return serverID, "", agentproto.Project{}, false
	}
	if blk != nil {
		isWorkbenchBlk := blk.WorkbenchKey != "" || blk.WorkbenchMode != ""
		if p, ok := w.host.PaneProject(blk); ok {
			proj = p
			hasProj = true
			rootPath = strings.TrimSpace(p.RootPath)
			serverID, _ = kit.SplitServerEntityID(p.ID)
			return kit.NormalizeServerID(serverID), rootPath, proj, true
		}
		serverID = w.host.BlockFilesServerID(blk)
		if blk.ProjectID != "" {
			if p, ok := w.host.FindProject(blk.ProjectID); ok {
				proj = p
				hasProj = true
				rootPath = strings.TrimSpace(p.RootPath)
				if sid, _ := kit.SplitServerEntityID(p.ID); sid != "" {
					serverID = sid
				}
				return kit.NormalizeServerID(serverID), rootPath, proj, true
			}
		}
		if isWorkbenchBlk {
			if root := strings.TrimSpace(blk.ExplorerRoot); root != "" {
				rootPath = root
			} else if cwd := strings.TrimSpace(w.host.TerminalBlockCwd(blk)); cwd != "" {
				rootPath = cwd
			}
			return kit.NormalizeServerID(serverID), rootPath, proj, false
		}
		if cwd := strings.TrimSpace(w.host.TerminalBlockCwd(blk)); cwd != "" {
			rootPath = cwd
		}
	}
	if rootPath == "" && w.host.SelectedProjectID() != "" {
		if p, ok := w.host.FindProject(w.host.SelectedProjectID()); ok {
			proj = p
			hasProj = true
			rootPath = strings.TrimSpace(p.RootPath)
			if sid, _ := kit.SplitServerEntityID(p.ID); sid != "" {
				serverID = sid
			}
		}
	}
	return kit.NormalizeServerID(serverID), rootPath, proj, hasProj
}

func (w *Controller) FindOwnedTerminalBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil || win == nil || chatBlk == nil {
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
			if cand == nil || cand.Kind != kit.BlockKindTerminal {
				continue
			}
			if owned, _ := w.BlockBelongsToChatSlot(win, cand, chatBlk, chatBlk.SessionID, singleChat); owned {
				return cand
			}
		}
	}
	return nil
}

func (w *Controller) ToggleWorkspaceTerminalSplit(blockID string) bool {
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(blockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return false
	}
	chatBlk := w.ResolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return false
	}
	if existing := w.FindOwnedTerminalBlock(win, anchorBlk); existing != nil {
		wl.CloseBlock(existing.ID)
		win.FocusedBlockID = anchorBlk.ID
		w.host.SyncAgentAttachments()
		w.host.RecordWorkspaceNav()
		w.host.InvalidateAllWindows()
		return true
	}

	targetID := anchorBlk.ID
	if !slices.Contains(kit.LeafBlockIDsInWindow(win), targetID) {
		return false
	}
	w.EnterPhoneThreadView()
	newID := wl.SplitBlockSideWithPercent(targetID, "down", kit.BlockKindTerminal, kit.GoldenSplitPct)
	if newID == "" {
		return false
	}
	if termBlk := wl.Blocks[newID]; termBlk != nil {
		w.host.InitTerminalBlockDefaults(termBlk, anchorBlk)
		w.BindAuxiliaryBlockOwnerFromAnchor(termBlk, anchorBlk)
		w.host.TerminalMarkPendingFocus(newID, true)
	}
	w.host.RecordWorkspaceNav()
	w.host.InvalidateAllWindows()
	return true
}

func (w *Controller) RunProjectScriptInWorkspaceTerminal(chatBlockID string, script agentproto.ProjectScript) string {
	cmd := strings.TrimRight(strings.TrimSpace(script.Command), "\r\n")
	if cmd == "" {
		return ""
	}
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(chatBlockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return ""
	}
	wl.ActiveWindowID = win.ID
	chatBlk := w.ResolveWorkspaceChatBlock(win, chatBlockID)
	if chatBlk == nil {
		chatBlk = wl.Blocks[chatBlockID]
	}
	if chatBlk == nil {
		return ""
	}

	termBlk := w.FindOwnedTerminalBlock(win, chatBlk)
	if termBlk != nil {
		for _, l := range win.Layers {
			if l == nil {
				continue
			}
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, termBlk.ID) {
				l.Minimized = false
				break
			}
		}
	} else {
		newID := wl.SplitBlockSideWithPercent(chatBlk.ID, "down", kit.BlockKindTerminal, kit.GoldenSplitPct)
		if newID == "" {
			return ""
		}
		termBlk = wl.Blocks[newID]
		if termBlk == nil {
			return ""
		}
		w.host.InitTerminalBlockDefaults(termBlk, chatBlk)
		w.BindAuxiliaryBlockOwnerFromAnchor(termBlk, chatBlk)
	}

	win.FocusedBlockID = termBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != termBlk.ID {
		win.ZoomedBlockID = ""
	}
	w.host.TerminalStageInput(termBlk.ID, cmd, true, false)
	return termBlk.ID
}
