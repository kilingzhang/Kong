package main

import (
	"encoding/json"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"math"
	"slices"
	"strings"
)

func (a *app) handleAgentServerEvent(evType string, raw json.RawMessage) bool {
	switch evType {
	case "agent_index_changed":
		var snap agentproto.IndexSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			prevLocalRev := a.agent.index.Revision
			if a.hasRemoteHosts() {
				a.gw.mu.RLock()
				prevLocalRev = a.gw.localAgentIndex.Revision
				a.gw.mu.RUnlock()
			}
			if snap.Revision > 0 && snap.Revision < prevLocalRev {
				return false
			}
			a.recordLocalAgentIndex(snap)
			a.syncLocalServerActiveTurnsFromIndex()
			a.maybeApplyUpdateWhenIdle()
			a.maybeAdvanceServerUpdate()
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			return true
		}
	case "agent_index_delta":
		var delta agentproto.IndexDelta
		if json.Unmarshal(raw, &delta) == nil {
			curLocal := a.agent.index
			if a.hasRemoteHosts() {
				a.gw.mu.RLock()
				curLocal = a.gw.localAgentIndex
				a.gw.mu.RUnlock()
			}
			if delta.Revision > 0 && (delta.Revision < curLocal.Revision || (delta.Revision == curLocal.Revision && !agentproto.IndexDeltaHasChanges(delta))) {
				return false
			}
			next, ok := agentproto.ApplyIndexDelta(curLocal, delta)
			if !ok {
				a.resyncAgentIndexAsync(localServerID)
				return false
			}
			a.recordLocalAgentIndex(next)
			a.syncLocalServerActiveTurnsFromIndex()
			a.maybeApplyUpdateWhenIdle()
			a.maybeAdvanceServerUpdate()
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			return true
		}
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(raw, &sev) == nil {
			a.applyAgentSessionEvent(sev)
			return a.agentSessionEventRequiresRedraw(sev)
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(raw, &batch) == nil {
			_, needRedraw := a.applyAgentReplayedEvents(batch)
			return needRedraw
		}
	case "agent_title_event":
		var tev agentproto.TitleEvent
		if json.Unmarshal(raw, &tev) == nil {
			a.handleAgentTitleEvent(tev)
			return true
		}
	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(raw, &notif) == nil && notif.SessionID != "" {
			a.applyAgentSwarmBoardDelta(notif.SessionID, notif.Delta)
			return true
		}
	case "worktree_setup_changed":
		var ev struct {
			SessionID string                            `json:"session_id"`
			Snapshot  *agentproto.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(raw, &ev) == nil && strings.TrimSpace(ev.SessionID) != "" {
			a.setAgentWorktreeSetupSnapshot(ev.SessionID, ev.Snapshot)
			return true
		}
	case "worktree_settings_changed":
		var settings agentproto.WorktreeSettings
		if json.Unmarshal(raw, &settings) == nil {
			cp := settings
			a.agent.wtPrefsA.worktreeSettings = &cp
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
			return a.applyProviderStatusSnapshot(localServerID, snap)
		}
	case "kong_cli_changed":
		var st agentproto.KongCLICommandState
		if json.Unmarshal(raw, &st) == nil {
			a.applyKongCLIState(st)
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
			a.applyAgentArchivePolicy(cfg)
			return true
		}
	case "agent_scheduled_tasks_changed":
		return a.handleScheduledTasksServerEvent(localServerID, raw)
	}
	return false
}

func (a *app) applyProviderStatusSnapshot(serverID string, snap agentproto.ProviderStatusSnapshot) bool {
	if a != nil {
		a.agent.providerStat.catalog.ApplyStatusSnapshot(serverID, snap)
	}
	norm := agentproto.NormalizeEngine(snap.Driver)
	switch norm {
	case agentproto.EngineCodex:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](snap); ok {
			a.applyCodexStatus(serverID, st)
			return true
		}
	case agentproto.EngineAntigravity:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap); ok {
			a.applyAntigravityStatus(serverID, st)
			return true
		}
	case agentproto.EngineClaude:
		if st, ok := agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap); ok {
			a.applyClaudeStatus(serverID, st)
			return true
		}
	}
	return strings.TrimSpace(snap.Driver) != "" && (snap.HasCapabilities || len(snap.Models) > 0 || norm == agentproto.EngineFake)
}

func (a *app) applyLocalProviderBinaryState(st agentproto.ProviderBinaryState) bool {
	switch agentproto.NormalizeEngine(st.Driver) {
	case agentproto.EngineCodex:
		a.applyCodexBinaryState(st)
		return true
	case agentproto.EngineAntigravity:
		a.applyAntigravityBinaryState(st)
		return true
	default:
		if st.Driver != "" {
			a.applyExternalCLIBinaryState(st)
			return true
		}
	}
	return false
}

func (a *app) applyAgentIndex(snap agentproto.IndexSnapshot) {
	prevSelected := a.agent.sidebarSearch.selectedProjectID
	a.agent.index = snap
	a.settings.archiveCache.valid = false
	if len(snap.Profiles) > 0 {
		a.agent.profiles = snap.Profiles
	}
	if a.agent.sidebarSearch.selectedProjectID != "" {
		if _, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); !ok {
			a.agent.sidebarSearch.selectedProjectID = ""
			a.agent.sidebarSearch.selectedProjectAuto = false
		}
	}
	if a.agent.sidebarSearch.selectedProjectID == "" || a.agent.sidebarSearch.selectedProjectAuto {
		if defProj, ok := a.agentDefaultProject(); ok {
			a.agent.sidebarSearch.selectedProjectID = defProj.ID
			lastID := a.rememberedNewSessionProjectID()
			a.agent.sidebarSearch.selectedProjectAuto = !(lastID != "" && defProj.ID == lastID)
		}
	}
	if cur := a.agent.sidebarSearch.selectedProjectID; cur != "" && cur != prevSelected && !a.agent.sidebarSearch.selectedProjectAuto {
		if sid, _ := splitServerEntityID(cur); sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	}
	for _, pv := range a.agent.panes {
		if pv != nil && pv.targetProjectID != "" {
			if _, ok := a.agentFindProject(pv.targetProjectID); !ok {
				pv.targetProjectID = ""
			}
		}
	}
	for pid := range a.agent.sidebarSearch.projectFilterIDs {
		if _, ok := a.agentFindProject(pid); !ok {
			delete(a.agent.sidebarSearch.projectFilterIDs, pid)
		}
	}
	for _, sess := range snap.Sessions {
		sv := a.agent.ensureSessionView(sess.ID)
		sv.status = sess.Status
		prevOrc := sv.orchestrator
		sv.orchestrator = sess.Schedulers.Orchestrator.Clone()
		if sv.orchestrator != nil && prevOrc != nil &&
			strings.EqualFold(sv.orchestrator.Phase, prevOrc.Phase) &&
			len(prevOrc.ActivePlan) > len(sv.orchestrator.ActivePlan) &&
			strings.HasPrefix(prevOrc.ActivePlan, sv.orchestrator.ActivePlan) {
			sv.orchestrator.ActivePlan = prevOrc.ActivePlan
		}
		if sv.orchestrator == nil || !sv.orchestrator.Enabled || !strings.EqualFold(sv.orchestrator.Phase, "execute") {
			sv.schedUI.orchestratorSoftGateNotice = ""
		}
		if sess.Schedulers.Goal != nil {
			sv.goal = sess.Schedulers.Goal.Clone()
		} else {
			sv.goal = nil
		}
		if sess.Schedulers.Swarm != nil && strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) != "" && sv.schedUI.swarmBoard == nil && a.hasAttachedServerForSession(sess.ID) {
			a.requestSwarmBoardDeltaOnce(sess.ID, sess.Schedulers.Swarm.SwarmID, 0)
		}
		if sess.Status != "" && !sess.HasActiveWork() {
			sv.workingNotified = false
			a.clearActivityIfPresent(agentWorkingActivityID(sess.ID))
		}
		if sess.Status != "" && sess.Status != "running" {
			sv.compacting = false
			clearAgentSessionRetry(sv)
			// The backend no longer considers this session running, so any
			// in-flight items belong to a turn that ended without a
			// turn_completed event (for example a server restart mid-turn).
			finalizeAgentStaleTurnItemsForSession(sv, sess)
		}
		if sess.LastError != "" {
			sv.setTurnError(sess.LastError, sv.turnErrorResetAt, sess.LastErrorActionURL)
		} else if a.agent.attached[sess.ID] && !sv.hydration.hydrateError && (sess.Status == "running" || sess.Status == "idle") {
			sv.clearTurnError()
		}
	}
	a.pruneWorkspaceNavHistory()
	if a.agent.paletteNav.navIndex < 0 {
		a.recordWorkspaceNav()
	}
	a.markVisibleActiveSessionRead()
	a.maybeApplyUpdateWhenIdle()
	a.maybeAdvanceServerUpdate()
	a.flushPendingSessionDeepLink()
	a.syncMobileLiveActivity()
}

func (a *app) activeSidebarSessionID(wl *workspaceLayout) string {
	if wl == nil {
		wl = a.ensureLayout()
	}
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return ""
	}
	if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
		return blk.SessionID
	}
	if blk.AgentSessionID != "" {
		return blk.AgentSessionID
	}
	if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
		return chatBlk.SessionID
	}
	return ""
}

func (a *app) isActiveSessionVisibleForAutoRead() bool {
	if a == nil || a.backgrounded || a.winLifecycle.windowMinimized || a.isMobileInBackground() {
		return false
	}
	if a.subsystems.screensaver.open || a.subsystems.onboarding.open || a.settings.inWindowOpen || a.usage.open {
		return false
	}
	if a.usesPhoneSessionRoot() && a.compactNavA.phoneOnSessionList {
		return false
	}
	if a.compactNavA.compactWorkspace && a.compactNavA.compactSidebarOpen {
		return false
	}
	rd := a.remoteDesktopState()
	hasDedicatedRDWin := a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed()
	inSettingsRDWin := rd.connMeta.openInSettings && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	if rd.open && !hasDedicatedRDWin && !inSettingsRDWin && rd.connMeta.embeddedRPBlockID == "" {
		return false
	}
	if a.isDesktopPlatform() {
		if a.winLifecycle.windowUnfocused {
			return false
		}
		if a.win != nil && !a.win.IsDestroyed() && mygo.FocusedWindow() != a.win {
			return false
		}
		if a.winLifecycle.runtimeReady && (a.win == nil || a.win.IsDestroyed()) {
			return false
		}
	}
	return true
}

func (a *app) markVisibleActiveSessionRead() {
	if !a.isActiveSessionVisibleForAutoRead() {
		return
	}
	activeID := a.activeSidebarSessionID(nil)
	if activeID == "" {
		return
	}
	if a.agent.sidebarShelves.keepActiveUnreadSessionID != "" && activeID != a.agent.sidebarShelves.keepActiveUnreadSessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	if activeID == a.agent.sidebarShelves.keepActiveUnreadSessionID {
		return
	}
	if sess, ok := a.agentFindSession(activeID); ok && sess.HasUnread && !sess.HasActiveWork() {
		a.agentMarkSessionRead(activeID)
	}
}

func (a *app) pruneStaleBlockSessions() {
	wl := a.ensureLayout()
	var staleTermSessions []string
	for _, blk := range wl.Blocks {
		if blk == nil {
			continue
		}
		if blk.Kind == blockKindTerminal && blk.AgentSessionID != "" {
			if _, ok := a.agentFindSession(blk.AgentSessionID); !ok {
				if !slices.Contains(staleTermSessions, blk.AgentSessionID) {
					staleTermSessions = append(staleTermSessions, blk.AgentSessionID)
				}
			}
		}
	}
	for k, stash := range a.term.sessionLayouts {
		a.pruneParkedSideChatPanes(k, stash)
		if sid, ok := strings.CutPrefix(k, "sess:"); ok && sid != "" {
			if _, exists := a.agentFindSession(sid); !exists {
				if !slices.Contains(staleTermSessions, sid) {
					staleTermSessions = append(staleTermSessions, sid)
				}
			}
		}
	}
	for _, sid := range staleTermSessions {
		a.closeTerminalsForSession(sid)
	}
	a.pruneStaleRightPanelSideChats()
	for _, blk := range wl.Blocks {
		if blk != nil && a.pruneSideChatTabs(blk) {
			a.closeSideChatPaneBlock(blk)
			continue
		}
		a.clearStaleChatBlockSession(blk)
	}
}

func (a *app) clearStaleChatBlockSession(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindAgentChat || blk.SessionID == "" {
		return
	}
	if _, ok := a.agentFindSession(blk.SessionID); ok {
		return
	}
	prevSessionID := blk.SessionID
	if pv := a.agent.panes[blk.ID]; pv != nil {
		prevSV := a.agent.ensureSessionView(prevSessionID)
		applyAgentPaneDraftToSession(prevSV, pv)
		a.savePersistedPaneDraft(blk, pv, "")
	}
	blk.SessionID = ""
	if pv := a.agent.panes[blk.ID]; pv != nil {
		pv.clearDraftAll()
		// The pane is a draft again; let the next render restore the
		// project's remembered selection instead of keeping the stale
		// binding that would skip the restore.
		pv.composerSelProject = ""
		projID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.restorePersistedUnboundDraftToPane(projID, pv)
	}
}

// codexUnbindSessionPanes turns every chat pane showing sessionID back into a
// fresh draft for that session's project, so settling a session returns the
// content area to the New Session screen. Split panes parked with the session
// stay recoverable when it is reopened.
func (a *app) agentUnbindSessionPanes(sessionID string) {
	if sessionID == "" {
		return
	}
	projectID := ""
	if sess, ok := a.agentFindSession(sessionID); ok {
		projectID = sess.ProjectID
	}
	wl := a.ensureLayout()
	var targets []*UIBlock
	for _, blk := range wl.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			targets = append(targets, blk)
		}
	}
	for _, blk := range targets {
		a.switchChatBlockToDraft(blk, projectID)
	}
}

func (a *app) switchBlockSession(blk *UIBlock, sessionID string) {
	a.switchBlockSessionWithDraftProject(blk, sessionID, "")
}

func (a *app) switchChatBlockToDraft(blk *UIBlock, draftProjectID string) {
	a.switchBlockSessionWithDraftProject(blk, "", draftProjectID)
}

func (a *app) switchBlockSessionWithDraftProject(blk *UIBlock, sessionID, draftProjectID string) {
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	pv := a.agent.ensurePaneView(blk.ID)
	prevSessionID := blk.SessionID
	prevOwnerKey := a.chatBlockOwnerKey(blk, prevSessionID, "")
	nextOwnerKey := a.chatBlockOwnerKey(blk, sessionID, draftProjectID)
	isCompanion := a.isCompanionBlock(blk)
	if !isCompanion && sessionID != "" {
		if s, ok := a.agentFindSession(sessionID); ok && s.IsHiddenChild() {
			isCompanion = true
		}
	}

	if blk.SessionID != sessionID && a.agentVoiceIsActive(blk.ID) {
		a.agentCancelVoiceRecord(blk.ID)
		a.agentCancelVoiceDictation(blk.ID)
	}
	if blk.SessionID != "" && blk.SessionID != sessionID {
		prevSV := a.agent.ensureSessionView(blk.SessionID)
		applyAgentPaneDraftToSession(prevSV, pv)
		a.savePersistedPaneDraft(blk, pv, "")
	} else if blk.SessionID == "" && !pv.creating.creatingSession {
		prevProjID := a.agentDraftProjectIDForPane(blk, pv, "")
		a.savePersistedPaneDraft(blk, pv, prevProjID)
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
			a.stashSessionPanesForChatBlock(win, blk, prevSessionID, prevOwnerKey)
		}
	}
	if prevSessionID != sessionID && !slices.Contains(blk.SideChatTabs, sessionID) {
		blk.SideChatTabs = nil
	}
	if a.agent.sidebarShelves.keepActiveUnreadSessionID != "" && a.agent.sidebarShelves.keepActiveUnreadSessionID != sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	blk.SessionID = sessionID
	if sessionID != "" {
		sid, _ := splitServerEntityID(sessionID)
		blk.ServerID = sid
		if sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	} else if draftProjectID != "" {
		sid, _ := splitServerEntityID(draftProjectID)
		blk.ServerID = sid
		if sid != localServerID {
			a.ensureModelCatalogsForServerAsync(sid)
		}
	}
	if sessionID == "" {
		if prevOwnerKey != nextOwnerKey || prevSessionID != sessionID || (draftProjectID != "" && pv.targetProjectID != draftProjectID) {
			pv.pickerUI.modelPickerScope = ""
			pv.pickerUI.modelPickerFavOnly = false
			pv.pickerUI.modelPickerExpanded = false
			pv.pickerUI.modelPickerQuery = ""
		}
		if draftProjectID != "" {
			pv.targetProjectID = draftProjectID
		}
		a.saveComposerSelectionIfChanged(pv)
		pv.composerSelProject = ""
		pv.resetComposerTransientState()
		pv.clearDraftAll()
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scrollAnchor.disclosureAnimating = false
		pv.scroll.Y = math.MaxFloat32
		targetProjID := a.agentDraftProjectIDForPane(blk, pv, draftProjectID)
		a.restorePersistedUnboundDraftToPane(targetProjID, pv)
		if !isCompanion && prevOwnerKey != nextOwnerKey {
			if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
				a.restoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
			}
		}
		return
	}
	if prevSessionID == "" {
		a.saveComposerSelectionIfChanged(pv)
	}
	pv.composerSelProject = ""
	if prevSessionID != sessionID || pv.scrollAnchor.lastSessionID != sessionID {
		pv.pickerUI.modelPickerScope = ""
		pv.pickerUI.modelPickerFavOnly = false
		pv.pickerUI.modelPickerExpanded = false
		pv.pickerUI.modelPickerQuery = ""
		sv := a.agent.ensureSessionView(sessionID)
		pv.scrollAnchor.lastDisclosureSeq = sv.disclosures.disclosureExpandSeq
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scrollAnchor.disclosureAnimating = false
		pv.resetComposerTransientState()
		if !sv.savedPane.hasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessionID, sv)
		}
		if sv.savedPane.hasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		} else {
			pv.clearDraftAll()
			pv.creating.pinnedBottom = true
			pv.scroll.Y = math.MaxFloat32
		}
		sessKey := agentchat.SessionDraftKey(sessionID)
		pv.citations.draftRestoredKey = sessKey
		pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(sessKey, pv)
	}
	if !isCompanion && prevOwnerKey != nextOwnerKey {
		if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
			a.restoreSessionPanesForChatBlock(win, blk, nextOwnerKey)
		}
	}
}
