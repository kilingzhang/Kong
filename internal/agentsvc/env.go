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
	if shellProbe != nil {
		if shellPath := getenv("SHELL"); shellPath != "" {
			if probed := shellProbe(ctx, shellPath); probed != "" {
				candidates = append(candidates, splitPathList(probed)...)
			}
		} else if probed := shellProbe(ctx, "/bin/zsh"); probed != "" {
			candidates = append(candidates, splitPathList(probed)...)
		}
	}

	candidates = append(candidates, splitPathList(getenv("PATH"))...)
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

	mergedPath := strings.Join(dedupeStrings(candidates), string(os.PathListSeparator))
	env := replaceOrSetEnv(environ(), "PATH", mergedPath)
	return mergedPath, env
}

func prependPathToEnv(baseEnv []string, dirs ...string) []string {
	var currentPath string
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "PATH=") {
			currentPath = strings.TrimPrefix(kv, "PATH=")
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

func findBinaryInPath(pathList, binary string) (string, error) {
	for _, dir := range splitPathList(pathList) {
		cand := filepath.Join(dir, binary)
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode()&0o111 == 0 {
			continue
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		return filepath.Clean(abs), nil
	}
	return "", fmt.Errorf("%w: %s", errors.New("codex CLI binary not found in PATH"), binary)
}

func splitPathList(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, string(os.PathListSeparator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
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
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func replaceOrSetEnv(base []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}
