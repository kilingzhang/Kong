package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

const (
	rpKindBrowser       = "preview"
	rpKindTerminal      = "terminal"
	rpKindFiles         = "files"
	rpKindFile          = "file"
	rpKindDiff          = "diff"
	rpKindPR            = "pull-request"
	rpKindPRs           = "pull-requests"
	rpKindDevice        = "device"
	rpKindRemoteDesktop = "remote-desktop"
	rpKindSideChat      = "side-chat"
	rpKindWire          = "wire-inspector"
)

type rightPanelSurface struct {
	ID           string
	Kind         string
	Title        string
	SubBlockID   string
	FilePath     string
	RelPath      string
	PRNumber     int
	BrowserURL   string
	BrowserDraft string
	BrowserErr   string
	BrowserView  *mygo.WebView
}

type simDeviceItem struct {
	UDID    string
	Name    string
	Runtime string
	State   string // "Booted", "Shutdown", etc.
}

type rightPanelPane struct {
	surfaces        []*rightPanelSurface
	activeSurfaceID string
	addMenuOpen     bool
	browserMenuOpen bool
	highlightIdx    int
	nextSurfSeq     int
	tabScroll       ui.ScrollState

	prServerID  string
	prRootPath  string
	prLoading   bool
	prLoaded    bool
	prFetchedAt time.Time
	prOut       kongd.FSGitPullRequestsOutput
	prScroll    ui.ScrollState

	simLoading bool
	simLoaded  bool
	simDevices []simDeviceItem
	simErr     string
	devScroll  ui.ScrollState
}

func newRightPanelPane() *rightPanelPane {
	return &rightPanelPane{
		highlightIdx: -1,
	}
}

func (a *app) ensureRightPanelPane(blockID string) *rightPanelPane {
	if a.rightPanels == nil {
		a.rightPanels = make(map[string]*rightPanelPane)
	}
	rp := a.rightPanels[blockID]
	if rp == nil {
		rp = newRightPanelPane()
		a.rightPanels[blockID] = rp
	}
	return rp
}

func (a *app) destroyRightPanelSurfaceResources(rpBlockID string, s *rightPanelSurface) {
	if a == nil || s == nil {
		return
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserView.Destroy()
	}
	s.BrowserView = nil
	if s.SubBlockID != "" {
		delete(a.rpSubBlockParents, s.SubBlockID)
		if wl := a.layout; wl != nil {
			if subBlk := wl.Blocks[s.SubBlockID]; subBlk != nil && subBlk.Kind == blockKindWireInspector {
				a.closeWireInspectorBlock(subBlk)
			}
			a.deletePaneBlock(s.SubBlockID)
			delete(wl.Blocks, s.SubBlockID)
		}
		s.SubBlockID = ""
	}
}

func (a *app) destroyRightPanelPane(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	rp := a.rightPanels[blockID]
	if rp != nil {
		for _, s := range rp.surfaces {
			a.destroyRightPanelSurfaceResources(blockID, s)
		}
	}
	delete(a.rightPanels, blockID)
}

func (a *app) rightPanelOwningSubBlock(subBlockID string) string {
	if a == nil || subBlockID == "" || a.rpSubBlockParents == nil {
		return ""
	}
	return a.rpSubBlockParents[subBlockID]
}

func (a *app) registerRightPanelSubBlock(rpBlockID string, kind string, ownerChat *UIBlock) *UIBlock {
	wl := a.ensureLayout()
	subBlk := wl.createBlock(kind)
	if ownerChat != nil {
		sid, _, proj, hasProj := a.agentBlockEffectiveServerAndRoot(ownerChat)
		subBlk.ServerID = sid
		if hasProj {
			subBlk.ProjectID = proj.ID
		}
		a.bindAuxiliaryBlockOwnerFromAnchor(subBlk, ownerChat)
	}
	if a.rpSubBlockParents == nil {
		a.rpSubBlockParents = make(map[string]string)
	}
	a.rpSubBlockParents[subBlk.ID] = rpBlockID
	return subBlk
}

func (a *app) findOwnedRightPanelBlock(win *WorkspaceWindow, chatBlk *UIBlock) *UIBlock {
	if a == nil || win == nil {
		return nil
	}
	wl := a.ensureLayout()
	singleChat := a.countPrimaryChatBlocksInWindow(win) <= 1
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			cand := wl.Blocks[id]
			if cand == nil || cand.Kind != blockKindRightPanel {
				continue
			}
			if chatBlk == nil || singleChat {
				return cand
			}
			if owned, _ := a.blockBelongsToChatSlot(win, cand, chatBlk, chatBlk.SessionID, singleChat); owned {
				return cand
			}
		}
	}
	return nil
}

func (a *app) toggleWorkspaceRightPanel(blockID string) string {
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return ""
	}
	chatBlk := a.resolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return ""
	}
	if blk := wl.Blocks[blockID]; blk != nil && blk.Kind == blockKindRightPanel {
		if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
			anchorBlk = owner
		}
		if win.ZoomedBlockID == blk.ID {
			win.ZoomedBlockID = ""
		}
		wl.closeBlock(blk.ID)
		if anchorBlk != nil && anchorBlk.ID != blk.ID {
			win.FocusedBlockID = anchorBlk.ID
		}
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return ""
	}
	if existing := a.findOwnedRightPanelBlock(win, anchorBlk); existing != nil {
		if win.ZoomedBlockID == existing.ID {
			win.ZoomedBlockID = ""
		}
		wl.closeBlock(existing.ID)
		win.FocusedBlockID = anchorBlk.ID
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return ""
	}
	return a.ensureWorkspaceRightPanelOpen(anchorBlk.ID)
}

func (a *app) ensureWorkspaceRightPanelOpen(blockID string) string {
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return ""
	}
	chatBlk := a.resolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return ""
	}
	if existing := a.findOwnedRightPanelBlock(win, anchorBlk); existing != nil {
		for _, l := range win.Layers {
			if l == nil {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, existing.ID) {
				l.Minimized = false
				break
			}
		}
		sid, _, proj, hasProj := a.agentBlockEffectiveServerAndRoot(anchorBlk)
		existing.ServerID = sid
		if hasProj {
			existing.ProjectID = proj.ID
		}
		win.FocusedBlockID = existing.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != existing.ID {
			win.ZoomedBlockID = ""
		}
		a.ensureRightPanelPane(existing.ID)
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return existing.ID
	}

	// Place right panel at the right of the window's chat split.
	newID := wl.splitBlockSideWithPercent(anchorBlk.ID, "right", blockKindRightPanel, goldenSplitPct)
	if newID == "" {
		return ""
	}
	rpBlk := wl.Blocks[newID]
	if rpBlk != nil {
		sid, _, proj, hasProj := a.agentBlockEffectiveServerAndRoot(anchorBlk)
		rpBlk.ServerID = sid
		if hasProj {
			rpBlk.ProjectID = proj.ID
		}
		a.bindAuxiliaryBlockOwnerFromAnchor(rpBlk, anchorBlk)
		a.ensureRightPanelPane(rpBlk.ID)
	}
	win.FocusedBlockID = newID
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return newID
}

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
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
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
	tx := a.msg()

	if kind == rpKindRemoteDesktop {
		if ownerChat != nil {
			a.openRemoteDesktopForBlock(ownerChat)
		}
		return ""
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

	// Singleton surfaces reuse an existing tab unless kind allows multiple (terminal, browser, side-chat, file).
	switch kind {
	case rpKindFiles, rpKindDiff, rpKindPRs, rpKindDevice, rpKindWire:
		for _, existing := range rp.surfaces {
			if existing.Kind == kind {
				rp.activeSurfaceID = existing.ID
				if kind == rpKindDiff && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						if strings.TrimSpace(arg) != "" {
							subBlk.GitChangesBaseRef = strings.TrimSpace(arg)
						}
						a.refreshGitChangesPane(subBlk.ID, true)
					}
				} else if kind == rpKindWire && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil {
						wireSessID := strings.TrimSpace(arg)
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
				return existing.ID
			}
		}
	case rpKindPR:
		wantNum, _ := strconv.Atoi(strings.TrimSpace(arg))
		if wantNum == 0 && rp.prOut.CurrentPR != nil {
			wantNum = rp.prOut.CurrentPR.Number
		}
		for _, existing := range rp.surfaces {
			if existing.Kind == rpKindPR && (wantNum == 0 || existing.PRNumber == wantNum) {
				rp.activeSurfaceID = existing.ID
				a.invalidateAllWindows()
				return existing.ID
			}
		}
	case rpKindSideChat:
		if strings.TrimSpace(arg) != "" {
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.SessionID == arg {
						rp.activeSurfaceID = existing.ID
						a.invalidateAllWindows()
						return existing.ID
					}
				}
			}
		}
	}

	rp.nextSurfSeq++
	surfID := fmt.Sprintf("rps-%d", rp.nextSurfSeq)
	surf := &rightPanelSurface{
		ID:   surfID,
		Kind: kind,
	}

	switch kind {
	case rpKindBrowser:
		surf.Title = tx.RpSurfaceBrowser()
		initURL := strings.TrimSpace(arg)
		surf.BrowserURL = initURL
		surf.BrowserDraft = initURL
	case rpKindTerminal:
		surf.Title = tx.RpSurfaceTerminal()
		subBlk := a.registerRightPanelSubBlock(rpID, blockKindTerminal, ownerChat)
		a.initTerminalBlockDefaults(subBlk, ownerChat)
		v := a.ensureTerminalViewStruct(subBlk.ID)
		v.unreadBell = false
		v.pendingFocus = true
		surf.SubBlockID = subBlk.ID
	case rpKindFiles:
		surf.Title = tx.RpSurfaceFiles()
		subBlk := a.registerRightPanelSubBlock(rpID, blockKindExplorer, ownerChat)
		_, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		subBlk.ExplorerRoot = root
		subBlk.ExplorerExpanded = map[string]bool{}
		if root != "" {
			subBlk.ExplorerExpanded[root] = true
		}
		surf.SubBlockID = subBlk.ID
	case rpKindDiff:
		surf.Title = tx.RpSurfaceDiff()
		subBlk := a.registerRightPanelSubBlock(rpID, blockKindGitChanges, ownerChat)
		sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		base := strings.TrimSpace(arg)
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
		num, _ := strconv.Atoi(strings.TrimSpace(arg))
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
		a.ensureRightPanelPRs(rpID, rp, sid, root, false)
	case rpKindPRs:
		surf.Title = tx.RpSurfaceLinkedPRs()
		sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		a.ensureRightPanelPRs(rpID, rp, sid, root, true)
	case rpKindDevice:
		surf.Title = tx.RpSurfaceDevice()
		a.refreshRightPanelSimulators(rpID, rp, false)
	case rpKindSideChat:
		surf.Title = tx.RpSurfaceSideChat()
		subBlk := a.registerRightPanelSubBlock(rpID, blockKindAgentChat, ownerChat)
		subBlk.Companion = true
		surf.SubBlockID = subBlk.ID
		if existingSessID := strings.TrimSpace(arg); existingSessID != "" {
			a.switchBlockSession(subBlk, existingSessID)
			if sess, ok := a.agentFindSession(existingSessID); ok && strings.TrimSpace(sess.Title) != "" {
				surf.Title = strings.TrimSpace(sess.Title)
			}
			a.syncAgentAttachments()
		} else if ownerChat != nil {
			a.createSideChatIntoSubBlock(ownerChat, subBlk, surf)
		}
	case rpKindWire:
		surf.Title = tx.RpSurfaceWireInspector()
		subBlk := a.registerRightPanelSubBlock(rpID, blockKindWireInspector, ownerChat)
		subBlk.Companion = true
		wireSessID := strings.TrimSpace(arg)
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

	rp.surfaces = append(rp.surfaces, surf)
	rp.activeSurfaceID = surf.ID
	rp.tabScroll.X = 1e6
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
	rp.tabScroll.X = 1e6
	a.invalidateAllWindows()
	return true
}

func (a *app) createSideChatIntoSubBlock(ownerChat *UIBlock, subBlk *UIBlock, surf *rightPanelSurface) {
	if a == nil || ownerChat == nil || subBlk == nil {
		return
	}
	tx := a.msg()
	if reason := a.agentSideChatDisabledReason(tx, ownerChat); reason != "" {
		a.actionBlockedToast(tx.RpSurfaceSideChat(), reason)
		return
	}
	parent, ok := a.agentFindSession(ownerChat.SessionID)
	if !ok {
		return
	}
	pv := a.agent.ensurePaneView(ownerChat.ID)
	model, effort, sandbox, _ := a.agentResolvePaneTurnOptions(ownerChat, pv)
	opts := agentsvc.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandbox,
	}
	sid, _ := splitServerEntityID(parent.ID)
	bindCreated := func(sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
		a.recordServerAgentIndex(sid, snap)
		a.switchBlockSession(subBlk, sess.ID)
		if strings.TrimSpace(sess.Title) != "" {
			surf.Title = strings.TrimSpace(sess.Title)
		}
		a.syncAgentAttachments()
		a.invalidateAllWindows()
	}
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			return
		}
		sess, snap, err := svc.CreateSideChat(opts)
		if err != nil {
			a.queueErrorToast(err)
			return
		}
		bindCreated(sess, snap)
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSideChatOpTimeout)
		defer cancel()
		var out struct {
			Session agentsvc.Session       `json:"session"`
			Index   agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			bindCreated(out.Session, out.Index)
		})
	}()
}

func (a *app) closeRightPanelSurface(rpID string, rp *rightPanelPane, surfID string) {
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.surfaces {
		if s.ID == surfID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	target := rp.surfaces[idx]
	a.destroyRightPanelSurfaceResources(rpID, target)
	rp.surfaces = append(rp.surfaces[:idx], rp.surfaces[idx+1:]...)
	if rp.activeSurfaceID == surfID {
		if len(rp.surfaces) == 0 {
			rp.activeSurfaceID = ""
		} else if idx < len(rp.surfaces) {
			rp.activeSurfaceID = rp.surfaces[idx].ID
		} else {
			rp.activeSurfaceID = rp.surfaces[len(rp.surfaces)-1].ID
		}
	}
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) closeOtherRightPanelSurfaces(rpID string, rp *rightPanelPane, keepID string) {
	if rp == nil {
		return
	}
	kept := make([]*rightPanelSurface, 0, 1)
	for _, s := range rp.surfaces {
		if s.ID == keepID {
			kept = append(kept, s)
		} else {
			a.destroyRightPanelSurfaceResources(rpID, s)
		}
	}
	rp.surfaces = kept
	if len(kept) > 0 {
		rp.activeSurfaceID = kept[0].ID
	} else {
		rp.activeSurfaceID = ""
	}
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) closeRightOfRightPanelSurface(rpID string, rp *rightPanelPane, fromID string) {
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.surfaces {
		if s.ID == fromID {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(rp.surfaces) {
		return
	}
	for _, s := range rp.surfaces[idx+1:] {
		a.destroyRightPanelSurfaceResources(rpID, s)
	}
	rp.surfaces = rp.surfaces[:idx+1]
	stillExists := false
	for _, s := range rp.surfaces {
		if s.ID == rp.activeSurfaceID {
			stillExists = true
			break
		}
	}
	if !stillExists {
		rp.activeSurfaceID = fromID
	}
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) closeAllRightPanelSurfaces(rpID string, rp *rightPanelPane) {
	if rp == nil {
		return
	}
	for _, s := range rp.surfaces {
		a.destroyRightPanelSurfaceResources(rpID, s)
	}
	rp.surfaces = nil
	rp.activeSurfaceID = ""
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func rightPanelSurfaceIcon(kind string, filePath string) iconRef {
	switch kind {
	case rpKindBrowser:
		return rpBrowserIcon
	case rpKindTerminal:
		return rpTerminalIcon
	case rpKindFiles:
		return rpFilesIcon
	case rpKindFile:
		return filePreviewIconForPath(filePath)
	case rpKindDiff:
		return rpDiffIcon
	case rpKindPR:
		return wsPullRequestIcon
	case rpKindPRs:
		return rpLinkedPRIcon
	case rpKindDevice:
		return rpDeviceIcon
	case rpKindRemoteDesktop:
		return wsRemoteDesktopIcon
	case rpKindSideChat:
		return rpSideChatIcon
	case rpKindWire:
		return wireInspectorIcon
	default:
		return workspaceIcon
	}
}

func (a *app) ensureRightPanelPRs(rpID string, rp *rightPanelPane, serverID, rootPath string, force bool) {
	if rp == nil || strings.TrimSpace(rootPath) == "" {
		return
	}
	sid := normalizeServerID(serverID)
	cleanRoot := filepath.Clean(rootPath)
	if !force && rp.prLoaded && rp.prServerID == sid && rp.prRootPath == cleanRoot && time.Since(rp.prFetchedAt) < 20*time.Second {
		return
	}
	if rp.prLoading && rp.prServerID == sid && rp.prRootPath == cleanRoot {
		return
	}
	rp.prLoading = true
	rp.prServerID = sid
	rp.prRootPath = cleanRoot

	if sid == localServerID && (!a.runtimeReady || a.serverClientFor(sid) == nil) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			out, _ := kongd.GitPullRequests(ctx, cleanRoot)
			mygo.RunOnMain(func() {
				cur := a.rightPanels[rpID]
				if cur == nil || cur.prRootPath != cleanRoot {
					return
				}
				cur.prLoading = false
				cur.prLoaded = true
				cur.prFetchedAt = time.Now()
				cur.prOut = out
				a.invalidateAllWindows()
			})
		}()
		return
	}

	client := a.serverClientFor(sid)
	if client == nil {
		rp.prLoading = false
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		out, err := client.FSGitPullRequests(ctx, cleanRoot)
		mygo.RunOnMain(func() {
			cur := a.rightPanels[rpID]
			if cur == nil || cur.prRootPath != cleanRoot {
				return
			}
			cur.prLoading = false
			cur.prLoaded = true
			cur.prFetchedAt = time.Now()
			if err == nil {
				cur.prOut = out
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshRightPanelSimulators(rpID string, rp *rightPanelPane, force bool) {
	if rp == nil || (!force && (rp.simLoaded || rp.simLoading)) {
		return
	}
	rp.simLoading = true
	rp.simErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		xcrunBin, err := exec.LookPath("xcrun")
		var items []simDeviceItem
		var errText string
		if err == nil {
			cmd := exec.CommandContext(ctx, xcrunBin, "simctl", "list", "devices", "available", "-j")
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if runErr := cmd.Run(); runErr == nil {
				var payload struct {
					Devices map[string][]struct {
						UDID        string `json:"udid"`
						Name        string `json:"name"`
						State       string `json:"state"`
						IsAvailable bool   `json:"isAvailable"`
					} `json:"devices"`
				}
				if json.Unmarshal(stdout.Bytes(), &payload) == nil {
					for runtimeKey, list := range payload.Devices {
						shortRuntime := runtimeKey
						if idx := strings.LastIndex(runtimeKey, "SimRuntime."); idx >= 0 {
							shortRuntime = strings.ReplaceAll(runtimeKey[idx+len("SimRuntime."):], "-", " ")
						}
						for _, d := range list {
							if !d.IsAvailable || strings.TrimSpace(d.UDID) == "" {
								continue
							}
							items = append(items, simDeviceItem{
								UDID:    d.UDID,
								Name:    d.Name,
								Runtime: shortRuntime,
								State:   d.State,
							})
						}
					}
					sort.Slice(items, func(i, j int) bool {
						bi := items[i].State == "Booted"
						bj := items[j].State == "Booted"
						if bi != bj {
							return bi
						}
						if items[i].Runtime != items[j].Runtime {
							return items[i].Runtime > items[j].Runtime
						}
						return items[i].Name < items[j].Name
					})
					if len(items) > 18 {
						items = items[:18]
					}
				}
			} else {
				errText = runErr.Error()
			}
		}
		mygo.RunOnMain(func() {
			cur := a.rightPanels[rpID]
			if cur == nil {
				return
			}
			cur.simLoading = false
			cur.simLoaded = true
			cur.simDevices = items
			cur.simErr = errText
			a.invalidateAllWindows()
		})
	}()
}

type rpLauncherOption struct {
	kind           string
	label          string
	tooltip        string
	shortcut       string
	icon           iconRef
	available      bool
	disabledReason string
	run            func()
}

func (a *app) buildRightPanelLauncherOptions(tx locales.Messages, rpID string, rp *rightPanelPane, ownerChat *UIBlock, sum kongd.FSGitSummaryOutput, hasProj bool, root string) []rpLauncherOption {
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	hasWorkspace := hasProj && strings.TrimSpace(root) != ""
	isServerThread := ownerChat != nil && strings.TrimSpace(ownerChat.SessionID) != ""
	diffAvail := isServerThread && sum.IsRepo
	diffReason := tx.RpDisabledNoDiff()
	if sum.IsRepo && !isServerThread {
		diffReason = tx.RpDisabledSideChat()
	}

	prAvail := rp.prOut.Available && rp.prOut.CurrentPR != nil
	prsAvail := rp.prOut.Available && len(rp.prOut.PullRequests) > 0

	rdAvail := ownerChat != nil && a.canQuickOpenRemoteDesktop(ownerChat)
	rdTooltip := ""
	if rdAvail {
		rdTooltip = a.remoteDesktopTooltipForBlock(tx, ownerChat)
	}

	sideReason := a.agentSideChatDisabledReason(tx, ownerChat)
	sideAvail := sideReason == ""
	if !sideAvail && sideReason == "" {
		sideReason = tx.RpDisabledSideChat()
	}

	wireSessID := ""
	if ownerChat != nil {
		wireSessID = strings.TrimSpace(ownerChat.SessionID)
	}
	wireAvail := false
	wireReason := tx.WireInspectorEmptyNoThread()
	if wireSessID != "" {
		if ownerSess, hasSess := a.agentFindSession(wireSessID); hasSess && supportsWireInspector(ownerSess.EffectiveEngine()) {
			wireAvail = true
			wireReason = ""
		} else {
			wireReason = tx.WireInspectorEmptyCodexOnly()
		}
	}

	return []rpLauncherOption{
		{
			kind:      rpKindBrowser,
			label:     tx.RpSurfaceBrowser(),
			shortcut:  "B",
			icon:      rpBrowserIcon,
			available: a.isDesktopPlatform(),
			run:       func() { a.openRightPanelSurface(anchorID, rpKindBrowser, "") },
		},
		{
			kind:           rpKindTerminal,
			label:          tx.RpSurfaceTerminal(),
			shortcut:       "T",
			icon:           rpTerminalIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindTerminal, "") },
		},
		{
			kind:           rpKindFiles,
			label:          tx.RpSurfaceFiles(),
			shortcut:       "F",
			icon:           rpFilesIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindFiles, "") },
		},
		{
			kind:           rpKindDiff,
			label:          tx.RpSurfaceDiff(),
			shortcut:       "D",
			icon:           rpDiffIcon,
			available:      diffAvail,
			disabledReason: diffReason,
			run:            func() { a.openRightPanelSurface(anchorID, rpKindDiff, "") },
		},
		{
			kind:           rpKindPR,
			label:          tx.RpSurfacePR(),
			shortcut:       "P",
			icon:           wsPullRequestIcon,
			available:      prAvail,
			disabledReason: tx.RpDisabledNoBranchPR(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindPR, "") },
		},
		{
			kind:           rpKindPRs,
			label:          tx.RpSurfaceLinkedPRs(),
			shortcut:       "L",
			icon:           rpLinkedPRIcon,
			available:      prsAvail,
			disabledReason: tx.RpDisabledNoLinkedPRs(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindPRs, "") },
		},
		{
			kind:      rpKindDevice,
			label:     tx.RpSurfaceDevice(),
			shortcut:  "M",
			icon:      rpDeviceIcon,
			available: a.isDesktopPlatform(),
			run:       func() { a.openRightPanelSurface(anchorID, rpKindDevice, "") },
		},
		{
			kind:           rpKindRemoteDesktop,
			label:          tx.RpSurfaceRemoteDesktop(),
			tooltip:        rdTooltip,
			shortcut:       "R",
			icon:           wsRemoteDesktopIcon,
			available:      rdAvail,
			disabledReason: tx.RpDisabledNoRemoteHosts(),
			run: func() {
				if ownerChat != nil {
					a.openRemoteDesktopForBlock(ownerChat)
				}
			},
		},
		{
			kind:           rpKindSideChat,
			label:          tx.RpSurfaceSideChat(),
			shortcut:       "S",
			icon:           rpSideChatIcon,
			available:      sideAvail,
			disabledReason: tx.RpDisabledSideChat(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindSideChat, "") },
		},
		{
			kind:           rpKindWire,
			label:          tx.RpSurfaceWireInspector(),
			tooltip:        tx.WireInspectorToggleTooltip(),
			shortcut:       "W",
			icon:           wireInspectorIcon,
			available:      wireAvail,
			disabledReason: wireReason,
			run:            func() { a.openRightPanelSurface(anchorID, rpKindWire, wireSessID) },
		},
	}
}

func renderRightPanelKbdBadge(c *ui.Context, surf agentSurfaceSpec, tones agentTones, text string, enabled bool) {
	fg := tones.Secondary
	bg := surf.SegmentTrackBg
	if !enabled {
		fg = tones.Tertiary.Alpha(0.55)
		bg = surf.SegmentTrackBg.Alpha(0.45)
	}
	ui.Box(c).Height(18).MinWidth(18).Padding(0, 5).Radius(4).Center().Shrink(0).
		Background(bg).Border(0.5, surf.PopoverBorder.Alpha(0.45)).Children(func() {
		ui.Text(c, text).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func (a *app) renderRightPanelBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, contentPaneW float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blk.ID)
	if win == nil {
		win = wl.activeWindow()
	}
	ownerChat := a.resolveRightPanelOwnerChat(wl, blk)
	sid, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(ownerChat)
	if !hasProj && blk.ProjectID != "" {
		sid, root, _, hasProj = a.agentBlockEffectiveServerAndRoot(blk)
	}
	var sum kongd.FSGitSummaryOutput
	if root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
		if sum.IsRepo && sum.HasGH {
			rp := a.ensureRightPanelPane(blk.ID)
			a.ensureRightPanelPRs(blk.ID, rp, sid, root, false)
		}
	}

	rp := a.ensureRightPanelPane(blk.ID)
	if rp.activeSurfaceID != "" {
		found := false
		for _, s := range rp.surfaces {
			if s.ID == rp.activeSurfaceID {
				found = true
				break
			}
		}
		if !found {
			if len(rp.surfaces) > 0 {
				rp.activeSurfaceID = rp.surfaces[len(rp.surfaces)-1].ID
			} else {
				rp.activeSurfaceID = ""
			}
		}
	}

	options := a.buildRightPanelLauncherOptions(tx, blk.ID, rp, ownerChat, sum, hasProj, root)
	touch := a.useTouchUI(c)
	if !a.isDesktopPlatform() {
		filtered := make([]rpLauncherOption, 0, len(options))
		for _, opt := range options {
			if !opt.available && (opt.kind == rpKindBrowser || opt.kind == rpKindDevice) {
				continue
			}
			filtered = append(filtered, opt)
		}
		options = filtered
	}

	// Single-key shortcuts (B/T/F/D/P/L/M/S) and ArrowUp/ArrowDown/Enter when empty launcher is visible and right panel is focused.
	typingActive := a.agent.paletteOpen
	if ownerChat != nil {
		if chatPV := a.agent.panes[ownerChat.ID]; chatPV != nil && (chatPV.composerFocused || chatPV.tdCommitDialogOpen || chatPV.tdScriptModalOpen || chatPV.anyTDMenuOpen()) {
			typingActive = true
		}
	}
	if rp.activeSurfaceID == "" && win != nil && win.FocusedBlockID == blk.ID && !rp.addMenuOpen && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.highlightIdx = (rp.highlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.highlightIdx <= 0 {
					rp.highlightIdx = len(availIndices) - 1
				} else {
					rp.highlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.highlightIdx >= 0 && rp.highlightIdx < len(availIndices) {
				options[availIndices[rp.highlightIdx]].run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					item.run()
				})
			}
		}
	}

	headerActionTone := p.Muted
	if a.material == 0 && a.prefs.Interface.GlassPanes {
		headerActionTone = p.Text.Alpha(chromeFaintAlpha)
	}
	hdrHeight := a.touchControlSize(c, m.PaneHeaderHeight)
	showBackBtn := false
	backPrimaryID := ""
	if win != nil && (a.phoneWorkspace || a.viewport.SlideOverInspector) {
		for _, layer := range win.Layers {
			if layer.Kind == layerKindTiled && layer.Layout != nil {
				if pid := a.phonePrimaryBlockID(win, layer); pid != "" && pid != blk.ID {
					backPrimaryID = pid
					showBackBtn = true
				}
				break
			}
		}
	}

	rootCol := ui.Column(c.Key("right-panel-" + blk.ID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		rootCol.Opacity(0.75)
	}
	rootCol.Children(func() {
		// Unified T3 Code Right Panel Top Bar: [Back?] [Tabs...] [+]  <spacer>  [Maximize?] [Terminal?] [RightPanel]
		barPadL := float32(8)
		if showBackBtn {
			barPadL = 4
		}
		topBar := ui.Row(c.Key("rp-topbar-"+blk.ID)).FillWidth().Height(hdrHeight).Shrink(0).
			Padding(0, 7, 0, barPadL).Gap(4).AlignItems(ui.Center)
		if a.isDesktopPlatform() {
			topBar.DragWindow()
		}
		topBar.Children(func() {
			if showBackBtn {
				a.renderPhonePaneBack(c, p, win, backPrimaryID, blk.ID)
			}
			// Left: Tab strip + "+" Add surface button
			tabH := float32(26)
			tabSelH := float32(24)
			tabCloseSz := float32(16)
			if touch {
				tabH = 34
				tabSelH = 32
				tabCloseSz = 26
			}
			ui.Row(c.Key("rp-tabbar-left-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if len(rp.surfaces) > 0 {
					ui.ScrollHorizontal(c.Key("rp-tabs-scroll-" + blk.ID)).Shrink(1).MinWidth(0).TrackScroll(&rp.tabScroll).ScrollbarAxes(false, false).Children(func() {
						ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
							for i, s := range rp.surfaces {
								surfItem := s
								idx := i
								isActive := surfItem.ID == rp.activeSurfaceID
								tabTitle := surfItem.Title
								if surfItem.Kind == rpKindSideChat && surfItem.SubBlockID != "" {
									if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil && subBlk.SessionID != "" {
										if sess, ok := a.agentFindSession(subBlk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
											tabTitle = strings.TrimSpace(sess.Title)
										}
									}
								} else if surfItem.Kind == rpKindWire {
									tabTitle = tx.RpSurfaceWireInspector()
								}
								tabRow := ui.Row(c.Key("rp-tab-"+surfItem.ID)).Height(tabH).Padding(0, 6, 0, 10).Radius(8).Gap(5).
									AlignItems(ui.Center).Shrink(0)
								if isActive {
									tabRow.Background(surf.RowSelected)
								} else if tabRow.Hovered() {
									tabRow.Background(p.Hover)
								}
								tabIcon := rightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath)
								tabFg := tones.Secondary
								if isActive {
									tabFg = p.Text
								}
								tabRow.Children(func() {
									selBtn := ui.ButtonBase(c.Key("rp-tab-sel-"+surfItem.ID)).Height(tabSelH).Gap(5).
										AlignItems(ui.Center).Label(tabTitle).AccessSelected(isActive)
									selBtn.Children(func() {
										tabIcon.standardView(c, tabFg).Shrink(0)
										tabMaxW := float32(140)
										if touch && contentPaneW > 0 && contentPaneW < 420 {
											tabMaxW = 104
										}
										ui.Text(c, tabTitle).FontSize(12.5).FontWeight(func() int {
											if isActive {
												return 600
											}
											return 500
										}()).TextColor(tabFg).SingleLine().MaxWidth(tabMaxW).Ellipsis("…")
									})
									selBtn.OnClick(func() {
										rp.activeSurfaceID = surfItem.ID
										if win != nil {
											win.FocusedBlockID = blk.ID
										}
										if surfItem.Kind == rpKindWire && surfItem.SubBlockID != "" {
											if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil {
												sessID := firstNonEmptyString(subBlk.OwnerSessionID, subBlk.SessionID)
												if sessID != "" {
													a.fetchCodexWireTrace(sessID, false)
												}
											}
										}
										c.Services().Invalidate()
									})

									closeBtn := ui.ButtonBase(c.Key("rp-tab-close-"+surfItem.ID)).Size(tabCloseSz, tabCloseSz).Radius(5).Center().Shrink(0).
										Label(tx.RpTabClose() + " " + tabTitle).Tooltip(tx.RpTabClose())
									if closeBtn.Pressed() {
										closeBtn.Background(p.Pressed)
									} else if closeBtn.Hovered() {
										closeBtn.Background(p.Hover)
									}
									showCloseGlyph := isActive || tabRow.Hovered() || closeBtn.Hovered() || touch
									closeTone := tones.Tertiary
									if !showCloseGlyph {
										closeTone = closeTone.Alpha(0.35)
									}
									closeBtn.Children(func() {
										closeIcon.standardView(c, closeTone)
									})
									closeBtn.OnClick(func() {
										a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
									})
								})
								tabRow.ContextMenu(func(menu *ui.Menu) {
									if surfItem.Kind == rpKindFile && surfItem.FilePath != "" {
										if menu.Item(tx.RpTabCopyPath()).Chosen() {
											c.Services().WriteClipboard(surfItem.FilePath)
										}
										menu.Separator()
									}
									if menu.Item(tx.RpTabClose()).Chosen() {
										a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
									}
									if len(rp.surfaces) > 1 {
										if menu.Item(tx.RpTabCloseOthers()).Chosen() {
											a.closeOtherRightPanelSurfaces(blk.ID, rp, surfItem.ID)
										}
									}
									if idx+1 < len(rp.surfaces) {
										if menu.Item(tx.RpTabCloseToRight()).Chosen() {
											a.closeRightOfRightPanelSurface(blk.ID, rp, surfItem.ID)
										}
									}
									if len(rp.surfaces) > 1 {
										menu.Separator()
										if menu.Item(tx.RpTabCloseAll()).Chosen() {
											a.closeAllRightPanelSurfaces(blk.ID, rp)
										}
									}
								})
							}
						})
					})
				}

				addBtnSize := a.touchControlSize(c, 24)
				addBtn := ui.ButtonBase(c.Key("rp-add-"+blk.ID)).Size(addBtnSize, addBtnSize).Radius(6).Center().Shrink(0).
					Label(tx.RpAddSurfaceTooltip()).Tooltip(tx.RpAddSurfaceTooltip())
				if rp.addMenuOpen {
					addBtn.Background(p.AccentContainer)
				} else if addBtn.Pressed() {
					addBtn.Background(p.Pressed)
				} else if addBtn.Hovered() {
					addBtn.Background(p.Hover)
				}
				addFg := headerActionTone
				if rp.addMenuOpen {
					addFg = p.Accent
				} else if addBtn.Hovered() {
					addFg = p.Text
				}
				addBtn.Children(func() {
					newTabIcon.actionView(c, addFg)
				})
				addBtn.OnClick(func() {
					rp.addMenuOpen = !rp.addMenuOpen
					c.Services().Invalidate()
				})
				if rp.addMenuOpen || isPhoneWorkspace(c) {
					phonePopoverOrSheet(c, "rp-add-pop-"+blk.ID, addBtn, &rp.addMenuOpen, tx.RpOpenASurface(),
						surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
							renderMenuRows := func() {
								if sheet {
									ui.Box(c).FillWidth().Padding(2, 4, 6, 4).Children(func() {
										ui.Text(c, tx.RpOpenASurface()).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
									})
								}
								rowH := float32(30)
								if sheet || touch {
									rowH = 44
								}
								for _, opt := range options {
									item := opt
									row := ui.ButtonBase(c.Key("rp-add-opt-"+blk.ID+"-"+item.kind)).
										FillWidth().Height(rowH).Padding(0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
										Label(item.label).Disabled(!item.available)
									if !item.available && item.disabledReason != "" {
										row.Tooltip(item.disabledReason)
									} else if !touch {
										tip := item.label
										if item.tooltip != "" {
											tip = item.tooltip
										}
										row.Tooltip(tip + " (" + item.shortcut + ")")
									}
									if item.available {
										if row.Pressed() {
											row.Background(p.Pressed)
										} else if row.Hovered() {
											row.Background(surf.RowHover)
										}
									}
									fg := p.Text
									icTone := tones.Secondary
									if !item.available {
										fg = tones.Tertiary.Alpha(0.55)
										icTone = tones.Tertiary.Alpha(0.45)
									}
									row.Children(func() {
										item.icon.standardView(c, icTone).Shrink(0)
										ui.Text(c, item.label).FontSize(13).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
										if !touch && !sheet {
											renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
										}
									})
									row.OnClick(func() {
										if !item.available {
											return
										}
										rp.addMenuOpen = false
										item.run()
									})
								}
							}
							if sheet {
								ui.Scroll(c.Key("rp-add-sheet-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
									ui.Column(c).FillWidth().Gap(3).Padding(0, 0, 8, 0).Children(renderMenuRows)
								})
								return
							}
							panel.Margin(4, 0, 0, 0).Width(232).Padding(5).Gap(2).Radius(11).
								Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
								Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(renderMenuRows)
						})
				}
			})

			// Right: [Maximize ↗/↙] [Terminal _] [RightPanel |]
			rightGap := float32(4)
			hdrBtnSize := a.touchControlSize(c, 24)
			if touch && (a.viewport.SlideOverInspector || (contentPaneW > 0 && contentPaneW < 460)) {
				rightGap = 2
				hdrBtnSize = 34
			}
			ui.Row(c.Key("rp-topbar-right-" + blk.ID)).Shrink(0).Gap(rightGap).AlignItems(ui.Center).Children(func() {
				renderHdrBtn := func(key string, icon iconRef, label string, active bool, run func()) {
					btn := ui.ButtonBase(c.Key(key)).Size(hdrBtnSize, hdrBtnSize).Radius(6).Center().Shrink(0).
						Label(label).Tooltip(label)
					if active {
						btn.Background(p.AccentContainer)
					} else if btn.Pressed() {
						btn.Background(p.Pressed)
					} else if btn.Hovered() {
						btn.Background(p.Hover)
					}
					fg := headerActionTone
					if active {
						fg = p.Accent
					} else if btn.Hovered() || btn.Pressed() {
						fg = p.Text
					}
					btn.Children(func() {
						icon.actionView(c, fg)
					})
					btn.OnClick(run)
				}

				if !a.phoneWorkspace {
					isZoomed := win != nil && win.ZoomedBlockID == blk.ID
					maxIcon := rpMaximizeIcon
					maxTip := tx.RpMaximizeTooltip()
					if isZoomed {
						maxIcon = rpMinimizeIcon
						maxTip = tx.RpRestoreTooltip()
					}
					renderHdrBtn("rp-max-"+blk.ID, maxIcon, maxTip, isZoomed, func() {
						wl.toggleZoom(blk.ID)
						c.Services().Invalidate()
					})

					anchorID := blk.ID
					if ownerChat != nil {
						anchorID = ownerChat.ID
					}
					termOpen := a.findOwnedTerminalBlock(win, ownerChat) != nil
					renderHdrBtn("rp-term-"+blk.ID, wsTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
						a.toggleWorkspaceTerminalSplit(anchorID)
					})
				}

				renderHdrBtn("rp-close-panel-"+blk.ID, wsChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), true, func() {
					a.toggleWorkspaceRightPanel(blk.ID)
				})
			})
		})

		if (len(rp.surfaces) > 0 || showBackBtn) && surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}

		// Empty state: T3 Code "Open a surface" launcher
		if rp.activeSurfaceID == "" {
			launchRowH := float32(32)
			launchGap := float32(2)
			if touch {
				launchRowH = 46
				launchGap = 6
			}
			ui.Column(c.Key("rp-empty-launcher-"+blk.ID)).Grow(1).FillWidth().MinHeight(0).
				Padding(0, 24, hdrHeight, 24).Center().Children(func() {
				ui.Column(c).Width(min(float32(312), max(float32(220), contentPaneW-48))).Gap(launchGap).Children(func() {
					ui.Box(c).FillWidth().Padding(0, 0, 10, 0).Center().Children(func() {
						ui.Text(c, tx.RpOpenASurface()).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
					})

					availRank := 0
					for _, opt := range options {
						item := opt
						myRank := -1
						if item.available {
							myRank = availRank
							availRank++
						}
						isHighlighted := item.available && rp.highlightIdx == myRank
						ui.Row(c.Key("rp-launch-wrap-" + blk.ID + "-" + item.kind)).FillWidth().AlignItems(ui.Center).Children(func() {
							btn := ui.ButtonBase(c.Key("rp-launch-"+blk.ID+"-"+item.kind)).
								Grow(1).MinWidth(0).Height(launchRowH).Padding(0, 12).Radius(10).Gap(10).AlignItems(ui.Center).
								Label(item.label).Disabled(!item.available)
							if touch && item.available {
								btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
							}
							if !item.available && item.disabledReason != "" {
								btn.Tooltip(item.disabledReason)
							} else if item.tooltip != "" {
								btn.Tooltip(item.tooltip)
							}
							if item.available {
								if btn.Pressed() {
									btn.Background(p.Pressed)
								} else if btn.Hovered() || isHighlighted {
									btn.Background(surf.RowHover)
								}
							}
							fg := p.Text
							icTone := tones.Secondary
							if !item.available {
								fg = tones.Tertiary.Alpha(0.52)
								icTone = tones.Tertiary.Alpha(0.45)
							}
							btn.Children(func() {
								item.icon.standardView(c, icTone).Shrink(0)
								ui.Text(c, item.label).FontSize(13.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if item.kind == rpKindBrowser && item.available {
									ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
										wsChevronDownIcon.standardView(c, tones.Tertiary)
									})
								}
								if !touch {
									renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
								}
							})
							btn.OnClick(func() {
								if item.available {
									item.run()
								}
							})
						})
					}
				})
			})
			return
		}

		// Render active surface body
		var activeSurf *rightPanelSurface
		for _, s := range rp.surfaces {
			if s.ID == rp.activeSurfaceID {
				activeSurf = s
				break
			}
		}
		if activeSurf == nil {
			return
		}
		ui.Column(c.Key("rp-body-" + activeSurf.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
			switch activeSurf.Kind {
			case rpKindBrowser:
				a.renderRightPanelBrowserSurface(c, t, p, tones, surf, tx, blk.ID, activeSurf, ownerChat)
			case rpKindTerminal:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderTerminalBlock(c, t, p, m, subBlk, fadeContent)
				}
			case rpKindFiles:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderRightPanelFilesSurface(c, t, p, tones, surf, tx, subBlk, fadeContent)
				}
			case rpKindFile:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderFilePreviewBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
				}
			case rpKindDiff:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderGitChangesBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
				}
			case rpKindPR:
				a.renderRightPanelSinglePRSurface(c, t, p, tones, surf, tx, blk.ID, rp, activeSurf, sid, root)
			case rpKindPRs:
				a.renderRightPanelLinkedPRsSurface(c, t, p, tones, surf, tx, blk.ID, rp, ownerChat, sid, root)
			case rpKindDevice:
				a.renderRightPanelDeviceSurface(c, t, p, tones, surf, tx, blk.ID, rp)
			case rpKindSideChat:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderAgentChatBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
				}
			case rpKindWire:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					if ownerChat != nil && ownerChat.SessionID != "" && subBlk.OwnerSessionID != ownerChat.SessionID {
						subBlk.SessionID = ownerChat.SessionID
						subBlk.OwnerSessionID = ownerChat.SessionID
					}
					a.renderWireInspectorBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
				}
			}
		})
	})
}

func normalizeRightPanelBrowserURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		if strings.HasPrefix(s, "localhost") || strings.HasPrefix(s, "127.0.0.1") || strings.HasPrefix(s, "[::1]") || strings.HasPrefix(s, "0.0.0.0") {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	return s
}

func (a *app) navigateRightPanelBrowser(s *rightPanelSurface, rawURL string) {
	norm := normalizeRightPanelBrowserURL(rawURL)
	s.BrowserURL = norm
	s.BrowserDraft = norm
	s.BrowserErr = ""
	if norm == "" {
		return
	}
	u, err := url.Parse(norm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		s.BrowserErr = "Only http:// and https:// URLs are supported."
		return
	}
	if a.runtimeReady && a.win != nil && !a.win.IsDestroyed() {
		if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
			wv, wErr := a.win.NewWebView(mygo.WebViewOptions{BackgroundColor: "#ffffff", Page: mygo.PageOptions{Untrusted: true}})
			if wErr != nil {
				s.BrowserErr = wErr.Error()
				return
			}
			s.BrowserView = wv
		}
		if lErr := s.BrowserView.Page().LoadURL(norm); lErr != nil {
			s.BrowserErr = lErr.Error()
		} else if u.Host != "" {
			s.Title = u.Host
		}
	} else if u.Host != "" {
		s.Title = u.Host
	}
}

func (a *app) renderRightPanelBrowserSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, s *rightPanelSurface, ownerChat *UIBlock,
) {
	ui.Row(c.Key("rp-browser-bar-"+s.ID)).FillWidth().Height(36).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		inp := ui.TextInputBase(c.Key("rp-browser-url-"+s.ID), &s.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(tones.Tertiary).
			Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).
			FontSize(12).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
		inp.OnSubmit(func() {
			a.navigateRightPanelBrowser(s, s.BrowserDraft)
			c.Services().Invalidate()
		})

		goBtn := ui.ButtonBase(c.Key("rp-browser-go-"+s.ID)).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
			Label(tx.RpBrowserGo()).Background(p.AccentContainer)
		goBtn.Children(func() {
			ui.Text(c, tx.RpBrowserGo()).FontSize(11.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
		})
		goBtn.OnClick(func() {
			a.navigateRightPanelBrowser(s, s.BrowserDraft)
			c.Services().Invalidate()
		})

		if s.BrowserURL != "" {
			extBtn := ui.ButtonBase(c.Key("rp-browser-ext-"+s.ID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserOpenExternal()).Tooltip(tx.RpBrowserOpenExternal())
			if extBtn.Hovered() {
				extBtn.Background(p.Hover)
			}
			extBtn.Children(func() {
				externalOpenIcon.actionView(c, tones.Secondary)
			})
			extBtn.OnClick(func() {
				if a.runtimeReady {
					dest := s.BrowserURL
					go func() { _ = mygo.Shell.OpenExternal(dest) }()
				}
			})
		}
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() && s.BrowserURL != "" {
		ui.Column(c.Key("rp-browser-wv-"+s.ID)).Grow(1).FillWidth().MinHeight(0).Padding(8).Gap(6).Children(func() {
			if s.BrowserErr != "" {
				ui.Text(c, s.BrowserErr).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…")
			}
			ui.WebView(c, s.BrowserView).Grow(1).MinHeight(0).Radius(8).Clip()
		})
		return
	}

	ui.Column(c.Key("rp-browser-empty-"+s.ID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		rpBrowserIcon.standardView(c, tones.Tertiary)
		if s.BrowserURL != "" {
			ui.Text(c, s.BrowserURL).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
		} else {
			ui.Text(c, tx.RpBrowserEmptyTitle()).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
		}
		if s.BrowserErr != "" {
			ui.Text(c, s.BrowserErr).FontSize(11.5).TextColor(p.Danger).TextAlign(ui.Center)
		}
		servers := a.cachedLocalDevServers(ownerChat)
		if len(servers) > 0 {
			ui.Row(c).Gap(6).Wrap().Justify(ui.Center).Children(func() {
				for _, srv := range servers {
					u := fmt.Sprintf("http://localhost:%d", srv.Port)
					pill := ui.ButtonBase(c.Key(fmt.Sprintf("rp-srv-pill-%s-%d", s.ID, srv.Port))).
						Height(24).Padding(0, 9).Radius(12).Center().Label(u).Background(surf.SegmentTrackBg)
					pill.Children(func() {
						ui.Text(c, u).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Accent).SingleLine()
					})
					pill.OnClick(func() {
						a.navigateRightPanelBrowser(s, u)
						c.Services().Invalidate()
					})
				}
			})
		}
	})
}

func (a *app) renderRightPanelFilesSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, subBlk *UIBlock, fadeContent bool,
) {
	root := a.explorerRoot(subBlk)
	rootLabel := displayHomePath(root)
	if a.useTouchUI(c) {
		if proj, ok := a.agentPaneProject(subBlk); ok && strings.TrimSpace(proj.Name) != "" {
			rootLabel = proj.Name
		} else if base := filepath.Base(root); base != "" && base != "." && base != "/" {
			rootLabel = base
		}
	}
	barH := a.touchControlSize(c, 32)
	btnSz := a.touchControlSize(c, 22)
	ui.Row(c.Key("rp-files-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		explorerIcon.standardView(c, p.Accent).Shrink(0)
		ui.Text(c, rootLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(displayHomePath(root))

		hidIcon := eyeIcon
		hidTip := tx.ExplorerShowHidden()
		if subBlk.ExplorerShowHidden {
			hidIcon = eyeSlashIcon
			hidTip = tx.ExplorerHideHidden()
		}
		hidBtn := ui.ButtonBase(c.Key("rp-files-hid-"+subBlk.ID)).Size(btnSz, btnSz).Radius(6).Center().Shrink(0).
			Label(hidTip).Tooltip(hidTip)
		if hidBtn.Pressed() {
			hidBtn.Background(p.Pressed)
		} else if hidBtn.Hovered() {
			hidBtn.Background(p.Hover)
		}
		hidBtn.Children(func() { hidIcon.actionView(c, tones.Secondary) })
		hidBtn.OnClick(func() {
			subBlk.ExplorerShowHidden = !subBlk.ExplorerShowHidden
			c.Services().Invalidate()
		})

		refBtn := ui.ButtonBase(c.Key("rp-files-ref-"+subBlk.ID)).Size(btnSz, btnSz).Radius(6).Center().Shrink(0).
			Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		} else if refBtn.Hovered() {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
		refBtn.OnClick(func() { a.refreshExplorerPane(subBlk.ID) })
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}
	ui.Column(c.Key("rp-files-tree-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		a.renderExplorerBlock(c, t, p, uiMetrics(a.density == 1), subBlk, fadeContent)
	})
}

func prStateBadgeColors(p uiPalette, tx locales.Messages, pr kongd.FSGitPullRequestItem) (label string, bg, fg ui.Color) {
	if pr.IsDraft && pr.State == "OPEN" {
		return tx.RpPRStateDraft(), p.SurfaceSubtle, p.Muted
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return tx.RpPRStateMerged(), p.InfoContainer, p.InfoOnContainer
	case "CLOSED":
		return tx.RpPRStateClosed(), p.DangerContainer, p.DangerOnContainer
	default:
		return tx.RpPRStateOpen(), p.SuccessContainer, p.SuccessOnContainer
	}
}

func (a *app) renderRightPanelSinglePRSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, s *rightPanelSurface, sid, root string,
) {
	a.ensureRightPanelPRs(rpID, rp, sid, root, false)
	if rp.prLoading && !rp.prLoaded {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			renderPixelOrbitSpinner(c, 16, t.Dark, p, a.agentMotionDisabled(c))
		})
		return
	}
	var target *kongd.FSGitPullRequestItem
	for i := range rp.prOut.PullRequests {
		if s.PRNumber > 0 && rp.prOut.PullRequests[i].Number == s.PRNumber {
			target = &rp.prOut.PullRequests[i]
			break
		}
	}
	if target == nil && rp.prOut.CurrentPR != nil {
		target = rp.prOut.CurrentPR
	}
	if target == nil {
		a.renderFilePreviewEmptyCard(c, p, tx, wsPullRequestIcon, tx.RpDisabledNoBranchPR(), "", nil)
		return
	}
	pr := *target
	s.Title = fmt.Sprintf("PR #%d", pr.Number)
	ui.Scroll(c.Key("rp-pr-scroll-" + s.ID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(16).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				agentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				ui.Text(c, fmt.Sprintf("#%d", pr.Number)).Font(a.monoFontFamily()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				ui.Box(c).Grow(1)
				if pr.URL != "" {
					openBtn := ui.ButtonBase(c.Key("rp-pr-gh-"+s.ID)).Height(24).Padding(0, 9).Radius(6).Gap(5).
						AlignItems(ui.Center).Label(tx.RpPROpenInGitHub()).Background(surf.SegmentTrackBg)
					openBtn.Children(func() {
						externalOpenIcon.standardView(c, tones.Secondary)
						ui.Text(c, tx.RpPROpenInGitHub()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					openBtn.OnClick(func() {
						if a.runtimeReady {
							u := pr.URL
							go func() { _ = mygo.Shell.OpenExternal(u) }()
						}
					})
				}
			})
			ui.Text(c, pr.Title).FontSize(15).FontWeight(600).TextColor(p.Text)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pr.HeadRefName+" → "+pr.BaseRefName).Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				if pr.Additions > 0 || pr.Deletions > 0 {
					ui.Text(c, "+"+formatGitStatCount(pr.Additions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine()
					ui.Text(c, "-"+formatGitStatCount(pr.Deletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			})
			if strings.TrimSpace(pr.Body) != "" {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
				ui.Text(c, strings.TrimSpace(pr.Body)).FontSize(12.5).TextColor(p.Text)
			}
		})
	})
}

func (a *app) renderRightPanelLinkedPRsSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, ownerChat *UIBlock, sid, root string,
) {
	a.ensureRightPanelPRs(rpID, rp, sid, root, false)
	if rp.prLoading && !rp.prLoaded {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			renderPixelOrbitSpinner(c, 16, t.Dark, p, a.agentMotionDisabled(c))
		})
		return
	}
	if len(rp.prOut.PullRequests) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, rpLinkedPRIcon, tx.RpDisabledNoLinkedPRs(), "", nil)
		return
	}
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	ui.Scroll(c.Key("rp-prs-list-" + rpID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(4).Children(func() {
			for _, item := range rp.prOut.PullRequests {
				pr := item
				row := ui.ButtonBase(c.Key(fmt.Sprintf("rp-pr-row-%s-%d", rpID, pr.Number))).
					FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Label(fmt.Sprintf("#%d %s", pr.Number, pr.Title))
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				row.Children(func() {
					wsPullRequestIcon.standardView(c, stFg).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, pr.Title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("#%d · %s → %s", pr.Number, pr.HeadRefName, pr.BaseRefName)).
							Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					})
					agentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				})
				row.OnClick(func() {
					a.openRightPanelSurface(anchorID, rpKindPR, strconv.Itoa(pr.Number))
				})
			}
		})
	})
}

func (a *app) renderRightPanelDeviceSurface(
	c *ui.Context, _ *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane,
) {
	a.refreshRightPanelSimulators(rpID, rp, false)
	ui.Row(c.Key("rp-dev-bar-"+rpID)).FillWidth().Height(34).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		rpDeviceIcon.standardView(c, p.Accent).Shrink(0)
		ui.Text(c, tx.RpDeviceSimulatorsTitle()).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()

		simAppBtn := ui.ButtonBase(c.Key("rp-dev-open-sim-"+rpID)).Height(24).Padding(0, 8).Radius(6).Center().
			Label(tx.RpDeviceOpenSimulatorApp()).Background(surf.SegmentTrackBg)
		simAppBtn.Children(func() {
			ui.Text(c, tx.RpDeviceOpenSimulatorApp()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		simAppBtn.OnClick(func() {
			if a.runtimeReady {
				go func() {
					_ = exec.Command("open", "-a", "Simulator").Run()
				}()
			}
		})

		refBtn := ui.ButtonBase(c.Key("rp-dev-ref-"+rpID)).Size(24, 24).Radius(5).Center().
			Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
		if refBtn.Hovered() {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
		refBtn.OnClick(func() { a.refreshRightPanelSimulators(rpID, rp, true) })
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	ui.Scroll(c.Key("rp-dev-scroll-" + rpID)).Grow(1).FillWidth().MinHeight(0).TrackScroll(&rp.devScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(12).Gap(6).Children(func() {
			if len(rp.simDevices) == 0 {
				ui.Text(c, tx.RpDeviceEmptySimulators()).FontSize(12).TextColor(tones.Secondary).Padding(8, 2)
			}
			for _, dev := range rp.simDevices {
				item := dev
				booted := item.State == "Booted"
				ui.Row(c.Key("rp-sim-"+item.UDID)).FillWidth().Height(38).Padding(0, 10).Radius(8).Gap(8).
					AlignItems(ui.Center).Background(surf.SegmentTrackBg.Alpha(0.55)).Children(func() {
					rpDeviceIcon.standardView(c, func() ui.Color {
						if booted {
							return p.Success
						}
						return tones.Secondary
					}()).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, item.Name).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, item.Runtime).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					})
					actLabel := tx.RpDeviceBoot()
					if booted {
						actLabel = tx.RpDeviceShutdown()
					}
					actBtn := ui.ButtonBase(c.Key("rp-sim-act-"+item.UDID)).Height(24).Padding(0, 8).Radius(6).Center().
						Label(actLabel + " " + item.Name).Background(func() ui.Color {
						if booted {
							return p.SuccessContainer
						}
						return surf.SegmentTrackBg
					}())
					actBtn.Children(func() {
						fg := p.Text
						if booted {
							fg = p.SuccessOnContainer
						}
						ui.Text(c, actLabel).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
					})
					actBtn.OnClick(func() {
						if !a.runtimeReady {
							return
						}
						udid := item.UDID
						verb := "boot"
						if booted {
							verb = "shutdown"
						}
						go func() {
							_ = exec.Command("xcrun", "simctl", verb, udid).Run()
							if verb == "boot" {
								_ = exec.Command("open", "-a", "Simulator").Run()
							}
							mygo.RunOnMain(func() {
								a.refreshRightPanelSimulators(rpID, rp, true)
							})
						}()
					})
				})
			}

			// Connected hosts section
			ui.Box(c).Height(6)
			ui.Text(c, tx.RpDeviceHostsTitle()).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary)
			for _, opt := range a.workspaceEnvironmentOptions(tx) {
				ui.Row(c.Key("rp-host-"+opt.ServerID)).FillWidth().Height(32).Padding(0, 10).Radius(8).Gap(8).
					AlignItems(ui.Center).Background(surf.SegmentTrackBg.Alpha(0.45)).Children(func() {
					wsDeviceIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, opt.Label).FontSize(12).FontWeight(500).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
				})
			}
		})
	})
}
