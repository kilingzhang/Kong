//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// WorktreeBranchSync synchronizes Git HEAD branch names across all sessions sharing
// a worktree or checkout without spawning external git subprocesses on every tick.
// It is event-driven and pauseable so hidden/idle apps do zero background work.
type WorktreeBranchSync struct {
	svc *Service

	mu         sync.Mutex
	lastBranch map[string]string
	paused     atomic.Bool
	stopped    atomic.Bool
}

// NewWorktreeBranchSync constructs an event-driven branch synchronizer for svc.
func NewWorktreeBranchSync(svc *Service) *WorktreeBranchSync {
	return &WorktreeBranchSync{
		svc:        svc,
		lastBranch: make(map[string]string),
	}
}

// Pause suspends automatic HEAD checks while the app is hidden or idle.
func (w *WorktreeBranchSync) Pause() {
	if w != nil {
		w.paused.Store(true)
	}
}

// Resume re-enables HEAD checks when a window becomes active.
func (w *WorktreeBranchSync) Resume() {
	if w != nil {
		w.paused.Store(false)
	}
}

// Paused reports whether background sync is currently paused.
func (w *WorktreeBranchSync) Paused() bool {
	return w == nil || w.paused.Load()
}

// Stop marks the synchronizer stopped and releases cached state.
func (w *WorktreeBranchSync) Stop() {
	if w == nil {
		return
	}
	w.stopped.Store(true)
	w.mu.Lock()
	clear(w.lastBranch)
	w.mu.Unlock()
}

// SyncWorktree reads HEAD directly from worktreePath's .git metadata and updates every
// session bound to worktreePath if the branch changed. Returns true only when at least
// one session's branch actually changed (dirty-check invariant).
func (w *WorktreeBranchSync) SyncWorktree(worktreePath string) bool {
	if w == nil || w.svc == nil || w.stopped.Load() {
		return false
	}
	norm := normalizeWorktreePathKey(worktreePath)
	if norm == "" {
		return false
	}
	branch, ok := readGitHeadBranchDirect(norm)
	if !ok {
		return false
	}

	w.mu.Lock()
	prev, hadPrev := w.lastBranch[norm]
	w.lastBranch[norm] = branch
	w.mu.Unlock()

	sessions := w.svc.store.ListSessionsByWorktreePath(norm, false)
	if len(sessions) == 0 {
		return false
	}
	changed := false
	for _, sess := range sessions {
		if strings.TrimSpace(sess.Branch) == branch {
			continue
		}
		if hadPrev && prev == branch && strings.TrimSpace(sess.Branch) == branch {
			continue
		}
		oldBr := sess.Branch
		wt := sess.WorktreePath
		if _, _, err := w.svc.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{
			Branch:               &branch,
			ExpectedBranch:       &oldBr,
			ExpectedWorktreePath: &wt,
		}); err == nil {
			changed = true
		}
	}
	return changed
}

// SyncAll sweeps all distinct active session worktree paths once when not paused.
func (w *WorktreeBranchSync) SyncAll() int {
	if w == nil || w.svc == nil || w.paused.Load() || w.stopped.Load() {
		return 0
	}
	snap := w.svc.Index()
	seen := make(map[string]struct{})
	updated := 0
	for _, sess := range snap.Sessions {
		p := normalizeWorktreePathKey(sess.WorktreePath)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if w.SyncWorktree(p) {
			updated++
		}
	}
	return updated
}

// readGitHeadBranchDirect reads the active branch name from dir's .git file/directory
// without spawning git. Returns ("", true) for detached HEAD, and ("", false) if unreadable.
func readGitHeadBranchDirect(dir string) (string, bool) {
	gitEntry := filepath.Join(dir, ".git")
	info, err := os.Stat(gitEntry)
	if err != nil {
		return "", false
	}
	var gitDir string
	if info.IsDir() {
		gitDir = gitEntry
	} else {
		raw, err := os.ReadFile(gitEntry)
		if err != nil {
			return "", false
		}
		line := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(line, "gitdir:") {
			return "", false
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		gitDir = filepath.Clean(target)
	}
	headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	head := strings.TrimSpace(string(headRaw))
	if strings.HasPrefix(head, "ref:") {
		ref := strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
		if strings.HasPrefix(ref, "refs/heads/") {
			return strings.TrimPrefix(ref, "refs/heads/"), true
		}
		return ref, true
	}
	return "", true
}

// HasActiveTurnInCheckout reports whether any session (active or archived) whose effective
// Git checkout toplevel matches checkoutRoot's Git toplevel currently has an active turn or work.
func (s *Service) HasActiveTurnInCheckout(checkoutRoot string) (agentproto.Session, bool) {
	want := gitTopLevelFast(checkoutRoot)
	if want == "" {
		want = normalizeWorktreePathKey(checkoutRoot)
	}
	if want == "" {
		return agentproto.Session{}, false
	}
	s.store.mu.RLock()
	projects := make(map[string]string, len(s.store.projects))
	for _, p := range s.store.projects {
		projects[p.ID] = p.RootPath
	}
	sessions := make([]agentproto.Session, len(s.store.sessions))
	for i := range s.store.sessions {
		sessions[i] = agentproto.CloneSession(s.store.sessions[i])
	}
	s.store.mu.RUnlock()

	for _, sess := range sessions {
		if !sess.HasActiveWork() {
			continue
		}
		cwd := strings.TrimSpace(sess.WorktreePath)
		if cwd == "" {
			cwd = strings.TrimSpace(projects[sess.ProjectID])
		}
		if cwd == "" {
			continue
		}
		sessTop := gitTopLevelFast(cwd)
		if sessTop == "" {
			sessTop = normalizeWorktreePathKey(cwd)
		}
		if sessTop == want {
			return sess, true
		}
	}
	return agentproto.Session{}, false
}

func gitTopLevelFast(dir string) string {
	cur := normalizeWorktreePathKey(dir)
	if cur == "" {
		return ""
	}
	for i := 0; i < 32; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func isPathWithinDir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// SetSessionStatusForTest updates a session's persisted status (used by cross-package tests).
func (s *Service) SetSessionStatusForTest(sessionID, status string) (agentproto.Session, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.sessions {
		if s.store.sessions[i].ID == strings.TrimSpace(sessionID) {
			s.store.sessions[i].Status = status
			s.store.revision++
			_ = s.store.saveLocked()
			return agentproto.CloneSession(s.store.sessions[i]), nil
		}
	}
	return agentproto.Session{}, ErrSessionNotFound
}
