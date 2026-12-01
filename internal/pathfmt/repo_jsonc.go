package pathfmt

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// CanonicalHomePath normalizes and resolves symlinks for a home or config directory
// so aliases pointing to the same physical directory share session history.
func CanonicalHomePath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return ""
	}
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

// MainCheckoutRoot walks up from cwd to find the git repository root and, when cwd is a
// linked git worktree (a `.git` file containing `gitdir: ...`), resolves the main checkout
// root via `commondir`.
func MainCheckoutRoot(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	home, _ := os.UserHomeDir()
	homeClean := ""
	if home != "" {
		homeClean = filepath.Clean(home)
	}
	cur := filepath.Clean(dir)
	for {
		dotGit := filepath.Join(cur, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				if homeClean != "" && cur == homeClean {
					return ""
				}
				return cur
			}
			raw, rErr := os.ReadFile(dotGit)
			if rErr != nil {
				return ""
			}
			gitDir := parseGitfileTarget(string(raw))
			if gitDir == "" {
				return ""
			}
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Clean(filepath.Join(cur, gitDir))
			}
			commonDir := gitDir
			if cdRaw, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
				cd := trimGitPointerValue(string(cdRaw))
				if cd != "" {
					if !filepath.IsAbs(cd) {
						commonDir = filepath.Clean(filepath.Join(gitDir, cd))
					} else {
						commonDir = filepath.Clean(cd)
					}
				}
			}
			if filepath.Base(commonDir) == ".git" {
				root := filepath.Dir(commonDir)
				if homeClean != "" && filepath.Clean(root) == homeClean {
					return ""
				}
				return root
			}
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// parseGitfileTarget extracts the `gitdir:` target from a linked worktree `.git` pointer
// without stripping Unicode whitespace characters (such as U+00A0 or U+3000) that may be
// part of directory names (#44860).
func parseGitfileTarget(raw string) string {
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		t := strings.TrimLeft(strings.TrimRight(ln, "\r"), " \t")
		const prefix = "gitdir:"
		if len(t) >= len(prefix) && strings.EqualFold(t[:len(prefix)], prefix) {
			return strings.TrimLeft(t[len(prefix):], " \t")
		}
	}
	return ""
}

func trimGitPointerValue(raw string) string {
	line := strings.ReplaceAll(raw, "\r\n", "\n")
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	return strings.Trim(strings.TrimRight(line, "\r"), " \t")
}

// StripJSONC strips a UTF-8 BOM, // line comments, /* */ block comments, and trailing commas
// before } or ] while preserving string literals.
func StripJSONC(raw []byte) []byte {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	noComments := make([]byte, 0, len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(raw) {
			if raw[i+1] == '/' {
				i += 2
				for i < len(raw) && raw[i] != '\n' {
					i++
				}
				if i < len(raw) {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if raw[i+1] == '*' {
				i += 2
				for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		noComments = append(noComments, c)
	}
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// UnmarshalLenientJSON unmarshals JSON or JSONC (comments + trailing commas) into v.
func UnmarshalLenientJSON(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err == nil {
		return nil
	}
	return json.Unmarshal(StripJSONC(raw), v)
}
