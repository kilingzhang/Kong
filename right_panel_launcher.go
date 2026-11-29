package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
	"kong/locales"
	"path/filepath"
	"strings"
	"time"
)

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
							a.agent.ensurePaneView(owner.ID).compFocus.composerHandle.Focus()
						}
					}
					a.recordWorkspaceNav()
				}
				return
			}
		}
	}
	for stashKey, stash := range a.paneMaps.sessionLayouts {
		if stash != nil && stash.Blocks[rpID] != nil {
			a.removeStashedPane(stashKey, stash, rpID)
			return
		}
	}
	for ownerKey, hidden := range a.paneMaps.hiddenRightPanels {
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
	if a == nil || rpID == "" || a.paneMaps.rightPanels == nil {
		return false
	}
	rp := a.paneMaps.rightPanels[rpID]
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

func rightPanelSurfaceIcon(kind string, filePath string) kit.IconRef {
	switch kind {
	case rpKindBrowser:
		return kit.RpBrowserIcon
	case rpKindTerminal:
		return kit.RpTerminalIcon
	case rpKindFiles:
		return kit.RpFilesIcon
	case rpKindFile:
		return kit.FilePreviewIconForPath(filePath)
	case rpKindDiff:
		return kit.RpDiffIcon
	case rpKindPR:
		return kit.WSPullRequestIcon
	case rpKindPRs:
		return kit.RpLinkedPRIcon
	case rpKindDevice:
		return kit.RpDeviceIcon
	case rpKindRemoteDesktop:
		return kit.WSRemoteDesktopIcon
	case rpKindSideChat:
		return kit.RpSideChatIcon
	case rpKindWire:
		return kit.WireInspectorIcon
	default:
		return kit.WorkspaceIcon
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

	if !a.gwMgr().HasControlBackendFor(sid) {
		rp.prLoading = false
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		var out kongrpc.FSGitPullRequestsOutput
		_, err := a.gwMgr().CallServerNode(ctx, sid, "fs.git_prs", kongrpc.FSGitPullRequestsInput{Path: cleanRoot}, &out)
		mygo.RunOnMain(func() {
			cur := a.paneMaps.rightPanels[rpID]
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

func (a *app) openRightPanelDeviceTarget(anchorBlockID string, target simdevices.TargetRef) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return ""
	}
	rp := a.ensureRightPanelPane(rpID)
	wantKey := target.Key()
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindDevice && existing.devView.DeviceTarget != nil && existing.devView.DeviceTarget.Key() == wantKey {
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			a.subsystems.simDevices.RefreshDetailAsync(target.ServerID, target.HostID, target.DeviceID, false)
			a.invalidateAllWindows()
			return existing.ID
		}
	}
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindDevice && existing.devView.DeviceTarget == nil {
			cp := target
			existing.devView.DeviceTarget = &cp
			if target.Name != "" {
				existing.Title = target.Name
			}
			if existing.devView.DevicePresentation == "" {
				existing.devView.DevicePresentation = "phone"
			}
			rp.activeSurfaceID = existing.ID
			rp.revealSurfaceID = existing.ID
			a.subsystems.simDevices.RefreshDetailAsync(target.ServerID, target.HostID, target.DeviceID, true)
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
		ID:    fmt.Sprintf("rps-%d", rp.nextSurfSeq),
		Kind:  rpKindDevice,
		Title: title,
		devView: simdevices.SurfaceViewerState{
			DeviceTarget:       &cp,
			DevicePresentation: "phone",
		},
	}
	rp.surfaces = append(rp.surfaces, surf)
	rp.activeSurfaceID = surf.ID
	rp.revealSurfaceID = surf.ID
	a.subsystems.simDevices.RefreshDetailAsync(target.ServerID, target.HostID, target.DeviceID, true)
	a.invalidateAllWindows()
	return surf.ID
}

type rpLauncherOption struct {
	kind           string
	label          string
	tooltip        string
	shortcut       string
	icon           kit.IconRef
	available      bool
	disabledReason string
	run            func()
}

func (a *app) buildRightPanelLauncherOptions(tx locales.Messages, rpID string, rp *rightPanelPane, ownerChat *UIBlock, sum kongrpc.FSGitSummaryOutput, hasProj bool, root string) []rpLauncherOption {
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

	rdAvail := ownerChat != nil && a.remoteDesktop().CanQuickOpen(ownerChat.ID)
	rdTooltip := ""
	if rdAvail {
		rdTooltip = a.remoteDesktop().TooltipForBlock(tx, ownerChat.ID)
	}

	ownerChatID := ""
	if ownerChat != nil {
		ownerChatID = ownerChat.ID
	}
	sideReason := a.companion().SideChatDisabledReason(tx, ownerChatID)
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
		if ownerSess, hasSess := a.agentFindSession(wireSessID); hasSess && wireinspector.SupportsEngine(ownerSess.EffectiveEngine()) {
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
			icon:      kit.RpBrowserIcon,
			available: a.isDesktopPlatform(),
			run:       func() { a.openRightPanelSurface(anchorID, rpKindBrowser, "") },
		},
		{
			kind:           rpKindTerminal,
			label:          tx.RpSurfaceTerminal(),
			shortcut:       "T",
			icon:           kit.RpTerminalIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindTerminal, "") },
		},
		{
			kind:           rpKindFiles,
			label:          tx.RpSurfaceFiles(),
			shortcut:       "F",
			icon:           kit.RpFilesIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindFiles, "") },
		},
		{
			kind:           rpKindDiff,
			label:          tx.RpSurfaceDiff(),
			shortcut:       "D",
			icon:           kit.RpDiffIcon,
			available:      diffAvail,
			disabledReason: diffReason,
			run:            func() { a.openRightPanelSurface(anchorID, rpKindDiff, "") },
		},
		{
			kind:           rpKindPR,
			label:          tx.RpSurfacePR(),
			shortcut:       "P",
			icon:           kit.WSPullRequestIcon,
			available:      prAvail,
			disabledReason: tx.RpDisabledNoBranchPR(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindPR, "") },
		},
		{
			kind:           rpKindPRs,
			label:          tx.RpSurfaceLinkedPRs(),
			shortcut:       "L",
			icon:           kit.RpLinkedPRIcon,
			available:      prsAvail,
			disabledReason: tx.RpDisabledNoLinkedPRs(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindPRs, "") },
		},
		{
			kind:           rpKindDevice,
			label:          tx.RpSurfaceDevice(),
			shortcut:       "M",
			icon:           kit.RpDeviceIcon,
			available:      a.isDesktopPlatform() || (ownerChat != nil && normalizeServerID(ownerChat.ServerID) != localServerID),
			disabledReason: tx.RpDisabledDeviceRemoteRequired(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindDevice, "") },
		},
		{
			kind:           rpKindRemoteDesktop,
			label:          tx.RpSurfaceRemoteDesktop(),
			tooltip:        rdTooltip,
			shortcut:       "R",
			icon:           kit.WSRemoteDesktopIcon,
			available:      rdAvail,
			disabledReason: tx.RpDisabledNoRemoteHosts(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindRemoteDesktop, "") },
		},
		{
			kind:           rpKindSideChat,
			label:          tx.RpSurfaceSideChat(),
			shortcut:       "S",
			icon:           kit.RpSideChatIcon,
			available:      sideAvail,
			disabledReason: tx.RpDisabledSideChat(),
			run:            func() { a.openRightPanelSurface(anchorID, rpKindSideChat, "") },
		},
		{
			kind:           rpKindWire,
			label:          tx.RpSurfaceWireInspector(),
			tooltip:        tx.WireInspectorToggleTooltip(),
			shortcut:       "W",
			icon:           kit.WireInspectorIcon,
			available:      wireAvail,
			disabledReason: wireReason,
			run:            func() { a.openRightPanelSurface(anchorID, rpKindWire, wireSessID) },
		},
	}
}

func renderRightPanelKbdBadge(c *ui.Context, surf kit.AgentSurfaceSpec, tones agentTones, text string, enabled bool) {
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
