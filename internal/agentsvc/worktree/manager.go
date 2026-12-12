//go:build !ios && !android

// Package worktree manages isolated Git worktrees across interactive sessions and schedulers.
// Active spec: docs/specs/worktrees.md
package worktree

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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
func (m *Manager) WorktreeSettingsSnapshot() agentproto.WorktreeSettings {
	if m.settings == nil {
		return agentproto.DefaultWorktreeSettings()
	}
	return m.settings.Get()
}

// UpdateWorktreeSettingsSnapshot replaces and persists host-wide WorktreeSettings.
func (m *Manager) UpdateWorktreeSettingsSnapshot(next agentproto.WorktreeSettings) (agentproto.WorktreeSettings, error) {
	if m.settings == nil {
		return next, errors.New("settings store unavailable")
	}
	return m.settings.Update(func(cur *agentproto.WorktreeSettings) {
		*cur = next
	})
}

// ResolveWorktreeSettingsForProject resolves effective flat settings for projectID.
func (m *Manager) ResolveWorktreeSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings {
	if m.settings == nil {
		def := agentproto.DefaultWorktreeSettings()
		return agentproto.ResolvedWorktreeSettings{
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

type worktreeBaseResolution struct {
	repoRoot     string
	baseRef      string
	baseSHA      string
	mergeBaseRef string
	settings     agentproto.ResolvedWorktreeSettings
}

type worktreeMaterializeArgs struct {
	repoRoot         string
	leasePath        string
	branch           string
	createdNewBranch bool
	fastCheckout     bool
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
	base, err := m.resolveAcquireBase(ctx, projectID, opts)
	if err != nil {
		return agentsvc.WorktreeLease{}, err
	}

	leaseID := generateLeaseID(opts.MemberName)
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "kong/wt/" + leaseID
	}

	projectDir, leasePath, err := m.allocateAcquireWorktreePaths(ctx, projectID, base.repoRoot, leaseID, branch, opts)
	if err != nil {
		return agentsvc.WorktreeLease{}, err
	}

	// Create branch if missing so both CoW cache and stock checkout share one uniform flow.
	createdNewBranch := false
	if _, branchCheckErr := m.runCmd(ctx, base.repoRoot, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch); branchCheckErr != nil {
		if _, err := m.runCmd(ctx, base.repoRoot, "git", "branch", "--", branch, base.baseSHA); err != nil {
			return agentsvc.WorktreeLease{}, fmt.Errorf("git branch %s %s: %w", branch, base.baseSHA, err)
		}
		createdNewBranch = true
	}

	if err := m.materializeAcquireWorktree(ctx, worktreeMaterializeArgs{
		repoRoot:         base.repoRoot,
		leasePath:        leasePath,
		branch:           branch,
		createdNewBranch: createdNewBranch,
		fastCheckout:     base.settings.FastCheckout,
	}, progress); err != nil {
		return agentsvc.WorktreeLease{}, err
	}

	// Initialize submodules when HEAD:.gitmodules exists and settings allow it.
	m.initWorktreeSubmodules(ctx, leasePath, base.settings.WorktreeSubmodules, progress)

	// Refresh index synchronously before returning so later commands don't race index.lock.
	_, _ = m.runCmd(ctx, leasePath, "git", "update-index", "-q", "--refresh")

	// Ensure parent-level symlinks for relative `../<dir>` go.mod replace targets.
	if err := EnsureGoModRelativeSymlinks(base.repoRoot, projectDir); err != nil {
		_ = RemoveLinkedWorktree(context.Background(), base.repoRoot, leasePath, true, m.runCmd)
		_ = os.RemoveAll(leasePath)
		return agentsvc.WorktreeLease{}, fmt.Errorf("sync go.mod relative symlinks: %w", err)
	}

	// Record base branch config for diff/PR defaults.
	if createdNewBranch {
		baseName := strings.TrimPrefix(base.baseRef, "origin/")
		baseName = strings.TrimPrefix(baseName, "refs/heads/")
		if baseName != "" && baseName != "HEAD" {
			_, _ = m.runCmd(ctx, base.repoRoot, "git", "config", fmt.Sprintf("branch.%s.kong-base", branch), baseName)
		}
		if base.mergeBaseRef != "" {
			_, _ = m.runCmd(ctx, base.repoRoot, "git", "config", fmt.Sprintf("branch.%s.kong-merge-base-ref", branch), base.mergeBaseRef)
		}
	}

	lease := agentsvc.WorktreeLease{
		ID:          leaseID,
		ProjectID:   projectID,
		ProjectRoot: base.repoRoot,
		SessionID:   strings.TrimSpace(opts.SessionID),
		MemberName:  strings.TrimSpace(opts.MemberName),
		Origin:      strings.TrimSpace(opts.Origin),
		Path:        leasePath,
		Branch:      branch,
		BaseRef:     base.baseRef,
		BaseSHA:     base.baseSHA,
		CreatedAt:   m.nowFn().UnixMilli(),
	}

	m.mu.Lock()
	m.leases[lease.ID] = lease
	delete(m.cache, projectID)
	saveErr := m.saveStoreLocked()
	if saveErr != nil {
		// The lease was never persisted, so do not report it as active or leave
		// its freshly created worktree behind.
		delete(m.leases, lease.ID)
		delete(m.cache, projectID)
	}
	m.mu.Unlock()
	if saveErr != nil {
		_ = RemoveLinkedWorktree(context.Background(), base.repoRoot, leasePath, true, m.runCmd)
		_ = os.RemoveAll(leasePath)
		return agentsvc.WorktreeLease{}, saveErr
	}
	return lease, nil
}

func (m *Manager) resolveAcquireBase(ctx context.Context, projectID string, opts agentsvc.WorktreeAcquireOptions) (worktreeBaseResolution, error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return worktreeBaseResolution{}, fmt.Errorf("%w: project_root is required", ErrInvalidOption)
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return worktreeBaseResolution{}, err
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}

	// Verify git repository and resolve base commit SHA.
	topOut, err := m.runCmd(ctx, absRoot, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return worktreeBaseResolution{}, fmt.Errorf("resolve git repository root for %s: %w", absRoot, err)
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if repoRoot != "" {
		if resolved, rErr := filepath.EvalSymlinks(repoRoot); rErr == nil {
			repoRoot = resolved
		}
	} else {
		repoRoot = absRoot
	}

	resolvedSettings := agentproto.ResolvedWorktreeSettings{
		FastCheckout:       m.checkoutCache != nil,
		WorktreeSubmodules: agentproto.WorktreeSubmodulesRecursive,
	}
	if m.settings != nil {
		resolvedSettings = m.settings.ResolveForProject(projectID)
	}

	baseRef := strings.TrimSpace(opts.BaseRef)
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
		return worktreeBaseResolution{}, fmt.Errorf("resolve base ref %q: %w", baseRef, err)
	}
	return worktreeBaseResolution{
		repoRoot:     repoRoot,
		baseRef:      resolvedRef,
		baseSHA:      strings.TrimSpace(string(shaOut)),
		mergeBaseRef: mergeBaseRef,
		settings:     resolvedSettings,
	}, nil
}

func (m *Manager) allocateAcquireWorktreePaths(ctx context.Context, projectID, repoRoot, leaseID, branch string, opts agentsvc.WorktreeAcquireOptions) (projectDir, leasePath string, err error) {
	if explicitPath := strings.TrimSpace(opts.Path); explicitPath != "" {
		absExplicit, aErr := filepath.Abs(explicitPath)
		if aErr != nil {
			return "", "", aErr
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
			return "", "", fmt.Errorf("%w: worktrees directory %q must be an absolute non-root path", ErrInvalidOption, dirSetting)
		}
		gitCommonDir := filepath.Join(repoRoot, ".git")
		if commonOut, cErr := m.runCmd(ctx, repoRoot, "git", "rev-parse", "--path-format=absolute", "--git-common-dir"); cErr == nil {
			if trimmed := strings.TrimSpace(string(commonOut)); trimmed != "" {
				gitCommonDir = trimmed
			}
		}
		allocated, aErr := AllocateWorktreePath(parentRoot, repoRoot, gitCommonDir, branch)
		if aErr != nil {
			return "", "", aErr
		}
		leasePath = allocated
		projectDir = filepath.Dir(leasePath)
	} else {
		projectDir = filepath.Join(m.rootDir, projectID)
		leasePath = filepath.Join(projectDir, leaseID)
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return "", "", err
	}
	return projectDir, leasePath, nil
}

func (m *Manager) materializeAcquireWorktree(ctx context.Context, in worktreeMaterializeArgs, progress *AcquireProgress) error {
	lockReason := ""
	if in.createdNewBranch && m.supportsWorktreeLockReason(ctx, in.repoRoot) {
		lockReason = "kong-create-" + randomCacheHex(8)
	}
	cleanupOnFailure := func() {
		if lockReason != "" {
			_, _ = m.runCmd(context.Background(), in.repoRoot, "git", "worktree", "unlock", "--", in.leasePath)
		}
		_ = RemoveLinkedWorktree(context.Background(), in.repoRoot, in.leasePath, true, m.runCmd)
		_ = os.RemoveAll(in.leasePath)
		if in.createdNewBranch {
			_, _ = m.runCmd(context.Background(), in.repoRoot, "git", "branch", "-D", "--", in.branch)
		}
	}

	useFastCache := m.checkoutCache != nil && in.fastCheckout
	cacheGen := int64(0)
	if useFastCache {
		cacheGen = m.checkoutCache.CurrentGeneration()
	}

	materialized := false
	if useFastCache {
		cloned, cacheErr := m.checkoutCache.Create(ctx, CheckoutCacheCreateInput{
			RepoDir:         in.repoRoot,
			WorktreePath:    in.leasePath,
			RefName:         in.branch,
			CheckoutWorkers: "0",
			LockReason:      lockReason,
		})
		if cacheErr != nil {
			cleanupOnFailure()
			return cacheErr
		}
		materialized = cloned
	}

	if !materialized {
		addArgs := []string{"-c", "checkout.workers=0", "worktree", "add"}
		if lockReason != "" {
			addArgs = append(addArgs, "--lock", "--reason", lockReason)
		}
		addArgs = append(addArgs, "--", in.leasePath, in.branch)
		if err := m.runWorktreeAddWithProgress(ctx, in.repoRoot, addArgs, progress); err != nil {
			cleanupOnFailure()
			return fmt.Errorf("git worktree add %s (%s): %w", in.leasePath, in.branch, err)
		}
	}

	// Unlock after creation completes (even if later non-fatal steps run).
	if lockReason != "" {
		_, _ = m.runCmd(context.Background(), in.repoRoot, "git", "worktree", "unlock", "--", in.leasePath)
	}
	if useFastCache {
		m.checkoutCache.ScheduleBuild(in.leasePath, cacheGen)
	}
	if progress != nil && progress.OnWorktreeClaimed != nil {
		progress.OnWorktreeClaimed(in.leasePath)
	}
	return nil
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
	mode = agentproto.NormalizeWorktreeSubmodules(mode)
	if mode == agentproto.WorktreeSubmodulesNone {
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
	if mode == agentproto.WorktreeSubmodulesRecursive {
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
