package workspace

import (
	"slices"
	"strings"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
		serverID = w.host.BlockWorkspaceServerID(blk)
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


func (w *Controller) AttachAgentHeaderContextMenu(c *ui.Context, hdr ui.Element, args AgentHeaderContextMenuArgs) {
	p, tx, wl, win, layer, blk, isTiled, isSingleInLayer :=
		args.Pal, args.Tx, args.Layout, args.Win, args.Layer, args.Blk, args.IsTiled, args.IsSingleInLayer
	if wl == nil || win == nil || layer == nil || blk == nil {
		return
	}
	items := []kit.ActionSheetItem{
		{
			Label: tx.LayoutSplitH(),
			Run: func() {
				wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindAgentChat, 50)
				kit.BalanceSplitTree(layer.Layout)
				w.host.RecordWorkspaceNav()
			},
		},
		{
			Label: tx.LayoutSplitV(),
			Run: func() {
				wl.SplitBlockWithPercent(blk.ID, "vertical", kit.BlockKindAgentChat, 50)
				kit.BalanceSplitTree(layer.Layout)
				w.host.RecordWorkspaceNav()
			},
		},
		{
			Label: tx.LayoutSplitTerminal(),
			Run: func() {
				newID := wl.SplitBlockWithPercent(blk.ID, "horizontal", kit.BlockKindTerminal, kit.GoldenSplitPct)
				if newID != "" {
					w.host.InitTerminalBlockDefaults(wl.Blocks[newID], blk)
					w.host.TerminalMarkPendingFocus(newID, false)
				}
				w.host.RecordWorkspaceNav()
			},
		},
		{
			Label: tx.LayoutOpenFiles(),
			Run:   func() { w.host.OpenExplorerInWorkspace(blk.ID, "") },
		},
	}
	if blk.SessionID != "" {
		if w.host.SideChatDisabledReason(tx, blk.ID) == "" {
			items = append(items, kit.ActionSheetItem{
				Label: tx.AgentSideChatNew(),
				Run:   func() { w.host.StartSideChat(blk.ID, "") },
			})
		}
		if w.host.SessionHasSwarmBoard(blk.SessionID) {
			items = append(items, kit.ActionSheetItem{
				Label: tx.SwarmBoardOpenTooltip(),
				Run:   func() { w.host.EnsureSwarmBoardSplitOpen(blk.ID, blk.SessionID) },
			})
		}
	}
	if isTiled {
		items = append(items, kit.ActionSheetItem{
			Label: tx.LayoutAddFloat(),
			Run:   func() { w.FloatBlockToNewLayer(wl, blk) },
		})
	}
	if !isSingleInLayer {
		items = append(items, kit.ActionSheetItem{
			Label: tx.LayoutSwapNext(),
			Run:   func() { wl.SwapWithNext(blk.ID) },
		})
	}
	zoomLabel := tx.LayoutZoom()
	if win.ZoomedBlockID == blk.ID {
		zoomLabel = tx.LayoutUnzoom()
	}
	if !isSingleInLayer || win.ZoomedBlockID == blk.ID {
		items = append(items, kit.ActionSheetItem{
			Label: zoomLabel,
			Run:   func() { wl.ToggleZoom(blk.ID) },
		})
	}
	if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.SessionWindows()) <= 1) {
		closeIc := kit.CloseIcon
		items = append(items, kit.ActionSheetItem{
			Label:       tx.LayoutClosePane(),
			Icon:        &closeIc,
			Destructive: true,
			Run: func() {
				wl.CloseBlock(blk.ID)
				w.host.SyncAgentAttachments()
				w.host.RecordWorkspaceNav()
			},
		})
	}
	w.AttachAdaptiveContextMenu(c, p, hdr, "hdr-actions-"+blk.ID, tx.LayoutPaneActions(), items)
}

