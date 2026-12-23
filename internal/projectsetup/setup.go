// Package projectsetup reads what a project asks of the agent that works in it:
// hooks, tool servers, permissions, and rules in folders above it. It is used
// when the agent runs on another computer than the project
// (docs/specs/chat-home.md, section 6). Everything else a project says, such as
// its rules, skills and commands, the agent reads by itself from the folder.
package projectsetup

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Project is a checkout of a project on this computer.
type Project struct {
	Root string
	Home string
	// Env is the environment its programs start with.
	Env []string
}

func (p Project) env(name string) string {
	if name == "" {
		return ""
	}
	if name == "CLAUDE_PROJECT_DIR" {
		return p.Root
	}
	for i := len(p.Env) - 1; i >= 0; i-- {
		key, value, _ := strings.Cut(p.Env[i], "=")
		if key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func (p Project) file(rel string) string { return filepath.Join(p.Root, filepath.FromSlash(rel)) }

// Setup is what the project asks of one kind of agent.
type Setup struct {
	Hooks    []Hook
	HooksOff bool
	Servers  []Server
	// Env is set for every program of the project.
	Env map[string]string
	// Settings are the project's other settings that start nothing, for the
	// agent to use as they are. One whose order matters is a json.RawMessage.
	Settings map[string]any
	// Trusted tells that the user lets Pi use what the project brings.
	Trusted bool
}

// Hook finds a hook by its name.
func (s Setup) Hook(id string) (Hook, bool) {
	at := slices.IndexFunc(s.Hooks, func(h Hook) bool { return h.ID() == id })
	if at < 0 || s.HooksOff {
		return Hook{}, false
	}
	return s.Hooks[at], true
}

// Server finds a tool server by its name.
func (s Setup) Server(name string) (Server, bool) {
	at := slices.IndexFunc(s.Servers, func(one Server) bool { return one.Name == name })
	if at < 0 {
		return Server{}, false
	}
	return s.Servers[at], true
}

// Wire is the setup as the chat's computer sees it.
func (s Setup) Wire() kongproto.ProjectSetup {
	out := kongproto.ProjectSetup{HooksOff: s.HooksOff, Env: s.Env, Trusted: s.Trusted}
	for key, value := range s.Settings {
		if raw, err := json.Marshal(value); err == nil {
			if out.Settings == nil {
				out.Settings = make(map[string]json.RawMessage)
			}
			out.Settings[key] = raw
		}
	}
	if !s.HooksOff {
		for _, h := range s.Hooks {
			out.Hooks = append(out.Hooks, h.Wire())
		}
	}
	for _, one := range s.Servers {
		out.Servers = append(out.Servers, one.Wire())
	}
	return out
}

// Read reads what the project asks of engine. Cursor, Grok and Kimi start a
// project's programs only after the user trusted the folder in the agent's own
// app, which Kong cannot know, so nothing is started for them.
func (p Project) Read(engine string) Setup {
	switch engine {
	case agentproto.EngineClaude:
		return p.claude()
	case agentproto.EngineCodex:
		return p.codex()
	case agentproto.EngineOpenCode:
		return p.openCode()
	case agentproto.EngineAntigravity:
		all, _ := readJSON(p.file(".agents/mcp_config.json"))["mcpServers"].(map[string]any)
		return Setup{Servers: servers(all, p.antigravityServer)}
	case agentproto.EnginePi:
		return p.pi()
	}
	return Setup{}
}

// claudeSettings are the settings of a Claude Code project that start nothing.
var claudeSettings = []string{
	"attribution", "claudeMdExcludes", "includeCoAuthoredBy", "language", "outputStyle", "skillOverrides",
}

func (p Project) claude() Setup {
	var out Setup
	var off []string
	permissions := make(map[string]any)
	out.Settings = make(map[string]any)
	for _, name := range []string{".claude/settings.json", ".claude/settings.local.json"} {
		file := readJSON(p.file(name))
		out.Hooks = append(out.Hooks, HooksIn(file["hooks"])...)
		if on, set := file["disableAllHooks"].(bool); set {
			out.HooksOff = on
		}
		off = append(off, texts(file, "disabledMcpjsonServers")...)
		for key, value := range textMap(file, "env") {
			if out.Env == nil {
				out.Env = make(map[string]string)
			}
			out.Env[key] = value
		}
		for _, key := range claudeSettings {
			if value, ok := file[key]; ok {
				out.Settings[key] = value
			}
		}
		rules, _ := file["permissions"].(map[string]any)
		for _, list := range []string{"allow", "ask", "deny"} {
			if add := texts(rules, list); len(add) > 0 {
				before, _ := permissions[list].([]string)
				permissions[list] = append(before, add...)
			}
		}
	}
	if len(permissions) > 0 {
		out.Settings["permissions"] = permissions
	}

	// Servers the user added for this project only win over those in the
	// project's own file.
	own := p.claudeOwnProject()
	off = append(off, texts(own, "disabledMcpjsonServers")...)
	off = append(off, texts(own, "disabledMcpServers")...)
	all := make(map[string]any)
	for _, from := range []any{readJSON(p.file(".mcp.json"))["mcpServers"], own["mcpServers"]} {
		if some, ok := from.(map[string]any); ok {
			maps.Copy(all, some)
		}
	}
	for _, name := range off {
		delete(all, name)
	}
	out.Servers = servers(all, p.claudeServer)
	return out
}

// claudeOwnProject is what Claude Code keeps for this project in the user's
// home folder.
func (p Project) claudeOwnProject() map[string]any {
	folder := p.env("CLAUDE_CONFIG_DIR")
	if folder == "" {
		folder = p.Home
	}
	projects, _ := readJSON(filepath.Join(folder, ".claude.json"))["projects"].(map[string]any)
	for _, root := range []string{p.Root, mainCheckout(p.Root)} {
		for key, value := range projects {
			if root != "" && samePath(key, root) {
				found, _ := value.(map[string]any)
				return found
			}
		}
	}
	return nil
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(filepath.FromSlash(a)), filepath.Clean(b)
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// mainCheckout is the checkout a Git worktree belongs to.
func mainCheckout(root string) string {
	pointer, ok := strings.CutPrefix(strings.TrimSpace(string(readFile(filepath.Join(root, ".git")))), "gitdir:")
	if !ok {
		return ""
	}
	dir := filepath.Clean(strings.TrimSpace(pointer))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	if worktrees := filepath.Dir(dir); filepath.Base(worktrees) == "worktrees" {
		return filepath.Dir(filepath.Dir(worktrees))
	}
	return ""
}

// codexSettings are the settings of a Codex project that start nothing.
var codexSettings = []string{"project_doc_fallback_filenames", "project_doc_max_bytes", "tools", "web_search"}

func (p Project) codex() Setup {
	var out Setup
	out.Settings = make(map[string]any)
	all := make(map[string]any)
	for _, folder := range p.fromRepository() {
		file := readTOML(filepath.Join(folder, ".codex", "config.toml"))
		if some, ok := file["mcp_servers"].(map[string]any); ok {
			maps.Copy(all, some)
		}
		for _, key := range codexSettings {
			if value, ok := file[key]; ok {
				out.Settings[key] = value
			}
		}
		out.Hooks = append(out.Hooks, HooksIn(readJSON(filepath.Join(folder, ".codex", "hooks.json"))["hooks"])...)
		out.Hooks = append(out.Hooks, HooksIn(file["hooks"])...)
	}
	out.Servers = servers(all, p.codexServer)
	return out
}

// fromRepository are the folders from the root of the repository down to the
// project.
func (p Project) fromRepository() []string {
	folders := []string{p.Root}
	for dir := p.Root; ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			slices.Reverse(folders)
			return folders
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return []string{p.Root}
		}
		dir = parent
		folders = append(folders, dir)
	}
}

// openCodeSettings are the settings of an OpenCode project that start nothing.
var openCodeSettings = []string{
	"agent", "agents", "command", "commands", "default_agent", "instructions", "mode", "permission", "permissions", "tools",
}

func (p Project) openCode() Setup {
	out := Setup{Settings: make(map[string]any)}
	all := make(map[string]any)
	for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"} {
		file := readJSON(p.file(name))
		some, _ := file["mcp"].(map[string]any)
		if grouped, ok := some["servers"].(map[string]any); ok && grouped["type"] == nil {
			some = grouped
		}
		maps.Copy(all, some)
		var written map[string]json.RawMessage
		_ = json.Unmarshal(standardJSON(p.file(name)), &written)
		for _, key := range openCodeSettings {
			if value, ok := written[key]; ok {
				before, _ := out.Settings[key].(json.RawMessage)
				out.Settings[key] = joined(before, value)
			}
		}
	}
	out.Servers = servers(all, p.openCodeServer)
	return out
}
