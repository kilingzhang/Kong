package chat

import (
	"encoding/json"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"slices"
	"strings"
)

func (a *Controller) HandleAgentServerEvent(evType string, raw json.RawMessage) bool {
	switch evType {
	case "agent_index_changed":
		var snap agentproto.IndexSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			prevLocalRev := a.State.Index.Revision
			if a.gwMgr.HasRemoteHosts() {
				a.gw.Mu.RLock()
				prevLocalRev = a.gw.LocalAgentIndex.Revision
				a.gw.Mu.RUnlock()
			}
			if snap.Revision > 0 && snap.Revision < prevLocalRev {
				return false
			}
			a.gwMgr.RecordLocalAgentIndex(snap)
			a.gwMgr.SyncLocalServerActiveTurnsFromIndex()
			a.Host.MaybeApplyUpdateWhenIdle()
			a.Host.MaybeAdvanceServerUpdate()
			a.PruneStaleBlockSessions()
			a.SyncAgentAttachments()
			return true
		}
	case "agent_index_delta":
		var delta agentproto.IndexDelta
		if json.Unmarshal(raw, &delta) == nil {
			curLocal := a.State.Index
			if a.gwMgr.HasRemoteHosts() {
				a.gw.Mu.RLock()
				curLocal = a.gw.LocalAgentIndex
				a.gw.Mu.RUnlock()
			}
			if agentproto.IndexDeltaKnown(curLocal.Revision, delta) {
				return false
			}
			next, ok := agentproto.ApplyIndexDelta(curLocal, delta)
			if !ok {
				a.gwMgr.ResyncAgentIndexAsync(gateway.LocalServerID)
				return false
			}
			a.gwMgr.RecordLocalAgentIndex(next)
			a.gwMgr.SyncLocalServerActiveTurnsFromIndex()
			a.Host.MaybeApplyUpdateWhenIdle()
			a.Host.MaybeAdvanceServerUpdate()
			a.PruneStaleBlockSessions()
			a.SyncAgentAttachments()
			return true
		}
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(raw, &sev) == nil {
			a.ApplyAgentSessionEvent(sev)
			return a.SessionEventRedrawsNow(sev)
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(raw, &batch) == nil {
			_, needRedraw := a.ApplyAgentReplayedEvents(batch)
			return needRedraw
		}
	case "agent_title_event":
		var tev agentproto.TitleEvent
		if json.Unmarshal(raw, &tev) == nil {
			a.HandleAgentTitleEvent(tev)
			return true
		}
	case "worktree_setup_changed":
		var ev struct {
			SessionID string                            `json:"session_id"`
			Snapshot  *agentproto.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(raw, &ev) == nil && strings.TrimSpace(ev.SessionID) != "" {
			a.Host.WorktreeUI().SetSetupSnapshot(ev.SessionID, ev.Snapshot)
			return true
		}
	case "worktree_settings_changed":
		var settings agentproto.WorktreeSettings
		if json.Unmarshal(raw, &settings) == nil {
			a.Host.WorktreeUI().ApplyServerSettings(gateway.LocalServerID, settings)
			return true
		}
	case "provider_binary_changed":
		var st agentproto.ProviderBinaryState
		if json.Unmarshal(raw, &st) == nil {
			return a.applyLocalProviderBinaryState(st)
		}
	case "provider_status_changed":
		var snap agentproto.ProviderStatusSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			return a.ApplyProviderStatusSnapshot(gateway.LocalServerID, snap)
		}
	case "kong_cli_changed":
		var st agentproto.KongCLICommandState
		if json.Unmarshal(raw, &st) == nil {
			a.gwMgr.ApplyKongCLIState(st)
			return true
		}
	case "agent_experimental_changed":
		var st agentproto.ExperimentalState
		if json.Unmarshal(raw, &st) == nil {
			a.applyAgentExperimentalState(st)
			return true
		}
	case "agent_archive_policy_changed":
		var cfg agentproto.ArchivePolicyConfig
		if json.Unmarshal(raw, &cfg) == nil {
			a.ApplyAgentArchivePolicy(cfg)
			return true
		}
	case "agent_scheduled_tasks_changed":
		return a.Host.ScheduledTasks().HandleServerEvent(gateway.LocalServerID, raw)
	case "agent_bots_changed", "agent_bot_notice", "agent_bot_device_call", "agent_bot_screen":
		return a.Host.Bots().HandleServerEvent(gateway.LocalServerID, evType, raw)
	case "agent_room_changed":
		return a.Host.Rooms().HandleServerEvent(gateway.LocalServerID, raw)
	case "agent_issue_changed":
		return a.Host.Issues().HandleServerEvent(gateway.LocalServerID, raw)
	case "agent_flow_changed", "agent_flow_shelf_changed", "agent_flow_notice":
		return a.Host.Flows().HandleServerEvent(gateway.LocalServerID, evType, raw)
	}
	return false
}

func (a *Controller) ApplyProviderStatusSnapshot(serverID string, snap agentproto.ProviderStatusSnapshot) bool {
	if a != nil {
		a.State.ProviderStat.Catalog.ApplyStatusSnapshot(serverID, snap)
	}
	norm := agentproto.NormalizeEngine(snap.Driver)
	switch norm {
	case agentproto.EngineCodex:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](snap); ok {
			a.ApplyCodexStatus(serverID, st)
			return true
		}
	case agentproto.EngineAntigravity:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap); ok {
			a.ApplyAntigravityStatus(serverID, st)
			return true
		}
	case agentproto.EngineClaude:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap); ok {
			a.Host.ApplyClaudeStatus(serverID, st)
			return true
		}
	}
	return strings.TrimSpace(snap.Driver) != "" && (snap.HasCapabilities || len(snap.Models) > 0 || norm == agentproto.EngineFake)
}

func (a *Controller) applyLocalProviderBinaryState(st agentproto.ProviderBinaryState) bool {
	a.noteAgentUpdate(st)
	switch agentproto.NormalizeEngine(st.Driver) {
	case agentproto.EngineCodex:
		a.Host.ApplyCodexBinaryState(st)
		return true
	case agentproto.EngineAntigravity:
		a.Host.ApplyAntigravityBinaryState(st)
		return true
	default:
		if st.Driver != "" {
			a.gwMgr.ApplyExternalCLIBinaryState(st)
			return true
		}
	}
	return false
}

func (a *Controller) ApplyAgentIndex(snap agentproto.IndexSnapshot) {
	prevSelected := a.State.SidebarSearch.SelectedProjectID
	a.State.Index = snap
	a.State.StatCaches.indexMutSeq++
	a.Host.InvalidateArchiveCache()
	if len(snap.Profiles) > 0 {
		a.State.Profiles = snap.Profiles
	}
	if a.State.SidebarSearch.SelectedProjectID != "" {
		if _, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); !ok {
			a.State.SidebarSearch.SelectedProjectID = ""
			a.State.SidebarSearch.SelectedProjectAuto = false
		}
	}
	if a.State.SidebarSearch.SelectedProjectID == "" || a.State.SidebarSearch.SelectedProjectAuto {
		if defProj, ok := a.AgentDefaultProject(); ok {
			a.State.SidebarSearch.SelectedProjectID = defProj.ID
			lastID := a.gwMgr.RememberedNewSessionProjectID()
			a.State.SidebarSearch.SelectedProjectAuto = !(lastID != "" && defProj.ID == lastID)
		}
	}
	if cur := a.State.SidebarSearch.SelectedProjectID; cur != "" && cur != prevSelected && !a.State.SidebarSearch.SelectedProjectAuto {
		if sid, _ := kit.SplitServerEntityID(cur); sid != gateway.LocalServerID {
			a.EnsureModelCatalogsForServerAsync(sid)
		}
	}
	for _, pv := range a.State.Panes {
		if pv != nil && pv.TargetProjectID != "" {
			if _, ok := a.AgentFindProject(pv.TargetProjectID); !ok {
				pv.TargetProjectID = ""
			}
		}
	}
	for pid := range a.State.SidebarSearch.ProjectFilterIDs {
		if _, ok := a.AgentFindProject(pid); !ok {
			delete(a.State.SidebarSearch.ProjectFilterIDs, pid)
		}
	}
	for _, sess := range snap.Sessions {
		sv := a.State.EnsureSessionView(sess.ID)
		sv.Status = sess.Status
		prevOrc := sv.Orchestrator
		sv.Orchestrator = sess.Schedulers.Orchestrator.Clone()
		if sv.Orchestrator != nil && prevOrc != nil &&
			strings.EqualFold(sv.Orchestrator.Phase, prevOrc.Phase) &&
			len(prevOrc.ActivePlan) > len(sv.Orchestrator.ActivePlan) &&
			strings.HasPrefix(prevOrc.ActivePlan, sv.Orchestrator.ActivePlan) {
			sv.Orchestrator.ActivePlan = prevOrc.ActivePlan
		}
		if sv.Orchestrator == nil || !sv.Orchestrator.Enabled || !strings.EqualFold(sv.Orchestrator.Phase, "execute") {
			sv.Sched.OrchestratorSoftGateNotice = ""
		}
		if sess.Schedulers.Goal != nil {
			sv.Goal = sess.Schedulers.Goal.Clone()
		} else {
			sv.Goal = nil
		}
		if sess.Status != "" && !sess.HasActiveWork() {
			sv.WorkingNotified = false
			a.Host.ClearAgentWorkingActivity(sess.ID)
		}
		if !agentchat.SessionUsesModelStepBackgroundPromotion(sess) {
			if agentchat.SyncExplicitBackgroundCommands(sv.core(), sess.BackgroundTaskItemIDs) {
				sv.ContentSeq++
			}
		}
		if sess.Status != "" && sess.Status != "running" {
			sv.Compacting = false
			agentchat.ClearSessionRetry(sv.core())
			// The backend no longer considers this session running, so any
			// in-flight items belong to a turn that ended without a
			// turn_completed event (for example a server restart mid-turn).
			agentchat.FinalizeStaleTurnItemsForSession(sv.core(), sess)
		}
		if sess.LastError != "" && !isStaleSettledReconnectError(sess.Status, sess.LastError) {
			sv.SetTurnError(
				sess.LastError,
				kit.FirstNonEmptyString(strings.TrimSpace(sess.LastErrorResetAt), sv.TurnErrorResetAt),
				sess.LastErrorActionURL,
			)
		} else if a.State.Attached[sess.ID] && !sv.Hydration.HydrateError && (sess.Status == "running" || sess.Status == "idle") {
			sv.ClearTurnError()
		}
	}
	a.pruneWorkspaceNavHistory()
	if a.State.PaletteNav.NavIndex < 0 {
		a.RecordWorkspaceNav()
	}
	a.MarkVisibleActiveSessionRead()
	a.Host.MaybeApplyUpdateWhenIdle()
	a.Host.MaybeAdvanceServerUpdate()
	a.Host.MobileRuntime().FlushPendingSessionDeepLink()
	a.Host.MobileRuntime().SyncLiveActivity()
}

func (a *Controller) ActiveSidebarSessionID(wl *kit.WorkspaceLayout) string {
	if wl == nil {
		wl = a.Host.EnsureLayout()
	}
	win := wl.ActiveWindow()
	if win == nil {
		return ""
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return ""
	}
	// A group's row in the sidebar is its chat's; only a room that lives in
	// no chat, a Bot's, keys its own.
	if blk.Kind == kit.BlockKindAgentChat && blk.RoomID != "" && blk.SessionID == "" {
		return blk.RoomID
	}
	if blk.Kind == kit.BlockKindAgentChat && blk.SessionID != "" {
		return blk.SessionID
	}
	if blk.AgentSessionID != "" {
		return blk.AgentSessionID
	}
	if chatBlk := a.PrimaryChatBlockInWindow(win); chatBlk != nil {
		return chatBlk.SessionID
	}
	return ""
}

func (a *Controller) isActiveSessionVisibleForAutoRead() bool {
	if a == nil || a.Host.IsBackgrounded() || a.Host.WindowMinimized() || a.Host.MobileRuntime().IsInBackground() {
		return false
	}
	// A chat on a screen nobody sits at is read by nobody.
	if a.Host.NobodyHere() {
		return false
	}
	if a.Host.IsBlockingOverlayOpen() {
		return false
	}
	if a.Host.UsesPhoneSessionRoot() && a.Host.PhoneOnSessionList() {
		return false
	}
	if a.Host.CompactWorkspace() && a.Host.CompactSidebarOpen() {
		return false
	}
	if a.Host.IsRemoteDesktopCoveringMainWindow() {
		return false
	}
	if a.Host.IsDesktopPlatform() {
		if a.Host.WindowUnfocused() {
			return false
		}
		if a.Host.MainWindow() != nil && !a.Host.MainWindow().IsDestroyed() && mygo.FocusedWindow() != a.Host.MainWindow() {
			return false
		}
		if a.Host.RuntimeReady() && (a.Host.MainWindow() == nil || a.Host.MainWindow().IsDestroyed()) {
			return false
		}
	}
	return true
}

// VisibleChatID is the chat the user has in front of them, empty when Kong is
// not in front or something covers it.
func (a *Controller) VisibleChatID() string {
	if !a.isActiveSessionVisibleForAutoRead() {
		return ""
	}
	return a.ActiveSidebarSessionID(nil)
}

func (a *Controller) MarkVisibleActiveSessionRead() {
	if !a.isActiveSessionVisibleForAutoRead() {
		return
	}
	activeID := a.ActiveSidebarSessionID(nil)
	if activeID == "" {
		return
	}
	if a.State.SidebarShelves.KeepActiveUnreadSessionID != "" && activeID != a.State.SidebarShelves.KeepActiveUnreadSessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	if activeID == a.State.SidebarShelves.KeepActiveUnreadSessionID {
		return
	}
	if sess, ok := a.AgentFindSession(activeID); ok && sess.HasUnread && !sess.HasActiveWork() {
		a.AgentMarkSessionRead(activeID)
	}
}

func (a *Controller) PruneStaleBlockSessions() {
	wl := a.Host.EnsureLayout()
	var staleTermSessions []string
	for _, blk := range wl.Blocks {
		if blk == nil {
			continue
		}
		if blk.Kind == kit.BlockKindTerminal && blk.AgentSessionID != "" {
			if _, ok := a.AgentFindSession(blk.AgentSessionID); !ok {
				if !slices.Contains(staleTermSessions, blk.AgentSessionID) {
					staleTermSessions = append(staleTermSessions, blk.AgentSessionID)
				}
			}
		}
	}
	for k, stash := range a.Host.SessionLayouts() {
		a.Host.PruneParkedSideChatPanes(k, stash)
		if sid, ok := strings.CutPrefix(k, "sess:"); ok && sid != "" {
			if _, exists := a.AgentFindSession(sid); !exists {
				if !slices.Contains(staleTermSessions, sid) {
					staleTermSessions = append(staleTermSessions, sid)
				}
			}
		}
	}
	for _, sid := range staleTermSessions {
		a.Host.CloseTerminalsForSession(sid)
	}
	a.Host.PruneStaleRightPanelSideChats()
	for _, blk := range wl.Blocks {
		if blk != nil && a.Host.Companion().PruneSideChatTabs(blk.ID) {
			a.Host.Companion().CloseSideChatPaneBlock(blk.ID)
			continue
		}
		a.clearStaleChatBlockSession(blk)
	}
}

func (a *Controller) clearStaleChatBlockSession(blk *kit.UIBlock) {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.SessionID == "" {
		return
	}
	if _, ok := a.AgentFindSession(blk.SessionID); ok {
		return
	}
	prevSessionID := blk.SessionID
	if pv := a.State.Panes[blk.ID]; pv != nil {
		a.leaveFlow(blk, pv)
		prevSV := a.State.EnsureSessionView(prevSessionID)
		ApplyAgentPaneDraftToSession(prevSV, pv)
		a.SavePersistedPaneDraft(blk, pv, "")
	}
	blk.SessionID = ""
	if pv := a.State.Panes[blk.ID]; pv != nil {
		pv.ClearDraftAll()
		// The pane is a draft again; let the next render restore the
		// project's remembered selection instead of keeping the stale
		// binding that would skip the restore.
		pv.ComposerSelProject = ""
		projID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.restorePersistedUnboundDraftToPane(projID, pv)
		a.bringFlow(blk, pv)
	}
}

// codexUnbindSessionPanes turns every chat pane showing sessionID back into a
// fresh draft for that session's project, so settling a session returns the
// content area to the New Session screen. Split panes parked with the session
// stay recoverable when it is reopened.
func (a *Controller) agentUnbindSessionPanes(sessionID string) {
	if sessionID == "" {
		return
	}
	projectID := ""
	if sess, ok := a.AgentFindSession(sessionID); ok {
		projectID = sess.ProjectID
	}
	wl := a.Host.EnsureLayout()
	var targets []*kit.UIBlock
	for _, blk := range wl.Blocks {
		if blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID == sessionID {
			targets = append(targets, blk)
		}
	}
	for _, blk := range targets {
		a.SwitchChatBlockToDraft(blk, projectID)
	}
}

func (a *Controller) SwitchBlockSession(blk *kit.UIBlock, sessionID string) {
	a.SwitchBlockSessionWithDraftProject(blk, sessionID, "")
}

func (a *Controller) SwitchChatBlockToDraft(blk *kit.UIBlock, draftProjectID string) {
	a.SwitchBlockSessionWithDraftProject(blk, "", draftProjectID)
}

func (a *Controller) SwitchBlockSessionWithDraftProject(blk *kit.UIBlock, sessionID, draftProjectID string) {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	// A chat that grew into a group shows the group; any other chat, or a
	// new one, leaves the room a block showed (docs/specs/hive.md 3).
	blk.RoomID = a.chatGroupKey(blk, sessionID)
	pv := a.State.EnsurePaneView(blk.ID)
	a.leaveTalk(blk, pv)
	a.leaveFlow(blk, pv)
	defer a.bringFlow(blk, pv)
	prevSessionID := blk.SessionID
	prevOwnerKey := a.Host.ChatBlockOwnerKey(blk, prevSessionID, "")
	nextOwnerKey := a.Host.ChatBlockOwnerKey(blk, sessionID, draftProjectID)
	isCompanion := a.Host.IsCompanionBlock(blk) || kit.IsWorkbenchDockedChatBlock(blk)
	if !isCompanion && sessionID != "" {
		if s, ok := a.AgentFindSession(sessionID); ok && s.IsHiddenChild() {
			isCompanion = true
		}
	}

	if blk.SessionID != sessionID && a.Host.Voice().IsActive(blk.ID) {
		a.Host.Voice().CancelVoiceRecord(blk.ID)
		a.Host.Voice().CancelVoiceDictation(blk.ID)
	}
	if blk.SessionID != "" && blk.SessionID != sessionID {
		prevSV := a.State.EnsureSessionView(blk.SessionID)
		ApplyAgentPaneDraftToSession(prevSV, pv)
		a.SavePersistedPaneDraft(blk, pv, "")
	} else if blk.SessionID == "" && !pv.Creating.CreatingSession {
		prevProjID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.SavePersistedPaneDraft(blk, pv, prevProjID)
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.Host.EnsureLayout().WindowContainingBlock(blk.ID); win != nil {
			a.Host.StashSessionPanesForChatBlock(win, blk, prevSessionID, prevOwnerKey)
		}
	}
	if prevSessionID != sessionID && !slices.Contains(blk.SideChatTabs, sessionID) {
		blk.SideChatTabs = nil
	}
	if a.State.SidebarShelves.KeepActiveUnreadSessionID != "" && a.State.SidebarShelves.KeepActiveUnreadSessionID != sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	blk.SessionID = sessionID
	if sessionID != "" {
		pv.paneAbout = paneAbout{}
	}
	if prevSessionID != sessionID {
		a.Host.ToolCards().ReleaseColdImagePixels()
	}
	if sessionID != "" && !kit.IsWorkbenchDockedChatBlock(blk) {
		sid, _ := kit.SplitServerEntityID(sessionID)
		blk.ServerID = sid
		if sid != gateway.LocalServerID {
			a.EnsureModelCatalogsForServerAsync(sid)
		}
	} else if draftProjectID != "" {
		sid, _ := kit.SplitServerEntityID(draftProjectID)
		blk.ServerID = sid
		if sid != gateway.LocalServerID {
			a.EnsureModelCatalogsForServerAsync(sid)
		}
	}
	if target := a.paneTargetServerID(blk, pv); target != "" {
		a.EnsureModelCatalogsForServerAsync(target)
	}
	if sessionID == "" {
		if prevOwnerKey != nextOwnerKey || prevSessionID != sessionID || (draftProjectID != "" && pv.TargetProjectID != draftProjectID) {
			pv.PickerUI.ModelPickerScope = ""
			pv.PickerUI.modelPickerFavOnly = false
			pv.PickerUI.modelPickerExpanded = false
			pv.PickerUI.ModelPickerQuery = ""
		}
		if draftProjectID != "" {
			pv.TargetProjectID = draftProjectID
		}
		a.saveComposerSelectionIfChanged(pv)
		pv.ComposerSelProject = ""
		pv.Creating.Failure = nil
		pv.ResetComposerTransientState()
		a.Host.ResetTDTransientState(blk.ID)
		pv.ClearDraftAll()
		openAtNewestTurn(pv)
		pv.ScrollAnchor.DisclosureAnimating = false
		if !pv.ApartDraft {
			a.restorePersistedUnboundDraftToPane(a.agentDraftProjectIDForPane(blk, pv, draftProjectID), pv)
		}
		if !isCompanion && prevOwnerKey != nextOwnerKey {
			if win := a.Host.EnsureLayout().WindowContainingBlock(blk.ID); win != nil {
				a.Host.RestoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
			}
		}
		return
	}
	if prevSessionID == "" {
		a.saveComposerSelectionIfChanged(pv)
	}
	pv.ComposerSelProject = ""
	if prevSessionID != sessionID || pv.ScrollAnchor.LastSessionID != sessionID {
		pv.PickerUI.ModelPickerScope = ""
		pv.PickerUI.modelPickerFavOnly = false
		pv.PickerUI.modelPickerExpanded = false
		pv.PickerUI.ModelPickerQuery = ""
		sv := a.State.EnsureSessionView(sessionID)
		pv.ScrollAnchor.LastDisclosureSeq = sv.Disclosures.DisclosureExpandSeq
		openAtNewestTurn(pv)
		pv.ScrollAnchor.DisclosureAnimating = false
		pv.ResetComposerTransientState()
		a.Host.ResetTDTransientState(blk.ID)
		if !sv.SavedPane.HasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessionID, sv)
		}
		if sv.SavedPane.HasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		} else {
			pv.ClearDraftAll()
		}
		sessKey := agentchat.SessionDraftKey(sessionID)
		pv.Citations.draftRestoredKey = sessKey
		pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(sessKey, pv)
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.Host.EnsureLayout().WindowContainingBlock(blk.ID); win != nil {
			a.Host.RestoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
		}
	}
}
