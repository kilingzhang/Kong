//go:build !ios && !android

package worktree

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// IsFilesystemRoot reports whether directory is a filesystem root (e.g. "/" or "C:\").
func IsFilesystemRoot(directory string) bool {
	cleaned := filepath.Clean(directory)
	return filepath.Dir(cleaned) == cleaned
}

func expandHomePath(setting, home string) string {
	trimmed := strings.TrimSpace(setting)
	if trimmed == "~" {
		return home
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		return filepath.Join(home, trimmed[2:])
	}
	return trimmed
}

// ResolveWorktreesDirectory resolves a user-configured worktree root setting.
// Returns (path, true) on success, or ("", false) when the path is relative or a filesystem root.
func ResolveWorktreesDirectory(setting, defaultDir, home string) (string, bool) {
	trimmed := strings.TrimSpace(setting)
	if trimmed == "" {
		cleaned := filepath.Clean(defaultDir)
		if cleaned == "" || !filepath.IsAbs(cleaned) || IsFilesystemRoot(cleaned) {
			return "", false
		}
		return cleaned, true
	}
	expanded := expandHomePath(trimmed, home)
	if !filepath.IsAbs(expanded) {
		return "", false
	}
	resolved := filepath.Clean(expanded)
	if IsFilesystemRoot(resolved) {
		return "", false
	}
	return resolved, true
}

// ManagedWorktreesDirectories returns the deduplicated list of all managed worktree roots
// (default directory, active custom directory, and previously configured directories).
func ManagedWorktreesDirectories(settings agentproto.WorktreeSettings, defaultDir, home string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(dir string) {
		if dir == "" {
			return
		}
		if _, ok := seen[dir]; ok {
			return
		}
		seen[dir] = struct{}{}
		out = append(out, dir)
	}
	if def, ok := ResolveWorktreesDirectory("", defaultDir, home); ok {
		add(def)
	}
	if active, ok := ResolveWorktreesDirectory(settings.WorktreesDirectory, defaultDir, home); ok {
		add(active)
	}
	for _, prev := range settings.PreviousWorktreesDirectories {
		if dir, ok := ResolveWorktreesDirectory(prev, defaultDir, home); ok {
			add(dir)
		}
	}
	return out
}

// realLocation resolves the nearest existing ancestor through symlinks and appends missing components,
// matching Git's symlink-following worktree placement.
func realLocation(target string) string {
	cleaned := filepath.Clean(target)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return cleaned
	}
	return filepath.Join(realLocation(parent), filepath.Base(cleaned))
}

// IsManagedWorktreePath reports whether worktreePath is a normalized absolute path resolving
// to an exact 2-level child (<managedRoot>/<repo>/<dir>) beneath a managed worktree root.
func IsManagedWorktreePath(worktreePath string, settings agentproto.WorktreeSettings, defaultDir, home string) bool {
	if worktreePath == "" || !filepath.IsAbs(worktreePath) {
		return false
	}
	if filepath.Clean(worktreePath) != worktreePath {
		return false
	}
	roots := ManagedWorktreesDirectories(settings, defaultDir, home)
	candidate := realLocation(worktreePath)
	for _, rawRoot := range roots {
		root := realLocation(rawRoot)
		if IsFilesystemRoot(root) {
			continue
		}
		rel, err := filepath.Rel(root, candidate)
		if err != nil || filepath.IsAbs(rel) {
			continue
		}
		segments := strings.Split(rel, string(filepath.Separator))
		if len(segments) != 2 {
			continue
		}
		valid := true
		for _, seg := range segments {
			if seg == "" || seg == "." || seg == ".." {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

// AllocateWorktreePath computes a deterministic worktree path:
// <parentDir>/<repoName>/<branchPrefix23UTF8Bytes>-<sha256(realGitCommonDir + "\x00" + targetBranch)[:16]>
// appending -2, -3, ... when an existing entry occupies that location.
func AllocateWorktreePath(parentDir, repoRoot, gitCommonDir, targetBranch string) (string, error) {
	if strings.TrimSpace(parentDir) == "" || !filepath.IsAbs(parentDir) || IsFilesystemRoot(parentDir) {
		return "", fmt.Errorf("%w: invalid worktrees directory %q", ErrInvalidOption, parentDir)
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", err
	}
	repoName := filepath.Base(filepath.Clean(absRepo))
	if repoName == "" || repoName == "." || repoName == string(filepath.Separator) {
		return "", fmt.Errorf("%w: cannot determine repository basename from %q", ErrInvalidOption, repoRoot)
	}

	realCommon := realLocation(gitCommonDir)
	sum := sha256.Sum256([]byte(realCommon + "\x00" + targetBranch))
	hashHex := hex.EncodeToString(sum[:])[:16]

	sanitized := strings.ReplaceAll(targetBranch, "/", "-")
	sanitized = strings.ReplaceAll(sanitized, "\\", "-")
	sanitized = strings.TrimSpace(sanitized)
	if sanitized == "" {
		sanitized = "branch"
	}
	prefix := truncateUTF8Bytes(sanitized, 23)
	if prefix == "" {
		prefix = "branch"
	}

	basePath := filepath.Join(filepath.Clean(parentDir), repoName, fmt.Sprintf("%s-%s", prefix, hashHex))
	candidate := basePath
	for suffix := 2; ; suffix++ {
		_, statErr := os.Lstat(candidate)
		if os.IsNotExist(statErr) {
			return candidate, nil
		}
		if statErr != nil {
			// A probe that fails for any other reason (invalid name, a non-directory ancestor,
			// missing permission) fails the same way for every suffix, so stop instead of spinning.
			return "", fmt.Errorf("probe worktree path %q: %w", candidate, statErr)
		}
		candidate = fmt.Sprintf("%s-%d", basePath, suffix)
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for _, r := range s {
		rLen := utf8.RuneLen(r)
		if rLen < 0 {
			rLen = 1
		}
		if n+rLen > maxBytes {
			break
		}
		n += rLen
	}
	return s[:n]
}
