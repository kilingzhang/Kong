package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongd"
)

const (
	filePreviewGitCacheLimit = 256
	filePreviewGitDiffMax    = 4 * 1024 * 1024
)

// gitFileInfo is the state of a previewed file in its repository: how it
// differs from HEAD, whether Git tracks it, and the last commit that
// touched it. Git is read only and queried once per file version.
type gitFileInfo struct {
	RepoRoot      string
	RelPath       string
	Status        string // "A", "M", "D", "R", "U", or "" when clean
	Tracked       bool
	CommitHash    string
	CommitSubject string
	CommitTime    time.Time
}

func (g gitFileInfo) dirty() bool { return strings.TrimSpace(g.Status) != "" }

type gitInfoCacheEntry struct {
	modTime time.Time
	info    gitFileInfo
}

var gitInfoCache = struct {
	sync.Mutex
	entries map[string]gitInfoCacheEntry
}{entries: make(map[string]gitInfoCacheEntry)}

// loadGitFileInfo reports the file's Git state without writing anything.
// Outside a repository, or where Git is unavailable, it returns a zero
// value and the preview simply shows no Git chrome.
func loadGitFileInfo(path string, modTime time.Time) gitFileInfo {
	if path == "" {
		return gitFileInfo{}
	}
	key := filepath.Clean(path)
	gitInfoCache.Lock()
	if entry, ok := gitInfoCache.entries[key]; ok && entry.modTime.Equal(modTime) {
		info := entry.info
		gitInfoCache.Unlock()
		return info
	}
	gitInfoCache.Unlock()

	info := readGitFileInfo(path)
	gitInfoCache.Lock()
	if len(gitInfoCache.entries) >= filePreviewGitCacheLimit {
		clear(gitInfoCache.entries)
	}
	gitInfoCache.entries[key] = gitInfoCacheEntry{modTime: modTime, info: info}
	gitInfoCache.Unlock()
	return info
}

func (a *app) loadGitFileInfoForServer(serverID, path string, modTime time.Time) gitFileInfo {
	if path == "" {
		return gitFileInfo{}
	}
	if !a.shouldUseRemoteFS(serverID) {
		return loadGitFileInfo(path, modTime)
	}
	key := qualifyServerEntityID(serverID, filepath.Clean(path))
	gitInfoCache.Lock()
	if entry, ok := gitInfoCache.entries[key]; ok && entry.modTime.Equal(modTime) {
		info := entry.info
		gitInfoCache.Unlock()
		return info
	}
	gitInfoCache.Unlock()

	info := a.readRemoteGitFileInfo(serverID, path)
	gitInfoCache.Lock()
	if len(gitInfoCache.entries) >= filePreviewGitCacheLimit {
		clear(gitInfoCache.entries)
	}
	gitInfoCache.entries[key] = gitInfoCacheEntry{modTime: modTime, info: info}
	gitInfoCache.Unlock()
	return info
}

func (a *app) readRemoteGitFileInfo(serverID, targetPath string) gitFileInfo {
	client := a.serverClientFor(serverID)
	if client == nil {
		return gitFileInfo{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	out, err := client.FSGitInfo(ctx, targetPath)
	if err != nil || !out.IsRepo || out.Root == "" {
		return gitFileInfo{}
	}
	slashRel, ok := remoteRelativeSlashPath(out.Root, targetPath)
	if !ok {
		return gitFileInfo{}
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
	return gitFileInfo{
		RepoRoot: out.Root,
		RelPath:  slashRel,
		Status:   status,
		Tracked:  status != "U",
	}
}

func remoteRelativeSlashPath(root, targetPath string) (string, bool) {
	cleanRoot := path.Clean(strings.ReplaceAll(strings.TrimSpace(root), "\\", "/"))
	cleanTarget := path.Clean(strings.ReplaceAll(strings.TrimSpace(targetPath), "\\", "/"))
	if cleanRoot == "." || cleanTarget == "." {
		return "", false
	}
	if strings.EqualFold(cleanTarget, cleanRoot) {
		return ".", true
	}
	prefix := strings.TrimRight(cleanRoot, "/") + "/"
	// Compare case-insensitively only when matching a Windows drive root (e.g. C:/...)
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

func joinRemotePath(base, name string) string {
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

func remotePathBase(raw string) string {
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

func readGitFileInfo(path string) gitFileInfo {
	root := findGitRoot(filepath.Dir(path))
	if root == "" {
		return gitFileInfo{}
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return gitFileInfo{}
	}
	info := gitFileInfo{RepoRoot: root, RelPath: filepath.ToSlash(rel)}

	if out, err := runGit(context.Background(), root, "status", "--porcelain=v1", "--untracked-files=normal", "--", path); err == nil {
		info.Status = parseGitStatus(out)
	}
	if _, err := runGit(context.Background(), root, "ls-files", "--error-unmatch", "--", path); err == nil {
		info.Tracked = true
	}
	if out, err := runGit(context.Background(), root, "log", "-1", "--format=%h%x00%ct%x00%s", "--", path); err == nil {
		fields := strings.SplitN(strings.TrimRight(out, "\n"), "\x00", 3)
		if len(fields) >= 1 {
			info.CommitHash = strings.TrimSpace(fields[0])
		}
		if len(fields) >= 2 {
			if sec, err := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64); err == nil {
				info.CommitTime = time.Unix(sec, 0)
			}
		}
		if len(fields) >= 3 {
			info.CommitSubject = strings.TrimSpace(fields[2])
		}
	}
	return info
}

func findGitRoot(start string) string {
	dir := filepath.Clean(start)
	for i := 0; i < 64; i++ {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir || parent == "" {
			return ""
		}
		dir = parent
	}
	return ""
}

func parseGitStatus(out string) string {
	best := ""
	rank := func(s string) int {
		switch s {
		case "A":
			return 6
		case "D":
			return 5
		case "R":
			return 4
		case "M", "T":
			return 3
		case "U":
			return 2
		default:
			return 1
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		x, y := line[0], line[1]
		var status string
		switch {
		case x == '?' && y == '?':
			status = "U"
		case x == 'A' || y == 'A':
			status = "A"
		case x == 'D' || y == 'D':
			status = "D"
		case x == 'R' || y == 'R':
			status = "R"
		case x == 'M' || y == 'M' || x == 'T' || y == 'T':
			status = "M"
		}
		if status != "" && rank(status) > rank(best) {
			best = status
		}
	}
	return best
}

func (a *app) filePreviewGitDiffForServer(serverID string, info gitFileInfo, path string) (diff, kind string, err error) {
	if !a.shouldUseRemoteFS(serverID) {
		return filePreviewGitDiff(info, path)
	}
	if info.RepoRoot == "" {
		return "", "", fmt.Errorf("not a git repository")
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return "", "", fmt.Errorf("host disconnected")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	readRemoteText := func() (string, error) {
		out, rErr := client.FSRead(ctx, kongd.FSReadInput{Path: path, Limit: 512 << 10})
		if rErr != nil {
			return "", rErr
		}
		if out.Encoding == "base64" {
			raw, dErr := base64.StdEncoding.DecodeString(out.Content)
			if dErr != nil {
				return "", dErr
			}
			return string(raw), nil
		}
		return out.Content, nil
	}

	switch info.Status {
	case "U":
		text, rErr := readRemoteText()
		if rErr != nil {
			return "", "", rErr
		}
		return text, "add", nil
	case "A":
		for _, staged := range []bool{false, true} {
			if out, dErr := client.FSGitDiff(ctx, kongd.FSGitDiffInput{
				Path:   info.RepoRoot,
				File:   path,
				Staged: staged,
			}); dErr == nil && strings.TrimSpace(out.Diff) != "" {
				return out.Diff, "add", nil
			}
		}
		text, rErr := readRemoteText()
		if rErr != nil {
			return "", "", rErr
		}
		return text, "add", nil
	default:
		for _, staged := range []bool{false, true} {
			if out, dErr := client.FSGitDiff(ctx, kongd.FSGitDiffInput{
				Path:   info.RepoRoot,
				File:   path,
				Staged: staged,
			}); dErr == nil && strings.TrimSpace(out.Diff) != "" {
				return out.Diff, "update", nil
			}
		}
	}
	return "", "", fmt.Errorf("no changes")
}

// filePreviewGitDiff loads the working tree changes of a file, or the
// whole file when Git does not track it yet, for the preview's diff view.
func filePreviewGitDiff(info gitFileInfo, path string) (diff, kind string, err error) {
	if info.RepoRoot == "" {
		return "", "", fmt.Errorf("not a git repository")
	}
	switch info.Status {
	case "U":
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", "", readErr
		}
		if len(data) > filePreviewGitDiffMax {
			data = data[:filePreviewGitDiffMax]
		}
		return string(data), "add", nil
	case "A":
		if out, err := runGit(context.Background(), info.RepoRoot, "diff", "HEAD", "--no-ext-diff", "--unified=3", "--", path); err == nil && strings.TrimSpace(out) != "" {
			return out, "add", nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", "", readErr
		}
		if len(data) > filePreviewGitDiffMax {
			data = data[:filePreviewGitDiffMax]
		}
		return string(data), "add", nil
	default:
		for _, args := range [][]string{
			{"diff", "HEAD", "--no-ext-diff", "--unified=3", "--", path},
			{"diff", "--cached", "--no-ext-diff", "--unified=3", "--", path},
			{"diff", "--no-ext-diff", "--unified=3", "--", path},
		} {
			if out, err := runGit(context.Background(), info.RepoRoot, args...); err == nil && strings.TrimSpace(out) != "" {
				return out, "update", nil
			}
		}
	}
	return "", "", fmt.Errorf("no changes")
}
