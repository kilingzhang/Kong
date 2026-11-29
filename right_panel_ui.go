package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"slices"
	"strings"
	"time"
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
	SidebarAction          *kongrpc.ExtensionSidebarAction
	BrowserView            *mygo.WebView
	BrowserRefreshing      bool
	BrowserCrashRecoveries int
	ExtensionPreview       *extensionArtifactPreview
	ExtensionPreviewCancel context.CancelFunc
	ExtensionTicketErr     bool
	ExtensionLocale        string
	InlineArtideck         *inlineArtideckPreview
	devView                rpDeviceViewerState
	devMenus               rpDeviceToolsDraftState
}

type rpDeviceViewerState struct {
	// Mobile simulator / emulator surface state
	DeviceTarget         *deviceTargetRef
	DeviceViewID         string
	DeviceView           *mygo.WebView
	DeviceViewURL        string
	DeviceViewTheme      string
	DeviceViewPaused     bool
	DeviceToolsOpen      bool
	DeviceAxOverlay      bool
	DevicePresentation   string // "phone" | "flat"
	DeviceScreenshotBusy bool
}

type rpDeviceToolsDraftState struct {
	DeviceEventLogOpen     bool
	DeviceMoreMenuOpen     bool
	DeviceTextSizeMenuOpen bool
	DeviceRotateMenuOpen   bool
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
	prOut       kongrpc.FSGitPullRequestsOutput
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
	Media           []agentproto.MediaInput
	SelectedSkills  []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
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
	if a.paneMaps.rightPanels == nil {
		a.paneMaps.rightPanels = make(map[string]*rightPanelPane)
	}
	rp := a.paneMaps.rightPanels[blockID]
	if rp == nil {
		rp = newRightPanelPane()
		a.paneMaps.rightPanels[blockID] = rp
	}
	return rp
}

func (a *app) destroyRightPanelSurfaceResources(rpBlockID string, s *rightPanelSurface) {
	if a == nil || s == nil {
		return
	}
	if a.detachInlineArtideckSurface(s) {
		return
	}
	if s.Kind == rpKindRemoteDesktop {
		st := a.remoteDesktopState()
		if st.open && st.connMeta.embeddedRPBlockID == rpBlockID && st.connMeta.embeddedSurfaceID == s.ID {
			st.connMeta.embeddedRPBlockID = ""
			st.connMeta.embeddedSurfaceID = ""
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
		delete(a.paneMaps.rpSubBlockParents, subID)
		var subBlk *UIBlock
		if wl := a.layout; wl != nil {
			subBlk = wl.Blocks[subID]
		}
		if subBlk == nil {
			for _, hidden := range a.paneMaps.hiddenRightPanels {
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
		for _, hidden := range a.paneMaps.hiddenRightPanels {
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
	rp := a.paneMaps.rightPanels[blockID]
	if rp != nil {
		for _, s := range rp.surfaces {
			a.destroyRightPanelSurfaceResources(blockID, s)
		}
	}
	a.destroyPanelSelection(blockID)
	delete(a.paneMaps.rightPanels, blockID)
}

func (a *app) rightPanelOwningSubBlock(subBlockID string) string {
	if a == nil || subBlockID == "" || a.paneMaps.rpSubBlockParents == nil {
		return ""
	}
	return a.paneMaps.rpSubBlockParents[subBlockID]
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
	if a.paneMaps.rpSubBlockParents == nil {
		a.paneMaps.rpSubBlockParents = make(map[string]string)
	}
	a.paneMaps.rpSubBlockParents[subBlk.ID] = rpBlockID
	return subBlk
}

func (a *app) activeRightPanelSideChatBlock(rpBlk *UIBlock) *UIBlock {
	if a == nil || rpBlk == nil || rpBlk.Kind != blockKindRightPanel || a.layout == nil {
		return nil
	}
	rp := a.paneMaps.rightPanels[rpBlk.ID]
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
	rp := a.paneMaps.rightPanels[rpBlockID]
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
			rp := a.paneMaps.rightPanels[rpBlk.ID]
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
	if a == nil || a.layout == nil || len(a.paneMaps.rightPanels) == 0 {
		return
	}
	wl := a.layout
	for _, win := range wl.Windows {
		for _, id := range leafBlockIDsInWindow(win) {
			rpBlk := wl.Blocks[id]
			if rpBlk == nil || rpBlk.Kind != blockKindRightPanel {
				continue
			}
			rp := a.paneMaps.rightPanels[rpBlk.ID]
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
	if a == nil || win == nil || chatBlk == nil || len(a.paneMaps.hiddenRightPanels) == 0 {
		return 0
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, nil, chatBlk)
	if ownerKey == "" {
		return 0
	}
	hidden := a.paneMaps.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return 0
	}
	rp := a.paneMaps.rightPanels[hidden.Block.ID]
	if rp == nil {
		return 0
	}
	return len(rp.surfaces)
}

func (a *app) destroyHiddenRightPanel(ownerKey string) {
	if a == nil || ownerKey == "" || a.paneMaps.hiddenRightPanels == nil {
		return
	}
	hidden := a.paneMaps.hiddenRightPanels[ownerKey]
	if hidden == nil {
		return
	}
	delete(a.paneMaps.hiddenRightPanels, ownerKey)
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
		delete(a.paneMaps.rpSubBlockParents, subID)
		a.deletePaneBlock(subID)
		if wl != nil {
			delete(wl.Blocks, subID)
		}
	}
}

func (a *app) destroyHiddenRightPanelsForDraftBlock(chatBlockID string) {
	if a == nil || chatBlockID == "" || len(a.paneMaps.hiddenRightPanels) == 0 {
		return
	}
	prefix := "draft:" + chatBlockID + ":"
	var keys []string
	for k := range a.paneMaps.hiddenRightPanels {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		a.destroyHiddenRightPanel(k)
	}
}

func (a *app) pruneHiddenRightPanel(ownerKey string) {
	if a == nil || ownerKey == "" || a.paneMaps.hiddenRightPanels == nil {
		return
	}
	hidden := a.paneMaps.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		delete(a.paneMaps.hiddenRightPanels, ownerKey)
		return
	}
	if parentID, ok := strings.CutPrefix(ownerKey, "sess:"); ok && parentID != "" {
		if _, exists := a.agentFindSession(parentID); !exists {
			a.destroyHiddenRightPanel(ownerKey)
			return
		}
	}
	rp := a.paneMaps.rightPanels[hidden.Block.ID]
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
	if a == nil || len(a.paneMaps.hiddenRightPanels) == 0 {
		return
	}
	keys := make([]string, 0, len(a.paneMaps.hiddenRightPanels))
	for k := range a.paneMaps.hiddenRightPanels {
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
	rp := a.paneMaps.rightPanels[rpBlk.ID]
	if rp == nil || len(rp.surfaces) == 0 {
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
			if st.open && st.connMeta.embeddedRPBlockID == rpBlk.ID && st.connMeta.embeddedSurfaceID == s.ID {
				if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
					releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
				}
				a.pauseRemoteDesktop(true)
				a.syncRemoteDesktopNativeInteraction()
			}
		}
		if s.Kind == rpKindDevice && s.devView.DeviceView != nil && !s.devView.DeviceView.IsDestroyed() && !s.devView.DeviceViewPaused {
			s.devView.DeviceViewPaused = true
			a.evalDeviceWebView(s.devView.DeviceView, "window.__kongDevice && window.__kongDevice.pause()")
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
			if fp := a.paneMaps.filePreviews[sub.ID]; fp != nil {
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
	if a.paneMaps.hiddenRightPanels == nil {
		a.paneMaps.hiddenRightPanels = make(map[string]*hiddenRightPanel)
	}
	if prev := a.paneMaps.hiddenRightPanels[ownerKey]; prev != nil && prev.Block != nil && prev.Block.ID != rpBlk.ID {
		a.destroyHiddenRightPanel(ownerKey)
	}
	a.paneMaps.hiddenRightPanels[ownerKey] = hidden

	wasFocused := win.FocusedBlockID == rpBlk.ID
	if win.ZoomedBlockID == rpBlk.ID {
		win.ZoomedBlockID = ""
	}
	if anchorBlk != nil && anchorBlk.ID != rpBlk.ID && wl.Blocks[anchorBlk.ID] != nil {
		win.FocusedBlockID = anchorBlk.ID
		if wasFocused && anchorBlk.Kind == blockKindAgentChat {
			a.agent.ensurePaneView(anchorBlk.ID).compFocus.composerHandle.Focus()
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
	if a == nil || win == nil || anchorBlk == nil || len(a.paneMaps.hiddenRightPanels) == 0 {
		return ""
	}
	ownerKey := a.rightPanelHiddenOwnerKey(win, nil, anchorBlk)
	if ownerKey == "" {
		return ""
	}
	a.pruneHiddenRightPanel(ownerKey)
	hidden := a.paneMaps.hiddenRightPanels[ownerKey]
	if hidden == nil || hidden.Block == nil {
		return ""
	}
	rp := a.paneMaps.rightPanels[hidden.Block.ID]
	if rp == nil || len(rp.surfaces) == 0 {
		a.destroyHiddenRightPanel(ownerKey)
		return ""
	}
	wl := a.ensureLayout()
	pct := hidden.SplitPct
	if pct < 15 || pct > 85 {
		pct = kit.GoldenSplitPct
	}
	placed := false
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		if next, ok := splitTreeLeafDirectional(layer.Layout, splitTreeLeafOpts{targetBlockID: anchorBlk.ID, newBlockID: hidden.Block.ID, direction: "horizontal", splitID: wl.allocID("split"), firstLeafID: wl.allocID("leaf"), secondLeafID: wl.allocID("leaf"), percent: pct}); ok {
			layer.Layout = next
			layer.Minimized = false
			placed = true
			break
		}
	}
	if !placed {
		return ""
	}
	delete(a.paneMaps.hiddenRightPanels, ownerKey)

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
	newID := wl.splitBlockSideWithPercent(anchorBlk.ID, "right", blockKindRightPanel, kit.GoldenSplitPct)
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
