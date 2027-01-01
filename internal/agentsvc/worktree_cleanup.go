//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/childproc"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	wtCleanupTimerMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP per-Service worktree retention timer stopped and evicted when Service closes
	wtCleanupTimers = map[*Service]*time.Timer{}
)

// ScheduleNextCleanup inspects configured worktreeAfterDays / worktreeSettledAfterDays rules
// across all sessions and arms at most ONE one-shot timer for the earliest due worktree.
// When all time-based rules are OFF (default), it cancels any existing timer and allocates ZERO timers.
func (w *WorktreeCleanupService) ScheduleNextCleanup() {
	if w == nil || w.svc == nil || w.svc.isClosed() {
		return
	}
	wtCleanupTimerMu.Lock()
	for s, prev := range wtCleanupTimers {
		if s == w.svc || s.isClosed() {
			if prev != nil {
				prev.Stop()
			}
			delete(wtCleanupTimers, s)
		}
	}
	wtCleanupTimerMu.Unlock()

	now := w.svc.currentTime()
	var earliestDue time.Time

	for _, sess := range w.svc.store.folderUsers() {
		if strings.TrimSpace(sess.WorktreePath) == "" {
			continue
		}
		rules := w.svc.ResolveWorktreeSettings(sess.ProjectID).Cleanup
		if rules.WorktreeAfterDays != nil && *rules.WorktreeAfterDays > 0 && sess.UpdatedAt > 0 {
			due := time.UnixMilli(sess.UpdatedAt).Add(time.Duration(*rules.WorktreeAfterDays) * 24 * time.Hour)
			if earliestDue.IsZero() || due.Before(earliestDue) {
				earliestDue = due
			}
		}
		if rules.WorktreeSettledAfterDays != nil && *rules.WorktreeSettledAfterDays >= 0 {
			var ts int64
			if sess.SettledAt != nil && *sess.SettledAt > 0 {
				ts = *sess.SettledAt
			} else if sess.LastSettledAt != nil && *sess.LastSettledAt > 0 {
				ts = *sess.LastSettledAt
			}
			if ts > 0 {
				due := time.UnixMilli(ts).Add(time.Duration(*rules.WorktreeSettledAfterDays) * 24 * time.Hour)
				if earliestDue.IsZero() || due.Before(earliestDue) {
					earliestDue = due
				}
			}
		}
	}

	if earliestDue.IsZero() {
		return
	}
	delay := time.Until(earliestDue)
	if !now.IsZero() {
		delay = earliestDue.Sub(now)
	}
	if delay < 5*time.Second {
		delay = 5 * time.Second
	}
	if delay > time.Hour {
		delay = time.Hour
	}

	svc := w.svc
	wtCleanupTimerMu.Lock()
	if !svc.isClosed() {
		wtCleanupTimers[svc] = time.AfterFunc(delay, func() {
			if svc.isClosed() {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cleaner := NewWorktreeCleanupService(svc)
			cleaner.RunNow(ctx, agentproto.WorktreeCleanupRunOptions{})
			cancel()
			cleaner.ScheduleNextCleanup()
		})
	}
	wtCleanupTimerMu.Unlock()
}

// WorktreeCleanupService executes event-driven and scheduled worktree retention sweeps
// while respecting dirty-file tiers, active turns, and managed directory boundaries.
type WorktreeCleanupService struct {
	svc *Service
}

// NewWorktreeCleanupService constructs a cleanup engine bound to svc.
func NewWorktreeCleanupService(svc *Service) *WorktreeCleanupService {
	return &WorktreeCleanupService{svc: svc}
}

// AllWorktreeLeaseIDs returns every non-empty WorktreeLeaseID referenced by any active
// or archived session so startup ReclaimOrphans never touches user session worktrees.
func (s *Service) AllWorktreeLeaseIDs() map[string]bool {
	out := make(map[string]bool)
	if s == nil || s.store == nil {
		return out
	}
	for _, sess := range s.store.folderUsers() {
		if id := strings.TrimSpace(sess.WorktreeLeaseID); id != "" {
			out[id] = true
		}
	}
	for _, id := range s.ownLeases() {
		out[id] = true
	}
	return out
}

// OccupantSessionIDs returns all sessions occupying the actual checkout, including hidden children.
func (w *WorktreeCleanupService) OccupantSessionIDs(worktreePath string, _ bool) []string {
	if w == nil || w.svc == nil {
		return nil
	}
	sessions := w.svc.sessionsInCheckout(worktreePath, true)
	out := make([]string, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sess.ID)
	}
	return out
}

// ShouldKeepWorktreeForDirtyRule evaluates the exact 3-tier worktreeKeepWhen dirty protection rule:
//   - "any-local-files": keep if any tracked, untracked, or ignored local file exists
//   - "uncommitted-changes": keep if tracked or untracked changes exist (ignored files OK to delete)
//   - "tracked-changes": keep only if tracked files have uncommitted changes
func ShouldKeepWorktreeForDirtyRule(ctx context.Context, wtPath, keepWhen string) (bool, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	tier := agentproto.NormalizeWorktreeKeepWhen(keepWhen)
	var args []string
	switch tier {
	case agentproto.WorktreeKeepAnyLocalFiles:
		args = []string{"status", "--porcelain", "--untracked-files=normal", "--ignored", "--", ".", ":(exclude)node_modules", ":(exclude)**/node_modules"}
	case agentproto.WorktreeKeepTrackedChanges:
		args = []string{"status", "--porcelain", "--untracked-files=no"}
	default:
		args = []string{"status", "--porcelain", "--untracked-files=normal"}
	}
	cmd := childproc.Command(ctx, "git", args...)
	cmd.Dir = wtPath
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		// Fail safe: if git status cannot be determined, keep the worktree.
		return true, "git_status_error"
	}
	if strings.TrimSpace(string(out)) != "" {
		return true, tier
	}
	return false, ""
}

// ActiveOccupantSessionIDs returns non-archived occupants of the actual checkout, including hidden children.
func (w *WorktreeCleanupService) ActiveOccupantSessionIDs(worktreePath string, _ bool) []string {
	if w == nil || w.svc == nil {
		return nil
	}
	sessions := w.svc.sessionsInCheckout(worktreePath, false)
	out := make([]string, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sess.ID)
	}
	return out
}

// OnSessionArchived runs the worktreeOnDelete (last-thread-archived) cleanup rule after a session
// is archived when no other active session occupies the same worktree.
func (w *WorktreeCleanupService) OnSessionArchived(ctx context.Context, archived agentproto.Session) agentproto.WorktreeCleanupReport {
	var report agentproto.WorktreeCleanupReport
	wtPath := strings.TrimSpace(archived.WorktreePath)
	if w == nil || w.svc == nil || wtPath == "" || archived.IsHiddenChild() || archived.ProjectHost != "" {
		return report
	}
	resolved := w.svc.ResolveWorktreeSettings(archived.ProjectID)
	if !resolved.Cleanup.WorktreeOnDelete {
		return report
	}
	if _, err := os.Stat(wtPath); err != nil {
		return report
	}
	if len(w.ActiveOccupantSessionIDs(wtPath, true)) > 0 {
		report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{
			Path:      wtPath,
			ProjectID: archived.ProjectID,
			Branch:    archived.Branch,
			Reason:    "shared_with_active_sessions",
		})
		return report
	}
	if keep, reason := ShouldKeepWorktreeForDirtyRule(ctx, wtPath, resolved.Cleanup.WorktreeKeepWhen); keep {
		report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{
			Path:      wtPath,
			ProjectID: archived.ProjectID,
			Branch:    archived.Branch,
			Reason:    "dirty:" + reason,
		})
		return report
	}
	projRoot := ""
	if proj, ok := w.svc.store.FindProject(archived.ProjectID); ok {
		projRoot = proj.RootPath
	}
	if err := w.RemoveWorktree(ctx, wtPath, projRoot, true); err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}
	report.Removed = append(report.Removed, agentproto.WorktreeCleanupEntry{
		Path:      wtPath,
		ProjectID: archived.ProjectID,
		Branch:    archived.Branch,
		Reason:    "on_archive",
	})
	return report
}

// OnSessionDeleted runs the worktreeOnDelete rule after a session is permanently deleted
// (fallback if the worktree was kept on archive or not yet removed).
func (w *WorktreeCleanupService) OnSessionDeleted(ctx context.Context, deleted agentproto.Session) agentproto.WorktreeCleanupReport {
	return w.OnSessionDeletedWithOptions(ctx, deleted, false)
}

// OnSessionDeletedWithOptions deletes the session's unshared worktree after permanent deletion.
// When force is true, project archive/dirty-keep rules are bypassed so forced cleanup deletes dirty worktrees.
func (w *WorktreeCleanupService) OnSessionDeletedWithOptions(ctx context.Context, deleted agentproto.Session, force bool) agentproto.WorktreeCleanupReport {
	var report agentproto.WorktreeCleanupReport
	if w == nil || w.svc == nil || strings.TrimSpace(deleted.WorktreePath) == "" || deleted.ProjectHost != "" {
		return report
	}
	resolved := w.svc.ResolveWorktreeSettings(deleted.ProjectID)
	if !force && !resolved.Cleanup.WorktreeOnDelete {
		return report
	}
	if len(w.OccupantSessionIDs(deleted.WorktreePath, true)) > 0 {
		report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{
			Path:      deleted.WorktreePath,
			ProjectID: deleted.ProjectID,
			Branch:    deleted.Branch,
			Reason:    "shared_with_other_sessions",
		})
		return report
	}
	if !force {
		if keep, reason := ShouldKeepWorktreeForDirtyRule(ctx, deleted.WorktreePath, resolved.Cleanup.WorktreeKeepWhen); keep {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{
				Path:      deleted.WorktreePath,
				ProjectID: deleted.ProjectID,
				Branch:    deleted.Branch,
				Reason:    "dirty:" + reason,
			})
			return report
		}
	}
	projRoot := ""
	if proj, ok := w.svc.store.FindProject(deleted.ProjectID); ok {
		projRoot = proj.RootPath
	}
	if err := w.RemoveWorktree(ctx, deleted.WorktreePath, projRoot, true); err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}
	reason := "on_delete"
	if force {
		reason = "forced_on_delete"
	}
	report.Removed = append(report.Removed, agentproto.WorktreeCleanupEntry{
		Path:      deleted.WorktreePath,
		ProjectID: deleted.ProjectID,
		Branch:    deleted.Branch,
		Reason:    reason,
	})
	return report
}

// OnPRMerged opportunistically cleans up a worktree whose PR is observed as MERGED
// when worktreeOnMerge is enabled for projectID.
func (w *WorktreeCleanupService) OnPRMerged(ctx context.Context, projectID, branch string) agentproto.WorktreeCleanupReport {
	var report agentproto.WorktreeCleanupReport
	if w == nil || w.svc == nil || strings.TrimSpace(branch) == "" {
		return report
	}
	resolved := w.svc.ResolveWorktreeSettings(projectID)
	if !resolved.Cleanup.WorktreeOnMerge {
		return report
	}
	proj, ok := w.svc.store.FindProject(projectID)
	if !ok {
		return report
	}
	var targets []string
	users := map[string][]agentproto.Session{}
	for _, sess := range w.svc.store.folderUsers() {
		if sess.ProjectID != projectID || strings.TrimSpace(sess.WorktreePath) == "" || sess.Branch != branch {
			continue
		}
		norm := normalizeWorktreePathKey(sess.WorktreePath)
		if users[norm] == nil {
			targets = append(targets, sess.WorktreePath)
		}
		users[norm] = append(users[norm], sess)
	}

	for _, wtPath := range targets {
		if _, busy := w.svc.HasActiveTurnInCheckout(wtPath); busy {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: wtPath, ProjectID: projectID, Branch: branch, Reason: "active_turn"})
			continue
		}
		if keep, reason := ShouldKeepWorktreeForDirtyRule(ctx, wtPath, resolved.Cleanup.WorktreeKeepWhen); keep {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: wtPath, ProjectID: projectID, Branch: branch, Reason: "dirty:" + reason})
			continue
		}
		if keep := w.svc.loansReleased(ctx, users[normalizeWorktreePathKey(wtPath)]); keep != "" {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: wtPath, ProjectID: projectID, Branch: branch, Reason: keep})
			continue
		}
		if err := w.RemoveWorktree(ctx, wtPath, proj.RootPath, true); err != nil {
			report.Errors = append(report.Errors, err.Error())
			continue
		}
		w.clearSessionsBoundToWorktree(wtPath)
		report.Removed = append(report.Removed, agentproto.WorktreeCleanupEntry{Path: wtPath, ProjectID: projectID, Branch: branch, Reason: "on_merge"})
	}
	return report
}

// RunNow executes a cleanup sweep using persisted global/per-project WorktreeSettings.
func (w *WorktreeCleanupService) RunNow(ctx context.Context, opts agentproto.WorktreeCleanupRunOptions) agentproto.WorktreeCleanupReport {
	return w.RunWithRules(ctx, opts)
}

// RunWithRules executes a cleanup sweep across all worktree-bound sessions (active + archived).
func (w *WorktreeCleanupService) RunWithRules(ctx context.Context, opts agentproto.WorktreeCleanupRunOptions) agentproto.WorktreeCleanupReport {
	var report agentproto.WorktreeCleanupReport
	if w == nil || w.svc == nil {
		return report
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := w.svc.currentTime()

	type wtGroup struct {
		path      string
		projectID string
		projRoot  string
		branch    string
		sessions  []agentproto.Session
	}
	groups := make(map[string]*wtGroup)

	w.svc.store.mu.RLock()
	projRoots := make(map[string]string, len(w.svc.store.projects))
	for _, p := range w.svc.store.projects {
		if !p.IsElsewhere() {
			projRoots[p.ID] = p.RootPath
		}
	}
	users := w.svc.store.folderUsersLocked()
	w.svc.store.mu.RUnlock()
	for _, sess := range users {
		if strings.TrimSpace(sess.WorktreePath) == "" {
			continue
		}
		if opts.ProjectID != "" && sess.ProjectID != opts.ProjectID {
			continue
		}
		norm := normalizeWorktreePathKey(sess.WorktreePath)
		g, ok := groups[norm]
		if !ok {
			g = &wtGroup{
				path:      sess.WorktreePath,
				projectID: sess.ProjectID,
				projRoot:  projRoots[sess.ProjectID],
				branch:    sess.Branch,
			}
			groups[norm] = g
		}
		g.sessions = append(g.sessions, sess)
	}

	for _, g := range groups {
		if _, err := os.Stat(g.path); err != nil {
			continue
		}
		if len(opts.AllowRoots) > 0 {
			if !isUnderAnyRoot(g.path, opts.AllowRoots) {
				continue
			}
		} else if w.svc != nil && w.svc.Worktrees() != nil {
			if checker, ok := w.svc.Worktrees().(worktreeManagedPathChecker); ok && !checker.IsManagedPath(g.path) {
				continue
			}
		}
		rules := w.svc.ResolveWorktreeSettings(g.projectID).Cleanup
		if opts.OverrideRules != nil {
			rules = *opts.OverrideRules
		}
		if _, busy := w.svc.HasActiveTurnInCheckout(g.path); busy {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: g.path, ProjectID: g.projectID, Branch: g.branch, Reason: "active_turn"})
			continue
		}

		reason := evaluateCleanupTriggers(ctx, now, g.path, g.projRoot, g.branch, g.sessions, rules)
		if reason == "" {
			continue
		}
		if keep, dirtyReason := ShouldKeepWorktreeForDirtyRule(ctx, g.path, rules.WorktreeKeepWhen); keep {
			report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: g.path, ProjectID: g.projectID, Branch: g.branch, Reason: "dirty:" + dirtyReason})
			continue
		}
		if !opts.DryRun {
			if keep := w.svc.loansReleased(ctx, g.sessions); keep != "" {
				report.Kept = append(report.Kept, agentproto.WorktreeCleanupEntry{Path: g.path, ProjectID: g.projectID, Branch: g.branch, Reason: keep})
				continue
			}
			// Dirty check already passed for the configured worktreeKeepWhen tier, so force=true
			// safely removes permitted untracked/ignored files and submodules without failing git worktree remove.
			if err := w.RemoveWorktree(ctx, g.path, g.projRoot, true); err != nil {
				report.Errors = append(report.Errors, err.Error())
				continue
			}
			w.clearSessionsBoundToWorktree(g.path)
		}
		report.Removed = append(report.Removed, agentproto.WorktreeCleanupEntry{
			Path:      g.path,
			ProjectID: g.projectID,
			Branch:    g.branch,
			Reason:    reason,
			DryRun:    opts.DryRun,
		})
	}
	return report
}

func (w *WorktreeCleanupService) clearSessionsBoundToWorktree(wtPath string) {
	if w == nil || w.svc == nil {
		return
	}
	empty := ""
	for _, sess := range w.svc.store.ListSessionsByWorktreePath(wtPath, true) {
		_, _, _ = w.svc.UpdateSessionWorkspace(sess.ID, agentproto.SessionWorkspacePatch{
			WorktreePath:    &empty,
			WorktreeLeaseID: &empty,
			TaskFolderRoot:  &empty,
		})
	}
}

func evaluateCleanupTriggers(ctx context.Context, now time.Time, wtPath, projRoot, branch string, sessions []agentproto.Session, rules agentproto.WorktreeCleanupRules) string {
	// 1. worktreeSettledAfterDays (0 days allowed; honors LastSettledAt across auto-archived sessions!)
	if rules.WorktreeSettledAfterDays != nil && *rules.WorktreeSettledAfterDays >= 0 && len(sessions) > 0 {
		allSettled := true
		var latestSettledMs int64
		for _, sess := range sessions {
			var ts int64
			if sess.SettledAt != nil && *sess.SettledAt > 0 {
				ts = *sess.SettledAt
			} else if sess.LastSettledAt != nil && *sess.LastSettledAt > 0 {
				ts = *sess.LastSettledAt
			}
			if ts == 0 {
				allSettled = false
				break
			}
			if ts > latestSettledMs {
				latestSettledMs = ts
			}
		}
		if allSettled && latestSettledMs > 0 {
			cutoff := now.Add(-time.Duration(*rules.WorktreeSettledAfterDays) * 24 * time.Hour).UnixMilli()
			if latestSettledMs <= cutoff {
				return "settled_after_days"
			}
		}
	}

	// 2. worktreeAfterDays
	if rules.WorktreeAfterDays != nil && *rules.WorktreeAfterDays > 0 {
		var latestMs int64
		for _, sess := range sessions {
			if sess.UpdatedAt > latestMs {
				latestMs = sess.UpdatedAt
			}
		}
		if st, err := os.Stat(wtPath); err == nil {
			if mt := st.ModTime().UnixMilli(); mt > latestMs {
				latestMs = mt
			}
		}
		cutoff := now.Add(-time.Duration(*rules.WorktreeAfterDays) * 24 * time.Hour).UnixMilli()
		if latestMs > 0 && latestMs <= cutoff {
			return "after_days"
		}
	}

	// 3. worktreeUnchanged (0 commits ahead of base branch)
	if rules.WorktreeUnchanged && projRoot != "" && branch != "" {
		baseRef := readKongBaseRef(ctx, projRoot, branch)
		if baseRef == "" {
			baseRef = detectDefaultRefRestore(ctx, projRoot)
		}
		if commitsAheadCount(ctx, wtPath, baseRef) == 0 {
			return "unchanged"
		}
	}

	return ""
}

func readKongBaseRef(ctx context.Context, repoRoot, branch string) string {
	cmd := childproc.Command(ctx, "git", "config", "--get", "branch."+branch+".kong-base")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func commitsAheadCount(ctx context.Context, wtPath, baseRef string) int {
	if baseRef == "" {
		return -1
	}
	cmd := childproc.Command(ctx, "git", "rev-list", "--count", baseRef+"..HEAD")
	cmd.Dir = wtPath
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return -1
	}
	var n int
	_, err = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n)
	if err != nil {
		return -1
	}
	return n
}

func isUnderAnyRoot(p string, roots []string) bool {
	normP := normalizeWorktreePathKey(p)
	for _, r := range roots {
		normR := normalizeWorktreePathKey(r)
		if normR != "" && isPathWithinDir(normR, normP) {
			return true
		}
	}
	return false
}

// RemoveWorktree safely removes a linked worktree directory and clears its lease if tracked.
func (w *WorktreeCleanupService) RemoveWorktree(ctx context.Context, wtPath, projectRoot string, force bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanPath := strings.TrimSpace(wtPath)
	if cleanPath == "" {
		return fmt.Errorf("worktree_path is required")
	}
	if w != nil && w.svc != nil {
		if occupant, busy := w.svc.HasActiveTurnInCheckout(cleanPath); busy {
			return fmt.Errorf("worktree has active work in session %s", occupant.ID)
		}
	}
	// If tracked by WorktreeManager, release via manager first.
	if w != nil && w.svc != nil && w.svc.Worktrees() != nil {
		normTarget := normalizeWorktreePathKey(cleanPath)
		w.svc.store.mu.RLock()
		projIDs := make([]string, 0, len(w.svc.store.projects))
		for _, p := range w.svc.store.projects {
			projIDs = append(projIDs, p.ID)
		}
		w.svc.store.mu.RUnlock()
		for _, pid := range projIDs {
			for _, lease := range w.svc.Worktrees().ListByProject(pid) {
				if normalizeWorktreePathKey(lease.Path) == normTarget {
					return w.svc.Worktrees().Release(ctx, lease.ID, force)
				}
			}
		}
	}
	repoDir := strings.TrimSpace(projectRoot)
	if repoDir == "" {
		repoDir = filepath.Dir(cleanPath)
	}
	args := []string{"-c", "status.showUntrackedFiles=normal", "worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--", cleanPath)
	cmd := childproc.Command(ctx, "git", args...)
	cmd.Dir = repoDir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("git worktree remove: %s", msg)
		}
		return err
	}
	return nil
}
