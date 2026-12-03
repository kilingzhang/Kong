package workspace

import (
	"fmt"
	"kong/internal/ui/kit"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (w *Controller) ResolveRightPanelOwnerChat(wl *kit.WorkspaceLayout, rpBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil || wl == nil || rpBlk == nil {
		return nil
	}
	if win := wl.WindowContainingBlock(rpBlk.ID); win != nil {
		if owner := w.OwningChatBlockInWindow(win, rpBlk); owner != nil {
			return owner
		}
		return w.host.PrimaryChatBlockInWindow(win)
	}
	return nil
}

func (w *Controller) OpenRightPanelSurface(anchorBlockID string, kind string, arg string) string {
	return w.OpenRightPanelSurfaceWithPreview(anchorBlockID, kind, arg, nil)
}

func (w *Controller) OpenRightPanelSurfaceWithPreview(anchorBlockID string, kind string, arg string, preview any) string {
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	return w.OpenRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg, preview, nil)
}

func (w *Controller) OpenRightPanelExtensionAction(anchorBlockID, pluginID, actionID string) string {
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return ""
	}
	rp := w.EnsureRightPanelPane(rpID)
	for _, existing := range rp.Surfaces {
		if existing.Kind == RPKindBrowser && existing.Page != nil && w.host.ExtMatchesSidebarAction(existing.Page, pluginID, actionID) {
			rp.ActiveSurfaceID = existing.ID
			rp.RevealSurfaceID = existing.ID
			w.host.InvalidateAllWindows()
			return existing.ID
		}
	}
	page := w.host.ExtCreateSidebarActionPage(anchorBlockID, pluginID, actionID)
	if page == nil {
		return ""
	}
	return w.OpenRightPanelSurfaceInPane(rpID, anchorBlockID, RPKindBrowser, "", nil, page)
}

func (w *Controller) OpenRightPanelBrowserSurface(anchorBlockID string, page any) string {
	if existingRPID := w.host.ExtInlineArtideckRightPanelID(page); existingRPID != "" {
		if rp := w.RightPanels[existingRPID]; rp != nil {
			wl := w.EnsureLayout()
			if win := wl.WindowContainingBlock(existingRPID); win != nil {
				for _, surf := range rp.Surfaces {
					if surf != nil && surf.Page == page {
						wl.FocusWorkspaceBlock(win, existingRPID)
						rp.ActiveSurfaceID = surf.ID
						rp.RevealSurfaceID = surf.ID
						w.host.RecordWorkspaceNav()
						return existingRPID
					}
				}
			}
			if restoredID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID); restoredID == existingRPID {
				for _, surf := range rp.Surfaces {
					if surf != nil && surf.Page == page {
						rp.ActiveSurfaceID = surf.ID
						rp.RevealSurfaceID = surf.ID
						w.host.RecordWorkspaceNav()
						return existingRPID
					}
				}
			}
		}
	}
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	var browserURL string
	var extPreview any
	browserURL, extPreview = w.host.ExtExtractBrowserInfo(page)
	if w.OpenRightPanelSurfaceInPane(rpID, anchorBlockID, RPKindBrowser, browserURL, extPreview, page) == "" {
		return ""
	}
	return rpID
}

type rightPanelOpenArgs struct {
	rpID          string
	anchorBlockID string
	kind          string
	arg           string
	preview       any
	page          any
}

func (w *Controller) openRightPanelRemoteDesktop(anchorBlockID, arg string, ownerChat *kit.UIBlock) string {
	return w.host.RDOpenHostEmbedded(arg, ownerChat, anchorBlockID)
}

func (w *Controller) tryReuseRightPanelSurface(wl *kit.WorkspaceLayout, rp *RightPanelPane, ownerChat *kit.UIBlock, args rightPanelOpenArgs) (string, bool) {
	tx := w.host.Msg()
	switch args.kind {
	case RPKindBrowser:
		for _, existing := range rp.Surfaces {
			if existing.Kind != RPKindBrowser || existing.Page == nil || !w.host.ExtSamePreview(existing.Page, args.preview) {
				continue
			}
			rp.ActiveSurfaceID = existing.ID
			rp.RevealSurfaceID = existing.ID
			if args.page != nil && existing.Page != args.page {
				w.host.ExtDestroyPageResources(existing.Page)
				existing.Page = args.page
				w.host.ExtSyncSurfaceTitle(existing)
			} else if args.page == nil && !w.host.ExtUsesEmbeddedPageChrome(existing.Page) && !w.host.ExtBrowserRefreshing(existing.Page) {
				w.host.ExtSetPreview(existing.Page, args.preview)
				w.host.ExtNavigateBrowser(existing.Page, args.arg)
				w.host.ExtSyncSurfaceTitle(existing)
			}
			w.host.InvalidateAllWindows()
			return existing.ID, true
		}
	case RPKindFiles, RPKindDiff, RPKindPRs, RPKindWire:
		for _, existing := range rp.Surfaces {
			if existing.Kind == args.kind {
				rp.ActiveSurfaceID = existing.ID
				rp.RevealSurfaceID = existing.ID
				if args.kind == RPKindDiff && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						if strings.TrimSpace(args.arg) != "" {
							subBlk.GitChangesBaseRef = strings.TrimSpace(args.arg)
						}
						w.host.GitPanelRefreshPane(subBlk.ID, true)
					}
				} else if args.kind == RPKindWire && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						wireSessID := strings.TrimSpace(args.arg)
						if wireSessID == "" && ownerChat != nil {
							wireSessID = strings.TrimSpace(ownerChat.SessionID)
						}
						if wireSessID != "" {
							subBlk.SessionID = wireSessID
							subBlk.OwnerSessionID = wireSessID
							w.host.WireFetchTrace(wireSessID, false)
						}
					}
				}
				w.host.InvalidateAllWindows()
				return existing.ID, true
			}
		}
	case RPKindDevice:
		// Reuse an open unassigned Device picker tab (preserves TestRightPanelTabBarHorizontalScroll),
		// while allowing multiple independent Device tabs once existing tabs have attached devices.
		if strings.TrimSpace(args.arg) == "" {
			for _, existing := range rp.Surfaces {
				if existing.Kind == RPKindDevice && func() bool { _, ok := w.host.SimDevTargetKey(existing.DevView); return !ok }() {
					rp.ActiveSurfaceID = existing.ID
					rp.RevealSurfaceID = existing.ID
					w.host.InvalidateAllWindows()
					return existing.ID, true
				}
			}
		}
	case RPKindPR:
		wantNum, _ := strconv.Atoi(strings.TrimSpace(args.arg))
		if wantNum == 0 && rp.PROut.CurrentPR != nil {
			wantNum = rp.PROut.CurrentPR.Number
		}
		for _, existing := range rp.Surfaces {
			if existing.Kind == RPKindPR && (wantNum == 0 || existing.PRNumber == wantNum) {
				rp.ActiveSurfaceID = existing.ID
				rp.RevealSurfaceID = existing.ID
				w.host.InvalidateAllWindows()
				return existing.ID, true
			}
		}
	case RPKindSideChat:
		if strings.TrimSpace(args.arg) != "" {
			for _, existing := range rp.Surfaces {
				if existing.Kind == RPKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.SessionID == args.arg {
						rp.ActiveSurfaceID = existing.ID
						rp.RevealSurfaceID = existing.ID
						w.host.FocusChatComposer(subBlk.ID)
						w.host.RecordWorkspaceNav()
						w.host.SyncAgentAttachments()
						w.host.InvalidateAllWindows()
						return existing.ID, true
					}
				}
			}
		} else {
			ownerChatID := ""
			if ownerChat != nil {
				ownerChatID = ownerChat.ID
			}
			if reason := w.host.SideChatDisabledReason(tx, ownerChatID); reason != "" {
				w.host.ShowActionBlockedToast(tx.RpSurfaceSideChat(), reason)
				w.host.InvalidateAllWindows()
				return "", true
			}
			if ownerChat == nil {
				return "", true
			}
			if _, ok := w.host.FindSession(ownerChat.SessionID); !ok {
				return "", true
			}
			for _, existing := range rp.Surfaces {
				if existing.Kind == RPKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.OwnerSessionID == ownerChat.SessionID && w.IsUntouchedDraftSideChat(subBlk) {
						rp.ActiveSurfaceID = existing.ID
						rp.RevealSurfaceID = existing.ID
						w.host.FocusChatComposer(subBlk.ID)
						w.host.RecordWorkspaceNav()
						w.host.InvalidateAllWindows()
						return existing.ID, true
					}
				}
			}
		}
	}
	return "", false
}

func (w *Controller) initNewRightPanelSurface(rp *RightPanelPane, ownerChat *kit.UIBlock, surf *RightPanelSurface, args rightPanelOpenArgs) {
	tx := w.host.Msg()
	switch args.kind {
	case RPKindBrowser:
		if args.page != nil {
			surf.Page = args.page
			w.host.ExtSyncSurfaceTitle(surf)
			break
		}
		surf.Title = tx.RpSurfaceBrowser()
		initURL := strings.TrimSpace(args.arg)
		nodeID := ""
		targetBlk := w.FindBlockIncludingHidden(args.anchorBlockID)
		if targetBlk == nil {
			targetBlk = ownerChat
		}
		if targetBlk != nil {
			nodeID, _, _, _ = w.AgentBlockEffectiveServerAndRoot(targetBlk)
			if nodeID == "" {
				nodeID = kit.ServerIDForBlock(targetBlk)
			}
		}
		if nodeID == "" {
			nodeID = kit.LocalServerID
		}
		page, relPath := w.host.ExtNewPageFromPreview(surf.Title, initURL, nodeID, args.preview)
		if relPath != "" {
			surf.RelPath = relPath
		}
		surf.Page = page
		if initURL != "" {
			w.host.ExtNavigateBrowser(page, initURL)
			w.host.ExtSyncSurfaceTitle(surf)
		}
	case RPKindTerminal:
		surf.Title = tx.RpSurfaceTerminal()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindTerminal, ownerChat)
		w.host.InitTerminalBlockDefaults(subBlk, ownerChat)
		w.host.TerminalMarkPendingFocus(subBlk.ID, true)
		surf.SubBlockID = subBlk.ID
	case RPKindFiles:
		surf.Title = tx.RpSurfaceFiles()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindExplorer, ownerChat)
		_, root, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		subBlk.ExplorerRoot = root
		subBlk.ExplorerExpanded = map[string]bool{}
		if root != "" {
			subBlk.ExplorerExpanded[root] = true
		}
		surf.SubBlockID = subBlk.ID
	case RPKindDiff:
		surf.Title = tx.RpSurfaceDiff()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindGitChanges, ownerChat)
		sid, root, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		base := strings.TrimSpace(args.arg)
		if base == "" {
			base = "HEAD"
		}
		subBlk.GitChangesBaseRef = base
		w.host.GitPanelInitDiff(subBlk.ID, sid, root, base)
		surf.SubBlockID = subBlk.ID
		w.host.GitPanelRefreshPane(subBlk.ID, true)
	case RPKindPR:
		num, _ := strconv.Atoi(strings.TrimSpace(args.arg))
		if num == 0 && rp.PROut.CurrentPR != nil {
			num = rp.PROut.CurrentPR.Number
		}
		surf.PRNumber = num
		if num > 0 {
			surf.Title = fmt.Sprintf("PR #%d", num)
		} else {
			surf.Title = tx.RpSurfacePR()
		}
		sid, root, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		w.ensureRightPanelPRs(args.rpID, rp, sid, root, false)
	case RPKindPRs:
		surf.Title = tx.RpSurfaceLinkedPRs()
		sid, root, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		w.ensureRightPanelPRs(args.rpID, rp, sid, root, true)
	case RPKindDevice:
		surf.Title = tx.RpSurfaceDevice()
		w.host.SimDevInitUnassignedView(&surf.DevView, "phone")
		sid, _, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		w.host.SimDevEnsureLoaded(sid)
	case RPKindSideChat:
		surf.Title = tx.RpSurfaceSideChat()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindAgentChat, ownerChat)
		subBlk.Companion = true
		surf.SubBlockID = subBlk.ID
		if existingSessID := strings.TrimSpace(args.arg); existingSessID != "" {
			w.host.SwitchBlockSession(subBlk, existingSessID)
			if sess, ok := w.host.FindSession(existingSessID); ok && strings.TrimSpace(sess.Title) != "" {
				surf.Title = strings.TrimSpace(sess.Title)
			}
			w.host.SyncAgentAttachments()
		} else if ownerChat != nil {
			w.initDraftSideChatSubBlock(ownerChat, subBlk)
		}
	case RPKindWire:
		surf.Title = tx.RpSurfaceWireInspector()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindWireInspector, ownerChat)
		subBlk.Companion = true
		wireSessID := strings.TrimSpace(args.arg)
		if wireSessID == "" && ownerChat != nil {
			wireSessID = strings.TrimSpace(ownerChat.SessionID)
		}
		subBlk.SessionID = wireSessID
		subBlk.OwnerSessionID = wireSessID
		if ownerChat != nil {
			subBlk.OwnerChatBlockID = ownerChat.ID
		}
		surf.SubBlockID = subBlk.ID
		if wireSessID != "" {
			w.host.WireFetchTrace(wireSessID, true)
		}
	}
}

func (w *Controller) OpenRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg string, preview any, page any) string {
	if rpID == "" {
		return ""
	}
	wl := w.EnsureLayout()
	rpBlk := wl.Blocks[rpID]
	if rpBlk == nil {
		return ""
	}
	ownerChat := w.ResolveRightPanelOwnerChat(wl, rpBlk)
	rp := w.EnsureRightPanelPane(rpID)

	if kind == RPKindRemoteDesktop {
		return w.openRightPanelRemoteDesktop(anchorBlockID, arg, ownerChat)
	}
	if kind == RPKindFile {
		path := strings.TrimSpace(arg)
		if path == "" {
			return ""
		}
		_, root, _, _ := w.AgentBlockEffectiveServerAndRoot(ownerChat)
		if w.OpenFileInRightPanel(rpID, root, kit.FilePreviewTarget{Path: path}) {
			return rp.ActiveSurfaceID
		}
		return ""
	}

	args := rightPanelOpenArgs{
		rpID:          rpID,
		anchorBlockID: anchorBlockID,
		kind:          kind,
		arg:           arg,
		preview:       preview,
		page:          page,
	}
	// Singleton surfaces reuse an existing tab unless kind allows multiple (terminal, browser, side-chat, file).
	if reusedID, handled := w.tryReuseRightPanelSurface(wl, rp, ownerChat, args); handled {
		return reusedID
	}

	rp.NextSurfSeq++
	surfID := fmt.Sprintf("rps-%d", rp.NextSurfSeq)
	surf := &RightPanelSurface{
		ID:   surfID,
		Kind: kind,
	}

	w.initNewRightPanelSurface(rp, ownerChat, surf, args)

	rp.Surfaces = append(rp.Surfaces, surf)
	rp.ActiveSurfaceID = surf.ID
	rp.RevealSurfaceID = surf.ID
	if kind == RPKindSideChat && surf.SubBlockID != "" {
		w.host.FocusChatComposer(surf.SubBlockID)
		w.host.RecordWorkspaceNav()
	}
	w.host.InvalidateAllWindows()
	return surf.ID
}

func (w *Controller) OpenFileInRightPanel(rpID string, projectRoot string, target kit.FilePreviewTarget) bool {
	wl := w.EnsureLayout()
	rpBlk := wl.Blocks[rpID]
	if rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
		return false
	}
	rp := w.EnsureRightPanelPane(rpID)
	cleanPath := strings.TrimSpace(target.Path)
	if cleanPath == "" {
		return false
	}
	rel := cleanPath
	if projectRoot != "" {
		if r, err := filepath.Rel(projectRoot, cleanPath); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
	}
	for _, existing := range rp.Surfaces {
		if existing.Kind == RPKindFile && existing.FilePath == cleanPath && existing.SubBlockID != "" {
			rp.ActiveSurfaceID = existing.ID
			rp.RevealSurfaceID = existing.ID
			w.host.OpenPreviewTarget(existing.SubBlockID, target, projectRoot)
			w.host.InvalidateAllWindows()
			return true
		}
	}
	ownerChat := w.ResolveRightPanelOwnerChat(wl, rpBlk)
	subBlk := w.RegisterRightPanelSubBlock(rpID, kit.BlockKindFilePreview, ownerChat)
	subBlk.FilePath = cleanPath
	if target.ServerID == "" {
		target.ServerID = kit.ServerIDForBlock(rpBlk)
	}
	w.host.OpenPreviewTarget(subBlk.ID, target, projectRoot)

	rp.NextSurfSeq++
	surf := &RightPanelSurface{
		ID:         fmt.Sprintf("rps-%d", rp.NextSurfSeq),
		Kind:       RPKindFile,
		Title:      filepath.Base(cleanPath),
		SubBlockID: subBlk.ID,
		FilePath:   cleanPath,
		RelPath:    rel,
	}
	rp.Surfaces = append(rp.Surfaces, surf)
	rp.ActiveSurfaceID = surf.ID
	rp.RevealSurfaceID = surf.ID
	w.host.InvalidateAllWindows()
	return true
}

func (w *Controller) IsUntouchedDraftSideChat(subBlk *kit.UIBlock) bool {
	if w == nil || !kit.IsDraftSideChatBlock(subBlk) {
		return false
	}
	if !w.host.HasChatPane(subBlk.ID) {
		return true
	}
	draft, atts, media, skills, mentions, _, _, _, creating := w.host.ChatPaneDraftState(subBlk.ID)
	return strings.TrimSpace(draft) == "" && len(atts) == 0 && len(media) == 0 && len(skills) == 0 && len(mentions) == 0 && !creating
}

func (w *Controller) FocusActiveRightPanelSurface(rpID string) {
	if w == nil || rpID == "" || w.RightPanels == nil {
		return
	}
	rp := w.RightPanels[rpID]
	if rp == nil || rp.ActiveSurfaceID == "" {
		return
	}
	var active *RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID {
			active = s
			break
		}
	}
	if active == nil {
		return
	}
	wl := w.host.Layout()
	switch active.Kind {
	case RPKindSideChat:
		if active.SubBlockID != "" {
			w.host.FocusChatComposer(active.SubBlockID)
		}
	case RPKindTerminal:
		if active.SubBlockID != "" {
			w.host.TerminalMarkPendingFocus(active.SubBlockID, true)
		}
	case RPKindWire:
		if active.SubBlockID != "" && wl != nil {
			if subBlk := wl.Blocks[active.SubBlockID]; subBlk != nil {
				if sessID := kit.FirstNonEmptyString(subBlk.OwnerSessionID, subBlk.SessionID); sessID != "" {
					w.host.WireFetchTrace(sessID, false)
				}
			}
		}
	case RPKindRemoteDesktop:
		w.host.RDOnTabActivated(rpID, active.ID)
	}
}

func (w *Controller) ActivateRightPanelSurface(rpID string, rp *RightPanelPane, surfID string) bool {
	if w == nil || rp == nil || surfID == "" {
		return false
	}
	var matched *RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == surfID {
			matched = s
			break
		}
	}
	if matched == nil {
		return false
	}
	prevActive := rp.ActiveSurfaceID
	rp.ActiveSurfaceID = surfID
	rp.RevealSurfaceID = surfID
	if wl := w.host.Layout(); wl != nil {
		if win := wl.WindowContainingBlock(rpID); win != nil {
			win.FocusedBlockID = rpID
		}
	}
	if prevActive != surfID {
		w.host.RDOnTabDeactivated(rpID, prevActive)
	}
	w.FocusActiveRightPanelSurface(rpID)
	if matched.Kind == RPKindSideChat {
		w.host.SyncAgentAttachments()
	}
	w.host.RecordWorkspaceNav()
	w.host.InvalidateAllWindows()
	return true
}

func (w *Controller) CycleRightPanelSurface(rpID string, delta int) bool {
	if w == nil || rpID == "" || w.RightPanels == nil {
		return false
	}
	rp := w.RightPanels[rpID]
	if rp == nil || len(rp.Surfaces) < 2 {
		return false
	}
	idx := slices.IndexFunc(rp.Surfaces, func(s *RightPanelSurface) bool { return s.ID == rp.ActiveSurfaceID })
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(rp.Surfaces)) % len(rp.Surfaces)
	return w.ActivateRightPanelSurface(rpID, rp, rp.Surfaces[next].ID)
}

func (w *Controller) CycleFocusedRightPanelSurface(delta int) bool {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != kit.BlockKindRightPanel {
		return false
	}
	return w.CycleRightPanelSurface(blk.ID, delta)
}

func (w *Controller) SelectRightPanelSurfaceAt(rpID string, index int) bool {
	if w == nil || rpID == "" || w.RightPanels == nil || index < 0 {
		return false
	}
	rp := w.RightPanels[rpID]
	if rp == nil || len(rp.Surfaces) < 2 {
		return false
	}
	if index == 8 {
		index = len(rp.Surfaces) - 1
	}
	if index >= len(rp.Surfaces) {
		return false
	}
	return w.ActivateRightPanelSurface(rpID, rp, rp.Surfaces[index].ID)
}

func (w *Controller) MoveRightPanelSurface(rpID string, rp *RightPanelPane, surfID, targetID string, before bool) bool {
	if w == nil || rp == nil || surfID == "" || targetID == "" || surfID == targetID {
		return false
	}
	from := slices.IndexFunc(rp.Surfaces, func(s *RightPanelSurface) bool { return s.ID == surfID })
	to := slices.IndexFunc(rp.Surfaces, func(s *RightPanelSurface) bool { return s.ID == targetID })
	if from < 0 || to < 0 || from == to {
		return false
	}
	item := rp.Surfaces[from]
	rp.Surfaces = append(rp.Surfaces[:from], rp.Surfaces[from+1:]...)
	if from < to {
		to--
	}
	insertAt := to
	if !before {
		insertAt = to + 1
	}
	if insertAt < 0 {
		insertAt = 0
	}
	if insertAt > len(rp.Surfaces) {
		insertAt = len(rp.Surfaces)
	}
	rp.Surfaces = slices.Insert(rp.Surfaces, insertAt, item)
	rp.RevealSurfaceID = item.ID
	w.host.InvalidateAllWindows()
	return true
}

func (w *Controller) rightPanelOwnerKeyByID(rpID string) string {
	if w == nil || rpID == "" {
		return ""
	}
	if wl := w.host.Layout(); wl != nil {
		if rpBlk := wl.Blocks[rpID]; rpBlk != nil {
			win := wl.WindowContainingBlock(rpID)
			return w.rightPanelHiddenOwnerKey(win, rpBlk, nil)
		}
	}
	for ownerKey, hidden := range w.HiddenRightPanels {
		if hidden != nil && hidden.Block != nil && hidden.Block.ID == rpID {
			return ownerKey
		}
	}
	return ""
}

func (w *Controller) recordClosedRightPanelTab(rpID string, s *RightPanelSurface) {
	if w == nil || rpID == "" || s == nil {
		return
	}
	ownerKey := w.rightPanelOwnerKeyByID(rpID)
	if ownerKey == "" {
		return
	}
	entry := ClosedRightPanelTab{
		Kind:  s.Kind,
		Title: s.Title,
	}
	subBlk := w.FindBlockIncludingHidden(s.SubBlockID)
	switch s.Kind {
	case RPKindBrowser:
		if s.Page != nil {
			if pluginID, actionID, ok := w.host.ExtSidebarActionOf(s.Page); ok {
				entry.ExtPluginID = pluginID
				entry.ExtActionID = actionID
			} else {
				bURL, extPrev := w.host.ExtExtractBrowserInfo(s.Page)
				entry.BrowserURL = bURL
				entry.Arg = bURL
				entry.ExtPreview = extPrev
			}
		}
	case RPKindFile:
		if strings.TrimSpace(s.FilePath) == "" {
			return
		}
		entry.FilePath = s.FilePath
		entry.Arg = s.FilePath
	case RPKindDiff:
		if subBlk != nil {
			entry.Arg = strings.TrimSpace(subBlk.GitChangesBaseRef)
		}
	case RPKindPR:
		entry.PRNumber = s.PRNumber
		if s.PRNumber > 0 {
			entry.Arg = strconv.Itoa(s.PRNumber)
		}
	case RPKindDevice:
		entry.Device = w.host.SimDevCloneTarget(s.DevView)
	case RPKindRemoteDesktop:
		entry.Arg = w.host.RDEmbeddedHostArg(rpID, s.ID)
	case RPKindWire:
		if subBlk != nil {
			entry.Arg = kit.FirstNonEmptyString(subBlk.OwnerSessionID, subBlk.SessionID)
		}
	case RPKindSideChat:
		if subBlk == nil {
			return
		}
		if subBlk.SessionID != "" {
			sess, ok := w.host.FindSession(subBlk.SessionID)
			if !ok || sess.ArchivedAt != nil {
				return
			}
			entry.Arg = subBlk.SessionID
		} else if kit.IsDraftSideChatBlock(subBlk) {
			if w.IsUntouchedDraftSideChat(subBlk) {
				return
			}
			if w.host.HasChatPane(subBlk.ID) {
				draft, atts, media, skills, mentions, mOv, eOv, sOv, _ := w.host.ChatPaneDraftState(subBlk.ID)
				entry.DraftSide = &ClosedSideChatDraftSnapshot{
					Draft:           draft,
					Attachments:     atts,
					Media:           media,
					SelectedSkills:  skills,
					Mentions:        mentions,
					ModelOverride:   mOv,
					EffortOverride:  eOv,
					SandboxOverride: sOv,
				}
			}
		} else {
			return
		}
	case RPKindTerminal, RPKindFiles, RPKindPRs:
		// Reopen directly by kind.
	default:
		return
	}
	if w.ClosedRightPanelTabs == nil {
		w.ClosedRightPanelTabs = make(map[string][]ClosedRightPanelTab)
	}
	stack := append(w.ClosedRightPanelTabs[ownerKey], entry)
	if len(stack) > MaxClosedRightPanelTabs {
		stack = stack[len(stack)-MaxClosedRightPanelTabs:]
	}
	w.ClosedRightPanelTabs[ownerKey] = stack
}

func (w *Controller) HasClosedRightPanelTabs(win *kit.WorkspaceWindow, rpBlk *kit.UIBlock) bool {
	if w == nil || len(w.ClosedRightPanelTabs) == 0 {
		return false
	}
	ownerKey := w.rightPanelHiddenOwnerKey(win, rpBlk, nil)
	return ownerKey != "" && len(w.ClosedRightPanelTabs[ownerKey]) > 0
}

func (w *Controller) DestroyClosedRightPanelTabsForDraftBlock(chatBlockID string) {
	if w == nil || chatBlockID == "" || len(w.ClosedRightPanelTabs) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	for k := range w.ClosedRightPanelTabs {
		if strings.HasPrefix(k, prefix) {
			delete(w.ClosedRightPanelTabs, k)
		}
	}
}

func (w *Controller) ReopenLastClosedRightPanelTab(anchorBlockID string) bool {
	if w == nil || len(w.ClosedRightPanelTabs) == 0 {
		return false
	}
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(anchorBlockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return false
	}
	chatBlk := w.ResolveWorkspaceChatBlock(win, anchorBlockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[anchorBlockID]
	}
	if anchorBlk == nil {
		return false
	}
	var rpBlk *kit.UIBlock
	if blk := wl.Blocks[anchorBlockID]; blk != nil && blk.Kind == kit.BlockKindRightPanel {
		rpBlk = blk
	}
	ownerKey := w.rightPanelHiddenOwnerKey(win, rpBlk, anchorBlk)
	if ownerKey == "" {
		return false
	}
	stack := w.ClosedRightPanelTabs[ownerKey]
	for len(stack) > 0 {
		entry := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			delete(w.ClosedRightPanelTabs, ownerKey)
		} else {
			w.ClosedRightPanelTabs[ownerKey] = stack
		}

		var reopenedID string
		switch entry.Kind {
		case RPKindDevice:
			if entry.Device != nil {
				reopenedID = w.OpenRightPanelDeviceTarget(anchorBlk.ID, entry.Device)
			} else {
				reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindDevice, "")
			}
		case RPKindBrowser:
			if entry.ExtPluginID != "" && entry.ExtActionID != "" {
				reopenedID = w.OpenRightPanelExtensionAction(anchorBlk.ID, entry.ExtPluginID, entry.ExtActionID)
			} else if entry.ExtPreview != nil {
				reopenedID = w.OpenRightPanelSurfaceWithPreview(anchorBlk.ID, RPKindBrowser, entry.BrowserURL, entry.ExtPreview)
			} else {
				reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindBrowser, entry.BrowserURL)
			}
		case RPKindFile:
			reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindFile, entry.FilePath)
		case RPKindSideChat:
			if entry.DraftSide != nil {
				reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindSideChat, "")
				if reopenedID != "" {
					if openRP := w.FindOwnedRightPanelBlock(win, anchorBlk); openRP != nil {
						if rp := w.RightPanels[openRP.ID]; rp != nil {
							for _, s := range rp.Surfaces {
								if s.ID == reopenedID && s.SubBlockID != "" {
									w.host.RestoreChatPaneDraftState(s.SubBlockID, *entry.DraftSide)
									w.host.FocusChatComposer(s.SubBlockID)
									break
								}
							}
						}
					}
				}
			} else if entry.Arg != "" {
				sess, ok := w.host.FindSession(entry.Arg)
				if !ok || sess.ArchivedAt != nil || !sess.IsSideChat() {
					continue
				}
				reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindSideChat, entry.Arg)
			}
		default:
			reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, entry.Kind, entry.Arg)
		}
		if reopenedID != "" {
			if openRP := w.FindOwnedRightPanelBlock(win, anchorBlk); openRP != nil {
				w.FocusActiveRightPanelSurface(openRP.ID)
			}
			w.host.RecordWorkspaceNav()
			w.host.InvalidateAllWindows()
			return true
		}
	}
	return false
}

func (w *Controller) initDraftSideChatSubBlock(ownerChat *kit.UIBlock, subBlk *kit.UIBlock) {
	if w == nil || ownerChat == nil || subBlk == nil {
		return
	}
	parent, ok := w.host.FindSession(ownerChat.SessionID)
	if !ok {
		return
	}
	subBlk.SessionID = ""
	subBlk.Companion = true
	w.SetAuxiliaryBlockOwner(subBlk, parent.ID, "")
	subBlk.ProjectID = parent.ProjectID
	model, effort, sandbox := w.host.ResolvePaneTurnOptions(ownerChat)
	w.host.RestoreChatPaneDraftState(subBlk.ID, ClosedSideChatDraftSnapshot{
		ModelOverride: model, EffortOverride: effort, SandboxOverride: sandbox,
	})
	w.host.FocusChatComposer(subBlk.ID)
}
