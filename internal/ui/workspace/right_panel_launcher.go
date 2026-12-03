package workspace

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (w *Controller) CloseEmptyRightPanel(rpID string) {
	if w == nil || rpID == "" {
		return
	}
	if wl := w.host.Layout(); wl != nil {
		if rpBlk := wl.Blocks[rpID]; rpBlk != nil && rpBlk.Kind == kit.BlockKindRightPanel {
			if win := wl.WindowContainingBlock(rpID); win != nil {
				owner := w.OwningChatBlockInWindow(win, rpBlk)
				if owner == nil {
					owner = w.host.PrimaryChatBlockInWindow(win)
				}
				wasFocused := win.FocusedBlockID == rpID
				if win.ZoomedBlockID == rpID {
					win.ZoomedBlockID = ""
				}
				prevWin := wl.ActiveWindowID
				wl.ActiveWindowID = win.ID
				closed := wl.CloseBlockWithReplacement(rpID, true)
				if prevWin != win.ID {
					wl.ActiveWindowID = prevWin
				}
				if closed {
					if owner != nil && owner.ID != rpID && wl.Blocks[owner.ID] != nil &&
						(wasFocused || win.FocusedBlockID == "" || wl.Blocks[win.FocusedBlockID] == nil) {
						win.FocusedBlockID = owner.ID
						if wasFocused && owner.Kind == kit.BlockKindAgentChat {
							w.host.FocusChatComposer(owner.ID)
						}
					}
					w.host.RecordWorkspaceNav()
				}
				return
			}
		}
	}
	for stashKey, stash := range w.SessionLayouts {
		if stash != nil && stash.Blocks[rpID] != nil {
			w.RemoveStashedPane(stashKey, stash, rpID)
			return
		}
	}
	for ownerKey, hidden := range w.HiddenRightPanels {
		if hidden != nil && hidden.Block != nil && hidden.Block.ID == rpID {
			w.DestroyHiddenRightPanel(ownerKey)
			return
		}
	}
}

func (w *Controller) CloseRightPanelSurface(rpID string, rp *RightPanelPane, surfID string) {
	w.CloseRightPanelSurfaceInternal(rpID, rp, surfID, true)
}

func (w *Controller) CloseRightPanelSurfaceInternal(rpID string, rp *RightPanelPane, surfID string, recordHistory bool) {
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.Surfaces {
		if s.ID == surfID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	target := rp.Surfaces[idx]
	if recordHistory {
		w.recordClosedRightPanelTab(rpID, target)
	}
	activeChanged := rp.ActiveSurfaceID == surfID
	rp.Surfaces = append(rp.Surfaces[:idx], rp.Surfaces[idx+1:]...)
	if activeChanged {
		if len(rp.Surfaces) == 0 {
			rp.ActiveSurfaceID = ""
		} else if idx < len(rp.Surfaces) {
			rp.ActiveSurfaceID = rp.Surfaces[idx].ID
			rp.RevealSurfaceID = rp.ActiveSurfaceID
		} else {
			rp.ActiveSurfaceID = rp.Surfaces[len(rp.Surfaces)-1].ID
			rp.RevealSurfaceID = rp.ActiveSurfaceID
		}
	}
	w.DestroyRightPanelSurfaceResources(rpID, target)
	if len(rp.Surfaces) == 0 {
		rp.AddMenuOpen = false
		rp.AddMenuHighlightIdx = -1
		if !(recordHistory && w.shouldKeepEmptyRightPanelOpen(rpID)) {
			w.CloseEmptyRightPanel(rpID)
		}
	} else if activeChanged {
		w.FocusActiveRightPanelSurface(rpID)
	}
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
}

func (w *Controller) CloseActiveRightPanelSurface(rpID string) bool {
	if w == nil || rpID == "" || w.RightPanels == nil {
		return false
	}
	rp := w.RightPanels[rpID]
	if rp == nil || len(rp.Surfaces) == 0 {
		return false
	}
	surfID := rp.ActiveSurfaceID
	found := false
	for _, s := range rp.Surfaces {
		if s.ID == surfID {
			found = true
			break
		}
	}
	if !found {
		surfID = rp.Surfaces[len(rp.Surfaces)-1].ID
	}
	w.CloseRightPanelSurface(rpID, rp, surfID)
	if len(rp.Surfaces) > 0 {
		w.host.RecordWorkspaceNav()
	}
	return true
}

func (w *Controller) closeOtherRightPanelSurfaces(rpID string, rp *RightPanelPane, keepID string) {
	if rp == nil {
		return
	}
	kept := make([]*RightPanelSurface, 0, 1)
	var removed []*RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == keepID {
			kept = append(kept, s)
		} else {
			removed = append(removed, s)
		}
	}
	rp.Surfaces = kept
	if len(kept) > 0 {
		rp.ActiveSurfaceID = kept[0].ID
		rp.RevealSurfaceID = kept[0].ID
	} else {
		rp.ActiveSurfaceID = ""
	}
	for _, s := range removed {
		w.recordClosedRightPanelTab(rpID, s)
		w.DestroyRightPanelSurfaceResources(rpID, s)
	}
	if len(rp.Surfaces) == 0 {
		w.CloseEmptyRightPanel(rpID)
	} else {
		w.FocusActiveRightPanelSurface(rpID)
	}
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
}

func (w *Controller) closeRightOfRightPanelSurface(rpID string, rp *RightPanelPane, fromID string) {
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.Surfaces {
		if s.ID == fromID {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(rp.Surfaces) {
		return
	}
	for _, s := range rp.Surfaces[idx+1:] {
		w.recordClosedRightPanelTab(rpID, s)
		w.DestroyRightPanelSurfaceResources(rpID, s)
	}
	rp.Surfaces = rp.Surfaces[:idx+1]
	stillExists := false
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID {
			stillExists = true
			break
		}
	}
	if !stillExists {
		rp.ActiveSurfaceID = fromID
		rp.RevealSurfaceID = fromID
		w.FocusActiveRightPanelSurface(rpID)
	}
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
}

func (w *Controller) CloseAllRightPanelSurfaces(rpID string, rp *RightPanelPane) {
	if rp == nil {
		return
	}
	surfaces := rp.Surfaces
	rp.Surfaces = nil
	rp.ActiveSurfaceID = ""
	for _, s := range surfaces {
		w.recordClosedRightPanelTab(rpID, s)
		w.DestroyRightPanelSurfaceResources(rpID, s)
	}
	rp.AddMenuOpen = false
	rp.AddMenuHighlightIdx = -1
	if !w.shouldKeepEmptyRightPanelOpen(rpID) {
		w.CloseEmptyRightPanel(rpID)
	}
	w.host.SyncAgentAttachments()
	w.host.InvalidateAllWindows()
}

func (w *Controller) shouldKeepEmptyRightPanelOpen(rpID string) bool {
	if w == nil || rpID == "" || !w.UsesPhoneSessionRoot() || w.NavA.PhoneOnSessionList {
		return false
	}
	wl := w.host.Layout()
	if wl == nil {
		return false
	}
	win := wl.WindowContainingBlock(rpID)
	return win != nil && win.FocusedBlockID == rpID
}

func RightPanelSurfaceIcon(kind string, filePath string) kit.IconRef {
	switch kind {
	case RPKindBrowser:
		return kit.RpBrowserIcon
	case RPKindTerminal:
		return kit.RpTerminalIcon
	case RPKindFiles:
		return kit.RpFilesIcon
	case RPKindFile:
		return kit.FilePreviewIconForPath(filePath)
	case RPKindDiff:
		return kit.RpDiffIcon
	case RPKindPR:
		return kit.WSPullRequestIcon
	case RPKindPRs:
		return kit.RpLinkedPRIcon
	case RPKindDevice:
		return kit.RpDeviceIcon
	case RPKindRemoteDesktop:
		return kit.WSRemoteDesktopIcon
	case RPKindSideChat:
		return kit.RpSideChatIcon
	case RPKindWire:
		return kit.WireInspectorIcon
	default:
		return kit.WorkspaceIcon
	}
}

func (w *Controller) ensureRightPanelPRs(rpID string, rp *RightPanelPane, serverID, rootPath string, force bool) {
	if rp == nil || strings.TrimSpace(rootPath) == "" {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	cleanRoot := filepath.Clean(rootPath)
	if !force && rp.PRLoaded && rp.PRServerID == sid && rp.PRRootPath == cleanRoot && time.Since(rp.PRFetchedAt) < 20*time.Second {
		return
	}
	if rp.PRLoading && rp.PRServerID == sid && rp.PRRootPath == cleanRoot {
		return
	}
	rp.PRLoading = true
	rp.PRServerID = sid
	rp.PRRootPath = cleanRoot

	if !w.host.HasControlBackendFor(sid) {
		rp.PRLoading = false
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		var out kongrpc.FSGitPullRequestsOutput
		_, err := w.host.CallServerNode(ctx, sid, "fs.git_prs", kongrpc.FSGitPullRequestsInput{Path: cleanRoot}, &out)
		mygo.RunOnMain(func() {
			cur := w.RightPanels[rpID]
			if cur == nil || cur.PRRootPath != cleanRoot {
				return
			}
			cur.PRLoading = false
			cur.PRLoaded = true
			cur.PRFetchedAt = time.Now()
			if err == nil {
				cur.PROut = out
			}
			w.host.InvalidateAllWindows()
		})
	}()
}

func (w *Controller) OpenRightPanelDeviceTarget(anchorBlockID string, target any) string {
	rpID := w.EnsureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return ""
	}
	rp := w.EnsureRightPanelPane(rpID)
	wantKey := w.host.SimDevTargetKeyFromRef(target)
	for _, existing := range rp.Surfaces {
		if existing.Kind == RPKindDevice {
			if k, ok := w.host.SimDevTargetKey(existing.DevView); ok && k == wantKey {
				rp.ActiveSurfaceID = existing.ID
				rp.RevealSurfaceID = existing.ID
				w.host.SimDevRefreshDetailAsync(target, false)
				w.host.InvalidateAllWindows()
				return existing.ID
			}
		}
	}
	for _, existing := range rp.Surfaces {
		if existing.Kind == RPKindDevice {
			if _, ok := w.host.SimDevTargetKey(existing.DevView); !ok {
				w.host.SimDevSetTarget(&existing.DevView, target, "phone")
				if name := w.host.SimDevTargetName(target); name != "" {
					existing.Title = name
				}
				rp.ActiveSurfaceID = existing.ID
				rp.RevealSurfaceID = existing.ID
				w.host.SimDevRefreshDetailAsync(target, true)
				w.host.InvalidateAllWindows()
				return existing.ID
			}
		}
	}
	rp.NextSurfSeq++
	title := w.host.SimDevTargetName(target)
	if title == "" {
		title = w.host.Msg().RpSurfaceDevice()
	}
	surf := &RightPanelSurface{
		ID:      fmt.Sprintf("rps-%d", rp.NextSurfSeq),
		Kind:    RPKindDevice,
		Title:   title,
		DevView: w.host.SimDevNewTargetView(target, "phone"),
	}
	rp.Surfaces = append(rp.Surfaces, surf)
	rp.ActiveSurfaceID = surf.ID
	rp.RevealSurfaceID = surf.ID
	w.host.SimDevRefreshDetailAsync(target, true)
	w.host.InvalidateAllWindows()
	return surf.ID
}

type rpLauncherOption struct {
	kind           string
	label          string
	tooltip        string
	shortcut       string
	icon           kit.IconRef
	badge          string
	alreadyOpen    bool
	available      bool
	disabledReason string
	run            func()
}

type rpLauncherArgs struct {
	tx        locales.Messages
	rpID      string
	rp        *RightPanelPane
	ownerChat *kit.UIBlock
	sum       kongrpc.FSGitSummaryOutput
	hasProj   bool
	sid       string
	root      string
}

func (w *Controller) buildRightPanelLauncherOptions(args rpLauncherArgs) []rpLauncherOption {
	tx, rpID, rp, ownerChat, sum, hasProj, sid, root :=
		args.tx, args.rpID, args.rp, args.ownerChat, args.sum, args.hasProj, args.sid, args.root
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	hasWorkspace := hasProj && strings.TrimSpace(root) != ""
	isServerThread := ownerChat != nil && strings.TrimSpace(ownerChat.SessionID) != ""
	diffAvail := isServerThread && sum.IsRepo
	diffReason := tx.RpDisabledNoDiff()

	prAvail := rp.PROut.Available && rp.PROut.CurrentPR != nil
	prsAvail := rp.PROut.Available && len(rp.PROut.PullRequests) > 0

	rdAvail := ownerChat != nil && w.host.RDCanQuickOpen(ownerChat.ID)
	rdTooltip := ""
	if rdAvail {
		rdTooltip = w.host.RDTooltipForBlock(tx, ownerChat.ID)
	}

	ownerChatID := ""
	if ownerChat != nil {
		ownerChatID = ownerChat.ID
	}
	sideReason := w.host.SideChatDisabledReason(tx, ownerChatID)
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
		if ownerSess, hasSess := w.host.FindSession(wireSessID); hasSess && w.host.WireSupportsEngine(ownerSess.EffectiveEngine()) {
			wireAvail = true
			wireReason = ""
		} else {
			wireReason = tx.WireInspectorEmptyCodexOnly()
		}
	}

	options := []rpLauncherOption{
		{
			kind:      RPKindBrowser,
			label:     tx.RpSurfaceBrowser(),
			shortcut:  "B",
			icon:      kit.RpBrowserIcon,
			available: true,
			run:       func() { w.OpenRightPanelSurface(anchorID, RPKindBrowser, "") },
		},
		{
			kind:           RPKindTerminal,
			label:          tx.RpSurfaceTerminal(),
			shortcut:       "T",
			icon:           kit.RpTerminalIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindTerminal, "") },
		},
		{
			kind:           RPKindFiles,
			label:          tx.RpSurfaceFiles(),
			shortcut:       "F",
			icon:           kit.RpFilesIcon,
			available:      hasWorkspace,
			disabledReason: tx.RpDisabledNoWorkspace(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindFiles, "") },
		},
		{
			kind:           RPKindDiff,
			label:          tx.RpSurfaceDiff(),
			shortcut:       "D",
			icon:           kit.RpDiffIcon,
			available:      diffAvail,
			disabledReason: diffReason,
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindDiff, "") },
		},
		{
			kind:           RPKindPR,
			label:          tx.RpSurfacePR(),
			shortcut:       "P",
			icon:           kit.WSPullRequestIcon,
			available:      prAvail,
			disabledReason: tx.RpDisabledNoBranchPR(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindPR, "") },
		},
		{
			kind:           RPKindPRs,
			label:          tx.RpSurfaceLinkedPRs(),
			shortcut:       "L",
			icon:           kit.RpLinkedPRIcon,
			available:      prsAvail,
			disabledReason: tx.RpDisabledNoLinkedPRs(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindPRs, "") },
		},
		{
			kind:           RPKindDevice,
			label:          tx.RpSurfaceDevice(),
			shortcut:       "M",
			icon:           kit.RpDeviceIcon,
			available:      w.IsDesktopPlatform() || kit.NormalizeServerID(sid) != kit.LocalServerID,
			disabledReason: tx.RpDisabledDeviceRemoteRequired(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindDevice, "") },
		},
		{
			kind:           RPKindRemoteDesktop,
			label:          tx.RpSurfaceRemoteDesktop(),
			tooltip:        rdTooltip,
			shortcut:       "R",
			icon:           kit.WSRemoteDesktopIcon,
			available:      rdAvail,
			disabledReason: tx.RpDisabledNoRemoteHosts(),
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindRemoteDesktop, "") },
		},
		{
			kind:           RPKindSideChat,
			label:          tx.RpSurfaceSideChat(),
			shortcut:       "S",
			icon:           kit.RpSideChatIcon,
			available:      sideAvail,
			disabledReason: sideReason,
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindSideChat, "") },
		},
		{
			kind:           RPKindWire,
			label:          tx.RpSurfaceWireInspector(),
			tooltip:        tx.WireInspectorToggleTooltip(),
			shortcut:       "W",
			icon:           kit.WireInspectorIcon,
			available:      wireAvail,
			disabledReason: wireReason,
			run:            func() { w.OpenRightPanelSurface(anchorID, RPKindWire, wireSessID) },
		},
	}
	if w.host.CanOpenInLocalHostShell(sid) || kit.NormalizeServerID(sid) != kit.LocalServerID {
		for _, act := range w.host.ExtEnabledSidebarActions(sid) {
			pluginID, actionID := act.PluginID, act.ActionID
			shortcut := ""
			if agentproto.IsArtideckPluginID(pluginID) && actionID == "home" {
				shortcut = "A"
			}
			options = append(options, rpLauncherOption{
				kind:      "ext:" + pluginID + ":" + actionID,
				label:     act.Label,
				shortcut:  shortcut,
				icon:      act.Icon,
				available: true,
				run:       func() { w.OpenRightPanelExtensionAction(anchorID, pluginID, actionID) },
			})
		}
	}
	w.populateRightPanelLauncherMeta(rp, sum, options)
	return options
}

func (w *Controller) populateRightPanelLauncherMeta(rp *RightPanelPane, sum kongrpc.FSGitSummaryOutput, options []rpLauncherOption) {
	for i := range options {
		opt := &options[i]
		switch opt.kind {
		case RPKindDiff:
			if opt.available {
				if n := max(sum.ChangedFiles, len(sum.Files)); n > 0 {
					opt.badge = strconv.Itoa(n)
				}
			}
		case RPKindPRs:
			if opt.available && rp != nil && len(rp.PROut.PullRequests) > 0 {
				opt.badge = strconv.Itoa(len(rp.PROut.PullRequests))
			}
		}
		if rp == nil {
			continue
		}
		switch {
		case opt.kind == RPKindFiles || opt.kind == RPKindDiff || opt.kind == RPKindPRs || opt.kind == RPKindWire || opt.kind == RPKindDevice:
			for _, s := range rp.Surfaces {
				if s != nil && s.Kind == opt.kind {
					opt.alreadyOpen = true
					break
				}
			}
		case opt.kind == RPKindBrowser || opt.kind == RPKindTerminal || opt.kind == RPKindRemoteDesktop || opt.kind == RPKindSideChat:
			count := 0
			for _, s := range rp.Surfaces {
				if s == nil || s.Kind != opt.kind {
					continue
				}
				if opt.kind == RPKindBrowser && s.Page != nil {
					isExt := false
					for j := range options {
						if strings.HasPrefix(options[j].kind, "ext:") {
							if pid, aid, ok := strings.Cut(strings.TrimPrefix(options[j].kind, "ext:"), ":"); ok && w.host.ExtMatchesSidebarAction(s.Page, pid, aid) {
								isExt = true
								break
							}
						}
					}
					if isExt {
						continue
					}
				}
				count++
			}
			if count > 0 {
				opt.alreadyOpen = true
				if opt.badge == "" && count > 1 {
					opt.badge = strconv.Itoa(count)
				}
			}
		case opt.kind == RPKindPR:
			if rp.PROut.CurrentPR != nil {
				for _, s := range rp.Surfaces {
					if s != nil && s.Kind == RPKindPR && s.PRNumber == rp.PROut.CurrentPR.Number {
						opt.alreadyOpen = true
						break
					}
				}
			}
		case strings.HasPrefix(opt.kind, "ext:"):
			rest := strings.TrimPrefix(opt.kind, "ext:")
			if pluginID, actionID, ok := strings.Cut(rest, ":"); ok {
				for _, s := range rp.Surfaces {
					if s != nil && s.Kind == RPKindBrowser && s.Page != nil && w.host.ExtMatchesSidebarAction(s.Page, pluginID, actionID) {
						opt.alreadyOpen = true
						break
					}
				}
			}
		}
	}
}

func renderRightPanelKbdBadge(c *ui.Context, surf kit.AgentSurfaceSpec, tones kit.AgentTones, text string, enabled bool) {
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
