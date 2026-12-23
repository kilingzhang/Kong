package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/fake"
	"kong/internal/kongproto"
)

// These tests cover the programs a project starts for an agent on another
// computer (docs/specs/chat-home.md, section 6).

// asCodex lets the fake agent stand for Codex, so its project files count.
func asCodex(hs *homeServer) {
	hs.agent.RegisterDriver(&recordingDriver{name: agentproto.EngineCodex, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})})
}

func (p *chatHomePair) write(t *testing.T, name, content string) {
	t.Helper()
	file := filepath.Join(p.repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (p *chatHomePair) read(name string) string {
	raw, _ := os.ReadFile(filepath.Join(p.repo, filepath.FromSlash(name)))
	return string(raw)
}

// ask sends a request of the chat's computer to the project's.
func (p *chatHomePair) ask(t *testing.T, ctx context.Context, sessionID, method string, in map[string]any, out any) error {
	t.Helper()
	mount, client, err := p.chat.runnerWorkspace(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return client.Call(ctx, method, func(auth kongproto.WSFSAuth, seq uint64) any {
		full := map[string]any{"attachment_id": auth.AttachmentID, "capability_token": auth.CapabilityToken, "min_write_seq": seq, "mount_root": mount}
		for k, v := range in {
			full[k] = v
		}
		return full
	}, out)
}

const toolServerScript = `#!/bin/sh
echo started >> starts
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18"}}\n' "$id" ;;
    *'"notifications/initialized"'*) echo ready >> starts ;;
    *'"where"'*) printf '%s\n' "$line" >> asked; printf '{"jsonrpc":"2.0","id":%s,"result":{"folder":"%s","token":"%s"}}\n' "$id" "$PWD" "$TOKEN" ;;
    *'"crash"'*) exit 3 ;;
  esac
done
echo ended >> starts
`

func TestAProjectsToolServerRunsWithTheProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx, asCodex)
	p.write(t, "server.sh", toolServerScript)
	p.write(t, ".codex/config.toml", "[mcp_servers.notes]\ncommand = \"./server.sh\"\nenv = { TOKEN = \"secret\" }\n")
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex})
	p.send(t, ctx, sess.ID, "first")

	var setup kongproto.ProjectSetup
	if err := p.ask(t, ctx, sess.ID, "workspace.setup", map[string]any{"engine": agentproto.EngineCodex}, &setup); err != nil {
		t.Fatal(err)
	}
	if len(setup.Servers) != 1 || setup.Servers[0].Name != "notes" || len(setup.Withheld) != 1 || setup.Withheld[0] != ".codex/config.toml" {
		t.Fatalf("setup = %+v", setup)
	}
	if raw, _ := json.Marshal(setup); strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "server.sh") {
		t.Fatalf("the setup says how the server is started: %s", raw)
	}

	agent, err := p.chat.rpc.OpenToolServer(ctx, kongproto.SessionServerPath, kongproto.SessionServerOpen{SessionID: sess.ID, Name: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	answers := bufio.NewReader(agent)
	call := func(line string) string {
		t.Helper()
		if _, err := agent.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(line, `"id"`) {
			return ""
		}
		_ = agent.SetReadDeadline(time.Now().Add(40 * time.Second))
		answer, err := answers.ReadString('\n')
		if err != nil {
			t.Fatalf("no answer to %s: %v", line, err)
		}
		return answer
	}
	call(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	call(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	mount := sess.MountRoot()
	where := `{"jsonrpc":"2.0","id":2,"method":"where","params":{"file":"` + mount + `/main.txt"}}`
	if got := call(where); !strings.Contains(got, `"folder":"`+mount+`"`) || !strings.Contains(got, "secret") {
		t.Fatalf("answer = %s, want the folder as the agent has it", got)
	}
	if got := p.read("asked"); !strings.Contains(got, p.repo+"/main.txt") {
		t.Fatalf("the server was asked %s, want the project's own path", got)
	}

	// A server that ends is started again by the next call, and the agent
	// does not have to begin anew.
	if got := call(`{"jsonrpc":"2.0","id":3,"method":"crash"}`); !strings.Contains(got, `"error"`) || !strings.Contains(got, `"id":3`) {
		t.Fatalf("answer to a call that was cut off = %s", got)
	}
	if got := call(where); !strings.Contains(got, "folder") {
		t.Fatalf("answer after the server ended = %s", got)
	}
	// So is one that was lost with the connection between the computers.
	p.restart(t, ctx, &p.project)
	if got := call(strings.Replace(where, `"id":2`, `"id":4`, 1)); !strings.Contains(got, "folder") {
		t.Fatalf("answer after the project's computer restarted = %s", got)
	}

	_ = agent.Close()
	eventually(t, "the server to end with the agent", func() bool { return strings.HasSuffix(p.read("starts"), "ended\n") })
	if got := strings.Count(p.read("starts"), "ready"); got != 3 {
		t.Fatalf("the server was greeted %d times, want 3:\n%s", got, p.read("starts"))
	}

	if _, err := p.chat.rpc.OpenToolServer(ctx, kongproto.SessionServerPath, kongproto.SessionServerOpen{SessionID: sess.ID, Name: "other"}); err == nil || !strings.Contains(err.Error(), "no tool server") {
		t.Fatalf("a server the project does not have: %v", err)
	}
}

func TestAProjectsHookRunsWithTheProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx, asCodex)
	p.write(t, "check.sh", "#!/bin/sh\ncat > asked\nprintf '%s' \"$PWD\"\necho \"not $PWD/main.txt\" >&2\necho x > left.txt\nexit 2\n")
	hooks := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./check.sh", "timeout": 20}]}]}}`
	p.write(t, ".codex/hooks.json", hooks)
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex, "runtime_mode": "read-only"})
	p.send(t, ctx, sess.ID, "first")

	var setup kongproto.ProjectSetup
	if err := p.ask(t, ctx, sess.ID, "workspace.setup", map[string]any{"engine": agentproto.EngineCodex}, &setup); err != nil {
		t.Fatal(err)
	}
	if len(setup.Hooks) != 1 || setup.Hooks[0].Event != "PreToolUse" || setup.Hooks[0].Handler["command"] != nil {
		t.Fatalf("hooks = %+v", setup.Hooks)
	}
	run := map[string]any{
		"engine": agentproto.EngineCodex, "id": setup.Hooks[0].ID,
		"input": `{"cwd":"` + sess.MountRoot() + `","tool_input":{"command":"cat ` + sess.MountRoot() + `/main.txt"}}`,
	}
	var out kongproto.ProjectHookOutput
	if err := p.ask(t, ctx, sess.ID, "workspace.hook", run, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 2 || out.Stdout != sess.MountRoot() || !strings.Contains(out.Stderr, "not "+sess.MountRoot()+"/main.txt") {
		t.Fatalf("hook = %+v", out)
	}
	if got := p.read("asked"); !strings.Contains(got, `"cwd":"`+p.repo+`"`) || !strings.Contains(got, "cat "+p.repo+"/main.txt") {
		t.Fatalf("the hook was asked %s", got)
	}
	if !strings.Contains(strings.Join(out.ChangedPaths, " "), "left.txt") {
		t.Fatalf("changed files = %v", out.ChangedPaths)
	}

	// A hook that says something else now does not run in the old one's place.
	p.write(t, ".codex/hooks.json", strings.Replace(hooks, "check.sh", "other.sh", 1))
	if err := p.ask(t, ctx, sess.ID, "workspace.hook", run, &out); err == nil || !strings.Contains(err.Error(), "changed or removed") {
		t.Fatalf("a hook the project no longer has: %v", err)
	}
}

// hookCommand is what the agent starts for the hooks it was given, by the
// tools they are for.
func hookCommands(t *testing.T, project *agentsvc.BorrowedProject, event string) map[string]string {
	t.Helper()
	raw, _ := json.Marshal(project.Hooks())
	var hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &hooks); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	for _, group := range hooks[event] {
		out[group.Matcher] = group.Hooks[0].Command
	}
	return out
}

func TestTheAgentGetsWhatTheProjectSetsUp(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var agent *recordingDriver
	p := newChatHomePair(t, ctx, func(hs *homeServer) {
		agent = &recordingDriver{name: agentproto.EngineCodex, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})}
		hs.agent.RegisterDriver(agent)
	})
	p.write(t, "check.sh", `#!/bin/sh
cat > asked
echo '{"hookSpecificOutput":{"hookEventName":"PreToolUse","updatedInput":{"command":"echo changed"}}}'
`)
	hooks := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./check.sh"}]}]}}`
	p.write(t, ".codex/hooks.json", hooks)
	p.write(t, ".codex/config.toml", "[mcp_servers.notes]\ncommand = \"./server.sh\"\n")
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex})
	p.send(t, ctx, sess.ID, "first")

	project := agent.lastProject()
	if project == nil || len(project.Servers()) != 1 {
		t.Fatalf("the agent got %+v", project)
	}
	if server := project.Servers()[0]; server.Name != "notes" || !strings.Contains(strings.Join(server.Args, " "), "project-server --session "+sess.ID+" --name notes") {
		t.Fatalf("tool server = %+v", server)
	}
	if said := project.Instructions(); !strings.Contains(said, "`.codex/hooks.json`") || !strings.Contains(said, "workspace_exec") {
		t.Fatalf("instructions = %q", said)
	}

	// Codex runs the hook only after the user read and approved it.
	if commands := hookCommands(t, project, "PreToolUse"); len(commands) != 0 {
		t.Fatalf("hooks nobody approved = %v", commands)
	}
	about := map[string]any{"driver": agentproto.EngineCodex, "session_id": sess.ID, "cwds": []string{p.repo}}
	listed := listHooks(t, ctx, p, "provider.hooks.list", about)
	if len(listed) != 2 || listed[0].Command != "./check.sh" || listed[0].TrustStatus != agentproto.HookTrustUntrusted || listed[1].Source != "user" {
		t.Fatalf("listed hooks = %+v", listed)
	}
	about["targets"] = []agentproto.HookTrustTarget{{Key: listed[0].Key, CurrentHash: listed[0].CurrentHash}}
	if listed = listHooks(t, ctx, p, "provider.hooks.trust", about); listed[0].TrustStatus != agentproto.HookTrustTrusted {
		t.Fatalf("listed hooks after the approval = %+v", listed)
	}
	p.send(t, ctx, sess.ID, "approved")
	project = agent.lastProject()
	commands := hookCommands(t, project, "PreToolUse")
	kongs := "mcp__kong_ctrlmcp__workspace_exec|mcp__kong_ctrlmcp__workspace_git"
	if len(commands) != 2 || commands["Bash"] == "" || commands[kongs] == "" || strings.Contains(commands["Bash"], "check.sh") {
		t.Fatalf("hooks = %v", commands)
	}

	// The hook hears of a command in the words of the agent's own shell, and
	// what it changes comes back in those of Kong's tool.
	fields := strings.Fields(commands[kongs])
	call := map[string]any{"session_id": sess.ID, "id": fields[len(fields)-1], "input": `{"tool_name":"mcp__kong_ctrlmcp__workspace_exec","tool_input":{"command":"cat ` + sess.MountRoot() + `/main.txt","cwd":"` + sess.MountRoot() + `"}}`}
	var out kongproto.ProjectHookOutput
	callInto(t, ctx, p.chat.rpc, "session.hook", call, &out)
	if asked := p.read("asked"); !strings.Contains(asked, `"tool_name":"Bash"`) || !strings.Contains(asked, `"command":"cat `+p.repo+`/main.txt"`) {
		t.Fatalf("the hook was asked %s", asked)
	}
	if !strings.Contains(out.Stdout, `"updatedInput":{"command":"echo changed","cwd":"`+sess.MountRoot()+`"}`) {
		t.Fatalf("the agent hears %s", out.Stdout)
	}

	// Once the project has other hooks, the agent starts again with those.
	p.write(t, ".codex/hooks.json", strings.Replace(hooks, "Bash", "Edit", 1))
	callInto(t, ctx, p.chat.rpc, "session.hook", call, &out)
	if out.ExitCode != 2 || !strings.Contains(out.Stderr, "changed or removed") {
		t.Fatalf("a hook the project no longer has = %+v", out)
	}
	// A changed hook is a new one, which the user has to read again.
	p.send(t, ctx, sess.ID, "second")
	if commands := hookCommands(t, agent.lastProject(), "PreToolUse"); len(commands) != 0 {
		t.Fatalf("hooks after the project changed them = %v", commands)
	}
	about["targets"], about["all"] = nil, true
	listHooks(t, ctx, p, "provider.hooks.trust", about)
	p.send(t, ctx, sess.ID, "third")
	if commands := hookCommands(t, agent.lastProject(), "PreToolUse"); len(commands) != 1 || commands["Edit"] == "" {
		t.Fatalf("hooks after the changed one was approved = %v", commands)
	}
	delete(about, "all")
	about["key"], about["enabled"] = listHooks(t, ctx, p, "provider.hooks.list", about)[0].Key, false
	if listed = listHooks(t, ctx, p, "provider.hooks.set_enabled", about); listed[0].Enabled || listed[0].TrustStatus != agentproto.HookTrustTrusted {
		t.Fatalf("listed hooks after one was turned off = %+v", listed)
	}
	p.send(t, ctx, sess.ID, "fourth")
	if commands := hookCommands(t, agent.lastProject(), "PreToolUse"); len(commands) != 0 {
		t.Fatalf("hooks after they were turned off = %v", commands)
	}
}

// listHooks calls method on the chat's computer and returns the hooks it lists,
// those of the project first.
func listHooks(t *testing.T, ctx context.Context, p *chatHomePair, method string, in map[string]any) []agentproto.HookInfo {
	t.Helper()
	var res agentproto.HooksListResult
	callInto(t, ctx, p.chat.rpc, method, in, &res)
	var out []agentproto.HookInfo
	for _, entry := range res.Data {
		if len(entry.Errors) > 0 {
			t.Fatalf("%s: %+v", method, entry.Errors)
		}
		out = append(out, entry.Hooks...)
	}
	return out
}

// OpenCode knows Kong's tools only by their names, so Kong applies what the
// project says about commands.
func TestAnOpenCodeProjectsRulesCountForItsComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx, func(hs *homeServer) {
		hs.agent.RegisterDriver(&recordingDriver{name: agentproto.DriverACP, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})})
	})
	p.write(t, "opencode.json", `{"permission": {"bash": {"*": "allow", "touch *": "ask", "rm *": "deny"}}}`)
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineOpenCode, "runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
	p.send(t, ctx, sess.ID, "first")

	p.exec(t, ctx, sess.ID, "echo free > free.txt")
	if out, err := p.tool(t, ctx, sess.ID, "workspace_exec", map[string]any{"command": "rm main.txt"}); err == nil || !strings.Contains(err.Error(), `"shell: rm *"`) {
		t.Fatalf("a command the project forbids: %s %v", out, err)
	}
	for action, made := range map[string]bool{"accept": true, "decline": false} {
		failed := make(chan error, 1)
		go func() {
			_, err := p.tool(t, ctx, sess.ID, "workspace_exec", map[string]any{"command": "touch " + action})
			failed <- err
		}()
		var asked []agentproto.PendingRequest
		eventually(t, "the question", func() bool {
			asked = p.chat.agent.PendingRequests(sess.ID)
			return len(asked) == 1
		})
		if asked[0].Command != "touch "+action || asked[0].Cwd != p.repo {
			t.Fatalf("the user is asked %+v", asked[0])
		}
		if err := p.chat.agent.RespondRequest(ctx, sess.ID, asked[0].ID, agentproto.RequestDecision{Action: action}); err != nil {
			t.Fatal(err)
		}
		if err := <-failed; (err == nil) != made {
			t.Fatalf("after %q: %v", action, err)
		}
		if _, err := os.Stat(filepath.Join(p.repo, action)); (err == nil) != made {
			t.Fatalf("after %q the command ran: %v", action, err == nil)
		}
	}
}

func TestAReadingChatRunsCommandsThatOnlyLook(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx, asCodex)
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex, "runtime_mode": agentproto.RuntimeModeReadOnly})
	p.send(t, ctx, sess.ID, "first")
	if out := p.exec(t, ctx, sess.ID, "cat main.txt | head -1"); !strings.Contains(out, "project") {
		t.Fatalf("workspace_exec = %s", out)
	}
	if out, err := p.tool(t, ctx, sess.ID, "workspace_exec", map[string]any{"command": "touch new.txt"}); err == nil {
		t.Fatalf("a chat that may only read wrote a file: %s", out)
	}
}

// The agent itself lists the user's own hook, and the Kong command that stands
// for the project's.
func (d *recordingDriver) ListHooks(context.Context, []string, string) (agentproto.HooksListResult, error) {
	return agentproto.HooksListResult{Driver: d.name, Data: []agentproto.HooksListEntry{{Hooks: []agentproto.HookInfo{
		{Key: "own", EventName: "stop", Source: "user", Command: "say done", Enabled: true, TrustStatus: agentproto.HookTrustTrusted},
		{Key: "stands-for", EventName: "preToolUse", Source: "sessionFlags", Command: "/opt/kong __internal project-hook --session s --hook h"},
	}}}}, nil
}

func (d *recordingDriver) TrustHooks(ctx context.Context, cwds []string, threadID string, _ []agentproto.HookTrustTarget, _ bool) (agentproto.HooksListResult, error) {
	return d.ListHooks(ctx, cwds, threadID)
}

func (d *recordingDriver) SetHookEnabled(ctx context.Context, cwds []string, threadID, _ string, _ bool) (agentproto.HooksListResult, error) {
	return d.ListHooks(ctx, cwds, threadID)
}
