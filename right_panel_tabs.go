package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (a *app) resolveRightPanelOwnerChat(wl *workspaceLayout, rpBlk *UIBlock) *UIBlock {
	if a == nil || wl == nil || rpBlk == nil {
		return nil
	}
	if win := wl.windowContainingBlock(rpBlk.ID); win != nil {
		if owner := a.owningChatBlockInWindow(win, rpBlk); owner != nil {
			return owner
		}
		return a.primaryChatBlockInWindow(win)
	}
	return nil
}

func (a *app) openRightPanelSurface(anchorBlockID string, kind string, arg string) string {
	return a.openRightPanelSurfaceWithPreview(anchorBlockID, kind, arg, nil)
}

func (a *app) openRightPanelSurfaceWithPreview(anchorBlockID string, kind string, arg string, preview *extensionArtifactPreview) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	return a.openRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg, preview, nil)
}

func (a *app) openRightPanelBrowserSurface(anchorBlockID string, browser *rightPanelSurface) string {
	if page := browser.InlineArtideck; page.rightPanelID != "" {
		if rp := a.paneMaps.rightPanels[page.rightPanelID]; rp != nil {
			wl := a.ensureLayout()
			if win := wl.windowContainingBlock(page.rightPanelID); win != nil {
				wl.focusWorkspaceBlock(win, page.rightPanelID)
				rp.activeSurfaceID = browser.ID
				rp.revealSurfaceID = browser.ID
				a.recordWorkspaceNav()
				return page.rightPanelID
			}
			if restoredID := a.ensureWorkspaceRightPanelOpen(anchorBlockID); restoredID == page.rightPanelID {
				rp.activeSurfaceID = browser.ID
				rp.revealSurfaceID = browser.ID
				a.recordWorkspaceNav()
				return page.rightPanelID
			}
		}
	}
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if a.openRightPanelSurfaceInPane(rpID, anchorBlockID, rpKindBrowser, browser.BrowserURL, browser.ExtensionPreview, browser) == "" {
		return ""
	}
	return rpID
}

type rightPanelOpenArgs struct {
	rpID          string
	anchorBlockID string
	kind          string
	arg           string
	preview       *extensionArtifactPreview
	browser       *rightPanelSurface
}

func (a *app) openRightPanelRemoteDesktop(anchorBlockID, arg string, ownerChat *UIBlock) string {
	if hostID := strings.TrimSpace(arg); hostID != "" {
		for _, rec := range a.enabledRemoteHosts() {
			if rec.ID == hostID || rec.HostID == hostID {
				return a.openRemoteDesktopHostEmbedded(rec, anchorBlockID)
			}
		}
	}
	if ownerChat != nil {
		if rec, ok := a.sessionRemoteDesktopHost(ownerChat); ok {
			return a.openRemoteDesktopHostEmbedded(rec, anchorBlockID)
		}
	}
	hosts := a.enabledRemoteHosts()
	switch len(hosts) {
	case 0:
		a.openSettingsCategory("devices")
		return ""
	case 1:
		return a.openRemoteDesktopHostEmbedded(hosts[0], anchorBlockID)
	default:
		st := a.remoteDesktopState()
		st.connMeta.openInSettings = false
		st.connMeta.pickerTargetBlockID = anchorBlockID
		st.pickerOpen = true
		a.invalidateAllWindows()
		return ""
	}
}

func (a *app) tryReuseRightPanelSurface(wl *workspaceLayout, rp *rightPanelPane, ownerChat *UIBlock, args rightPanelOpenArgs) (string, bool) {
	tx := a.msg()
	switch args.kind {
	case rpKindBrowser:
		for i, existing := range rp.surfaces {
			if existing.Kind != rpKindBrowser || !existing.ExtensionPreview.sameArtifact(args.preview) {
				continue
			}
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			if args.browser != nil && existing != args.browser {
				args.browser.ID = existing.ID
				rp.surfaces[i] = args.browser
				a.destroyRightPanelSurfaceResources(args.rpID, existing)
			} else if args.browser == nil && existing.InlineArtideck == nil && !existing.BrowserRefreshing {
				existing.ExtensionPreview = args.preview
				a.navigateRightPanelBrowser(existing, args.arg)
			}
			a.invalidateAllWindows()
			return existing.ID, true
		}
	case rpKindFiles, rpKindDiff, rpKindPRs, rpKindWire:
		for _, existing := range rp.surfaces {
			if existing.Kind == args.kind {
				rp.activeSurfaceID = existing.ID
				rp.revealSurfaceID = existing.ID
				if args.kind == rpKindDiff && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						if strings.TrimSpace(args.arg) != "" {
							subBlk.GitChangesBaseRef = strings.TrimSpace(args.arg)
						}
						a.refreshGitChangesPane(subBlk.ID, true)
					}
				} else if args.kind == rpKindWire && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						wireSessID := strings.TrimSpace(args.arg)
						if wireSessID == "" && ownerChat != nil {
							wireSessID = strings.TrimSpace(ownerChat.SessionID)
						}
						if wireSessID != "" {
							subBlk.SessionID = wireSessID
							subBlk.OwnerSessionID = wireSessID
							a.fetchCodexWireTrace(wireSessID, false)
						}
					}
				}
				a.invalidateAllWindows()
				return existing.ID, true
			}
		}
	case rpKindDevice:
		// Reuse an open unassigned Device picker tab (preserves TestRightPanelTabBarHorizontalScroll),
		// while allowing multiple independent Device tabs once existing tabs have attached devices.
		if strings.TrimSpace(args.arg) == "" {
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindDevice && existing.devView.DeviceTarget == nil {
					rp.activeSurfaceID = existing.ID
					rp.revealSurfaceID = existing.ID
					a.invalidateAllWindows()
					return existing.ID, true
				}
			}
		}
	case rpKindPR:
		wantNum, _ := strconv.Atoi(strings.TrimSpace(args.arg))
		if wantNum == 0 && rp.prOut.CurrentPR != nil {
			wantNum = rp.prOut.CurrentPR.Number
		}
		for _, existing := range rp.surfaces {
			if existing.Kind == rpKindPR && (wantNum == 0 || existing.PRNumber == wantNum) {
				rp.activeSurfaceID = existing.ID
				rp.revealSurfaceID = existing.ID
				a.invalidateAllWindows()
				return existing.ID, true
			}
		}
	case rpKindSideChat:
		if strings.TrimSpace(args.arg) != "" {
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.SessionID == args.arg {
						rp.activeSurfaceID = existing.ID
						rp.revealSurfaceID = existing.ID
						a.agent.ensurePaneView(subBlk.ID).compFocus.composerHandle.Focus()
						a.recordWorkspaceNav()
						a.invalidateAllWindows()
						return existing.ID, true
					}
				}
			}
		} else {
			if reason := a.agentSideChatDisabledReason(tx, ownerChat); reason != "" {
				a.actionBlockedToast(tx.RpSurfaceSideChat(), reason)
				a.invalidateAllWindows()
				return "", true
			}
			if ownerChat == nil {
				return "", true
			}
			if _, ok := a.agentFindSession(ownerChat.SessionID); !ok {
				return "", true
			}
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.OwnerSessionID == ownerChat.SessionID && a.isUntouchedDraftSideChat(subBlk) {
						rp.activeSurfaceID = existing.ID
						rp.revealSurfaceID = existing.ID
						a.agent.ensurePaneView(subBlk.ID).compFocus.composerHandle.Focus()
						a.recordWorkspaceNav()
						a.invalidateAllWindows()
						return existing.ID, true
					}
				}
			}
		}
	}
	return "", false
}

func (a *app) initNewRightPanelSurface(rp *rightPanelPane, ownerChat *UIBlock, surf *rightPanelSurface, args rightPanelOpenArgs) {
	tx := a.msg()
	switch args.kind {
	case rpKindBrowser:
		if args.browser != nil {
			break
		}
		surf.Title = tx.RpSurfaceBrowser()
		surf.ExtensionPreview = args.preview
		if args.preview != nil {
			surf.RelPath = "ext:" + args.preview.card.PluginID
		}
		initURL := strings.TrimSpace(args.arg)
		if anchorBlk := a.findBlockIncludingHidden(args.anchorBlockID); anchorBlk != nil {
			surf.BrowserNodeID = serverIDForBlock(anchorBlk)
		}
		surf.BrowserURL = initURL
		surf.BrowserDraft = initURL
		if initURL != "" {
			a.navigateRightPanelBrowser(surf, initURL)
		}
	case rpKindTerminal:
		surf.Title = tx.RpSurfaceTerminal()
		subBlk := a.registerRightPanelSubBlock(args.rpID, blockKindTerminal, ownerChat)
		a.initTerminalBlockDefaults(subBlk, ownerChat)
		v := a.ensureTerminalViewStruct(subBlk.ID)
		v.unreadBell = false
		v.pendingFocus = true
		surf.SubBlockID = subBlk.ID
	case rpKindFiles:
		surf.Title = tx.RpSurfaceFiles()
		subBlk := a.registerRightPanelSubBlock(args.rpID, blockKindExplorer, ownerChat)
		_, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		subBlk.ExplorerRoot = root
		subBlk.ExplorerExpanded = map[string]bool{}
		if root != "" {
			subBlk.ExplorerExpanded[root] = true
		}
		surf.SubBlockID = subBlk.ID
	case rpKindDiff:
		surf.Title = tx.RpSurfaceDiff()
		subBlk := a.registerRightPanelSubBlock(args.rpID, blockKindGitChanges, ownerChat)
		sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		base := strings.TrimSpace(args.arg)
		if base == "" {
			base = "HEAD"
		}
		subBlk.GitChangesBaseRef = base
		gp := a.ensureGitChangesPane(subBlk.ID)
		gp.serverID = sid
		gp.rootPath = root
		gp.baseRef = base
		surf.SubBlockID = subBlk.ID
		a.refreshGitChangesPane(subBlk.ID, true)
	case rpKindPR:
		num, _ := strconv.Atoi(strings.TrimSpace(args.arg))
		if num == 0 && rp.prOut.CurrentPR != nil {
			num = rp.prOut.CurrentPR.Number
		}
		surf.PRNumber = num
		if num > 0 {
			surf.Title = fmt.Sprintf("PR #%d", num)
		} else {
			surf.Title = tx.RpSurfacePR()
		}
		sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		a.ensureRightPanelPRs(args.rpID, rp, sid, root, false)
	case rpKindPRs:
		surf.Title = tx.RpSurfaceLinkedPRs()
		sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		a.ensureRightPanelPRs(args.rpID, rp, sid, root, true)
	case rpKindDevice:
		surf.Title = tx.RpSurfaceDevice()
		surf.devView.DevicePresentation = "phone"
		sid, _, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		a.ensureDeviceStateLoaded(sid, false)
	case rpKindSideChat:
		surf.Title = tx.RpSurfaceSideChat()
		subBlk := a.registerRightPanelSubBlock(args.rpID, blockKindAgentChat, ownerChat)
		subBlk.Companion = true
		surf.SubBlockID = subBlk.ID
		if existingSessID := strings.TrimSpace(args.arg); existingSessID != "" {
			a.switchBlockSession(subBlk, existingSessID)
			if sess, ok := a.agentFindSession(existingSessID); ok && strings.TrimSpace(sess.Title) != "" {
				surf.Title = strings.TrimSpace(sess.Title)
			}
			a.syncAgentAttachments()
		} else if ownerChat != nil {
			a.initDraftSideChatSubBlock(ownerChat, subBlk)
		}
	case rpKindWire:
		surf.Title = tx.RpSurfaceWireInspector()
		subBlk := a.registerRightPanelSubBlock(args.rpID, blockKindWireInspector, ownerChat)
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
			a.fetchCodexWireTrace(wireSessID, true)
		}
	}
}

func (a *app) openRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg string, preview *extensionArtifactPreview, browser *rightPanelSurface) string {
	if rpID == "" {
		return ""
	}
	wl := a.ensureLayout()
	rpBlk := wl.Blocks[rpID]
	if rpBlk == nil {
		return ""
	}
	ownerChat := a.resolveRightPanelOwnerChat(wl, rpBlk)
	rp := a.ensureRightPanelPane(rpID)

	if kind == rpKindRemoteDesktop {
		return a.openRightPanelRemoteDesktop(anchorBlockID, arg, ownerChat)
	}
	if kind == rpKindFile {
		path := strings.TrimSpace(arg)
		if path == "" {
			return ""
		}
		_, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		if a.openFileInRightPanel(rpID, root, filePreviewTarget{Path: path}) {
			return rp.activeSurfaceID
		}
		return ""
	}

	args := rightPanelOpenArgs{
		rpID:          rpID,
		anchorBlockID: anchorBlockID,
		kind:          kind,
		arg:           arg,
		preview:       preview,
		browser:       browser,
	}
	// Singleton surfaces reuse an existing tab unless kind allows multiple (terminal, browser, side-chat, file).
	if reusedID, handled := a.tryReuseRightPanelSurface(wl, rp, ownerChat, args); handled {
		return reusedID
	}

	rp.nextSurfSeq++
	surfID := fmt.Sprintf("rps-%d", rp.nextSurfSeq)
	surf := &rightPanelSurface{
		ID:   surfID,
		Kind: kind,
	}
	if browser != nil {
		surf = browser
		surf.ID = surfID
	}

	a.initNewRightPanelSurface(rp, ownerChat, surf, args)

	rp.surfaces = append(rp.surfaces, surf)
	rp.activeSurfaceID = surf.ID
	rp.revealSurfaceID = surf.ID
	if kind == rpKindSideChat && surf.SubBlockID != "" {
		a.agent.ensurePaneView(surf.SubBlockID).compFocus.composerHandle.Focus()
		a.recordWorkspaceNav()
	}
	a.invalidateAllWindows()
	return surf.ID
}

func (a *app) openFileInRightPanel(rpID string, projectRoot string, target filePreviewTarget) bool {
	wl := a.ensureLayout()
	rpBlk := wl.Blocks[rpID]
	if rpBlk == nil || rpBlk.Kind != blockKindRightPanel {
		return false
	}
	rp := a.ensureRightPanelPane(rpID)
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
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindFile && existing.FilePath == cleanPath && existing.SubBlockID != "" {
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			fp := a.ensureFilePreviewPane(existing.SubBlockID)
			a.openPreviewTargetFromPane(existing.SubBlockID, fp, target, projectRoot)
			a.invalidateAllWindows()
			return true
		}
	}
	ownerChat := a.resolveRightPanelOwnerChat(wl, rpBlk)
	subBlk := a.registerRightPanelSubBlock(rpID, blockKindFilePreview, ownerChat)
	subBlk.FilePath = cleanPath
	if target.ServerID == "" {
		target.ServerID = serverIDForBlock(rpBlk)
	}
	fp := a.ensureFilePreviewPane(subBlk.ID)
	a.openPreviewTargetFromPane(subBlk.ID, fp, target, projectRoot)

	rp.nextSurfSeq++
	surf := &rightPanelSurface{
		ID:         fmt.Sprintf("rps-%d", rp.nextSurfSeq),
		Kind:       rpKindFile,
		Title:      filepath.Base(cleanPath),
		SubBlockID: subBlk.ID,
		FilePath:   cleanPath,
		RelPath:    rel,
	}
	rp.surfaces = append(rp.surfaces, surf)
	rp.activeSurfaceID = surf.ID
	rp.revealSurfaceID = surf.ID
	a.invalidateAllWindows()
	return true
}

func (a *app) isUntouchedDraftSideChat(subBlk *UIBlock) bool {
	if a == nil || !isDraftSideChatBlock(subBlk) {
		return false
	}
	pv := a.agent.panes[subBlk.ID]
	if pv == nil {
		return true
	}
	return strings.TrimSpace(pv.draft) == "" &&
		len(pv.attachments) == 0 &&
		len(pv.media) == 0 &&
		len(pv.selectedSkills) == 0 &&
		len(pv.mentions) == 0 &&
		!pv.creating.creatingSession
}

func (a *app) focusActiveRightPanelSurface(rpID string) {
	if a == nil || rpID == "" || a.paneMaps.rightPanels == nil {
		return
	}
	rp := a.paneMaps.rightPanels[rpID]
	if rp == nil || rp.activeSurfaceID == "" {
		return
	}
	var active *rightPanelSurface
	for _, s := range rp.surfaces {
		if s.ID == rp.activeSurfaceID {
			active = s
			break
		}
	}
	if active == nil {
		return
	}
	wl := a.layout
	switch active.Kind {
	case rpKindSideChat:
		if active.SubBlockID != "" {
			a.agent.ensurePaneView(active.SubBlockID).compFocus.composerHandle.Focus()
		}
	case rpKindTerminal:
		if active.SubBlockID != "" {
			v := a.ensureTerminalViewStruct(active.SubBlockID)
			v.unreadBell = false
			v.pendingFocus = true
		}
	case rpKindWire:
		if active.SubBlockID != "" && wl != nil {
			if subBlk := wl.Blocks[active.SubBlockID]; subBlk != nil {
				if sessID := firstNonEmptyString(subBlk.OwnerSessionID, subBlk.SessionID); sessID != "" {
					a.fetchCodexWireTrace(sessID, false)
				}
			}
		}
	case rpKindRemoteDesktop:
		st := a.remoteDesktopState()
		if st.open && st.connMeta.embeddedRPBlockID == rpID && st.connMeta.embeddedSurfaceID == active.ID {
			if !st.softKB.pausedAt.IsZero() && st.softKB.pausedForBackground {
				a.resumeRemoteDesktop()
			}
			st.cursorClip.canvasPendingFocus = true
			a.syncRemoteDesktopNativeInteraction()
		}
	}
}

func (a *app) activateRightPanelSurface(rpID string, rp *rightPanelPane, surfID string) bool {
	if a == nil || rp == nil || surfID == "" {
		return false
	}
	found := false
	for _, s := range rp.surfaces {
		if s.ID == surfID {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	prevActive := rp.activeSurfaceID
	rp.activeSurfaceID = surfID
	rp.revealSurfaceID = surfID
	if wl := a.layout; wl != nil {
		if win := wl.windowContainingBlock(rpID); win != nil {
			win.FocusedBlockID = rpID
		}
	}
	if prevActive != surfID {
		st := a.remoteDesktopState()
		if st.open && st.connMeta.embeddedRPBlockID == rpID && st.connMeta.embeddedSurfaceID == prevActive {
			if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
				releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
			}
			a.syncRemoteDesktopNativeInteraction()
		}
	}
	a.focusActiveRightPanelSurface(rpID)
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}

func (a *app) cycleRightPanelSurface(rpID string, delta int) bool {
	if a == nil || rpID == "" || a.paneMaps.rightPanels == nil {
		return false
	}
	rp := a.paneMaps.rightPanels[rpID]
	if rp == nil || len(rp.surfaces) < 2 {
		return false
	}
	idx := slices.IndexFunc(rp.surfaces, func(s *rightPanelSurface) bool { return s.ID == rp.activeSurfaceID })
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(rp.surfaces)) % len(rp.surfaces)
	return a.activateRightPanelSurface(rpID, rp, rp.surfaces[next].ID)
}

func (a *app) cycleFocusedRightPanelSurface(delta int) bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindRightPanel {
		return false
	}
	return a.cycleRightPanelSurface(blk.ID, delta)
}

func (a *app) selectRightPanelSurfaceAt(rpID string, index int) bool {
	if a == nil || rpID == "" || a.paneMaps.rightPanels == nil || index < 0 {
		return false
	}
	rp := a.paneMaps.rightPanels[rpID]
	if rp == nil || len(rp.surfaces) < 2 {
		return false
	}
	if index == 8 {
		index = len(rp.surfaces) - 1
	}
	if index >= len(rp.surfaces) {
		return false
	}
	return a.activateRightPanelSurface(rpID, rp, rp.surfaces[index].ID)
}

func (a *app) moveRightPanelSurface(rpID string, rp *rightPanelPane, surfID, targetID string, before bool) bool {
	if a == nil || rp == nil || surfID == "" || targetID == "" || surfID == targetID {
		return false
	}
	from := slices.IndexFunc(rp.surfaces, func(s *rightPanelSurface) bool { return s.ID == surfID })
	to := slices.IndexFunc(rp.surfaces, func(s *rightPanelSurface) bool { return s.ID == targetID })
	if from < 0 || to < 0 || from == to {
		return false
	}
	item := rp.surfaces[from]
	rp.surfaces = append(rp.surfaces[:from], rp.surfaces[from+1:]...)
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
	if insertAt > len(rp.surfaces) {
		insertAt = len(rp.surfaces)
	}
	rp.surfaces = slices.Insert(rp.surfaces, insertAt, item)
	rp.revealSurfaceID = item.ID
	a.invalidateAllWindows()
	return true
}

func (a *app) rightPanelOwnerKeyByID(rpID string) string {
	if a == nil || rpID == "" {
		return ""
	}
	if wl := a.layout; wl != nil {
		if rpBlk := wl.Blocks[rpID]; rpBlk != nil {
			win := wl.windowContainingBlock(rpID)
			return a.rightPanelHiddenOwnerKey(win, rpBlk, nil)
		}
	}
	for ownerKey, hidden := range a.paneMaps.hiddenRightPanels {
		if hidden != nil && hidden.Block != nil && hidden.Block.ID == rpID {
			return ownerKey
		}
	}
	return ""
}

func (a *app) recordClosedRightPanelTab(rpID string, s *rightPanelSurface) {
	if a == nil || rpID == "" || s == nil {
		return
	}
	ownerKey := a.rightPanelOwnerKeyByID(rpID)
	if ownerKey == "" {
		return
	}
	entry := closedRightPanelTab{
		Kind:  s.Kind,
		Title: s.Title,
	}
	subBlk := a.findBlockIncludingHidden(s.SubBlockID)
	switch s.Kind {
	case rpKindBrowser:
		entry.BrowserURL = s.BrowserURL
		entry.Arg = s.BrowserURL
		entry.ExtPreview = s.ExtensionPreview
	case rpKindFile:
		if strings.TrimSpace(s.FilePath) == "" {
			return
		}
		entry.FilePath = s.FilePath
		entry.Arg = s.FilePath
	case rpKindDiff:
		if subBlk != nil {
			entry.Arg = strings.TrimSpace(subBlk.GitChangesBaseRef)
		}
	case rpKindPR:
		entry.PRNumber = s.PRNumber
		if s.PRNumber > 0 {
			entry.Arg = strconv.Itoa(s.PRNumber)
		}
	case rpKindDevice:
		if s.devView.DeviceTarget != nil {
			cp := *s.devView.DeviceTarget
			entry.Device = &cp
		}
	case rpKindRemoteDesktop:
		st := a.remoteDesktopState()
		if st.open && st.connMeta.embeddedRPBlockID == rpID && st.connMeta.embeddedSurfaceID == s.ID {
			entry.Arg = firstNonEmptyString(st.recordID, st.hostID)
		}
	case rpKindWire:
		if subBlk != nil {
			entry.Arg = firstNonEmptyString(subBlk.OwnerSessionID, subBlk.SessionID)
		}
	case rpKindSideChat:
		if subBlk == nil {
			return
		}
		if subBlk.SessionID != "" {
			sess, ok := a.agentFindSession(subBlk.SessionID)
			if !ok || sess.ArchivedAt != nil {
				return
			}
			entry.Arg = subBlk.SessionID
		} else if isDraftSideChatBlock(subBlk) {
			if a.isUntouchedDraftSideChat(subBlk) {
				return
			}
			if pv := a.agent.panes[subBlk.ID]; pv != nil {
				entry.DraftSide = &closedSideChatDraftSnapshot{
					Draft:           pv.draft,
					Attachments:     slices.Clone(pv.attachments),
					Media:           slices.Clone(pv.media),
					SelectedSkills:  slices.Clone(pv.selectedSkills),
					Mentions:        slices.Clone(pv.mentions),
					ModelOverride:   pv.pickerUI.modelOverride,
					EffortOverride:  pv.pickerUI.effortOverride,
					SandboxOverride: pv.pickerUI.sandboxOverride,
				}
			}
		} else {
			return
		}
	case rpKindTerminal, rpKindFiles, rpKindPRs:
		// Reopen directly by kind.
	default:
		return
	}
	if a.paneMaps.closedRightPanelTabs == nil {
		a.paneMaps.closedRightPanelTabs = make(map[string][]closedRightPanelTab)
	}
	stack := append(a.paneMaps.closedRightPanelTabs[ownerKey], entry)
	if len(stack) > maxClosedRightPanelTabs {
		stack = stack[len(stack)-maxClosedRightPanelTabs:]
	}
	a.paneMaps.closedRightPanelTabs[ownerKey] = stack
}

func (a *app) hasClosedRightPanelTabs(win *WorkspaceWindow, rpBlk *UIBlock) bool {
	if a == nil || len(a.paneMaps.closedRightPanelTabs) == 0 {
		return false
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, rpBlk, nil)
	return ownerKey != "" && len(a.paneMaps.closedRightPanelTabs[ownerKey]) > 0
}

func (a *app) destroyClosedRightPanelTabsForDraftBlock(chatBlockID string) {
	if a == nil || chatBlockID == "" || len(a.paneMaps.closedRightPanelTabs) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	for k := range a.paneMaps.closedRightPanelTabs {
		if strings.HasPrefix(k, prefix) {
			delete(a.paneMaps.closedRightPanelTabs, k)
		}
	}
}

func (a *app) reopenLastClosedRightPanelTab(anchorBlockID string) bool {
	if a == nil || len(a.paneMaps.closedRightPanelTabs) == 0 {
		return false
	}
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(anchorBlockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return false
	}
	chatBlk := a.resolveWorkspaceChatBlock(win, anchorBlockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[anchorBlockID]
	}
	if anchorBlk == nil {
		return false
	}
	var rpBlk *UIBlock
	if blk := wl.Blocks[anchorBlockID]; blk != nil && blk.Kind == blockKindRightPanel {
		rpBlk = blk
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, rpBlk, anchorBlk)
	if ownerKey == "" {
		return false
	}
	stack := a.paneMaps.closedRightPanelTabs[ownerKey]
	for len(stack) > 0 {
		entry := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			delete(a.paneMaps.closedRightPanelTabs, ownerKey)
		} else {
			a.paneMaps.closedRightPanelTabs[ownerKey] = stack
		}

		var reopenedID string
		switch entry.Kind {
		case rpKindDevice:
			if entry.Device != nil {
				reopenedID = a.openRightPanelDeviceTarget(anchorBlk.ID, *entry.Device)
			} else {
				reopenedID = a.openRightPanelSurface(anchorBlk.ID, rpKindDevice, "")
			}
		case rpKindBrowser:
			if entry.ExtPreview != nil {
				reopenedID = a.openRightPanelSurfaceWithPreview(anchorBlk.ID, rpKindBrowser, entry.BrowserURL, entry.ExtPreview)
			} else {
				reopenedID = a.openRightPanelSurface(anchorBlk.ID, rpKindBrowser, entry.BrowserURL)
			}
		case rpKindFile:
			reopenedID = a.openRightPanelSurface(anchorBlk.ID, rpKindFile, entry.FilePath)
		case rpKindSideChat:
			if entry.DraftSide != nil {
				reopenedID = a.openRightPanelSurface(anchorBlk.ID, rpKindSideChat, "")
				if reopenedID != "" {
					if openRP := a.findOwnedRightPanelBlock(win, anchorBlk); openRP != nil {
						if rp := a.paneMaps.rightPanels[openRP.ID]; rp != nil {
							for _, s := range rp.surfaces {
								if s.ID == reopenedID && s.SubBlockID != "" {
									pv := a.agent.ensurePaneView(s.SubBlockID)
									pv.draft = entry.DraftSide.Draft
									pv.attachments = slices.Clone(entry.DraftSide.Attachments)
									pv.media = slices.Clone(entry.DraftSide.Media)
									pv.selectedSkills = slices.Clone(entry.DraftSide.SelectedSkills)
									pv.mentions = slices.Clone(entry.DraftSide.Mentions)
									if entry.DraftSide.ModelOverride != "" {
										pv.pickerUI.modelOverride = entry.DraftSide.ModelOverride
									}
									if entry.DraftSide.EffortOverride != "" {
										pv.pickerUI.effortOverride = entry.DraftSide.EffortOverride
									}
									if entry.DraftSide.SandboxOverride != "" {
										pv.pickerUI.sandboxOverride = entry.DraftSide.SandboxOverride
									}
									pv.compFocus.composerHandle.Focus()
									break
								}
							}
						}
					}
				}
			} else if entry.Arg != "" {
				sess, ok := a.agentFindSession(entry.Arg)
				if !ok || sess.ArchivedAt != nil {
					continue
				}
				reopenedID = a.openRightPanelSurface(anchorBlk.ID, rpKindSideChat, entry.Arg)
			}
		default:
			reopenedID = a.openRightPanelSurface(anchorBlk.ID, entry.Kind, entry.Arg)
		}
		if reopenedID != "" {
			if openRP := a.findOwnedRightPanelBlock(win, anchorBlk); openRP != nil {
				a.focusActiveRightPanelSurface(openRP.ID)
			}
			a.recordWorkspaceNav()
			a.invalidateAllWindows()
			return true
		}
	}
	return false
}

func (a *app) initDraftSideChatSubBlock(ownerChat *UIBlock, subBlk *UIBlock) {
	if a == nil || ownerChat == nil || subBlk == nil {
		return
	}
	parent, ok := a.agentFindSession(ownerChat.SessionID)
	if !ok {
		return
	}
	subBlk.SessionID = ""
	subBlk.Companion = true
	a.setAuxiliaryBlockOwner(subBlk, parent.ID, "")
	subBlk.ProjectID = parent.ProjectID
	ownerPV := a.agent.ensurePaneView(ownerChat.ID)
	model, effort, sandbox, _ := a.agentResolvePaneTurnOptions(ownerChat, ownerPV)
	subPV := a.agent.ensurePaneView(subBlk.ID)
	subPV.pickerUI.modelOverride = model
	subPV.pickerUI.effortOverride = effort
	subPV.pickerUI.sandboxOverride = sandbox
	subPV.compFocus.composerHandle.Focus()
}
