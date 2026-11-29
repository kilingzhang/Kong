package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

func (a *app) agentOpenProjectPickerWithDone(targetBlockID string, onPicked func()) {
	if !kit.PlatformDesktop {
		sid := a.connectedProjectPickerServer(targetBlockID)
		if sid == "" {
			a.compactNavA.compactSidebarOpen = false
			a.showDevicesSettings()
			return
		}
		a.compactNavA.compactSidebarOpen = false
		a.subsystems.devices.OpenRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
			a.addRemoteProjectForBlock(chosenSID, chosenPath, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
		return
	}
	tx := a.msg()
	defaultPath := ""
	if p, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); ok {
		defaultPath = p.RootPath
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.win,
			Title:             tx.AgentAddProjectDialogTitle(),
			DefaultPath:       defaultPath,
			ButtonLabel:       tx.AgentAddProjectDialogConfirm(),
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		mygo.RunOnMain(func() {
			a.agentAddProject(filepath.Base(chosen), chosen, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
	}()
}

func (a *app) connectedProjectPickerServer(targetBlockID string) string {
	sid := a.blockWorkspaceServerIDByID(targetBlockID)
	if sid == localServerID {
		sid, _ = splitServerEntityID(a.agent.sidebarSearch.selectedProjectID)
	}
	if sid != localServerID && a.hasControlBackendFor(sid) {
		return sid
	}
	for _, host := range a.remoteHostsSnapshot() {
		if !host.Disabled && a.hasControlBackendFor(host.ID) {
			return host.ID
		}
	}
	return ""
}

// codexAddDroppedProjectPaths normalizes dropped Finder folders (or parent
// folders of dropped files) and adds each unique directory, binding the first
// valid workspace into targetBlockID.
func (a *app) agentAddDroppedProjectPaths(targetBlockID string, paths []string) bool {
	if !kit.PlatformDesktop {
		return false
	}
	seen := make(map[string]struct{}, len(paths))
	added := false
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		clean := filepath.Clean(trimmed)
		if clean == "" || clean == "." {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			clean = filepath.Dir(clean)
			dInfo, err := os.Stat(clean)
			if err != nil || !dInfo.IsDir() {
				continue
			}
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		bindID := targetBlockID
		targetBlockID = ""
		a.agentAddProject(filepath.Base(clean), clean, bindID)
		added = true
	}
	return added
}

func (a *app) agentAddProject(name, rootPath, bindSessionIntoBlockID string) {
	gen := a.serverGenFor(localServerID)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Project agentproto.Project        `json:"project"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, localServerID, "agent.project.add", map[string]any{
			"name":      name,
			"root_path": rootPath,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(localServerID) != gen {
				return
			}
			if err != nil {
				a.agent.providerStat.daemonErr = err.Error()
				a.shell().QueueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			a.agent.providerStat.daemonErr = ""
			a.recordLocalMutationAgentIndex(out.Index)
			if out.Project.ID != "" {
				if _, ok := a.agentFindProject(out.Project.ID); !ok {
					a.gw.mu.Lock()
					if a.gw.localAgentIndex.Revision == 0 && len(a.gw.localAgentIndex.Projects) == 0 && len(a.agent.index.Projects) > 0 {
						a.gw.localAgentIndex.Revision = a.agent.index.Revision
						for _, p := range a.agent.index.Projects {
							if sid, _ := splitServerEntityID(p.ID); sid == localServerID {
								a.gw.localAgentIndex.Projects = append(a.gw.localAgentIndex.Projects, p)
							}
						}
						for _, s := range a.agent.index.Sessions {
							if sid, _ := splitServerEntityID(s.ID); sid == localServerID {
								a.gw.localAgentIndex.Sessions = append(a.gw.localAgentIndex.Sessions, s)
							}
						}
					}
					a.gw.localAgentIndex.Projects = upsertAgentProject(a.gw.localAgentIndex.Projects, out.Project)
					a.gw.mu.Unlock()
					a.rebuildMergedAgentIndex()
				}
			}
			a.agent.sidebarSearch.selectedProjectID = out.Project.ID
			a.agent.sidebarSearch.selectedProjectAuto = false
			a.setRememberedNewSessionProjectID(out.Project.ID)
			if bindSessionIntoBlockID != "" {
				a.agentSelectProjectForPane(bindSessionIntoBlockID, out.Project.ID)
			} else {
				a.invalidateAllWindows()
			}
		})
	})
}

func (a *app) agentRemoveProject(projectID string) {
	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.remove", map[string]any{"project_id": projectID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.shell().QueueErrorToast(err)
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentSetProjectPinned(projectID string, pinned bool) {
	if projectID == "" {
		return
	}
	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.pin", map[string]any{
			"project_id": projectID,
			"pinned":     pinned,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentToggleProjectPin(projectID string) {
	if proj, ok := a.agentFindProject(projectID); ok {
		a.agentSetProjectPinned(projectID, proj.PinnedAt == nil)
	}
}

func (a *app) agentSetProjectScripts(projectID string, scripts []agentproto.ProjectScript, done func(error)) {
	if projectID == "" {
		if done != nil {
			done(errors.New("project_id is required"))
		}
		return
	}
	sid, _ := splitServerEntityID(projectID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.project.scripts.set", map[string]any{
			"project_id": projectID,
			"scripts":    scripts,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.recordMutationAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			if done != nil {
				done(err)
			}
		})
	})
}

func (a *app) agentSetSessionPinned(sessionID string, pinned bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin", map[string]any{
			"session_id": sessionID,
			"pinned":     pinned,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentToggleSessionPin(sessionID string) {
	if sess, ok := a.agentFindSession(sessionID); ok {
		a.agentSetSessionPinned(sessionID, sess.PinnedAt == nil)
	}
}

func (a *app) agentSetSessionSettled(sessionID string, settled bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	applyLocal := func() (found bool, prevSettled, prevPinned *int64, prevPinOrder string, prevUnread bool, prevAckedKey string) {
		nowMs := time.Now().UnixMilli()
		a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
			if !found {
				found = true
				prevSettled = s.SettledAt
				prevPinned = s.PinnedAt
				prevPinOrder = s.PinOrderKey
				prevUnread = s.HasUnread
				prevAckedKey = s.AckedUnreadKey
			}
			if settled {
				t := nowMs
				s.SettledAt = &t
				s.PinnedAt = nil
				s.PinOrderKey = ""
				s.ClearUnread()
			} else {
				s.SettledAt = nil
			}
			return true
		})
		return found, prevSettled, prevPinned, prevPinOrder, prevUnread, prevAckedKey
	}
	found, prevSettled, prevPinned, prevPinOrder, prevUnread, prevAckedKey := applyLocal()
	if settled && a.agent.sidebarShelves.keepActiveUnreadSessionID == sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	if found {
		a.mobileRuntime().SyncLiveActivity()
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.settle", map[string]any{
			"session_id": sessionID,
			"settled":    settled,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				if found {
					a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
						s.SettledAt = prevSettled
						s.PinnedAt = prevPinned
						s.PinOrderKey = prevPinOrder
						s.HasUnread = prevUnread
						s.AckedUnreadKey = prevAckedKey
						return true
					})
					a.mobileRuntime().SyncLiveActivity()
					a.invalidateAllWindows()
				}
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			if settled {
				a.agentUnbindSessionPanes(sessionID)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentToggleSessionSettled(sessionID string) {
	if sess, ok := a.agentFindSession(sessionID); ok {
		a.agentSetSessionSettled(sessionID, sess.SettledAt == nil)
	}
}

func (a *app) agentMovePinnedSession(sessionID string, delta int) {
	if sessionID == "" || delta == 0 {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.pin_move", map[string]any{
			"session_id": sessionID,
			"delta":      delta,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) toggleActiveOrSelectedPin() bool {
	if a.agent.sidebarShelves.hoveredSessionID != "" {
		if _, ok := a.agentFindSession(a.agent.sidebarShelves.hoveredSessionID); ok {
			a.agentToggleSessionPin(a.agent.sidebarShelves.hoveredSessionID)
			return true
		}
	}
	if a.agent.sidebarShelves.hoveredProjectID != "" {
		if _, ok := a.agentFindProject(a.agent.sidebarShelves.hoveredProjectID); ok {
			a.agentToggleProjectPin(a.agent.sidebarShelves.hoveredProjectID)
			return true
		}
	}
	win := a.ensureLayout().activeWindow()
	if win == nil {
		return false
	}
	blk := a.ensureLayout().Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		if blk != nil && blk.AgentSessionID != "" {
			a.agentToggleSessionPin(blk.AgentSessionID)
			return true
		}
		blk = a.primaryChatBlockInWindow(win)
	}
	if blk != nil && blk.SessionID != "" {
		a.agentToggleSessionPin(blk.SessionID)
		return true
	}
	if proj, ok := a.agentPaneProject(blk); ok {
		a.agentToggleProjectPin(proj.ID)
		return true
	}
	return false
}

func (a *app) primaryChatBlockInWindow(win *WorkspaceWindow) *UIBlock {
	if win == nil {
		return nil
	}
	wl := a.ensureLayout()
	var fallback *UIBlock
	for _, layer := range win.Layers {
		if layer.Minimized {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if b := wl.Blocks[id]; b != nil && b.Kind == blockKindAgentChat {
				if !a.isCompanionBlock(b) {
					return b
				}
				if fallback == nil {
					fallback = b
				}
			}
		}
	}
	return fallback
}

func (a *app) agentIsProjectInScope(projectID string) bool {
	if len(a.agent.sidebarSearch.projectFilterIDs) == 0 {
		return true
	}
	return a.agent.sidebarSearch.projectFilterIDs[projectID]
}

func (a *app) agentIsMachineInScope(serverID string) bool {
	if len(a.agent.sidebarSearch.machineFilterIDs) == 0 {
		return true
	}
	return a.agent.sidebarSearch.machineFilterIDs[serverID]
}

func (a *app) agentSingleMachineFilterID() string {
	if len(a.agent.sidebarSearch.machineFilterIDs) != 1 {
		return ""
	}
	for sid := range a.agent.sidebarSearch.machineFilterIDs {
		return sid
	}
	return ""
}

func agentSessionServerID(sess agentproto.Session) string {
	sid, _ := splitServerEntityID(sess.ID)
	if sid == localServerID {
		sid, _ = splitServerEntityID(sess.ProjectID)
	}
	return sid
}

func (a *app) agentIsSessionInScope(sess agentproto.Session) bool {
	sid := agentSessionServerID(sess)
	if a.isRemoteHostConfirmedOffline(sid) {
		return false
	}
	return a.agentIsProjectInScope(sess.ProjectID) && a.agentIsMachineInScope(sid)
}

func (a *app) agentPruneOutOfScopeProjects() {
	for projectID := range a.agent.sidebarSearch.projectFilterIDs {
		sid, _ := splitServerEntityID(projectID)
		if !a.agentIsMachineInScope(sid) {
			delete(a.agent.sidebarSearch.projectFilterIDs, projectID)
		}
	}
}

func (a *app) agentClearMachineFilter() {
	if len(a.agent.sidebarSearch.machineFilterIDs) == 0 {
		return
	}
	clear(a.agent.sidebarSearch.machineFilterIDs)
	a.agent.sidebarShelves.sidebarRecentSessionID = ""
	a.agent.sidebarSearch.searchHighlightIdx = 0
	a.agent.sidebarSearch.searchShown = ""
}

func (a *app) agentToggleMachineFilter(serverID string) {
	if serverID == "" {
		a.agentClearMachineFilter()
		return
	}
	if a.agent.sidebarSearch.machineFilterIDs == nil {
		a.agent.sidebarSearch.machineFilterIDs = make(map[string]bool)
	}
	added := false
	if a.agent.sidebarSearch.machineFilterIDs[serverID] {
		delete(a.agent.sidebarSearch.machineFilterIDs, serverID)
	} else {
		a.agent.sidebarSearch.machineFilterIDs[serverID] = true
		added = true
	}
	a.agent.sidebarShelves.sidebarRecentSessionID = ""
	a.agentPruneOutOfScopeProjects()
	a.agent.sidebarSearch.searchHighlightIdx = 0
	a.agent.sidebarSearch.searchShown = ""
	if added {
		if norm := normalizeServerID(serverID); norm != localServerID {
			a.ensureModelCatalogsForServerAsync(norm)
		}
	}
}

func (s *agentFrontendState) resetProjectFilterSearch() {
	s.sidebarSearch.projectFilterQuery = ""
	s.sidebarSearch.projectFilterHighlight = -1
	s.sidebarSearch.projectFilterShown = ""
}

func (a *app) agentClearProjectFilter() {
	if len(a.agent.sidebarSearch.projectFilterIDs) == 0 {
		return
	}
	clear(a.agent.sidebarSearch.projectFilterIDs)
	a.agent.sidebarShelves.sidebarRecentSessionID = ""
}

func (a *app) agentClearSidebarFilters() {
	a.agentClearProjectFilter()
	a.agentClearMachineFilter()
	a.agent.sidebarSearch.searchHighlightIdx = 0
	a.agent.sidebarSearch.searchShown = ""
}

func (a *app) agentToggleProjectFilter(projectID string) {
	if projectID == creationui.VirtualProjectID {
		a.agent.sidebarSearch.projectFilterOpen = false
		a.creation.OpenSession(false)
		return
	}
	a.agent.sidebarShelves.sidebarRecentSessionID = ""
	if a.agent.sidebarSearch.projectFilterIDs == nil {
		a.agent.sidebarSearch.projectFilterIDs = make(map[string]bool)
	}
	if projectID == "" {
		clear(a.agent.sidebarSearch.projectFilterIDs)
		a.agent.sidebarSearch.projectFilterOpen = false
		return
	}
	if a.agent.sidebarSearch.projectFilterIDs[projectID] {
		delete(a.agent.sidebarSearch.projectFilterIDs, projectID)
		return
	}
	a.agent.sidebarSearch.projectFilterIDs[projectID] = true
	delete(a.agent.collapsedProjects, projectID)
	if sid, _ := splitServerEntityID(projectID); sid != localServerID {
		a.ensureModelCatalogsForServerAsync(sid)
	}
}

func (a *app) agentSetSingleProjectFilter(projectID string) {
	if projectID == creationui.VirtualProjectID {
		a.agent.sidebarSearch.projectFilterOpen = false
		a.creation.OpenSession(false)
		return
	}
	a.agent.sidebarShelves.sidebarRecentSessionID = ""
	if a.agent.sidebarSearch.projectFilterIDs == nil {
		a.agent.sidebarSearch.projectFilterIDs = make(map[string]bool)
	}
	clear(a.agent.sidebarSearch.projectFilterIDs)
	if projectID != "" {
		a.agent.sidebarSearch.projectFilterIDs[projectID] = true
		delete(a.agent.collapsedProjects, projectID)
		if sid, _ := splitServerEntityID(projectID); sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	}
	a.agent.sidebarSearch.projectFilterOpen = false
}

func (a *app) agentEnsureProjectRevealed(projectID string) {
	if projectID == "" {
		return
	}
	if !a.agentIsProjectInScope(projectID) {
		a.agentClearProjectFilter()
	}
	if sid, _ := splitServerEntityID(projectID); !a.agentIsMachineInScope(sid) {
		a.agentClearMachineFilter()
	}
	delete(a.agent.collapsedProjects, projectID)
}

func (a *app) agentPinnedSessions(serverID string) []agentproto.Session {
	var list []agentproto.Session
	for _, s := range a.agent.index.Sessions {
		if s.PinnedAt == nil {
			continue
		}
		if sid, _ := splitServerEntityID(s.ID); sid == serverID {
			list = append(list, s)
		}
	}
	slices.SortStableFunc(list, agentproto.ComparePinnedSessions)
	return list
}

func (a *app) agentPinnedSessionMoveBounds(sessionID string) (canUp, canDown bool) {
	sid, _ := splitServerEntityID(sessionID)
	pinned := a.agentPinnedSessions(sid)
	for i, s := range pinned {
		if s.ID == sessionID {
			return i > 0, i < len(pinned)-1
		}
	}
	return false, false
}

func (a *app) agentFilteredProjects(query string) []agentproto.Project {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(proj agentproto.Project) bool {
		if q == "" {
			return true
		}
		if strings.Contains(strings.ToLower(proj.Name), q) ||
			strings.Contains(strings.ToLower(proj.RootPath), q) {
			return true
		}
		return strings.Contains(strings.ToLower(a.projectDisplayName(a.msg(), proj)), q)
	}
	var out []agentproto.Project
	for _, proj := range a.agentUserProjects() {
		if matches(proj) {
			out = append(out, proj)
		}
	}
	virtualCreation := agentproto.Project{
		ID:   creationui.VirtualProjectID,
		Name: agentproto.CreationProjectName,
		Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
	}
	if runtime.GOOS == "darwin" && !a.hasCreationProject() && matches(virtualCreation) {
		out = append(out, virtualCreation)
	}
	return out
}

func (a *app) agentSessionMatchesQuery(sess agentproto.Session, proj agentproto.Project, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	title := strings.ToLower(strings.TrimSpace(sess.Title))
	if strings.Contains(title, q) ||
		strings.Contains(strings.ToLower(sess.ID), q) ||
		strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q) ||
		strings.Contains(strings.ToLower(proj.Name), q) ||
		strings.Contains(strings.ToLower(filepath.Base(proj.RootPath)), q) ||
		strings.Contains(strings.ToLower(a.projectDisplayName(a.msg(), proj)), q) {
		return true
	}
	if sv := a.agent.sessions[sess.ID]; sv != nil {
		for _, item := range sv.items {
			if strings.Contains(strings.ToLower(item.Text), q) ||
				strings.Contains(strings.ToLower(item.Command), q) ||
				strings.Contains(strings.ToLower(item.Query), q) ||
				strings.Contains(strings.ToLower(item.ThoughtSummary), q) {
				return true
			}
		}
	}
	return false
}

func (a *app) agentMatchingSessions(query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var pinnedMatches, restMatches []agentproto.Session
	for _, sess := range a.agent.index.Sessions {
		if sess.IsHiddenChild() {
			continue
		}
		idMatch := strings.Contains(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q)
		if isUntouchedEmptySession(sess) && !idMatch {
			continue
		}
		if !a.agentIsSessionInScope(sess) {
			continue
		}
		proj, ok := a.agentFindProject(sess.ProjectID)
		if !ok {
			continue
		}
		if a.agentSessionMatchesQuery(sess, proj, q) {
			if sess.PinnedAt != nil {
				pinnedMatches = append(pinnedMatches, sess)
			} else {
				restMatches = append(restMatches, sess)
			}
		}
	}
	pinnedMatches = agentproto.SortPinnedSessions(pinnedMatches)
	return append(pinnedMatches, restMatches...)
}

func (a *app) focusSidebarSearch() bool {
	if a.usesPhoneSessionRoot() {
		a.compactNavA.phoneOnSessionList = true
	} else if a.compactNavA.compactWorkspace {
		a.compactNavA.compactSidebarOpen = true
	} else if a.collapsed {
		a.toggleSidebar()
	}
	a.agent.sidebarSearch.searchPendingFocus = true
	a.agent.sidebarSearch.searchHandle.Focus()
	a.invalidateAllWindows()
	return true
}

func isLocalAgentProjectID(projectID string) bool {
	sid, _ := splitServerEntityID(projectID)
	return sid == localServerID
}

func (a *app) firstLocalUserProject(inScope func(string) bool) (agentproto.Project, bool) {
	userProjs := a.agentUserProjects()
	for _, proj := range userProjs {
		if isLocalAgentProjectID(proj.ID) && !proj.IsCreation() && (inScope == nil || inScope(proj.ID)) {
			return proj, true
		}
	}
	for _, proj := range userProjs {
		if isLocalAgentProjectID(proj.ID) && (inScope == nil || inScope(proj.ID)) {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (a *app) agentDefaultProject() (agentproto.Project, bool) {
	if lastID := a.rememberedNewSessionProjectID(); lastID != "" {
		if proj, ok := a.agentFindProject(lastID); ok {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(nil); ok {
		return proj, true
	}
	if userProjs := a.agentUserProjects(); len(userProjs) > 0 {
		return userProjs[0], true
	}
	return agentproto.Project{}, false
}

func (a *app) triggerShortcutNewSession() {
	proj, ok := a.agentPreferredNewSessionProject()
	if ok {
		a.agentCreateSession(proj.ID, "")
		return
	}
	if len(a.agent.sidebarSearch.machineFilterIDs) > 0 {
		if sid := a.agentSingleMachineFilterID(); sid != "" {
			a.openRemoteProjectPicker(sid, "")
			return
		}
		if a.agent.sidebarSearch.machineFilterIDs[localServerID] && kit.PlatformDesktop {
			a.agentOpenProjectPicker("")
			return
		}
		for _, rec := range a.remoteHostsSnapshot() {
			if a.agent.sidebarSearch.machineFilterIDs[rec.ID] {
				a.openRemoteProjectPicker(rec.ID, "")
				return
			}
		}
	}
	if defProj, ok := a.agentDefaultProject(); ok {
		a.agentCreateSession(defProj.ID, "")
		return
	}
	a.agentOpenProjectPicker("")
}

func (a *app) agentPreferredNewSessionProject() (agentproto.Project, bool) {
	inScope := func(projectID string) bool {
		sid, _ := splitServerEntityID(projectID)
		return a.agentIsMachineInScope(sid) && a.agentIsProjectInScope(projectID)
	}

	if len(a.agent.sidebarSearch.projectFilterIDs) == 1 {
		for pid := range a.agent.sidebarSearch.projectFilterIDs {
			if proj, ok := a.agentFindProject(pid); ok && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	var activeTermProj agentproto.Project
	var hasActiveTermProj bool
	var activeChatBlk *UIBlock
	if wl := a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			blk := wl.Blocks[win.FocusedBlockID]
			if blk != nil && blk.Kind == blockKindTerminal && blk.ProjectID != "" {
				if proj, ok := a.agentFindProject(blk.ProjectID); ok && inScope(proj.ID) {
					activeTermProj, hasActiveTermProj = proj, true
				}
			}
			if blk == nil || blk.Kind != blockKindAgentChat {
				blk = a.primaryChatBlockInWindow(win)
			}
			activeChatBlk = blk
		}
	}

	// Keep New Session inside Creation Mode when invoked from an active Creation Mode session.
	if activeChatBlk != nil && activeChatBlk.SessionID != "" {
		if sess, ok := a.agentFindSession(activeChatBlk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok && proj.IsCreation() && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	// Prefer the user's last explicitly chosen New Session project when in scope.
	if lastID := a.rememberedNewSessionProjectID(); lastID != "" && inScope(lastID) {
		if proj, ok := a.agentFindProject(lastID); ok {
			return proj, true
		}
	}

	// Default to a local project when no prior choice has been recorded.
	if hasActiveTermProj && isLocalAgentProjectID(activeTermProj.ID) {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.agentPaneProject(activeChatBlk); ok && inScope(proj.ID) && isLocalAgentProjectID(proj.ID) {
			return proj, true
		}
	}
	if a.agent.sidebarSearch.selectedProjectID != "" && inScope(a.agent.sidebarSearch.selectedProjectID) && isLocalAgentProjectID(a.agent.sidebarSearch.selectedProjectID) {
		if proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); ok {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(inScope); ok {
		return proj, true
	}

	// Fallback when no local project is available in scope (e.g. remote-only or remote machine filter).
	if hasActiveTermProj {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.agentPaneProject(activeChatBlk); ok && inScope(proj.ID) {
			return proj, true
		}
	}
	if a.agent.sidebarSearch.selectedProjectID != "" && inScope(a.agent.sidebarSearch.selectedProjectID) {
		if proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); ok {
			return proj, true
		}
	}
	for _, proj := range a.agentUserProjects() {
		if inScope(proj.ID) {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (a *app) agentScopedFilterProjects() []agentproto.Project {
	if len(a.agent.sidebarSearch.projectFilterIDs) == 0 {
		return nil
	}
	var out []agentproto.Project
	for _, proj := range a.agentUserProjects() {
		if a.agent.sidebarSearch.projectFilterIDs[proj.ID] {
			out = append(out, proj)
		}
	}
	return out
}

func (a *app) hasCreationProject() bool {
	for _, p := range a.agent.index.Projects {
		if p.IsCreation() {
			return true
		}
	}
	return false
}
