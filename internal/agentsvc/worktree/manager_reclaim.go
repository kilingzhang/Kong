//go:build !ios && !android

package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

func (m *Manager) checkoutClonedSubmodules(ctx context.Context, worktreePath, mode string) {
	out, err := m.runCmd(ctx, worktreePath, "git", "config", "-z", "--blob", "HEAD:.gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	if err != nil {
		return
	}
	var cloned []string
	for _, rec := range strings.Split(string(out), "\x00") {
		_, subPath, ok := strings.Cut(rec, "\n")
		if !ok || subPath == "" {
			continue
		}
		if _, sErr := os.Stat(filepath.Join(worktreePath, filepath.FromSlash(subPath), ".git")); sErr == nil {
			cloned = append(cloned, subPath)
		}
	}
	if len(cloned) == 0 {
		return
	}
	args := []string{"submodule", "update", "--init"}
	if mode == agentproto.WorktreeSubmodulesRecursive {
		args = append(args, "--recursive")
	}
	args = append(args, "--force", "--")
	args = append(args, cloned...)
	_, _ = m.runCmd(ctx, worktreePath, "git", args...)
}

// Get returns the tracked WorktreeLease for leaseID if present.
func (m *Manager) Get(leaseID string) (agentsvc.WorktreeLease, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	lease, ok := m.leases[strings.TrimSpace(leaseID)]
	return lease, ok
}

// ListByProject returns all tracked worktree leases for projectID sorted by creation time.
func (m *Manager) ListByProject(projectID string) []agentsvc.WorktreeLease {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []agentsvc.WorktreeLease
	for _, lease := range m.leases {
		if lease.ProjectID == projectID {
			out = append(out, lease)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SampleStatuses samples git metadata (branch, HEAD SHA, dirty flag, touched files) for every leased
// worktree of projectID using a single batched `git worktree list --porcelain` per repository plus
// concurrent bounded status probes (zero serial git loops) and single-flight request coalescing.
func (m *Manager) SampleStatuses(ctx context.Context, projectID string) (map[string]agentsvc.WorktreeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := m.nowFn()

	m.mu.Lock()
	if m.cacheTTL > 0 {
		if entry, ok := m.cache[projectID]; ok && now.Before(entry.expiresAt) {
			cloned := cloneStatusMap(entry.statuses)
			m.mu.Unlock()
			return cloned, nil
		}
	}
	if call, ok := m.inflight[projectID]; ok {
		m.mu.Unlock()
		select {
		case <-call.done:
			return cloneStatusMap(call.statuses), call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	leases := make([]agentsvc.WorktreeLease, 0)
	for _, lease := range m.leases {
		if lease.ProjectID == projectID {
			leases = append(leases, lease)
		}
	}
	if len(leases) == 0 {
		m.mu.Unlock()
		return map[string]agentsvc.WorktreeStatus{}, nil
	}

	call := &inflightSample{done: make(chan struct{})}
	m.inflight[projectID] = call
	m.mu.Unlock()

	statuses, err := m.sampleProjectBatch(ctx, leases)

	m.mu.Lock()
	call.statuses = statuses
	call.err = err
	close(call.done)
	delete(m.inflight, projectID)
	if err == nil && m.cacheTTL > 0 {
		m.cache[projectID] = cachedSample{
			expiresAt: m.nowFn().Add(m.cacheTTL),
			statuses:  cloneStatusMap(statuses),
		}
	}
	m.mu.Unlock()

	if err != nil {
		return nil, err
	}
	return cloneStatusMap(statuses), nil
}

type porcelainWorktree struct {
	Path    string
	HeadSHA string
	Branch  string
}

func (m *Manager) sampleProjectBatch(ctx context.Context, leases []agentsvc.WorktreeLease) (map[string]agentsvc.WorktreeStatus, error) {
	// Step 1: Group by ProjectRoot and execute ONE `git worktree list --porcelain` per repository
	// so path, HEAD SHA, and branch metadata for all leases are fetched in a single git call.
	roots := make(map[string]struct{})
	for _, lease := range leases {
		if strings.TrimSpace(lease.ProjectRoot) != "" {
			roots[lease.ProjectRoot] = struct{}{}
		}
	}

	metaByPath := make(map[string]porcelainWorktree)
	var metaMu sync.Mutex
	var metaWG sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for root := range roots {
		root := root
		metaWG.Add(1)
		go func() {
			defer metaWG.Done()
			out, err := m.runCmd(ctx, root, "git", "--no-optional-locks", "worktree", "list", "--porcelain")
			if err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			parsed := parseWorktreeListPorcelain(string(out))
			metaMu.Lock()
			for _, wt := range parsed {
				metaByPath[canonicalPath(wt.Path)] = wt
			}
			metaMu.Unlock()
		}()
	}
	metaWG.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	// Step 2: Sample working-tree dirtiness & touched files across leases concurrently in one bounded batch.
	results := make(map[string]agentsvc.WorktreeStatus, len(leases))
	var resMu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, m.maxConcurrency)

	for _, lease := range leases {
		lease := lease
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errOnce.Do(func() { firstErr = ctx.Err() })
				return
			}

			st := agentsvc.WorktreeStatus{
				LeaseID: lease.ID,
				Path:    lease.Path,
				Branch:  lease.Branch,
				HeadSHA: lease.BaseSHA,
			}
			if wt, ok := metaByPath[canonicalPath(lease.Path)]; ok {
				if wt.Branch != "" {
					st.Branch = wt.Branch
				}
				if wt.HeadSHA != "" {
					st.HeadSHA = wt.HeadSHA
				}
			}

			if _, statErr := os.Stat(lease.Path); statErr == nil {
				out, err := m.runCmd(ctx, lease.Path, "git", "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
				if err != nil {
					errOnce.Do(func() { firstErr = err })
					return
				}
				touched := parseGitStatusPorcelainZ(out)
				st.Dirty = len(touched) > 0
				st.TouchedFiles = touched
			}

			resMu.Lock()
			results[lease.ID] = st
			resMu.Unlock()
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

// Release safely removes a leased worktree. When force is false, Release refuses with ErrWorktreeDirty
// if uncommitted or untracked changes remain in the worktree so work is never lost silently.
func (m *Manager) Release(ctx context.Context, leaseID string, force bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	leaseID = strings.TrimSpace(leaseID)
	m.mu.RLock()
	lease, ok := m.leases[leaseID]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrLeaseNotFound, leaseID)
	}

	if _, statErr := os.Stat(lease.Path); statErr == nil {
		if !force {
			dirty, err := m.isWorktreeDirty(ctx, lease.Path)
			if err != nil {
				return fmt.Errorf("inspect worktree cleanliness for %s: %w", leaseID, err)
			}
			if dirty {
				return fmt.Errorf("%w: %s (%s)", ErrWorktreeDirty, leaseID, lease.Path)
			}
		}

		if err := RemoveLinkedWorktree(ctx, lease.ProjectRoot, lease.Path, force, m.runCmd); err != nil {
			return fmt.Errorf("git worktree remove %s: %w", lease.Path, err)
		}
	} else if lease.ProjectRoot != "" {
		_, _ = m.runCmd(ctx, lease.ProjectRoot, "git", "worktree", "prune")
	}

	m.mu.Lock()
	delete(m.leases, leaseID)
	delete(m.cache, lease.ProjectID)
	saveErr := m.saveStoreLocked()
	if saveErr != nil {
		// Keep memory aligned with the store: the lease row is still on disk,
		// and a retry must see it instead of reporting ErrLeaseNotFound.
		m.leases[leaseID] = lease
	}
	m.mu.Unlock()
	return saveErr
}

// ReclaimOrphans removes tracked or untracked orphan worktrees under <StateDir>/worktrees/
// whose lease IDs are not present in activeLeaseIDs. Parent-level relative-replace symlinks
// and dirty worktrees with uncommitted edits are preserved safely.
func (m *Manager) ReclaimOrphans(ctx context.Context, activeLeaseIDs map[string]bool) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	type candidate struct {
		leaseID     string
		projectID   string
		projectRoot string
		path        string
		tracked     bool
	}

	seen := make(map[string]bool)
	removedLeases := make(map[string]agentsvc.WorktreeLease)
	var candidates []candidate

	// 1. Tracked leases not in activeLeaseIDs.
	// NEVER reclaim user session worktrees (Origin == "session") or Creation Mode worktrees during startup orphan sweep;
	// user worktrees are governed exclusively by explicit deletion or WorktreeCleanupService rules.
	m.mu.RLock()
	isLive := func(id string, lease agentsvc.WorktreeLease) bool {
		return activeLeaseIDs[id] || lease.Origin == agentproto.WorktreeOriginSession || lease.Origin == agentproto.WorktreeOriginCreation
	}
	// A directory that any live lease points at is off limits, even when a stale lease
	// record happens to reference the same path.
	livePaths := make(map[string]bool)
	for id, lease := range m.leases {
		if isLive(id, lease) {
			livePaths[canonicalPath(lease.Path)] = true
		}
	}
	for id, lease := range m.leases {
		leasePath := canonicalPath(lease.Path)
		seen[leasePath] = true
		if isLive(id, lease) || livePaths[leasePath] {
			continue
		}
		candidates = append(candidates, candidate{
			leaseID:     id,
			projectID:   lease.ProjectID,
			projectRoot: lease.ProjectRoot,
			path:        lease.Path,
			tracked:     true,
		})
	}
	m.mu.RUnlock()

	// 2. Untracked real directories under <StateDir>/worktrees/<projectID>/<entry>:
	// ONLY consider directories that are either crashed `kong-create-*` locked linked worktrees
	// or unreferenced legacy Swarm/scheduled single-repo linked worktrees. NEVER touch unknown
	// container directories (such as multi-repo Task Folders).
	projEntries, err := os.ReadDir(m.rootDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, projEntry := range projEntries {
		if !projEntry.IsDir() || projEntry.Type()&os.ModeSymlink != 0 {
			continue
		}
		projectID := projEntry.Name()
		projDir := filepath.Join(m.rootDir, projectID)
		entries, rErr := os.ReadDir(projDir)
		if rErr != nil {
			continue
		}
		for _, entry := range entries {
			// NEVER reclaim parent-level relative go.mod replace symlinks!
			if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			leaseID := entry.Name()
			if activeLeaseIDs[leaseID] {
				continue
			}
			fullPath := filepath.Join(projDir, leaseID)
			if seen[canonicalPath(fullPath)] {
				continue
			}
			seen[canonicalPath(fullPath)] = true
			if !IsLinkedWorktree(fullPath) {
				// Skip multi-repo Task Folders and non-worktree directories; NEVER os.RemoveAll unknown containers!
				continue
			}
			mainRoot := inferMainRepoRootFromWorktree(fullPath)
			if mainRoot == "" {
				continue
			}
			candidates = append(candidates, candidate{
				leaseID:     leaseID,
				projectID:   projectID,
				projectRoot: mainRoot,
				path:        fullPath,
				tracked:     false,
			})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].leaseID < candidates[j].leaseID
	})

	var reclaimed []string
	prunedRoots := make(map[string]bool)
	storeDirty := false

	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			break
		}
		_, statErr := os.Stat(c.path)
		if statErr == nil {
			if c.projectRoot == "" || !IsLinkedWorktree(c.path) {
				continue
			}
			crashedCreateLock := hasKongCreateLock(c.path)
			if !crashedCreateLock {
				dirty, dErr := m.isWorktreeDirty(ctx, c.path)
				if dErr != nil || dirty {
					// Preserve dirty or unreadable orphan worktrees so uncommitted edits are never lost.
					continue
				}
			} else {
				// Unlock crashed `kong-create-*` worktrees before safe removal.
				_, _ = m.runCmd(ctx, c.projectRoot, "git", "worktree", "unlock", c.path)
			}
			if rErr := RemoveLinkedWorktree(ctx, c.projectRoot, c.path, crashedCreateLock, m.runCmd); rErr != nil {
				continue
			}
			prunedRoots[c.projectRoot] = true
		} else if c.projectRoot != "" {
			prunedRoots[c.projectRoot] = true
		}

		reclaimed = append(reclaimed, c.leaseID)
		if c.tracked {
			m.mu.Lock()
			if removed, ok := m.leases[c.leaseID]; ok {
				removedLeases[c.leaseID] = removed
				delete(m.leases, c.leaseID)
			}
			delete(m.cache, c.projectID)
			m.mu.Unlock()
			storeDirty = true
		}
	}

	for root := range prunedRoots {
		_, _ = m.runCmd(ctx, root, "git", "worktree", "prune")
	}

	if storeDirty {
		m.mu.Lock()
		err := m.saveStoreLocked()
		if err != nil {
			// The store still lists these leases; restore them so memory and
			// disk agree and a retry can reclaim them again.
			for id, lease := range removedLeases {
				m.leases[id] = lease
			}
		}
		m.mu.Unlock()
		if err != nil {
			return reclaimed, err
		}
	}
	return reclaimed, nil
}

func (m *Manager) isWorktreeDirty(ctx context.Context, path string) (bool, error) {
	out, err := m.runCmd(ctx, path, "git", "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	return len(parseGitStatusPorcelainZ(out)) > 0, nil
}

// ParseGoModRelativeReplaces inspects goModBytes for relative `../<dir>` replace targets
// and returns the sorted, deduplicated top-level sibling directory names (e.g. "mygo" for "../mygo"
// or "../mygo/sub"). Internal "./" replaces and remote module version replaces are ignored.
func ParseGoModRelativeReplaces(goModBytes []byte) []string {
	lines := strings.Split(string(goModBytes), "\n")
	inReplaceBlock := false
	seen := make(map[string]bool)
	var dirs []string

	addTarget := func(rawTarget string) {
		target := strings.TrimSpace(rawTarget)
		if unq, err := strconv.Unquote(target); err == nil {
			target = unq
		} else {
			target = strings.Trim(target, "\"`")
		}
		target = filepath.ToSlash(target)
		if !strings.HasPrefix(target, "../") || strings.HasPrefix(target, "../../") {
			return
		}
		rest := strings.TrimPrefix(target, "../")
		seg, _, _ := strings.Cut(rest, "/")
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			return
		}
		if !seen[seg] {
			seen[seg] = true
			dirs = append(dirs, seg)
		}
	}

	parseReplaceLine := func(line string) {
		idx := strings.Index(line, "=>")
		if idx < 0 {
			return
		}
		rhs := strings.TrimSpace(line[idx+2:])
		if rhs == "" {
			return
		}
		target := firstGoModToken(rhs)
		if target != "" {
			addTarget(target)
		}
	}

	for _, rawLine := range lines {
		line := stripGoModComment(rawLine)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inReplaceBlock {
			if strings.HasPrefix(line, ")") {
				inReplaceBlock = false
				continue
			}
			if idx := strings.IndexByte(line, ')'); idx >= 0 {
				parseReplaceLine(strings.TrimSpace(line[:idx]))
				inReplaceBlock = false
				continue
			}
			parseReplaceLine(line)
			continue
		}
		if !strings.HasPrefix(line, "replace") {
			continue
		}
		after := strings.TrimSpace(strings.TrimPrefix(line, "replace"))
		if after == "" {
			continue
		}
		// Ensure "replace" was a keyword, not a prefix of another identifier.
		if len(line) > len("replace") && line[len("replace")] != ' ' && line[len("replace")] != '\t' && line[len("replace")] != '(' {
			continue
		}
		if strings.HasPrefix(after, "(") {
			rest := strings.TrimSpace(strings.TrimPrefix(after, "("))
			if idx := strings.IndexByte(rest, ')'); idx >= 0 {
				parseReplaceLine(strings.TrimSpace(rest[:idx]))
				continue
			}
			if rest != "" {
				parseReplaceLine(rest)
			}
			inReplaceBlock = true
			continue
		}
		parseReplaceLine(after)
	}

	sort.Strings(dirs)
	return dirs
}

func stripGoModComment(line string) string {
	inQuote := byte(0)
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote != 0 {
			if ch == '\\' && inQuote == '"' && i+1 < len(line) {
				i++
				continue
			}
			if ch == inQuote {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '`' {
			inQuote = ch
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return line[:i]
		}
	}
	return line
}

func firstGoModToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s[0] == '"' || s[0] == '`' {
		quote := s[0]
		for i := 1; i < len(s); i++ {
			if quote == '"' && s[i] == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if s[i] == quote {
				return s[:i+1]
			}
		}
		return s
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// EnsureGoModRelativeSymlinks reads <projectRoot>/go.mod and ensures matching sibling symlinks
// exist inside projectWorktreeParentDir (<StateDir>/worktrees/<projectID>) for each relative
// `../<dir>` replace directive whose target directory exists beside projectRoot.
func EnsureGoModRelativeSymlinks(projectRoot, projectWorktreeParentDir string) error {
	goModPath := filepath.Join(projectRoot, "go.mod")
	data, err := os.ReadFile(goModPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	relDirs := ParseGoModRelativeReplaces(data)
	if len(relDirs) == 0 {
		return nil
	}
	if err := os.MkdirAll(projectWorktreeParentDir, 0o755); err != nil {
		return err
	}

	parentOfProject := filepath.Dir(projectRoot)
	for _, dirName := range relDirs {
		absTarget := filepath.Join(parentOfProject, dirName)
		if _, err := os.Stat(absTarget); err != nil {
			// Skip missing optional sibling directories rather than planting dangling symlinks.
			continue
		}
		if resolved, err := filepath.EvalSymlinks(absTarget); err == nil {
			absTarget = resolved
		}
		linkPath := filepath.Join(projectWorktreeParentDir, dirName)
		fi, lErr := os.Lstat(linkPath)
		if lErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				if curTarget, rErr := os.Readlink(linkPath); rErr == nil && curTarget == absTarget {
					continue
				}
				if rmErr := os.Remove(linkPath); rmErr != nil {
					return rmErr
				}
			} else {
				// Never overwrite a real directory or file.
				continue
			}
		} else if !errors.Is(lErr, os.ErrNotExist) {
			return lErr
		}
		if err := os.Symlink(absTarget, linkPath); err != nil {
			return err
		}
	}
	return nil
}

func parseWorktreeListPorcelain(raw string) []porcelainWorktree {
	var out []porcelainWorktree
	var cur porcelainWorktree
	hasCur := false

	flush := func() {
		if hasCur && cur.Path != "" {
			out = append(out, cur)
		}
		cur = porcelainWorktree{}
		hasCur = false
	}

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur.Path = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
			hasCur = true
		case strings.HasPrefix(line, "HEAD "):
			cur.HeadSHA = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		}
	}
	flush()
	return out
}

func parseGitStatusPorcelainZ(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	records := bytes.Split(raw, []byte{0})
	seen := make(map[string]bool)
	var files []string
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}
		xy := string(rec[:2])
		path := string(rec[3:])
		if path != "" && !seen[path] {
			seen[path] = true
			files = append(files, path)
		}
		// Rename/copy entries carry an extra NUL-terminated original path right after the destination path.
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
	}
	sort.Strings(files)
	return files
}

func inferMainRepoRootFromWorktree(worktreePath string) string {
	dotGit := filepath.Join(worktreePath, ".git")
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Clean(filepath.Join(worktreePath, gitDir))
	}
	commonRaw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	commonDir := strings.TrimSpace(string(commonRaw))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Clean(filepath.Join(gitDir, commonDir))
	}
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return ""
}

func validatePathSegment(raw, field string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s is required", ErrInvalidOption, field)
	}
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
		return "", fmt.Errorf("%w: %s contains illegal path characters", ErrInvalidOption, field)
	}
	return trimmed, nil
}

func generateLeaseID(memberName string) string {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	suffix := hex.EncodeToString(rnd[:])
	prefix := strings.Trim(sanitizeSegRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(memberName)), "-"), "-.")
	if prefix == "" {
		prefix = "lease"
	}
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	return fmt.Sprintf("wt-%s-%s", prefix, suffix)
}

func canonicalPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func hasKongCreateLock(wtPath string) bool {
	raw, err := os.ReadFile(filepath.Join(wtPath, ".git"))
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return false
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wtPath, gitDir)
	}
	lockRaw, err := os.ReadFile(filepath.Join(gitDir, "locked"))
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(lockRaw)), "kong-create-")
}

// UpdateLeaseBranch updates the persisted branch name on an active lease after parallel branch rename.
func (m *Manager) UpdateLeaseBranch(leaseID, newBranch string) {
	id := strings.TrimSpace(leaseID)
	br := strings.TrimSpace(newBranch)
	if m == nil || id == "" || br == "" {
		return
	}
	m.mu.Lock()
	if lease, ok := m.leases[id]; ok && lease.Branch != br {
		lease.Branch = br
		m.leases[id] = lease
		_ = m.saveStoreLocked()
	}
	m.mu.Unlock()
}

func cloneStatusMap(in map[string]agentsvc.WorktreeStatus) map[string]agentsvc.WorktreeStatus {
	if in == nil {
		return nil
	}
	out := make(map[string]agentsvc.WorktreeStatus, len(in))
	for k, v := range in {
		v.TouchedFiles = slices.Clone(v.TouchedFiles)
		out[k] = v
	}
	return out
}
