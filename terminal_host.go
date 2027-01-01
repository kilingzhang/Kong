package main

import (
	"context"
	chat "kong/internal/ui/chat"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	terminalui "kong/internal/ui/terminal"
	"kong/locales"
)

type terminalHost struct {
	a *app
}

func (h *terminalHost) MainWindow() *mygo.Window                 { return h.a.win }
func (h *terminalHost) DesktopPlatform() bool                    { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *terminalHost) UseTouchUI(c *ui.Context) bool            { return h.a.wsCtrl().UseTouchUI(c) }
func (h *terminalHost) MotionDisabled(c *ui.Context) bool        { return h.a.agentMotionDisabled(c) }
func (h *terminalHost) TouchHapticLight(c *ui.Context)           { h.a.wsCtrl().TouchHapticLight(c) }
func (h *terminalHost) TouchHapticSelection(c *ui.Context)       { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *terminalHost) BlurFocusedInputs(c *ui.Context)          { h.a.wsCtrl().BlurFocusedInputs(c) }
func (h *terminalHost) Tx(c *ui.Context) locales.Messages        { return h.a.tx(c) }
func (h *terminalHost) Msg() locales.Messages                    { return h.a.msg() }
func (h *terminalHost) Material() int                            { return h.a.material }
func (h *terminalHost) TerminalPrefs() prefs.TerminalPreferences { return h.a.prefs.Terminal }
func (h *terminalHost) CodeFontChoice() string                   { return h.a.prefs.Interface.MonoFontFamily }
func (h *terminalHost) NotificationPrefs() prefs.NotificationPreferences {
	return h.a.prefs.Notifications
}

func (h *terminalHost) ApplyFontZoom(reset bool, steps int) {
	if reset {
		h.a.prefs.Terminal.FontSize = 13
	} else {
		h.a.prefs.Terminal.FontSize += float64(steps)
	}
	h.a.prefs.Terminal.Normalize()
	h.a.preferencesChanged()
}

func (h *terminalHost) ActiveAppTheme(dark bool) (prefs.AppTheme, bool) {
	return h.a.activeAppTheme(dark)
}

func (h *terminalHost) ShortcutBinding(actionID string) (ui.Modifiers, ui.Key, bool) {
	bound := shortcutsui.Key(h.a.prefs.Shortcuts, actionID)
	if bound == "" {
		return 0, ui.KeyUnknown, false
	}
	return shortcutsui.Parse(bound)
}

func (h *terminalHost) RunOnMain(fn func())   { h.a.agentRunOnMain(fn) }
func (h *terminalHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *terminalHost) RecordWorkspaceNav()   { h.a.chatCtrl().RecordWorkspaceNav() }
func (h *terminalHost) HandleActivity(ev terminalui.ActivityEvent) {
	h.a.shell().HandleActivity(shellui.ActivityEvent{
		ID:          ev.ID,
		Title:       ev.Title,
		Body:        ev.Body,
		Status:      ev.Status,
		ActionLabel: ev.ActionLabel,
		OnAction:    ev.OnAction,
	})
}

func (h *terminalHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}
func (h *terminalHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *terminalHost) ServerGenFor(serverID string) uint64 {
	return h.a.gwMgr().ServerGenFor(serverID)
}
func (h *terminalHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *terminalHost) TargetNodeID(serverID string) string {
	return h.a.gwMgr().TargetNodeID(serverID)
}
func (h *terminalHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *terminalHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}
func (h *terminalHost) QualifyTerminalInfo(serverID string, info kongproto.SessionInfo) kongproto.SessionInfo {
	return h.a.gwMgr().QualifyTerminalInfo(serverID, info)
}
func (h *terminalHost) DeviceForServer(serverID string) string {
	return h.a.gwMgr().DeviceForServer(serverID)
}
func (h *terminalHost) HostNotConnectedError(serverID string) error {
	return hostNotConnectedError{ServerID: serverID}
}

func (a *app) terminalBlockMeta(blk *UIBlock) terminalui.BlockMeta {
	if blk == nil {
		return terminalui.BlockMeta{}
	}
	return terminalui.BlockMeta{
		BlockID:        blk.ID,
		TerminalID:     blk.TerminalID,
		ServerID:       blk.ServerID,
		ProjectID:      blk.ProjectID,
		AgentSessionID: blk.AgentSessionID,
		Cwd:            a.terminalBlockCwd(blk),
		Command:        blk.TerminalCommand,
	}
}

func (h *terminalHost) FindTerminalBlock(blockID string) (terminalui.BlockMeta, bool, bool) {
	blk, _, stash := h.a.findTerminalBlock(blockID)
	if blk == nil {
		return terminalui.BlockMeta{}, false, false
	}
	return h.a.terminalBlockMeta(blk), stash != nil, true
}

func (h *terminalHost) MatchingTerminalBlockIDs(terminalID string) []string {
	return h.a.matchingTerminalBlockIDs(terminalID)
}

func (h *terminalHost) HasOtherTerminalBlock(terminalID, exceptBlockID string) bool {
	return h.a.hasOtherTerminalBlock(terminalID, exceptBlockID)
}

func (h *terminalHost) SetBlockTerminalID(blockID, terminalID string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		blk.TerminalID = terminalID
	}
}
func (h *terminalHost) SetBlockServerID(blockID, serverID string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		blk.ServerID = serverID
	}
}
func (h *terminalHost) SetBlockCwd(blockID, cwd string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		h.a.setTerminalBlockCwd(blk, cwd)
	}
}
func (h *terminalHost) SetBlockProjectID(blockID, projectID string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		blk.ProjectID = projectID
	}
}
func (h *terminalHost) SetBlockAgentSessionID(blockID, sessionID string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		blk.AgentSessionID = sessionID
	}
}
func (h *terminalHost) InitBlockDefaultsIfEmpty(blockID string) {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		h.a.initTerminalBlockDefaults(blk, nil)
	}
}
func (h *terminalHost) ResolveRestartCwd(blockID string) string {
	blk, _, _ := h.a.findTerminalBlock(blockID)
	if blk == nil {
		return ""
	}
	cwd, _ := h.a.activeTerminalContext(blk)
	return cwd
}
func (h *terminalHost) IsBlockFocusedAndActive(blockID string) bool {
	return h.a.isTerminalBlockFocusedAndActive(blockID)
}
func (h *terminalHost) FocusTerminalBySessionID(terminalID string) {
	h.a.focusTerminalBySessionID(terminalID)
}
func (h *terminalHost) CloseBlock(blockID string) bool {
	if h.a.layout == nil {
		return false
	}
	return h.a.layout.CloseBlock(blockID)
}
func (h *terminalHost) CanCloseAnyBlock() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	others := 0
	for _, side := range []string{kit.WindowKindBots, kit.WindowKindTasks, kit.WindowKindSchedules, kit.WindowKindWorkflows} {
		others += len(kit.LeafBlockIDsInWindow(wl.SideWindow(side)))
	}
	return len(wl.Blocks)-others > 1 || len(wl.SessionWindows()) > 1
}
func (h *terminalHost) RemoveStashedPane(blockID string) {
	_, stashKey, stash := h.a.findTerminalBlock(blockID)
	if stash != nil {
		h.a.wsCtrl().RemoveStashedPane(stashKey, stash, blockID)
	}
}
func (h *terminalHost) ReconcileServerSessionTerminals(list []kongproto.SessionInfo) {
	h.a.reconcileServerSessionTerminals(list)
}
func (h *terminalHost) OpenFilePreviewFromBlock(blockID, baseDir string, target kit.FilePreviewTarget) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, target)
}
func (h *terminalHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	return h.a.openInternalBrowserURL(anchorBlockID, serverID, rawURL)
}
func (h *terminalHost) IsRemoteBlock(blockID string) bool {
	if blk, _, _ := h.a.findTerminalBlock(blockID); blk != nil {
		return kit.ServerIDForBlock(blk) != localServerID
	}
	return false
}

func (a *app) terminalBlockCwd(blk *UIBlock) string {
	if blk == nil {
		return ""
	}
	a.paneMaps.terminalCwdMu.Lock()
	cwd := blk.TerminalCwd
	a.paneMaps.terminalCwdMu.Unlock()
	return cwd
}

func (a *app) setTerminalBlockCwd(blk *UIBlock, cwd string) {
	if blk == nil {
		return
	}
	a.paneMaps.terminalCwdMu.Lock()
	blk.TerminalCwd = cwd
	a.paneMaps.terminalCwdMu.Unlock()
}

func (a *app) findTerminalBlock(blockID string) (blk *UIBlock, stashKey string, stash *sessionPaneLayout) {
	if blockID == "" {
		return nil, "", nil
	}
	if a.layout != nil {
		if blk = a.layout.Blocks[blockID]; blk != nil {
			return blk, "", nil
		}
	}
	for k, st := range a.wsCtrl().SessionLayouts {
		if st == nil {
			continue
		}
		if blk = st.Blocks[blockID]; blk != nil {
			return blk, k, st
		}
	}
	for _, hidden := range a.wsCtrl().HiddenRightPanels {
		if hidden == nil {
			continue
		}
		if blk = hidden.SubBlocks[blockID]; blk != nil {
			return blk, "", nil
		}
	}
	for _, wb := range a.wsCtrl().Workbenches {
		if wb == nil || wb.Layout == nil {
			continue
		}
		if blk = wb.Layout.Blocks[blockID]; blk != nil {
			return blk, "", nil
		}
	}
	for _, parked := range a.wsCtrl().ParkedPrimaryChats {
		if parked != nil && parked.Blocks[blockID] != nil {
			return parked.Blocks[blockID], "", nil
		}
	}
	return nil, "", nil
}

func (a *app) matchingTerminalBlockIDs(terminalID string) []string {
	if terminalID == "" {
		return nil
	}
	var ids []string
	appendUnique := func(blocks map[string]*UIBlock) {
		for id, blk := range blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
				seen := false
				for _, cur := range ids {
					if cur == id {
						seen = true
						break
					}
				}
				if !seen {
					ids = append(ids, id)
				}
			}
		}
	}
	if a.layout != nil {
		appendUnique(a.layout.Blocks)
	}
	for _, st := range a.wsCtrl().SessionLayouts {
		if st != nil {
			appendUnique(st.Blocks)
		}
	}
	for _, hidden := range a.wsCtrl().HiddenRightPanels {
		if hidden != nil {
			appendUnique(hidden.SubBlocks)
		}
	}
	for _, wb := range a.wsCtrl().Workbenches {
		if wb != nil && wb.Layout != nil {
			appendUnique(wb.Layout.Blocks)
		}
	}
	for _, parked := range a.wsCtrl().ParkedPrimaryChats {
		if parked != nil {
			appendUnique(parked.Blocks)
		}
	}
	return ids
}

func (a *app) hasOtherTerminalBlock(terminalID, exceptBlockID string) bool {
	if terminalID == "" {
		return false
	}
	for _, id := range a.matchingTerminalBlockIDs(terminalID) {
		if id != exceptBlockID {
			return true
		}
	}
	return false
}

func isExistingDir(dir string) bool {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return false
	}
	info, err := os.Stat(clean)
	return err == nil && info.IsDir()
}

func (a *app) isValidDirForServer(serverID, dir string) bool {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return false
	}
	if !a.gwMgr().CanOpenInLocalHostShell(serverID) {
		return true
	}
	return isExistingDir(clean)
}

func (a *app) activeTerminalContext(anchorBlk *UIBlock) (cwd, projectID string) {
	// A Right Panel showing a file or folder stands for that tab.
	if tab := a.wsCtrl().ActiveRightPanelSubBlock(anchorBlk); tab != nil && (tab.Kind == blockKindFilePreview || tab.Kind == blockKindExplorer) {
		anchorBlk = tab
	}
	targetSID := localServerID
	if anchorBlk != nil {
		targetSID = kit.ServerIDForBlock(anchorBlk)
	} else if a.chatCtrl().State.SidebarSearch.SelectedProjectID != "" {
		targetSID, _ = splitServerEntityID(a.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}
	validDir := func(sid, dir string) bool {
		return a.isValidDirForServer(sid, dir)
	}

	if anchorBlk != nil {
		switch anchorBlk.Kind {
		case blockKindTerminal:
			if dir := strings.TrimSpace(a.term.LiveCwd(anchorBlk.ID, a.terminalBlockCwd(anchorBlk))); validDir(targetSID, dir) {
				return dir, anchorBlk.ProjectID
			}
			if anchorBlk.ProjectID != "" {
				if proj, ok := a.chatCtrl().AgentFindProject(anchorBlk.ProjectID); ok && validDir(targetSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		case blockKindAgentChat:
			if proj, ok := a.chatCtrl().AgentPaneProject(anchorBlk); ok {
				pSID, _ := splitServerEntityID(proj.ID)
				if validDir(pSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		case blockKindFilePreview, blockKindExplorer:
			pid := anchorBlk.ProjectID
			if pid == "" && a.layout != nil {
				if win := a.layout.WindowContainingBlock(anchorBlk.ID); win != nil {
					if chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win); chatBlk != nil {
						if proj, ok := a.chatCtrl().AgentPaneProject(chatBlk); ok {
							pid = proj.ID
						}
					}
				}
			}
			if anchorBlk.Kind == blockKindExplorer {
				if root := strings.TrimSpace(anchorBlk.ExplorerRoot); validDir(targetSID, root) {
					return root, pid
				}
			}
			if p := strings.TrimSpace(anchorBlk.FilePath); p != "" && anchorBlk.TurnDiffSessionID == "" {
				if dir := filepath.Dir(p); validDir(targetSID, dir) {
					return dir, pid
				}
			}
			if pid != "" {
				pSID, _ := splitServerEntityID(pid)
				if proj, ok := a.chatCtrl().AgentFindProject(pid); ok && validDir(pSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		case blockKindRightPanel:
			if anchorBlk.WorkbenchMode == kit.WorkbenchModeHost {
				if !a.gwMgr().CanOpenInLocalHostShell(targetSID) {
					return "", anchorBlk.ProjectID
				}
				home, _ := os.UserHomeDir()
				return home, anchorBlk.ProjectID
			}
			if root := strings.TrimSpace(anchorBlk.ExplorerRoot); root != "" && root != "~" && validDir(targetSID, root) {
				return root, anchorBlk.ProjectID
			}
		}
		if anchorBlk.WorkbenchKey != "" {
			if anchorBlk.WorkbenchMode == kit.WorkbenchModeHost {
				if !a.gwMgr().CanOpenInLocalHostShell(targetSID) {
					return "", anchorBlk.ProjectID
				}
				home, _ := os.UserHomeDir()
				return home, anchorBlk.ProjectID
			}
			if root := strings.TrimSpace(anchorBlk.ExplorerRoot); root != "" && root != "~" && validDir(targetSID, root) {
				return root, anchorBlk.ProjectID
			}
			return "", anchorBlk.ProjectID
		}
		if !a.gwMgr().CanOpenInLocalHostShell(targetSID) {
			return "", anchorBlk.ProjectID
		}
	}
	if a.chatCtrl().State.SidebarSearch.SelectedProjectID != "" {
		pSID, _ := splitServerEntityID(a.chatCtrl().State.SidebarSearch.SelectedProjectID)
		if proj, ok := a.chatCtrl().AgentFindProject(a.chatCtrl().State.SidebarSearch.SelectedProjectID); ok && validDir(pSID, proj.RootPath) {
			return proj.RootPath, proj.ID
		}
	}
	if !a.gwMgr().CanOpenInLocalHostShell(targetSID) {
		return "", ""
	}
	for _, proj := range a.chatCtrl().AgentUserProjects() {
		pSID, _ := splitServerEntityID(proj.ID)
		if pSID == localServerID && isExistingDir(proj.RootPath) {
			return proj.RootPath, proj.ID
		}
	}
	home, _ := os.UserHomeDir()
	return home, ""
}

func (a *app) bindTerminalBlockOwnerFromAnchor(blk *UIBlock, anchorBlk *UIBlock) {
	a.wsCtrl().BindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk)
}

func (a *app) initTerminalBlockContextDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	if anchorBlk == nil && blk.WorkbenchKey != "" {
		anchorBlk = blk
	}
	cwd, pid := a.activeTerminalContext(anchorBlk)
	if strings.TrimSpace(a.terminalBlockCwd(blk)) == "" {
		a.setTerminalBlockCwd(blk, cwd)
	}
	if blk.ProjectID == "" {
		blk.ProjectID = pid
	}
	if anchorBlk != nil && anchorBlk.WorkbenchKey != "" {
		blk.ServerID = kit.ServerIDForBlock(anchorBlk)
	} else if blk.ProjectID != "" {
		blk.ServerID, _ = splitServerEntityID(blk.ProjectID)
	} else if anchorBlk != nil {
		blk.ServerID = kit.ServerIDForBlock(anchorBlk)
	}
}

func (a *app) initStandaloneTerminalBlockDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	a.wsCtrl().ClearAuxiliaryBlockOwner(blk)
	a.initTerminalBlockContextDefaults(blk, anchorBlk)
}

func (a *app) initTerminalBlockDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	a.bindTerminalBlockOwnerFromAnchor(blk, anchorBlk)
	if anchorBlk == nil && blk.AgentSessionID != "" {
		if win := a.wsCtrl().EnsureLayout().WindowContainingBlock(blk.ID); win != nil {
			for _, id := range kit.LeafBlockIDsInWindow(win) {
				if chatBlk := a.wsCtrl().EnsureLayout().Blocks[id]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat && chatBlk.SessionID == blk.AgentSessionID {
					anchorBlk = chatBlk
					break
				}
			}
		}
	}
	a.initTerminalBlockContextDefaults(blk, anchorBlk)
}

// initTerminalBlockOn starts a chat's terminal in the home folder of serverID,
// a computer that does not have the project.
func (a *app) initTerminalBlockOn(blk *UIBlock, serverID string) {
	blk.ServerID, blk.ProjectID = kit.NormalizeServerID(serverID), ""
	cwd := ""
	if a.gwMgr().CanOpenInLocalHostShell(blk.ServerID) {
		cwd, _ = os.UserHomeDir()
	}
	a.setTerminalBlockCwd(blk, cwd)
}

func (a *app) openNewTerminalInWorkspace(mode, direction string) string {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ShowSessions()
	var anchor *UIBlock
	if win != nil {
		anchor = wl.Blocks[win.FocusedBlockID]
	}
	var newID string
	standaloneTab := mode == "tab"
	switch mode {
	case "tab":
		w := wl.AddWindow(blockKindTerminal)
		if w != nil {
			newID = w.FocusedBlockID
		}
	case "float":
		newID = wl.AddFloatingLayer(blockKindTerminal)
	default:
		if anchor == nil {
			w := wl.AddWindow(blockKindTerminal)
			if w != nil {
				newID = w.FocusedBlockID
			}
			standaloneTab = true
		} else {
			if direction == "" {
				direction = "horizontal"
			}
			newID = wl.SplitBlock(anchor.ID, direction, blockKindTerminal)
			if win != nil {
				for _, l := range win.Layers {
					kit.BalanceSplitTree(l.Layout)
				}
			}
		}
	}
	if newID != "" {
		if blk := wl.Blocks[newID]; blk != nil {
			if standaloneTab {
				a.initStandaloneTerminalBlockDefaults(blk, anchor)
			} else {
				a.initTerminalBlockDefaults(blk, anchor)
			}
			a.term.MarkPendingFocus(blk.ID, false)
		}
		a.chatCtrl().RecordWorkspaceNav()
		a.invalidateAllWindows()
	}
	return newID
}

func (a *app) activeTerminalBlock() (*UIBlock, *terminalui.BlockView) {
	if a.layout == nil {
		return nil, nil
	}
	win := a.layout.ActiveWindow()
	if win == nil {
		return nil, nil
	}
	blk := a.layout.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return nil, nil
	}
	return blk, a.term.View(blk.ID)
}

func (a *app) isTerminalBlockFocusedAndActive(blockID string) bool {
	if a.layout == nil {
		return false
	}
	win := a.layout.ActiveWindow()
	if win == nil || win.FocusedBlockID != blockID || a.layout.Blocks[blockID] == nil {
		return false
	}
	if a.win == nil {
		return true
	}
	return mygo.FocusedWindow() == a.win && !a.winLifecycle.windowMinimized
}

func (a *app) focusTerminalBySessionID(terminalID string) {
	if terminalID == "" || a.layout == nil {
		return
	}
	focusInWindows := func() bool {
		for _, w := range a.layout.Windows {
			for _, l := range w.Layers {
				var ids []string
				kit.CollectLeafBlockIDs(l.Layout, &ids)
				for _, id := range ids {
					if blk := a.layout.Blocks[id]; blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
						a.layout.ActiveWindowID = w.ID
						l.Minimized = false
						w.FocusedBlockID = id
						a.term.MarkPendingFocus(id, true)
						a.invalidateAllWindows()
						return true
					}
				}
			}
		}
		return false
	}
	if focusInWindows() {
		return
	}
	var agentSessionID string
	var draftChatID, draftProjID string
	for key, st := range a.wsCtrl().SessionLayouts {
		if st == nil {
			continue
		}
		for _, blk := range st.Blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
				if blk.AgentSessionID != "" {
					agentSessionID = blk.AgentSessionID
				} else if rest, ok := strings.CutPrefix(key, "draft:"); ok {
					if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
						draftChatID = parts[0]
						draftProjID = parts[1]
					}
				}
				break
			}
		}
		if agentSessionID != "" || draftChatID != "" {
			break
		}
	}
	if agentSessionID == "" {
		agentSessionID = a.term.SessionAgentID(terminalID)
	}
	if agentSessionID != "" {
		a.chatCtrl().BindActivePaneToSession(agentSessionID)
		_ = focusInWindows()
		return
	}
	if draftChatID != "" {
		if chatBlk := a.layout.Blocks[draftChatID]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
			if win := a.layout.WindowContainingBlock(draftChatID); win != nil {
				a.layout.ActiveWindowID = win.ID
			}
			a.chatCtrl().SwitchChatBlockToDraft(chatBlk, draftProjID)
			_ = focusInWindows()
		}
	}
}

func (a *app) closeTerminalsForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	if a.layout != nil {
		for _, w := range a.layout.Windows {
			var toClose []string
			for _, id := range kit.LeafBlockIDsInWindow(w) {
				if b := a.layout.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == sessionID {
					toClose = append(toClose, id)
				}
			}
			for _, bid := range toClose {
				a.wsCtrl().CloseBlockInWindow(w, bid)
			}
		}
	}
	stashKey := kit.SessionPaneOwnerKey(sessionID, "", "")
	if st := a.wsCtrl().SessionLayouts[stashKey]; st != nil {
		delete(a.wsCtrl().SessionLayouts, stashKey)
		for bid := range st.Blocks {
			a.deletePaneBlock(bid)
		}
	}
	a.wsCtrl().DestroyHiddenRightPanel(stashKey)
	a.term.CloseUnboundForSession(sessionID)
}

func (a *app) reconcileServerSessionTerminals(list []kongproto.SessionInfo) {
	if len(list) == 0 || a.layout == nil {
		return
	}
	wl := a.layout
	for _, info := range list {
		if info.ID == "" || info.AgentSessionID == "" {
			continue
		}
		if len(a.matchingTerminalBlockIDs(info.ID)) > 0 {
			continue
		}
		if _, ok := a.chatCtrl().AgentFindSession(info.AgentSessionID); !ok {
			continue
		}
		var liveWin *WorkspaceWindow
		var liveChat *UIBlock
		for _, w := range wl.Windows {
			for _, id := range kit.LeafBlockIDsInWindow(w) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == info.AgentSessionID {
					liveWin = w
					liveChat = b
					break
				}
			}
			if liveChat != nil {
				break
			}
		}
		if liveWin != nil && liveChat != nil {
			prevWinID := wl.ActiveWindowID
			prevFocus := liveWin.FocusedBlockID
			wl.ActiveWindowID = liveWin.ID
			anchorID := liveChat.ID
			direction := "horizontal"
			for _, id := range kit.LeafBlockIDsInWindow(liveWin) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == info.AgentSessionID {
					anchorID = id
					direction = "vertical"
				}
			}
			newID := wl.SplitBlock(anchorID, direction, blockKindTerminal)
			if newID != "" {
				if blk := wl.Blocks[newID]; blk != nil {
					sid, _ := splitServerEntityID(info.ID)
					blk.ServerID = sid
					blk.TerminalID = info.ID
					blk.ProjectID = info.ProjectID
					a.setTerminalBlockCwd(blk, info.Cwd)
					a.wsCtrl().SetAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
				}
			}
			liveWin.FocusedBlockID = prevFocus
			wl.ActiveWindowID = prevWinID
			continue
		}

		stashKey := kit.SessionPaneOwnerKey(info.AgentSessionID, "", "")
		if a.wsCtrl().SessionLayouts == nil {
			a.wsCtrl().SessionLayouts = make(map[string]*sessionPaneLayout)
		}
		st := a.wsCtrl().SessionLayouts[stashKey]
		if st == nil {
			st = &sessionPaneLayout{Blocks: make(map[string]*UIBlock)}
			a.wsCtrl().SessionLayouts[stashKey] = st
		} else if st.Blocks == nil {
			st.Blocks = make(map[string]*UIBlock)
		}
		blk := wl.CreateBlock(blockKindTerminal)
		delete(wl.Blocks, blk.ID)
		sid, _ := splitServerEntityID(info.ID)
		blk.ServerID = sid
		blk.TerminalID = info.ID
		blk.ProjectID = info.ProjectID
		a.setTerminalBlockCwd(blk, info.Cwd)
		a.wsCtrl().SetAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
		st.Blocks[blk.ID] = blk
		if st.TiledTree == nil {
			st.TiledTree = &SplitNode{
				ID:        wl.AllocID("split"),
				Direction: "horizontal",
				Percent:   50,
				First:     &SplitNode{ID: wl.AllocID("leaf"), BlockID: chatSlotPlaceholder},
				Second:    &SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID},
			}
		} else {
			var ids []string
			kit.CollectLeafBlockIDs(st.TiledTree, &ids)
			target := chatSlotPlaceholder
			if len(ids) > 0 {
				target = ids[len(ids)-1]
			}
			next, ok := kit.SplitTreeLeaf(st.TiledTree, target, blk.ID, "vertical", wl.AllocID("split"), wl.AllocID("leaf"), wl.AllocID("leaf"))
			if ok {
				st.TiledTree = next
			}
		}
	}
}

func (a *app) activeAppTheme(dark bool) (prefs.AppTheme, bool) {
	if a.themeEditorOpen() && a.settings.ThemeEditor.Preview && (a.settings.ThemeEditor.Draft.Appearance == "dark") == dark {
		return a.settings.ThemeEditor.Draft, true
	}
	return a.findTheme(settingsui.SelectedThemeID(a.prefs.Themes, dark))
}

func (h *companionHost) ResolveChatLaneInsets(c *ui.Context, blockID string, paneW, sidePad, colMaxW float32) (float32, float32) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	lane := h.a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), h.a.paneTD(blockID, false).tdState(), paneW, sidePad, colMaxW)
	return lane.InsetStart, lane.InsetEnd
}
func (h *companionHost) ChatColumnMaxWidth(paneW float32) float32 {
	return h.a.agentChatColumnMaxWidth(paneW)
}
func (h *companionHost) InterruptTurn(sessionID string) { h.a.chatCtrl().AgentInterruptTurn(sessionID) }
func (h *companionHost) StopClaudeTaskForSession(blockID, taskID string) {
	h.a.chatCtrl().StopClaudeTaskForSession(blockID, taskID)
}
func (h *companionHost) BlockWorkspaceServerID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
}
func (h *companionHost) SupportsStopTask(serverID, engine string) bool {
	return h.a.settingsCtrl().ProviderCapabilitiesForServer(serverID, engine).SupportsStopTask
}
func (h *companionHost) ExpandedScriptOpen(sessionID, key string) bool {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		return sv.Disclosures.ExpandedUserMsgs[key]
	}
	return false
}
func (h *companionHost) ToggleExpandedScript(sessionID, key string) {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		if sv.Disclosures.ExpandedUserMsgs == nil {
			sv.Disclosures.ExpandedUserMsgs = make(map[string]bool)
		}
		sv.Disclosures.ExpandedUserMsgs[key] = !sv.Disclosures.ExpandedUserMsgs[key]
	}
}
func (h *companionHost) TDWorkflowExpanded(blockID, subID string, defaultOpen bool) bool {
	if td := h.a.paneTD(blockID, false); td != nil && td.tdLayout.WorkflowExpanded != nil {
		if v, ok := td.tdLayout.WorkflowExpanded[subID]; ok {
			return v
		}
	}
	return defaultOpen
}
func (h *companionHost) ToggleTDWorkflowExpanded(blockID, subID string, next bool) {
	if td := h.a.paneTD(blockID, true); td != nil {
		if td.tdLayout.WorkflowExpanded == nil {
			td.tdLayout.WorkflowExpanded = make(map[string]bool)
		}
		td.tdLayout.WorkflowExpanded[subID] = next
	}
}
func (h *companionHost) TDWorkflowPhaseOpen(blockID, phaseKey string) bool {
	if td := h.a.paneTD(blockID, false); td != nil && td.tdLayout.WorkflowPhaseOpen != nil {
		if v, ok := td.tdLayout.WorkflowPhaseOpen[phaseKey]; ok {
			return v
		}
	}
	return true
}
func (h *companionHost) ToggleTDWorkflowPhaseOpen(blockID, phaseKey string, next bool) {
	if td := h.a.paneTD(blockID, true); td != nil {
		if td.tdLayout.WorkflowPhaseOpen == nil {
			td.tdLayout.WorkflowPhaseOpen = make(map[string]bool)
		}
		td.tdLayout.WorkflowPhaseOpen[phaseKey] = next
	}
}
func (h *companionHost) DismissTDTransient(blockID string) {
	if td := h.a.paneTD(blockID, false); td != nil {
		td.tdState().DismissTransient()
	}
}

func (h *companionHost) ToggleSubagentGroupExpanded(sessionID string, sessionView any, groupKey string, forceOpen bool) (bool, func()) {
	sv, _ := sessionView.(*chat.SessionView)
	if sv == nil && sessionID != "" {
		sv = h.a.chatCtrl().State.Sessions[sessionID]
	}
	gs := sv.TimelineGroupState(groupKey)
	expanded := chat.AgentResolveGroupExpanded(gs, forceOpen)
	flip := func() {
		if !expanded {
			gs.Override = 1
		} else {
			gs.Override = -1
		}
	}
	return expanded, flip
}
func (h *companionHost) RenderTimelineLoader(c *ui.Context, sessionID string, fontSize float32, dark bool, p kit.Palette, disableMotion bool) {
	chat.RenderAgentTimelineLoader(c, sessionID, fontSize, dark, p, disableMotion)
}
func (h *companionHost) RenderStopTaskButton(c *ui.Context, opts companionui.StopTaskButtonOpts) {
	h.a.chatCtrl().RenderAgentStopTaskButton(c, chat.AgentStopTaskButtonOpts{
		P: opts.Palette, Tones: opts.Tones, Tx: opts.Tx,
		KeyPrefix: opts.KeyPrefix, ConfirmKey: opts.ConfirmKey, Hint: opts.Hint,
		PadX: opts.PadX, DisableMotion: opts.DisableMotion, OnConfirm: opts.OnConfirm,
	})
}
func (h *companionHost) IsStopTaskConfirming(c *ui.Context, confirmKey string) bool {
	return h.a.chatCtrl().IsAgentStopTaskConfirming(c, confirmKey)
}
func (h *companionHost) RenderAgentMarkdown(c *ui.Context, opts companionui.AgentMarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if opts.Preview {
		style = chat.AgentMarkdownPreviewStyle
	}
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Source: opts.Source, Style: style,
		Tone: opts.Tone, ToneOverride: opts.ToneOverride, MaxLines: opts.MaxLines,
		Title: opts.Title, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
	})
}
func (h *companionHost) RenderTraceChevron(c *ui.Context, rotDeg float32, col ui.Color) {
	kit.RenderAgentTraceChevron(c, rotDeg, col)
}
func (h *companionHost) RenderTraceExternalArrow(c *ui.Context, col ui.Color) {
	kit.RenderAgentTraceExternalArrow(c, col)
}
func (h *companionHost) TraceLabelColor(dark bool, p kit.Palette, active bool) ui.Color {
	return kit.AgentTraceLabelColor(dark, p, active)
}
func (h *companionHost) TraceMetaColor(dark bool, p kit.Palette, active bool) ui.Color {
	return kit.AgentTraceMetaColor(dark, p, active)
}
func (h *companionHost) TraceStatusGutter(c *ui.Context) ui.Element {
	return chat.AgentTraceStatusGutter(c)
}
func (h *companionHost) FormatWorkDuration(ms int64) string { return chat.FormatAgentWorkDuration(ms) }
func (h *companionHost) FormatSentTime(ms int64, now time.Time) string {
	return chat.FormatAgentSentTime(ms, now)
}
func (h *companionHost) ScaledDocFont(base float32) float32 { return h.a.scaledDocFont(base) }
func (h *companionHost) MonoFontFamily() string             { return h.a.monoFontFamily() }
func (h *companionHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, base)
}
func (h *companionHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *companionHost) ChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *companionHost) AgentProgress(el ui.Element, key string, active bool, c *ui.Context) float32 {
	return h.a.agentProgress(el, key, active, c)
}
func (h *companionHost) SetDisclosureAnimating(blockID string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
}
func (h *companionHost) MotionDisabled(c *ui.Context) bool  { return h.a.agentMotionDisabled(c) }
func (h *companionHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *companionHost) TouchHapticMedium(c *ui.Context)    { h.a.wsCtrl().TouchHapticMedium(c) }
func (h *companionHost) TouchHapticSuccess(c *ui.Context)   { h.a.wsCtrl().TouchHapticSuccess(c) }
func (h *companionHost) TouchHapticWarning(c *ui.Context)   { h.a.wsCtrl().TouchHapticWarning(c) }
func (h *companionHost) Msg() locales.Messages              { return h.a.msg() }
func (h *companionHost) Tx(c *ui.Context) locales.Messages  { return h.a.tx(c) }
func (h *companionHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *companionHost) QueueErrorToast(err error) { h.a.shell().QueueErrorToast(err) }
func (h *companionHost) ActionBlockedToast(title, reason string) {
	h.a.shell().ActionBlockedToast(title, reason)
}
func (h *companionHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) bool {
	sheet, _ := h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
	return sheet
}
func (h *companionHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts companionui.AdaptivePanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet: opts.Sheet, BorderColor: opts.BorderColor, DesktopRadius: opts.DesktopRadius,
		TopPad: opts.TopPad, HorizPad: opts.HorizPad, BottomPad: opts.BottomPad,
	})
}
func (h *companionHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts companionui.SheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key: opts.Key, Sheet: opts.Sheet, Open: opts.Open, OnDismiss: opts.OnDismiss,
		BaseAlpha: opts.BaseAlpha, BorderColor: opts.BorderColor,
		DragHeaderHeight: opts.DragHeaderHeight, TrackUnderlay: opts.TrackUnderlay,
	})
}
func (h *companionHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
