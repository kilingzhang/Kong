//go:build !ios && !android

package agentsvc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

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
	revision             uint64
	projects             []Project
	sessions             []Session
	profiles             []ExecutionProfile
	dismissedWarnings    []string
	backgroundSessionIDs []string
	now                  func() time.Time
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
func (s *Store) Profiles() []ExecutionProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ExecutionProfile, len(s.profiles))
	for i := range s.profiles {
		out[i] = s.profiles[i].Clone()
	}
	return out
}

// SetProfiles persists the supplied ExecutionProfiles slice and bumps the store revision.
func (s *Store) SetProfiles(profiles []ExecutionProfile) (IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.profiles
	next := make([]ExecutionProfile, 0, len(profiles))
	for _, p := range profiles {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		next = append(next, NormalizeExecutionProfile(p))
	}
	s.profiles = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.profiles = prev
		s.revision--
		return IndexSnapshot{}, err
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
	s.revision = state.Meta.Revision
	s.projects = make([]Project, 0, len(state.Projects))
	for _, r := range state.Projects {
		var p Project
		if err := json.Unmarshal([]byte(r.DataJSON), &p); err != nil {
			return fmt.Errorf("decode project %s: %w", r.ID, err)
		}
		s.projects = append(s.projects, cloneProject(p))
	}
	s.sessions = make([]Session, 0, len(state.Sessions))
	for _, r := range state.Sessions {
		var sess Session
		if err := json.Unmarshal([]byte(r.DataJSON), &sess); err != nil {
			return fmt.Errorf("decode session %s: %w", r.ID, err)
		}
		s.sessions = append(s.sessions, cloneSession(sess))
	}
	s.profiles = make([]ExecutionProfile, 0, len(state.Profiles))
	for _, r := range state.Profiles {
		var p ExecutionProfile
		if err := json.Unmarshal([]byte(r.DataJSON), &p); err != nil {
			return fmt.Errorf("decode execution profile %s: %w", r.ID, err)
		}
		if strings.TrimSpace(p.ID) != "" {
			s.profiles = append(s.profiles, NormalizeExecutionProfile(p))
		}
	}
	s.dismissedWarnings = normalizeWarningKeys(state.Meta.DismissedWarnings)
	s.backgroundSessionIDs = state.Meta.BackgroundSessionIDs

	changed := false
	creationProjIDs := make(map[string]bool)
	for i := range s.projects {
		if s.projects[i].IsCreation() {
			creationProjIDs[s.projects[i].ID] = true
			if strings.TrimSpace(s.projects[i].Name) == "" {
				s.projects[i].Name = CreationProjectName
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
				s.sessions[i].Lineage.Kind = LineageKindSubagent
			} else {
				s.sessions[i].Lineage.Kind = LineageKindRoot
			}
			changed = true
		}
		if creationProjIDs[s.sessions[i].ProjectID] && strings.TrimSpace(s.sessions[i].Lineage.Role) == "" {
			s.sessions[i].Lineage.Role = SessionRoleCreation
			changed = true
		}
		normMode := NormalizeRuntimeMode(s.sessions[i].RuntimeMode)
		if s.sessions[i].RuntimeMode != normMode {
			s.sessions[i].RuntimeMode = normMode
			changed = true
		}
		s.sessions[i].UserSelection = NormalizeExecutionProfile(s.sessions[i].UserSelection)
		if s.sessions[i].ProviderThreads == nil {
			s.sessions[i].ProviderThreads = []ProviderThreadBinding{}
		}
		if sm := s.sessions[i].ProviderSubagent; sm != nil && len(sm.Prompt) > subagentPromptStoreMaxBytes {
			sm.Prompt = truncateWireUTF8Bytes(sm.Prompt, subagentPromptStoreMaxBytes)
			changed = true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
	return nil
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
	for i, sess := range s.sessions {
		raw, err := json.Marshal(sess)
		if err != nil {
			return fmt.Errorf("encode session %s: %w", sess.ID, err)
		}
		upd := sess.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		sessRows = append(sessRows, kongdb.SessionRow{
			ID:          sess.ID,
			ProjectID:   sess.ProjectID,
			Provider:    EngineForProfile(sess.UserSelection),
			Status:      sess.Status,
			Archived:    sess.ArchivedAt != nil,
			Background:  bgSet[sess.ID],
			SortOrder:   i,
			DataJSON:    string(raw),
			UpdatedAtMs: upd,
		})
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

	return s.db.SaveAgentStore(kongdb.AgentStoreState{
		Meta: kongdb.AgentStoreMeta{
			Revision:             s.revision,
			DismissedWarnings:    s.dismissedWarnings,
			BackgroundSessionIDs: s.backgroundSessionIDs,
		},
		Projects:    projRows,
		Sessions:    sessRows,
		Profiles:    profRows,
		UpdatedAtMs: nowMs,
	})
}

// Close prevents further persistence after its service has stopped.
func (s *Store) Close() error {
	s.mu.Lock()
	s.closed = true
	db := s.db
	s.db = nil
	s.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

// Snapshot returns a consistent copy of active projects, sessions, and custom profiles.
func (s *Store) Snapshot() IndexSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

func (s *Store) snapshotLocked() IndexSnapshot {
	projects := make([]Project, 0, len(s.projects))
	activeProjects := make(map[string]struct{}, len(s.projects))
	for _, p := range s.projects {
		if p.ArchivedAt != nil {
			continue
		}
		activeProjects[p.ID] = struct{}{}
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

	sessions := make([]Session, 0, len(s.sessions))
	var archivedSessions []Session
	for _, sess := range s.sessions {
		if _, ok := activeProjects[sess.ProjectID]; !ok {
			continue
		}
		if sess.ArchivedAt != nil {
			archivedSessions = append(archivedSessions, cloneSession(sess))
			continue
		}
		sessions = append(sessions, cloneSession(sess))
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		if sessions[i].UpdatedAt != sessions[j].UpdatedAt {
			return sessions[i].UpdatedAt > sessions[j].UpdatedAt
		}
		return sessions[i].ID < sessions[j].ID
	})
	sort.SliceStable(archivedSessions, func(i, j int) bool {
		var ai, aj int64
		if archivedSessions[i].ArchivedAt != nil {
			ai = *archivedSessions[i].ArchivedAt
		}
		if archivedSessions[j].ArchivedAt != nil {
			aj = *archivedSessions[j].ArchivedAt
		}
		if ai != aj {
			return ai > aj
		}
		if archivedSessions[i].UpdatedAt != archivedSessions[j].UpdatedAt {
			return archivedSessions[i].UpdatedAt > archivedSessions[j].UpdatedAt
		}
		return archivedSessions[i].ID < archivedSessions[j].ID
	})

	var profiles []ExecutionProfile
	if len(s.profiles) > 0 {
		profiles = make([]ExecutionProfile, len(s.profiles))
		for i := range s.profiles {
			profiles[i] = s.profiles[i].Clone()
		}
	}

	return IndexSnapshot{
		Projects:         projects,
		Sessions:         sessions,
		ArchivedSessions: archivedSessions,
		Profiles:         profiles,
		Revision:         s.revision,
	}
}

// AddProject registers a workspace folder or returns the existing active project for that path.
func (s *Store) AddProject(name, rootPath string) (Project, IndexSnapshot, bool, error) {
	return s.addProjectWithMeta(name, rootPath, nil)
}

// EnsureCreationProject registers or promotes the isolated Creation Mode workspace project with system metadata.
func (s *Store) EnsureCreationProject(name, rootPath string) (Project, IndexSnapshot, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		name = CreationProjectName
	}
	proj, snap, _, err := s.addProjectWithMeta(name, rootPath, map[string]string{
		ProjectMetaSystemKey: SessionRoleCreation,
	})
	return proj, snap, err
}

func (s *Store) addProjectWithMeta(name, rootPath string, meta map[string]string) (Project, IndexSnapshot, bool, error) {
	cleaned, err := normalizeProjectPath(rootPath)
	if err != nil {
		return Project{}, IndexSnapshot{}, false, err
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
		if s.projects[i].ArchivedAt == nil && sameCleanPath(s.projects[i].RootPath, cleaned) {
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
					return Project{}, IndexSnapshot{}, false, err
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
	p := Project{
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
		return Project{}, IndexSnapshot{}, false, err
	}
	return cloneProject(p), s.snapshotLocked(), true, nil
}

// SetProjectPinned updates a project's pinned state and persists the store.
func (s *Store) SetProjectPinned(projectID string, pinned bool) (Project, IndexSnapshot, error) {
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
		return Project{}, IndexSnapshot{}, ErrProjectNotFound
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
		return Project{}, IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// SetProjectScripts replaces a project's configured scripts after normalizing and validating entries.
func (s *Store) SetProjectScripts(projectID string, scripts []ProjectScript) (Project, IndexSnapshot, error) {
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
		return Project{}, IndexSnapshot{}, ErrProjectNotFound
	}

	cleaned := make([]ProjectScript, 0, len(scripts))
	seenIDs := make(map[string]struct{}, len(scripts))
	for _, sc := range scripts {
		name := strings.TrimSpace(sc.Name)
		cmd := strings.TrimSpace(sc.Command)
		if name == "" || cmd == "" {
			return Project{}, IndexSnapshot{}, errors.New("script name and command are required")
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
		cleaned = append(cleaned, ProjectScript{
			ID:                  id,
			Name:                name,
			Command:             cmd,
			Icon:                NormalizeProjectScriptIcon(sc.Icon),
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
		return Project{}, IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// RemoveProject archives a project and its child sessions from active views.
func (s *Store) RemoveProject(projectID string) (IndexSnapshot, error) {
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
		return IndexSnapshot{}, ErrProjectNotFound
	}

	prevProj := cloneProject(s.projects[idx])
	prevSessions := cloneSessions(s.sessions)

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
		return IndexSnapshot{}, err
	}
	return s.snapshotLocked(), nil
}

// CreateSession adds a new session under an active project with default full-access RuntimeMode.
func (s *Store) CreateSession(projectID, title, model, effort string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox adds a new session under an active project with the specified RuntimeMode.
func (s *Store) CreateSessionWithSandbox(projectID, title, model, effort, runtimeMode string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     runtimeMode,
	})
}

// CreateSessionWithOptions adds a new Schema v2 session under an active project.
func (s *Store) CreateSessionWithOptions(opts CreateSessionOptions) (Session, IndexSnapshot, error) {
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
		return Session{}, IndexSnapshot{}, ErrProjectNotFound
	}

	role := strings.TrimSpace(opts.Role)
	if role == "" && isCreationProj {
		role = SessionRoleCreation
	}
	lineage := SessionLineage{
		Kind: LineageKindRoot,
		Role: role,
	}
	if opts.Lineage != nil {
		lineage = *opts.Lineage
		if lineage.Kind == "" {
			lineage.Kind = LineageKindRoot
		}
		if lineage.Role == "" {
			lineage.Role = role
		}
	}

	var sel ExecutionProfile
	if opts.UserSelection != nil {
		sel = NormalizeExecutionProfile(*opts.UserSelection)
	} else {
		sel = NewUserSelectionProfile(opts.Engine, opts.Model, opts.ReasoningEffort, opts.ServiceTier)
		if strings.TrimSpace(opts.ContextWindow) != "" {
			sel.ContextWindow = strings.TrimSpace(opts.ContextWindow)
		}
		if opts.AlwaysThinking != nil {
			v := *opts.AlwaysThinking
			sel.AlwaysThinking = &v
		}
		if opts.Ultracode {
			sel.Ultracode = true
		}
		sel = NormalizeExecutionProfile(sel)
	}

	nowMs := s.now().UnixMilli()
	sess := Session{
		ID:              newID("sess"),
		ProjectID:       opts.ProjectID,
		Title:           strings.TrimSpace(opts.Title),
		TitleAuto:       opts.TitleAuto && strings.TrimSpace(opts.Title) != "",
		Lineage:         lineage,
		UserSelection:   sel,
		RuntimeMode:     NormalizeRuntimeMode(opts.RuntimeMode),
		WorktreeLeaseID: strings.TrimSpace(opts.WorktreeLeaseID),
		WorktreePath:    strings.TrimSpace(opts.WorktreePath),
		ScheduledTaskID: strings.TrimSpace(opts.ScheduledTaskID),
		ProviderThreads: []ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	s.sessions = append(s.sessions, sess)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(sess), s.snapshotLocked(), nil
}

// FindLatestSessionByRole returns the most recently updated active session matching role.
func (s *Store) FindLatestSessionByRole(role string) (Session, bool) {
	want := strings.TrimSpace(role)
	if want == "" {
		return Session{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	activeProjects := make(map[string]struct{}, len(s.projects))
	for i := range s.projects {
		if s.projects[i].ArchivedAt == nil {
			activeProjects[s.projects[i].ID] = struct{}{}
		}
	}

	var best Session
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
			best = cloneSession(sess)
			found = true
		}
	}
	return best, found
}

// FindProject looks up an active project by ID.
func (s *Store) FindProject(projectID string) (Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].ArchivedAt == nil {
			return cloneProject(s.projects[i]), true
		}
	}
	return Project{}, false
}

// FindSession looks up an active session and its parent project.
func (s *Store) FindSession(sessionID string) (Session, Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ID != sessionID || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return cloneSession(sess), cloneProject(s.projects[j]), true
			}
		}
	}
	return Session{}, Project{}, false
}

// FindSessionByThreadID looks up an active session associated with a native provider thread ID.
func (s *Store) FindSessionByThreadID(threadID string) (Session, Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return Session{}, Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if !sess.HasNativeThreadID(threadID) || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return cloneSession(sess), cloneProject(s.projects[j]), true
			}
		}
	}
	return Session{}, Project{}, false
}

// UpdateSession mutates an existing active session atomically under lock.
func (s *Store) UpdateSession(sessionID string, fn func(*Session)) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}

	prev := cloneSession(s.sessions[idx])
	next := cloneSession(prev)
	fn(&next)
	next.UpdatedAt = s.now().UnixMilli()
	s.sessions[idx] = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions[idx] = prev
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(next), s.snapshotLocked(), nil
}

const pinOrderDigits = "abcdefghijklmnopqrstuvwxyz"

func isValidPinOrderKey(key string) bool {
	if len(key) == 0 {
		return false
	}
	for i := 0; i < len(key); i++ {
		if !strings.ContainsRune(pinOrderDigits, rune(key[i])) {
			return false
		}
	}
	return key[len(key)-1] != pinOrderDigits[0]
}

func pinOrderMidpoint(a, b string) string {
	if b != "" {
		n := 0
		for n < len(b) {
			ca := pinOrderDigits[0]
			if n < len(a) {
				ca = a[n]
			}
			if ca != b[n] {
				break
			}
			n++
		}
		if n > 0 {
			restA := ""
			if n < len(a) {
				restA = a[n:]
			}
			return b[:n] + pinOrderMidpoint(restA, b[n:])
		}
	}
	digitA := 0
	if a != "" {
		digitA = strings.IndexByte(pinOrderDigits, a[0])
		if digitA < 0 {
			digitA = 0
		}
	}
	digitB := len(pinOrderDigits)
	if b != "" {
		digitB = strings.IndexByte(pinOrderDigits, b[0])
		if digitB < 0 {
			digitB = len(pinOrderDigits)
		}
	}
	if digitB-digitA > 1 {
		mid := (digitA + digitB + 1) / 2
		return pinOrderDigits[mid : mid+1]
	}
	if len(b) > 1 {
		return b[:1]
	}
	restA := ""
	if len(a) > 1 {
		restA = a[1:]
	}
	return pinOrderDigits[digitA:digitA+1] + pinOrderMidpoint(restA, "")
}

// PinOrderKeyBetween returns a lexicographic fractional key sorting strictly between prev and next.
func PinOrderKeyBetween(prev, next string) string {
	if prev != "" && !isValidPinOrderKey(prev) {
		return ""
	}
	if next != "" && !isValidPinOrderKey(next) {
		return ""
	}
	if next != "" && prev >= next {
		return ""
	}
	return pinOrderMidpoint(prev, next)
}

func generateSpreadPinOrderKeys(count int) []string {
	if count <= 0 {
		return nil
	}
	base := len(pinOrderDigits)
	width := 2
	space := base * base
	for space <= (count+1)*2 {
		width++
		space *= base
	}
	step := float64(space) / float64(count+1)
	keys := make([]string, 0, count)
	for i := 0; i < count; i++ {
		val := int(step*float64(i+1) + 0.5)
		if val%base == 0 {
			val++
		}
		buf := make([]byte, width)
		for d := width - 1; d >= 0; d-- {
			buf[d] = pinOrderDigits[val%base]
			val /= base
		}
		keys = append(keys, string(buf))
	}
	return keys
}

func (s *Store) activePinnedSessionsLocked() []Session {
	activeProj := make(map[string]struct{}, len(s.projects))
	for _, p := range s.projects {
		if p.ArchivedAt == nil {
			activeProj[p.ID] = struct{}{}
		}
	}
	var pinned []Session
	for _, sess := range s.sessions {
		if sess.ArchivedAt != nil || sess.PinnedAt == nil {
			continue
		}
		if _, ok := activeProj[sess.ProjectID]; !ok {
			continue
		}
		pinned = append(pinned, cloneSession(sess))
	}
	sort.SliceStable(pinned, func(i, j int) bool {
		return ComparePinnedSessions(pinned[i], pinned[j]) < 0
	})
	return pinned
}

// SetSessionPinned pins or unpins an active session and persists the fractional order key.
func (s *Store) SetSessionPinned(sessionID string, pinned bool) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}

	prevSessions := cloneSessions(s.sessions)
	nowMs := s.now().UnixMilli()
	if pinned {
		if s.sessions[idx].PinnedAt != nil {
			return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
		}
		curPinned := s.activePinnedSessionsLocked()
		lastKey := ""
		if len(curPinned) > 0 {
			lastKey = curPinned[len(curPinned)-1].PinOrderKey
		}
		nextKey := PinOrderKeyBetween(lastKey, "")
		if nextKey == "" {
			keys := generateSpreadPinOrderKeys(len(curPinned) + 1)
			byID := make(map[string]string, len(curPinned))
			for i, ps := range curPinned {
				byID[ps.ID] = keys[i]
			}
			for i := range s.sessions {
				if k, ok := byID[s.sessions[i].ID]; ok {
					s.sessions[i].PinOrderKey = k
				}
			}
			nextKey = keys[len(keys)-1]
		}
		s.sessions[idx].PinnedAt = &nowMs
		s.sessions[idx].PinOrderKey = nextKey
		s.sessions[idx].SettledAt = nil
		s.sessions[idx].UpdatedAt = nowMs
	} else {
		if s.sessions[idx].PinnedAt == nil && s.sessions[idx].PinOrderKey == "" {
			return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
		}
		s.sessions[idx].PinnedAt = nil
		s.sessions[idx].PinOrderKey = ""
		s.sessions[idx].UpdatedAt = nowMs
	}

	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = prevSessions
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
}

// SetSessionSettled marks or clears the lightweight settled state of an active session.
func (s *Store) SetSessionSettled(sessionID string, settled bool) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}

	prevSessions := cloneSessions(s.sessions)
	nowMs := s.now().UnixMilli()
	if settled {
		if s.sessions[idx].SettledAt != nil && s.sessions[idx].PinnedAt == nil {
			return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
		}
		s.sessions[idx].SettledAt = &nowMs
		lastSettled := nowMs
		s.sessions[idx].LastSettledAt = &lastSettled
		s.sessions[idx].PinnedAt = nil
		s.sessions[idx].PinOrderKey = ""
		s.sessions[idx].UpdatedAt = nowMs
	} else {
		if s.sessions[idx].SettledAt == nil {
			return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
		}
		s.sessions[idx].SettledAt = nil
		s.sessions[idx].UpdatedAt = nowMs
	}

	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = prevSessions
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
}

// SetProjectWorktreeConfig persists multi-repo TrackedRepos and optional custom WorktreeLayoutCommand on projectID.
func (s *Store) SetProjectWorktreeConfig(projectID string, trackedRepos []string, layoutCmd string) (Project, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Project{}, IndexSnapshot{}, ErrStoreClosed
	}
	pid := strings.TrimSpace(projectID)
	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == pid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Project{}, IndexSnapshot{}, ErrProjectNotFound
	}
	prev := cloneProject(s.projects[idx])
	clean := make([]string, 0, len(trackedRepos))
	seen := make(map[string]bool, len(trackedRepos))
	for _, r := range trackedRepos {
		t := strings.TrimSpace(r)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	s.projects[idx].TrackedRepos = clean
	s.projects[idx].WorktreeLayoutCommand = strings.TrimSpace(layoutCmd)
	s.projects[idx].UpdatedAt = s.now().UnixMilli()
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return Project{}, IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// SetSessionScheduledTaskID marks an active session with the originating scheduled task ID.
func (s *Store) SetSessionScheduledTaskID(sessionID, taskID string) (IndexSnapshot, bool, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return IndexSnapshot{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return IndexSnapshot{}, false, ErrSessionNotFound
	}
	if s.sessions[idx].ScheduledTaskID == taskID {
		return s.snapshotLocked(), false, nil
	}
	prev := s.sessions[idx].ScheduledTaskID
	s.sessions[idx].ScheduledTaskID = taskID
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions[idx].ScheduledTaskID = prev
		s.revision--
		return IndexSnapshot{}, false, err
	}
	return s.snapshotLocked(), true, nil
}

// MovePinnedSession moves a pinned session up (delta < 0) or down (delta > 0) within the pinned list.
func (s *Store) MovePinnedSession(sessionID string, delta int) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if s.sessions[idx].PinnedAt == nil || delta == 0 {
		return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}

	curPinned := s.activePinnedSessionsLocked()
	pos := -1
	for i, ps := range curPinned {
		if ps.ID == sessionID {
			pos = i
			break
		}
	}
	if pos < 0 {
		return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}
	target := pos + delta
	if target < 0 {
		target = 0
	}
	if target >= len(curPinned) {
		target = len(curPinned) - 1
	}
	if target == pos {
		return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}

	prevSessions := cloneSessions(s.sessions)
	moved := curPinned[pos]
	without := append(append([]Session(nil), curPinned[:pos]...), curPinned[pos+1:]...)
	reordered := make([]Session, 0, len(curPinned))
	reordered = append(reordered, without[:target]...)
	reordered = append(reordered, moved)
	reordered = append(reordered, without[target:]...)

	beforeKey := ""
	if target > 0 {
		beforeKey = reordered[target-1].PinOrderKey
	}
	afterKey := ""
	if target < len(reordered)-1 {
		afterKey = reordered[target+1].PinOrderKey
	}
	canUseNeighbors := (target == 0 || beforeKey != "") && (target == len(reordered)-1 || afterKey != "")
	newKey := ""
	if canUseNeighbors {
		newKey = PinOrderKeyBetween(beforeKey, afterKey)
	}
	nowMs := s.now().UnixMilli()
	if newKey != "" {
		s.sessions[idx].PinOrderKey = newKey
		s.sessions[idx].UpdatedAt = nowMs
	} else {
		keys := generateSpreadPinOrderKeys(len(reordered))
		byID := make(map[string]string, len(reordered))
		for i, ps := range reordered {
			byID[ps.ID] = keys[i]
		}
		for i := range s.sessions {
			if k, ok := byID[s.sessions[i].ID]; ok {
				s.sessions[i].PinOrderKey = k
				if s.sessions[i].ID == sessionID {
					s.sessions[i].UpdatedAt = nowMs
				}
			}
		}
	}

	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = prevSessions
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
}

// FailRunningSessions marks any "running" sessions as error (e.g. if a provider process exits unexpectedly).
func (s *Store) FailRunningSessions(errText string) (IndexSnapshot, []Session) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	var changed []Session
	for i := range s.sessions {
		if s.sessions[i].ArchivedAt != nil || s.sessions[i].Status != "running" {
			continue
		}
		s.sessions[i].Status = "error"
		s.sessions[i].TurnStartedAt = nil
		s.sessions[i].LastError = errText
		if sub := s.sessions[i].ProviderSubagent; sub != nil && IsSubagentActiveStatus(sub.Status) {
			sub.Status = SubagentStatusFailed
			sub.CompletedAt = &nowMs
			if sub.Result == "" {
				sub.Result = errText
			}
		}
		if !s.sessions[i].IsHiddenChild() {
			s.sessions[i].HasUnread = true
		}
		s.sessions[i].UpdatedAt = nowMs
		changed = append(changed, cloneSession(s.sessions[i]))
	}
	if len(changed) == 0 {
		return s.snapshotLocked(), nil
	}
	s.revision++
	_ = s.saveLocked()
	return s.snapshotLocked(), changed
}

// setBackgroundSessionIDs persists the sorted IDs of sessions with unfinished background work.
// This recovery metadata does not change the public index revision or session timestamps.
func (s *Store) setBackgroundSessionIDs(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(s.backgroundSessionIDs, ids) {
		return nil
	}
	prev := s.backgroundSessionIDs
	s.backgroundSessionIDs = ids
	if err := s.saveLocked(); err != nil {
		s.backgroundSessionIDs = prev
		return err
	}
	return nil
}

// RecoverRunningSessions interrupts foreground turns and unfinished background work from the previous process.
func (s *Store) RecoverRunningSessions() ([]Session, IndexSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	var changed []Session
	for i := range s.sessions {
		sess := &s.sessions[i]
		_, background := slices.BinarySearch(s.backgroundSessionIDs, sess.ID)
		wasWorking := sess.Status == "running" || (sess.Status == "idle" && background)
		if sess.ArchivedAt != nil || !wasWorking {
			continue
		}
		sess.Status = "interrupted"
		sess.InterruptedByRestart = !sess.AwaitingInput
		sess.AwaitingInput = false
		sess.HasUnread = false
		sess.TurnStartedAt = nil
		sess.SettledAt = nil
		if sub := sess.ProviderSubagent; sub != nil && IsSubagentActiveStatus(sub.Status) {
			sub.Status = SubagentStatusInterrupted
			sub.CompletedAt = &nowMs
		}
		if g := sess.Schedulers.Goal; g != nil && NormalizeThreadGoalStatus(g.Status) == "active" {
			g.Status = "paused"
			g.UpdatedAt = nowMs / 1000
		}
		sess.UpdatedAt = nowMs
		changed = append(changed, cloneSession(*sess))
	}
	if len(changed) == 0 && len(s.backgroundSessionIDs) == 0 {
		return nil, s.snapshotLocked()
	}
	s.backgroundSessionIDs = nil
	s.revision++
	_ = s.saveLocked()
	return changed, s.snapshotLocked()
}

func normalizeProjectPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidRootPath
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", ErrInvalidRootPath
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", ErrInvalidRootPath
	}
	return filepath.Clean(abs), nil
}

func sameCleanPath(a, b string) bool {
	ca := filepath.Clean(a)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	cb := filepath.Clean(b)
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

func newID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(raw[:])
}

func cloneProject(p Project) Project {
	if len(p.Meta) == 0 {
		p.Meta = nil
	} else {
		m := make(map[string]string, len(p.Meta))
		for k, v := range p.Meta {
			m[k] = v
		}
		p.Meta = m
	}
	if p.PinnedAt != nil {
		v := *p.PinnedAt
		p.PinnedAt = &v
	}
	if p.ArchivedAt != nil {
		v := *p.ArchivedAt
		p.ArchivedAt = &v
	}
	if len(p.Scripts) == 0 {
		p.Scripts = nil
	} else {
		p.Scripts = append([]ProjectScript(nil), p.Scripts...)
	}
	return p
}

func cloneProjects(src []Project) []Project {
	out := make([]Project, len(src))
	for i := range src {
		out[i] = cloneProject(src[i])
	}
	return out
}

// FindSessionAny looks up an active or archived session whose parent project is active.
func (s *Store) FindSessionAny(sessionID string) (Session, Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ID != sessionID {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return cloneSession(sess), cloneProject(s.projects[j]), true
			}
		}
	}
	return Session{}, Project{}, false
}

// FindSessionByThreadIDAny looks up an active or archived session by native provider thread ID.
func (s *Store) FindSessionByThreadIDAny(threadID string) (Session, Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return Session{}, Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if !sess.HasNativeThreadID(threadID) {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return cloneSession(sess), cloneProject(s.projects[j]), true
			}
		}
	}
	return Session{}, Project{}, false
}

// CreateForkedSession persists a forked child session linked to src.
func (s *Store) CreateForkedSession(src Session, newThreadID, title, model, effort, runtimeMode string, titleAuto bool) (Session, IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == src.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return Session{}, IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	sel := NormalizeExecutionProfile(src.UserSelection)
	if strings.TrimSpace(model) != "" {
		sel.Model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		sel.Effort = strings.TrimSpace(effort)
	}
	mode := src.RuntimeMode
	if strings.TrimSpace(runtimeMode) != "" {
		mode = runtimeMode
	}

	var sc *SideChatState
	if inline := sideChatInlineContext(src); inline != "" {
		sc = &SideChatState{ContextDigest: inline}
	}

	forked := Session{
		ID:        newID("sess"),
		ProjectID: src.ProjectID,
		Title:     strings.TrimSpace(title),
		TitleAuto: titleAuto && strings.TrimSpace(title) != "",
		Lineage: SessionLineage{
			Kind:         LineageKindRoot,
			ForkedFromID: src.ID,
			Role:         src.Lineage.Role,
		},
		SideChat:        sc,
		UserSelection:   sel,
		RuntimeMode:     NormalizeRuntimeMode(mode),
		ProviderThreads: []ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	if strings.TrimSpace(newThreadID) != "" {
		forked.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, newThreadID, nowMs)
	}
	s.sessions = append(s.sessions, forked)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(forked), s.snapshotLocked(), nil
}

// CreateSideChatSession persists a hidden fleeting side chat beside parent.
func (s *Store) CreateSideChatSession(parent Session, title, model, effort, runtimeMode string) (Session, IndexSnapshot, error) {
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
	sel := NormalizeExecutionProfile(parent.UserSelection)
	if strings.TrimSpace(model) != "" {
		sel.Model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		sel.Effort = strings.TrimSpace(effort)
	}
	mode := parent.RuntimeMode
	if strings.TrimSpace(runtimeMode) != "" {
		mode = runtimeMode
	}

	sideChat := Session{
		ID:        newID("sess"),
		ProjectID: parent.ProjectID,
		Title:     strings.TrimSpace(title),
		Lineage: SessionLineage{
			ParentSessionID: parent.ID,
			Kind:            LineageKindSideChatFleeting,
			Role:            parent.Lineage.Role,
		},
		SideChat: &SideChatState{
			ForkPending: true,
		},
		UserSelection:   sel,
		RuntimeMode:     NormalizeRuntimeMode(mode),
		ProviderThreads: []ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	s.sessions = append(s.sessions, sideChat)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, IndexSnapshot{}, err
	}
	return cloneSession(sideChat), s.snapshotLocked(), nil
}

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
