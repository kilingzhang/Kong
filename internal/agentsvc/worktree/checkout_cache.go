//go:build !ios && !android

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cacheKeepPerRepo           = 3
	cacheRebuildAfterFiles     = 500
	cacheUnusedRepoTTL         = 30 * 24 * time.Hour
	cacheAbandonedStagingTTL   = 24 * time.Hour
	cacheAbandonedTrashTTL     = 10 * time.Minute
	cacheMinGitMajor           = 2
	cacheMinGitMinor           = 42
	cacheNullOID               = "0000000000000000000000000000000000000000"
	cacheCheckoutConfigPattern = `^(core\.(autocrlf|eol|symlinks|safecrlf|checkroundtripencoding|precomposeunicode|ignorecase|filemode|attributesfile|sparsecheckout)|filter\.|lfs\.|extensions\.)`
)

var (
	cacheTreeIDRe    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	cacheEntryNameRe = regexp.MustCompile(`^([0-9a-f]{40})-([0-9a-f]{16})$`)
	cacheGitVerRe    = regexp.MustCompile(`git version (\d+)\.(\d+)`)
	cacheGitFalse    = map[string]bool{"false": true, "no": true, "off": true, "0": true}
	cacheIndexConfig = []string{
		"-c", "index.version=2",
		"-c", "index.skipHash=false",
		"-c", "core.splitIndex=false",
		"-c", "core.untrackedCache=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.sparseCheckout=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "checkout.workers=0",
	}
)

// CheckoutCacheCreateInput configures attempting to materialize a worktree via the CoW cache.
type CheckoutCacheCreateInput struct {
	RepoDir         string
	WorktreePath    string
	RefName         string
	CheckoutWorkers string
	LockReason      string
}

type cacheEntry struct {
	directory   string
	tree        string
	fingerprint string
	mtime       time.Time
}

type cacheRepoDescription struct {
	commonDir string
	commit    string
	tree      string
	indexHook string
	bucket    string
}

type cacheTreeChanges struct {
	count      int
	attributes bool
	added      []string
	deleted    []string
	written    []string
}

// CheckoutCache accelerates worktree creation on macOS APFS by cloning a private,
// integrity-checked checkout and rewriting its Git index stat data.
type CheckoutCache struct {
	cacheDir string
	runCmd   CommandRunner

	generation atomic.Int64

	gitCheckOnce sync.Once
	gitOK        bool

	sysAttrOnce  sync.Once
	sysAttrPaths []string

	buildMu      sync.Mutex
	pendingBuild map[string]bool
	buildSem     chan struct{}
}

// NewCheckoutCache returns a CheckoutCache on platforms that support CoW cloning (darwin),
// or nil otherwise.
func NewCheckoutCache(cacheDir string, runCmd CommandRunner) *CheckoutCache {
	if !platformSupportsClone() || strings.TrimSpace(cacheDir) == "" {
		return nil
	}
	if runCmd == nil {
		runCmd = defaultRunCommand
	}
	return &CheckoutCache{
		cacheDir:     filepath.Clean(cacheDir),
		runCmd:       runCmd,
		pendingBuild: make(map[string]bool),
		buildSem:     make(chan struct{}, 1),
	}
}

// CurrentGeneration returns the cache generation counter (incremented by Clear).
func (c *CheckoutCache) CurrentGeneration() int64 {
	if c == nil {
		return 0
	}
	return c.generation.Load()
}

// Clear bumps generation so in-flight builds do not publish, and purges the cache directory.
func (c *CheckoutCache) Clear() error {
	if c == nil {
		return nil
	}
	c.generation.Add(1)
	if _, err := os.Stat(c.cacheDir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	entries, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		c.discardPath(filepath.Join(c.cacheDir, entry.Name()))
	}
	return nil
}

// ScheduleBuild queues a best-effort background cache build for worktreePath if one is not
// already pending for that repository.
func (c *CheckoutCache) ScheduleBuild(worktreePath string, generationAtStart int64) {
	if c == nil || !c.gitSupported() {
		return
	}
	key := canonicalPath(worktreePath)
	c.buildMu.Lock()
	if c.pendingBuild[key] {
		c.buildMu.Unlock()
		return
	}
	c.pendingBuild[key] = true
	c.buildMu.Unlock()

	go func() {
		defer func() {
			c.buildMu.Lock()
			delete(c.pendingBuild, key)
			c.buildMu.Unlock()
		}()
		c.buildSem <- struct{}{}
		defer func() { <-c.buildSem }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = c.BuildNow(ctx, worktreePath, generationAtStart)
	}()
}

// Create attempts to create the worktree at input.WorktreePath from a compatible cached checkout.
// Returns (true, nil) when materialized from cache, (false, nil) to fall back to stock `git worktree add`,
// or (false, err) only when post-checkout hook execution fails.
func (c *CheckoutCache) Create(ctx context.Context, input CheckoutCacheCreateInput) (bool, error) {
	if c == nil || !c.gitSupported() {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	worktreePath := input.WorktreePath
	if !filepath.IsAbs(worktreePath) {
		worktreePath = filepath.Join(input.RepoDir, worktreePath)
	}
	worktreePath = filepath.Clean(worktreePath)

	requested := c.describe(ctx, input.RepoDir, input.RefName)
	if requested == nil {
		return false, nil
	}
	entries := c.listEntries(requested.bucket)
	if len(entries) == 0 {
		return false, nil
	}
	parent := filepath.Dir(worktreePath)
	_ = os.MkdirAll(parent, 0o755)
	if !sameDevice(requested.bucket, parent) {
		return false, nil
	}

	regArgs := []string{"worktree", "add", "--no-checkout"}
	if input.LockReason != "" {
		regArgs = append(regArgs, "--lock", "--reason", input.LockReason)
	}
	regArgs = append(regArgs, "--", worktreePath, input.RefName)
	if _, err := c.runCmd(ctx, input.RepoDir, "git", regArgs...); err != nil {
		return false, nil
	}

	rollback := func() {
		if input.LockReason != "" {
			_, _ = c.runCmd(context.Background(), input.RepoDir, "git", "worktree", "unlock", "--", worktreePath)
		}
		_, _ = c.runCmd(context.Background(), input.RepoDir, "git", "worktree", "remove", "--force", "--", worktreePath)
		_ = os.RemoveAll(worktreePath)
	}

	target := c.populateFromCache(ctx, worktreePath, requested.bucket, entries, input.CheckoutWorkers)
	if target == nil {
		rollback()
		return false, nil
	}

	// Run post-checkout hook that `git worktree add --no-checkout` skipped.
	if err := c.runPostCheckoutHook(ctx, worktreePath, target.commit); err != nil {
		return false, err
	}
	return true, nil
}

func (c *CheckoutCache) populateFromCache(ctx context.Context, worktreePath, bucket string, entries []cacheEntry, checkoutWorkers string) *cacheRepoDescription {
	target := c.describe(ctx, worktreePath, "HEAD")
	if target == nil {
		return nil
	}
	if _, err := os.Stat(target.indexHook); err == nil {
		return nil
	}
	fp := c.fingerprint(ctx, worktreePath, target.commonDir)
	if fp == "" {
		return nil
	}
	var compatible []cacheEntry
	for _, entry := range entries {
		if entry.fingerprint == fp {
			compatible = append(compatible, entry)
		}
	}
	if len(compatible) == 0 {
		return nil
	}

	var base *cacheEntry
	var changes *cacheTreeChanges
	for i := range compatible {
		if compatible[i].tree == target.tree {
			base = &compatible[i]
			break
		}
	}
	if base == nil {
		for i := range compatible {
			ch := c.changedPaths(ctx, worktreePath, compatible[i].tree, target.tree)
			if ch != nil && !ch.attributes {
				base = &compatible[i]
				changes = ch
				break
			}
		}
	}
	if base == nil {
		return nil
	}

	if !c.directoriesUnchanged(*base) {
		c.discardPath(base.directory)
		return nil
	}
	touchPath(base.directory)
	touchPath(bucket)

	filesDir := filepath.Join(base.directory, "files")
	dirEntries, err := os.ReadDir(filesDir)
	if err != nil {
		return nil
	}
	for _, item := range dirEntries {
		if err := cloneFileOrDir(filepath.Join(filesDir, item.Name()), filepath.Join(worktreePath, item.Name())); err != nil {
			return nil
		}
	}
	// Re-check after cloning to catch concurrent tampering during clone.
	if !c.directoriesUnchanged(*base) {
		c.discardPath(base.directory)
		return nil
	}
	if _, err := os.Stat(target.indexHook); err == nil {
		return nil
	}

	gitDir, err := gitDirOfWorktree(worktreePath)
	if err != nil {
		return nil
	}
	recorded := c.restateIndexFile(filepath.Join(base.directory, "index"), filepath.Join(gitDir, "index"), worktreePath, true)
	if recorded == nil {
		c.discardPath(base.directory)
		return nil
	}
	if base.tree == target.tree || changes == nil {
		return target
	}

	// Guard against case-insensitive collisions on added files/folders.
	deleted := make(map[string]bool, len(changes.deleted))
	for _, f := range changes.deleted {
		deleted[f] = true
	}
	var kept []string
	names := make(map[string]bool, len(recorded.paths))
	keptFolders := make(map[string]bool)
	for i, p := range recorded.paths {
		if deleted[p] {
			continue
		}
		kept = append(kept, p)
		names[foldCase(p)] = true
		if recorded.stats[i] != nil && recorded.stats[i].Kind == IndexKindDirectory {
			keptFolders[p] = true
		}
	}
	for dir := range parentDirectories(kept) {
		keptFolders[dir] = true
	}
	spellings := make(map[string]string, len(keptFolders))
	for dir := range keptFolders {
		spellings[foldCase(dir)] = dir
	}
	for _, added := range changes.added {
		folded := foldCase(added)
		if names[folded] {
			return nil
		}
		names[folded] = true
		for dir := range parentDirectories([]string{added}) {
			fDir := foldCase(dir)
			if existing, ok := spellings[fDir]; ok && existing != dir {
				return nil
			}
			spellings[fDir] = dir
		}
	}

	if c.writesWithFilter(ctx, worktreePath, changes.written) {
		return nil
	}
	if checkoutWorkers == "" {
		checkoutWorkers = "0"
	}
	if _, err := c.runCmd(ctx, worktreePath, "git",
		"-c", "checkout.workers="+checkoutWorkers,
		"-c", "core.hooksPath=/dev/null",
		"read-tree", "-m", "-u", base.tree, target.tree,
	); err != nil {
		return nil
	}
	if _, err := os.Stat(target.indexHook); err == nil {
		return nil
	}
	return target
}

// BuildNow builds and publishes a cache entry for the tree checked out in worktreePath
// unless a close-enough cache entry already exists or generation changed.
func (c *CheckoutCache) BuildNow(ctx context.Context, worktreePath string, generationAtStart int64) error {
	if c == nil || !c.gitSupported() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	target := c.describe(ctx, worktreePath, "HEAD")
	if target == nil {
		return nil
	}
	fp := c.fingerprint(ctx, worktreePath, target.commonDir)
	if fp == "" {
		return nil
	}
	if err := os.MkdirAll(target.bucket, 0o755); err != nil {
		return err
	}
	entries := c.listEntries(target.bucket)
	var compatible []cacheEntry
	for _, e := range entries {
		if e.fingerprint == fp {
			compatible = append(compatible, e)
		}
	}
	for _, e := range compatible {
		if e.tree == target.tree {
			return nil
		}
	}
	var base *cacheEntry
	for i := range compatible {
		ch := c.changedPaths(ctx, worktreePath, compatible[i].tree, target.tree)
		if ch == nil || ch.attributes {
			continue
		}
		if ch.count < cacheRebuildAfterFiles {
			return nil
		}
		if base == nil {
			base = &compatible[i]
		}
	}
	if c.usesFilter(ctx, worktreePath, target.bucket, target.tree) {
		return nil
	}

	// Clean abandoned staging / trash leftovers.
	if bucketEntries, err := os.ReadDir(target.bucket); err == nil {
		for _, item := range bucketEntries {
			if !cacheEntryNameRe.MatchString(item.Name()) {
				ttl := cacheAbandonedStagingTTL
				if strings.Contains(item.Name(), ".trash-") {
					ttl = cacheAbandonedTrashTTL
				}
				removeIfAbandoned(filepath.Join(target.bucket, item.Name()), ttl)
			}
		}
	}

	staging := filepath.Join(target.bucket, ".staging-"+randomCacheHex(8))
	stagingFiles := filepath.Join(staging, "files")
	stagingIndex := filepath.Join(staging, "index")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			c.discardPath(staging)
		}
	}()

	runBuildGit := func(args ...string) error {
		fullArgs := append(append([]string{}, cacheIndexConfig...), "--work-tree="+stagingFiles)
		fullArgs = append(fullArgs, args...)
		_, err := runGitWithEnv(ctx, worktreePath, map[string]string{"GIT_INDEX_FILE": stagingIndex}, nil, fullArgs...)
		return err
	}

	built := false
	if base != nil && c.directoriesUnchanged(*base) {
		if err := cloneFileOrDir(filepath.Join(base.directory, "files"), stagingFiles); err == nil && c.directoriesUnchanged(*base) {
			if c.restateIndexFile(filepath.Join(base.directory, "index"), stagingIndex, stagingFiles, true) != nil {
				if err := runBuildGit("read-tree", "-m", "-u", base.tree, target.tree); err == nil {
					built = true
				}
			}
		}
		if !built {
			_ = os.RemoveAll(stagingFiles)
			_ = os.Remove(stagingIndex)
		}
	}
	if !built {
		if err := os.MkdirAll(stagingFiles, 0o755); err != nil {
			return err
		}
		if err := runBuildGit("read-tree", "--reset", "-u", target.tree); err != nil {
			return err
		}
	}

	recorded := c.restateIndexFile(stagingIndex, stagingIndex, stagingFiles, false)
	if recorded == nil {
		return errors.New("cache index format unsupported or colliding paths")
	}
	if err := recordCachedDirectories(staging, recorded); err != nil {
		return err
	}
	if c.generation.Load() != generationAtStart {
		return nil
	}
	entryPath := filepath.Join(target.bucket, fmt.Sprintf("%s-%s", target.tree, fp))
	if err := os.Rename(staging, entryPath); err != nil {
		return err
	}
	cleanupStaging = false

	touchPath(target.bucket)
	allEntries := c.listEntries(target.bucket)
	for i := cacheKeepPerRepo; i < len(allEntries); i++ {
		c.discardPath(allEntries[i].directory)
	}
	c.evictUnusedBuckets()
	return nil
}

func (c *CheckoutCache) evictUnusedBuckets() {
	buckets, err := os.ReadDir(c.cacheDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-cacheUnusedRepoTTL)
	for _, b := range buckets {
		p := filepath.Join(c.cacheDir, b.Name())
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			c.discardPath(p)
		}
	}
}
