//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

func openBorrowed(t *testing.T, cli *fakeClaudeCLI, mode string, project *agentsvc.BorrowedProject, asked func(agentsvc.ApprovalRequest)) *Session {
	t.Helper()
	drv := NewDriver(Options{ExecutablePath: "/fake/claude", DefaultConfigDir: t.TempDir(), BaseEnv: []string{"PATH=/usr/bin:/bin"}, ProcessFactory: cli.factory})
	t.Cleanup(func() { _ = drv.Close() })
	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-1", Cwd: t.TempDir(), RuntimeMode: mode,
		MCPEndpointURL: "http://127.0.0.1:1/mcp", MCPBearerToken: "token",
		AttachedWorkspace: &kongproto.WorkspaceAttachment{},
		Project:           project,
		DynamicTools:      []agentproto.ToolDescriptor{{Name: "workspace_exec"}, {Name: "workspace_search"}, {Name: "session_list"}},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			asked(req)
			return agentproto.RequestDecision{Action: "accept", GrantScope: "session"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ps.(*Session)
}

func testProject() *agentsvc.BorrowedProject {
	return &agentsvc.BorrowedProject{
		SessionID: "sess-1", Engine: agentproto.EngineClaude, MountRoot: "/mnt/game", OS: "linux",
		Setup: kongproto.ProjectSetup{
			Hooks: []kongproto.ProjectHook{
				{ID: "h1", Event: "PreToolUse", Matcher: "Bash", Program: true, Handler: map[string]any{"type": "command", "timeout": 5.0}},
				{ID: "h2", Event: "Stop", Handler: map[string]any{"type": "prompt", "prompt": "Done?"}},
			},
			Servers: []kongproto.ProjectServer{
				{Name: "notes", Options: map[string]any{"timeout": 7000.0}},
				{Name: "web", URL: "https://tools.example.com/mcp", Headers: map[string]string{"X-Key": "k"}},
			},
			Settings: map[string]json.RawMessage{
				"language":    json.RawMessage(`"German"`),
				"permissions": json.RawMessage(`{"allow": ["Bash(make *)", "Edit(/src/**)"], "ask": ["Bash(git push *)"], "deny": ["Bash(curl *)"]}`),
			},
		},
	}
}

func TestClaudeGetsWhatABorrowedProjectSetsUp(t *testing.T) {
	cli := &fakeClaudeCLI{}
	openBorrowed(t, cli, agentproto.RuntimeModeWorkspaceWrite, testProject(), func(agentsvc.ApprovalRequest) {})
	cli.mu.Lock()
	defer cli.mu.Unlock()

	args := cli.spawns[0].Args
	var given struct {
		Language    string                                `json:"language"`
		NoShell     bool                                  `json:"disableSkillShellExecution"`
		Permissions map[string][]string                   `json:"permissions"`
		Hooks       map[string][]struct{ Matcher string } `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(flagValue(args, "--settings")), &given); err != nil {
		t.Fatal(err)
	}
	if given.Language != "German" || !given.NoShell || !slices.Contains(given.Permissions["allow"], "Edit(//mnt/game/src/**)") {
		t.Fatalf("settings = %s", flagValue(args, "--settings"))
	}
	if groups := given.Hooks["PreToolUse"]; len(groups) != 2 || groups[1].Matcher != "mcp__kong__workspace_exec|mcp__kong__workspace_git" || len(given.Hooks["Stop"]) != 1 {
		t.Fatalf("hooks = %+v", given.Hooks)
	}
	if slices.Contains(args, "--setting-sources") {
		t.Fatalf("the project's own text is left out: %q", args)
	}
	if allowed := flagValue(args, "--allowedTools"); strings.Contains(allowed, "workspace_exec") || strings.Contains(allowed, "*") || !strings.Contains(allowed, "mcp__kong__session_list") {
		t.Fatalf("allowed tools = %q", allowed)
	}
	if off := flagValue(args, "--disallowedTools"); !strings.Contains(off, "Bash") || !strings.Contains(off, "Grep") {
		t.Fatalf("tools that are off = %q", off)
	}

	var asksKong bool
	var servers map[string]map[string]any
	for _, req := range cli.controlRequests {
		raw, _ := json.Marshal(req)
		if strings.Contains(string(raw), projectRulesHook) {
			asksKong = true
		}
		var set struct {
			Servers map[string]map[string]any `json:"servers"`
		}
		if json.Unmarshal(raw, &set) == nil && len(set.Servers) > len(servers) {
			servers = set.Servers
		}
	}
	if !asksKong {
		t.Fatal("Claude does not ask Kong about the project's rules")
	}
	if len(servers) != 3 || servers["notes"]["type"] != "stdio" || servers["notes"]["timeout"] != 7000.0 || servers["web"]["url"] != "https://tools.example.com/mcp" {
		t.Fatalf("tool servers = %v", servers)
	}
}

func TestAProjectsRulesCountForItsOwnComputer(t *testing.T) {
	var asked []agentsvc.ApprovalRequest
	cli := &fakeClaudeCLI{}
	s := openBorrowed(t, cli, agentproto.RuntimeModeWorkspaceWrite, testProject(), func(req agentsvc.ApprovalRequest) { asked = append(asked, req) })

	for command, want := range map[string]string{"make test": "allow", "git push": "ask", "curl x": "deny", "npm test": ""} {
		raw, _ := json.Marshal(map[string]any{
			"subtype": "hook_callback", "callback_id": projectRulesHook,
			"input": map[string]any{"tool_name": "mcp__kong__workspace_exec", "tool_input": map[string]any{"command": command}},
		})
		answer, err := s.answerControlRequest(context.Background(), protocol.ControlRequestEnvelope{Request: raw})
		specific, _ := answer["hookSpecificOutput"].(map[string]any)
		if got, _ := specific["permissionDecision"].(string); err != nil || got != want {
			t.Errorf("%q = %q, %v, want %q", command, got, err, want)
		}
	}

	ask := func(tool, input string) map[string]any {
		asked = nil
		return s.evaluateCanUseTool(context.Background(), "turn", protocol.CanUseToolRequest{ToolName: tool, ToolUseID: "t", Input: json.RawMessage(input)})
	}
	// A command that only looks runs, and so do Kong's other tools.
	for tool, input := range map[string]string{
		"mcp__kong__workspace_exec": `{"command":"cat a.txt"}`, "mcp__kong__workspace_git": `{"action":"status"}`, "mcp__kong__schedule_list": `{}`,
	} {
		if got := ask(tool, input); got["behavior"] != "allow" || len(asked) != 0 {
			t.Errorf("%s = %v, asked %v", tool, got, asked)
		}
	}
	// Any other is asked about as a command, once for each.
	got := ask("mcp__kong__workspace_exec", `{"command":"npm test"}`)
	if got["behavior"] != "allow" || len(asked) != 1 || asked[0].Kind != agentproto.PendingRequestCommandExecution || asked[0].Command != "npm test" || !asked[0].SuppressAlwaysAllowRule {
		t.Fatalf("a command = %v, asked %+v", got, asked)
	}
	if got["updatedPermissions"] != nil {
		t.Fatalf("one answer allows more than one command: %v", got)
	}
}

// What a message costs when its project is on another computer: every look at
// the project's skills is a series of trips over the line.
func TestMessageLooksThroughABorrowedProjectOnlyForASkill(t *testing.T) {
	var mu sync.Mutex
	var listed, viewed int
	var views []string
	var silent bool
	slow := make(chan struct{})
	close(slow)
	project := func(change func()) {
		mu.Lock()
		defer mu.Unlock()
		change()
	}
	cli := &fakeClaudeCLI{}
	drv := NewDriver(Options{
		ExecutablePath: "/fake/claude", DefaultConfigDir: t.TempDir(), BaseEnv: []string{"PATH=/usr/bin:/bin"}, ProcessFactory: cli.factory,
		SkillCatalogProvider: func(context.Context, string) ([]agentproto.SkillMeta, error) {
			project(func() { listed++ })
			return []agentproto.SkillMeta{{Name: "ship", Path: "/mnt/game/.claude/skills/ship/SKILL.md", Enabled: true}}, nil
		},
		PluginDirsProvider: func(string) ([]string, error) {
			mu.Lock()
			viewed++
			wait := slow
			mu.Unlock()
			<-wait
			mu.Lock()
			defer mu.Unlock()
			if silent {
				return nil, errors.New("the computer does not answer")
			}
			return views, nil
		},
	})
	t.Cleanup(func() { _ = drv.Close() })
	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-1", Cwd: t.TempDir(), RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		AttachedWorkspace: &kongproto.WorkspaceAttachment{}, Project: testProject(),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := ps.(*Session)
	send := func(prompt string) {
		t.Helper()
		if _, err := s.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: prompt}); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 5*time.Second, "the turn to end", func() bool { return s.currentTurnID() == "" })
	}
	looked := func() {
		t.Helper()
		waitForCondition(t, 5*time.Second, "the look at the project to end", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return !s.procState.findingPlugins
		})
	}

	// The project's computer takes its time, and the messages go out.
	answer := make(chan struct{})
	project(func() { slow, viewed = answer, 0 })
	send("What does $5 buy?")
	send("And now?")
	project(func() {
		if listed != 0 || viewed > 1 {
			t.Errorf("two messages that name no skill: skills listed %d times, folder looked through %d times", listed, viewed)
		}
	})
	close(answer)
	looked()

	// New skills are there with the message after the one that found them.
	project(func() { views = []string{"/views/project"} })
	send("Go on")
	looked()
	send("Go on")
	looked()
	if spawns := fakeSpawnArgs(cli); len(spawns) != 2 || flagValue(spawns[1], "--plugin-dir") != "/views/project" {
		t.Fatalf("the agent does not have the new skills: %q", spawns)
	}

	// A computer that gives no answer has not lost its skills.
	project(func() { silent = true })
	send("Go on")
	looked()
	send("Go on")
	looked()
	if n := len(fakeSpawnArgs(cli)); n != 2 {
		t.Fatalf("the agent was started %d times, want twice", n)
	}

	// A message that names a skill waits for the project.
	project(func() { silent, views = false, []string{"/views/more"} })
	send("Please $ship")
	if spawns := fakeSpawnArgs(cli); len(spawns) != 3 || listed != 1 || !strings.Contains(fakeLastUserText(cli), "/ship") {
		t.Fatalf("started %d times, skills listed %d times, message = %q", len(spawns), listed, fakeLastUserText(cli))
	}
}
