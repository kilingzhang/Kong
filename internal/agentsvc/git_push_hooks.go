//go:build !ios && !android

package agentsvc

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// DetectGitPushRepoHooks inspects command for a non-dry-run `git push` (without `--no-verify`)
// and returns sorted, deduplicated repository hook labels active under cwd (#42535).
func DetectGitPushRepoHooks(cwd, command string) []string {
	cmd := strings.TrimSpace(command)
	if strings.TrimSpace(cwd) == "" || cmd == "" || !commandInvokesGitPush(cmd) {
		return nil
	}
	gitDir, worktreeRoot := resolveGitCommonAndWorktreeDir(cwd)
	if gitDir == "" && worktreeRoot == "" {
		return nil
	}
	var found []string
	seen := make(map[string]bool)
	add := func(label string) {
		if label != "" && !seen[label] {
			seen[label] = true
			found = append(found, label)
		}
	}

	if gitDir != "" {
		if hooksDir := resolveGitHooksDir(cwd, worktreeRoot, gitDir); hooksDir != "" {
			if isExecutableHookFile(filepath.Join(hooksDir, "pre-push")) {
				add("pre-push")
			}
		}
	}
	if worktreeRoot != "" {
		if isRegularNonDirFile(filepath.Join(worktreeRoot, ".husky", "pre-push")) {
			add(".husky/pre-push")
		}
		for _, name := range []string{"lefthook.yml", ".lefthook.yml", "lefthook-local.yml"} {
			if raw, err := os.ReadFile(filepath.Join(worktreeRoot, name)); err == nil && lefthookDefinesPrePush(string(raw)) {
				add("lefthook (pre-push)")
				break
			}
		}
		if raw, err := os.ReadFile(filepath.Join(worktreeRoot, ".pre-commit-config.yaml")); err == nil && strings.Contains(string(raw), "pre-push") {
			add("pre-commit (pre-push)")
		}
	}
	slices.Sort(found)
	return found
}

func lefthookDefinesPrePush(text string) bool {
	for _, ln := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "pre-push:") {
			return true
		}
	}
	return false
}

func isRegularNonDirFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isExecutableHookFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return false
	}
	return true
}

func commandInvokesGitPush(cmd string) bool {
	tokens := strings.Fields(cmd)
	for i := 0; i < len(tokens); i++ {
		tok := strings.Trim(tokens[i], "\"'")
		base := strings.ToLower(filepath.Base(tok))
		if base != "git" && base != "git.exe" {
			continue
		}
		subIdx := i + 1
		for subIdx < len(tokens) && strings.HasPrefix(tokens[subIdx], "-") {
			flag := tokens[subIdx]
			if flag == "-C" || flag == "-c" || flag == "--git-dir" || flag == "--work-tree" {
				subIdx += 2
			} else {
				subIdx++
			}
		}
		if subIdx >= len(tokens) || tokens[subIdx] != "push" {
			continue
		}
		noVerify := false
		for j := subIdx + 1; j < len(tokens); j++ {
			arg := tokens[j]
			if arg == "&&" || arg == "||" || arg == ";" || arg == "|" {
				break
			}
			if arg == "--no-verify" || arg == "-n" || arg == "--dry-run" {
				noVerify = true
				break
			}
		}
		if !noVerify {
			return true
		}
	}
	return false
}

func resolveGitCommonAndWorktreeDir(cwd string) (gitDir, worktreeRoot string) {
	dir := filepath.Clean(strings.TrimSpace(cwd))
	for dir != "" && dir != filepath.Dir(dir) {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return dotGit, dir
			}
			raw, rErr := os.ReadFile(dotGit)
			if rErr == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(line, "gitdir:") {
					target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if !filepath.IsAbs(target) {
						target = filepath.Join(dir, target)
					}
					target = filepath.Clean(target)
					if commonRaw, cErr := os.ReadFile(filepath.Join(target, "commondir")); cErr == nil {
						rel := strings.TrimSpace(string(commonRaw))
						if rel != "" {
							if !filepath.IsAbs(rel) {
								return filepath.Clean(filepath.Join(target, rel)), dir
							}
							return filepath.Clean(rel), dir
						}
					}
					return target, dir
				}
			}
		}
		dir = filepath.Dir(dir)
	}
	return "", ""
}

func resolveGitHooksDir(cwd, worktreeRoot, gitDir string) string {
	cfgPath := filepath.Join(gitDir, "config")
	if raw, err := os.ReadFile(cfgPath); err == nil {
		inCore := false
		for _, ln := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(ln)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				inCore = strings.EqualFold(trimmed, "[core]")
				continue
			}
			if !inCore {
				continue
			}
			k, v, ok := strings.Cut(trimmed, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "hooksPath") {
				hp := strings.Trim(strings.TrimSpace(v), "\"'")
				if hp != "" {
					if !filepath.IsAbs(hp) {
						base := worktreeRoot
						if base == "" {
							base = cwd
						}
						return filepath.Clean(filepath.Join(base, hp))
					}
					return filepath.Clean(hp)
				}
			}
		}
	}
	return filepath.Join(gitDir, "hooks")
}
