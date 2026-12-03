package chat

import (
	"kong/internal/pathfmt"
	"context"
	"errors"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (a *Controller) AgentOpenProjectPickerWithDone(targetBlockID string, onPicked func()) {
	if !kit.PlatformDesktop {
		sid := a.connectedProjectPickerServer(targetBlockID)
		if sid == "" {
			a.Host.SetCompactSidebarOpen(false)
			a.Host.ShowDevicesSettings()
			return
		}
		a.Host.SetCompactSidebarOpen(false)
		a.Host.OpenRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
			a.Host.AddRemoteProjectForBlock(chosenSID, chosenPath, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
		return
	}
	tx := a.Host.Msg()
	defaultPath := ""
	if p, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); ok {
		defaultPath = p.RootPath
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.Host.MainWindow(),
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
			a.AgentAddProject(filepath.Base(chosen), chosen, targetBlockID)
			if onPicked != nil {
				onPicked()
			}
		})
	}()
}

func (a *Controller) connectedProjectPickerServer(targetBlockID string) string {
	sid := a.Host.BlockWorkspaceServerIDByID(targetBlockID)
	if sid == gateway.LocalServerID {
		sid, _ = kit.SplitServerEntityID(a.State.SidebarSearch.SelectedProjectID)
	}
	if sid != gateway.LocalServerID && a.gwMgr.HasControlBackendFor(sid) {
		return sid
	}
	for _, host := range a.gwMgr.RemoteHostsSnapshot() {
		if !host.Disabled && a.gwMgr.HasControlBackendFor(host.ID) {
			return host.ID
		}
	}
	return ""
}

// codexAddDroppedProjectPaths normalizes dropped Finder folders (or parent
// folders of dropped files) and adds each unique directory, binding the first
// valid workspace into targetBlockID.
func (a *Controller) agentAddDroppedProjectPaths(targetBlockID string, paths []string) bool {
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
		a.AgentAddProject(filepath.Base(clean), clean, bindID)
		added = true
	}
	return added
}

func (a *Controller) AgentAddProject(name, rootPath, bindSessionIntoBlockID string) {
	gen := a.gwMgr.ServerGenFor(gateway.LocalServerID)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Project agentproto.Project        `json:"project"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, gateway.LocalServerID, "agent.project.add", map[string]any{
			"name":      name,
			"root_path": rootPath,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(gateway.LocalServerID) != gen {
				return
			}
			if err != nil {
				a.State.ProviderStat.DaemonErr = err.Error()
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
				return
			}
			a.State.ProviderStat.DaemonErr = ""
			a.gwMgr.RecordLocalMutationAgentIndex(out.Index)
			if out.Project.ID != "" {
				if _, ok := a.AgentFindProject(out.Project.ID); !ok {
					a.gw.Mu.Lock()
					if a.gw.LocalAgentIndex.Revision == 0 && len(a.gw.LocalAgentIndex.Projects) == 0 && len(a.State.Index.Projects) > 0 {
						a.gw.LocalAgentIndex.Revision = a.State.Index.Revision
						for _, p := range a.State.Index.Projects {
							if sid, _ := kit.SplitServerEntityID(p.ID); sid == gateway.LocalServerID {
								a.gw.LocalAgentIndex.Projects = append(a.gw.LocalAgentIndex.Projects, p)
							}
						}
						for _, s := range a.State.Index.Sessions {
							if sid, _ := kit.SplitServerEntityID(s.ID); sid == gateway.LocalServerID {
								a.gw.LocalAgentIndex.Sessions = append(a.gw.LocalAgentIndex.Sessions, s)
							}
						}
					}
					a.gw.LocalAgentIndex.Projects = gateway.UpsertAgentProject(a.gw.LocalAgentIndex.Projects, out.Project)
					a.gw.Mu.Unlock()
					a.gwMgr.RebuildMergedAgentIndex()
				}
			}
			a.State.SidebarSearch.SelectedProjectID = out.Project.ID
			a.State.SidebarSearch.SelectedProjectAuto = false
			a.gwMgr.SetRememberedNewSessionProjectID(out.Project.ID)
			if bindSessionIntoBlockID != "" {
				a.AgentSelectProjectForPane(bindSessionIntoBlockID, out.Project.ID)
			} else {
				a.Host.InvalidateAllWindows()
			}
		})
	})
}

func (a *Controller) AgentRemoveProject(projectID string) {
	sid, _ := kit.SplitServerEntityID(projectID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.project.remove", map[string]any{"project_id": projectID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.PruneStaleBlockSessions()
			a.SyncAgentAttachments()
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentSetProjectPinned(projectID string, pinned bool) {
	if projectID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.project.pin", map[string]any{
			"project_id": projectID,
			"pinned":     pinned,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentToggleProjectPin(projectID string) {
	if proj, ok := a.AgentFindProject(projectID); ok {
		a.AgentSetProjectPinned(projectID, proj.PinnedAt == nil)
	}
}

func (a *Controller) AgentSetProjectScripts(projectID string, scripts []agentproto.ProjectScript, done func(error)) {
	if projectID == "" {
		if done != nil {
			done(errors.New("project_id is required"))
		}
		return
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.project.scripts.set", map[string]any{
			"project_id": projectID,
			"scripts":    scripts,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
				a.Host.InvalidateAllWindows()
			}
			if done != nil {
				done(err)
			}
		})
	})
}

func (a *Controller) AgentSetSessionPinned(sessionID string, pinned bool) {
	if sessionID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	var found bool
	var prevPinned *int64
	var prevPinOrder string
	if !pinned {
		a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
			if !found {
				found, prevPinned, prevPinOrder = true, s.PinnedAt, s.PinOrderKey
			}
			s.PinnedAt, s.PinOrderKey = nil, ""
			return true
		})
		if found {
			a.Host.InvalidateAllWindows()
		}
	}
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.pin", map[string]any{
			"session_id": sessionID,
			"pinned":     pinned,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				if found {
					a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
						s.PinnedAt, s.PinOrderKey = prevPinned, prevPinOrder
						return true
					})
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentToggleSessionPin(sessionID string) {
	if sess, ok := a.AgentFindSession(sessionID); ok {
		a.AgentSetSessionPinned(sessionID, sess.PinnedAt == nil)
	}
}

func (a *Controller) AgentSetSessionSettled(sessionID string, settled bool) {
	if sessionID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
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
	if settled && a.State.SidebarShelves.KeepActiveUnreadSessionID == sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	if found {
		a.Host.MobileRuntime().SyncLiveActivity()
		a.Host.InvalidateAllWindows()
	}
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.settle", map[string]any{
			"session_id": sessionID,
			"settled":    settled,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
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
					a.Host.MobileRuntime().SyncLiveActivity()
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			if settled {
				a.agentUnbindSessionPanes(sessionID)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentToggleSessionSettled(sessionID string) {
	if sess, ok := a.AgentFindSession(sessionID); ok {
		a.AgentSetSessionSettled(sessionID, sess.SettledAt == nil)
	}
}

func (a *Controller) AgentMovePinnedSession(sessionID string, delta int) {
	if sessionID == "" || delta == 0 {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.pin_move", map[string]any{
			"session_id": sessionID,
			"delta":      delta,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) ToggleActiveOrSelectedPin() bool {
	if a.State.SidebarShelves.HoveredSessionID != "" {
		if _, ok := a.AgentFindSession(a.State.SidebarShelves.HoveredSessionID); ok {
			a.AgentToggleSessionPin(a.State.SidebarShelves.HoveredSessionID)
			return true
		}
	}
	if a.State.SidebarShelves.HoveredProjectID != "" {
		if _, ok := a.AgentFindProject(a.State.SidebarShelves.HoveredProjectID); ok {
			a.AgentToggleProjectPin(a.State.SidebarShelves.HoveredProjectID)
			return true
		}
	}
	win := a.Host.EnsureLayout().ActiveWindow()
	if win == nil {
		return false
	}
	blk := a.Host.EnsureLayout().Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		if blk != nil && blk.AgentSessionID != "" {
			a.AgentToggleSessionPin(blk.AgentSessionID)
			return true
		}
		blk = a.PrimaryChatBlockInWindow(win)
	}
	if blk != nil && blk.SessionID != "" {
		a.AgentToggleSessionPin(blk.SessionID)
		return true
	}
	if proj, ok := a.AgentPaneProject(blk); ok {
		a.AgentToggleProjectPin(proj.ID)
		return true
	}
	return false
}

func (a *Controller) PrimaryChatBlockInWindow(win *kit.WorkspaceWindow) *kit.UIBlock {
	if win == nil {
		return nil
	}
	wl := a.Host.EnsureLayout()
	var fallback *kit.UIBlock
	for _, layer := range win.Layers {
		if layer.Minimized {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			if b := wl.Blocks[id]; b != nil && b.Kind == kit.BlockKindAgentChat {
				if !a.Host.IsCompanionBlock(b) {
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

func (a *Controller) agentIsProjectInScope(projectID string) bool {
	if len(a.State.SidebarSearch.ProjectFilterIDs) == 0 {
		return true
	}
	return a.State.SidebarSearch.ProjectFilterIDs[projectID]
}

func (a *Controller) AgentIsMachineInScope(serverID string) bool {
	if len(a.State.SidebarSearch.MachineFilterIDs) == 0 {
		return true
	}
	return a.State.SidebarSearch.MachineFilterIDs[serverID]
}

func (a *Controller) AgentSingleMachineFilterID() string {
	if len(a.State.SidebarSearch.MachineFilterIDs) != 1 {
		return ""
	}
	for sid := range a.State.SidebarSearch.MachineFilterIDs {
		return sid
	}
	return ""
}

func (a *Controller) AgentIsSessionInScope(sess agentproto.Session) bool {
	sid := kit.AgentSessionServerID(sess)
	if a.gwMgr.IsRemoteHostConfirmedOffline(sid) {
		return false
	}
	return a.agentIsProjectInScope(sess.ProjectID) && a.AgentIsMachineInScope(sid)
}

func (a *Controller) agentPruneOutOfScopeProjects() {
	for projectID := range a.State.SidebarSearch.ProjectFilterIDs {
		sid, _ := kit.SplitServerEntityID(projectID)
		if !a.AgentIsMachineInScope(sid) {
			delete(a.State.SidebarSearch.ProjectFilterIDs, projectID)
		}
	}
}

func (a *Controller) AgentClearMachineFilter() {
	if len(a.State.SidebarSearch.MachineFilterIDs) == 0 {
		return
	}
	clear(a.State.SidebarSearch.MachineFilterIDs)
	a.State.SidebarShelves.SidebarRecentSessionID = ""
	a.State.SidebarSearch.SearchHighlightIdx = 0
	a.State.SidebarSearch.SearchShown = ""
}

func (a *Controller) AgentToggleMachineFilter(serverID string) {
	if serverID == "" {
		a.AgentClearMachineFilter()
		return
	}
	if a.State.SidebarSearch.MachineFilterIDs == nil {
		a.State.SidebarSearch.MachineFilterIDs = make(map[string]bool)
	}
	added := false
	if a.State.SidebarSearch.MachineFilterIDs[serverID] {
		delete(a.State.SidebarSearch.MachineFilterIDs, serverID)
	} else {
		a.State.SidebarSearch.MachineFilterIDs[serverID] = true
		added = true
	}
	a.State.SidebarShelves.SidebarRecentSessionID = ""
	a.agentPruneOutOfScopeProjects()
	a.State.SidebarSearch.SearchHighlightIdx = 0
	a.State.SidebarSearch.SearchShown = ""
	if added {
		if norm := pathfmt.NormalizeServerID(serverID); norm != gateway.LocalServerID {
			a.EnsureModelCatalogsForServerAsync(norm)
		}
	}
}

func (a *Controller) AgentClearProjectFilter() {
	if len(a.State.SidebarSearch.ProjectFilterIDs) == 0 {
		return
	}
	clear(a.State.SidebarSearch.ProjectFilterIDs)
	a.State.SidebarShelves.SidebarRecentSessionID = ""
}

func (a *Controller) AgentClearSidebarFilters() {
	a.AgentClearProjectFilter()
	a.AgentClearMachineFilter()
	a.State.SidebarSearch.SearchHighlightIdx = 0
	a.State.SidebarSearch.SearchShown = ""
}

func (a *Controller) AgentToggleProjectFilter(projectID string) {
	if projectID == a.Host.CreationVirtualProjectID() {
		a.State.SidebarSearch.ProjectFilterOpen = false
		a.Host.OpenCreationSession(false)
		return
	}
	a.State.SidebarShelves.SidebarRecentSessionID = ""
	if a.State.SidebarSearch.ProjectFilterIDs == nil {
		a.State.SidebarSearch.ProjectFilterIDs = make(map[string]bool)
	}
	if projectID == "" {
		clear(a.State.SidebarSearch.ProjectFilterIDs)
		a.State.SidebarSearch.ProjectFilterOpen = false
		return
	}
	if a.State.SidebarSearch.ProjectFilterIDs[projectID] {
		delete(a.State.SidebarSearch.ProjectFilterIDs, projectID)
		return
	}
	a.State.SidebarSearch.ProjectFilterIDs[projectID] = true
	delete(a.State.CollapsedProjects, projectID)
	if sid, _ := kit.SplitServerEntityID(projectID); sid != gateway.LocalServerID {
		a.EnsureModelCatalogsForServerAsync(sid)
	}
}

func (a *Controller) AgentSetSingleProjectFilter(projectID string) {
	if projectID == a.Host.CreationVirtualProjectID() {
		a.State.SidebarSearch.ProjectFilterOpen = false
		a.Host.OpenCreationSession(false)
		return
	}
	a.State.SidebarShelves.SidebarRecentSessionID = ""
	if a.State.SidebarSearch.ProjectFilterIDs == nil {
		a.State.SidebarSearch.ProjectFilterIDs = make(map[string]bool)
	}
	clear(a.State.SidebarSearch.ProjectFilterIDs)
	if projectID != "" {
		a.State.SidebarSearch.ProjectFilterIDs[projectID] = true
		delete(a.State.CollapsedProjects, projectID)
		if sid, _ := kit.SplitServerEntityID(projectID); sid != gateway.LocalServerID {
			a.EnsureModelCatalogsForServerAsync(sid)
		}
	}
	a.State.SidebarSearch.ProjectFilterOpen = false
}

func (a *Controller) agentEnsureProjectRevealed(projectID string) {
	if projectID == "" {
		return
	}
	if !a.agentIsProjectInScope(projectID) {
		a.AgentClearProjectFilter()
	}
	if sid, _ := kit.SplitServerEntityID(projectID); !a.AgentIsMachineInScope(sid) {
		a.AgentClearMachineFilter()
	}
	delete(a.State.CollapsedProjects, projectID)
}

func (a *Controller) AgentPinnedSessions(serverID string) []agentproto.Session {
	var list []agentproto.Session
	for _, s := range a.State.Index.Sessions {
		if s.PinnedAt == nil || a.creationHiddenSession(s) {
			continue
		}
		if sid, _ := kit.SplitServerEntityID(s.ID); sid == serverID {
			list = append(list, s)
		}
	}
	slices.SortStableFunc(list, agentproto.ComparePinnedSessions)
	return list
}

func (a *Controller) AgentPinnedSessionMoveBounds(sessionID string) (canUp, canDown bool) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	pinned := a.AgentPinnedSessions(sid)
	for i, s := range pinned {
		if s.ID == sessionID {
			return i > 0, i < len(pinned)-1
		}
	}
	return false, false
}

func (a *Controller) AgentFilteredProjects(query string) []agentproto.Project {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(proj agentproto.Project) bool {
		if q == "" {
			return true
		}
		if strings.Contains(strings.ToLower(proj.Name), q) ||
			strings.Contains(strings.ToLower(proj.RootPath), q) {
			return true
		}
		return strings.Contains(strings.ToLower(kit.ProjectDisplayName(a.Host.Msg(), proj)), q)
	}
	var out []agentproto.Project
	hasLocalCreation := false
	for _, proj := range a.AgentUserProjects() {
		if proj.IsCreation() && isLocalAgentProjectID(proj.ID) {
			hasLocalCreation = true
		}
		if matches(proj) {
			out = append(out, proj)
		}
	}
	if hasLocalCreation || !a.Host.CreationModeEnabled() {
		return out
	}
	virtualCreation := agentproto.Project{
		ID:   a.Host.CreationVirtualProjectID(),
		Name: agentproto.CreationProjectName,
		Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
	}
	if matches(virtualCreation) {
		out = append(out, virtualCreation)
	}
	return out
}

func (a *Controller) AgentSessionMatchesQuery(sess agentproto.Session, proj agentproto.Project, q string) bool {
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
		strings.Contains(strings.ToLower(kit.ProjectDisplayName(a.Host.Msg(), proj)), q) {
		return true
	}
	if sv := a.State.Sessions[sess.ID]; sv != nil {
		for _, item := range sv.Items {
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

func (a *Controller) AgentMatchingSessions(query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var pinnedMatches, restMatches []agentproto.Session
	for _, sess := range a.State.Index.Sessions {
		if sess.IsHiddenChild() || a.creationHiddenSession(sess) {
			continue
		}
		idMatch := strings.Contains(strings.ToLower(sess.ID), q) || strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), q)
		if IsUntouchedEmptySession(sess) && !idMatch {
			continue
		}
		if !a.AgentIsSessionInScope(sess) {
			continue
		}
		proj, ok := a.AgentFindProject(sess.ProjectID)
		if !ok {
			continue
		}
		if a.AgentSessionMatchesQuery(sess, proj, q) {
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

func (a *Controller) FocusSidebarSearch() bool {
	if a.Host.UsesPhoneSessionRoot() {
		a.Host.SetPhoneOnSessionList(true)
	} else if a.Host.CompactWorkspace() {
		a.Host.SetCompactSidebarOpen(true)
	} else if a.Host.SidebarCollapsed() {
		a.Host.ToggleSidebar()
	}
	a.State.SidebarSearch.SearchPendingFocus = true
	a.State.SidebarSearch.SearchHandle.Focus()
	a.Host.InvalidateAllWindows()
	return true
}

func isLocalAgentProjectID(projectID string) bool {
	sid, _ := kit.SplitServerEntityID(projectID)
	return sid == gateway.LocalServerID
}

func (a *Controller) firstLocalUserProject(inScope func(string) bool) (agentproto.Project, bool) {
	userProjs := a.AgentUserProjects()
	for _, proj := range userProjs {
		if isLocalAgentProjectID(proj.ID) && !proj.IsCreation() && (inScope == nil || inScope(proj.ID)) {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (a *Controller) AgentDefaultProject() (agentproto.Project, bool) {
	if lastID := a.gwMgr.RememberedNewSessionProjectID(); lastID != "" {
		if proj, ok := a.AgentFindProject(lastID); ok && !proj.IsCreation() {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(nil); ok {
		return proj, true
	}
	for _, proj := range a.AgentUserProjects() {
		if !proj.IsCreation() {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (a *Controller) TriggerShortcutNewSession() {
	proj, ok := a.AgentPreferredNewSessionProject()
	if ok {
		a.AgentCreateSession(proj.ID, "")
		return
	}
	if len(a.State.SidebarSearch.MachineFilterIDs) > 0 {
		if sid := a.AgentSingleMachineFilterID(); sid != "" {
			a.Host.OpenRemoteProjectPicker(sid, "")
			return
		}
		if a.State.SidebarSearch.MachineFilterIDs[gateway.LocalServerID] && kit.PlatformDesktop {
			a.AgentOpenProjectPicker("")
			return
		}
		for _, rec := range a.gwMgr.RemoteHostsSnapshot() {
			if a.State.SidebarSearch.MachineFilterIDs[rec.ID] {
				a.Host.OpenRemoteProjectPicker(rec.ID, "")
				return
			}
		}
	}
	if defProj, ok := a.AgentDefaultProject(); ok {
		a.AgentCreateSession(defProj.ID, "")
		return
	}
	a.AgentOpenProjectPicker("")
}

func (a *Controller) AgentPreferredNewSessionProject() (agentproto.Project, bool) {
	inScope := func(projectID string) bool {
		if proj, ok := a.AgentFindProject(projectID); ok && proj.IsCreation() && !a.creationEnabledForProject(projectID) {
			return false
		}
		sid, _ := kit.SplitServerEntityID(projectID)
		return a.AgentIsMachineInScope(sid) && a.agentIsProjectInScope(projectID)
	}

	if len(a.State.SidebarSearch.ProjectFilterIDs) == 1 {
		for pid := range a.State.SidebarSearch.ProjectFilterIDs {
			if proj, ok := a.AgentFindProject(pid); ok && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	var activeTermProj agentproto.Project
	var hasActiveTermProj bool
	var activeChatBlk *kit.UIBlock
	if wl := a.Host.EnsureLayout(); wl != nil {
		if win := wl.ActiveWindow(); win != nil {
			blk := wl.Blocks[win.FocusedBlockID]
			if blk != nil && blk.Kind == kit.BlockKindTerminal && blk.ProjectID != "" {
				if proj, ok := a.AgentFindProject(blk.ProjectID); ok && inScope(proj.ID) {
					activeTermProj, hasActiveTermProj = proj, true
				}
			}
			if blk == nil || blk.Kind != kit.BlockKindAgentChat {
				blk = a.PrimaryChatBlockInWindow(win)
			}
			activeChatBlk = blk
		}
	}

	// Keep New Session inside Creation Mode when invoked from an active Creation Mode session.
	if activeChatBlk != nil && activeChatBlk.SessionID != "" {
		if sess, ok := a.AgentFindSession(activeChatBlk.SessionID); ok {
			if proj, ok := a.AgentFindProject(sess.ProjectID); ok && proj.IsCreation() && inScope(proj.ID) {
				return proj, true
			}
		}
	}

	// Prefer the user's last explicitly chosen New Session project when in scope.
	if lastID := a.gwMgr.RememberedNewSessionProjectID(); lastID != "" && inScope(lastID) {
		if proj, ok := a.AgentFindProject(lastID); ok {
			return proj, true
		}
	}

	// Default to a local project when no prior choice has been recorded.
	if hasActiveTermProj && isLocalAgentProjectID(activeTermProj.ID) {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.AgentPaneProject(activeChatBlk); ok && inScope(proj.ID) && isLocalAgentProjectID(proj.ID) {
			return proj, true
		}
	}
	if a.State.SidebarSearch.SelectedProjectID != "" && inScope(a.State.SidebarSearch.SelectedProjectID) && isLocalAgentProjectID(a.State.SidebarSearch.SelectedProjectID) {
		if proj, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); ok {
			return proj, true
		}
	}
	if proj, ok := a.firstLocalUserProject(inScope); ok {
		return proj, true
	}

	// Fall back to a regular project, never implicitly to the creation workspace.
	if hasActiveTermProj {
		return activeTermProj, true
	}
	if activeChatBlk != nil {
		if proj, ok := a.AgentPaneProject(activeChatBlk); ok && inScope(proj.ID) {
			return proj, true
		}
	}
	if a.State.SidebarSearch.SelectedProjectID != "" && inScope(a.State.SidebarSearch.SelectedProjectID) {
		if proj, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); ok {
			return proj, true
		}
	}
	for _, proj := range a.AgentUserProjects() {
		if !proj.IsCreation() && inScope(proj.ID) {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (a *Controller) AgentScopedFilterProjects() []agentproto.Project {
	if len(a.State.SidebarSearch.ProjectFilterIDs) == 0 {
		return nil
	}
	var out []agentproto.Project
	for _, proj := range a.AgentUserProjects() {
		if a.State.SidebarSearch.ProjectFilterIDs[proj.ID] {
			out = append(out, proj)
		}
	}
	return out
}

func (a *Controller) AgentSidebarSessionGroups() map[string]string {
	if a == nil || a.gwMgr == nil {
		return nil
	}
	return a.gwMgr.SidebarSessionGroups()
}

func (a *Controller) AgentSetSessionSidebarGroup(childSessionID, targetParentSessionID string) {
	m, ok := sidebarui.ResolveSidebarSessionGroupMutation(
		a.State.Index.Sessions, a.AgentSidebarSessionGroups(), childSessionID, targetParentSessionID,
	)
	if !ok {
		return
	}
	if m.UnpinChild {
		a.AgentSetSessionPinned(m.ChildID, false)
	}
	a.gwMgr.SetSidebarSessionGroup(m.RawChildID, m.OverrideValue)
	if m.TargetID != "" {
		if a.State.SidebarShelves.FamilyExpanded == nil {
			a.State.SidebarShelves.FamilyExpanded = make(map[string]bool)
		}
		a.State.SidebarShelves.FamilyExpanded[m.TargetID] = true
		a.Host.InvalidateAllWindows()
	}
}
