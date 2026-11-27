//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// StripJSONC strips UTF-8 BOM, // line comments, /* */ block comments, and trailing commas before } or ]
// while preserving string literals.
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

// StringifySettingsScalar converts JSON scalar values to strings for env maps.
func StringifySettingsScalar(v any) (string, bool) {
	switch tv := v.(type) {
	case string:
		return tv, true
	case bool:
		return strconv.FormatBool(tv), true
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case json.Number:
		return tv.String(), true
	default:
		return "", false
	}
}

// ClaudeMainCheckoutRoot walks up from cwd to find the git repository root and, when cwd is a linked
// git worktree (`.git` is a file containing `gitdir: ...`), resolves the main checkout root via `commondir`.
func ClaudeMainCheckoutRoot(cwd string) string {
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
			gitDir := ""
			for _, ln := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
				t := strings.TrimSpace(ln)
				const prefix = "gitdir:"
				if len(t) >= len(prefix) && strings.EqualFold(t[:len(prefix)], prefix) {
					gitDir = strings.TrimSpace(t[len(prefix):])
					break
				}
			}
			if gitDir == "" {
				return ""
			}
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Clean(filepath.Join(cur, gitDir))
			}
			commonDir := gitDir
			if cdRaw, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
				cd := strings.TrimSpace(string(cdRaw))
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

// ClaudeManagedDirectories returns platform-specific Claude Code enterprise managed settings directories.
func ClaudeManagedDirectories() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		var dirs []string
		pd := os.Getenv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		dirs = append(dirs, filepath.Join(pd, "ClaudeCode"))
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		pfDir := filepath.Join(pf, "ClaudeCode")
		if !strings.EqualFold(pfDir, dirs[0]) {
			dirs = append(dirs, pfDir)
		}
		return dirs
	default:
		return []string{"/etc/claude-code"}
	}
}

// ClaudeSettingsFiles returns the ordered list of Claude settings JSON/JSONC paths for configDir and cwd.
func ClaudeSettingsFiles(configDir, cwd string) []string {
	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		clean := filepath.Clean(p)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		paths = append(paths, clean)
	}
	if dir := strings.TrimSpace(configDir); dir != "" {
		addPath(filepath.Join(dir, "settings.json"))
		addPath(filepath.Join(dir, "remote-settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		addPath(filepath.Join(c, ".claude", "settings.json"))
		addPath(filepath.Join(c, ".claude", "settings.local.json"))
		if mainRoot := ClaudeMainCheckoutRoot(c); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(c) {
			addPath(filepath.Join(mainRoot, ".claude", "settings.local.json"))
		}
	}
	for _, managedDir := range ClaudeManagedDirectories() {
		addPath(filepath.Join(managedDir, "managed-settings.json"))
		if dropIns, err := os.ReadDir(filepath.Join(managedDir, "managed-settings.d")); err == nil {
			var names []string
			for _, e := range dropIns {
				n := e.Name()
				if !e.IsDir() && strings.HasSuffix(n, ".json") && !strings.HasPrefix(n, ".") {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				addPath(filepath.Join(managedDir, "managed-settings.d", n))
			}
		}
	}
	return paths
}

// ClaudeModelSettingsFingerprint computes a deterministic fingerprint of model-routing-sensitive settings
// (`availableModels`, `modelOverrides`, and ANTHROPIC_*/CLAUDE_CODE_USE_*/AWS_*/CLOUD_ML_*/VERTEX_* env vars)
// across the Claude settings hierarchy plus optional launch-arg settings.
func ClaudeModelSettingsFingerprint(configDir, cwd string, launchSettings ...map[string]any) string {
	type snapshot struct {
		AvailableModels any               `json:"availableModels,omitempty"`
		ModelOverrides  any               `json:"modelOverrides,omitempty"`
		Env             map[string]string `json:"env,omitempty"`
	}
	snap := snapshot{Env: make(map[string]string)}
	applyDoc := func(doc map[string]any) {
		if doc == nil {
			return
		}
		if v, ok := doc["availableModels"]; ok {
			snap.AvailableModels = v
		}
		if v, ok := doc["modelOverrides"]; ok {
			snap.ModelOverrides = v
		}
		if envObj, ok := doc["env"].(map[string]any); ok {
			for k, rv := range envObj {
				ku := strings.ToUpper(strings.TrimSpace(k))
				if strings.HasPrefix(ku, "ANTHROPIC_") ||
					strings.HasPrefix(ku, "CLAUDE_CODE_USE_") ||
					strings.HasPrefix(ku, "AWS_") ||
					strings.HasPrefix(ku, "CLOUD_ML_") ||
					strings.HasPrefix(ku, "VERTEX_") {
					if s, okS := StringifySettingsScalar(rv); okS {
						snap.Env[ku] = s
					}
				}
			}
		}
	}
	for _, p := range ClaudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if UnmarshalLenientJSON(raw, &doc) == nil {
			applyDoc(doc)
		}
	}
	for _, ls := range launchSettings {
		applyDoc(ls)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
