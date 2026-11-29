package main

import (
	shellui "kong/internal/ui/shell"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"strings"
	"time"
)

func newAgentSessionView() *agentSessionView {
	return &agentSessionView{
		itemByID:        make(map[string]*agentRenderItem),
		itemByTurnAndID: make(map[string]*agentRenderItem),
		turnStatus:      make(map[string]string),
		disclosures: agentSessionDisclosureState{
			expandedThoughts:   make(map[string]bool),
			expandedTools:      make(map[string]bool),
			expandedToolFull:   make(map[string]bool),
			toolCompactHeights: make(map[string]float32),
			toolScrolls:        make(map[string]*ui.ScrollState),
			toolNavOpen:        make(map[string]*bool),
			toolSectionOffsets: make(map[string][]float32),
			turnStartedAtMs:    make(map[string]int64),
			turnDurationMs:     make(map[string]int64),
			turnCompletedAtMs:  make(map[string]int64),
		},
	}
}

func (s *agentFrontendState) ensureSessionView(sessionID string) *agentSessionView {
	sv := s.sessions[sessionID]
	if sv == nil {
		sv = newAgentSessionView()
		s.sessions[sessionID] = sv
	}
	return sv
}

func agentTurnItemMapKey(turnID, itemID string) string {
	if itemID == "" {
		return ""
	}
	if turnID == "" {
		return ":" + itemID
	}
	return turnID + "\x00" + itemID
}

func agentItemKey(it *agentRenderItem) string {
	if it == nil {
		return ""
	}
	if it.uiKey != "" {
		return it.uiKey
	}
	if it.ID != "" {
		it.uiKey = it.ID
	}
	return it.uiKey
}

func (sv *agentSessionView) indexRenderItem(it *agentRenderItem) {
	if sv == nil || it == nil {
		return
	}
	if it.ID == "" {
		_ = agentItemKey(it)
		return
	}
	if sv.itemByID == nil {
		sv.itemByID = make(map[string]*agentRenderItem)
	}
	if sv.itemByTurnAndID == nil {
		sv.itemByTurnAndID = make(map[string]*agentRenderItem)
	}
	if it.uiKey == "" {
		if existing := sv.itemByID[it.ID]; existing != nil && existing != it &&
			existing.TurnID != "" && it.TurnID != "" && existing.TurnID != it.TurnID {
			it.uiKey = it.TurnID + ":" + it.ID
		} else {
			it.uiKey = it.ID
		}
	}
	sv.itemByID[it.ID] = it
	if it.TurnID != "" {
		sv.itemByTurnAndID[agentTurnItemMapKey(it.TurnID, it.ID)] = it
	}
	sv.itemByTurnAndID[agentTurnItemMapKey("", it.ID)] = it
}

func (sv *agentSessionView) unindexRenderItemID(turnID, itemID string) {
	if sv == nil || itemID == "" {
		return
	}
	if sv.itemByID != nil {
		delete(sv.itemByID, itemID)
	}
	if sv.itemByTurnAndID != nil {
		if turnID != "" {
			delete(sv.itemByTurnAndID, agentTurnItemMapKey(turnID, itemID))
		}
		delete(sv.itemByTurnAndID, agentTurnItemMapKey("", itemID))
	}
}

func (sv *agentSessionView) lookupRenderItem(turnID, itemID string) *agentRenderItem {
	if sv == nil || itemID == "" {
		return nil
	}
	if sv.itemByTurnAndID != nil {
		if turnID != "" {
			if hit := sv.itemByTurnAndID[agentTurnItemMapKey(turnID, itemID)]; hit != nil {
				return hit
			}
			// Fall back to an item without a TurnID (e.g. optimistic item before turn_started).
			if unscoped := sv.itemByTurnAndID[agentTurnItemMapKey("", itemID)]; unscoped != nil && (unscoped.TurnID == "" || unscoped.TurnID == turnID) {
				return unscoped
			}
		} else if hit := sv.itemByTurnAndID[agentTurnItemMapKey("", itemID)]; hit != nil {
			return hit
		}
	}
	if sv.itemByID != nil {
		if hit := sv.itemByID[itemID]; hit != nil && (turnID == "" || hit.TurnID == "" || hit.TurnID == turnID) {
			return hit
		}
	}
	return nil
}

func (sv *agentSessionView) isToolExpanded(it *agentRenderItem) bool {
	if sv == nil || it == nil || len(sv.disclosures.expandedTools) == 0 {
		return false
	}
	if k := agentItemKey(it); k != "" && sv.disclosures.expandedTools[k] {
		return true
	}
	return it.ID != "" && sv.disclosures.expandedTools[it.ID]
}

func (sv *agentSessionView) setToolExpanded(it *agentRenderItem, expanded bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.disclosures.expandedTools == nil {
		sv.disclosures.expandedTools = make(map[string]bool)
	}
	if k := agentItemKey(it); k != "" {
		sv.disclosures.expandedTools[k] = expanded
	}
	if it.ID != "" {
		sv.disclosures.expandedTools[it.ID] = expanded
	}
}

func (sv *agentSessionView) isToolFullExpanded(it *agentRenderItem) bool {
	if sv == nil || it == nil || len(sv.disclosures.expandedToolFull) == 0 {
		return false
	}
	if k := agentItemKey(it); k != "" && sv.disclosures.expandedToolFull[k] {
		return true
	}
	return it.ID != "" && sv.disclosures.expandedToolFull[it.ID]
}

func (sv *agentSessionView) setToolFullExpanded(it *agentRenderItem, full bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.disclosures.expandedToolFull == nil {
		sv.disclosures.expandedToolFull = make(map[string]bool)
	}
	k := agentItemKey(it)
	if full {
		if k != "" {
			sv.disclosures.expandedToolFull[k] = true
		}
		if it.ID != "" {
			sv.disclosures.expandedToolFull[it.ID] = true
		}
	} else {
		if k != "" {
			delete(sv.disclosures.expandedToolFull, k)
		}
		if it.ID != "" {
			delete(sv.disclosures.expandedToolFull, it.ID)
		}
	}
}

func (sv *agentSessionView) toolScrollState(itemID string) *ui.ScrollState {
	if sv.disclosures.toolScrolls == nil {
		sv.disclosures.toolScrolls = make(map[string]*ui.ScrollState)
	}
	st := sv.disclosures.toolScrolls[itemID]
	if st == nil {
		st = &ui.ScrollState{}
		sv.disclosures.toolScrolls[itemID] = st
	}
	return st
}

func (sv *agentSessionView) toolNavOpenPtr(navKey string) *bool {
	if sv.disclosures.toolNavOpen == nil {
		sv.disclosures.toolNavOpen = make(map[string]*bool)
	}
	ptr := sv.disclosures.toolNavOpen[navKey]
	if ptr == nil {
		b := false
		ptr = &b
		sv.disclosures.toolNavOpen[navKey] = ptr
	}
	return ptr
}

func (sv *agentSessionView) toggleToolNav(navKey string) {
	ptr := sv.toolNavOpenPtr(navKey)
	next := !*ptr
	if next {
		for _, other := range sv.disclosures.toolNavOpen {
			if other != nil {
				*other = false
			}
		}
	}
	*ptr = next
}

func (sv *agentSessionView) closeToolNavsForItem(itemID string) {
	prefix := itemID + ":"
	for k, ptr := range sv.disclosures.toolNavOpen {
		if strings.HasPrefix(k, prefix) && ptr != nil {
			*ptr = false
		}
	}
	delete(sv.disclosures.toolSectionOffsets, itemID)
}

func (sv *agentSessionView) setToolSectionOffsets(itemID string, offsets []float32) {
	if sv.disclosures.toolSectionOffsets == nil {
		sv.disclosures.toolSectionOffsets = make(map[string][]float32)
	}
	cp := make([]float32, len(offsets))
	copy(cp, offsets)
	sv.disclosures.toolSectionOffsets[itemID] = cp
}

func (sv *agentSessionView) getToolSectionOffset(itemID string, idx int) float32 {
	if sv.disclosures.toolSectionOffsets == nil {
		return 0
	}
	offs := sv.disclosures.toolSectionOffsets[itemID]
	if idx < 0 || idx >= len(offs) || offs[idx] < 0 {
		return 0
	}
	return offs[idx]
}

func (s *agentFrontendState) ensurePaneView(blockID string) *agentPaneView {
	pv := s.panes[blockID]
	if pv == nil {
		pv = &agentPaneView{
			creating: paneCreatingSessionState{
				pinnedBottom: true,
			},
		}
		s.panes[blockID] = pv
	}
	return pv
}

func (a *app) agentUserProjects() []agentproto.Project {
	out := make([]agentproto.Project, len(a.agent.index.Projects))
	copy(out, a.agent.index.Projects)
	return out
}

func (a *app) ensureAgentLookupMaps() {
	if a == nil {
		return
	}
	sessions := a.agent.index.Sessions
	projects := a.agent.index.Projects
	sFirst, sLast := "", ""
	if len(sessions) > 0 {
		sFirst = sessions[0].ID
		sLast = sessions[len(sessions)-1].ID
	}
	pFirst, pLast := "", ""
	if len(projects) > 0 {
		pFirst = projects[0].ID
		pLast = projects[len(projects)-1].ID
	}
	if a.agent.statCaches.sessionIdxByID != nil &&
		a.agent.statCaches.projectIdxByID != nil &&
		a.agent.statCaches.lookupRev == a.agent.index.Revision &&
		a.agent.statCaches.lookupSessLen == len(sessions) &&
		a.agent.statCaches.lookupProjLen == len(projects) &&
		a.agent.statCaches.lookupSessFirstID == sFirst &&
		a.agent.statCaches.lookupSessLastID == sLast &&
		a.agent.statCaches.lookupProjFirstID == pFirst &&
		a.agent.statCaches.lookupProjLastID == pLast {
		return
	}
	if a.agent.statCaches.sessionIdxByID == nil {
		a.agent.statCaches.sessionIdxByID = make(map[string]int, len(sessions))
	} else {
		clear(a.agent.statCaches.sessionIdxByID)
	}
	for i := range sessions {
		a.agent.statCaches.sessionIdxByID[sessions[i].ID] = i
	}
	if a.agent.statCaches.projectIdxByID == nil {
		a.agent.statCaches.projectIdxByID = make(map[string]int, len(projects))
	} else {
		clear(a.agent.statCaches.projectIdxByID)
	}
	for i := range projects {
		a.agent.statCaches.projectIdxByID[projects[i].ID] = i
	}
	a.agent.statCaches.lookupRev = a.agent.index.Revision
	a.agent.statCaches.lookupSessLen = len(sessions)
	a.agent.statCaches.lookupProjLen = len(projects)
	a.agent.statCaches.lookupSessFirstID = sFirst
	a.agent.statCaches.lookupSessLastID = sLast
	a.agent.statCaches.lookupProjFirstID = pFirst
	a.agent.statCaches.lookupProjLastID = pLast
}

func (a *app) agentFindProject(projectID string) (agentproto.Project, bool) {
	if projectID == "" {
		return agentproto.Project{}, false
	}
	a.ensureAgentLookupMaps()
	if idx, ok := a.agent.statCaches.projectIdxByID[projectID]; ok && idx >= 0 && idx < len(a.agent.index.Projects) && a.agent.index.Projects[idx].ID == projectID {
		return a.agent.index.Projects[idx], true
	}
	for _, p := range a.agent.index.Projects {
		if p.ID == projectID {
			return p, true
		}
	}
	return agentproto.Project{}, false
}

func (a *app) agentFindSession(sessionID string) (agentproto.Session, bool) {
	if sessionID == "" {
		return agentproto.Session{}, false
	}
	a.ensureAgentLookupMaps()
	if idx, ok := a.agent.statCaches.sessionIdxByID[sessionID]; ok && idx >= 0 && idx < len(a.agent.index.Sessions) && a.agent.index.Sessions[idx].ID == sessionID {
		return a.agent.index.Sessions[idx], true
	}
	for _, s := range a.agent.index.Sessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentproto.Session{}, false
}

func (a *app) setAgentSessionStatus(sessionID, status, lastError string) {
	if sessionID == "" || status == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	visibleActive := a.isActiveSessionVisibleForAutoRead() && a.activeSidebarSessionID(nil) == sessionID
	hasPendingBg := false
	updateStatus := func(sessions []agentproto.Session, track bool) {
		for i := range sessions {
			if sessions[i].ID != sessionID {
				continue
			}
			s := &sessions[i]
			wasRunning := s.Status == "running"
			s.Status = status
			s.LastError = lastError
			if status == "running" {
				if s.TurnStartedAt == nil {
					t := nowMs
					s.TurnStartedAt = &t
				}
				s.SettledAt = nil
				s.HasUnread = false
			} else {
				pendingBg := status == "idle" && (s.BackgroundTaskCount > 0 || s.BackgroundWakeupPending)
				if track {
					hasPendingBg = pendingBg
				}
				if !pendingBg {
					s.TurnStartedAt = nil
				}
				if status == "interrupted" || visibleActive || pendingBg {
					s.HasUnread = false
				} else if (wasRunning || status == "error") && !s.IsHiddenChild() {
					s.HasUnread = true
				}
			}
			break
		}
	}
	updateStatus(a.agent.index.Sessions, true)
	if (status == "running" || status == "interrupted") && a.agent.sidebarShelves.keepActiveUnreadSessionID == sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	a.gw.mu.Lock()
	if ownerSID == localServerID {
		updateStatus(a.gw.localAgentIndex.Sessions, false)
	} else if st := a.gw.nodes[ownerSID]; st != nil {
		updateStatus(st.agentIndex.Sessions, false)
	}
	a.gw.mu.Unlock()
	if ownerSID == localServerID {
		a.syncLocalServerActiveTurnsFromIndex()
	}
	if status != "running" && !hasPendingBg {
		if sv := a.agent.sessions[sessionID]; sv != nil {
			sv.workingNotified = false
		}
		a.shell().ClearActivityIfPresent(shellui.AgentWorkingActivityID(sessionID))
		a.shell().MaybeApplyUpdateWhenIdle()
		if ownerSID == localServerID {
			a.shell().MaybeAdvanceServerUpdate()
		}
	}
	a.mobileRuntime().SyncLiveActivity()
}

// mutateAgentIndexSession applies fn to the matching session across both the
// merged agent index and the owning host's backing index snapshot so concurrent
// rebuildMergedAgentIndex calls from other hosts cannot clobber local updates.
func (a *app) mutateAgentIndexSession(sessionID string, fn func(s *agentproto.Session) bool) bool {
	if a == nil || sessionID == "" || fn == nil {
		return false
	}
	update := func(sessions []agentproto.Session) bool {
		for i := range sessions {
			if sessions[i].ID == sessionID {
				return fn(&sessions[i])
			}
		}
		return false
	}
	changed := update(a.agent.index.Sessions)
	ownerSID, _ := splitServerEntityID(sessionID)
	a.gw.mu.Lock()
	if ownerSID == localServerID {
		update(a.gw.localAgentIndex.Sessions)
	} else if st := a.gw.nodes[ownerSID]; st != nil {
		update(st.agentIndex.Sessions)
	}
	a.gw.mu.Unlock()
	return changed
}

// setAgentSessionBackgroundState updates both the merged agent index and the
// owning host's backing index snapshot so a concurrent rebuildMergedAgentIndex
// triggered by another host cannot clobber background task counts from turn_completed.
func (a *app) setAgentSessionBackgroundState(sessionID string, count int, wakeupPending bool) {
	a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
		s.BackgroundTaskCount = count
		s.BackgroundWakeupPending = wakeupPending
		if (count > 0 || wakeupPending) && s.Status == "idle" {
			s.Status = "running"
		}
		return true
	})
	if ownerSID, _ := splitServerEntityID(sessionID); ownerSID == localServerID {
		a.syncLocalServerActiveTurnsFromIndex()
		if count == 0 && !wakeupPending {
			a.shell().MaybeAdvanceServerUpdate()
		}
	}
}

// reconcileAgentSessionRuntimeStatus aligns the merged and backing host index
// entries with an authoritative attach/hydrate session snapshot so sidebar and
// composer active-work indicators never stay stuck on stale running state.
func equalAgentTurnStall(a, b *agentproto.SessionStallState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (a *app) reconcileAgentSessionRuntimeStatus(sessionID string, authoritative agentproto.Session) bool {
	if sessionID == "" || authoritative.Status == "" {
		return false
	}
	changed := false
	wasActive := false
	update := func(sessions []agentproto.Session, track bool) {
		for i := range sessions {
			if sessions[i].ID != sessionID {
				continue
			}
			s := &sessions[i]
			if track {
				wasActive = s.HasActiveWork()
			}
			if s.Status != authoritative.Status {
				s.Status = authoritative.Status
				changed = true
			}
			if s.LastError != authoritative.LastError {
				s.LastError = authoritative.LastError
				changed = true
			}
			if s.LastErrorActionURL != authoritative.LastErrorActionURL {
				s.LastErrorActionURL = authoritative.LastErrorActionURL
				changed = true
			}
			if s.BackgroundTaskCount != authoritative.BackgroundTaskCount {
				s.BackgroundTaskCount = authoritative.BackgroundTaskCount
				changed = true
			}
			if s.BackgroundWakeupPending != authoritative.BackgroundWakeupPending {
				s.BackgroundWakeupPending = authoritative.BackgroundWakeupPending
				changed = true
			}
			if s.BackgroundTaskStalledSinceMs != authoritative.BackgroundTaskStalledSinceMs {
				s.BackgroundTaskStalledSinceMs = authoritative.BackgroundTaskStalledSinceMs
				changed = true
			}
			if !equalAgentTurnStall(s.TurnStall, authoritative.TurnStall) {
				if authoritative.TurnStall == nil {
					s.TurnStall = nil
				} else {
					cp := *authoritative.TurnStall
					s.TurnStall = &cp
				}
				changed = true
			}
			if s.PendingCount != authoritative.PendingCount {
				s.PendingCount = authoritative.PendingCount
				changed = true
			}
			if (authoritative.PendingApprovalCount > 0 || authoritative.PendingCount == 0) && s.PendingApprovalCount != authoritative.PendingApprovalCount {
				s.PendingApprovalCount = authoritative.PendingApprovalCount
				changed = true
			}
			if !authoritative.HasActiveWork() {
				if s.TurnStartedAt != nil {
					s.TurnStartedAt = nil
					changed = true
				}
			} else if authoritative.TurnStartedAt != nil {
				if s.TurnStartedAt == nil || *s.TurnStartedAt != *authoritative.TurnStartedAt {
					ts := *authoritative.TurnStartedAt
					s.TurnStartedAt = &ts
					changed = true
				}
			}
			break
		}
	}
	update(a.agent.index.Sessions, true)
	ownerSID, _ := splitServerEntityID(sessionID)
	a.gw.mu.Lock()
	if ownerSID == localServerID {
		update(a.gw.localAgentIndex.Sessions, false)
	} else if st := a.gw.nodes[ownerSID]; st != nil {
		update(st.agentIndex.Sessions, false)
	}
	a.gw.mu.Unlock()
	if ownerSID == localServerID {
		a.syncLocalServerActiveTurnsFromIndex()
	}
	if wasActive && !authoritative.HasActiveWork() {
		if sv := a.agent.sessions[sessionID]; sv != nil {
			sv.workingNotified = false
		}
		a.shell().ClearActivityIfPresent(shellui.AgentWorkingActivityID(sessionID))
		a.shell().MaybeApplyUpdateWhenIdle()
		if ownerSID == localServerID {
			a.shell().MaybeAdvanceServerUpdate()
		}
		a.mobileRuntime().SyncLiveActivity()
	}
	return changed
}

func (a *app) onAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch bool) {
	a.reconcileAgentServerConnected(bootIndex, sameEpoch, true)
}

func (a *app) reconcileAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch, refreshRuntimes bool) {
	a.recordLocalAgentIndex(bootIndex)
	for _, sess := range bootIndex.Sessions {
		if sess.HasActiveWork() {
			sv := a.agent.ensureSessionView(sess.ID)
			sv.workingNotified = true
		}
	}
	// Clear the entire attach set because reconnect establishes a fresh ingress
	// WebSocket where both local agentSubs and peerHub remoteSubs start empty.
	clear(a.agent.attached)
	clear(a.agent.statCaches.skillsLoading)
	clear(a.agent.reqInFlight)
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		sv.stopDetachTimer()
		sv.hydration.attachOp++
		sv.hydration.attachInFlight = false
		sv.hydration.hydrating = false
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			if sameEpoch && sv.hydration.hydrated {
				sv.hydration.needsHydrate = len(sv.hydration.repairTurns) > 0
			} else {
				sv.lastSeq = 0
				if sv.hydration.hydrated {
					sv.hydration.needsHydrate = true
				}
			}
		}
	}
	if refreshRuntimes {
		a.refreshCodexStatusAsync()
		a.refreshClaudeStatusAsync()
		a.refreshAntigravityStatusAsync()
		a.refreshIntegrationsRuntimesAsync()
		a.refreshAgentExperimentalStatusAsync()
		a.refreshAgentArchivePolicyAsync()
		a.ensureModelCatalogsForOpenPanes()
	}
	a.syncAgentAttachments()
	if !sameEpoch {
		a.agentAutoContinueRestartedSessions(localServerID)
	}
	a.invalidateAllWindows()
	// The index is now available, so a server update held back during the
	// cold-start window can be evaluated against real session state.
	a.shell().MaybeAdvanceServerUpdate()
}

func (a *app) onAgentServerDisconnected() {
	a.agent.indexLoaded = false
	clear(a.agent.attached)
	clear(a.agent.statCaches.skillsLoading)
	clear(a.agent.reqInFlight)
	a.clearAgentPendingOps()
	a.clearAgentActionNotices()
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		sv.stopDetachTimer()
		sv.hydration.attachOp++
		sv.hydration.attachInFlight = false
		sv.hydration.hydrating = false
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			if sv.hydration.hydrated {
				sv.hydration.needsHydrate = true
			}
		}
	}
	a.resetInFlightAgentTurnState()
	a.agent.providerStat.daemon.Running = false
	a.agent.providerStat.antigravity.Running = false
}
