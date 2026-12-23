package projectsetup

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Run is how a hook is started: a program with its arguments, or a script for
// a shell. An empty Shell means there is none.
type Run struct {
	Command []string
	Shell   string
}

// command is what the hook runs on this computer. Codex lets a project name
// another command for Windows.
func (h Hook) command() string {
	if runtime.GOOS == "windows" {
		for _, field := range []string{"commandWindows", "command_windows"} {
			if own := text(h.Handler, field); own != "" {
				return own
			}
		}
	}
	return text(h.Handler, "command")
}

// Start tells how engine starts the hook on this computer.
func (p Project) Start(engine string, h Hook) Run {
	if engine != agentproto.EngineClaude {
		return Run{Command: []string{h.command()}, Shell: kongproto.RemoteExecDefaultShell}
	}
	command := text(h.Handler, "command")
	if args, ok := h.Handler["args"].([]any); ok && args != nil {
		return Run{Command: append([]string{p.fill(command)}, p.fillAll(texts(h.Handler, "args"))...)}
	}
	shell := "/bin/sh"
	if runtime.GOOS == "windows" {
		shell = GitBash(p.Env)
	}
	if shell == "" || text(h.Handler, "shell") == "powershell" {
		shell = "pwsh"
		if runtime.GOOS == "windows" {
			shell = "powershell"
		}
	}
	return Run{Command: []string{command}, Shell: shell}
}

// fill puts the project's folder into a program or argument, which no shell
// does when the hook is started without one.
func (p Project) fill(s string) string {
	return strings.NewReplacer("${CLAUDE_PROJECT_DIR}", p.Root, "$CLAUDE_PROJECT_DIR", p.Root).Replace(s)
}

func (p Project) fillAll(all []string) []string {
	for i := range all {
		all[i] = p.fill(all[i])
	}
	return all
}

// GitBash is the Bash that comes with Git for Windows, or "" without one.
// Claude Code runs commands with it there.
func GitBash(env []string) string {
	p := Project{Env: env}
	places := []string{p.env("CLAUDE_CODE_GIT_BASH_PATH")}
	for _, dir := range filepath.SplitList(p.env("PATH")) {
		if _, err := os.Stat(filepath.Join(dir, "git.exe")); err == nil {
			places = append(places, filepath.Join(dir, "..", "bin", "bash.exe"), filepath.Join(dir, "..", "..", "bin", "bash.exe"))
		}
	}
	for _, name := range []string{"ProgramFiles", "LocalAppData"} {
		if dir := p.env(name); dir != "" {
			places = append(places, filepath.Join(dir, "Git", "bin", "bash.exe"), filepath.Join(dir, "Programs", "Git", "bin", "bash.exe"))
		}
	}
	for _, place := range places {
		if info, err := os.Stat(place); place != "" && err == nil && !info.IsDir() {
			return filepath.Clean(place)
		}
	}
	return ""
}

// Address is where an http hook sends its input, with the headers. Only the
// variables the hook names are filled in.
func (p Project) Address(h Hook) (url string, headers map[string]string) {
	allowed := texts(h.Handler, "allowedEnvVars")
	headers = textMap(h.Handler, "headers")
	for name, value := range headers {
		headers[name] = os.Expand(value, func(variable string) string {
			if slices.Contains(allowed, variable) {
				return p.env(variable)
			}
			return ""
		})
	}
	return text(h.Handler, "url"), headers
}

// Seconds is the time limit of the hook, or otherwise.
func (h Hook) Seconds(otherwise float64) float64 {
	if n, ok := h.Handler["timeout"].(float64); ok && n > 0 {
		return n
	}
	return otherwise
}

// HTTP tells that the hook calls an address.
func (h Hook) HTTP() bool { return h.kind() == "http" }
