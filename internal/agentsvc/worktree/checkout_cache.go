//go:build !ios && !android

package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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

func (c *CheckoutCache) gitSupported() bool {
	c.gitCheckOnce.Do(func() {
		out, err := c.runCmd(context.Background(), "", "git", "version")
		if err != nil {
			return
		}
		m := cacheGitVerRe.FindStringSubmatch(string(out))
		if len(m) != 3 {
			return
		}
		maj, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		c.gitOK = maj > cacheMinGitMajor || (maj == cacheMinGitMajor && min >= cacheMinGitMinor)
	})
	return c.gitOK
}

func (c *CheckoutCache) describe(ctx context.Context, cwd, rev string) *cacheRepoDescription {
	out, err := c.runCmd(ctx, cwd, "git", "rev-parse",
		"--path-format=absolute",
		"--git-common-dir",
		"--show-object-format",
		"--git-path", "hooks/post-index-change",
		rev+"^{commit}",
		rev+"^{tree}",
	)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 5 {
		return nil
	}
	commonDir, objFmt, indexHook, commit, tree := lines[0], lines[1], lines[2], lines[3], lines[4]
	if commonDir == "" || objFmt != "sha1" || indexHook == "" || commit == "" || !cacheTreeIDRe.MatchString(tree) {
		return nil
	}
	realCommon := realLocation(commonDir)
	sum := sha256.Sum256([]byte(realCommon))
	repoKey := hex.EncodeToString(sum[:])[:16]
	if !filepath.IsAbs(indexHook) {
		indexHook = filepath.Join(cwd, indexHook)
	}
	return &cacheRepoDescription{
		commonDir: commonDir,
		commit:    commit,
		tree:      tree,
		indexHook: filepath.Clean(indexHook),
		bucket:    filepath.Join(c.cacheDir, repoKey),
	}
}

func (c *CheckoutCache) systemAttributePaths() []string {
	c.sysAttrOnce.Do(func() {
		out, err := c.runCmd(context.Background(), "", "git", "var", "GIT_ATTR_SYSTEM")
		if err != nil {
			return
		}
		if p := strings.TrimSpace(string(out)); p != "" {
			c.sysAttrPaths = []string{p}
		}
	})
	return c.sysAttrPaths
}

func (c *CheckoutCache) fingerprint(ctx context.Context, cwd, commonDir string) string {
	out, _ := c.runCmd(ctx, cwd, "git", "config", "--null", "--get-regexp", cacheCheckoutConfigPattern)
	cfgStr := string(out)
	home, _ := os.UserHomeDir()
	var sparseVal, attrFileVal string
	hasSparse, hasAttrFile := false, false
	for _, pair := range strings.Split(cfgStr, "\x00") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "\n")
		switch k {
		case "core.sparsecheckout":
			sparseVal, hasSparse = v, true
		case "core.attributesfile":
			attrFileVal, hasAttrFile = v, true
		}
	}
	if hasSparse && !cacheGitFalse[strings.ToLower(strings.TrimSpace(sparseVal))] {
		return ""
	}
	var attrFile string
	if hasAttrFile {
		attrFile = expandHomePath(attrFileVal, home)
		if !filepath.IsAbs(attrFile) {
			return ""
		}
	} else {
		xdg := os.Getenv("XDG_CONFIG_HOME")
		if xdg == "" {
			xdg = filepath.Join(home, ".config")
		}
		attrFile = filepath.Join(xdg, "git", "attributes")
	}

	var attrPaths []string
	attrPaths = append(attrPaths, c.systemAttributePaths()...)
	attrPaths = append(attrPaths, filepath.Join(commonDir, "info", "attributes"), attrFile)

	h := sha256.New()
	h.Write([]byte(cfgStr))
	for _, p := range attrPaths {
		h.Write([]byte{0})
		if b, err := os.ReadFile(p); err == nil {
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (c *CheckoutCache) listEntries(bucket string) []cacheEntry {
	dirEntries, err := os.ReadDir(bucket)
	if err != nil {
		return nil
	}
	var entries []cacheEntry
	for _, item := range dirEntries {
		m := cacheEntryNameRe.FindStringSubmatch(item.Name())
		if len(m) != 3 {
			continue
		}
		dir := filepath.Join(bucket, item.Name())
		fi, err := os.Stat(dir)
		if err != nil {
			continue
		}
		entries = append(entries, cacheEntry{
			directory:   dir,
			tree:        m[1],
			fingerprint: m[2],
			mtime:       fi.ModTime(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].mtime.After(entries[j].mtime)
	})
	return entries
}

type restatedResult struct {
	paths []string
	stats []*IndexEntryStat
}

func (c *CheckoutCache) restateIndexFile(source, target, root string, verify bool) *restatedResult {
	raw, err := os.ReadFile(source)
	if err != nil {
		return nil
	}
	parsed := ParseIndex(raw)
	if parsed == nil {
		return nil
	}
	paths := make([]string, len(parsed.Entries))
	stats := make([]*IndexEntryStat, len(parsed.Entries))
	for i, e := range parsed.Entries {
		paths[i] = e.Path
		st, err := StatIndexEntry(filepath.Join(root, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil
		}
		stats[i] = st
	}
	restated := RestatIndex(parsed, stats, verify)
	if restated == nil {
		return nil
	}
	tmp := fmt.Sprintf("%s.kong-%s", target, randomCacheHex(8))
	if err := os.WriteFile(tmp, restated, 0o644); err != nil {
		return nil
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return nil
	}
	return &restatedResult{paths: paths, stats: stats}
}

func (c *CheckoutCache) changedPaths(ctx context.Context, cwd, fromTree, toTree string) *cacheTreeChanges {
	out, err := c.runCmd(ctx, cwd, "git", "diff-tree", "-r", "-z", "--name-status", "--no-renames", fromTree, toTree)
	if err != nil {
		return nil
	}
	fields := strings.Split(string(out), "\x00")
	res := &cacheTreeChanges{}
	for i := 0; i+1 < len(fields); i += 2 {
		status, file := fields[i], fields[i+1]
		res.count++
		if file == ".gitattributes" || strings.HasSuffix(file, "/.gitattributes") {
			res.attributes = true
		}
		switch status {
		case "A":
			res.added = append(res.added, file)
			res.written = append(res.written, file)
		case "D":
			res.deleted = append(res.deleted, file)
		default:
			res.written = append(res.written, file)
		}
	}
	return res
}

func (c *CheckoutCache) usesFilter(ctx context.Context, cwd, bucket, tree string) bool {
	tmpIndex := filepath.Join(bucket, ".attributes-"+randomCacheHex(8))
	defer os.Remove(tmpIndex)
	env := map[string]string{"GIT_INDEX_FILE": tmpIndex}

	args := append(append([]string{}, cacheIndexConfig...), "read-tree", tree)
	if _, err := runGitWithEnv(ctx, cwd, env, nil, args...); err != nil {
		return true
	}
	files, err := runGitWithEnv(ctx, cwd, env, nil, "ls-files", "-z")
	if err != nil {
		return true
	}
	if len(files) == 0 {
		return false
	}
	attrOut, err := runGitWithEnv(ctx, cwd, env, files, "check-attr", "--cached", "--all", "-z", "--stdin")
	if err != nil {
		return true
	}
	return namesFilterAttr(string(attrOut))
}

func (c *CheckoutCache) writesWithFilter(ctx context.Context, cwd string, files []string) bool {
	if len(files) == 0 {
		return false
	}
	var stdin bytes.Buffer
	for _, f := range files {
		stdin.WriteString(f)
		stdin.WriteByte(0)
	}
	out, err := runGitWithEnv(ctx, cwd, nil, stdin.Bytes(), "check-attr", "--all", "-z", "--stdin")
	if err != nil {
		return true
	}
	return namesFilterAttr(string(out))
}

func (c *CheckoutCache) runPostCheckoutHook(ctx context.Context, worktreePath, commit string) error {
	_, err := runGitWithEnv(ctx, worktreePath, map[string]string{"LANGUAGE": "C"}, nil,
		"hook", "run", "--ignore-missing", "post-checkout", "--", cacheNullOID, commit, "1",
	)
	if err != nil {
		return fmt.Errorf("git worktree add failed: post-checkout hook failed: %w", err)
	}
	return nil
}

func (c *CheckoutCache) discardPath(target string) {
	trashed := fmt.Sprintf("%s.trash-%s", target, randomCacheHex(6))
	if err := os.Rename(target, trashed); err == nil {
		_ = os.RemoveAll(trashed)
		return
	}
	_ = os.RemoveAll(target)
}

func (c *CheckoutCache) directoriesUnchanged(entry cacheEntry) bool {
	raw, err := os.ReadFile(filepath.Join(entry.directory, "directories"))
	if err != nil {
		return false
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) < 3 {
		return false
	}
	parts = parts[:len(parts)-1]
	if len(parts)%2 != 0 {
		return false
	}
	root := filepath.Join(entry.directory, "files")
	for i := 0; i < len(parts); i += 2 {
		wantTime, dir := parts[i], parts[i+1]
		target := root
		if dir != "" {
			target = filepath.Join(root, filepath.FromSlash(dir))
		}
		ns, ok := lstatMtimeNs(target)
		if !ok || strconv.FormatInt(ns, 10) != wantTime {
			return false
		}
	}
	return true
}

func recordCachedDirectories(entryDir string, recorded *restatedResult) error {
	dirs := parentDirectories(recorded.paths)
	for i, p := range recorded.paths {
		if recorded.stats[i] != nil && recorded.stats[i].Kind == IndexKindDirectory {
			dirs[p] = true
		}
	}
	folded := make(map[string]bool, len(dirs))
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		f := foldCase(d)
		if folded[f] {
			return errors.New("folder names differ only in case")
		}
		folded[f] = true
		list = append(list, d)
	}
	sort.Strings(list)

	root := filepath.Join(entryDir, "files")
	backdated := time.Unix(1_000_000, 0)
	var b strings.Builder
	for _, d := range list {
		target := root
		if d != "" {
			target = filepath.Join(root, filepath.FromSlash(d))
		}
		if err := os.Chtimes(target, backdated, backdated); err != nil {
			return err
		}
		ns, ok := lstatMtimeNs(target)
		if !ok {
			return fmt.Errorf("could not stat cached folder %s", target)
		}
		b.WriteString(strconv.FormatInt(ns, 10))
		b.WriteByte(0)
		b.WriteString(d)
		b.WriteByte(0)
	}
	return os.WriteFile(filepath.Join(entryDir, "directories"), []byte(b.String()), 0o644)
}

func parentDirectories(paths []string) map[string]bool {
	dirs := map[string]bool{"": true}
	for _, p := range paths {
		for slash := strings.LastIndexByte(p, '/'); slash > 0; slash = strings.LastIndexByte(p[:slash], '/') {
			d := p[:slash]
			if dirs[d] {
				break
			}
			dirs[d] = true
		}
	}
	return dirs
}

func foldCase(s string) string {
	return strings.ToLower(s)
}

func namesFilterAttr(output string) bool {
	fields := strings.Split(output, "\x00")
	for i := 1; i < len(fields); i += 3 {
		if fields[i] == "filter" {
			return true
		}
	}
	return false
}

func gitDirOfWorktree(worktreePath string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(worktreePath, ".git"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "gitdir:") {
			gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(worktreePath, gd)
			}
			return filepath.Clean(gd), nil
		}
	}
	return "", fmt.Errorf("%s is not a linked worktree", worktreePath)
}

func touchPath(p string) {
	now := time.Now()
	_ = os.Chtimes(p, now, now)
}

func removeIfAbandoned(p string, maxAge time.Duration) {
	fi, err := os.Stat(p)
	if err != nil {
		return
	}
	if time.Since(fi.ModTime()) > maxAge {
		_ = os.RemoveAll(p)
	}
}

func randomCacheHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func runGitWithEnv(ctx context.Context, dir string, extraEnv map[string]string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	hideCmdWindow(cmd)
	if strings.TrimSpace(dir) != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		env := os.Environ()
		for k, v := range extraEnv {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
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
			return stdout.Bytes(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, msg)
		}
		return stdout.Bytes(), fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}
