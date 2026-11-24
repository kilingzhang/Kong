//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	pathProbePrefix = "__KONG_PATH__="
	pathProbeSuffix = "__END__"
)

// ResolveEnvironment discovers a usable PATH (including login-shell tools and
// Homebrew paths under launchd) and locates the codex CLI binary.
func ResolveEnvironment(ctx context.Context) (codexPath string, env []string, err error) {
	return resolveEnvironmentWith(ctx, os.Getenv, os.Environ, os.UserHomeDir, probeShellPath)
}

func resolveEnvironmentWith(
	ctx context.Context,
	getenv func(string) string,
	environ func() []string,
	homeDirFn func() (string, error),
	shellProbe func(context.Context, string) string,
) (string, []string, error) {
	mergedPath, env := buildMergedPathEnv(ctx, getenv, environ, homeDirFn, shellProbe)
	codexPath, err := findBinaryInPath(mergedPath, "codex")
	if err != nil {
		return "", env, err
	}
	return codexPath, env, nil
}

func buildMergedPathEnv(
	ctx context.Context,
	getenv func(string) string,
	environ func() []string,
	homeDirFn func() (string, error),
	shellProbe func(context.Context, string) string,
) (string, []string) {
	home, _ := homeDirFn()
	var candidates []string
	if runtime.GOOS != "windows" && shellProbe != nil {
		if shellPath := getenv("SHELL"); shellPath != "" {
			if probed := shellProbe(ctx, shellPath); probed != "" {
				candidates = append(candidates, splitPathList(probed)...)
			}
		} else if probed := shellProbe(ctx, "/bin/zsh"); probed != "" {
			candidates = append(candidates, splitPathList(probed)...)
		}
	}

	pathVal := getenv("PATH")
	if pathVal == "" && runtime.GOOS == "windows" {
		pathVal = getenv("Path")
	}
	candidates = append(candidates, splitPathList(pathVal)...)
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(getenv("APPDATA")); appData != "" {
			candidates = append(candidates, filepath.Join(appData, "npm"))
		}
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			candidates = append(candidates,
				filepath.Join(localAppData, "pnpm"),
				filepath.Join(localAppData, "Volta", "bin"),
				filepath.Join(localAppData, "mise", "shims"),
				filepath.Join(localAppData, "Programs", "Git", "cmd"),
				filepath.Join(localAppData, "Programs", "nodejs"),
			)
		}
		if progFiles := strings.TrimSpace(getenv("ProgramFiles")); progFiles != "" {
			candidates = append(candidates,
				filepath.Join(progFiles, "nodejs"),
				filepath.Join(progFiles, "Git", "cmd"),
				filepath.Join(progFiles, "Git", "bin"),
			)
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".opencode", "bin"),
				filepath.Join(home, ".grok", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".cargo", "bin"),
				filepath.Join(home, "scoop", "shims"),
				filepath.Join(home, "AppData", "Roaming", "npm"),
				filepath.Join(home, "AppData", "Local", "pnpm"),
			)
		}
	} else {
		candidates = append(candidates,
			"/opt/homebrew/bin",
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
		)
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".opencode", "bin"),
				filepath.Join(home, ".grok", "bin"),
				filepath.Join(home, ".npm-global", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".vite-plus", "bin"),
				filepath.Join(home, ".local", "share", "vite-plus", "bin"),
				filepath.Join(home, ".local", "share", "pnpm"),
				filepath.Join(home, "Library", "pnpm"),
				filepath.Join(home, ".local", "share", "mise", "shims"),
			)
		}
	}

	mergedPath := strings.Join(dedupeStrings(candidates), string(os.PathListSeparator))
	env := replaceOrSetEnv(environ(), "PATH", mergedPath)
	return mergedPath, env
}

func prependPathToEnv(baseEnv []string, dirs ...string) []string {
	var currentPath string
	for _, kv := range baseEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && envKeyEquals(k, "PATH") {
			currentPath = v
			break
		}
	}
	var merged []string
	for _, d := range dirs {
		if strings.TrimSpace(d) != "" {
			merged = append(merged, d)
		}
	}
	merged = append(merged, splitPathList(currentPath)...)
	return replaceOrSetEnv(baseEnv, "PATH", strings.Join(dedupeStrings(merged), string(os.PathListSeparator)))
}

func probeShellPath(ctx context.Context, shellPath string) string {
	base := filepath.Base(shellPath)
	var cmdStr string
	switch base {
	case "fish":
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" (string join ":" $PATH)`
	case "zsh", "bash", "sh", "ksh":
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" "$PATH"`
	default:
		shellPath = "/bin/zsh"
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" "$PATH"`
	}

	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, shellPath, "-ilc", cmdStr)
	hideCmdWindow(cmd)
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return ""
	}
	raw := out.String()
	start := strings.Index(raw, pathProbePrefix)
	if start < 0 {
		return ""
	}
	rest := raw[start+len(pathProbePrefix):]
	end := strings.Index(rest, pathProbeSuffix)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func binaryCandidateNames(binary string) []string {
	if runtime.GOOS != "windows" {
		return []string{binary}
	}
	lower := strings.ToLower(binary)
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".com") {
		base := binary[:len(binary)-4]
		if strings.HasSuffix(lower, ".exe") {
			// Also accept npm/pnpm/scoop .cmd/.bat shims when searching for a CLI on Windows.
			return []string{binary, base + ".cmd", base + ".bat", base + ".com"}
		}
		return []string{binary}
	}
	return []string{binary + ".exe", binary + ".cmd", binary + ".bat", binary + ".com", binary}
}

func findBinaryInPath(pathList, binary string) (string, error) {
	names := binaryCandidateNames(binary)
	for _, dir := range splitPathList(pathList) {
		for _, name := range names {
			cand := filepath.Join(dir, name)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			abs, err := filepath.Abs(cand)
			if err != nil {
				continue
			}
			return filepath.Clean(abs), nil
		}
	}
	return "", fmt.Errorf("%w: %s", errors.New("codex CLI binary not found in PATH"), binary)
}

func envKeyEquals(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// PathHasRelativeOrEmptyEntry reports whether a POSIX PATH string contains an empty or relative
// directory entry (which would make bare executable names resolve relative to cwd; T3 Code #41393).
func PathHasRelativeOrEmptyEntry(raw string) bool {
	if runtime.GOOS == "windows" || raw == "" {
		return false
	}
	for _, entry := range strings.Split(raw, string(os.PathListSeparator)) {
		if entry == "" || !filepath.IsAbs(entry) {
			return true
		}
	}
	return false
}

func splitPathList(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, string(os.PathListSeparator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if runtime.GOOS != "windows" && !filepath.IsAbs(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		clean := filepath.Clean(item)
		if clean == "." || clean == "" {
			continue
		}
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func replaceOrSetEnv(base []string, key, value string) []string {
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && envKeyEquals(k, key) {
			if !replaced {
				out = append(out, k+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}
