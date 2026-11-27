//go:build !ios && !android

package agentsvc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
)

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
		if s.sessions[idx].SettledAt != nil && s.sessions[idx].PinnedAt == nil && !s.sessions[idx].HasUnread {
			return cloneSession(s.sessions[idx]), s.snapshotLocked(), nil
		}
		s.sessions[idx].SettledAt = &nowMs
		lastSettled := nowMs
		s.sessions[idx].LastSettledAt = &lastSettled
		s.sessions[idx].PinnedAt = nil
		s.sessions[idx].PinOrderKey = ""
		s.sessions[idx].HasUnread = false
		if s.sessions[idx].LastUnreadKey != "" {
			s.sessions[idx].AckedUnreadKey = s.sessions[idx].LastUnreadKey
		}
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
		s.sessions[i].LastErrorActionURL = ""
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

func canonicalPathKeyForOS(raw, goos string) string {
	clean := filepath.Clean(strings.TrimSpace(raw))
	if clean == "" || clean == "." {
		return ""
	}
	if goos == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func canonicalPathKey(raw string) string {
	return canonicalPathKeyForOS(raw, runtime.GOOS)
}

func equalCleanPathsForOS(a, b, goos string) bool {
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func equalCleanPaths(a, b string) bool {
	return equalCleanPathsForOS(a, b, runtime.GOOS)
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
	return equalCleanPaths(ca, cb)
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
