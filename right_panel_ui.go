package main

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/nodebridge"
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
	ID                     string
	Kind                   string
	Title                  string
	SubBlockID             string
	FilePath               string
	RelPath                string
	PRNumber               int
	BrowserURL             string
	BrowserDraft           string
	BrowserErr             string
	BrowserNodeID          string
	BrowserBridgeNodeID    string
	BrowserBridgePort      int
	BrowserWindow          *mygo.Window // standalone host; embedded surfaces belong to the main window
	SidebarAction          *kongd.ExtensionSidebarAction
	BrowserView            *mygo.WebView
	BrowserRefreshing      bool
	BrowserCrashRecoveries int
	ExtensionPreview       *extensionArtifactPreview
	ExtensionPreviewCancel context.CancelFunc
	ExtensionTicketErr     bool
	ExtensionLocale        string
	InlineRyugi            *inlineRyugiPreview

	// Mobile simulator / emulator surface state
	DeviceTarget           *deviceTargetRef
	DeviceViewID           string
	DeviceView             *mygo.WebView
	DeviceViewURL          string
	DeviceViewTheme        string
	DeviceViewPaused       bool
	DeviceToolsOpen        bool
	DeviceAxOverlay        bool
	DevicePresentation     string // "phone" | "flat"
	DeviceEventLogOpen     bool
	DeviceMoreMenuOpen     bool
	DeviceTextSizeMenuOpen bool
	DeviceRotateMenuOpen   bool
	DeviceScreenshotBusy   bool
	DeviceToolsScroll      ui.ScrollState
	DevicePickerScroll     ui.ScrollState
	DeviceURLDraft         string
	DeviceLaunchAppDraft   string
	DeviceLatDraft         string
	DeviceLngDraft         string
	DevicePermAppDraft     string
	DevicePermSelected     string
	DevicePushDraft        string
}

type rightPanelPane struct {
	surfaces            []*rightPanelSurface
	activeSurfaceID     string
	revealSurfaceID     string
	addMenuOpen         bool
	addMenuHighlightIdx int
	browserMenuOpen     bool
	highlightIdx        int
	nextSurfSeq         int
	tabScroll           ui.ScrollState

	prServerID  string
	prRootPath  string
	prLoading   bool
	prLoaded    bool
	prFetchedAt time.Time
	prOut       kongd.FSGitPullRequestsOutput
	prScroll    ui.ScrollState
}

type hiddenRightPanel struct {
	Block     *UIBlock
	SubBlocks map[string]*UIBlock
	SplitPct  float32
}

const maxClosedRightPanelTabs = 10

type closedSideChatDraftSnapshot struct {
	Draft           string
	Attachments     []string
	Media           []agentsvc.MediaInput
	SelectedSkills  []agentsvc.SkillInput
	Mentions        []agentsvc.MentionInput
	ModelOverride   string
	EffortOverride  string
	SandboxOverride string
}

type closedRightPanelTab struct {
	Kind       string
	Title      string
	Arg        string
	FilePath   string
	PRNumber   int
	BrowserURL string
	Device     *deviceTargetRef
	ExtPreview *extensionArtifactPreview
	DraftSide  *closedSideChatDraftSnapshot
}

type rightPanelTabDrag struct {
	rpID   string
	surfID string
}

func newRightPanelPane() *rightPanelPane {
	return &rightPanelPane{
		addMenuHighlightIdx: -1,
		highlightIdx:        -1,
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
	if a.detachInlineRyugiSurface(s) {
		return
	}
	if s.Kind == rpKindRemoteDesktop {
		st := a.remoteDesktopState()
		if st.open && st.embeddedRPBlockID == rpBlockID && st.embeddedSurfaceID == s.ID {
			st.embeddedRPBlockID = ""
			st.embeddedSurfaceID = ""
			a.closeRemoteDesktop(true)
		}
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserView.Destroy()
	}
	s.BrowserView = nil
	a.detachSurfaceDeviceView(s)
	if s.ExtensionPreviewCancel != nil {
		s.ExtensionPreviewCancel()
		s.ExtensionPreviewCancel = nil
	}
	if s.ExtensionPreview != nil {
		originURL := s.BrowserURL
		s.BrowserURL = ""
		a.releaseExtensionViewOrigin(originURL)
	}
	if s.BrowserBridgePort > 0 {
		a.nodeBridge.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
		s.BrowserBridgeNodeID = ""
		s.BrowserBridgePort = 0
	}
	s.ExtensionPreview = nil
	if s.SubBlockID != "" {
		subID := s.SubBlockID
		delete(a.rpSubBlockParents, subID)
		var subBlk *UIBlock
		if wl := a.layout; wl != nil {
			subBlk = wl.Blocks[subID]
		}
		if subBlk == nil {
			for _, hidden := range a.hiddenRightPanels {
				if hidden != nil && hidden.SubBlocks[subID] != nil {
					subBlk = hidden.SubBlocks[subID]
					break
				}
			}
		}
		if subBlk != nil && subBlk.Kind == blockKindWireInspector {
			a.closeWireInspectorBlock(subBlk)
		}
		a.deletePaneBlock(subID)
		if wl := a.layout; wl != nil {
			delete(wl.Blocks, subID)
		}
		for _, hidden := range a.hiddenRightPanels {
			if hidden != nil {
				delete(hidden.SubBlocks, subID)
			}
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
	a.destroyPanelSelection(blockID)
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

func (a *app) activeRightPanelSideChatBlock(rpBlk *UIBlock) *UIBlock {
	if a == nil || rpBlk == nil || rpBlk.Kind != blockKindRightPanel || a.layout == nil {
		return nil
	}
	rp := a.rightPanels[rpBlk.ID]
	if rp == nil || rp.activeSurfaceID == "" {
		return nil
	}
	for _, s := range rp.surfaces {
		if s.ID == rp.activeSurfaceID && s.Kind == rpKindSideChat && s.SubBlockID != "" {
			if sub := a.layout.Blocks[s.SubBlockID]; sub != nil && sub.Kind == blockKindAgentChat {
				return sub
			}
			return nil
		}
	}
	return nil
}

func (a *app) rightPanelHasSideChat(rpBlockID string) bool {
	if a == nil || rpBlockID == "" {
		return false
	}
	rp := a.rightPanels[rpBlockID]
	if rp == nil {
		return false
	}
	for _, s := range rp.surfaces {
		if s.Kind == rpKindSideChat {
			return true
		}
	}
	return false
}

func (a *app) findRightPanelSideChat(sideChatID string) (*WorkspaceWindow, *UIBlock, *rightPanelPane, *rightPanelSurface, *UIBlock) {
	if a == nil || sideChatID == "" || a.layout == nil {
		return nil, nil, nil, nil, nil
	}
	wl := a.layout
	for _, win := range wl.Windows {
		for _, id := range leafBlockIDsInWindow(win) {
			rpBlk := wl.Blocks[id]
			if rpBlk == nil || rpBlk.Kind != blockKindRightPanel {
				continue
			}
			rp := a.rightPanels[rpBlk.ID]
			if rp == nil {
				continue
			}
			for _, s := range rp.surfaces {
				if s.Kind != rpKindSideChat || s.SubBlockID == "" {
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

func (a *app) pruneStaleRightPanelSideChats() {
	if a == nil || a.layout == nil || len(a.rightPanels) == 0 {
		return
	}
	wl := a.layout
	for _, win := range wl.Windows {
		for _, id := range leafBlockIDsInWindow(win) {
			rpBlk := wl.Blocks[id]
			if rpBlk == nil || rpBlk.Kind != blockKindRightPanel {
				continue
			}
			rp := a.rightPanels[rpBlk.ID]
			if rp == nil || len(rp.surfaces) == 0 {
				continue
			}
			var stale []string
			for _, s := range rp.surfaces {
				if s.Kind != rpKindSideChat || s.SubBlockID == "" {
					continue
				}
				sub := wl.Blocks[s.SubBlockID]
				if sub == nil {
					continue
				}
				if sub.SessionID == "" {
					if isDraftSideChatBlock(sub) {
						parent, ok := a.agentFindSession(sub.OwnerSessionID)
						if !ok || parent.ArchivedAt != nil {
							stale = append(stale, s.ID)
						}
					}
					continue
				}
				sess, ok := a.agentFindSession(sub.SessionID)
				if !ok || sess.ArchivedAt != nil {
					stale = append(stale, s.ID)
				}
			}
			if len(stale) == 0 {
				continue
			}
			for _, surfID := range stale {
				a.closeRightPanelSurfaceInternal(rpBlk.ID, rp, surfID, false)
			}
		}
	}
	a.pruneHiddenRightPanels()
}

func (a *app) rightPanelHiddenOwnerKey(win *WorkspaceWindow, rpBlk, anchorBlk *UIBlock) string {
	if anchorBlk == nil && rpBlk != nil && win != nil {
		anchorBlk = a.owningChatBlockInWindow(win, rpBlk)
		if anchorBlk == nil {
			anchorBlk = a.primaryChatBlockInWindow(win)
		}
	}
	if anchorBlk != nil {
		sessID := anchorBlk.SessionID
		if sessID != "" {
			if root := a.agentRootCompanionParentID(sessID); root != "" {
				sessID = root
			}
		}
		return a.chatBlockOwnerKey(anchorBlk, sessID, "")
	}
	if rpBlk != nil {
		ownerSess, ownerDraft, _, _ := a.blockOwnerSlot(rpBlk)
		if ownerSess != "" {
			return sessionPaneOwnerKey(ownerSess, "", "")
		}
		if ownerDraft != "" {
			return sessionPaneOwnerKey("", ownerDraft, "")
		}
		return "rp:" + rpBlk.ID
	}
	return ""
}

func (a *app) hiddenRightPanelTabCount(win *WorkspaceWindow, chatBlk *UIBlock) int {
	if a == nil || win == nil || chatBlk == nil || len(a.hiddenRightPanels) == 0 {
		return 0
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, nil, chatBlk)
	if ownerKey == "" {
		return 0
	}
	hidden := a.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return 0
	}
	rp := a.rightPanels[hidden.Block.ID]
	if rp == nil {
		return 0
	}
	return len(rp.surfaces)
}

func (a *app) destroyHiddenRightPanel(ownerKey string) {
	if a == nil || ownerKey == "" || a.hiddenRightPanels == nil {
		return
	}
	hidden := a.hiddenRightPanels[ownerKey]
	if hidden == nil {
		return
	}
	delete(a.hiddenRightPanels, ownerKey)
	if hidden.Block == nil {
		return
	}
	wl := a.layout
	for subID, sub := range hidden.SubBlocks {
		if wl != nil && sub != nil && wl.Blocks[subID] == nil {
			wl.Blocks[subID] = sub
		}
	}
	a.deletePaneBlock(hidden.Block.ID)
	for subID := range hidden.SubBlocks {
		delete(a.rpSubBlockParents, subID)
		a.deletePaneBlock(subID)
		if wl != nil {
			delete(wl.Blocks, subID)
		}
	}
}

func (a *app) destroyHiddenRightPanelsForDraftBlock(chatBlockID string) {
	if a == nil || chatBlockID == "" || len(a.hiddenRightPanels) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	var keys []string
	for k := range a.hiddenRightPanels {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		a.destroyHiddenRightPanel(k)
	}
}

func (a *app) pruneHiddenRightPanel(ownerKey string) {
	if a == nil || ownerKey == "" || a.hiddenRightPanels == nil {
		return
	}
	hidden := a.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		delete(a.hiddenRightPanels, ownerKey)
		return
	}
	if parentID, ok := strings.CutPrefix(ownerKey, "sess:"); ok && parentID != "" {
		if _, exists := a.agentFindSession(parentID); !exists {
			a.destroyHiddenRightPanel(ownerKey)
			return
		}
	}
	rp := a.rightPanels[hidden.Block.ID]
	if rp == nil || len(rp.surfaces) == 0 {
		a.destroyHiddenRightPanel(ownerKey)
		return
	}
	parentID, hasParent := strings.CutPrefix(ownerKey, "sess:")
	var stale []string
	for _, s := range rp.surfaces {
		if s.Kind != rpKindSideChat || s.SubBlockID == "" {
			continue
		}
		sub := hidden.SubBlocks[s.SubBlockID]
		if sub == nil && a.layout != nil {
			sub = a.layout.Blocks[s.SubBlockID]
		}
		if sub == nil {
			stale = append(stale, s.ID)
			continue
		}
		if sub.SessionID == "" {
			if !isDraftSideChatBlock(sub) {
				stale = append(stale, s.ID)
				continue
			}
			parent, found := a.agentFindSession(sub.OwnerSessionID)
			if !found || parent.ArchivedAt != nil || (hasParent && parentID != "" && sub.OwnerSessionID != parentID) {
				stale = append(stale, s.ID)
			}
			continue
		}
		sess, found := a.agentFindSession(sub.SessionID)
		if !found || sess.ArchivedAt != nil || (hasParent && parentID != "" && a.agentRootCompanionParentID(sess.ID) != parentID) {
			stale = append(stale, s.ID)
		}
	}
	for _, surfID := range stale {
		a.closeRightPanelSurfaceInternal(hidden.Block.ID, rp, surfID, false)
	}
}

func (a *app) pruneHiddenRightPanels() {
	if a == nil || len(a.hiddenRightPanels) == 0 {
		return
	}
	keys := make([]string, 0, len(a.hiddenRightPanels))
	for k := range a.hiddenRightPanels {
		keys = append(keys, k)
	}
	for _, k := range keys {
		a.pruneHiddenRightPanel(k)
	}
}

func (a *app) hideRightPanelBlock(win *WorkspaceWindow, rpBlk, anchorBlk *UIBlock) bool {
	if a == nil || win == nil || rpBlk == nil || rpBlk.Kind != blockKindRightPanel {
		return false
	}
	rp := a.rightPanels[rpBlk.ID]
	if rp == nil || len(rp.surfaces) == 0 {
		return false
	}
	splitPct := float32(goldenSplitPct)
	removedFromLayer := false
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer == nil || layer.Layout == nil {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		if !slices.Contains(ids, rpBlk.ID) {
			continue
		}
		if layer.Kind == layerKindTiled && len(ids) <= 1 {
			return false
		}
		if parent := findSplitParent(layer.Layout, rpBlk.ID); parent != nil && parent.Direction == "horizontal" && parent.Percent >= 15 && parent.Percent <= 85 {
			splitPct = parent.Percent
		}
		next, removed := removeTreeLeaf(layer.Layout, rpBlk.ID)
		if !removed {
			return false
		}
		if next == nil {
			if layer.Kind == layerKindTiled {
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

	wl := a.ensureLayout()
	hidden := &hiddenRightPanel{
		Block:     rpBlk,
		SubBlocks: make(map[string]*UIBlock),
		SplitPct:  splitPct,
	}
	for _, s := range rp.surfaces {
		if s.Kind == rpKindRemoteDesktop {
			st := a.remoteDesktopState()
			if st.open && st.embeddedRPBlockID == rpBlk.ID && st.embeddedSurfaceID == s.ID {
				if st.leaseID != "" && len(st.modifiers) > 0 {
					releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.modifiers, st.target.DisplayID)
				}
				a.pauseRemoteDesktop(true)
				a.syncRemoteDesktopNativeInteraction()
			}
		}
		if s.Kind == rpKindDevice && s.DeviceView != nil && !s.DeviceView.IsDestroyed() && !s.DeviceViewPaused {
			s.DeviceViewPaused = true
			a.evalDeviceWebView(s.DeviceView, "window.__kongDevice && window.__kongDevice.pause()")
		}
		if s.SubBlockID == "" {
			continue
		}
		sub := wl.Blocks[s.SubBlockID]
		if sub == nil {
			continue
		}
		switch sub.Kind {
		case blockKindAgentChat:
			if pv := a.agent.panes[sub.ID]; pv != nil {
				if sub.SessionID != "" {
					applyAgentPaneDraftToSession(a.agent.ensureSessionView(sub.SessionID), pv)
				}
				a.savePersistedPaneDraft(sub, pv, "")
			}
		case blockKindTerminal:
			a.detachTerminalBlockView(sub.ID)
		case blockKindFilePreview:
			if fp := a.filePreviews[sub.ID]; fp != nil {
				fp.closeVideoPlayer()
				fp.closeDocView()
			}
		case blockKindWireInspector:
			a.closeWireInspectorBlock(sub)
		}
		hidden.SubBlocks[sub.ID] = sub
		delete(wl.Blocks, sub.ID)
	}
	delete(wl.Blocks, rpBlk.ID)

	ownerKey := a.rightPanelHiddenOwnerKey(win, rpBlk, anchorBlk)
	if a.hiddenRightPanels == nil {
		a.hiddenRightPanels = make(map[string]*hiddenRightPanel)
	}
	if prev := a.hiddenRightPanels[ownerKey]; prev != nil && prev.Block != nil && prev.Block.ID != rpBlk.ID {
		a.destroyHiddenRightPanel(ownerKey)
	}
	a.hiddenRightPanels[ownerKey] = hidden

	wasFocused := win.FocusedBlockID == rpBlk.ID
	if win.ZoomedBlockID == rpBlk.ID {
		win.ZoomedBlockID = ""
	}
	if anchorBlk != nil && anchorBlk.ID != rpBlk.ID && wl.Blocks[anchorBlk.ID] != nil {
		win.FocusedBlockID = anchorBlk.ID
		if wasFocused && anchorBlk.Kind == blockKindAgentChat {
			a.agent.ensurePaneView(anchorBlk.ID).composerHandle.Focus()
		}
	} else if wasFocused {
		var rem []string
		for _, l := range win.Layers {
			if l != nil && !l.Minimized {
				collectLeafBlockIDs(l.Layout, &rem)
			}
		}
		if len(rem) > 0 {
			win.FocusedBlockID = rem[0]
		}
	}
	return true
}

func (a *app) restoreHiddenRightPanel(win *WorkspaceWindow, anchorBlk *UIBlock) string {
	if a == nil || win == nil || anchorBlk == nil || len(a.hiddenRightPanels) == 0 {
		return ""
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, nil, anchorBlk)
	if ownerKey == "" {
		return ""
	}
	a.pruneHiddenRightPanel(ownerKey)
	hidden := a.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return ""
	}
	rp := a.rightPanels[hidden.Block.ID]
	if rp == nil || len(rp.surfaces) == 0 {
		a.destroyHiddenRightPanel(ownerKey)
		return ""
	}
	wl := a.ensureLayout()
	pct := hidden.SplitPct
	if pct < 15 || pct > 85 {
		pct = goldenSplitPct
	}
	placed := false
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		if next, ok := splitTreeLeafDirectional(layer.Layout, anchorBlk.ID, hidden.Block.ID, "horizontal", false, wl.allocID("split"), wl.allocID("leaf"), wl.allocID("leaf"), pct); ok {
			layer.Layout = next
			layer.Minimized = false
			placed = true
			break
		}
	}
	if !placed {
		return ""
	}
	delete(a.hiddenRightPanels, ownerKey)

	rpBlk := hidden.Block
	wl.Blocks[rpBlk.ID] = rpBlk
	sid, _, proj, hasProj := a.agentBlockEffectiveServerAndRoot(anchorBlk)
	rpBlk.ServerID = sid
	if hasProj {
		rpBlk.ProjectID = proj.ID
	}
	a.rebindRestoredPaneOwner(rpBlk, anchorBlk)

	for subID, sub := range hidden.SubBlocks {
		if sub == nil {
			continue
		}
		wl.Blocks[subID] = sub
		a.rebindRestoredPaneOwner(sub, anchorBlk)
	}

	wl.ActiveWindowID = win.ID
	win.FocusedBlockID = rpBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != rpBlk.ID {
		win.ZoomedBlockID = ""
	}
	a.focusActiveRightPanelSurface(rpBlk.ID)
	a.syncAgentAttachments()
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return rpBlk.ID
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
		if a.hideRightPanelBlock(win, blk, anchorBlk) {
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
			a.invalidateAllWindows()
			return ""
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
		if a.hideRightPanelBlock(win, existing, anchorBlk) {
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
			a.invalidateAllWindows()
			return ""
		}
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
	a.enterPhoneThreadView()
	if existing := a.findOwnedRightPanelBlock(win, anchorBlk); existing != nil {
		wl.ActiveWindowID = win.ID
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
	if restoredID := a.restoreHiddenRightPanel(win, anchorBlk); restoredID != "" {
		return restoredID
	}

	// Place right panel at the right of the window's chat split.
	wl.ActiveWindowID = win.ID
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
	return a.openRightPanelSurfaceWithPreview(anchorBlockID, kind, arg, nil)
}

func (a *app) openRightPanelSurfaceWithPreview(anchorBlockID string, kind string, arg string, preview *extensionArtifactPreview) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	return a.openRightPanelSurfaceInPane(rpID, anchorBlockID, kind, arg, preview, nil)
}

func (a *app) openRightPanelBrowserSurface(anchorBlockID string, browser *rightPanelSurface) string {
	if page := browser.InlineRyugi; page.rightPanelID != "" {
		if rp := a.rightPanels[page.rightPanelID]; rp != nil {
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
	tx := a.msg()

	if kind == rpKindRemoteDesktop {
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
			st.openInSettings = false
			st.pickerTargetBlockID = anchorBlockID
			st.pickerOpen = true
			a.invalidateAllWindows()
			return ""
		}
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
	case rpKindBrowser:
		for i, existing := range rp.surfaces {
			if existing.Kind != rpKindBrowser || !existing.ExtensionPreview.sameArtifact(preview) {
				continue
			}
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			if browser != nil && existing != browser {
				browser.ID = existing.ID
				rp.surfaces[i] = browser
				a.destroyRightPanelSurfaceResources(rpID, existing)
			} else if browser == nil && existing.InlineRyugi == nil && !existing.BrowserRefreshing {
				existing.ExtensionPreview = preview
				a.navigateRightPanelBrowser(existing, arg)
			}
			a.invalidateAllWindows()
			return existing.ID
		}
	case rpKindFiles, rpKindDiff, rpKindPRs, rpKindWire:
		for _, existing := range rp.surfaces {
			if existing.Kind == kind {
				rp.activeSurfaceID = existing.ID
				rp.revealSurfaceID = existing.ID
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
	case rpKindDevice:
		// Reuse an open unassigned Device picker tab (preserves TestRightPanelTabBarHorizontalScroll),
		// while allowing multiple independent Device tabs once existing tabs have attached devices.
		if strings.TrimSpace(arg) == "" {
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindDevice && existing.DeviceTarget == nil {
					rp.activeSurfaceID = existing.ID
					rp.revealSurfaceID = existing.ID
					a.invalidateAllWindows()
					return existing.ID
				}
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
				rp.revealSurfaceID = existing.ID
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
						rp.revealSurfaceID = existing.ID
						a.agent.ensurePaneView(subBlk.ID).composerHandle.Focus()
						a.recordWorkspaceNav()
						a.invalidateAllWindows()
						return existing.ID
					}
				}
			}
		} else {
			if reason := a.agentSideChatDisabledReason(tx, ownerChat); reason != "" {
				a.actionBlockedToast(tx.RpSurfaceSideChat(), reason)
				a.invalidateAllWindows()
				return ""
			}
			if ownerChat == nil {
				return ""
			}
			if _, ok := a.agentFindSession(ownerChat.SessionID); !ok {
				return ""
			}
			for _, existing := range rp.surfaces {
				if existing.Kind == rpKindSideChat && existing.SubBlockID != "" {
					if subBlk := wl.Blocks[existing.SubBlockID]; subBlk != nil && subBlk.OwnerSessionID == ownerChat.SessionID && a.isUntouchedDraftSideChat(subBlk) {
						rp.activeSurfaceID = existing.ID
						rp.revealSurfaceID = existing.ID
						a.agent.ensurePaneView(subBlk.ID).composerHandle.Focus()
						a.recordWorkspaceNav()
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
	if browser != nil {
		surf = browser
		surf.ID = surfID
	}

	switch kind {
	case rpKindBrowser:
		if browser != nil {
			break
		}
		surf.Title = tx.RpSurfaceBrowser()
		surf.ExtensionPreview = preview
		if preview != nil {
			surf.RelPath = "ext:" + preview.card.PluginID
		}
		initURL := strings.TrimSpace(arg)
		if anchorBlk := a.findBlockIncludingHidden(anchorBlockID); anchorBlk != nil {
			surf.BrowserNodeID = serverIDForBlock(anchorBlk)
		}
		surf.BrowserURL = initURL
		surf.BrowserDraft = initURL
		if initURL != "" {
			a.navigateRightPanelBrowser(surf, initURL)
		}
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
		surf.DevicePresentation = "phone"
		sid, _, _, _ := a.agentBlockEffectiveServerAndRoot(ownerChat)
		a.ensureDeviceStateLoaded(sid, false)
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
			a.initDraftSideChatSubBlock(ownerChat, subBlk)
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
	rp.revealSurfaceID = surf.ID
	if kind == rpKindSideChat && surf.SubBlockID != "" {
		a.agent.ensurePaneView(surf.SubBlockID).composerHandle.Focus()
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
		!pv.creatingSession
}

func (a *app) focusActiveRightPanelSurface(rpID string) {
	if a == nil || rpID == "" || a.rightPanels == nil {
		return
	}
	rp := a.rightPanels[rpID]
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
			a.agent.ensurePaneView(active.SubBlockID).composerHandle.Focus()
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
		if st.open && st.embeddedRPBlockID == rpID && st.embeddedSurfaceID == active.ID {
			if !st.pausedAt.IsZero() && st.pausedForBackground {
				a.resumeRemoteDesktop()
			}
			st.canvasPendingFocus = true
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
		if st.open && st.embeddedRPBlockID == rpID && st.embeddedSurfaceID == prevActive {
			if st.leaseID != "" && len(st.modifiers) > 0 {
				releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.modifiers, st.target.DisplayID)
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
	if a == nil || rpID == "" || a.rightPanels == nil {
		return false
	}
	rp := a.rightPanels[rpID]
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
	if a == nil || rpID == "" || a.rightPanels == nil || index < 0 {
		return false
	}
	rp := a.rightPanels[rpID]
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
	for ownerKey, hidden := range a.hiddenRightPanels {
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
		if s.DeviceTarget != nil {
			cp := *s.DeviceTarget
			entry.Device = &cp
		}
	case rpKindRemoteDesktop:
		st := a.remoteDesktopState()
		if st.open && st.embeddedRPBlockID == rpID && st.embeddedSurfaceID == s.ID {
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
					ModelOverride:   pv.modelOverride,
					EffortOverride:  pv.effortOverride,
					SandboxOverride: pv.sandboxOverride,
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
	if a.closedRightPanelTabs == nil {
		a.closedRightPanelTabs = make(map[string][]closedRightPanelTab)
	}
	stack := append(a.closedRightPanelTabs[ownerKey], entry)
	if len(stack) > maxClosedRightPanelTabs {
		stack = stack[len(stack)-maxClosedRightPanelTabs:]
	}
	a.closedRightPanelTabs[ownerKey] = stack
}

func (a *app) hasClosedRightPanelTabs(win *WorkspaceWindow, rpBlk *UIBlock) bool {
	if a == nil || len(a.closedRightPanelTabs) == 0 {
		return false
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, rpBlk, nil)
	return ownerKey != "" && len(a.closedRightPanelTabs[ownerKey]) > 0
}

func (a *app) destroyClosedRightPanelTabsForDraftBlock(chatBlockID string) {
	if a == nil || chatBlockID == "" || len(a.closedRightPanelTabs) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	for k := range a.closedRightPanelTabs {
		if strings.HasPrefix(k, prefix) {
			delete(a.closedRightPanelTabs, k)
		}
	}
}

func (a *app) reopenLastClosedRightPanelTab(anchorBlockID string) bool {
	if a == nil || len(a.closedRightPanelTabs) == 0 {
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
	stack := a.closedRightPanelTabs[ownerKey]
	for len(stack) > 0 {
		entry := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			delete(a.closedRightPanelTabs, ownerKey)
		} else {
			a.closedRightPanelTabs[ownerKey] = stack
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
						if rp := a.rightPanels[openRP.ID]; rp != nil {
							for _, s := range rp.surfaces {
								if s.ID == reopenedID && s.SubBlockID != "" {
									pv := a.agent.ensurePaneView(s.SubBlockID)
									pv.draft = entry.DraftSide.Draft
									pv.attachments = slices.Clone(entry.DraftSide.Attachments)
									pv.media = slices.Clone(entry.DraftSide.Media)
									pv.selectedSkills = slices.Clone(entry.DraftSide.SelectedSkills)
									pv.mentions = slices.Clone(entry.DraftSide.Mentions)
									if entry.DraftSide.ModelOverride != "" {
										pv.modelOverride = entry.DraftSide.ModelOverride
									}
									if entry.DraftSide.EffortOverride != "" {
										pv.effortOverride = entry.DraftSide.EffortOverride
									}
									if entry.DraftSide.SandboxOverride != "" {
										pv.sandboxOverride = entry.DraftSide.SandboxOverride
									}
									pv.composerHandle.Focus()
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
	subPV.modelOverride = model
	subPV.effortOverride = effort
	subPV.sandboxOverride = sandbox
	subPV.composerHandle.Focus()
}

func (a *app) closeEmptyRightPanel(rpID string) {
	if a == nil || rpID == "" {
		return
	}
	if wl := a.layout; wl != nil {
		if rpBlk := wl.Blocks[rpID]; rpBlk != nil && rpBlk.Kind == blockKindRightPanel {
			if win := wl.windowContainingBlock(rpID); win != nil {
				owner := a.owningChatBlockInWindow(win, rpBlk)
				if owner == nil {
					owner = a.primaryChatBlockInWindow(win)
				}
				wasFocused := win.FocusedBlockID == rpID
				if win.ZoomedBlockID == rpID {
					win.ZoomedBlockID = ""
				}
				prevWin := wl.ActiveWindowID
				wl.ActiveWindowID = win.ID
				closed := wl.closeBlockWithReplacement(rpID, true)
				if prevWin != win.ID {
					wl.ActiveWindowID = prevWin
				}
				if closed {
					if owner != nil && owner.ID != rpID && wl.Blocks[owner.ID] != nil &&
						(wasFocused || win.FocusedBlockID == "" || wl.Blocks[win.FocusedBlockID] == nil) {
						win.FocusedBlockID = owner.ID
						if wasFocused && owner.Kind == blockKindAgentChat {
							a.agent.ensurePaneView(owner.ID).composerHandle.Focus()
						}
					}
					a.recordWorkspaceNav()
				}
				return
			}
		}
	}
	for stashKey, stash := range a.term.sessionLayouts {
		if stash != nil && stash.Blocks[rpID] != nil {
			a.removeStashedPane(stashKey, stash, rpID)
			return
		}
	}
	for ownerKey, hidden := range a.hiddenRightPanels {
		if hidden != nil && hidden.Block != nil && hidden.Block.ID == rpID {
			a.destroyHiddenRightPanel(ownerKey)
			return
		}
	}
}

func (a *app) closeRightPanelSurface(rpID string, rp *rightPanelPane, surfID string) {
	a.closeRightPanelSurfaceInternal(rpID, rp, surfID, true)
}

func (a *app) closeRightPanelSurfaceInternal(rpID string, rp *rightPanelPane, surfID string, recordHistory bool) {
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
	if recordHistory {
		a.recordClosedRightPanelTab(rpID, target)
	}
	activeChanged := rp.activeSurfaceID == surfID
	rp.surfaces = append(rp.surfaces[:idx], rp.surfaces[idx+1:]...)
	if activeChanged {
		if len(rp.surfaces) == 0 {
			rp.activeSurfaceID = ""
		} else if idx < len(rp.surfaces) {
			rp.activeSurfaceID = rp.surfaces[idx].ID
			rp.revealSurfaceID = rp.activeSurfaceID
		} else {
			rp.activeSurfaceID = rp.surfaces[len(rp.surfaces)-1].ID
			rp.revealSurfaceID = rp.activeSurfaceID
		}
	}
	a.destroyRightPanelSurfaceResources(rpID, target)
	if len(rp.surfaces) == 0 {
		a.closeEmptyRightPanel(rpID)
	} else if activeChanged {
		a.focusActiveRightPanelSurface(rpID)
	}
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) closeActiveRightPanelSurface(rpID string) bool {
	if a == nil || rpID == "" || a.rightPanels == nil {
		return false
	}
	rp := a.rightPanels[rpID]
	if rp == nil || len(rp.surfaces) == 0 {
		return false
	}
	surfID := rp.activeSurfaceID
	found := false
	for _, s := range rp.surfaces {
		if s.ID == surfID {
			found = true
			break
		}
	}
	if !found {
		surfID = rp.surfaces[len(rp.surfaces)-1].ID
	}
	a.closeRightPanelSurface(rpID, rp, surfID)
	if len(rp.surfaces) > 0 {
		a.recordWorkspaceNav()
	}
	return true
}

func (a *app) closeOtherRightPanelSurfaces(rpID string, rp *rightPanelPane, keepID string) {
	if rp == nil {
		return
	}
	kept := make([]*rightPanelSurface, 0, 1)
	var removed []*rightPanelSurface
	for _, s := range rp.surfaces {
		if s.ID == keepID {
			kept = append(kept, s)
		} else {
			removed = append(removed, s)
		}
	}
	rp.surfaces = kept
	if len(kept) > 0 {
		rp.activeSurfaceID = kept[0].ID
		rp.revealSurfaceID = kept[0].ID
	} else {
		rp.activeSurfaceID = ""
	}
	for _, s := range removed {
		a.recordClosedRightPanelTab(rpID, s)
		a.destroyRightPanelSurfaceResources(rpID, s)
	}
	if len(rp.surfaces) == 0 {
		a.closeEmptyRightPanel(rpID)
	} else {
		a.focusActiveRightPanelSurface(rpID)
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
		a.recordClosedRightPanelTab(rpID, s)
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
		rp.revealSurfaceID = fromID
		a.focusActiveRightPanelSurface(rpID)
	}
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) closeAllRightPanelSurfaces(rpID string, rp *rightPanelPane) {
	if rp == nil {
		return
	}
	surfaces := rp.surfaces
	rp.surfaces = nil
	rp.activeSurfaceID = ""
	for _, s := range surfaces {
		a.recordClosedRightPanelTab(rpID, s)
		a.destroyRightPanelSurfaceResources(rpID, s)
	}
	a.closeEmptyRightPanel(rpID)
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

	if !a.hasControlBackendFor(sid) {
		rp.prLoading = false
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		var out kongd.FSGitPullRequestsOutput
		_, err := a.callServerNode(ctx, sid, "fs.git_prs", kongd.FSGitPullRequestsInput{Path: cleanRoot}, &out)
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

func (a *app) openRightPanelDeviceTarget(anchorBlockID string, target deviceTargetRef) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return ""
	}
	rp := a.ensureRightPanelPane(rpID)
	wantKey := target.key()
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindDevice && existing.DeviceTarget != nil && existing.DeviceTarget.key() == wantKey {
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			a.refreshDeviceDetailAsync(target.ServerID, target.HostID, target.DeviceID, false)
			a.invalidateAllWindows()
			return existing.ID
		}
	}
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindDevice && existing.DeviceTarget == nil {
			cp := target
			existing.DeviceTarget = &cp
			if target.Name != "" {
				existing.Title = target.Name
			}
			if existing.DevicePresentation == "" {
				existing.DevicePresentation = "phone"
			}
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			a.refreshDeviceDetailAsync(target.ServerID, target.HostID, target.DeviceID, true)
			a.invalidateAllWindows()
			return existing.ID
		}
	}
	rp.nextSurfSeq++
	cp := target
	title := target.Name
	if title == "" {
		title = a.msg().RpSurfaceDevice()
	}
	surf := &rightPanelSurface{
		ID:                 fmt.Sprintf("rps-%d", rp.nextSurfSeq),
		Kind:               rpKindDevice,
		Title:              title,
		DeviceTarget:       &cp,
		DevicePresentation: "phone",
	}
	rp.surfaces = append(rp.surfaces, surf)
	rp.activeSurfaceID = surf.ID
	rp.revealSurfaceID = surf.ID
	a.refreshDeviceDetailAsync(target.ServerID, target.HostID, target.DeviceID, true)
	a.invalidateAllWindows()
	return surf.ID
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
			kind:           rpKindDevice,
			label:          tx.RpSurfaceDevice(),
			shortcut:       "M",
			icon:           rpDeviceIcon,
			available:      a.isDesktopPlatform() || (ownerChat != nil && normalizeServerID(ownerChat.ServerID) != localServerID),
			disabledReason: tx.RpDisabledDeviceRemoteRequired(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindDevice, "") },
		},
		{
			kind:           rpKindRemoteDesktop,
			label:          tx.RpSurfaceRemoteDesktop(),
			tooltip:        rdTooltip,
			shortcut:       "R",
			icon:           wsRemoteDesktopIcon,
			available:      rdAvail,
			disabledReason: tx.RpDisabledNoRemoteHosts(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindRemoteDesktop, "") },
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

func (a *app) renderRightPanelBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool, contentPaneW float32, reserveTitleBarRight bool) {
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

	// Single-key shortcuts (B/T/F/D/P/L/M/R/S/W) and ArrowUp/ArrowDown/Enter for "+" add-surface popover or empty launcher.
	typingActive := a.agent.paletteOpen
	rpOverlaysBlocked := a.agent.paletteOpen || a.screensaver.open || a.onboarding.open || a.usage.open || a.settings.inWindowOpen || a.agent.projectFilterOpen
	if ownerChat != nil {
		if chatPV := a.agent.panes[ownerChat.ID]; chatPV != nil {
			if chatPV.composerFocused || chatPV.tdCommitDialogOpen || chatPV.tdScriptModalOpen || chatPV.anyTDMenuOpen() {
				typingActive = true
			}
			if chatPV.modelPickerOpen || chatPV.workspacePopoverOpen || chatPV.tdCommitDialogOpen || chatPV.tdScriptModalOpen || chatPV.anyTDMenuOpen() {
				rpOverlaysBlocked = true
			}
		}
	}
	if activeSC := a.activeRightPanelSideChatBlock(blk); activeSC != nil {
		if scPV := a.agent.panes[activeSC.ID]; scPV != nil && (scPV.modelPickerOpen || scPV.workspacePopoverOpen || scPV.composerTriggerKind != "") {
			rpOverlaysBlocked = true
		}
	}
	if rp.addMenuOpen && !a.agent.paletteOpen {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			rp.addMenuOpen = false
			rp.addMenuHighlightIdx = -1
			c.Invalidate()
		})
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.addMenuHighlightIdx = (rp.addMenuHighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.addMenuHighlightIdx <= 0 {
					rp.addMenuHighlightIdx = len(availIndices) - 1
				} else {
					rp.addMenuHighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.addMenuHighlightIdx >= 0 && rp.addMenuHighlightIdx < len(availIndices) {
				rp.addMenuOpen = false
				chosen := options[availIndices[rp.addMenuHighlightIdx]]
				rp.addMenuHighlightIdx = -1
				chosen.run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					rp.addMenuOpen = false
					rp.addMenuHighlightIdx = -1
					item.run()
				})
			}
		}
	} else if rp.activeSurfaceID == "" && win != nil && win.FocusedBlockID == blk.ID && !typingActive {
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
	} else if win != nil && win.FocusedBlockID == blk.ID && len(rp.surfaces) >= 2 && !rpOverlaysBlocked {
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
			a.cycleRightPanelSurface(blk.ID, -1)
		})
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
			a.cycleRightPanelSurface(blk.ID, 1)
		})
		for idx := 0; idx < 9; idx++ {
			targetIdx := idx
			c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(targetIdx), func() {
				a.selectRightPanelSurfaceAt(blk.ID, targetIdx)
			})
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
		barPadR := float32(7)
		if reserveTitleBarRight && a.isDesktopPlatform() {
			if barR := float32(c.TitleBar().Right); barR > 0 {
				barPadR = max(barPadR, barR+8)
			}
		}
		topBar := ui.Row(c.Key("rp-topbar-"+blk.ID)).FillWidth().Height(hdrHeight).Shrink(0).
			Padding(0, barPadR, 0, barPadL).Gap(4).AlignItems(ui.Center)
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
				tabH = 38
				tabSelH = 36
				tabCloseSz = 30
			}
			ui.Row(c.Key("rp-tabbar-left-" + blk.ID)).FillHeight().Grow(1).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if len(rp.surfaces) > 0 {
					tabsScroll := ui.ScrollHorizontal(c.Key("rp-tabs-scroll-"+blk.ID)).
						FillHeight().Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).
						TrackScroll(&rp.tabScroll).
						ScrollbarAxes(true, false).
						ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20})
					applyHorizontalScrollFadeMask(tabsScroll, &rp.tabScroll)
					tabScrollSvcs := c.Services()
					tabsScroll.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || rp.tabScroll.MaxX <= 0.5 {
							return false
						}
						ax, ay := absF(ev.DX), absF(ev.DY)
						if ay > ax && ev.DY != 0 {
							next := rp.tabScroll.X + ev.DY
							if next < 0 {
								next = 0
							} else if next > rp.tabScroll.MaxX {
								next = rp.tabScroll.MaxX
							}
							if next != rp.tabScroll.X {
								rp.tabScroll.X = next
								tabScrollSvcs.Invalidate()
								return true
							}
						}
						return false
					})
					tabsScroll.Children(func() {
						canReorder := len(rp.surfaces) > 1 && !touch
						var dragMoveID, dragTargetID string
						var dragMoveBefore bool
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
							} else if surfItem.Kind == rpKindRemoteDesktop {
								if st := a.remoteDesktopState(); st.open && st.embeddedRPBlockID == blk.ID && st.embeddedSurfaceID == surfItem.ID && strings.TrimSpace(st.label) != "" {
									tabTitle = strings.TrimSpace(st.label)
								} else if strings.TrimSpace(tabTitle) == "" {
									tabTitle = tx.RpSurfaceRemoteDesktop()
								}
							} else if surfItem.Kind == rpKindBrowser && surfItem.ExtensionPreview != nil {
								if resolved := a.resolvedInlineRyugiTitle(surfItem.ExtensionPreview); resolved != "" &&
									(isPlaceholderArtifactTitle(surfItem.ExtensionPreview.card) || strings.TrimSpace(tabTitle) == "" || strings.TrimSpace(tabTitle) == strings.TrimSpace(surfItem.ExtensionPreview.card.Title)) {
									tabTitle = resolved
								}
							}
							tabRow := ui.Row(c.Key("rp-tab-"+surfItem.ID)).Height(tabH).Padding(0, 6, 0, 10).Radius(8).Gap(5).
								AlignItems(ui.Center).Shrink(0)
							if rp.revealSurfaceID == surfItem.ID {
								tabRow.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollNearest})
								rp.revealSurfaceID = ""
							}
							if isActive {
								tabRow.Background(surf.RowSelected)
							} else if tabRow.Hovered() {
								tabRow.Background(p.Hover)
							}
							tabRow.HandleInput(func(ev ui.InputEvent) bool {
								if ev.Button != 2 {
									return false
								}
								switch ev.Kind {
								case ui.InputPointerDown:
									return true
								case ui.InputPointerUp:
									if !ev.Canceled {
										a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
									}
									return true
								}
								return false
							})
							if canReorder {
								drag, dropped := ui.Drop[rightPanelTabDrag](tabRow)
								if !dropped {
									drag, _ = ui.DragOver[rightPanelTabDrag](tabRow)
								}
								if drag.rpID == blk.ID && drag.surfID != "" && drag.surfID != surfItem.ID {
									from := slices.IndexFunc(rp.surfaces, func(x *rightPanelSurface) bool { return x.ID == drag.surfID })
									if from >= 0 {
										before := from > idx
										if dropped {
											dragMoveID, dragTargetID, dragMoveBefore = drag.surfID, surfItem.ID, before
										} else {
											tabRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
												x := r.X
												if !before {
													x += r.W - 2
												}
												pt.Fill(ui.Rect{X: x, Y: r.Y + 4, W: 2, H: max(0, r.H-8)}, p.Accent, 1)
											})
										}
									}
								}
							}
							tabIcon := rightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath)
							tabFg := tones.Secondary
							if isActive {
								tabFg = p.Text
							}
							disableTabMotion := a.agentMotionDisabled(c)
							tabRow.Children(func() {
								selBtn := ui.ButtonBase(c.Key("rp-tab-sel-" + surfItem.ID)).Height(tabSelH).Gap(5).
									AlignItems(ui.Center).Label(tabTitle).AccessSelected(isActive)
								if canReorder {
									selBtn.Drag(rightPanelTabDrag{rpID: blk.ID, surfID: surfItem.ID})
									if selBtn.Dragging() {
										tabRow.Opacity(0.42)
									}
								}
								if selBtn.Pressed() && !isActive {
									tabRow.Background(p.Pressed)
								}
								applyTouchPressScale(c, tabRow, 0.96, disableTabMotion)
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
									a.touchHapticSelection(c)
									a.activateRightPanelSurface(blk.ID, rp, surfItem.ID)
								})

								closeBtn := ui.ButtonBase(c.Key("rp-tab-close-"+surfItem.ID)).Size(tabCloseSz, tabCloseSz).Radius(6).Center().Shrink(0).
									Label(tx.RpTabClose() + " " + tabTitle).Tooltip(tx.RpTabClose())
								if closeBtn.Pressed() {
									closeBtn.Background(p.Pressed)
								} else if touchHover(c, closeBtn) {
									closeBtn.Background(p.Hover)
								}
								applyTouchPressScale(c, closeBtn, 0.90, disableTabMotion)
								showCloseGlyph := isActive || touchHover(c, tabRow) || touchHover(c, closeBtn) || touch
								closeTone := tones.Tertiary
								if !showCloseGlyph {
									closeTone = closeTone.Alpha(0.35)
								}
								closeBtn.Children(func() {
									closeIcon.standardView(c, closeTone)
								})
								closeBtn.OnClick(func() {
									a.touchHapticLight(c)
									a.closeRightPanelSurface(blk.ID, rp, surfItem.ID)
								})
							})
							var tabItems []phoneActionSheetItem
							if surfItem.Kind == rpKindRemoteDesktop {
								if st := a.remoteDesktopState(); st.open && st.embeddedRPBlockID == blk.ID && st.embeddedSurfaceID == surfItem.ID {
									tabItems = append(tabItems,
										phoneActionSheetItem{
											label: tx.RemoteDesktopPopOutWindow(),
											run:   func() { a.popOutRemoteDesktopToWindow() },
										},
										phoneActionSheetItem{separator: true},
									)
								}
							}
							if surfItem.Kind == rpKindFile && surfItem.FilePath != "" {
								filePath := surfItem.FilePath
								copyIc := copyIcon
								tabItems = append(tabItems,
									phoneActionSheetItem{
										label: tx.RpTabCopyPath(),
										icon:  &copyIc,
										run:   func() { c.Services().WriteClipboard(filePath) },
									},
									phoneActionSheetItem{separator: true},
								)
							}
							surfID := surfItem.ID
							closeIc := closeIcon
							tabItems = append(tabItems, phoneActionSheetItem{
								label: tx.RpTabClose(),
								icon:  &closeIc,
								run:   func() { a.closeRightPanelSurface(blk.ID, rp, surfID) },
							})
							if len(rp.surfaces) > 1 {
								tabItems = append(tabItems, phoneActionSheetItem{
									label: tx.RpTabCloseOthers(),
									run:   func() { a.closeOtherRightPanelSurfaces(blk.ID, rp, surfID) },
								})
							}
							if idx+1 < len(rp.surfaces) {
								tabItems = append(tabItems, phoneActionSheetItem{
									label: tx.RpTabCloseToRight(),
									run:   func() { a.closeRightOfRightPanelSurface(blk.ID, rp, surfID) },
								})
							}
							if a.hasClosedRightPanelTabs(win, blk) {
								tabItems = append(tabItems,
									phoneActionSheetItem{separator: true},
									phoneActionSheetItem{
										label: tx.RpTabReopenClosed(),
										run:   func() { a.reopenLastClosedRightPanelTab(blk.ID) },
									},
								)
							}
							if len(rp.surfaces) > 1 {
								tabItems = append(tabItems,
									phoneActionSheetItem{separator: true},
									phoneActionSheetItem{
										label:       tx.RpTabCloseAll(),
										destructive: true,
										run:         func() { a.closeAllRightPanelSurfaces(blk.ID, rp) },
									},
								)
							}
							a.attachAdaptiveContextMenu(c, p, tabRow, "rp-tab-actions-"+blk.ID+"-"+surfItem.ID, tabTitle, tabItems)
						}
						if dragMoveID != "" {
							a.moveRightPanelSurface(blk.ID, rp, dragMoveID, dragTargetID, dragMoveBefore)
						}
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
					rp.addMenuHighlightIdx = -1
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
								availRank := 0
								for _, opt := range options {
									item := opt
									myRank := -1
									if item.available {
										myRank = availRank
										availRank++
									}
									isAddHighlighted := item.available && rp.addMenuHighlightIdx == myRank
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
										} else if row.Hovered() || isAddHighlighted {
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
										rp.addMenuHighlightIdx = -1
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

			// Right: [Reload ↻ (Ryugi)] [Maximize ↗/↙] [Terminal _] [RightPanel |]
			var activeTopSurf *rightPanelSurface
			for _, s := range rp.surfaces {
				if s.ID == rp.activeSurfaceID {
					activeTopSurf = s
					break
				}
			}
			rightGap := float32(4)
			hdrBtnSize := a.touchControlSize(c, 24)
			if touch && (a.viewport.SlideOverInspector || (contentPaneW > 0 && contentPaneW < 460)) {
				rightGap = 2
				hdrBtnSize = 38
			}
			disableMotion := a.agentMotionDisabled(c)
			ui.Row(c.Key("rp-topbar-right-" + blk.ID)).Shrink(0).Gap(rightGap).AlignItems(ui.Center).Children(func() {
				renderHdrBtn := func(key string, icon iconRef, label string, active bool, run func()) {
					btn := ui.ButtonBase(c.Key(key)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
						Label(label).Tooltip(label)
					if active {
						btn.Background(p.AccentContainer)
					} else if btn.Pressed() {
						btn.Background(p.Pressed)
					} else if touchHover(c, btn) {
						btn.Background(p.Hover)
					}
					applyTouchPressScale(c, btn, 0.92, disableMotion)
					fg := headerActionTone
					if active {
						fg = p.Accent
					} else if touchHover(c, btn) || btn.Pressed() {
						fg = p.Text
					}
					btn.Children(func() {
						icon.actionView(c, fg)
					})
					btn.OnClick(func() {
						a.touchHapticSelection(c)
						if run != nil {
							run()
						}
					})
				}

				if activeTopSurf != nil && activeTopSurf.Kind == rpKindBrowser && activeTopSurf.InlineRyugi != nil {
					ryugiSurf := activeTopSurf
					reloadBtn := ui.ButtonBase(c.Key("rp-ryugi-reload-"+ryugiSurf.ID)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
						Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(ryugiSurf.BrowserRefreshing)
					fg := headerActionTone
					if ryugiSurf.BrowserRefreshing {
						fg = headerActionTone.Alpha(0.42)
					} else if reloadBtn.Pressed() {
						reloadBtn.Background(p.Pressed)
						fg = p.Text
					} else if touchHover(c, reloadBtn) {
						reloadBtn.Background(p.Hover)
						fg = p.Text
					}
					applyTouchPressScale(c, reloadBtn, 0.92, disableMotion)
					reloadBtn.Children(func() {
						refreshIcon.actionView(c, fg)
					})
					reloadBtn.OnClick(func() {
						a.touchHapticSelection(c)
						a.reloadRightPanelBrowser(ryugiSurf)
						c.Services().Invalidate()
					})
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
				launchRowH = 48
				launchGap = 7
			}
			launcherBotPad := hdrHeight
			if touch && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
				launcherBotPad = max(launcherBotPad, a.viewport.HWBottom+16)
			}
			disableLauncherMotion := a.agentMotionDisabled(c)
			ui.Scroll(c.Key("rp-empty-launcher-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(16, 20, launcherBotPad, 20).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Width(min(float32(336), max(float32(220), contentPaneW-40))).Gap(launchGap).Children(func() {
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
									Grow(1).MinWidth(0).Height(launchRowH).Padding(0, 14).Radius(12).Gap(10).AlignItems(ui.Center).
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
									} else if touchHover(c, btn) || isHighlighted {
										btn.Background(surf.RowHover)
									}
									applyTouchPressScale(c, btn, 0.97, disableLauncherMotion)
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
									if !touch {
										renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
									}
								})
								btn.OnClick(func() {
									if item.available {
										a.touchHapticSelection(c)
										item.run()
									}
								})
							})
						}
					})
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
		// Only the visible Device tab streams video; pause hidden tabs without closing sessions.
		for _, s := range rp.surfaces {
			if s.Kind != rpKindDevice || s.DeviceView == nil || s.DeviceView.IsDestroyed() {
				continue
			}
			wantPaused := s.ID != activeSurf.ID
			if s.DeviceViewPaused != wantPaused {
				s.DeviceViewPaused = wantPaused
				if wantPaused {
					a.evalDeviceWebView(s.DeviceView, "window.__kongDevice && window.__kongDevice.pause()")
				} else {
					a.evalDeviceWebView(s.DeviceView, "window.__kongDevice && window.__kongDevice.resume()")
				}
			}
		}
		bodyHost := ui.Column(c.Key("rp-body-" + activeSurf.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0)
		bodyHost.Children(func() {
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
				a.renderRightPanelDeviceSurfaceV2(c, t, p, tones, surf, tx, blk.ID, rp, activeSurf, ownerChat, sid)
			case rpKindRemoteDesktop:
				a.renderRightPanelRemoteDesktopSurface(c, p, tones, tx, blk.ID, rp, activeSurf, ownerChat, contentPaneW)
			case rpKindSideChat:
				if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
					a.renderRightPanelSideChatSurface(c, t, p, tones, surf, tx, m, wl, subBlk, headerActionTone, fadeContent, contentPaneW)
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
			if activeSurf.Kind != rpKindSideChat {
				a.renderPanelSelectionOverlay(c, t, p, tones, tx, blk, ownerChat, bodyHost, activeSurf.ID)
			}
		})
	})
}

func (a *app) renderRightPanelSideChatSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, m UIMetrics, wl *workspaceLayout, subBlk *UIBlock,
	headerActionTone ui.Color, fadeContent bool, contentPaneW float32,
) {
	if subBlk == nil {
		return
	}
	var sideSess agentsvc.Session
	hasSideSess := false
	if subBlk.SessionID != "" {
		if sess, ok := a.agentFindSession(subBlk.SessionID); ok && sess.IsSideChat() {
			sideSess, hasSideSess = sess, true
		}
	} else if sess, ok := a.draftSideChatPreviewSession(subBlk, a.agent.panes[subBlk.ID]); ok {
		sideSess, hasSideSess = sess, true
	}
	if hasSideSess {
		barH := a.touchControlSize(c, 32)
		ui.Row(c.Key("rp-sidechat-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).
			Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			a.renderAgentSideChatHeader(c, p, tones, tx, wl, subBlk, sideSess, contentPaneW, headerActionTone, false, false)
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}
	}
	ui.Column(c.Key("rp-sidechat-body-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		a.renderAgentChatBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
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

func rightPanelBrowserMatchesLoadError(s *rightPanelSurface, err *mygo.LoadError) bool {
	if s == nil || err == nil || err.Code == -999 || err.Code == 102 {
		return false
	}
	errURL := strings.TrimSpace(err.URL)
	if errURL == "" {
		return true
	}
	if strings.TrimRight(errURL, "/") == strings.TrimRight(strings.TrimSpace(s.BrowserURL), "/") {
		return true
	}
	if s.ExtensionPreview != nil {
		if wantOrigin := extensionViewOrigin(s.BrowserURL); wantOrigin != "" && extensionViewOrigin(errURL) == wantOrigin {
			return true
		}
	}
	return false
}

func (a *app) handleRightPanelBrowserRenderProcessGone(s *rightPanelSurface, wv *mygo.WebView, reason string) {
	if s == nil || s.BrowserView != wv {
		return
	}
	if wv != nil && !wv.IsDestroyed() {
		wv.Destroy()
	}
	s.BrowserView = nil
	if s.ExtensionPreview != nil {
		if s.BrowserCrashRecoveries < 1 {
			s.BrowserCrashRecoveries++
			if s.InlineRyugi != nil && !a.inlineRyugiCanFinish(s.InlineRyugi, s.ExtensionPreview) {
				s.BrowserURL = ""
				a.invalidateExtensionSurface(s)
				return
			}
			a.loadExtensionArtifactPreview(s.ExtensionPreview, s)
			return
		}
		s.BrowserErr = firstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
		a.invalidateExtensionSurface(s)
		return
	}
	if s.BrowserCrashRecoveries < 1 && s.BrowserURL != "" {
		s.BrowserCrashRecoveries++
		a.navigateRightPanelBrowser(s, s.BrowserURL)
		a.invalidateExtensionSurface(s)
		return
	}
	s.BrowserErr = firstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
	a.invalidateExtensionSurface(s)
}

func (a *app) navigateRightPanelBrowser(s *rightPanelSurface, rawURL string) {
	norm := normalizeRightPanelBrowserURL(rawURL)
	originURL := s.BrowserURL
	sameURL := originURL != "" && originURL == norm
	s.BrowserURL = norm
	s.BrowserDraft = norm
	s.BrowserErr = ""
	s.ExtensionTicketErr = false
	if s.ExtensionPreview != nil && extensionViewOrigin(originURL) != extensionViewOrigin(norm) {
		a.releaseExtensionViewOrigin(originURL)
	}
	if norm == "" {
		return
	}
	u, err := url.Parse(norm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		s.BrowserErr = "Only http:// and https:// URLs are supported."
		return
	}
	var extLocaleTag string
	if s.ExtensionPreview != nil {
		extLocaleTag, _, _ = extensionBrowserLocale(a.extensionEffectiveLocale())
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() && s.ExtensionLocale != extLocaleTag {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = extLocaleTag
	} else if s.ExtensionLocale != "" {
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = ""
	}
	host := s.BrowserWindow
	if host == nil {
		host = a.win
	}
	if a.runtimeReady && host != nil && !host.IsDestroyed() {
		created := false
		if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
			pageOpts := mygo.PageOptions{Untrusted: true}
			if s.ExtensionPreview != nil {
				pageOpts.PreloadScript = extensionLocalePreloadScript(extLocaleTag)
				pageOpts.PreloadAllFrames = true
			}
			wv, wErr := host.NewWebView(mygo.WebViewOptions{BackgroundColor: "#ffffff", Page: pageOpts})
			if wErr != nil {
				s.BrowserErr = wErr.Error()
				return
			}
			s.BrowserView = wv
			created = true
			wv.Page().OnDidFinishLoad(func() {
				if s.BrowserView == wv {
					s.BrowserCrashRecoveries = 0
				}
			})
			wv.Page().OnDidFailLoad(func(err *mygo.LoadError) {
				if s.BrowserView == wv && rightPanelBrowserMatchesLoadError(s, err) {
					s.BrowserErr = firstNonEmptyString(strings.TrimSpace(err.Description), "Failed to load page.")
					a.invalidateExtensionSurface(s)
				}
			})
			wv.Page().OnRenderProcessGone(func(reason string) {
				a.handleRightPanelBrowserRenderProcessGone(s, wv, reason)
			})
			wv.Page().OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
				if s.BrowserView != wv || s.ExtensionPreview == nil || ev == nil {
					return
				}
				title := strings.TrimSpace(ev.Title)
				if title == "" || title == "Ryugi" || title == "Artifacts · Ryugi" || title == s.Title {
					return
				}
				s.Title = title
				a.rememberInlineRyugiTitle(s.ExtensionPreview, title)
				a.invalidateExtensionSurface(s)
			})
		}
		loadTargetURL := norm
		if s.ExtensionPreview == nil {
			if port, subpath, ok := nodebridge.ParseLocalhostURL(norm); ok && a.activeKongdClient() != nil {
				targetNode := a.targetNodeID(s.BrowserNodeID)
				if s.BrowserBridgePort > 0 && (s.BrowserBridgePort != port || s.BrowserBridgeNodeID != targetNode) {
					a.nodeBridge.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
					s.BrowserBridgePort = 0
					s.BrowserBridgeNodeID = ""
				}
				bridgedURL, bErr := a.nodeBridge.EnsureLoopbackPortURL(a.activeKongdClient, targetNode, port, subpath)
				if bErr != nil {
					s.BrowserErr = bErr.Error()
					return
				}
				s.BrowserBridgeNodeID = targetNode
				s.BrowserBridgePort = port
				loadTargetURL = bridgedURL
			} else if s.BrowserBridgePort > 0 {
				a.nodeBridge.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
				s.BrowserBridgePort = 0
				s.BrowserBridgeNodeID = ""
			}
		}
		if !created && sameURL && s.ExtensionPreview != nil {
			s.BrowserView.Page().ReloadIgnoringCache()
		} else if lErr := s.BrowserView.Page().LoadURL(loadTargetURL); lErr != nil {
			s.BrowserErr = lErr.Error()
			return
		}
	}
	if s.ExtensionPreview != nil && strings.TrimSpace(s.ExtensionPreview.card.Title) != "" {
		s.Title = s.ExtensionPreview.card.Title
	} else if u.Host != "" {
		s.Title = u.Host
	}
}

func (a *app) reloadRightPanelBrowser(s *rightPanelSurface) {
	if s != nil {
		s.BrowserCrashRecoveries = 0
	}
	if s.ExtensionPreview != nil {
		a.loadExtensionArtifactPreview(s.ExtensionPreview, s)
		return
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserErr = ""
		s.BrowserView.Page().ReloadIgnoringCache()
		return
	}
	a.navigateRightPanelBrowser(s, s.BrowserURL)
}

func (a *app) renderRightPanelBrowserSurface(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, s *rightPanelSurface, ownerChat *UIBlock,
) {
	if s.InlineRyugi != nil {
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.renderExtensionPage(c, t, p, tx, s, true)
		})
		return
	}
	submitAddress := func() {
		if s.BrowserURL != "" && normalizeRightPanelBrowserURL(s.BrowserDraft) == s.BrowserURL {
			a.reloadRightPanelBrowser(s)
		} else {
			originURL := s.BrowserURL
			if s.ExtensionPreviewCancel != nil {
				s.ExtensionPreviewCancel()
				s.ExtensionPreviewCancel = nil
			}
			s.ExtensionPreview = nil
			s.BrowserRefreshing = false
			s.RelPath = ""
			a.navigateRightPanelBrowser(s, s.BrowserDraft)
			a.releaseExtensionViewOrigin(originURL)
		}
		c.Services().Invalidate()
	}
	ui.Row(c.Key("rp-browser-bar-"+s.ID)).FillWidth().Height(36).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		inp := ui.TextInputBase(c.Key("rp-browser-url-"+s.ID), &s.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(tones.Tertiary).
			Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).
			FontSize(12).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
		inp.OnSubmit(submitAddress)

		goBtn := ui.ButtonBase(c.Key("rp-browser-go-"+s.ID)).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
			Label(tx.RpBrowserGo()).Background(p.AccentContainer)
		goBtn.Children(func() {
			ui.Text(c, tx.RpBrowserGo()).FontSize(11.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
		})
		goBtn.OnClick(submitAddress)

		if s.BrowserURL != "" {
			reloadBtn := ui.ButtonBase(c.Key("rp-browser-reload-"+s.ID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(s.BrowserRefreshing)
			if reloadBtn.Hovered() {
				reloadBtn.Background(p.Hover)
			}
			reloadBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
			reloadBtn.OnClick(func() {
				a.reloadRightPanelBrowser(s)
				c.Services().Invalidate()
			})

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
		ui.Column(c.Key("rp-browser-wv-" + s.ID)).Grow(1).FillWidth().MinHeight(0).Padding(8).Gap(6).Children(func() {
			if s.BrowserErr != "" {
				ui.Text(c, s.BrowserErr).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…").Selectable()
			}
			ui.WebView(c, s.BrowserView).Grow(1).MinHeight(0).Radius(8).Clip()
		})
		return
	}

	ui.Column(c.Key("rp-browser-empty-" + s.ID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		rpBrowserIcon.standardView(c, tones.Tertiary)
		if s.BrowserURL != "" {
			ui.Text(c, s.BrowserURL).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
		} else {
			ui.Text(c, tx.RpBrowserEmptyTitle()).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
		}
		if s.BrowserErr != "" {
			ui.Text(c, s.BrowserErr).FontSize(11.5).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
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
	ui.Scroll(c.Key("rp-pr-scroll-"+s.ID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
		prCol := ui.Column(c.Key("rp-pr-col-" + s.ID)).FillWidth().Padding(16).Gap(10).Selectable()
		a.attachPanelSelectable(c, rpID, textSelectionSource{Kind: "pr"}, prCol)
		prCol.Children(func() {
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
	ui.Scroll(c.Key("rp-prs-list-"+rpID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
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

func (a *app) renderRightPanelRemoteDesktopSurface(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	rpID string, rp *rightPanelPane, s *rightPanelSurface, ownerChat *UIBlock, contentPaneW float32,
) {
	st := a.remoteDesktopState()
	services := c.Services()
	st.readClipboard = services.ReadClipboard
	st.writeClipboard = services.WriteClipboard

	if st.open && st.embeddedRPBlockID == rpID && st.embeddedSurfaceID == s.ID {
		if strings.TrimSpace(st.label) != "" {
			s.Title = strings.TrimSpace(st.label)
		}
		if !st.pausedAt.IsZero() && st.pausedForBackground {
			a.resumeRemoteDesktop()
		}
		a.remoteDesktopEmbeddedStage(c, p, tx, contentPaneW, func() {
			a.closeRightPanelSurface(rpID, rp, s.ID)
		}, func() {
			a.popOutRemoteDesktopToWindow()
		})
		return
	}

	// Fallback if the embedded session was disconnected or moved elsewhere.
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	a.renderFilePreviewEmptyCard(c, p, tx, wsRemoteDesktopIcon, tx.RpSurfaceRemoteDesktop(), tx.RemoteDesktopSessionTooltip(), func() {
		settingsPrimaryButton(c, "rp-rd-reopen-"+rpID, p, tx.RemoteRetry()).OnClick(func() {
			a.openRightPanelSurface(anchorID, rpKindRemoteDesktop, "")
		})
	})
}
