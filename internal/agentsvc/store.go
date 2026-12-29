//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

var (
	// ErrProjectNotFound indicates the requested project ID does not exist or is archived.
	ErrProjectNotFound = errors.New("project not found")
	// ErrSessionNotFound indicates the requested session ID does not exist or is archived.
	ErrSessionNotFound = errors.New("session not found")
	// ErrInvalidRootPath indicates the project path is empty or not an existing directory.
	ErrInvalidRootPath = errors.New("project root path must be an existing directory")
)

// Store persists Schema v2 projects, sessions, and custom profiles atomically in <StateDir>/kong.db.
type Store struct {
	mu                   sync.RWMutex
	db                   *kongdb.DB
	closed               bool
	fullSavePending      bool // Reconcile changes from a failed best-effort bulk save before the next write.
	revision             uint64
	projects             []agentproto.Project
	sessions             []agentproto.Session
	profiles             []agentproto.ExecutionProfile
	dismissedWarnings    []string
	backgroundSessionIDs []string
	now                  func() time.Time
	mountPath            mountPathFunc
	// lent has the chats of other computers that work on a project here, by
	// session.
	lent map[string]agentproto.LentWorkspace
}

// ErrStoreClosed reports a write attempted after the owning service stopped.
var ErrStoreClosed = errors.New("agent store closed")

// NewStore loads or initializes a Store backed by <StateDir>/kong.db resolved from path.
func NewStore(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return NewStoreWithDB(nil)
	}
	db, err := kongdb.OpenStateDir(path)
	if err != nil {
		return nil, err
	}
	st, err := NewStoreWithDB(db)
	_ = db.Close() // NewStoreWithDB clones its own reference.
	if err != nil {
		return nil, err
	}
	return st, nil
}

// NewStoreWithDB loads or initializes a Store backed by an open *kongdb.DB (or in-memory if db == nil).
func NewStoreWithDB(db *kongdb.DB) (*Store, error) {
	s := &Store{
		db:  db.Clone(),
		now: time.Now,
	}
	if s.db != nil {
		if err := s.loadLocked(); err != nil {
			_ = s.db.Close()
			return nil, err
		}
	}
	return s, nil
}

func normalizeWarningKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		clean := strings.TrimSpace(key)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

// DismissedWarningKeys returns the warning classes the user dismissed for good.
func (s *Store) DismissedWarningKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.dismissedWarnings...)
}

// AddDismissedWarning persists a warning class so it stays hidden across sessions and restarts.
func (s *Store) AddDismissedWarning(key string) (bool, error) {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.dismissedWarnings {
		if existing == clean {
			return false, nil
		}
	}
	prev := append([]string(nil), s.dismissedWarnings...)
	s.dismissedWarnings = normalizeWarningKeys(append(s.dismissedWarnings, clean))
	if err := s.saveLocked(); err != nil {
		s.dismissedWarnings = prev
		return false, err
	}
	return true, nil
}

// Profiles returns cloned persisted custom/overridden ExecutionProfiles.
func (s *Store) Profiles() []agentproto.ExecutionProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]agentproto.ExecutionProfile, len(s.profiles))
	for i := range s.profiles {
		out[i] = s.profiles[i].Clone()
	}
	return out
}

// SetProfiles persists the supplied ExecutionProfiles slice and bumps the store revision.
func (s *Store) SetProfiles(profiles []agentproto.ExecutionProfile) (agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.profiles
	next := make([]agentproto.ExecutionProfile, 0, len(profiles))
	for _, p := range profiles {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		next = append(next, agentproto.NormalizeExecutionProfile(p))
	}
	s.profiles = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.profiles = prev
		s.revision--
		return agentproto.IndexSnapshot{}, err
	}
	return s.snapshotLocked(), nil
}

func (s *Store) loadLocked() error {
	if s.db == nil {
		return nil
	}
	state, err := s.db.LoadAgentStore()
	if err != nil {
		return fmt.Errorf("read agent store from kong.db: %w", err)
	}
	// Changes that only live in this process raise the revision without saving
	// it. Starting at the clock keeps a restarted server from giving revisions
	// a second time, which clients would take for what they have.
	s.revision = max(state.Meta.Revision, uint64(s.now().UnixMilli()))
	s.projects = make([]agentproto.Project, 0, len(state.Projects))
	for _, r := range state.Projects {
		var p agentproto.Project
		if err := json.Unmarshal([]byte(r.DataJSON), &p); err != nil {
			return fmt.Errorf("decode project %s: %w", r.ID, err)
		}
		s.projects = append(s.projects, cloneProject(p))
	}
	s.sessions = make([]agentproto.Session, 0, len(state.Sessions))
	for _, r := range state.Sessions {
		var sess agentproto.Session
		if err := json.Unmarshal([]byte(r.DataJSON), &sess); err != nil {
			return fmt.Errorf("decode session %s: %w", r.ID, err)
		}
		s.sessions = append(s.sessions, agentproto.CloneSession(sess))
	}
	s.profiles = make([]agentproto.ExecutionProfile, 0, len(state.Profiles))
	for _, r := range state.Profiles {
		var p agentproto.ExecutionProfile
		if err := json.Unmarshal([]byte(r.DataJSON), &p); err != nil {
			return fmt.Errorf("decode execution profile %s: %w", r.ID, err)
		}
		if strings.TrimSpace(p.ID) != "" {
			s.profiles = append(s.profiles, agentproto.NormalizeExecutionProfile(p))
		}
	}
	s.dismissedWarnings = normalizeWarningKeys(state.Meta.DismissedWarnings)
	s.backgroundSessionIDs = state.Meta.BackgroundSessionIDs
	if err := s.loadLentLocked(); err != nil {
		return err
	}

	changed := false
	creationProjIDs := make(map[string]bool)
	for i := range s.projects {
		if s.projects[i].IsCreation() {
			creationProjIDs[s.projects[i].ID] = true
			if strings.TrimSpace(s.projects[i].Name) == "" {
				s.projects[i].Name = agentproto.CreationProjectName
				changed = true
			}
		}
	}
	for i := range s.sessions {
		if s.sessions[i].TitlePending {
			s.sessions[i].TitlePending = false
			changed = true
		}
		if s.sessions[i].Lineage.Kind == "" {
			if s.sessions[i].ProviderSubagent != nil {
				s.sessions[i].Lineage.Kind = agentproto.LineageKindSubagent
			} else {
				s.sessions[i].Lineage.Kind = agentproto.LineageKindRoot
			}
			changed = true
		} else if s.sessions[i].Lineage.Kind == "sidechat_retained" {
			s.sessions[i].Lineage.Kind = agentproto.LineageKindSideChatFleeting
			changed = true
		}
		if creationProjIDs[s.sessions[i].ProjectID] && strings.TrimSpace(s.sessions[i].Lineage.Role) == "" {
			s.sessions[i].Lineage.Role = agentproto.SessionRoleCreation
			changed = true
		}
		if wakeParent := strings.TrimSpace(s.sessions[i].Lineage.WakeParentSessionID); wakeParent != "" && wakeParent != s.sessions[i].ID && strings.TrimSpace(s.sessions[i].Lineage.SpawnedBySessionID) == "" {
			s.sessions[i].Lineage.SpawnedBySessionID = wakeParent
			changed = true
		}
		normMode := s.sessions[i].RuntimeModeFor("")
		if s.sessions[i].RuntimeMode != normMode {
			s.sessions[i].RuntimeMode = normMode
			changed = true
		}
		s.sessions[i].UserSelection = agentproto.NormalizeExecutionProfile(s.sessions[i].UserSelection)
		if s.sessions[i].ProviderThreads == nil {
			s.sessions[i].ProviderThreads = []agentproto.ProviderThreadBinding{}
		}
		if sm := s.sessions[i].ProviderSubagent; sm != nil && len(sm.Prompt) > agentproto.SubagentPromptStoreMaxBytes {
			sm.Prompt = agentproto.TruncateWireUTF8Bytes(sm.Prompt, agentproto.SubagentPromptStoreMaxBytes)
			changed = true
		}
	}
	if changed {
		s.fullSavePending = s.saveLocked() != nil
	}
	return nil
}

func (s *Store) agentStoreMetaLocked() kongdb.AgentStoreMeta {
	return kongdb.AgentStoreMeta{
		Revision:             s.revision,
		DismissedWarnings:    s.dismissedWarnings,
		BackgroundSessionIDs: s.backgroundSessionIDs,
	}
}

func sessionRow(sess *agentproto.Session, idx int, background bool, nowMs int64) (kongdb.SessionRow, error) {
	cp := *sess
	cp.TopPending = nil
	raw, err := json.Marshal(&cp)
	if err != nil {
		return kongdb.SessionRow{}, fmt.Errorf("encode session %s: %w", sess.ID, err)
	}
	updatedAt := sess.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = nowMs
	}
	return kongdb.SessionRow{
		ID:          sess.ID,
		ProjectID:   sess.ProjectID,
		Provider:    agentproto.EngineForProfile(sess.UserSelection),
		Status:      sess.Status,
		Archived:    sess.ArchivedAt != nil,
		Background:  background,
		SortOrder:   idx,
		DataJSON:    string(raw),
		UpdatedAtMs: updatedAt,
	}, nil
}

func (s *Store) saveSessionLocked(idx int) error {
	return s.writeSessionLocked(idx, false)
}

func (s *Store) writeSessionLocked(idx int, insert bool) error {
	if s.closed || s.fullSavePending {
		return s.saveLocked()
	}
	if s.db == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()
	sess := &s.sessions[idx]
	row, err := sessionRow(sess, idx, slices.Contains(s.backgroundSessionIDs, sess.ID), nowMs)
	if err != nil {
		return err
	}
	return s.db.SaveAgentSession(row, s.agentStoreMetaLocked(), nowMs, insert)
}

func (s *Store) appendSessionLocked(sess *agentproto.Session) error {
	if err := s.placeSessionLocked(sess); err != nil {
		return err
	}
	idx := len(s.sessions)
	s.sessions = append(s.sessions, agentproto.CloneSession(*sess))
	s.revision++
	if err := s.writeSessionLocked(idx, true); err != nil {
		s.sessions = s.sessions[:idx]
		s.revision--
		return err
	}
	return nil
}

func (s *Store) replaceSessionLocked(idx int, next agentproto.Session) error {
	prev := s.sessions[idx]
	s.sessions[idx] = next
	s.revision++
	var err error
	if prev.ID == next.ID {
		err = s.saveSessionLocked(idx)
	} else {
		// Identity changes require removing the old key as well as saving the new row.
		err = s.saveLocked()
	}
	if err != nil {
		s.sessions[idx] = prev
		s.revision--
	}
	return err
}

func (s *Store) saveLocked() error {
	if s.closed {
		return ErrStoreClosed
	}
	if s.db == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()
	bgSet := make(map[string]bool, len(s.backgroundSessionIDs))
	for _, id := range s.backgroundSessionIDs {
		bgSet[id] = true
	}

	projRows := make([]kongdb.ProjectRow, 0, len(s.projects))
	for i, p := range s.projects {
		raw, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("encode project %s: %w", p.ID, err)
		}
		upd := p.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		projRows = append(projRows, kongdb.ProjectRow{
			ID:          p.ID,
			Name:        p.Name,
			RootPath:    p.RootPath,
			SortOrder:   i,
			Archived:    p.ArchivedAt != nil,
			DataJSON:    string(raw),
			UpdatedAtMs: upd,
		})
	}

	sessRows := make([]kongdb.SessionRow, 0, len(s.sessions))
	for i := range s.sessions {
		sess := &s.sessions[i]
		row, err := sessionRow(sess, i, bgSet[sess.ID], nowMs)
		if err != nil {
			return err
		}
		sessRows = append(sessRows, row)
	}

	profRows := make([]kongdb.ExecutionProfileRow, 0, len(s.profiles))
	for _, ep := range s.profiles {
		raw, err := json.Marshal(ep)
		if err != nil {
			return fmt.Errorf("encode execution profile %s: %w", ep.ID, err)
		}
		profRows = append(profRows, kongdb.ExecutionProfileRow{
			ID:          ep.ID,
			DataJSON:    string(raw),
			UpdatedAtMs: nowMs,
		})
	}

	if err := s.db.SaveAgentStore(kongdb.AgentStoreState{
		Meta:        s.agentStoreMetaLocked(),
		Projects:    projRows,
		Sessions:    sessRows,
		Profiles:    profRows,
		UpdatedAtMs: nowMs,
	}); err != nil {
		return err
	}
	s.fullSavePending = false
	return nil
}

// Close prevents further persistence after its service has stopped. It
// keeps the revision runtime changes advanced without a write, so the next
// process continues above every revision clients have seen.
func (s *Store) Close() error {
	s.mu.Lock()
	s.closed = true
	db := s.db
	s.db = nil
	meta := s.agentStoreMetaLocked()
	nowMs := s.now().UnixMilli()
	s.mu.Unlock()
	if db != nil {
		_ = db.SaveAgentStoreMeta(meta, nowMs)
		return db.Close()
	}
	return nil
}

// Snapshot returns a consistent copy of active projects, their sessions, and custom profiles.
func (s *Store) Snapshot() agentproto.IndexSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

// snapshotActive returns the same index but omits archived sessions before cloning.
func (s *Store) snapshotActive() agentproto.IndexSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.buildSnapshotLocked(false)
}

// BumpRuntimeRevisionSnapshot advances the in-memory index revision for
// runtime-projected changes (such as background tasks or pending approvals)
// and returns a consistent snapshot without writing to disk.
func (s *Store) BumpRuntimeRevisionSnapshot() agentproto.IndexSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	return s.snapshotLocked()
}

func (s *Store) snapshotLocked() agentproto.IndexSnapshot {
	return s.buildSnapshotLocked(true)
}

func (s *Store) buildSnapshotLocked(includeArchived bool) agentproto.IndexSnapshot {
	projects := make([]agentproto.Project, 0, len(s.projects))
	var references []agentproto.Project
	activeProjects := make(map[string]struct{}, len(s.projects))
	for _, p := range s.projects {
		if p.ArchivedAt != nil {
			continue
		}
		activeProjects[p.ID] = struct{}{}
		if p.IsElsewhere() {
			references = append(references, cloneProject(p))
			continue
		}
		projects = append(projects, cloneProject(p))
	}
	sort.SliceStable(projects, func(i, j int) bool {
		pi, pj := projects[i], projects[j]
		iPinned := pi.PinnedAt != nil
		jPinned := pj.PinnedAt != nil
		if iPinned != jPinned {
			return iPinned
		}
		if iPinned && jPinned && *pi.PinnedAt != *pj.PinnedAt {
			return *pi.PinnedAt < *pj.PinnedAt
		}
		if pi.CreatedAt != pj.CreatedAt {
			return pi.CreatedAt < pj.CreatedAt
		}
		return pi.ID < pj.ID
	})

	sessions, archivedSessions := s.snapshotSessionsLocked(activeProjects, includeArchived)

	var profiles []agentproto.ExecutionProfile
	if len(s.profiles) > 0 {
		profiles = make([]agentproto.ExecutionProfile, len(s.profiles))
		for i := range s.profiles {
			profiles[i] = s.profiles[i].Clone()
		}
	}

	return agentproto.IndexSnapshot{
		Projects:         projects,
		ProjectRefs:      references,
		Sessions:         sessions,
		ArchivedSessions: archivedSessions,
		Profiles:         profiles,
		Revision:         s.revision,
	}
}

// snapshotSessionsLocked sorts pointers under the store lock, then clones once
// into exactly sized, independently owned active and archived slices.
func (s *Store) snapshotSessionsLocked(activeProjects map[string]struct{}, includeArchived bool) ([]agentproto.Session, []agentproto.Session) {
	var rows []*agentproto.Session
	if includeArchived {
		rows = make([]*agentproto.Session, 0, len(s.sessions))
	}
	activeCount := 0
	for i := range s.sessions {
		sess := &s.sessions[i]
		if sess.ArchivedAt != nil && !includeArchived {
			continue
		}
		if _, ok := activeProjects[sess.ProjectID]; !ok {
			continue
		}
		rows = append(rows, sess)
		if sess.ArchivedAt == nil {
			activeCount++
		}
	}
	slices.SortStableFunc(rows, func(a, b *agentproto.Session) int {
		if a.ArchivedAt != nil {
			if b.ArchivedAt == nil {
				return 1
			}
			if byArchive := cmp.Compare(*b.ArchivedAt, *a.ArchivedAt); byArchive != 0 {
				return byArchive
			}
		} else if b.ArchivedAt != nil {
			return -1
		}
		if byUpdate := cmp.Compare(b.UpdatedAt, a.UpdatedAt); byUpdate != 0 {
			return byUpdate
		}
		return strings.Compare(a.ID, b.ID)
	})
	sessions := make([]agentproto.Session, activeCount)
	for i, sess := range rows[:activeCount] {
		sessions[i] = agentproto.CloneSession(*sess)
	}
	var archived []agentproto.Session
	if activeCount < len(rows) {
		archived = make([]agentproto.Session, len(rows)-activeCount)
		for i, sess := range rows[activeCount:] {
			archived[i] = agentproto.CloneSession(*sess)
		}
	}
	return sessions, archived
}

// AddProject registers a workspace folder or returns the existing active project for that path.
func (s *Store) AddProject(name, rootPath string) (agentproto.Project, agentproto.IndexSnapshot, bool, error) {
	return s.addProjectWithMeta(name, rootPath, nil)
}

// EnsureCreationProject registers or promotes the isolated Creation Mode workspace project with system metadata.
func (s *Store) EnsureCreationProject(name, rootPath string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		name = agentproto.CreationProjectName
	}
	proj, snap, _, err := s.addProjectWithMeta(name, rootPath, map[string]string{
		agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation,
	})
	return proj, snap, err
}

func (s *Store) addProjectWithMeta(name, rootPath string, meta map[string]string) (agentproto.Project, agentproto.IndexSnapshot, bool, error) {
	cleaned, err := normalizeProjectPath(rootPath)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, false, err
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		trimmedName = filepath.Base(cleaned)
		if trimmedName == "" || trimmedName == string(filepath.Separator) {
			trimmedName = cleaned
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	for i := range s.projects {
		if s.projects[i].ArchivedAt == nil && !s.projects[i].IsElsewhere() && sameCleanPath(s.projects[i].RootPath, cleaned) {
			needSave := false
			for k, v := range meta {
				if s.projects[i].Meta == nil || s.projects[i].Meta[k] != v {
					if s.projects[i].Meta == nil {
						s.projects[i].Meta = make(map[string]string, len(meta))
					}
					s.projects[i].Meta[k] = v
					needSave = true
				}
			}
			if trimmedName != "" && len(meta) > 0 && s.projects[i].Name != trimmedName {
				s.projects[i].Name = trimmedName
				needSave = true
			}
			if needSave {
				prev := cloneProject(s.projects[i])
				s.projects[i].UpdatedAt = nowMs
				s.revision++
				if err := s.saveLocked(); err != nil {
					s.projects[i] = prev
					s.revision--
					return agentproto.Project{}, agentproto.IndexSnapshot{}, false, err
				}
			}
			return cloneProject(s.projects[i]), s.snapshotLocked(), false, nil
		}
	}

	var metaCopy map[string]string
	if len(meta) > 0 {
		metaCopy = make(map[string]string, len(meta))
		for k, v := range meta {
			metaCopy[k] = v
		}
	}
	for _, existing := range s.projects {
		if existing.CreatedAt >= nowMs {
			nowMs = existing.CreatedAt + 1
		}
	}
	p := agentproto.Project{
		ID:        newID("proj"),
		Name:      trimmedName,
		RootPath:  cleaned,
		CreatedAt: nowMs,
		UpdatedAt: nowMs,
		Meta:      metaCopy,
	}
	s.projects = append(s.projects, p)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects = s.projects[:len(s.projects)-1]
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, false, err
	}
	return cloneProject(p), s.snapshotLocked(), true, nil
}

// SetProjectPinned updates a project's pinned state and persists the store.
func (s *Store) SetProjectPinned(projectID string, pinned bool) (agentproto.Project, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	prev := cloneProject(s.projects[idx])
	nowMs := s.now().UnixMilli()
	changed := false
	if pinned {
		if s.projects[idx].PinnedAt == nil {
			s.projects[idx].PinnedAt = &nowMs
			s.projects[idx].UpdatedAt = nowMs
			changed = true
		}
	} else if s.projects[idx].PinnedAt != nil {
		s.projects[idx].PinnedAt = nil
		s.projects[idx].UpdatedAt = nowMs
		changed = true
	}
	if !changed {
		return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
	}

	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// SetProjectScripts replaces a project's configured scripts after normalizing and validating entries.
func (s *Store) SetProjectScripts(projectID string, scripts []agentproto.ProjectScript) (agentproto.Project, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	cleaned := make([]agentproto.ProjectScript, 0, len(scripts))
	seenIDs := make(map[string]struct{}, len(scripts))
	for _, sc := range scripts {
		name := strings.TrimSpace(sc.Name)
		cmd := strings.TrimSpace(sc.Command)
		if name == "" || cmd == "" {
			return agentproto.Project{}, agentproto.IndexSnapshot{}, errors.New("script name and command are required")
		}
		id := strings.TrimSpace(sc.ID)
		if id == "" {
			id = newID("scr")
		}
		for {
			if _, dup := seenIDs[id]; !dup {
				break
			}
			id = newID("scr")
		}
		seenIDs[id] = struct{}{}
		cleaned = append(cleaned, agentproto.ProjectScript{
			ID:                  id,
			Name:                name,
			Command:             cmd,
			Icon:                agentproto.NormalizeProjectScriptIcon(sc.Icon),
			RunOnWorktreeCreate: sc.RunOnWorktreeCreate,
			Async:               sc.Async,
		})
	}
	if len(cleaned) == 0 {
		cleaned = nil
	}

	prev := cloneProject(s.projects[idx])
	nowMs := s.now().UnixMilli()
	s.projects[idx].Scripts = cleaned
	s.projects[idx].UpdatedAt = nowMs

	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// RemoveProject archives a project and its child sessions from active views.
func (s *Store) RemoveProject(projectID string) (agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	prevProj := cloneProject(s.projects[idx])
	prevSessions := agentproto.CloneSessions(s.sessions)

	s.projects[idx].ArchivedAt = &nowMs
	s.projects[idx].PinnedAt = nil
	s.projects[idx].UpdatedAt = nowMs
	for i := range s.sessions {
		if s.sessions[i].ProjectID == projectID && s.sessions[i].ArchivedAt == nil {
			s.sessions[i].ArchivedAt = &nowMs
			s.sessions[i].Status = "archived"
			s.sessions[i].TurnStartedAt = nil
			s.sessions[i].PinnedAt = nil
			s.sessions[i].PinOrderKey = ""
			s.sessions[i].SettledAt = nil
			s.sessions[i].UpdatedAt = nowMs
		}
	}
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prevProj
		s.sessions = prevSessions
		s.revision--
		return agentproto.IndexSnapshot{}, err
	}
	return s.snapshotLocked(), nil
}

// CreateSession adds a new session under an active project with default full-access RuntimeMode.
func (s *Store) CreateSession(projectID, title, model, effort string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox adds a new session under an active project with the specified RuntimeMode.
func (s *Store) CreateSessionWithSandbox(projectID, title, model, effort, runtimeMode string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
	})
}

// CreateSessionWithOptions adds a new Schema v2 session under an active project.
func (s *Store) CreateSessionWithOptions(opts agentproto.CreateSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	isCreationProj := false
	for i := range s.projects {
		if s.projects[i].ID == opts.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			isCreationProj = s.projects[i].IsCreation()
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	role := strings.TrimSpace(opts.Role)
	if role == "" && isCreationProj {
		role = agentproto.SessionRoleCreation
	}
	lineage := agentproto.SessionLineage{
		Kind: agentproto.LineageKindRoot,
		Role: role,
	}
	if opts.Lineage != nil {
		lineage = *opts.Lineage
		if lineage.Kind == "" {
			lineage.Kind = agentproto.LineageKindRoot
		}
		if lineage.Role == "" {
			lineage.Role = role
		}
		lineage.SpawnedBySessionID = strings.TrimSpace(lineage.SpawnedBySessionID)
		lineage.WakeParentSessionID = strings.TrimSpace(lineage.WakeParentSessionID)
		if lineage.SpawnedBySessionID == "" && lineage.WakeParentSessionID != "" {
			lineage.SpawnedBySessionID = lineage.WakeParentSessionID
		}
	}

	nowMs := s.now().UnixMilli()
	sess := agentproto.Session{
		ID:              newID("sess"),
		ProjectID:       opts.ProjectID,
		Title:           strings.TrimSpace(opts.Title),
		TitleAuto:       opts.TitleAuto && strings.TrimSpace(opts.Title) != "",
		Lineage:         lineage,
		UserSelection:   opts.Selection(),
		RuntimeMode:     agentproto.NormalizeRuntimeMode(opts.RuntimeMode),
		WorktreeLeaseID: strings.TrimSpace(opts.WorktreeLeaseID),
		WorktreePath:    strings.TrimSpace(opts.WorktreePath),
		ScheduledTaskID: strings.TrimSpace(opts.ScheduledTaskID),
		BotID:           strings.TrimSpace(opts.BotID),
		BotHost:         strings.TrimSpace(opts.BotHost),
		Helper:          opts.Helper.Clone(),
		Issue:           opts.Issue.Clone(),
		ProviderThreads: []agentproto.ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	sess.Talk = opts.Talk
	if err := s.appendSessionLocked(&sess); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(sess), s.snapshotLocked(), nil
}

// FindLatestSessionByRole returns the most recently updated active session matching role.
func (s *Store) FindLatestSessionByRole(role string) (agentproto.Session, bool) {
	want := strings.TrimSpace(role)
	if want == "" {
		return agentproto.Session{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	activeProjects := make(map[string]struct{}, len(s.projects))
	for i := range s.projects {
		if s.projects[i].ArchivedAt == nil {
			activeProjects[s.projects[i].ID] = struct{}{}
		}
	}

	var best agentproto.Session
	found := false
	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ArchivedAt != nil || sess.Lineage.Role != want {
			continue
		}
		if _, ok := activeProjects[sess.ProjectID]; !ok {
			continue
		}
		if !found || sess.UpdatedAt > best.UpdatedAt || (sess.UpdatedAt == best.UpdatedAt && sess.ID < best.ID) {
			best = agentproto.CloneSession(sess)
			found = true
		}
	}
	return best, found
}

// FindProject looks up an active project of this computer by ID.
func (s *Store) FindProject(projectID string) (agentproto.Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].ArchivedAt == nil && !s.projects[i].IsElsewhere() {
			return cloneProject(s.projects[i]), true
		}
	}
	return agentproto.Project{}, false
}

// FindSession looks up an active session and its parent project.
func (s *Store) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := &s.sessions[i] // in place: a chat is large and most are not the one
		if sess.ID != sessionID || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return agentproto.CloneSession(*sess), projectSeenBy(sess, s.projects[j]), true
			}
		}
	}
	return agentproto.Session{}, agentproto.Project{}, false
}

// FindSessionByThreadID looks up an active session associated with a native provider thread ID.
func (s *Store) FindSessionByThreadID(threadID string) (agentproto.Session, agentproto.Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := &s.sessions[i] // in place: a chat is large and most are not the one
		if !sess.HasNativeThreadID(threadID) || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return agentproto.CloneSession(*sess), projectSeenBy(sess, s.projects[j]), true
			}
		}
	}
	return agentproto.Session{}, agentproto.Project{}, false
}
