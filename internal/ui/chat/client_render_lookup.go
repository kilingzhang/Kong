package chat

import (
	"github.com/egoist/mygo/ui"
	"iter"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"slices"
	"strings"
	"time"
)

func NewAgentSessionView() *SessionView {
	return &SessionView{
		SessionCore: agentchat.SessionCore{
			ItemByID:        make(map[string]*AgentRenderItem),
			ItemByTurnAndID: make(map[string]*AgentRenderItem),
			TurnStatus:      make(map[string]string),
			Disclosures: agentchat.SessionDisclosureCore{
				ExpandedThoughts:   make(map[string]bool),
				ExpandedTools:      make(map[string]bool),
				ExpandedToolFull:   make(map[string]bool),
				ToolCompactHeights: make(map[string]float32),
				ToolNavOpen:        make(map[string]*bool),
				ToolSectionOffsets: make(map[string][]float32),
				TurnStartedAtMs:    make(map[string]int64),
				TurnDurationMs:     make(map[string]int64),
				TurnCompletedAtMs:  make(map[string]int64),
			},
		},
		ToolScrolls: make(map[string]*ui.ScrollState),
	}
}

func (s *FrontendState) EnsureSessionView(sessionID string) *SessionView {
	sv := s.Sessions[sessionID]
	if sv == nil {
		sv = NewAgentSessionView()
		s.Sessions[sessionID] = sv
	}
	return sv
}

func (sv *SessionView) isToolExpanded(it *AgentRenderItem) bool {
	if sv == nil || it == nil || len(sv.Disclosures.ExpandedTools) == 0 {
		return false
	}
	if k := agentchat.ItemKey(it); k != "" && sv.Disclosures.ExpandedTools[k] {
		return true
	}
	return it.ID != "" && sv.Disclosures.ExpandedTools[it.ID]
}

func (sv *SessionView) setToolExpanded(it *AgentRenderItem, expanded bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.Disclosures.ExpandedTools == nil {
		sv.Disclosures.ExpandedTools = make(map[string]bool)
	}
	if k := agentchat.ItemKey(it); k != "" {
		sv.Disclosures.ExpandedTools[k] = expanded
	}
	if it.ID != "" {
		sv.Disclosures.ExpandedTools[it.ID] = expanded
	}
}

func (sv *SessionView) setToolFullExpanded(it *AgentRenderItem, full bool) {
	if sv == nil || it == nil {
		return
	}
	if sv.Disclosures.ExpandedToolFull == nil {
		sv.Disclosures.ExpandedToolFull = make(map[string]bool)
	}
	k := agentchat.ItemKey(it)
	if full {
		if k != "" {
			sv.Disclosures.ExpandedToolFull[k] = true
		}
		if it.ID != "" {
			sv.Disclosures.ExpandedToolFull[it.ID] = true
		}
	} else {
		if k != "" {
			delete(sv.Disclosures.ExpandedToolFull, k)
		}
		if it.ID != "" {
			delete(sv.Disclosures.ExpandedToolFull, it.ID)
		}
	}
}

func (sv *SessionView) ToolScrollState(itemID string) *ui.ScrollState {
	if sv.ToolScrolls == nil {
		sv.ToolScrolls = make(map[string]*ui.ScrollState)
	}
	st := sv.ToolScrolls[itemID]
	if st == nil {
		st = &ui.ScrollState{}
		sv.ToolScrolls[itemID] = st
	}
	return st
}

func (sv *SessionView) ToolNavOpenPtr(navKey string) *bool {
	if sv.Disclosures.ToolNavOpen == nil {
		sv.Disclosures.ToolNavOpen = make(map[string]*bool)
	}
	ptr := sv.Disclosures.ToolNavOpen[navKey]
	if ptr == nil {
		b := false
		ptr = &b
		sv.Disclosures.ToolNavOpen[navKey] = ptr
	}
	return ptr
}

func (sv *SessionView) ToggleToolNav(navKey string) {
	ptr := sv.ToolNavOpenPtr(navKey)
	next := !*ptr
	if next {
		for _, other := range sv.Disclosures.ToolNavOpen {
			if other != nil {
				*other = false
			}
		}
	}
	*ptr = next
}

func (sv *SessionView) CloseToolNavsForItem(itemID string) {
	prefix := itemID + ":"
	for k, ptr := range sv.Disclosures.ToolNavOpen {
		if strings.HasPrefix(k, prefix) && ptr != nil {
			*ptr = false
		}
	}
	delete(sv.Disclosures.ToolSectionOffsets, itemID)
}

func (sv *SessionView) SetToolSectionOffsets(itemID string, offsets []float32) {
	if sv.Disclosures.ToolSectionOffsets == nil {
		sv.Disclosures.ToolSectionOffsets = make(map[string][]float32)
	}
	cp := make([]float32, len(offsets))
	copy(cp, offsets)
	sv.Disclosures.ToolSectionOffsets[itemID] = cp
}

func (sv *SessionView) GetToolSectionOffset(itemID string, idx int) float32 {
	if sv.Disclosures.ToolSectionOffsets == nil {
		return 0
	}
	offs := sv.Disclosures.ToolSectionOffsets[itemID]
	if idx < 0 || idx >= len(offs) || offs[idx] < 0 {
		return 0
	}
	return offs[idx]
}

func (s *FrontendState) EnsurePaneView(blockID string) *PaneView {
	pv := s.Panes[blockID]
	if pv == nil {
		pv = &PaneView{
			Creating: paneCreatingSessionState{
				PinnedBottom: true,
			},
		}
		s.Panes[blockID] = pv
	}
	return pv
}

func (a *Controller) IndexMutationSeq() uint64 {
	if a == nil {
		return 0
	}
	return a.State.StatCaches.indexMutSeq
}

func (a *Controller) PendingRequestsRev() uint64 {
	if a == nil {
		return 0
	}
	return a.State.StatCaches.pendingReqSeq
}

func (a *Controller) GatewayStateRev() uint64 {
	if a == nil {
		return 0
	}
	return a.gwMgr.StateRev()
}

func sliceEdgeIDs[T any](items []T, idFn func(T) string) (string, string) {
	if len(items) == 0 {
		return "", ""
	}
	return idFn(items[0]), idFn(items[len(items)-1])
}

func (a *Controller) ensureIndexDerivedCache() *indexDerivedCache {
	if a == nil {
		return nil
	}
	projects := a.State.Index.Projects
	sessions := a.State.Index.Sessions
	archived := a.State.Index.ArchivedSessions
	pFirst, pLast := sliceEdgeIDs(projects, func(p agentproto.Project) string { return p.ID })
	sFirst, sLast := sliceEdgeIDs(sessions, func(s agentproto.Session) string { return s.ID })
	aFirst, aLast := sliceEdgeIDs(archived, func(s agentproto.Session) string { return s.ID })
	gwRev := a.gwMgr.StateRev()
	dc := &a.State.StatCaches.derived
	if dc.valid &&
		dc.indexRev == a.State.Index.Revision &&
		dc.mutSeq == a.State.StatCaches.indexMutSeq &&
		dc.gwStateRev == gwRev &&
		dc.projLen == len(projects) && dc.projFirstID == pFirst && dc.projLastID == pLast &&
		dc.sessLen == len(sessions) && dc.sessFirstID == sFirst && dc.sessLastID == sLast &&
		dc.archLen == len(archived) && dc.archFirstID == aFirst && dc.archLastID == aLast {
		return dc
	}

	// Lists and pickers leave out the folders of bots, and projects that only
	// their chats tell about because this app does not know their computer.
	// Bots' sessions stay in the index, and no list of sessions shows them.
	hiddenCreation := false
	unlisted := func(proj agentproto.Project) bool {
		if proj.IsCreation() && !a.creationEnabledForProject(proj.ID) {
			hiddenCreation = true
			return true
		}
		return proj.IsBotWorkspace() || proj.IsElsewhere()
	}
	userProjects := projects
	if slices.ContainsFunc(projects, unlisted) {
		userProjects = slices.DeleteFunc(slices.Clone(projects), unlisted)
	}
	hides := func(sess agentproto.Session) bool {
		return sess.IsHiddenBotSession() || sess.IsCreation() && !a.creationEnabledForProject(sess.ProjectID)
	}
	hidden := hiddenCreation || slices.ContainsFunc(sessions, hides) || slices.ContainsFunc(archived, hides)

	var visibleSessions, visibleArchived []agentproto.Session
	if hidden {
		visibleSessions = make([]agentproto.Session, 0, len(sessions))
		for _, sess := range sessions {
			if !a.hiddenSession(sess) {
				visibleSessions = append(visibleSessions, sess)
			}
		}
		visibleArchived = make([]agentproto.Session, 0, len(archived))
		for _, sess := range archived {
			if !a.hiddenSession(sess) {
				visibleArchived = append(visibleArchived, sess)
			}
		}
	}

	*dc = indexDerivedCache{
		valid:             true,
		indexRev:          a.State.Index.Revision,
		mutSeq:            a.State.StatCaches.indexMutSeq,
		gwStateRev:        gwRev,
		sessLen:           len(sessions),
		projLen:           len(projects),
		archLen:           len(archived),
		sessFirstID:       sFirst,
		sessLastID:        sLast,
		projFirstID:       pFirst,
		projLastID:        pLast,
		archFirstID:       aFirst,
		archLastID:        aLast,
		hasHiddenSessions: hidden,
		userProjects:      userProjects,
		visibleSessions:   visibleSessions,
		visibleArchived:   visibleArchived,
	}
	return dc
}

func (a *Controller) creationEnabledForProject(projectID string) bool {
	sid, _ := kit.SplitServerEntityID(projectID)
	nc, _ := a.gwMgr.NodeConfigFor(sid)
	return nc.CreationModeEnabled
}

func (a *Controller) AgentUserProjects() []agentproto.Project {
	dc := a.ensureIndexDerivedCache()
	if dc == nil {
		return nil
	}
	return dc.userProjects
}

// hiddenSession reports whether lists leave a session out: a bot's chat or its
// unmoved background work (which stay on the Bots side until the user moves a
// task into Sessions), and one of Creation Mode while the owning node has the
// feature off. History stays intact.
func (a *Controller) hiddenSession(sess agentproto.Session) bool {
	return sess.IsHiddenBotSession() || a.hiddenCreation(sess)
}

// hiddenCreation reports whether a session is one of Creation Mode while the
// owning node has the feature off.
func (a *Controller) hiddenCreation(sess agentproto.Session) bool {
	if a.creationEnabledForProject(sess.ProjectID) {
		return false
	}
	if sess.IsCreation() {
		return true
	}
	proj, ok := a.AgentFindProject(sess.ProjectID)
	return ok && proj.IsCreation()
}

func (a *Controller) AgentVisibleSessions() []agentproto.Session {
	dc := a.ensureIndexDerivedCache()
	if dc == nil {
		return nil
	}
	if dc.hasHiddenSessions {
		return dc.visibleSessions
	}
	return a.State.Index.Sessions
}

// AgentSessionRows says which chats have a row in the lists, and in whose row
// the others are.
func (a *Controller) AgentSessionRows() *agentproto.SessionRows {
	dc := a.ensureIndexDerivedCache()
	if dc == nil {
		return agentproto.RowsOf(nil)
	}
	if dc.rows == nil {
		dc.rows = agentproto.RowsOf(a.State.Index.Sessions)
	}
	return dc.rows
}

// AgentRowSessions are the chats that have a row in the lists. Whatever counts,
// ranks or shows the user's chats goes over these.
func (a *Controller) AgentRowSessions() iter.Seq[*agentproto.Session] {
	return func(yield func(*agentproto.Session) bool) {
		rows := a.AgentSessionRows()
		for i := range a.State.Index.Sessions {
			if s := &a.State.Index.Sessions[i]; s.ArchivedAt == nil && rows.Has(s) && !a.hiddenCreation(*s) && !yield(s) {
				return
			}
		}
	}
}

func (a *Controller) AgentVisibleArchivedSessions() []agentproto.Session {
	dc := a.ensureIndexDerivedCache()
	if dc == nil {
		return nil
	}
	if dc.hasHiddenSessions {
		return dc.visibleArchived
	}
	return a.State.Index.ArchivedSessions
}

// ForgetDisabledCreationSelection drops sidebar and draft targets that point at a
// Creation Mode workspace whose node has the feature off, so hiding the mode also
// stops new chats and panes from quietly starting inside it.
func (a *Controller) ForgetDisabledCreationSelection() {
	changed := false
	if id := a.State.SidebarSearch.SelectedProjectID; id != "" {
		if proj, ok := a.AgentFindProject(id); ok && proj.IsCreation() && !a.creationEnabledForProject(id) {
			a.State.SidebarSearch.SelectedProjectID = ""
			changed = true
		}
	}
	for _, pv := range a.State.Panes {
		if pv == nil || pv.TargetProjectID == "" {
			continue
		}
		if proj, ok := a.AgentFindProject(pv.TargetProjectID); ok && proj.IsCreation() && !a.creationEnabledForProject(pv.TargetProjectID) {
			pv.TargetProjectID = ""
			changed = true
		}
	}
	if changed {
		a.Host.InvalidateAllWindows()
	}
}

func (a *Controller) ensureAgentLookupMaps() {
	if a == nil {
		return
	}
	sessions := a.State.Index.Sessions
	projects := a.State.Index.Projects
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
	if a.State.StatCaches.SessionIdxByID != nil &&
		a.State.StatCaches.projectIdxByID != nil &&
		a.State.StatCaches.lookupRev == a.State.Index.Revision &&
		a.State.StatCaches.lookupSessLen == len(sessions) &&
		a.State.StatCaches.lookupProjLen == len(projects) &&
		a.State.StatCaches.lookupSessFirstID == sFirst &&
		a.State.StatCaches.lookupSessLastID == sLast &&
		a.State.StatCaches.lookupProjFirstID == pFirst &&
		a.State.StatCaches.lookupProjLastID == pLast {
		return
	}
	if a.State.StatCaches.SessionIdxByID == nil {
		a.State.StatCaches.SessionIdxByID = make(map[string]int, len(sessions))
	} else {
		clear(a.State.StatCaches.SessionIdxByID)
	}
	for i := range sessions {
		a.State.StatCaches.SessionIdxByID[sessions[i].ID] = i
	}
	if a.State.StatCaches.projectIdxByID == nil {
		a.State.StatCaches.projectIdxByID = make(map[string]int, len(projects))
	} else {
		clear(a.State.StatCaches.projectIdxByID)
	}
	for i := range projects {
		a.State.StatCaches.projectIdxByID[projects[i].ID] = i
	}
	a.State.StatCaches.lookupRev = a.State.Index.Revision
	a.State.StatCaches.lookupSessLen = len(sessions)
	a.State.StatCaches.lookupProjLen = len(projects)
	a.State.StatCaches.lookupSessFirstID = sFirst
	a.State.StatCaches.lookupSessLastID = sLast
	a.State.StatCaches.lookupProjFirstID = pFirst
	a.State.StatCaches.lookupProjLastID = pLast
}

func (a *Controller) AgentFindProject(projectID string) (agentproto.Project, bool) {
	if projectID == "" {
		return agentproto.Project{}, false
	}
	a.ensureAgentLookupMaps()
	if idx, ok := a.State.StatCaches.projectIdxByID[projectID]; ok && idx >= 0 && idx < len(a.State.Index.Projects) && a.State.Index.Projects[idx].ID == projectID {
		return a.State.Index.Projects[idx], true
	}
	for _, p := range a.State.Index.Projects {
		if p.ID == projectID {
			return p, true
		}
	}
	return agentproto.Project{}, false
}

func (a *Controller) AgentFindSession(sessionID string) (agentproto.Session, bool) {
	if sessionID == "" {
		return agentproto.Session{}, false
	}
	a.ensureAgentLookupMaps()
	if idx, ok := a.State.StatCaches.SessionIdxByID[sessionID]; ok && idx >= 0 && idx < len(a.State.Index.Sessions) && a.State.Index.Sessions[idx].ID == sessionID {
		return a.State.Index.Sessions[idx], true
	}
	for _, s := range a.State.Index.Sessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	if sess, ok := a.findSessionSearchResult(sessionID); ok {
		return sess, true
	}
	return a.botChatStandIn(sessionID)
}

// botChatStandIn is a bot's chat before its session has arrived, or while its
// computer is offline. The list of bots knows enough to show an empty chat with
// the bot, which is never the start page of a new session.
func (a *Controller) botChatStandIn(sessionID string) (agentproto.Session, bool) {
	bots := a.Host.Bots()
	if bots == nil {
		return agentproto.Session{}, false
	}
	e, ok := bots.FindByChat(sessionID)
	if !ok {
		return agentproto.Session{}, false
	}
	return agentproto.Session{ID: sessionID, Title: e.Name, Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}, true
}

func (a *Controller) SetAgentSessionStatus(sessionID, status, lastError string) {
	if sessionID == "" || status == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	visibleActive := a.isActiveSessionVisibleForAutoRead() && a.ActiveSidebarSessionID(nil) == sessionID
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
				} else if (wasRunning || status == "error") && agentproto.TellsUser(s) {
					s.HasUnread = true
				}
			}
			break
		}
	}
	updateStatus(a.State.Index.Sessions, true)
	a.State.StatCaches.indexMutSeq++
	if (status == "running" || status == "interrupted") && a.State.SidebarShelves.KeepActiveUnreadSessionID == sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	a.gw.Mu.Lock()
	if ownerSID == gateway.LocalServerID {
		updateStatus(a.gw.LocalAgentIndex.Sessions, false)
	} else if st := a.gw.Nodes[ownerSID]; st != nil {
		updateStatus(st.AgentIndex.Sessions, false)
	}
	a.gw.Mu.Unlock()
	if ownerSID == gateway.LocalServerID {
		a.gwMgr.SyncLocalServerActiveTurnsFromIndex()
	}
	if status != "running" && !hasPendingBg {
		if sv := a.State.Sessions[sessionID]; sv != nil {
			sv.WorkingNotified = false
		}
		a.Host.ClearAgentWorkingActivity(sessionID)
		a.Host.MaybeApplyUpdateWhenIdle()
		if ownerSID == gateway.LocalServerID {
			a.Host.MaybeAdvanceServerUpdate()
		}
	}
	if status == "error" {
		a.releaseChatPanePinTopForSession(sessionID)
	}
	a.Host.MobileRuntime().SyncLiveActivity()
	a.syncSessionOverviewAttachments()
}

// mutateAgentIndexSession applies fn to the matching session across both the
// merged agent index and the owning host's backing index snapshot so concurrent
// rebuildMergedAgentIndex calls from other hosts cannot clobber local updates.
func (a *Controller) mutateAgentIndexSession(sessionID string, fn func(s *agentproto.Session) bool) bool {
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
	changed := update(a.State.Index.Sessions)
	if changed {
		a.State.StatCaches.indexMutSeq++
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	a.gw.Mu.Lock()
	if ownerSID == gateway.LocalServerID {
		update(a.gw.LocalAgentIndex.Sessions)
	} else if st := a.gw.Nodes[ownerSID]; st != nil {
		update(st.AgentIndex.Sessions)
	}
	a.gw.Mu.Unlock()
	return changed
}

// setAgentSessionBackgroundState updates both the merged agent index and the
// owning host's backing index snapshot so a concurrent rebuildMergedAgentIndex
// triggered by another host cannot clobber background task counts from turn_completed.
func (a *Controller) setAgentSessionBackgroundState(sessionID string, count int, wakeupPending bool) {
	a.mutateAgentIndexSession(sessionID, func(s *agentproto.Session) bool {
		s.BackgroundTaskCount = count
		s.BackgroundWakeupPending = wakeupPending
		if count == 0 {
			s.BackgroundTaskItemID = ""
			s.BackgroundTaskItemIDs = nil
		}
		if (count > 0 || wakeupPending) && s.Status == "idle" {
			s.Status = "running"
		}
		return true
	})
	if ownerSID, _ := kit.SplitServerEntityID(sessionID); ownerSID == gateway.LocalServerID {
		a.gwMgr.SyncLocalServerActiveTurnsFromIndex()
		if count == 0 && !wakeupPending {
			a.Host.MaybeAdvanceServerUpdate()
		}
	}
	a.syncSessionOverviewAttachments()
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

func (a *Controller) ReconcileAgentSessionRuntimeStatus(sessionID string, authoritative agentproto.Session) bool {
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
			revealID := ""
			var revealIDs []string
			if authoritative.BackgroundTaskCount > 0 {
				revealID = authoritative.BackgroundTaskItemID
				revealIDs = authoritative.BackgroundTaskItemIDs
			}
			if s.BackgroundTaskItemID != revealID {
				s.BackgroundTaskItemID = revealID
				changed = true
			}
			if !slices.Equal(s.BackgroundTaskItemIDs, revealIDs) {
				if len(revealIDs) == 0 {
					s.BackgroundTaskItemIDs = nil
				} else {
					s.BackgroundTaskItemIDs = append([]string(nil), revealIDs...)
				}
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
			if s.SessionFlowState != authoritative.SessionFlowState {
				s.SessionFlowState = authoritative.SessionFlowState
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
	update(a.State.Index.Sessions, true)
	if changed {
		a.State.StatCaches.indexMutSeq++
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	a.gw.Mu.Lock()
	if ownerSID == gateway.LocalServerID {
		update(a.gw.LocalAgentIndex.Sessions, false)
	} else if st := a.gw.Nodes[ownerSID]; st != nil {
		update(st.AgentIndex.Sessions, false)
	}
	a.gw.Mu.Unlock()
	if ownerSID == gateway.LocalServerID {
		a.gwMgr.SyncLocalServerActiveTurnsFromIndex()
	}
	if wasActive && !authoritative.HasActiveWork() {
		if sv := a.State.Sessions[sessionID]; sv != nil {
			sv.WorkingNotified = false
		}
		a.Host.ClearAgentWorkingActivity(sessionID)
		a.Host.MaybeApplyUpdateWhenIdle()
		if ownerSID == gateway.LocalServerID {
			a.Host.MaybeAdvanceServerUpdate()
		}
		a.Host.MobileRuntime().SyncLiveActivity()
	}
	return changed
}

func (a *Controller) OnAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch bool) {
	a.ReconcileAgentServerConnected(bootIndex, sameEpoch, true)
}

func (a *Controller) ReconcileAgentServerConnected(bootIndex agentproto.IndexSnapshot, sameEpoch, refreshRuntimes bool) {
	a.gwMgr.RecordLocalAgentIndex(bootIndex)
	for _, sess := range bootIndex.Sessions {
		if sess.HasActiveWork() {
			sv := a.State.EnsureSessionView(sess.ID)
			sv.WorkingNotified = true
		}
	}
	// Clear the entire attach set because reconnect establishes a fresh ingress
	// WebSocket where both local agentSubs and peerHub remoteSubs start empty.
	clear(a.State.Attached)
	clear(a.State.StatCaches.SkillsLoading)
	clear(a.State.ReqInFlight)
	for id, sv := range a.State.Sessions {
		if sv == nil {
			continue
		}
		sv.StopDetachTimer()
		sv.Hydration.AttachOp++
		sv.Hydration.AttachInFlight = false
		sv.Hydration.Hydrating = false
		sv.Hydration.DeferredLiveSeq = 0
		if ownerSID, _ := kit.SplitServerEntityID(id); ownerSID == gateway.LocalServerID {
			if sameEpoch && sv.Hydration.Hydrated {
				sv.Hydration.NeedsHydrate = sv.NeedsFullHydrateOnSameEpochReconnect()
			} else {
				sv.LastSeq = 0
				if sv.Hydration.Hydrated {
					sv.Hydration.NeedsHydrate = true
				}
			}
		}
	}
	if refreshRuntimes {
		a.RefreshCodexStatusAsync()
		a.Host.RefreshClaudeStatusAsync()
		a.refreshAntigravityStatusAsync()
		a.Host.RefreshIntegrationsRuntimesAsync()
		a.RefreshAgentExperimentalStatusAsync()
		a.RefreshAgentArchivePolicyAsync()
		a.ensureModelCatalogsForOpenPanes()
	}
	a.SyncAgentAttachments()
	a.pruneDetachedSessionHistory(detachedHistoryBudget)
	if !sameEpoch {
		a.AgentAutoContinueRestartedSessions(gateway.LocalServerID)
	}
	a.Host.InvalidateAllWindows()
	// The index is now available, so a server update held back during the
	// cold-start window can be evaluated against real session state.
	a.Host.MaybeAdvanceServerUpdate()
}

func (a *Controller) OnAgentServerDisconnected() {
	a.State.IndexLoaded = false
	clear(a.State.Attached)
	clear(a.State.StatCaches.SkillsLoading)
	clear(a.State.ReqInFlight)
	a.clearAgentPendingOps()
	a.ClearAgentActionNotices()
	for id, sv := range a.State.Sessions {
		if sv == nil {
			continue
		}
		sv.StopDetachTimer()
		sv.Hydration.AttachOp++
		sv.Hydration.AttachInFlight = false
		sv.Hydration.Hydrating = false
		sv.Hydration.DeferredLiveSeq = 0
		if ownerSID, _ := kit.SplitServerEntityID(id); ownerSID == gateway.LocalServerID {
			if sv.Hydration.Hydrated {
				sv.Hydration.NeedsHydrate = true
			}
		}
	}
	a.resetInFlightAgentTurnState()
	a.State.ProviderStat.Daemon.Running = false
	a.State.ProviderStat.Antigravity.Running = false
}
