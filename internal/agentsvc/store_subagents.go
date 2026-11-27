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
		a.RemoteThreadID == b.RemoteThreadID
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

	parentIdx := -1
	parentSessID := strings.TrimSpace(opts.ParentSessionID)
	parentThreadID := strings.TrimSpace(opts.ParentThreadID)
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
		return Session{}, IndexSnapshot{}, false, ErrSessionNotFound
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
		return Session{}, IndexSnapshot{}, false, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	existingIdx := -1
	for i := range s.sessions {
		sess := s.sessions[i]
		if threadID != "" && sess.HasNativeThreadID(threadID) {
			existingIdx = i
			break
		}
		if subagentID != "" && sess.ProviderSubagent != nil && sess.ProviderSubagent.SubagentID == subagentID {
			existingIdx = i
			break
		}
	}

	if existingIdx >= 0 {
		prev := cloneSession(s.sessions[existingIdx])
		next := cloneSession(prev)
		if next.ProviderSubagent == nil {
			next.ProviderSubagent = &ProviderSubagentMeta{}
		}
		sub := next.ProviderSubagent
		next.Lineage.Kind = LineageKindSubagent
		if next.Lineage.ParentSessionID == "" {
			next.Lineage.ParentSessionID = parent.ID
		}
		if next.Lineage.Role == "" && parent.Lineage.Role != "" {
			next.Lineage.Role = parent.Lineage.Role
		}
		if next.ActiveNativeThreadID() == "" && threadID != "" {
			next.BindProviderThread(next.UserSelection.Driver, next.UserSelection.ProviderInstanceID, next.UserSelection.ServerID, threadID, nowMs)
		}
		if sub.ParentThreadID == "" {
			sub.ParentThreadID = firstNonEmptyTrimmed(parentThreadID, parent.ActiveNativeThreadID())
		}
		if sub.ParentTurn == "" && strings.TrimSpace(opts.ParentTurnID) != "" {
			sub.ParentTurn = strings.TrimSpace(opts.ParentTurnID)
		}
		if sub.Origin == "" {
			sub.Origin = firstNonEmptyTrimmed(opts.Origin, SubagentOriginProviderNative)
		}
		if sub.SubagentID == "" && subagentID != "" {
			sub.SubagentID = subagentID
		}
		if path := strings.TrimSpace(opts.AgentPath); path != "" && path != "/root" && (sub.AgentPath == "" || sub.AgentPath == "/root") {
			sub.AgentPath = path
		}
		if role := strings.TrimSpace(opts.Role); role != "" && sub.Role == "" {
			sub.Role = role
		}
		if title := strings.TrimSpace(opts.Title); title != "" && (next.Title == "" || (next.TitleAuto && next.Title != title)) {
			next.Title = title
			next.TitleAuto = true
		}
		if model := strings.TrimSpace(opts.Model); model != "" {
			next.UserSelection.Model = model
		} else if next.UserSelection.Model == "" {
			next.UserSelection.Model = parent.UserSelection.Model
		}
		if effort := strings.TrimSpace(opts.ReasoningEffort); effort != "" {
			next.UserSelection.Effort = effort
		} else if next.UserSelection.Effort == "" {
			next.UserSelection.Effort = parent.UserSelection.Effort
		}
		if sub.StartedAt == nil && opts.StartedAtMs > 0 {
			ts := opts.StartedAtMs
			sub.StartedAt = &ts
		}
		nextStatus := strings.TrimSpace(opts.Status)
		if nextStatus != "" && !(IsSubagentSettledStatus(sub.Status) && IsSubagentActiveStatus(nextStatus)) {
			sub.Status = nextStatus
			next.Status = subagentStatusToSessionStatus(nextStatus, next.Status)
			if IsSubagentSettledStatus(nextStatus) {
				next.TurnStartedAt = nil
				if sub.CompletedAt == nil || opts.CompletedAtMs > 0 {
					ts := opts.CompletedAtMs
					if ts <= 0 {
						ts = nowMs
					}
					sub.CompletedAt = &ts
				}
			} else if IsSubagentActiveStatus(nextStatus) {
				sub.CompletedAt = nil
				if next.TurnStartedAt == nil {
					ts := opts.StartedAtMs
					if ts <= 0 {
						ts = nowMs
					}
					next.TurnStartedAt = &ts
				}
			}
		}
		if pr := truncateWireUTF8Bytes(strings.TrimSpace(opts.Prompt), subagentPromptStoreMaxBytes); pr != "" && sub.Prompt == "" {
			sub.Prompt = pr
		}
		if res := strings.TrimSpace(opts.Result); res != "" && (sub.Result == "" || IsSubagentSettledStatus(sub.Status)) {
			sub.Result = res
		}
		if v := strings.TrimSpace(opts.WorktreePath); v != "" {
			sub.WorktreePath = v
		}
		if v := strings.TrimSpace(opts.Branch); v != "" {
			sub.Branch = v
		}
		if v := strings.TrimSpace(opts.RemoteEnvironmentID); v != "" {
			sub.RemoteEnvironmentID = v
		}
		if v := strings.TrimSpace(opts.RemoteEnvironmentLabel); v != "" {
			sub.RemoteEnvironmentLabel = v
		}
		if v := strings.TrimSpace(opts.RemoteThreadID); v != "" {
			sub.RemoteThreadID = v
		}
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

	origin := firstNonEmptyTrimmed(opts.Origin, SubagentOriginProviderNative)
	subStatus := firstNonEmptyTrimmed(opts.Status, SubagentStatusSpawning)
	startedAt := opts.StartedAtMs
	if startedAt <= 0 {
		startedAt = nowMs
	}
	sessStatus := subagentStatusToSessionStatus(subStatus, "running")
	var completedAt, turnStartedAt *int64
	if IsSubagentSettledStatus(subStatus) {
		ts := opts.CompletedAtMs
		if ts <= 0 {
			ts = nowMs
		}
		completedAt = &ts
	} else {
		ts := startedAt
		turnStartedAt = &ts
	}
	title := strings.TrimSpace(opts.Title)
	sel := NormalizeExecutionProfile(parent.UserSelection)
	sel.Model = firstNonEmptyTrimmed(opts.Model, parent.UserSelection.Model)
	sel.Effort = firstNonEmptyTrimmed(opts.ReasoningEffort, parent.UserSelection.Effort)

	sess := Session{
		ID:        newID("sess"),
		ProjectID: parent.ProjectID,
		Title:     title,
		TitleAuto: title != "",
		Lineage: SessionLineage{
			ParentSessionID: parent.ID,
			Kind:            LineageKindSubagent,
			Role:            parent.Lineage.Role,
		},
		ProviderSubagent: &ProviderSubagentMeta{
			Origin:                 origin,
			Status:                 subStatus,
			SubagentID:             subagentID,
			AgentPath:              strings.TrimSpace(opts.AgentPath),
			Role:                   strings.TrimSpace(opts.Role),
			ParentThreadID:         firstNonEmptyTrimmed(parentThreadID, parent.ActiveNativeThreadID()),
			ParentTurn:             strings.TrimSpace(opts.ParentTurnID),
			Prompt:                 truncateWireUTF8Bytes(strings.TrimSpace(opts.Prompt), subagentPromptStoreMaxBytes),
			Result:                 strings.TrimSpace(opts.Result),
			StartedAt:              &startedAt,
			CompletedAt:            completedAt,
			WorktreePath:           strings.TrimSpace(opts.WorktreePath),
			Branch:                 strings.TrimSpace(opts.Branch),
			RemoteEnvironmentID:    strings.TrimSpace(opts.RemoteEnvironmentID),
			RemoteEnvironmentLabel: strings.TrimSpace(opts.RemoteEnvironmentLabel),
			RemoteThreadID:         strings.TrimSpace(opts.RemoteThreadID),
		},
		UserSelection:   sel,
		RuntimeMode:     NormalizeRuntimeMode(parent.RuntimeMode),
		ProviderThreads: []ProviderThreadBinding{},
		Status:          sessStatus,
		CreatedAt:       startedAt,
		UpdatedAt:       nowMs,
		TurnStartedAt:   turnStartedAt,
		ArchivedAt:      slices.Clone([]*int64{parent.ArchivedAt})[0],
	}
	if sess.ArchivedAt != nil {
		v := *sess.ArchivedAt
		sess.ArchivedAt = &v
	}
	if threadID != "" {
		sess.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, threadID, startedAt)
	}
	s.sessions = append(s.sessions, sess)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, false, err
	}
	return cloneSession(sess), s.snapshotLocked(), true, nil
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
