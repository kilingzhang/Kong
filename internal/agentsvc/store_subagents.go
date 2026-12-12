//go:build !ios && !android

package agentsvc

import (
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
)

// CreateSwarmChildSession persists an isolated Swarm worker or verifier child session inheriting parent RuntimeMode.
func (s *Store) CreateSwarmChildSession(parent agentproto.Session, opts SpawnChildSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == parent.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	role := strings.TrimSpace(opts.Role)
	if role == "" {
		role = agentproto.SessionRoleWorker
	}
	sched := opts.InitialSchedulers.Clone()
	if sched.Swarm == nil && opts.SwarmID != "" {
		mode := strings.TrimSpace(opts.Mode)
		if mode == "" {
			mode = "adaptive"
		}
		sched.Swarm = &agentproto.SwarmBinding{
			SwarmID:    opts.SwarmID,
			MemberName: opts.MemberName,
			Archetype:  opts.Archetype,
			Mode:       mode,
		}
	}
	var attached *agentproto.AttachedWorkspaceState
	normProf := agentproto.NormalizeExecutionProfile(opts.Profile)
	if isRemoteTargetServerID(normProf.ServerID) && normProf.WorkspaceAttachMode != "remote_native" {
		mode := normProf.WorkspaceAttachMode
		if mode == "" {
			mode = "attach"
		}
		attached = &agentproto.AttachedWorkspaceState{Mode: mode}
	}
	child := agentproto.Session{
		ID:        newID("sess"),
		ProjectID: parent.ProjectID,
		Title:     strings.TrimSpace(opts.Title),
		TitleAuto: strings.TrimSpace(opts.Title) != "",
		Lineage: agentproto.SessionLineage{
			ParentSessionID: parent.ID,
			ForkedFromID:    strings.TrimSpace(opts.ForkFromSessionID),
			Kind:            agentproto.LineageKindSwarmChild,
			SwarmID:         strings.TrimSpace(opts.SwarmID),
			Role:            role,
		},
		UserSelection:     normProf,
		RuntimeMode:       agentproto.NormalizeRuntimeMode(parent.RuntimeMode),
		WorktreeLeaseID:   strings.TrimSpace(opts.WorktreeLeaseID),
		AttachedWorkspace: attached,
		ProviderThreads:   []agentproto.ProviderThreadBinding{},
		Schedulers:        sched,
		Status:            "idle",
		CreatedAt:         nowMs,
		UpdatedAt:         nowMs,
	}
	if err := s.appendSessionLocked(child); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(child), s.snapshotLocked(), nil
}

// SideChatIDs returns the live side chats opened beside parentID.
func (s *Store) SideChatIDs(parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var ids []string
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsSideChat() && sess.Lineage.ParentSessionID == parentID {
			ids = append(ids, sess.ID)
		}
	}
	return ids
}

// ChildSessionIDs returns direct hidden children (side chats, subagents, swarm children) owned by parentID.
func (s *Store) ChildSessionIDs(parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var ids []string
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsHiddenChild() && sess.Lineage.ParentSessionID == parentID {
			ids = append(ids, sess.ID)
		}
	}
	return ids
}

// ChildSessions returns cloned direct hidden child sessions owned by parentID.
func (s *Store) ChildSessions(parentID string) []agentproto.Session {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []agentproto.Session
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsHiddenChild() && sess.Lineage.ParentSessionID == parentID {
			out = append(out, agentproto.CloneSession(sess))
		}
	}
	return out
}

// DescendantSessionIDs returns all hidden descendant session IDs beneath parentID, children before parents.
func (s *Store) DescendantSessionIDs(parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	byParent := make(map[string][]string)
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsHiddenChild() && sess.Lineage.ParentSessionID != "" {
			byParent[sess.Lineage.ParentSessionID] = append(byParent[sess.Lineage.ParentSessionID], sess.ID)
		}
	}
	seen := map[string]bool{parentID: true}
	var out []string
	var walk func(string)
	walk = func(id string) {
		for _, childID := range byParent[id] {
			if seen[childID] {
				continue
			}
			seen[childID] = true
			walk(childID)
			out = append(out, childID)
		}
	}
	walk(parentID)
	return out
}

// SubagentSessionsFor returns cloned subagent child sessions owned by parentID ordered by creation time.
func (s *Store) SubagentSessionsFor(parentID string) []agentproto.Session {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []agentproto.Session
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsSubagent() && sess.Lineage.ParentSessionID == parentID {
			out = append(out, agentproto.CloneSession(sess))
		}
	}
	return out
}

func subagentStatusToSessionStatus(subStatus, fallback string) string {
	switch strings.TrimSpace(subStatus) {
	case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning, agentproto.SubagentStatusWaiting:
		return "running"
	case agentproto.SubagentStatusCompleted:
		return "idle"
	case agentproto.SubagentStatusInterrupted:
		return "interrupted"
	case agentproto.SubagentStatusFailed:
		return "error"
	default:
		if strings.TrimSpace(fallback) != "" {
			return fallback
		}
		return "running"
	}
}

func equalInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalSubagentMeta(a, b *agentproto.ProviderSubagentMeta) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Origin == b.Origin &&
		a.Status == b.Status &&
		a.SubagentID == b.SubagentID &&
		a.TaskType == b.TaskType &&
		a.AgentPath == b.AgentPath &&
		a.Role == b.Role &&
		a.ParentThreadID == b.ParentThreadID &&
		a.ParentTurn == b.ParentTurn &&
		a.Prompt == b.Prompt &&
		a.Result == b.Result &&
		equalInt64Ptr(a.StartedAt, b.StartedAt) &&
		equalInt64Ptr(a.CompletedAt, b.CompletedAt) &&
		a.WorktreePath == b.WorktreePath &&
		a.Branch == b.Branch &&
		a.RemoteEnvironmentID == b.RemoteEnvironmentID &&
		a.RemoteEnvironmentLabel == b.RemoteEnvironmentLabel &&
		a.RemoteThreadID == b.RemoteThreadID &&
		a.Workflow.Equal(b.Workflow)
}

func subagentSessionChanged(a, b agentproto.Session) bool {
	return a.Lineage != b.Lineage ||
		a.ActiveNativeThreadID() != b.ActiveNativeThreadID() ||
		!equalSubagentMeta(a.ProviderSubagent, b.ProviderSubagent) ||
		a.Title != b.Title ||
		a.TitleAuto != b.TitleAuto ||
		a.UserSelection.Model != b.UserSelection.Model ||
		a.UserSelection.Effort != b.UserSelection.Effort ||
		a.Status != b.Status ||
		!equalInt64Ptr(a.TurnStartedAt, b.TurnStartedAt)
}

// UpsertSubagentSession inserts or updates a hidden child session for a spawned subagent.
func (s *Store) UpsertSubagentSession(opts agentproto.UpsertSubagentSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, bool, error) {
	threadID := strings.TrimSpace(opts.ThreadID)
	subagentID := strings.TrimSpace(opts.SubagentID)
	if threadID == "" && subagentID == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, errors.New("subagent thread_id or subagent_id is required")
	}
	if subagentID == "" && threadID != "" {
		subagentID = "codex:" + threadID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	parent, existingIdx, err := s.findSubagentParentAndExistingLocked(strings.TrimSpace(opts.ParentSessionID), strings.TrimSpace(opts.ParentThreadID), threadID, subagentID)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, err
	}

	nowMs := s.now().UnixMilli()
	parentThreadID := strings.TrimSpace(opts.ParentThreadID)
	if existingIdx >= 0 {
		prev := s.sessions[existingIdx]
		next := agentproto.CloneSession(prev)
		applySubagentSessionUpdateFields(&next, subagentUpsertParams{
			parent:         parent,
			opts:           opts,
			threadID:       threadID,
			subagentID:     subagentID,
			parentThreadID: parentThreadID,
			nowMs:          nowMs,
		})
		if !subagentSessionChanged(prev, next) {
			return agentproto.CloneSession(prev), s.snapshotLocked(), false, nil
		}
		next.UpdatedAt = nowMs
		if err := s.replaceSessionLocked(existingIdx, next); err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, false, err
		}
		return agentproto.CloneSession(next), s.snapshotLocked(), true, nil
	}

	sess := buildNewSubagentSession(subagentUpsertParams{
		parent:         parent,
		opts:           opts,
		threadID:       threadID,
		subagentID:     subagentID,
		parentThreadID: parentThreadID,
		nowMs:          nowMs,
	})
	if err := s.appendSessionLocked(sess); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, err
	}
	return agentproto.CloneSession(sess), s.snapshotLocked(), true, nil
}

type subagentUpsertParams struct {
	parent         agentproto.Session
	opts           agentproto.UpsertSubagentSessionOptions
	threadID       string
	subagentID     string
	parentThreadID string
	nowMs          int64
}

func (s *Store) findSubagentParentAndExistingLocked(parentSessID, parentThreadID, threadID, subagentID string) (agentproto.Session, int, error) {
	parentIdx := -1
	for i := range s.sessions {
		if parentSessID != "" && s.sessions[i].ID == parentSessID {
			parentIdx = i
			break
		}
		if parentThreadID != "" && s.sessions[i].HasNativeThreadID(parentThreadID) {
			parentIdx = i
		}
	}
	if parentIdx < 0 {
		return agentproto.Session{}, -1, ErrSessionNotFound
	}
	parent := s.sessions[parentIdx]
	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == parent.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, -1, ErrProjectNotFound
	}

	existingIdx := -1
	for i := range s.sessions {
		sess := s.sessions[i]
		if threadID != "" && sess.HasNativeThreadID(threadID) {
			existingIdx = i
			break
		}
		if subagentID != "" && sess.ProviderSubagent != nil && sess.ProviderSubagent.SubagentID == subagentID && sess.Lineage.ParentSessionID == parent.ID {
			existingIdx = i
			break
		}
	}
	return parent, existingIdx, nil
}

func applySubagentSessionUpdateFields(next *agentproto.Session, in subagentUpsertParams) {
	parentSelection := in.parent.EffectiveUserSelection()
	if next.ProviderSubagent == nil {
		next.ProviderSubagent = &agentproto.ProviderSubagentMeta{}
	}
	sub := next.ProviderSubagent
	next.Lineage.Kind = agentproto.LineageKindSubagent
	if next.Lineage.ParentSessionID == "" {
		next.Lineage.ParentSessionID = in.parent.ID
	}
	if next.Lineage.Role == "" && in.parent.Lineage.Role != "" {
		next.Lineage.Role = in.parent.Lineage.Role
	}
	if next.ActiveNativeThreadID() == "" && in.threadID != "" {
		next.BindProviderThread(next.UserSelection.Driver, next.UserSelection.ProviderInstanceID, next.UserSelection.ServerID, in.threadID, in.nowMs)
	}
	if sub.ParentThreadID == "" {
		sub.ParentThreadID = firstNonEmptyTrimmed(in.parentThreadID, in.parent.ActiveNativeThreadID())
	}
	if sub.ParentTurn == "" && strings.TrimSpace(in.opts.ParentTurnID) != "" {
		sub.ParentTurn = strings.TrimSpace(in.opts.ParentTurnID)
	}
	if sub.Origin == "" {
		sub.Origin = firstNonEmptyTrimmed(in.opts.Origin, agentproto.SubagentOriginProviderNative)
	}
	if sub.SubagentID == "" && in.subagentID != "" {
		sub.SubagentID = in.subagentID
	}
	if tt := strings.TrimSpace(in.opts.TaskType); tt != "" {
		sub.TaskType = tt
	}
	if path := strings.TrimSpace(in.opts.AgentPath); path != "" && path != "/root" && (sub.AgentPath == "" || sub.AgentPath == "/root") {
		sub.AgentPath = path
	}
	if role := strings.TrimSpace(in.opts.Role); role != "" && sub.Role == "" {
		sub.Role = role
	}
	if title := strings.TrimSpace(in.opts.Title); title != "" && (next.Title == "" || (next.TitleAuto && next.Title != title)) {
		next.Title = title
		next.TitleAuto = true
	}
	if model := strings.TrimSpace(in.opts.Model); model != "" {
		next.UserSelection.Model = model
	} else if next.UserSelection.Model == "" {
		next.UserSelection.Model = parentSelection.Model
	}
	if effort := strings.TrimSpace(in.opts.ReasoningEffort); effort != "" {
		next.UserSelection.Effort = effort
	} else if next.UserSelection.Effort == "" {
		next.UserSelection.Effort = parentSelection.Effort
	}
	if sub.StartedAt == nil && in.opts.StartedAtMs > 0 {
		ts := in.opts.StartedAtMs
		sub.StartedAt = &ts
	}
	nextStatus := strings.TrimSpace(in.opts.Status)
	if nextStatus != "" && (in.opts.AllowReopen || !(agentproto.IsSubagentSettledStatus(sub.Status) && agentproto.IsSubagentActiveStatus(nextStatus))) {
		wasSettled := agentproto.IsSubagentSettledStatus(sub.Status)
		sub.Status = nextStatus
		next.Status = subagentStatusToSessionStatus(nextStatus, next.Status)
		if agentproto.IsSubagentSettledStatus(nextStatus) {
			next.TurnStartedAt = nil
			if sub.CompletedAt == nil || in.opts.CompletedAtMs > 0 {
				ts := in.opts.CompletedAtMs
				if ts <= 0 {
					ts = in.nowMs
				}
				sub.CompletedAt = &ts
			}
		} else if agentproto.IsSubagentActiveStatus(nextStatus) {
			sub.CompletedAt = nil
			if in.opts.AllowReopen && wasSettled && in.opts.StartedAtMs > 0 {
				ts := in.opts.StartedAtMs
				sub.StartedAt = &ts
			}
			if next.TurnStartedAt == nil || (in.opts.AllowReopen && wasSettled) {
				ts := in.opts.StartedAtMs
				if ts <= 0 {
					ts = in.nowMs
				}
				next.TurnStartedAt = &ts
			}
			if in.opts.AllowReopen && wasSettled && strings.TrimSpace(in.opts.Result) == "" {
				sub.Result = ""
			}
		}
	}
	if pr := agentproto.TruncateWireUTF8Bytes(strings.TrimSpace(in.opts.Prompt), agentproto.SubagentPromptStoreMaxBytes); pr != "" && (sub.Prompt == "" || in.opts.AllowReopen) {
		sub.Prompt = pr
	}
	if res := strings.TrimSpace(in.opts.Result); res != "" && (sub.Result == "" || agentproto.IsSubagentSettledStatus(sub.Status)) {
		sub.Result = res
	}
	if in.opts.Workflow != nil {
		sub.Workflow = in.opts.Workflow.Clone()
	}
	if v := strings.TrimSpace(in.opts.WorktreePath); v != "" {
		sub.WorktreePath = v
	}
	if v := strings.TrimSpace(in.opts.Branch); v != "" {
		sub.Branch = v
	}
	if v := strings.TrimSpace(in.opts.RemoteEnvironmentID); v != "" {
		sub.RemoteEnvironmentID = v
	}
	if v := strings.TrimSpace(in.opts.RemoteEnvironmentLabel); v != "" {
		sub.RemoteEnvironmentLabel = v
	}
	if v := strings.TrimSpace(in.opts.RemoteThreadID); v != "" {
		sub.RemoteThreadID = v
	}
}

func buildNewSubagentSession(in subagentUpsertParams) agentproto.Session {
	origin := firstNonEmptyTrimmed(in.opts.Origin, agentproto.SubagentOriginProviderNative)
	subStatus := firstNonEmptyTrimmed(in.opts.Status, agentproto.SubagentStatusSpawning)
	startedAt := in.opts.StartedAtMs
	if startedAt <= 0 {
		startedAt = in.nowMs
	}
	sessStatus := subagentStatusToSessionStatus(subStatus, "running")
	var completedAt, turnStartedAt *int64
	if agentproto.IsSubagentSettledStatus(subStatus) {
		ts := in.opts.CompletedAtMs
		if ts <= 0 {
			ts = in.nowMs
		}
		completedAt = &ts
	} else {
		ts := startedAt
		turnStartedAt = &ts
	}
	title := strings.TrimSpace(in.opts.Title)
	parentSelection := in.parent.EffectiveUserSelection()
	sel := agentproto.NormalizeExecutionProfile(parentSelection)
	sel.Model = firstNonEmptyTrimmed(in.opts.Model, parentSelection.Model)
	sel.Effort = firstNonEmptyTrimmed(in.opts.ReasoningEffort, parentSelection.Effort)

	sess := agentproto.Session{
		ID:        newID("sess"),
		ProjectID: in.parent.ProjectID,
		Title:     title,
		TitleAuto: title != "",
		Lineage: agentproto.SessionLineage{
			ParentSessionID: in.parent.ID,
			Kind:            agentproto.LineageKindSubagent,
			Role:            in.parent.Lineage.Role,
		},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{
			Origin:                 origin,
			Status:                 subStatus,
			SubagentID:             in.subagentID,
			TaskType:               strings.TrimSpace(in.opts.TaskType),
			AgentPath:              strings.TrimSpace(in.opts.AgentPath),
			Role:                   strings.TrimSpace(in.opts.Role),
			ParentThreadID:         firstNonEmptyTrimmed(in.parentThreadID, in.parent.ActiveNativeThreadID()),
			ParentTurn:             strings.TrimSpace(in.opts.ParentTurnID),
			Prompt:                 agentproto.TruncateWireUTF8Bytes(strings.TrimSpace(in.opts.Prompt), agentproto.SubagentPromptStoreMaxBytes),
			Result:                 strings.TrimSpace(in.opts.Result),
			StartedAt:              &startedAt,
			CompletedAt:            completedAt,
			WorktreePath:           strings.TrimSpace(in.opts.WorktreePath),
			Branch:                 strings.TrimSpace(in.opts.Branch),
			RemoteEnvironmentID:    strings.TrimSpace(in.opts.RemoteEnvironmentID),
			RemoteEnvironmentLabel: strings.TrimSpace(in.opts.RemoteEnvironmentLabel),
			RemoteThreadID:         strings.TrimSpace(in.opts.RemoteThreadID),
			Workflow:               in.opts.Workflow.Clone(),
		},
		UserSelection:   sel,
		RuntimeMode:     agentproto.NormalizeRuntimeMode(in.parent.RuntimeMode),
		ProviderThreads: []agentproto.ProviderThreadBinding{},
		Status:          sessStatus,
		CreatedAt:       startedAt,
		UpdatedAt:       in.nowMs,
		TurnStartedAt:   turnStartedAt,
		ArchivedAt:      slices.Clone([]*int64{in.parent.ArchivedAt})[0],
	}
	if sess.ArchivedAt != nil {
		v := *sess.ArchivedAt
		sess.ArchivedAt = &v
	}
	if in.threadID != "" {
		sess.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, in.threadID, startedAt)
	}
	return sess
}

// UnarchiveSession clears archived state on a stored session and restores it to active views.
func (s *Store) UnarchiveSession(sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	next := s.sessions[idx]
	next.ArchivedAt = nil
	if next.Status == "archived" || next.Status == "" {
		next.Status = "idle"
	}
	next.PinnedByService = false
	next.UpdatedAt = s.now().UnixMilli()
	if err := s.replaceSessionLocked(idx, next); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(next), s.snapshotLocked(), nil
}

func (s *Store) runningSubagentCountsByParent() map[string]int {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var counts map[string]int
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ArchivedAt != nil || sess.ProviderSubagent == nil || sess.Lineage.ParentSessionID == "" {
			continue
		}
		if agentproto.IsSubagentActiveStatus(sess.ProviderSubagent.Status) {
			if counts == nil {
				counts = make(map[string]int)
			}
			counts[sess.Lineage.ParentSessionID]++
		}
	}
	return counts
}

// DeleteSession permanently removes a session record from the store.
func (s *Store) DeleteSession(sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	deleted := s.sessions[idx]
	s.sessions = slices.Delete(s.sessions, idx, idx+1)
	s.revision++
	var err error
	if !deleted.IsEphemeral() {
		if s.closed || s.fullSavePending {
			err = s.saveLocked()
		} else if s.db != nil {
			err = s.db.DeleteAgentSession(deleted.ID, s.agentStoreMetaLocked(), s.now().UnixMilli())
		}
	}
	if err != nil {
		s.sessions = slices.Insert(s.sessions, idx, deleted)
		s.revision--
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	s.pruneEphemeralProjectLocked(deleted.ProjectID)
	return agentproto.CloneSession(deleted), s.snapshotLocked(), nil
}

// UpdateSessionAny mutates an active or archived session atomically under lock.
func (s *Store) UpdateSessionAny(sessionID string, touchUpdatedAt bool, fn func(*agentproto.Session) bool) (agentproto.Session, agentproto.IndexSnapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, ErrSessionNotFound
	}

	next := agentproto.CloneSession(s.sessions[idx])
	if !fn(&next) {
		return agentproto.CloneSession(s.sessions[idx]), s.snapshotLocked(), false, nil
	}
	if touchUpdatedAt {
		next.UpdatedAt = s.now().UnixMilli()
	}
	if err := s.replaceSessionLocked(idx, next); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, err
	}
	return agentproto.CloneSession(next), s.snapshotLocked(), true, nil
}

// ImportExternalThread inserts or updates an upstream Codex thread idempotently under projID.
func (s *Store) ImportExternalThread(projID string, rec agentproto.ThreadImportRecord) (agentproto.Session, bool, error) {
	return s.ImportExternalThreadWithEngine(projID, rec, agentproto.EngineCodex)
}

// ImportExternalThreadWithEngine inserts or updates an upstream thread for the specified runtime engine under projID.
func (s *Store) ImportExternalThreadWithEngine(projID string, rec agentproto.ThreadImportRecord, engine string) (agentproto.Session, bool, error) {
	normEngine := agentproto.NormalizeEngine(engine)
	threadID := strings.TrimSpace(rec.ThreadID)
	if threadID == "" {
		return agentproto.Session{}, false, errors.New("thread_id is required")
	}
	if rec.IsSubagent || strings.TrimSpace(rec.ParentThreadID) != "" {
		return agentproto.Session{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == projID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, false, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	for i := range s.sessions {
		if !s.sessions[i].HasNativeThreadID(threadID) || s.sessions[i].EffectiveEngine() != normEngine {
			continue
		}
		next := s.sessions[i]
		changed := false
		if title := strings.TrimSpace(rec.Title); title != "" &&
			(next.Title == "" || (next.TitleAuto && !rec.TitleAuto)) {
			next.Title = title
			next.TitleAuto = rec.TitleAuto
			changed = true
		}
		if rec.UpdatedAtMs > next.UpdatedAt {
			next.UpdatedAt = rec.UpdatedAtMs
			changed = true
		}
		if rec.Archived && next.ArchivedAt == nil {
			ts := nowMs
			if rec.UpdatedAtMs > 0 {
				ts = rec.UpdatedAtMs
			}
			next.ArchivedAt = &ts
			next.Status = "archived"
			changed = true
		} else if !rec.Archived && next.ArchivedAt != nil {
			next.ArchivedAt = nil
			if next.Status == "archived" || next.Status == "" {
				next.Status = "idle"
			}
			changed = true
		}
		if !changed {
			return agentproto.CloneSession(next), false, nil
		}
		if err := s.replaceSessionLocked(i, next); err != nil {
			return agentproto.Session{}, false, err
		}
		return agentproto.CloneSession(next), true, nil
	}

	createdAt := rec.CreatedAtMs
	if createdAt <= 0 {
		createdAt = nowMs
	}
	updatedAt := rec.UpdatedAtMs
	if updatedAt <= 0 {
		updatedAt = createdAt
	}
	status := strings.TrimSpace(rec.Status)
	if status == "" {
		status = "idle"
	}
	var archivedAt *int64
	if rec.Archived {
		ts := updatedAt
		archivedAt = &ts
		status = "archived"
	}
	sel := agentproto.NewUserSelectionProfile(normEngine, rec.Model, rec.ReasoningEffort, "")
	sess := agentproto.Session{
		ID:        newID("sess"),
		ProjectID: projID,
		Title:     strings.TrimSpace(rec.Title),
		TitleAuto: rec.TitleAuto && strings.TrimSpace(rec.Title) != "",
		Lineage: agentproto.SessionLineage{
			Kind:         agentproto.LineageKindRoot,
			ForkedFromID: strings.TrimSpace(rec.ForkedFromID),
		},
		UserSelection:   sel,
		RuntimeMode:     agentproto.RuntimeModeFullAccess,
		ProviderThreads: []agentproto.ProviderThreadBinding{},
		Status:          status,
		CreatedAt:       createdAt,
		UpdatedAt:       updatedAt,
		ArchivedAt:      archivedAt,
	}
	sess.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, threadID, createdAt)
	s.sessions = append(s.sessions, sess)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return agentproto.Session{}, false, err
	}
	return agentproto.CloneSession(sess), true, nil
}

// SetSubagentWakeTurnID records the parent turn ID started to deliver a child subagent's
// idle wake notification so post-restart hydration preserves its notification presentation.
func (s *Store) SetSubagentWakeTurnID(childSessionID, wakeTurnID string) (agentproto.Session, agentproto.IndexSnapshot, bool, error) {
	sid := strings.TrimSpace(childSessionID)
	tid := strings.TrimSpace(wakeTurnID)
	if s == nil || sid == "" || tid == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, false, nil
	}
	return s.UpdateSessionAny(sid, false, func(st *agentproto.Session) bool {
		if !st.IsSubagent() {
			return false
		}
		if st.ProviderSubagent == nil {
			st.ProviderSubagent = &agentproto.ProviderSubagentMeta{}
		}
		if st.ProviderSubagent.WakeTurnID == tid {
			return false
		}
		st.ProviderSubagent.WakeTurnID = tid
		return true
	})
}

// SetOpeningThreadReadTool records or clears the transient in-memory session_read override
// while a native provider thread is being opened or resumed (zero disk I/O).
func (s *Store) SetOpeningThreadReadTool(sessionID string, attached *bool) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sessions {
		if s.sessions[i].ID == sid {
			if attached == nil {
				s.sessions[i].OpeningThreadReadTool = nil
			} else {
				v := *attached
				s.sessions[i].OpeningThreadReadTool = &v
			}
			return
		}
	}
}
