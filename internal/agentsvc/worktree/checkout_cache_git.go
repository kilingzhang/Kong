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
	"sort"
	"strconv"
	"strings"
	"time"
)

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
