//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const (
	defaultFSSearchMaxResults = 200
	maxFSSearchMaxResults     = 500
	maxFSSearchVisited        = 20000
	maxFSSearchTimeout        = 3 * time.Second
	maxFSWriteBytes           = 2 << 20
)

var heavySearchSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".build":       true,
	"dist":         true,
	"target":       true,
	".next":        true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
}

type fsSearchCandidate struct {
	entry kongrpc.FSSearchEntry
	score int
	depth int
}

func shouldSkipSearchDir(name string, includeHidden bool, queryLower string) bool {
	lower := strings.ToLower(name)
	if heavySearchSkipDirs[lower] {
		return !strings.Contains(queryLower, lower)
	}
	if !includeHidden && strings.HasPrefix(name, ".") {
		return !strings.Contains(queryLower, lower)
	}
	return false
}

func scoreFSSearchMatch(name, relSlash, queryLower string) (int, bool) {
	nameLower := strings.ToLower(name)
	relLower := strings.ToLower(relSlash)
	switch {
	case nameLower == queryLower:
		return 500, true
	case strings.HasPrefix(nameLower, queryLower):
		return 400, true
	case strings.Contains(nameLower, queryLower):
		return 300, true
	case strings.Contains(relLower, queryLower):
		return 200, true
	case isSubsequenceMatch(nameLower, queryLower):
		return 150, true
	case isSubsequenceMatch(relLower, queryLower):
		return 100, true
	default:
		return 0, false
	}
}

func isSubsequenceMatch(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	nr := []rune(needle)
	ni := 0
	for _, r := range haystack {
		if r == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleFSSearch(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.FSSearchInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid fs.search payload")
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "query is required")
	}
	rootPath, _, apiErr := s.resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	st, err := os.Stat(rootPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("directory does not exist: %s", rootPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !st.IsDir() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("not a directory: %s", rootPath))
	}

	maxRes := in.MaxResults
	if maxRes <= 0 {
		maxRes = defaultFSSearchMaxResults
	}
	if maxRes > maxFSSearchMaxResults {
		maxRes = maxFSSearchMaxResults
	}

	walkCtx, cancel := context.WithTimeout(ctx, maxFSSearchTimeout)
	defer cancel()

	// A search that starts above the state directory does not list the names
	// of Kong's own files to another device. Its shared folders can still be
	// searched by naming one of them as the root.
	local := isPrincipalLocal(p)
	queryLower := strings.ToLower(query)
	visited := 0
	truncated := false
	var candidates []fsSearchCandidate

	_ = filepath.WalkDir(rootPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == rootPath {
				return walkErr
			}
			return nil
		}
		if p == rootPath {
			return nil
		}
		if !local && d.IsDir() && s.fsDirIsStateDir(p) {
			return filepath.SkipDir
		}
		if walkCtx.Err() != nil {
			truncated = true
			return filepath.SkipAll
		}
		visited++
		if visited > maxFSSearchVisited {
			truncated = true
			return filepath.SkipAll
		}

		name := d.Name()
		isDir := d.IsDir()
		if isDir && shouldSkipSearchDir(name, in.IncludeHidden, queryLower) {
			return filepath.SkipDir
		}
		if !isDir && !in.IncludeHidden && strings.HasPrefix(name, ".") {
			return nil
		}

		rel, relErr := filepath.Rel(rootPath, p)
		if relErr != nil || rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		score, matched := scoreFSSearchMatch(name, relSlash, queryLower)
		if !matched {
			return nil
		}

		var size int64
		var modTime string
		if info, iErr := d.Info(); iErr == nil {
			size = info.Size()
			modTime = info.ModTime().UTC().Format(time.RFC3339)
		}
		if d.Type()&os.ModeSymlink != 0 {
			if targetInfo, tErr := os.Stat(p); tErr == nil {
				isDir = targetInfo.IsDir()
				size = targetInfo.Size()
			}
		}

		candidates = append(candidates, fsSearchCandidate{
			entry: kongrpc.FSSearchEntry{
				Name:    name,
				RelPath: relSlash,
				Path:    p,
				IsDir:   isDir,
				Size:    size,
				ModTime: modTime,
			},
			score: score,
			depth: strings.Count(relSlash, "/"),
		})
		return nil
	})

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].depth != candidates[j].depth {
			return candidates[i].depth < candidates[j].depth
		}
		if len(candidates[i].entry.Name) != len(candidates[j].entry.Name) {
			return len(candidates[i].entry.Name) < len(candidates[j].entry.Name)
		}
		return strings.ToLower(candidates[i].entry.RelPath) < strings.ToLower(candidates[j].entry.RelPath)
	})

	if len(candidates) > maxRes {
		candidates = candidates[:maxRes]
		truncated = true
	}
	entries := make([]kongrpc.FSSearchEntry, len(candidates))
	for i := range candidates {
		entries[i] = candidates[i].entry
	}
	return kongrpc.FSSearchOutput{
		Root:      rootPath,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

func decodeFSWriteBytes(content, encoding string) ([]byte, *kongproto.APIError) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf8", "utf-8":
		if !utf8.ValidString(content) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "content is not valid UTF-8")
		}
		return []byte(content), nil
	case "base64":
		raw, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid base64 content")
		}
		return raw, nil
	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "unsupported encoding: "+encoding)
	}
}

func (s *Server) handleFSWrite(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSWriteInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := s.resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	data, apiErr := decodeFSWriteBytes(in.Content, in.Encoding)
	if apiErr != nil {
		return nil, apiErr
	}
	if len(data) > maxFSWriteBytes {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, fmt.Sprintf("content exceeds %d bytes", maxFSWriteBytes))
	}

	mode := os.FileMode(0o644)
	if st, statErr := os.Stat(targetPath); statErr == nil {
		if st.IsDir() {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot write to a directory")
		}
		if in.CreateOnly {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "file already exists")
		}
		if perm := st.Mode().Perm(); perm != 0 {
			mode = perm
		}
	}

	parentDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	if in.CreateOnly {
		f, openErr := os.OpenFile(targetPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if openErr != nil {
			if os.IsExist(openErr) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "file already exists")
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, openErr.Error())
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(targetPath)
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, writeErr.Error())
		}
		if closeErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, closeErr.Error())
		}
	} else {
		if err := writeFileAtomicFS(targetPath, data, mode); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
	}

	st, err := os.Stat(targetPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	return kongrpc.FSWriteOutput{
		Path:    targetPath,
		Size:    st.Size(),
		ModTime: st.ModTime().UTC().Format(time.RFC3339),
	}, nil
}

func writeFileAtomicFS(targetPath string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".kong-write-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isProtectedFSPath(targetPath, home string) bool {
	clean := filepath.Clean(targetPath)
	if clean == "/" || clean == "." || filepath.Dir(clean) == clean {
		return true
	}
	if home != "" && clean == filepath.Clean(home) {
		return true
	}
	return false
}

func (s *Server) handleFSRename(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSRenameInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.OldPath) == "" || strings.TrimSpace(in.NewPath) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "old_path and new_path are required")
	}
	oldPath, home, apiErr := s.resolveFSPathForCaller(p, in.OldPath)
	if apiErr != nil {
		return nil, apiErr
	}
	newPath, _, apiErr := s.resolveFSPathForCaller(p, in.NewPath)
	if apiErr != nil {
		return nil, apiErr
	}
	if isProtectedFSPath(oldPath, home) || isProtectedFSPath(newPath, home) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot rename filesystem root or home directory")
	}
	if oldPath == newPath {
		return kongrpc.FSRenameOutput{OldPath: oldPath, NewPath: newPath}, nil
	}
	if _, err := os.Lstat(oldPath); err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("path does not exist: %s", oldPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !strings.EqualFold(oldPath, newPath) {
		if _, err := os.Lstat(newPath); err == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "destination already exists")
		} else if !errors.Is(err, os.ErrNotExist) && !isFSStatMissingErr(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return kongrpc.FSRenameOutput{OldPath: oldPath, NewPath: newPath}, nil
}

func (s *Server) handleFSDelete(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSDeleteInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, home, apiErr := s.resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	if isProtectedFSPath(targetPath, home) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot delete filesystem root or home directory")
	}
	if _, err := os.Lstat(targetPath); err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("path does not exist: %s", targetPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	var err error
	if in.Recursive {
		err = os.RemoveAll(targetPath)
	} else {
		err = os.Remove(targetPath)
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	return kongrpc.FSDeleteOutput{Path: targetPath, Deleted: true}, nil
}
