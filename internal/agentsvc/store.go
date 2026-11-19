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
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrProjectNotFound indicates the requested project ID does not exist or is archived.
	ErrProjectNotFound = errors.New("project not found")
	// ErrSessionNotFound indicates the requested session ID does not exist or is archived.
	ErrSessionNotFound = errors.New("session not found")
	// ErrInvalidRootPath indicates the project path is empty or not an existing directory.
	ErrInvalidRootPath = errors.New("project root path must be an existing directory")
)

type storeDisk struct {
	Version           int       `json:"version"`
	Revision          uint64    `json:"revision"`
	Projects          []Project `json:"projects"`
	Sessions          []Session `json:"sessions"`
	DismissedWarnings []string  `json:"dismissed_warnings,omitempty"`
}

// Store persists projects and sessions atomically under stateDir/agent_store.json.
type Store struct {
	mu                sync.RWMutex
	path              string
	revision          uint64
	projects          []Project
	sessions          []Session
	dismissedWarnings []string
	now               func() time.Time
}

// NewStore loads or initializes a Store backed by path.
func NewStore(path string) (*Store, error) {
	s := &Store{
		path: path,
		now:  time.Now,
	}
	if path != "" {
		if err := s.loadLocked(); err != nil {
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

// AddDismissedWarning persists a warning class so it stays hidden across
// sessions and restarts.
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

func (s *Store) loadLocked() error {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read codex store: %w", err)
	}
	if len(data) == 0 {
		return nil
	}
	var disk storeDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return fmt.Errorf("decode codex store: %w", err)
	}
	s.revision = disk.Revision
	s.projects = cloneProjects(disk.Projects)
	s.sessions = cloneSessions(disk.Sessions)
	s.dismissedWarnings = normalizeWarningKeys(disk.DismissedWarnings)

	migrated := false
	creationProjIDs := make(map[string]bool)
	for i := range s.projects {
		if s.projects[i].IsCreation() {
			creationProjIDs[s.projects[i].ID] = true
			if strings.TrimSpace(s.projects[i].Name) == "" {
				s.projects[i].Name = CreationProjectName
				migrated = true
			}
		}
	}
	for i := range s.sessions {
		if s.sessions[i].TitlePending {
			// A restart drops any in-flight title generation; never leave the UI dimmed.
			s.sessions[i].TitlePending = false
			migrated = true
		}
		if creationProjIDs[s.sessions[i].ProjectID] && strings.TrimSpace(s.sessions[i].Role) == "" {
			s.sessions[i].Role = SessionRoleCreation
			migrated = true
		}
	}
	if migrated {
		_ = s.saveLocked()
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create codex store dir: %w", err)
	}
	disk := storeDisk{
		Version:           1,
		Revision:          s.revision,
		Projects:          s.projects,
		Sessions:          s.sessions,
		DismissedWarnings: s.dismissedWarnings,
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("encode codex store: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "agent_store-*.json")
	if err != nil {
		return fmt.Errorf("create temp codex store: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp codex store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp codex store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp codex store: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("replace codex store: %w", err)
	}
	cleanup = false
	return nil
}

// Snapshot returns a consistent copy of active projects and sessions.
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

	return IndexSnapshot{
		Projects:         projects,
		Sessions:         sessions,
		ArchivedSessions: archivedSessions,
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

// CreateSession adds a new Codex session under an active project with default sandbox mode.
func (s *Store) CreateSession(projectID, title, model, effort string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
	})
}

// CreateSessionWithSandbox adds a new Codex session under an active project with the specified sandbox mode.
func (s *Store) CreateSessionWithSandbox(projectID, title, model, effort, sandboxMode string) (Session, IndexSnapshot, error) {
	return s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Model:           model,
		ReasoningEffort: effort,
		SandboxMode:     sandboxMode,
	})
}

// CreateSessionWithOptions adds a new Codex session under an active project.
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
	sandboxRaw := strings.TrimSpace(opts.SandboxMode)
	if sandboxRaw == "" && isCreationProj {
		sandboxRaw = SandboxModeWorkspaceWrite
	}

	nowMs := s.now().UnixMilli()
	sess := Session{
		ID:              newID("sess"),
		ProjectID:       opts.ProjectID,
		Title:           strings.TrimSpace(opts.Title),
		TitleAuto:       opts.TitleAuto && strings.TrimSpace(opts.Title) != "",
		Model:           strings.TrimSpace(opts.Model),
		ReasoningEffort: strings.TrimSpace(opts.ReasoningEffort),
		SandboxMode:     NormalizeSandboxMode(sandboxRaw),
		Engine:          NormalizeEngine(opts.Engine),
		Role:            role,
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
	return sess, s.snapshotLocked(), nil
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
		if sess.ArchivedAt != nil || sess.Role != want {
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
				return sess, cloneProject(s.projects[j]), true
			}
		}
	}
	return Session{}, Project{}, false
}

// FindSessionByThreadID looks up an active session associated with a Codex thread ID.
func (s *Store) FindSessionByThreadID(threadID string) (Session, Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return Session{}, Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ThreadID != threadID || sess.ArchivedAt != nil {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return sess, cloneProject(s.projects[j]), true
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

	prev := s.sessions[idx]
	next := prev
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

// PinOrderKeyBetween returns a lexicographic fractional key sorting strictly
// between prev and next (empty strings indicate open ends). Returns "" if bounds
// are corrupt or inverted.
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
// Settling clears pinning so settled items live solely in the Settled drawer.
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

// FailRunningSessions marks any "running" sessions as error (e.g. if codex exits unexpectedly).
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
		if s.sessions[i].Subagent && IsSubagentActiveStatus(s.sessions[i].SubagentStatus) {
			s.sessions[i].SubagentStatus = SubagentStatusFailed
			s.sessions[i].SubagentCompletedAt = &nowMs
			if s.sessions[i].SubagentResult == "" {
				s.sessions[i].SubagentResult = errText
			}
		}
		if !s.sessions[i].IsHiddenChild() {
			s.sessions[i].HasUnread = true
		}
		s.sessions[i].UpdatedAt = nowMs
		changed = append(changed, s.sessions[i])
	}
	if len(changed) == 0 {
		return s.snapshotLocked(), nil
	}
	s.revision++
	_ = s.saveLocked()
	return s.snapshotLocked(), changed
}

// RecoverRunningSessions resets stale "running" sessions left behind after a server crash or restart.
func (s *Store) RecoverRunningSessions() ([]Session, IndexSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	var changed []Session
	for i := range s.sessions {
		if s.sessions[i].ArchivedAt != nil || s.sessions[i].Status != "running" {
			continue
		}
		s.sessions[i].Status = "interrupted"
		s.sessions[i].HasUnread = false
		s.sessions[i].TurnStartedAt = nil
		s.sessions[i].SettledAt = nil
		if s.sessions[i].Subagent && IsSubagentActiveStatus(s.sessions[i].SubagentStatus) {
			s.sessions[i].SubagentStatus = SubagentStatusInterrupted
			s.sessions[i].SubagentCompletedAt = &nowMs
		}
		s.sessions[i].UpdatedAt = nowMs
		changed = append(changed, cloneSession(s.sessions[i]))
	}
	if len(changed) == 0 {
		return nil, s.snapshotLocked()
	}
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

// FindSessionByThreadIDAny looks up an active or archived session by Codex thread ID.
func (s *Store) FindSessionByThreadIDAny(threadID string) (Session, Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return Session{}, Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := s.sessions[i]
		if sess.ThreadID != threadID {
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
func (s *Store) CreateForkedSession(src Session, newThreadID, title, model, effort, sandboxMode string, titleAuto bool) (Session, IndexSnapshot, error) {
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
	forked := Session{
		ID:              newID("sess"),
		ProjectID:       src.ProjectID,
		ThreadID:        strings.TrimSpace(newThreadID),
		ForkedFromID:    src.ID,
		ContextDigest:   sideChatInlineContext(src),
		Title:           strings.TrimSpace(title),
		TitleAuto:       titleAuto && strings.TrimSpace(title) != "",
		Model:           strings.TrimSpace(model),
		ReasoningEffort: strings.TrimSpace(effort),
		SandboxMode:     NormalizeSandboxMode(sandboxMode),
		Engine:          NormalizeEngine(src.Engine),
		Role:            src.Role,
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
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

// CreateSideChatSession persists a hidden side chat beside parent. Its Codex
// thread is created lazily on the first message so a running parent can still
// open one.
func (s *Store) CreateSideChatSession(parent Session, title, model, effort, sandboxMode string) (Session, IndexSnapshot, error) {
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
	sideChat := Session{
		ID:              newID("sess"),
		ProjectID:       parent.ProjectID,
		ParentSessionID: parent.ID,
		SideChat:        true,
		ForkPending:     true,
		Title:           strings.TrimSpace(title),
		Model:           strings.TrimSpace(model),
		ReasoningEffort: strings.TrimSpace(effort),
		SandboxMode:     NormalizeSandboxMode(sandboxMode),
		Engine:          NormalizeEngine(parent.Engine),
		Role:            parent.Role,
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
		if sess.SideChat && sess.ParentSessionID == parentID {
			ids = append(ids, sess.ID)
		}
	}
	return ids
}

// ChildSessionIDs returns direct hidden children (side chats and subagents) owned by parentID.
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
		if sess.IsHiddenChild() && sess.ParentSessionID == parentID {
			ids = append(ids, sess.ID)
		}
	}
	return ids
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
		if sess.IsHiddenChild() && sess.ParentSessionID != "" {
			byParent[sess.ParentSessionID] = append(byParent[sess.ParentSessionID], sess.ID)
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
		if sess.Subagent && sess.ParentSessionID == parentID {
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

func subagentSessionChanged(a, b Session) bool {
	return a.ParentSessionID != b.ParentSessionID ||
		a.ThreadID != b.ThreadID ||
		a.Subagent != b.Subagent ||
		a.SubagentOrigin != b.SubagentOrigin ||
		a.SubagentStatus != b.SubagentStatus ||
		a.SubagentID != b.SubagentID ||
		a.SubagentPath != b.SubagentPath ||
		a.SubagentRole != b.SubagentRole ||
		a.ParentThreadID != b.ParentThreadID ||
		a.ParentTurnID != b.ParentTurnID ||
		a.SubagentPrompt != b.SubagentPrompt ||
		a.SubagentResult != b.SubagentResult ||
		a.Title != b.Title ||
		a.TitleAuto != b.TitleAuto ||
		a.Model != b.Model ||
		a.ReasoningEffort != b.ReasoningEffort ||
		a.Status != b.Status ||
		!equalInt64Ptr(a.SubagentStartedAt, b.SubagentStartedAt) ||
		!equalInt64Ptr(a.SubagentCompletedAt, b.SubagentCompletedAt) ||
		!equalInt64Ptr(a.TurnStartedAt, b.TurnStartedAt) ||
		a.WorktreePath != b.WorktreePath ||
		a.Branch != b.Branch ||
		a.RemoteEnvironmentID != b.RemoteEnvironmentID ||
		a.RemoteEnvironmentLabel != b.RemoteEnvironmentLabel ||
		a.RemoteThreadID != b.RemoteThreadID
}

// UpsertSubagentSession inserts or updates a hidden child session for a spawned subagent.
// Returns (session, snapshot, changed, error) so callers can suppress redundant notifications.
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
		if parentThreadID != "" && s.sessions[i].ThreadID == parentThreadID {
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
		if (threadID != "" && sess.ThreadID == threadID) || (subagentID != "" && sess.SubagentID == subagentID) {
			existingIdx = i
			break
		}
	}

	if existingIdx >= 0 {
		prev := cloneSession(s.sessions[existingIdx])
		next := cloneSession(prev)
		next.Subagent = true
		if next.ThreadID == "" && threadID != "" {
			next.ThreadID = threadID
		}
		if next.ParentSessionID == "" {
			next.ParentSessionID = parent.ID
		}
		if next.ParentThreadID == "" {
			next.ParentThreadID = firstNonEmptyString(parentThreadID, parent.ThreadID)
		}
		if next.ParentTurnID == "" && strings.TrimSpace(opts.ParentTurnID) != "" {
			next.ParentTurnID = strings.TrimSpace(opts.ParentTurnID)
		}
		if next.SubagentOrigin == "" {
			next.SubagentOrigin = firstNonEmptyString(strings.TrimSpace(opts.Origin), SubagentOriginProviderNative)
		}
		if next.SubagentID == "" && subagentID != "" {
			next.SubagentID = subagentID
		}
		if path := strings.TrimSpace(opts.AgentPath); path != "" && path != "/root" && (next.SubagentPath == "" || next.SubagentPath == "/root") {
			next.SubagentPath = path
		}
		if role := strings.TrimSpace(opts.Role); role != "" && next.SubagentRole == "" {
			next.SubagentRole = role
		}
		if next.Role == "" && parent.Role != "" {
			next.Role = parent.Role
		}
		if title := strings.TrimSpace(opts.Title); title != "" && (next.Title == "" || (next.TitleAuto && next.Title != title)) {
			next.Title = title
			next.TitleAuto = true
		}
		if model := strings.TrimSpace(opts.Model); model != "" {
			next.Model = model
		} else if next.Model == "" {
			next.Model = parent.Model
		}
		if effort := strings.TrimSpace(opts.ReasoningEffort); effort != "" {
			next.ReasoningEffort = effort
		} else if next.ReasoningEffort == "" {
			next.ReasoningEffort = parent.ReasoningEffort
		}
		if next.SubagentStartedAt == nil && opts.StartedAtMs > 0 {
			ts := opts.StartedAtMs
			next.SubagentStartedAt = &ts
		}
		nextStatus := strings.TrimSpace(opts.Status)
		if nextStatus != "" && !(IsSubagentSettledStatus(next.SubagentStatus) && IsSubagentActiveStatus(nextStatus)) {
			next.SubagentStatus = nextStatus
			next.Status = subagentStatusToSessionStatus(nextStatus, next.Status)
			if IsSubagentSettledStatus(nextStatus) {
				next.TurnStartedAt = nil
				if next.SubagentCompletedAt == nil || opts.CompletedAtMs > 0 {
					ts := opts.CompletedAtMs
					if ts <= 0 {
						ts = nowMs
					}
					next.SubagentCompletedAt = &ts
				}
			} else if IsSubagentActiveStatus(nextStatus) {
				next.SubagentCompletedAt = nil
				if next.TurnStartedAt == nil {
					ts := opts.StartedAtMs
					if ts <= 0 {
						ts = nowMs
					}
					next.TurnStartedAt = &ts
				}
			}
		}
		if pr := strings.TrimSpace(opts.Prompt); pr != "" && next.SubagentPrompt == "" {
			next.SubagentPrompt = pr
		}
		if res := strings.TrimSpace(opts.Result); res != "" && (next.SubagentResult == "" || IsSubagentSettledStatus(next.SubagentStatus)) {
			next.SubagentResult = res
		}
		if v := strings.TrimSpace(opts.WorktreePath); v != "" {
			next.WorktreePath = v
		}
		if v := strings.TrimSpace(opts.Branch); v != "" {
			next.Branch = v
		}
		if v := strings.TrimSpace(opts.RemoteEnvironmentID); v != "" {
			next.RemoteEnvironmentID = v
		}
		if v := strings.TrimSpace(opts.RemoteEnvironmentLabel); v != "" {
			next.RemoteEnvironmentLabel = v
		}
		if v := strings.TrimSpace(opts.RemoteThreadID); v != "" {
			next.RemoteThreadID = v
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

	origin := firstNonEmptyString(strings.TrimSpace(opts.Origin), SubagentOriginProviderNative)
	subStatus := firstNonEmptyString(strings.TrimSpace(opts.Status), SubagentStatusSpawning)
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
	sess := Session{
		ID:                     newID("sess"),
		ProjectID:              parent.ProjectID,
		ThreadID:               threadID,
		ParentSessionID:        parent.ID,
		Subagent:               true,
		SubagentOrigin:         origin,
		SubagentStatus:         subStatus,
		SubagentID:             subagentID,
		SubagentPath:           strings.TrimSpace(opts.AgentPath),
		SubagentRole:           strings.TrimSpace(opts.Role),
		ParentThreadID:         firstNonEmptyString(parentThreadID, parent.ThreadID),
		ParentTurnID:           strings.TrimSpace(opts.ParentTurnID),
		SubagentPrompt:         strings.TrimSpace(opts.Prompt),
		SubagentResult:         strings.TrimSpace(opts.Result),
		WorktreePath:           strings.TrimSpace(opts.WorktreePath),
		Branch:                 strings.TrimSpace(opts.Branch),
		RemoteEnvironmentID:    strings.TrimSpace(opts.RemoteEnvironmentID),
		RemoteEnvironmentLabel: strings.TrimSpace(opts.RemoteEnvironmentLabel),
		RemoteThreadID:         strings.TrimSpace(opts.RemoteThreadID),
		Title:                  title,
		TitleAuto:              title != "",
		Model:                  firstNonEmptyString(strings.TrimSpace(opts.Model), parent.Model),
		ReasoningEffort:        firstNonEmptyString(strings.TrimSpace(opts.ReasoningEffort), parent.ReasoningEffort),
		SandboxMode:            NormalizeSandboxMode(parent.SandboxMode),
		Engine:                 firstNonEmptyString(parent.Engine, EngineCodex),
		Role:                   parent.Role,
		Status:                 sessStatus,
		CreatedAt:              startedAt,
		UpdatedAt:              nowMs,
		TurnStartedAt:          turnStartedAt,
		SubagentStartedAt:      &startedAt,
		SubagentCompletedAt:    completedAt,
		ArchivedAt:             parent.ArchivedAt,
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
	if strings.TrimSpace(rec.ThreadID) == "" {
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
		if s.sessions[i].ThreadID != rec.ThreadID || NormalizeEngine(s.sessions[i].Engine) != normEngine {
			continue
		}
		prev := cloneSession(s.sessions[i])
		changed := false
		if title := strings.TrimSpace(rec.Title); title != "" &&
			(s.sessions[i].Title == "" || (s.sessions[i].TitleAuto && !rec.TitleAuto)) {
			// A real upstream thread name supersedes a first-prompt placeholder.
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
	sess := Session{
		ID:              newID("sess"),
		ProjectID:       projID,
		ThreadID:        strings.TrimSpace(rec.ThreadID),
		ForkedFromID:    strings.TrimSpace(rec.ForkedFromID),
		Title:           strings.TrimSpace(rec.Title),
		TitleAuto:       rec.TitleAuto && strings.TrimSpace(rec.Title) != "",
		Model:           strings.TrimSpace(rec.Model),
		ReasoningEffort: strings.TrimSpace(rec.ReasoningEffort),
		SandboxMode:     SandboxModeWorkspaceWrite,
		Engine:          normEngine,
		Status:          status,
		CreatedAt:       createdAt,
		UpdatedAt:       updatedAt,
		ArchivedAt:      archivedAt,
	}
	s.sessions = append(s.sessions, sess)
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = s.sessions[:len(s.sessions)-1]
		s.revision--
		return Session{}, false, err
	}
	return cloneSession(sess), true, nil
}
