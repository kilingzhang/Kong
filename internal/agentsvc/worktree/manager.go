//go:build !ios && !android

// Package worktree manages isolated Git worktrees across interactive sessions and schedulers.
// Active spec: docs/specs/worktrees.md
package worktree

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongdb"
)

// AcquireProgress receives streaming lifecycle callbacks during worktree creation.
type AcquireProgress struct {
	OnWorktreeClaimed    func(worktreePath string)
	OnCheckoutPercent    func(percent int)
	OnSubmodulesStarted  func()
	OnSubmodulesSkipped  func(reason string)
	OnSubmoduleLine      func(line string)
	OnSubmodulesFinished func(ok bool, detail string)
}

var (
	_ agentsvc.WorktreeManager = (*Manager)(nil)

	// ErrWorktreeDirty indicates a release was requested without force on a worktree with uncommitted changes.
	ErrWorktreeDirty = errors.New("worktree has uncommitted changes")
	// ErrLeaseNotFound indicates the requested worktree lease ID does not exist.
	ErrLeaseNotFound = errors.New("worktree lease not found")
	// ErrInvalidOption indicates a required acquire option or path segment is invalid.
	ErrInvalidOption = errors.New("invalid worktree option")

	sanitizeSegRe         = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
	gitCheckoutProgressRe = regexp.MustCompile(`(\d{1,3})%`)
)

const (
	defaultMaxConcurrency = 8
)

// CommandRunner executes a command and returns its combined stdout bytes and error.
// Callers may inject a custom runner in tests to observe or stub git invocations.
type CommandRunner func(ctx context.Context, dir string, name string, args ...string) ([]byte, error)

// Options configures a worktree Manager rooted under StateDir/worktrees.
type Options struct {
	StateDir       string
	DB             *kongdb.DB
	CacheTTL       time.Duration // Optional metadata cache TTL for SampleStatuses; 0 disables time-based caching while preserving single-flight coalescing.
	MaxConcurrency int           // Max concurrent status probes inside a single SampleStatuses batch; defaults to 8.
	RunCommand     CommandRunner // Optional command runner override for tests.
	Now            func() time.Time
}

type cachedSample struct {
	expiresAt time.Time
	statuses  map[string]agentsvc.WorktreeStatus
}

type inflightSample struct {
	done     chan struct{}
	statuses map[string]agentsvc.WorktreeStatus
	err      error
}

// Manager implements agentsvc.WorktreeManager for isolated git worktree leases under
// <StateDir>/worktrees (or a user-configured worktrees directory), with single-batch git
// metadata sampling, relative ../<dir> go.mod replace symlink management, and safe orphan reclamation.
type Manager struct {
	db             *kongdb.DB
	stateDir       string
	rootDir        string
	settings       *SettingsStore
	checkoutCache  *CheckoutCache
	cacheTTL       time.Duration
	maxConcurrency int
	runCmd         CommandRunner
	nowFn          func() time.Time

	lockSupportOnce sync.Once
	supportsLock    bool

	mu       sync.RWMutex
	leases   map[string]agentsvc.WorktreeLease
	cache    map[string]cachedSample
	inflight map[string]*inflightSample
}

// NewManager constructs a WorktreeManager rooted at <opts.StateDir>/worktrees and loads
// any persisted lease metadata and worktree settings from <opts.StateDir>/kong.db.
func NewManager(opts Options) (*Manager, error) {
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		return nil, fmt.Errorf("%w: state_dir is required", ErrInvalidOption)
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	rootDir := filepath.Join(absState, "worktrees")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, err
	}

	maxConc := opts.MaxConcurrency
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrency
	}
	runner := opts.RunCommand
	if runner == nil {
		runner = defaultRunCommand
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var db *kongdb.DB
	if opts.DB != nil {
		db = opts.DB.Clone()
	} else {
		opened, oErr := kongdb.OpenStateDir(absState)
		if oErr != nil {
			return nil, oErr
		}
		db = opened
	}

	cacheDir := filepath.Join(absState, "worktree-checkout-cache")
	m := &Manager{
		db:             db,
		stateDir:       absState,
		rootDir:        rootDir,
		checkoutCache:  NewCheckoutCache(cacheDir, runner),
		cacheTTL:       opts.CacheTTL,
		maxConcurrency: maxConc,
		runCmd:         runner,
		nowFn:          nowFn,
		leases:         make(map[string]agentsvc.WorktreeLease),
		cache:          make(map[string]cachedSample),
		inflight:       make(map[string]*inflightSample),
	}
	settingsStore, err := NewSettingsStore(absState, func() {
		if m.checkoutCache != nil {
			_ = m.checkoutCache.Clear()
		}
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	m.settings = settingsStore
	if err := m.loadStore(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return m, nil
}

// Close releases the manager's SQLite references (both manager and settings store).
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	var firstErr error
	if m.settings != nil {
		if err := m.settings.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	m.mu.Lock()
	db := m.db
	m.db = nil
	m.mu.Unlock()
	if db != nil {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CheckoutCache returns the optional APFS CoW checkout cache attached to m (nil on non-darwin).
func (m *Manager) CheckoutCache() *CheckoutCache {
	return m.checkoutCache
}

// RootDir returns the default <StateDir>/worktrees directory managed by m.
func (m *Manager) RootDir() string {
	return m.rootDir
}

// Settings returns the persisted WorktreeSettings store attached to m.
func (m *Manager) Settings() *SettingsStore {
	return m.settings
}

// WorktreeSettingsSnapshot implements agentsvc's settings provider bridge.
func (m *Manager) WorktreeSettingsSnapshot() agentsvc.WorktreeSettings {
	if m.settings == nil {
		return agentsvc.DefaultWorktreeSettings()
	}
	return m.settings.Get()
}

// UpdateWorktreeSettingsSnapshot replaces and persists host-wide WorktreeSettings.
func (m *Manager) UpdateWorktreeSettingsSnapshot(next agentsvc.WorktreeSettings) (agentsvc.WorktreeSettings, error) {
	if m.settings == nil {
		return next, errors.New("settings store unavailable")
	}
	return m.settings.Update(func(cur *agentsvc.WorktreeSettings) {
		*cur = next
	})
}

// ResolveWorktreeSettingsForProject resolves effective flat settings for projectID.
func (m *Manager) ResolveWorktreeSettingsForProject(projectID string) agentsvc.ResolvedWorktreeSettings {
	if m.settings == nil {
		def := agentsvc.DefaultWorktreeSettings()
		return agentsvc.ResolvedWorktreeSettings{
			FastCheckout:                def.FastCheckout,
			NewWorktreesStartFromOrigin: def.NewWorktreesStartFromOrigin,
			WorktreeSubmodules:          def.WorktreeSubmodules,
			BranchNamingMode:            def.BranchNamingMode,
			BranchNamePrefix:            def.BranchNamePrefix,
			Cleanup:                     def.Cleanup,
		}
	}
	return m.settings.ResolveForProject(projectID)
}

// IsManagedPath reports whether worktreePath is either a tracked lease path or a valid
// 2-level child under any managed worktree directory.
func (m *Manager) IsManagedPath(worktreePath string) bool {
	if worktreePath == "" {
		return false
	}
	home, _ := os.UserHomeDir()
	if m.settings != nil && IsManagedWorktreePath(worktreePath, m.settings.Get(), m.rootDir, home) {
		return true
	}
	target := canonicalPath(worktreePath)
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, lease := range m.leases {
		if canonicalPath(lease.Path) == target {
			return true
		}
	}
	return false
}

func defaultRunCommand(ctx context.Context, dir string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideCmdWindow(cmd)
	if strings.TrimSpace(dir) != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return stdout.Bytes(), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, msg)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func (m *Manager) loadStore() error {
	if m.db == nil {
		return nil
	}
	rows, err := m.db.ListWorktreeLeases()
	if err != nil {
		return err
	}
	for _, r := range rows {
		var lease agentsvc.WorktreeLease
		if err := json.Unmarshal([]byte(r.DataJSON), &lease); err != nil {
			return fmt.Errorf("parse worktree lease %s: %w", r.ID, err)
		}
		if strings.TrimSpace(lease.ID) != "" {
			m.leases[lease.ID] = lease
		}
	}
	return nil
}

func (m *Manager) saveStoreLocked() error {
	if m.db == nil {
		return nil
	}
	leases := make([]agentsvc.WorktreeLease, 0, len(m.leases))
	for _, lease := range m.leases {
		leases = append(leases, lease)
	}
	sort.Slice(leases, func(i, j int) bool {
		if leases[i].CreatedAt != leases[j].CreatedAt {
			return leases[i].CreatedAt < leases[j].CreatedAt
		}
		return leases[i].ID < leases[j].ID
	})
	nowMs := m.nowFn().UnixMilli()
	rows := make([]kongdb.WorktreeLeaseRow, 0, len(leases))
	for _, lease := range leases {
		raw, err := json.Marshal(lease)
		if err != nil {
			return err
		}
		upd := lease.CreatedAt
		if upd <= 0 {
			upd = nowMs
		}
		rows = append(rows, kongdb.WorktreeLeaseRow{
			ID:          lease.ID,
			ProjectID:   lease.ProjectID,
			SessionID:   lease.SessionID,
			DataJSON:    string(raw),
			UpdatedAtMs: upd,
		})
	}
	return m.db.ReplaceWorktreeLeases(rows)
}

// resolveDefaultBaseRef mimics T3 Code's automatic default-branch selection:
// origin/HEAD -> main / origin/main -> master / origin/master -> HEAD.
func (m *Manager) resolveDefaultBaseRef(ctx context.Context, repoRoot string) string {
	if out, err := m.runCmd(ctx, repoRoot, "git", "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out)); ref != "" {
			return ref
		}
	}
	for _, candidate := range []string{"main", "origin/main", "master", "origin/master"} {
		if _, err := m.runCmd(ctx, repoRoot, "git", "rev-parse", "--verify", "--quiet", candidate+"^{commit}"); err == nil {
			return candidate
		}
	}
	return "HEAD"
}

// Acquire creates a new isolated git worktree, synchronizes parent-level relative ../<dir>
// go.mod replace symlinks, and records the lease atomically.
func (m *Manager) Acquire(ctx context.Context, opts agentsvc.WorktreeAcquireOptions) (agentsvc.WorktreeLease, error) {
	return m.AcquireWithProgress(ctx, opts, nil)
}

func (m *Manager) supportsWorktreeLockReason(ctx context.Context, repoRoot string) bool {
	m.lockSupportOnce.Do(func() {
		out, _ := m.runCmd(ctx, repoRoot, "git", "worktree", "add", "-h")
		m.supportsLock = strings.Contains(string(out), "--reason")
	})
	return m.supportsLock
}

// AcquireWithProgress creates an isolated git worktree with optional APFS CoW cache acceleration,
// checkout progress streaming, lock-reason ownership, submodule initialization, index refresh,
// and base-ref git config recording.
func (m *Manager) AcquireWithProgress(ctx context.Context, opts agentsvc.WorktreeAcquireOptions, progress *AcquireProgress) (agentsvc.WorktreeLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	projectID, err := validatePathSegment(opts.ProjectID, "project_id")
	if err != nil {
		return agentsvc.WorktreeLease{}, err
	}
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return agentsvc.WorktreeLease{}, fmt.Errorf("%w: project_root is required", ErrInvalidOption)
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return agentsvc.WorktreeLease{}, err
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}

	// Verify git repository and resolve base commit SHA.
	topOut, err := m.runCmd(ctx, absRoot, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return agentsvc.WorktreeLease{}, fmt.Errorf("resolve git repository root for %s: %w", absRoot, err)
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if repoRoot != "" {
		if resolved, rErr := filepath.EvalSymlinks(repoRoot); rErr == nil {
			repoRoot = resolved
		}
	} else {
		repoRoot = absRoot
	}

	resolvedSettings := agentsvc.ResolvedWorktreeSettings{
		FastCheckout:       m.checkoutCache != nil,
		WorktreeSubmodules: agentsvc.WorktreeSubmodulesRecursive,
	}
	if m.settings != nil {
		resolvedSettings = m.settings.ResolveForProject(projectID)
	}

	requestedBaseRef := strings.TrimSpace(opts.BaseRef)
	baseRef := requestedBaseRef
	if baseRef == "" {
		baseRef = m.resolveDefaultBaseRef(ctx, repoRoot)
	}
	resolvedRef := baseRef
	mergeBaseRef := ""
	if opts.StartFromOrigin {
		fetchRef := strings.TrimPrefix(baseRef, "origin/")
		fetchCtx, fetchCancel := context.WithTimeout(ctx, 15*time.Second)
		if fetchRef != "" && fetchRef != "HEAD" {
			_, _ = m.runCmd(fetchCtx, repoRoot, "git", "fetch", "--no-tags", "--prune", "origin", fetchRef)
			if _, err := m.runCmd(ctx, repoRoot, "git", "rev-parse", "--verify", "origin/"+fetchRef+"^{commit}"); err == nil {
				resolvedRef = "origin/" + fetchRef
				mergeBaseRef = "refs/remotes/origin/" + fetchRef
			}
		} else {
			_, _ = m.runCmd(fetchCtx, repoRoot, "git", "fetch", "--no-tags", "--prune", "origin")
		}
		fetchCancel()
	}
	shaOut, err := m.runCmd(ctx, repoRoot, "git", "rev-parse", "--verify", resolvedRef+"^{commit}")
	if err != nil && resolvedRef != baseRef {
		resolvedRef = baseRef
		mergeBaseRef = ""
		shaOut, err = m.runCmd(ctx, repoRoot, "git", "rev-parse", "--verify", baseRef+"^{commit}")
	}
	if err != nil && baseRef != "HEAD" {
		resolvedRef = "HEAD"
		mergeBaseRef = ""
		shaOut, err = m.runCmd(ctx, repoRoot, "git", "rev-parse", "--verify", "HEAD^{commit}")
	}
	if err != nil {
		return agentsvc.WorktreeLease{}, fmt.Errorf("resolve base ref %q: %w", baseRef, err)
	}
	baseRef = resolvedRef
	baseSHA := strings.TrimSpace(string(shaOut))

	leaseID := generateLeaseID(opts.MemberName)
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "kong/wt/" + leaseID
	}

	var projectDir, leasePath string
	if explicitPath := strings.TrimSpace(opts.Path); explicitPath != "" {
		absExplicit, aErr := filepath.Abs(explicitPath)
		if aErr != nil {
			return agentsvc.WorktreeLease{}, aErr
		}
		leasePath = filepath.Clean(absExplicit)
		projectDir = filepath.Dir(leasePath)
	} else if opts.UseBranchHashPath || strings.TrimSpace(opts.WorktreesDirectory) != "" {
		dirSetting := strings.TrimSpace(opts.WorktreesDirectory)
		if dirSetting == "" && m.settings != nil {
			dirSetting = m.settings.Get().WorktreesDirectory
		}
		home, _ := os.UserHomeDir()
		parentRoot, ok := ResolveWorktreesDirectory(dirSetting, m.rootDir, home)
		if !ok {
			return agentsvc.WorktreeLease{}, fmt.Errorf("%w: worktrees directory %q must be an absolute non-root path", ErrInvalidOption, dirSetting)
		}
		gitCommonDir := filepath.Join(repoRoot, ".git")
		if commonOut, cErr := m.runCmd(ctx, repoRoot, "git", "rev-parse", "--path-format=absolute", "--git-common-dir"); cErr == nil {
			if trimmed := strings.TrimSpace(string(commonOut)); trimmed != "" {
				gitCommonDir = trimmed
			}
		}
		allocated, aErr := AllocateWorktreePath(parentRoot, repoRoot, gitCommonDir, branch)
		if aErr != nil {
			return agentsvc.WorktreeLease{}, aErr
		}
		leasePath = allocated
		projectDir = filepath.Dir(leasePath)
	} else {
		projectDir = filepath.Join(m.rootDir, projectID)
		leasePath = filepath.Join(projectDir, leaseID)
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return agentsvc.WorktreeLease{}, err
	}

	// Create branch if missing so both CoW cache and stock checkout share one uniform flow.
	createdNewBranch := false
	if _, branchCheckErr := m.runCmd(ctx, repoRoot, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch); branchCheckErr != nil {
		if _, err := m.runCmd(ctx, repoRoot, "git", "branch", "--", branch, baseSHA); err != nil {
			return agentsvc.WorktreeLease{}, fmt.Errorf("git branch %s %s: %w", branch, baseSHA, err)
		}
		createdNewBranch = true
	}

	lockReason := ""
	if createdNewBranch && m.supportsWorktreeLockReason(ctx, repoRoot) {
		lockReason = "kong-create-" + randomCacheHex(8)
	}
	claimed := false
	cleanupOnFailure := func() {
		if lockReason != "" {
			_, _ = m.runCmd(context.Background(), repoRoot, "git", "worktree", "unlock", "--", leasePath)
		}
		_ = RemoveLinkedWorktree(context.Background(), repoRoot, leasePath, true, m.runCmd)
		_ = os.RemoveAll(leasePath)
		if createdNewBranch && !claimed {
			_, _ = m.runCmd(context.Background(), repoRoot, "git", "branch", "-D", "--", branch)
		}
	}

	useFastCache := m.checkoutCache != nil && resolvedSettings.FastCheckout
	cacheGen := int64(0)
	if useFastCache {
		cacheGen = m.checkoutCache.CurrentGeneration()
	}

	materialized := false
	if useFastCache {
		cloned, cacheErr := m.checkoutCache.Create(ctx, CheckoutCacheCreateInput{
			RepoDir:         repoRoot,
			WorktreePath:    leasePath,
			RefName:         branch,
			CheckoutWorkers: "0",
			LockReason:      lockReason,
		})
		if cacheErr != nil {
			cleanupOnFailure()
			return agentsvc.WorktreeLease{}, cacheErr
		}
		materialized = cloned
	}

	if !materialized {
		addArgs := []string{"-c", "checkout.workers=0", "worktree", "add"}
		if lockReason != "" {
			addArgs = append(addArgs, "--lock", "--reason", lockReason)
		}
		addArgs = append(addArgs, "--", leasePath, branch)
		if err := m.runWorktreeAddWithProgress(ctx, repoRoot, addArgs, progress); err != nil {
			cleanupOnFailure()
			return agentsvc.WorktreeLease{}, fmt.Errorf("git worktree add %s (%s): %w", leasePath, branch, err)
		}
	}

	// Unlock after creation completes (even if later non-fatal steps run).
	if lockReason != "" {
		_, _ = m.runCmd(context.Background(), repoRoot, "git", "worktree", "unlock", "--", leasePath)
	}
	if useFastCache {
		m.checkoutCache.ScheduleBuild(leasePath, cacheGen)
	}
	if progress != nil && progress.OnWorktreeClaimed != nil {
		progress.OnWorktreeClaimed(leasePath)
	}
	claimed = true

	// Initialize submodules when HEAD:.gitmodules exists and settings allow it.
	m.initWorktreeSubmodules(ctx, leasePath, resolvedSettings.WorktreeSubmodules, progress)

	// Refresh index synchronously before returning so later commands don't race index.lock.
	_, _ = m.runCmd(ctx, leasePath, "git", "update-index", "-q", "--refresh")

	// Ensure parent-level symlinks for relative `../<dir>` go.mod replace targets.
	if err := EnsureGoModRelativeSymlinks(repoRoot, projectDir); err != nil {
		_ = RemoveLinkedWorktree(context.Background(), repoRoot, leasePath, true, m.runCmd)
		_ = os.RemoveAll(leasePath)
		return agentsvc.WorktreeLease{}, fmt.Errorf("sync go.mod relative symlinks: %w", err)
	}

	// Record base branch config for diff/PR defaults.
	if createdNewBranch {
		baseName := strings.TrimPrefix(baseRef, "origin/")
		baseName = strings.TrimPrefix(baseName, "refs/heads/")
		if baseName != "" && baseName != "HEAD" {
			_, _ = m.runCmd(ctx, repoRoot, "git", "config", fmt.Sprintf("branch.%s.kong-base", branch), baseName)
		}
		if mergeBaseRef != "" {
			_, _ = m.runCmd(ctx, repoRoot, "git", "config", fmt.Sprintf("branch.%s.kong-merge-base-ref", branch), mergeBaseRef)
		}
	}

	lease := agentsvc.WorktreeLease{
		ID:          leaseID,
		ProjectID:   projectID,
		ProjectRoot: repoRoot,
		SessionID:   strings.TrimSpace(opts.SessionID),
		MemberName:  strings.TrimSpace(opts.MemberName),
		Origin:      strings.TrimSpace(opts.Origin),
		Path:        leasePath,
		Branch:      branch,
		BaseRef:     baseRef,
		BaseSHA:     baseSHA,
		CreatedAt:   m.nowFn().UnixMilli(),
	}

	m.mu.Lock()
	m.leases[lease.ID] = lease
	delete(m.cache, projectID)
	saveErr := m.saveStoreLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return agentsvc.WorktreeLease{}, saveErr
	}
	return lease, nil
}

func (m *Manager) runWorktreeAddWithProgress(ctx context.Context, repoRoot string, args []string, progress *AcquireProgress) error {
	if progress == nil || progress.OnCheckoutPercent == nil {
		_, err := m.runCmd(ctx, repoRoot, "git", args...)
		return err
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	hideCmdWindow(cmd)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GIT_PROGRESS_DELAY=0", "LANGUAGE=C")
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_, runErr := m.runCmd(ctx, repoRoot, "git", args...)
		return runErr
	}
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	if err := cmd.Start(); err != nil {
		return err
	}
	var stderrTail strings.Builder
	scanProgressStream(stderrPipe, func(line string) {
		if stderrTail.Len() < 4096 {
			stderrTail.WriteString(line)
			stderrTail.WriteByte('\n')
		}
		if pct, ok := parseGitCheckoutPercent(line); ok {
			progress.OnCheckoutPercent(pct)
		}
	})
	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderrTail.String())
		if msg == "" {
			msg = strings.TrimSpace(stdoutBuf.String())
		}
		if msg != "" {
			return fmt.Errorf("%w (%s)", err, msg)
		}
		return err
	}
	return nil
}

func parseGitCheckoutPercent(line string) (int, bool) {
	if !strings.Contains(line, "Updating files") && !strings.Contains(line, "Filtering content") {
		return 0, false
	}
	m := gitCheckoutProgressRe.FindStringSubmatch(line)
	if len(m) != 2 {
		return 0, false
	}
	pct, err := strconv.Atoi(m[1])
	if err != nil || pct < 0 || pct > 100 {
		return 0, false
	}
	return pct, true
}

func scanProgressStream(r io.Reader, onLine func(string)) {
	reader := bufio.NewReader(r)
	var cur strings.Builder
	for {
		b, err := reader.ReadByte()
		if err != nil {
			if cur.Len() > 0 {
				onLine(cur.String())
			}
			return
		}
		if b == '\r' || b == '\n' {
			if cur.Len() > 0 {
				onLine(cur.String())
				cur.Reset()
			}
			continue
		}
		if cur.Len() < 512 {
			cur.WriteByte(b)
		}
	}
}

func (m *Manager) initWorktreeSubmodules(ctx context.Context, worktreePath, mode string, progress *AcquireProgress) {
	if _, err := m.runCmd(ctx, worktreePath, "git", "cat-file", "-e", "HEAD:.gitmodules"); err != nil {
		if progress != nil && progress.OnSubmodulesSkipped != nil {
			progress.OnSubmodulesSkipped("none")
		}
		return
	}
	mode = agentsvc.NormalizeWorktreeSubmodules(mode)
	if mode == agentsvc.WorktreeSubmodulesNone {
		if progress != nil && progress.OnSubmodulesSkipped != nil {
			progress.OnSubmodulesSkipped("disabled in settings")
		}
		return
	}
	if progress != nil && progress.OnSubmodulesStarted != nil {
		progress.OnSubmodulesStarted()
	}

	_, _ = m.runCmd(ctx, worktreePath, "git", "submodule", "init")
	updateArgs := []string{"submodule", "update", "--init"}
	if mode == agentsvc.WorktreeSubmodulesRecursive {
		updateArgs = append(updateArgs, "--recursive")
	}
	if progress != nil && progress.OnSubmoduleLine != nil {
		updateArgs = append(updateArgs, "--progress")
	}

	if err := m.runSubmoduleUpdate(ctx, worktreePath, updateArgs, progress); err != nil {
		// Best-effort partial-clone recovery: check out any submodules whose .git already cloned.
		m.checkoutClonedSubmodules(ctx, worktreePath, mode)
		if progress != nil && progress.OnSubmodulesFinished != nil {
			progress.OnSubmodulesFinished(false, err.Error())
		}
		return
	}
	if progress != nil && progress.OnSubmodulesFinished != nil {
		progress.OnSubmodulesFinished(true, "")
	}
}

func (m *Manager) runSubmoduleUpdate(ctx context.Context, worktreePath string, args []string, progress *AcquireProgress) error {
	if progress == nil || progress.OnSubmoduleLine == nil {
		_, err := m.runCmd(ctx, worktreePath, "git", args...)
		return err
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	hideCmdWindow(cmd)
	cmd.Dir = worktreePath
	cmd.Env = append(os.Environ(), "LANGUAGE=C")
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_, runErr := m.runCmd(ctx, worktreePath, "git", args...)
		return runErr
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var lastLine string
	scanProgressStream(stderrPipe, func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lastLine = trimmed
			progress.OnSubmoduleLine(trimmed)
		}
	})
	if err := cmd.Wait(); err != nil {
		if lastLine != "" {
			return fmt.Errorf("%w (%s)", err, lastLine)
		}
		return err
	}
	return nil
}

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
	if mode == agentsvc.WorktreeSubmodulesRecursive {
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
			if !force {
				return fmt.Errorf("git worktree remove %s: %w", lease.Path, err)
			}
			_ = os.RemoveAll(lease.Path)
			_, _ = m.runCmd(ctx, lease.ProjectRoot, "git", "worktree", "prune")
		}
	} else if lease.ProjectRoot != "" {
		_, _ = m.runCmd(ctx, lease.ProjectRoot, "git", "worktree", "prune")
	}

	m.mu.Lock()
	delete(m.leases, leaseID)
	delete(m.cache, lease.ProjectID)
	saveErr := m.saveStoreLocked()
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
	var candidates []candidate

	// 1. Tracked leases not in activeLeaseIDs.
	// NEVER reclaim user session worktrees (Origin == "session") or Creation Mode worktrees during startup orphan sweep;
	// user worktrees are governed exclusively by explicit deletion or WorktreeCleanupService rules.
	m.mu.RLock()
	for id, lease := range m.leases {
		if activeLeaseIDs[id] || lease.Origin == agentsvc.WorktreeOriginSession || lease.Origin == agentsvc.WorktreeOriginCreation {
			seen[canonicalPath(lease.Path)] = true
			continue
		}
		seen[canonicalPath(lease.Path)] = true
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
			delete(m.leases, c.leaseID)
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
