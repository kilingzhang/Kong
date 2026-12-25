package workspace

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"slices"
	"strconv"
	"strings"
)

func (w *Controller) ResolveRightPanelOwnerChat(wl *kit.WorkspaceLayout, rpBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil || wl == nil || rpBlk == nil {
		return nil
	}
	if kit.IsStandaloneWorkbenchBlock(rpBlk) {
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

func (w *Controller) resolveRightPanelContext(wl *kit.WorkspaceLayout, rpBlk, ownerChat *kit.UIBlock) (sid, root string, proj agentproto.Project, hasProj bool) {
	if ownerChat == nil && rpBlk != nil && !kit.IsStandaloneWorkbenchBlock(rpBlk) {
		ownerChat = w.ResolveRightPanelOwnerChat(wl, rpBlk)
	}
	if ownerChat != nil {
		return w.AgentBlockEffectiveServerAndRoot(ownerChat)
	}
	if rpBlk != nil {
		return w.AgentBlockEffectiveServerAndRoot(rpBlk)
	}
	return kit.LocalServerID, "", agentproto.Project{}, false
}

func (w *Controller) OpenRightPanelSurface(anchorBlockID string, kind string, arg string) string {
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	return w.OpenRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg, nil)
}

func (w *Controller) OpenRightPanelBrowserSurface(anchorBlockID string, page any) string {
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	if w.OpenRightPanelSurfaceInPane(rpID, anchorBlockID, RPKindBrowser, w.host.BrowserPageURL(page), page) == "" {
		return ""
	}
	return rpID
}

type rightPanelOpenArgs struct {
	rpID          string
	anchorBlockID string
	kind          string
	arg           string
	page          any
}

func (w *Controller) openRightPanelRemoteDesktop(anchorBlockID, arg string, ownerChat *kit.UIBlock) string {
	if strings.TrimSpace(arg) == "" && ownerChat == nil {
		if blk := w.FindBlockIncludingHidden(anchorBlockID); blk != nil {
			if sid := kit.ServerIDForBlock(blk); sid != kit.LocalServerID {
				arg = sid
			}
		}
	}
	return w.host.RDOpenHostEmbedded(arg, ownerChat, anchorBlockID)
}

// syncBrowserTitle copies the live page title onto its tab.
func (w *Controller) syncBrowserTitle(s *RightPanelSurface) {
	if title := w.host.BrowserPageTitle(s.Page); title != "" {
		s.Title = title
	}
}

func (w *Controller) tryReuseRightPanelSurface(wl *kit.WorkspaceLayout, rp *RightPanelPane, ownerChat *kit.UIBlock, args rightPanelOpenArgs) (string, bool) {
	tx := w.host.Msg()
	reuse := func(s *RightPanelSurface) (string, bool) {
		rp.ActiveSurfaceID, rp.RevealSurfaceID = s.ID, s.ID
		w.host.InvalidateAllWindows()
		return s.ID, true
	}
	switch args.kind {
	case RPKindChat:
		for _, s := range rp.Surfaces {
			if sub := wl.Blocks[s.SubBlockID]; s.Kind == RPKindChat && sub != nil && sub.SessionID == args.arg {
				return reuse(s)
			}
		}
	case RPKindTask:
		for _, s := range rp.Surfaces {
			if s.Kind == RPKindTask && s.IssueID == args.arg {
				return reuse(s)
			}
		}
	case RPKindLinkTasks:
		for _, s := range rp.Surfaces {
			if s.Kind == RPKindLinkTasks {
				return reuse(s)
			}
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
			w.syncBrowserTitle(surf)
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
		surf.Page = w.host.BrowserNewPage(surf.Title, initURL, nodeID)
		if initURL != "" {
			w.host.BrowserNavigate(surf.Page, initURL)
		}
		w.syncBrowserTitle(surf)
	case RPKindTerminal:
		surf.Title = tx.RpSurfaceTerminal()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindTerminal, ownerChat)
		if args.arg != "" {
			w.host.InitTerminalBlockOn(subBlk, args.arg)
		} else {
			w.host.InitTerminalBlockDefaults(subBlk, ownerChat)
		}
		w.host.TerminalMarkPendingFocus(subBlk.ID, true)
		surf.SubBlockID = subBlk.ID
	case RPKindFiles:
		surf.Title = tx.RpSurfaceFiles()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindExplorer, ownerChat)
		wl := w.EnsureLayout()
		_, root, _, _ := w.resolveRightPanelContext(wl, wl.Blocks[args.rpID], ownerChat)
		subBlk.ExplorerRoot = root
		subBlk.ExplorerExpanded = map[string]bool{}
		if root != "" && root != "~" {
			subBlk.ExplorerExpanded[root] = true
		}
		surf.SubBlockID = subBlk.ID
	case RPKindDiff:
		surf.Title = tx.RpSurfaceDiff()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindGitChanges, ownerChat)
		wl := w.EnsureLayout()
		sid, root, _, _ := w.resolveRightPanelContext(wl, wl.Blocks[args.rpID], ownerChat)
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
			surf.Title = tx.RequestName(rp.PROut.CodeHost, strconv.Itoa(num))
		} else {
			surf.Title = tx.RpSurfacePR(rp.PROut.CodeHost)
		}
		wl := w.EnsureLayout()
		sid, root, _, _ := w.resolveRightPanelContext(wl, wl.Blocks[args.rpID], ownerChat)
		w.ensureRightPanelPRs(args.rpID, rp, sid, root, false)
	case RPKindPRs:
		surf.Title = tx.RpSurfaceLinkedPRs(rp.PROut.CodeHost)
		wl := w.EnsureLayout()
		sid, root, _, _ := w.resolveRightPanelContext(wl, wl.Blocks[args.rpID], ownerChat)
		w.ensureRightPanelPRs(args.rpID, rp, sid, root, true)
	case RPKindDevice:
		surf.Title = tx.RpSurfaceDevice()
		w.host.SimDevInitUnassignedView(&surf.DevView, "phone")
		wl := w.EnsureLayout()
		sid, _, _, _ := w.resolveRightPanelContext(wl, wl.Blocks[args.rpID], ownerChat)
		w.host.SimDevEnsureLoaded(sid)
	case RPKindSideChat:
		surf.Title = tx.RpSurfaceSideChat()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindAgentChat, ownerChat)
		subBlk.Companion = true
		surf.SubBlockID = subBlk.ID
		if existingSessID := strings.TrimSpace(args.arg); existingSessID != "" {
			w.host.SwitchBlockSession(subBlk, existingSessID)
			if sess, ok := w.host.FindSession(existingSessID); ok && strings.TrimSpace(sess.Title) != "" {
				surf.Title = strings.TrimSpace(citation.PromptDisplayText(sess.Title))
			}
			w.host.SyncAgentAttachments()
		} else if ownerChat != nil {
			w.initDraftSideChatSubBlock(ownerChat, subBlk)
		}
	case RPKindChat:
		surf.Title = tx.MobileTabSessions()
		subBlk := w.RegisterRightPanelSubBlock(args.rpID, kit.BlockKindAgentChat, nil)
		surf.SubBlockID = subBlk.ID
		w.host.SwitchBlockSession(subBlk, args.arg)
		w.host.SyncAgentAttachments()
		w.host.MarkVisibleActiveSessionRead()
	case RPKindTask:
		surf.IssueID, surf.Title = args.arg, tx.IssuesTitle()
	case RPKindLinkTasks:
		surf.Title = tx.IssueLinkAutomatically()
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

func (w *Controller) OpenRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg string, page any) string {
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
		_, root, _, _ := w.resolveRightPanelContext(wl, rpBlk, ownerChat)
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
	if kind == RPKindBrowser && surf.Page != nil && strings.TrimSpace(w.host.BrowserPageURL(surf.Page)) == "" {
		w.host.BrowserFocusAddress(surf.Page)
	}
	w.host.InvalidateAllWindows()
	return surf.ID
}

// showTab switches rpID to its first tab that match accepts.
func (w *Controller) showTab(rpID string, match func(*RightPanelSurface) bool) *RightPanelSurface {
	rp := w.RightPanels[rpID]
	if rp == nil {
		return nil
	}
	for _, s := range rp.Surfaces {
		if match(s) {
			rp.ActiveSurfaceID = s.ID
			rp.RevealSurfaceID = s.ID
			w.host.InvalidateAllWindows()
			return s
		}
	}
	return nil
}

// ShowBrowserTab opens blockID's Right Panel on the browser tab whose page
// match accepts.
func (w *Controller) ShowBrowserTab(blockID string, match func(page any) bool) bool {
	return w.showTab(w.EnsureWorkspaceRightPanelOpen(blockID), func(s *RightPanelSurface) bool {
		return s.Kind == RPKindBrowser && match(s.Page)
	}) != nil
}

// ShowOpenFileTab switches to the Right Panel tab already showing target's file.
func (w *Controller) ShowOpenFileTab(rpID, projectRoot string, target kit.FilePreviewTarget) bool {
	path := kit.CleanRemoteOrLocalPath(target.Path)
	tab := w.showTab(rpID, func(s *RightPanelSurface) bool {
		return s.Kind == RPKindFile && kit.CleanRemoteOrLocalPath(s.FilePath) == path && s.SubBlockID != ""
	})
	if tab == nil {
		return false
	}
	w.host.OpenPreviewTarget(tab.SubBlockID, target, projectRoot)
	return true
}

// SyncRightPanelFileTab names a file tab after the file it now shows; following
// a link inside a preview moves the tab to another file.
func (w *Controller) SyncRightPanelFileTab(subBlockID, path string) {
	rp := w.RightPanels[w.RightPanelOwningSubBlock(subBlockID)]
	if rp == nil {
		return
	}
	for _, s := range rp.Surfaces {
		if s.Kind == RPKindFile && s.SubBlockID == subBlockID {
			s.FilePath = path
			s.Title = kit.RemotePathBase(path)
		}
	}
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
	if w.ShowOpenFileTab(rpID, projectRoot, target) {
		return true
	}
	ownerChat := w.ResolveRightPanelOwnerChat(wl, rpBlk)
	subBlk := w.RegisterRightPanelSubBlock(rpID, kit.BlockKindFilePreview, ownerChat)
	subBlk.FilePath = cleanPath
	if target.ServerID == "" {
		if ownerChat != nil {
			target.ServerID, _, _, _ = w.AgentBlockEffectiveServerAndRoot(ownerChat)
		} else {
			target.ServerID = kit.ServerIDForBlock(rpBlk)
		}
	}
	w.host.OpenPreviewTarget(subBlk.ID, target, projectRoot)

	rp.NextSurfSeq++
	surf := &RightPanelSurface{
		ID:         fmt.Sprintf("rps-%d", rp.NextSurfSeq),
		Kind:       RPKindFile,
		Title:      kit.RemotePathBase(cleanPath),
		SubBlockID: subBlk.ID,
		FilePath:   cleanPath,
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
	d, creating := w.host.ChatPaneDraftState(subBlk.ID)
	return strings.TrimSpace(d.Draft) == "" && len(d.Attachments) == 0 && len(d.Media) == 0 && len(d.SelectedSkills) == 0 && len(d.Mentions) == 0 && !creating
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
	case RPKindSideChat, RPKindChat:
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
	if matched.Kind == RPKindSideChat || matched.Kind == RPKindChat {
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
			entry.BrowserURL = w.host.BrowserPageURL(s.Page)
			entry.Arg = entry.BrowserURL
		}
	case RPKindFile:
		// A turn diff has no file to reopen; its own button brings it back.
		if strings.TrimSpace(s.FilePath) == "" || (subBlk != nil && subBlk.TurnDiffSessionID != "") {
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
				snap, _ := w.host.ChatPaneDraftState(subBlk.ID)
				entry.DraftSide = &snap
			}
		} else {
			return
		}
	case RPKindChat:
		if subBlk == nil || subBlk.SessionID == "" {
			return
		}
		entry.Arg = subBlk.SessionID
	case RPKindTask:
		entry.Arg = s.IssueID
	case RPKindTerminal:
		if subBlk != nil && w.host.Layout() != nil {
			owner := w.ResolveRightPanelOwnerChat(w.host.Layout(), w.FindBlockIncludingHidden(rpID))
			if owner != nil {
				sid, _, _, _ := w.AgentBlockEffectiveServerAndRoot(owner)
				entry.Arg = w.terminalElsewhere(w.host.Layout(), s, sid)
			}
		}
	case RPKindFiles, RPKindPRs, RPKindLinkTasks:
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
			reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindBrowser, entry.BrowserURL)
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
		case RPKindChat:
			if sess, ok := w.host.FindSession(entry.Arg); !ok || sess.ArchivedAt != nil {
				continue
			}
			reopenedID = w.OpenRightPanelSurface(anchorBlk.ID, RPKindChat, entry.Arg)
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
	// A new draft has no picks of its own, so it follows the main composer.
	w.host.RestoreChatPaneDraftState(subBlk.ID, ClosedSideChatDraftSnapshot{})
	w.host.FocusChatComposer(subBlk.ID)
}
