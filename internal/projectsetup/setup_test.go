package projectsetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// project writes files below a new checkout and returns it.
func project(t *testing.T, files map[string]string) Project {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "work", "shop")
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if rest, ok := strings.CutPrefix(name, "~/"); ok {
			file = filepath.Join(base, "home", filepath.FromSlash(rest))
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		content = strings.ReplaceAll(content, "$ROOT", filepath.ToSlash(root))
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return Project{Root: root, Home: filepath.Join(base, "home"), Env: []string{"TOKEN=secret"}}
}

func names(servers []Server) []string {
	var out []string
	for _, s := range servers {
		out = append(out, s.Name)
	}
	return out
}

func TestClaudeProject(t *testing.T) {
	p := project(t, map[string]string{
		".claude/settings.json": `{
			// The team's settings.
			"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./check.sh", "timeout": 5}]}],
				"Stop": [{"hooks": [{"type": "prompt", "prompt": "Done?"}]}]},
			"env": {"STAGE": "dev"}, "apiKeyHelper": "./key.sh", "statusLine": {"type": "command", "command": "./line.sh"},
			"language": "french", "permissions": {"deny": ["Read(./.env)"], "defaultMode": "bypassPermissions"}
		}`,
		".claude/settings.local.json": `{"permissions": {"allow": ["Bash(npm test)"], "deny": ["Bash(git push *)"]}, "disabledMcpjsonServers": ["off"]}`,
		".mcp.json": `{"mcpServers": {
			"db": {"command": "node", "args": ["${CLAUDE_PROJECT_DIR}/db.js", "${PORT:-5432}"], "env": {"T": "${TOKEN}"}, "timeout": 9},
			"docs": {"type": "http", "url": "https://docs.example.com/mcp", "headers": {"Authorization": "Bearer ${TOKEN}"}},
			"dev": {"type": "http", "url": "http://localhost:3000/mcp"},
			"off": {"command": "never"}}}`,
		"~/.claude.json": `{"projects": {"$ROOT": {"mcpServers": {"mine": {"command": "mine"}}}, "/else": {"mcpServers": {"other": {"command": "x"}}}}}`,
	})
	got := p.Read(agentproto.EngineClaude)

	if want := []string{"db", "dev", "docs", "mine"}; !slices.Equal(names(got.Servers), want) {
		t.Fatalf("servers = %v, want %v", names(got.Servers), want)
	}
	db, _ := got.Server("db")
	if want := []string{"node", p.Root + "/db.js", "5432"}; !slices.Equal(db.Command, want) || db.Env["T"] != "secret" || db.Dir != p.Root {
		t.Fatalf("db = %+v", db)
	}
	if !reflect.DeepEqual(got.Env, map[string]string{"STAGE": "dev"}) {
		t.Fatalf("env = %v", got.Env)
	}

	wire := got.Wire()
	if len(wire.Hooks) != 2 || !wire.Hooks[0].Program || wire.Hooks[1].Program {
		t.Fatalf("hooks = %+v", wire.Hooks)
	}
	// What a hook starts stays here, and how the agent treats it goes along.
	if _, there := wire.Hooks[0].Handler["command"]; there || wire.Hooks[0].Handler["timeout"] != 5.0 {
		t.Fatalf("the hook goes out as %v", wire.Hooks[0].Handler)
	}
	if wire.Hooks[0].Shows != "./check.sh" || wire.Hooks[1].Shows != "" {
		t.Fatalf("the user reads %q and %q", wire.Hooks[0].Shows, wire.Hooks[1].Shows)
	}
	if h, ok := got.Hook(wire.Hooks[0].ID); !ok || h.Handler["command"] != "./check.sh" {
		t.Fatalf("the hook is not found again: %v %v", h, ok)
	}
	for _, s := range wire.Servers {
		if direct := s.Name == "docs"; direct != (s.URL != "") {
			t.Fatalf("server %q goes out as %+v", s.Name, s)
		}
	}

	// Only what starts nothing is passed on, and never a mode.
	if len(wire.Settings) != 2 || string(wire.Settings["language"]) != `"french"` ||
		string(wire.Settings["permissions"]) != `{"allow":["Bash(npm test)"],"deny":["Read(./.env)","Bash(git push *)"]}` {
		t.Fatalf("settings = %s", wire.Settings)
	}
}

func TestHooksTurnedOff(t *testing.T) {
	p := project(t, map[string]string{
		".claude/settings.json":       `{"hooks": {"Stop": [{"hooks": [{"command": "a"}]}]}}`,
		".claude/settings.local.json": `{"disableAllHooks": true}`,
	})
	got := p.Read(agentproto.EngineClaude)
	if len(got.Hooks) != 1 || len(got.Wire().Hooks) != 0 || !got.Wire().HooksOff {
		t.Fatalf("hooks that are off go out: %+v", got.Wire())
	}
	if _, ok := got.Hook(got.Hooks[0].ID()); ok {
		t.Fatal("a hook that is off can be run")
	}
}

func TestCodexProjectInsideARepository(t *testing.T) {
	p := project(t, map[string]string{
		"../.git/HEAD":           "ref: refs/heads/main",
		"../.codex/config.toml":  "[mcp_servers.shared]\ncommand = \"shared\"\n[mcp_servers.both]\ncommand = \"above\"\n",
		"../AGENTS.md":           "Above.",
		"../AGENTS.override.md":  "Above, instead.",
		"AGENTS.md":              "Here.",
		".codex/config.toml":     "model = \"x\"\nweb_search = \"live\"\nnotify = [\"beep\"]\n[mcp_servers.both]\ncommand = \"here\"\nbearer_token_env_var = \"TOKEN\"\ntool_timeout_sec = 7\n[mcp_servers.off]\ncommand = \"x\"\nenabled = false\n[[hooks.PostToolUse]]\nmatcher = \"Bash\"\n[[hooks.PostToolUse.hooks]]\ntype = \"command\"\ncommand = \"lint\"\n",
		".codex/hooks.json":      `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "hello"}]}]}}`,
		"packages/api/AGENTS.md": "Deeper, which the agent finds by itself.",
	})
	got := p.Read(agentproto.EngineCodex)
	if want := []string{"both", "shared"}; !slices.Equal(names(got.Servers), want) {
		t.Fatalf("servers = %v, want %v", names(got.Servers), want)
	}
	both, _ := got.Server("both")
	if both.Command[0] != "here" || both.Headers["Authorization"] != "Bearer secret" || !reflect.DeepEqual(both.Options, map[string]any{"tool_timeout_sec": 7.0}) {
		t.Fatalf("both = %+v", both)
	}
	if len(got.Hooks) != 2 || got.Hooks[0].Event != "SessionStart" || got.Hooks[1].Matcher != "Bash" {
		t.Fatalf("hooks = %+v", got.Hooks)
	}
	if !reflect.DeepEqual(got.Settings, map[string]any{"web_search": "live"}) {
		t.Fatalf("settings = %v", got.Settings)
	}
	rules := p.Rules(agentproto.EngineCodex)
	if !strings.HasSuffix(rules, "Above, instead.") || strings.Contains(rules, "Here.") {
		t.Fatalf("rules = %q", rules)
	}
}

func TestOpenCodeAndAntigravityProjects(t *testing.T) {
	p := project(t, map[string]string{
		"opencode.jsonc": `{"mcp": {"a": {"type": "local", "command": ["bun", "{env:TOKEN}"]}, "b": {"type": "local", "command": ["b"], "enabled": false}},
			"plugin": ["x"], "formatter": {"p": {"command": ["p"]}}, "instructions": ["RULES.md"],
			"permission": {"bash": {"rm *": "deny", "*": "ask"}}}`,
		".opencode/opencode.json": `{"mcp": {"servers": {"c": {"type": "remote", "url": "https://c.example.com"}}}, "permission": {"edit": "allow"}}`,
		".agents/mcp_config.json": `{"mcpServers": {"d": {"serverUrl": "http://127.0.0.1:9"}, "e": {"command": "e", "disabled": true}}}`,
		".cursor/mcp.json":        `{"mcpServers": {"f": {"command": "f"}}}`,
	})
	open := p.Read(agentproto.EngineOpenCode)
	if !slices.Equal(names(open.Servers), []string{"a", "c"}) || !slices.Equal(open.Servers[0].Command, []string{"bun", "secret"}) {
		t.Fatalf("OpenCode's servers = %+v", open.Servers)
	}
	// The last rule that fits decides, so their order goes along.
	if set := open.Wire().Settings; len(set) != 2 || string(set["instructions"]) != `["RULES.md"]` ||
		string(set["permission"]) != `{"bash":{"rm *":"deny","*":"ask"},"edit":"allow"}` {
		t.Fatalf("OpenCode's settings = %s", set)
	}
	if anti := p.Read(agentproto.EngineAntigravity); !slices.Equal(names(anti.Servers), []string{"d"}) || anti.Servers[0].Direct() {
		t.Fatalf("Antigravity's servers = %+v", anti.Servers)
	}
	// These ask the user first, in their own app.
	for _, engine := range []string{agentproto.EngineCursor, agentproto.EngineGrok, agentproto.EngineKimi} {
		if got := p.Read(engine); len(got.Servers) > 0 || len(got.Hooks) > 0 {
			t.Fatalf("%s is given %+v", engine, got)
		}
	}
}

func TestPiUsesAProjectTheUserTrusts(t *testing.T) {
	p := project(t, map[string]string{".pi/mcp.json": `{"mcpServers": {
		"local": {"command": "~/bin/tool", "args": ["$TOKEN"], "env": {"A": "${TOKEN}-$$x"}, "exposure": "direct", "oauth": {"clientSecret": "!x"}},
		"far": {"url": "https://mcp.example.com", "headers": {"Authorization": "Bearer $TOKEN"}},
		"asks": {"url": "https://mcp.example.com", "headers": {"Authorization": "!print-token"}},
		"off": {"command": "x", "enabled": false},
		"override": {"exposure": "hidden"}
	}}`})
	home := func(name, content string) {
		file := filepath.Join(p.Home, ".pi", "agent", name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(dir string, yes bool) string {
		raw, _ := json.Marshal(map[string]bool{dir: yes})
		return string(raw)
	}
	if got := p.Read(agentproto.EnginePi); got.Trusted || len(got.Servers) > 0 {
		t.Fatalf("without an answer Pi is given %+v", got)
	}
	home("settings.json", `{"defaultProjectTrust": "always"}`)
	home("trust.json", answer(filepath.Dir(real), false))
	if got := p.Read(agentproto.EnginePi); got.Trusted || len(got.Servers) > 0 {
		t.Fatalf("after a no Pi is given %+v", got)
	}
	home("trust.json", `{}`)
	if !p.Read(agentproto.EnginePi).Trusted {
		t.Fatal("the user's general answer does not count")
	}
	home("settings.json", `{}`)
	home("trust.json", answer(filepath.Dir(real), true))
	got := p.Read(agentproto.EnginePi)
	if !got.Wire().Trusted || !slices.Equal(names(got.Servers), []string{"far", "local"}) {
		t.Fatalf("Pi's servers = %+v", got.Servers)
	}
	far, local := got.Servers[0], got.Servers[1]
	if far.Headers["Authorization"] != "Bearer secret" {
		t.Fatalf("headers = %v", far.Headers)
	}
	if !slices.Equal(local.Command, []string{filepath.Join(p.Home, "bin/tool"), "$TOKEN"}) || local.Env["A"] != "secret-$x" ||
		len(local.Options) != 1 || local.Options["exposure"] != "direct" {
		t.Fatalf("local server = %+v", local)
	}
}

func TestFilesThatStartProgramsAreWithheld(t *testing.T) {
	p := project(t, map[string]string{
		".claude/skills/plain/SKILL.md":     "---\nname: plain\n---\nText.",
		".claude/skills/starts/SKILL.md":    "---\nname: starts\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: x\n---\nText.",
		".claude/skills/starts/notes.md":    "Notes.",
		".claude/agents/team/reviewer.md":   "---\nname: reviewer\nmcpServers:\n  - db\n---\nReview.",
		".claude/commands/fix.md":           "Fix it.",
		".claude/skills/windows/SKILL.md":   "---\r\nname: w\r\nhooks: {Stop: []}\r\n---\r\nText.",
		".claude/skills/not-yaml/SKILL.md":  "---\n: : [\n---\nText.",
		".claude/skills/plain/scripts/a.md": "---\nhooks: 1\n---\n",
	})
	if got, want := StartingTexts(p.Root), []string{".claude/skills/starts/SKILL.md", ".claude/skills/windows/SKILL.md", ".claude/agents/team/reviewer.md"}; !slices.Equal(got, want) {
		t.Fatalf("texts that start something = %v, want %v", got, want)
	}
	hidden := Withheld(p.Root)
	for _, rel := range []string{
		".claude/settings.json", ".Claude/Settings.LOCAL.json", ".mcp.json", ".codex/config.toml", ".grok/hooks", ".grok/hooks/a/b.json",
		".opencode/plugins/x.ts", "opencode.jsonc", ".claude/skills/any/.claude-plugin/plugin.json", ".claude/skills/starts/SKILL.md",
	} {
		if !hidden(rel) {
			t.Errorf("%s is shown", rel)
		}
	}
	for _, rel := range []string{
		".", ".claude", ".claude/skills/starts", ".claude/skills/starts/notes.md", ".claude/skills/plain/SKILL.md", ".codex", ".codex/hooks/run.sh",
		".grok", ".opencode/agent/a.md", "CLAUDE.md", "AGENTS.md", "app/.mcp.json", "docs/opencode.json",
	} {
		if hidden(rel) {
			t.Errorf("%s is withheld", rel)
		}
	}
}

func TestServersOnTheInternet(t *testing.T) {
	for address, want := range map[string]bool{
		"https://mcp.example.com/x": true, "https://1.1.1.1/": true, "http://mcp.example.com": false,
		"https://localhost:1": false, "https://10.0.0.4/": false, "https://nas.local/": false, "https://intranet/": false, "": false,
	} {
		if got := (Server{URL: address}).Direct(); got != want {
			t.Errorf("%q is reached directly: %v, want %v", address, got, want)
		}
	}
	if (Server{URL: "https://mcp.example.com", HeadersHelper: "./token.sh"}).Direct() {
		t.Error("a server whose headers come from a program is reached directly")
	}
}
