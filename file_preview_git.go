package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/kongd"
)

const (
	filePreviewGitCacheLimit = 256
	filePreviewGitDiffMax    = 4 * 1024 * 1024
)

// gitFileInfo is the state of a previewed file in its repository on its owning
// server node. All Git inspection executes strictly on the target Kong Server
// (zero client-side git subprocesses).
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

func (a *app) loadGitFileInfoForServer(serverID, targetPath string, modTime time.Time) gitFileInfo {
	if targetPath == "" {
		return gitFileInfo{}
	}
	key := qualifyServerEntityID(serverID, filepath.Clean(targetPath))
	gitInfoCache.Lock()
	if entry, ok := gitInfoCache.entries[key]; ok && entry.modTime.Equal(modTime) {
		info := entry.info
		gitInfoCache.Unlock()
		return info
	}
	gitInfoCache.Unlock()

	info := a.readNodeGitFileInfo(serverID, targetPath)
	gitInfoCache.Lock()
	if len(gitInfoCache.entries) >= filePreviewGitCacheLimit {
		clear(gitInfoCache.entries)
	}
	gitInfoCache.entries[key] = gitInfoCacheEntry{modTime: modTime, info: info}
	gitInfoCache.Unlock()
	return info
}

func (a *app) readNodeGitFileInfo(serverID, targetPath string) gitFileInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var out kongd.FSGitInfoOutput
	if _, err := a.callServerNode(ctx, serverID, "fs.git_info", kongd.FSGitInfoInput{Path: targetPath}, &out); err != nil {
		return gitFileInfo{}
	}
	if !out.IsRepo || out.Root == "" {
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

func (a *app) filePreviewGitDiffForServer(serverID string, info gitFileInfo, targetPath string) (diff, kind string, err error) {
	if info.RepoRoot == "" {
		return "", "", fmt.Errorf("not a git repository")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	readNodeText := func() (string, error) {
		var out kongd.FSReadOutput
		if _, err := a.callServerNode(ctx, serverID, "fs.read", kongd.FSReadInput{Path: targetPath, Limit: 512 << 10}, &out); err != nil {
			return "", err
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

	callDiff := func(staged bool) (string, error) {
		var out kongd.FSGitDiffOutput
		in := kongd.FSGitDiffInput{Path: info.RepoRoot, File: targetPath, Staged: staged}
		if _, err := a.callServerNode(ctx, serverID, "fs.git_diff", in, &out); err != nil {
			return "", err
		}
		return out.Diff, nil
	}

	switch info.Status {
	case "U":
		text, rErr := readNodeText()
		if rErr != nil {
			return "", "", rErr
		}
		return text, "add", nil
	case "A":
		for _, staged := range []bool{false, true} {
			if d, dErr := callDiff(staged); dErr == nil && strings.TrimSpace(d) != "" {
				return d, "add", nil
			}
		}
		text, rErr := readNodeText()
		if rErr != nil {
			return "", "", rErr
		}
		return text, "add", nil
	default:
		for _, staged := range []bool{false, true} {
			if d, dErr := callDiff(staged); dErr == nil && strings.TrimSpace(d) != "" {
				return d, "update", nil
			}
		}
	}
	return "", "", fmt.Errorf("no changes")
}
