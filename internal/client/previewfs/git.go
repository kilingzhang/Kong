package previewfs

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"kong/internal/kongrpc"
)

const gitInfoCacheLimit = 256

// CallFunc invokes a node RPC on the owning Kong Server.
type CallFunc func(ctx context.Context, method string, in any, out any) error

// GitFileInfo is the state of a previewed file in its repository on its owning
// server node. All Git inspection executes strictly on the target Kong Server.
type GitFileInfo struct {
	RepoRoot      string
	RelPath       string
	Status        string // "A", "M", "D", "R", "U", or "" when clean
	Tracked       bool
	CommitHash    string
	CommitSubject string
	CommitTime    time.Time
}

// Dirty reports whether the file has uncommitted changes or is untracked.
func (g GitFileInfo) Dirty() bool {
	return strings.TrimSpace(g.Status) != ""
}

type gitCacheEntry struct {
	modTime time.Time
	info    GitFileInfo
}

// GitCache caches Git file status keyed by node-qualified clean path and modTime.
type GitCache struct {
	mu      sync.Mutex
	entries map[string]gitCacheEntry
}

// NewGitCache constructs an initialized GitCache.
func NewGitCache() *GitCache {
	return &GitCache{entries: make(map[string]gitCacheEntry)}
}

// LoadGitFileInfo fetches or returns cached GitFileInfo for targetPath via call.
// ok is false when the computer could not say.
func LoadGitFileInfo(ctx context.Context, cache *GitCache, call CallFunc, cacheKey, targetPath string, modTime time.Time) (info GitFileInfo, ok bool) {
	if targetPath == "" || call == nil {
		return GitFileInfo{}, false
	}
	if cache != nil && cacheKey != "" {
		cache.mu.Lock()
		if entry, ok := cache.entries[cacheKey]; ok && entry.modTime.Equal(modTime) {
			cache.mu.Unlock()
			return entry.info, true
		}
		cache.mu.Unlock()
	}

	info, err := readNodeGitFileInfo(ctx, call, targetPath)
	if err != nil {
		return GitFileInfo{}, false
	}
	if cache != nil && cacheKey != "" {
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[string]gitCacheEntry)
		}
		if len(cache.entries) >= gitInfoCacheLimit {
			clear(cache.entries)
		}
		cache.entries[cacheKey] = gitCacheEntry{modTime: modTime, info: info}
		cache.mu.Unlock()
	}
	return info, true
}

// InvalidatePrefix drops cached entries for key or anything under it, so a
// Git action that leaves file mod times unchanged still refreshes the status.
func (c *GitCache) InvalidatePrefix(prefix string) {
	if c == nil || prefix == "" {
		return
	}
	c.mu.Lock()
	for key := range c.entries {
		if key == prefix || strings.HasPrefix(key, prefix+"/") || strings.HasPrefix(key, prefix+"\\") {
			delete(c.entries, key)
		}
	}
	c.mu.Unlock()
}

func readNodeGitFileInfo(ctx context.Context, call CallFunc, targetPath string) (GitFileInfo, error) {
	var out kongrpc.FSGitInfoOutput
	if err := call(ctx, "fs.git_info", kongrpc.FSGitInfoInput{Path: targetPath}, &out); err != nil {
		return GitFileInfo{}, err
	}
	if !out.IsRepo || out.Root == "" {
		return GitFileInfo{}, nil
	}
	slashRel, ok := RemoteRelativeSlashPath(out.Root, targetPath)
	if !ok {
		return GitFileInfo{}, nil
	}
	rawStatus := strings.TrimSpace(out.Files[slashRel])
	status := ""
	switch rawStatus {
	case "?", "??", "U":
		status = "U"
	case "A":
		status = "A"
	case "D":
		status = "D"
	case "R":
		status = "R"
	case "M", "T":
		status = "M"
	}
	return GitFileInfo{
		RepoRoot: out.Root,
		RelPath:  slashRel,
		Status:   status,
		Tracked:  status != "U",
	}, nil
}

// RemoteRelativeSlashPath returns targetPath relative to root using forward slashes.
func RemoteRelativeSlashPath(root, targetPath string) (string, bool) {
	cleanRoot := path.Clean(strings.ReplaceAll(strings.TrimSpace(root), "\\", "/"))
	cleanTarget := path.Clean(strings.ReplaceAll(strings.TrimSpace(targetPath), "\\", "/"))
	if cleanRoot == "." || cleanTarget == "." {
		return "", false
	}
	if strings.EqualFold(cleanTarget, cleanRoot) {
		return ".", true
	}
	prefix := strings.TrimRight(cleanRoot, "/") + "/"
	hasWinDrive := len(cleanRoot) >= 2 && cleanRoot[1] == ':'
	if strings.HasPrefix(cleanTarget, prefix) || (hasWinDrive && len(cleanTarget) > len(prefix) && strings.EqualFold(cleanTarget[:len(prefix)], prefix)) {
		rel := strings.TrimPrefix(cleanTarget[len(prefix):], "/")
		if rel == "" {
			return ".", true
		}
		return rel, true
	}
	return "", false
}

// JoinRemotePath joins name onto base preserving Windows backslashes or POSIX slashes.
func JoinRemotePath(base, name string) string {
	b := strings.TrimSpace(base)
	n := strings.TrimSpace(name)
	if b == "" {
		return n
	}
	if strings.Contains(b, "\\") || (len(b) >= 2 && b[1] == ':') {
		return strings.TrimRight(b, "\\/") + "\\" + n
	}
	return path.Join(b, n)
}

// RemotePathBase returns the final path component for either POSIX or Windows paths.
func RemotePathBase(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/\\")
	if trimmed == "" {
		return ""
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	b := path.Base(normalized)
	if b == "" || b == "." || b == "/" {
		return trimmed
	}
	return b
}

// LoadGitDiff resolves the file preview diff text and kind ("add" or "update") via call.
func LoadGitDiff(call CallFunc, info GitFileInfo, targetPath string) (diff, kind string, err error) {
	if info.RepoRoot == "" {
		return "", "", fmt.Errorf("not a git repository")
	}
	if call == nil {
		return "", "", context.Canceled
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if info.Status == "U" {
		text, err := readNodeText(ctx, call, targetPath)
		return text, "add", err
	}
	diff, err = nodeDiff(ctx, call, info.RepoRoot, targetPath)
	switch {
	case diff != "" && info.Status == "A":
		return diff, "add", nil
	case diff != "":
		return diff, "update", nil
	case info.Status == "A":
		text, err := readNodeText(ctx, call, targetPath)
		return text, "add", err
	case err != nil:
		return "", "", err
	}
	return "", "", fmt.Errorf("no changes")
}

// nodeDiff returns what changed in a file and is not staged, or else what is
// staged. It asks for both at once, so that either takes one round trip.
func nodeDiff(ctx context.Context, call CallFunc, repo, file string) (string, error) {
	type answer struct {
		diff string
		err  error
	}
	ask := func(staged bool) <-chan answer {
		got := make(chan answer, 1)
		go func() {
			var out kongrpc.FSGitDiffOutput
			err := call(ctx, "fs.git_diff", kongrpc.FSGitDiffInput{Path: repo, File: file, Staged: staged}, &out)
			got <- answer{out.Diff, err}
		}()
		return got
	}
	var firstErr error
	for _, got := range []<-chan answer{ask(false), ask(true)} {
		a := <-got
		if a.err == nil && strings.TrimSpace(a.diff) != "" {
			return a.diff, nil
		}
		firstErr = cmp.Or(firstErr, a.err)
	}
	return "", firstErr
}

func readNodeText(ctx context.Context, call CallFunc, file string) (string, error) {
	var out kongrpc.FSReadOutput
	if err := call(ctx, "fs.read", kongrpc.FSReadInput{Path: file, Limit: 512 << 10}, &out); err != nil {
		return "", err
	}
	if out.Encoding == "base64" {
		raw, err := base64.StdEncoding.DecodeString(out.Content)
		return string(raw), err
	}
	return out.Content, nil
}
