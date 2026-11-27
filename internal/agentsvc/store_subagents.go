//go:build !ios && !android

package agentsvc

import (
	"errors"
	"slices"
	"strings"
)

// CreateSwarmChildSession persists an isolated Swarm worker or verifier child session inheriting parent RuntimeMode.
func (s *Store) CreateSwarmChildSession(parent Session, opts SpawnChildSessionOptions) (Session, IndexSnapshot, error) {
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
		return Session{}, IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	role := strings.TrimSpace(opts.Role)
	if role == "" {
		role = SessionRoleWorker
	}
	sched := opts.InitialSchedulers.Clone()
	if sched.Swarm == nil && opts.SwarmID != "" {
		mode := strings.TrimSpace(opts.Mode)
		if mode == "" {
			mode = "adaptive"
		}
		sched.Swarm = &SwarmBinding{
			SwarmID:    opts.SwarmID,
			MemberName: opts.MemberName,
			Archetype:  opts.Archetype,
			Mode:       mode,
		}
	}
	child := Session{
		ID:        newID("sess"),
		ProjectID: parent.ProjectID,
		Title:     strings.TrimSpace(opts.Title),
		TitleAuto: strings.TrimSpace(opts.Title) != "",
		Lineage: SessionLineage{
			ParentSessionID: parent.ID,
			ForkedFromID:    strings.TrimSpace(opts.ForkFromSessionID),
			Kind:            LineageKindSwarmChild,
			SwarmID:         strings.TrimSpace(opts.SwarmID),
			Role:            role,
		},
		UserSelection:   NormalizeExecutionProfile(opts.Profile),
		RuntimeMode:     NormalizeRuntimeMode(parent.RuntimeMode),
		WorktreeLeaseID: strings.TrimSpace(opts.WorktreeLeaseID),
		ProviderThreads: []ProviderThreadBinding{},
		Schedulers:      sched,
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	s.sessions = append(s.sessions, child)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(child), s.snapshotLocked(), nil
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
func (s *Store) ChildSessions(parentID string) []Session {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []Session
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsHiddenChild() && sess.Lineage.ParentSessionID == parentID {
			out = append(out, cloneSession(sess))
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
func (s *Store) SubagentSessionsFor(parentID string) []Session {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []Session
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.IsSubagent() && sess.Lineage.ParentSessionID == parentID {
			out = append(out, cloneSession(sess))
		}
	}
	return out
}

func subagentStatusToSessionStatus(subStatus, fallback string) string {
	switch strings.TrimSpace(subStatus) {
	case SubagentStatusSpawning, SubagentStatusRunning, SubagentStatusWaiting:
		return "running"
	case SubagentStatusCompleted:
		return "idle"
	case SubagentStatusInterrupted:
		return "interrupted"
	case SubagentStatusFailed:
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

func equalSubagentMeta(a, b *ProviderSubagentMeta) bool {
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

func subagentSessionChanged(a, b Session) bool {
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
func (s *Store) UpsertSubagentSession(opts UpsertSubagentSessionOptions) (Session, IndexSnapshot, bool, error) {
	threadID := strings.TrimSpace(opts.ThreadID)
	subagentID := strings.TrimSpace(opts.SubagentID)
	if threadID == "" && subagentID == "" {
		return Session{}, IndexSnapshot{}, false, errors.New("subagent thread_id or subagent_id is required")
	}
	if subagentID == "" && threadID != "" {
		subagentID = "codex:" + threadID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	parent, existingIdx, err := s.findSubagentParentAndExistingLocked(strings.TrimSpace(opts.ParentSessionID), strings.TrimSpace(opts.ParentThreadID), threadID, subagentID)
	if err != nil {
		return Session{}, IndexSnapshot{}, false, err
	}

	nowMs := s.now().UnixMilli()
	parentThreadID := strings.TrimSpace(opts.ParentThreadID)
	if existingIdx >= 0 {
		prev := cloneSession(s.sessions[existingIdx])
		next := cloneSession(prev)
		applySubagentSessionUpdateFields(&next, subagentUpsertParams{
			parent:         parent,
			opts:           opts,
			threadID:       threadID,
			subagentID:     subagentID,
			parentThreadID: parentThreadID,
			nowMs:          nowMs,
		})
		if !subagentSessionChanged(prev, next) {
			return prev, s.snapshotLocked(), false, nil
		}
		next.UpdatedAt = nowMs
		s.sessions[existingIdx] = next
		s.revision++
		if err := s.saveLocked(); err != nil {
			s.sessions[existingIdx] = prev
			s.revision--
			return Session{}, IndexSnapshot{}, false, err
		}
		return cloneSession(next), s.snapshotLocked(), true, nil
	}

	sess := buildNewSubagentSession(subagentUpsertParams{
		parent:         parent,
		opts:           opts,
		threadID:       threadID,
		subagentID:     subagentID,
		parentThreadID: parentThreadID,
		nowMs:          nowMs,
	})
	s.sessions = append(s.sessions, sess)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, false, err
	}
	return cloneSession(sess), s.snapshotLocked(), true, nil
}

type subagentUpsertParams struct {
	parent         Session
	opts           UpsertSubagentSessionOptions
	threadID       string
	subagentID     string
	parentThreadID string
	nowMs          int64
}

func (s *Store) findSubagentParentAndExistingLocked(parentSessID, parentThreadID, threadID, subagentID string) (Session, int, error) {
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
		return Session{}, -1, ErrSessionNotFound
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
		return Session{}, -1, ErrProjectNotFound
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

func applySubagentSessionUpdateFields(next *Session, in subagentUpsertParams) {
	if next.ProviderSubagent == nil {
		next.ProviderSubagent = &ProviderSubagentMeta{}
	}
	sub := next.ProviderSubagent
	next.Lineage.Kind = LineageKindSubagent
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
		sub.Origin = firstNonEmptyTrimmed(in.opts.Origin, SubagentOriginProviderNative)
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
		next.UserSelection.Model = in.parent.UserSelection.Model
	}
	if effort := strings.TrimSpace(in.opts.ReasoningEffort); effort != "" {
		next.UserSelection.Effort = effort
	} else if next.UserSelection.Effort == "" {
		next.UserSelection.Effort = in.parent.UserSelection.Effort
	}
	if sub.StartedAt == nil && in.opts.StartedAtMs > 0 {
		ts := in.opts.StartedAtMs
		sub.StartedAt = &ts
	}
	nextStatus := strings.TrimSpace(in.opts.Status)
	if nextStatus != "" && (in.opts.AllowReopen || !(IsSubagentSettledStatus(sub.Status) && IsSubagentActiveStatus(nextStatus))) {
		wasSettled := IsSubagentSettledStatus(sub.Status)
		sub.Status = nextStatus
		next.Status = subagentStatusToSessionStatus(nextStatus, next.Status)
		if IsSubagentSettledStatus(nextStatus) {
			next.TurnStartedAt = nil
			if sub.CompletedAt == nil || in.opts.CompletedAtMs > 0 {
				ts := in.opts.CompletedAtMs
				if ts <= 0 {
					ts = in.nowMs
				}
				sub.CompletedAt = &ts
			}
		} else if IsSubagentActiveStatus(nextStatus) {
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
	if pr := truncateWireUTF8Bytes(strings.TrimSpace(in.opts.Prompt), subagentPromptStoreMaxBytes); pr != "" && (sub.Prompt == "" || in.opts.AllowReopen) {
		sub.Prompt = pr
	}
	if res := strings.TrimSpace(in.opts.Result); res != "" && (sub.Result == "" || IsSubagentSettledStatus(sub.Status)) {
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

func buildNewSubagentSession(in subagentUpsertParams) Session {
	origin := firstNonEmptyTrimmed(in.opts.Origin, SubagentOriginProviderNative)
	subStatus := firstNonEmptyTrimmed(in.opts.Status, SubagentStatusSpawning)
	startedAt := in.opts.StartedAtMs
	if startedAt <= 0 {
		startedAt = in.nowMs
	}
	sessStatus := subagentStatusToSessionStatus(subStatus, "running")
	var completedAt, turnStartedAt *int64
	if IsSubagentSettledStatus(subStatus) {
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
	sel := NormalizeExecutionProfile(in.parent.UserSelection)
	sel.Model = firstNonEmptyTrimmed(in.opts.Model, in.parent.UserSelection.Model)
	sel.Effort = firstNonEmptyTrimmed(in.opts.ReasoningEffort, in.parent.UserSelection.Effort)

	sess := Session{
		ID:        newID("sess"),
		ProjectID: in.parent.ProjectID,
		Title:     title,
		TitleAuto: title != "",
		Lineage: SessionLineage{
			ParentSessionID: in.parent.ID,
			Kind:            LineageKindSubagent,
			Role:            in.parent.Lineage.Role,
		},
		ProviderSubagent: &ProviderSubagentMeta{
			Origin:                 origin,
			Status:                 subStatus,
			SubagentID:             in.subagentID,
			TaskType:               strings.TrimSpace(in.opts.TaskType),
			AgentPath:              strings.TrimSpace(in.opts.AgentPath),
			Role:                   strings.TrimSpace(in.opts.Role),
			ParentThreadID:         firstNonEmptyTrimmed(in.parentThreadID, in.parent.ActiveNativeThreadID()),
			ParentTurn:             strings.TrimSpace(in.opts.ParentTurnID),
			Prompt:                 truncateWireUTF8Bytes(strings.TrimSpace(in.opts.Prompt), subagentPromptStoreMaxBytes),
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
		RuntimeMode:     NormalizeRuntimeMode(in.parent.RuntimeMode),
		ProviderThreads: []ProviderThreadBinding{},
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
func (s *Store) UnarchiveSession(sessionID string) (Session, IndexSnapshot, error) {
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
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}

	prev := cloneSession(s.sessions[idx])
	nowMs := s.now().UnixMilli()
	s.sessions[idx].ArchivedAt = nil
	if s.sessions[idx].Status == "archived" || s.sessions[idx].Status == "" {
		s.sessions[idx].Status = "idle"
	}
	s.sessions[idx].UpdatedAt = nowMs
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions[idx] = prev
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
}

// DeleteSession permanently removes a session record from the store.
func (s *Store) DeleteSession(sessionID string) (Session, IndexSnapshot, error) {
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
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}

	deleted := cloneSession(s.sessions[idx])
	prevSessions := cloneSessions(s.sessions)
	s.sessions = append(s.sessions[:idx], s.sessions[idx+1:]...)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = prevSessions
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return deleted, s.snapshotLocked(), nil
}

// UpdateSessionAny mutates an active or archived session atomically under lock.
func (s *Store) UpdateSessionAny(sessionID string, touchUpdatedAt bool, fn func(*Session) bool) (Session, IndexSnapshot, bool, error) {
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
		return Session{}, IndexSnapshot{}, false, ErrSessionNotFound
	}

	prev := cloneSession(s.sessions[idx])
	next := cloneSession(prev)
	if !fn(&next) {
		return cloneSession(prev), s.snapshotLocked(), false, nil
	}
	if touchUpdatedAt {
		next.UpdatedAt = s.now().UnixMilli()
	}
	s.sessions[idx] = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions[idx] = prev
		s.revision--
		return Session{}, IndexSnapshot{}, false, err
	}
	return cloneSession(next), s.snapshotLocked(), true, nil
}

// ImportExternalThread inserts or updates an upstream Codex thread idempotently under projID.
func (s *Store) ImportExternalThread(projID string, rec ThreadImportRecord) (Session, bool, error) {
	return s.ImportExternalThreadWithEngine(projID, rec, EngineCodex)
}

// ImportExternalThreadWithEngine inserts or updates an upstream thread for the specified runtime engine under projID.
func (s *Store) ImportExternalThreadWithEngine(projID string, rec ThreadImportRecord, engine string) (Session, bool, error) {
	normEngine := NormalizeEngine(engine)
	threadID := strings.TrimSpace(rec.ThreadID)
	if threadID == "" {
		return Session{}, false, errors.New("thread_id is required")
	}
	if rec.IsSubagent || strings.TrimSpace(rec.ParentThreadID) != "" {
		return Session{}, false, nil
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
		return Session{}, false, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	for i := range s.sessions {
		if !s.sessions[i].HasNativeThreadID(threadID) || s.sessions[i].EffectiveEngine() != normEngine {
			continue
		}
		prev := cloneSession(s.sessions[i])
		changed := false
		if title := strings.TrimSpace(rec.Title); title != "" &&
			(s.sessions[i].Title == "" || (s.sessions[i].TitleAuto && !rec.TitleAuto)) {
			s.sessions[i].Title = title
			s.sessions[i].TitleAuto = rec.TitleAuto
			changed = true
		}
		if rec.UpdatedAtMs > s.sessions[i].UpdatedAt {
			s.sessions[i].UpdatedAt = rec.UpdatedAtMs
			changed = true
		}
		if rec.Archived && s.sessions[i].ArchivedAt == nil {
			ts := nowMs
			if rec.UpdatedAtMs > 0 {
				ts = rec.UpdatedAtMs
			}
			s.sessions[i].ArchivedAt = &ts
			s.sessions[i].Status = "archived"
			changed = true
		} else if !rec.Archived && s.sessions[i].ArchivedAt != nil {
			s.sessions[i].ArchivedAt = nil
			if s.sessions[i].Status == "archived" || s.sessions[i].Status == "" {
				s.sessions[i].Status = "idle"
			}
			changed = true
		}
		if !changed {
			return cloneSession(s.sessions[i]), false, nil
		}
		s.revision++
		if err := s.saveLocked(); err != nil {
			s.sessions[i] = prev
			s.revision--
			return Session{}, false, err
		}
		return cloneSession(s.sessions[i]), true, nil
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
	sel := NewUserSelectionProfile(normEngine, rec.Model, rec.ReasoningEffort, "")
	sess := Session{
		ID:        newID("sess"),
		ProjectID: projID,
		Title:     strings.TrimSpace(rec.Title),
		TitleAuto: rec.TitleAuto && strings.TrimSpace(rec.Title) != "",
		Lineage: SessionLineage{
			Kind:         LineageKindRoot,
			ForkedFromID: strings.TrimSpace(rec.ForkedFromID),
		},
		UserSelection:   sel,
		RuntimeMode:     RuntimeModeFullAccess,
		ProviderThreads: []ProviderThreadBinding{},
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
		return Session{}, false, err
	}
	return cloneSession(sess), true, nil
}

// SetSubagentWakeTurnID records the parent turn ID started to deliver a child subagent's
// idle wake notification so post-restart hydration preserves its notification presentation.
func (s *Store) SetSubagentWakeTurnID(childSessionID, wakeTurnID string) (Session, IndexSnapshot, bool, error) {
	sid := strings.TrimSpace(childSessionID)
	tid := strings.TrimSpace(wakeTurnID)
	if s == nil || sid == "" || tid == "" {
		return Session{}, IndexSnapshot{}, false, nil
	}
	return s.UpdateSessionAny(sid, false, func(st *Session) bool {
		if !st.IsSubagent() {
			return false
		}
		if st.ProviderSubagent == nil {
			st.ProviderSubagent = &ProviderSubagentMeta{}
		}
		if st.ProviderSubagent.WakeTurnID == tid {
			return false
		}
		st.ProviderSubagent.WakeTurnID = tid
		return true
	})
}

// SetOpeningThreadReadTool records or clears the transient in-memory kong_thread_read override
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
