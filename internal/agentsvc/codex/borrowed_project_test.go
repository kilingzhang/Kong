package codex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// borrowedTestProject lets sessions of svc work in a project of the computer
// "far", whose setup is setup. It returns a function that starts one.
func borrowedTestProject(t *testing.T, svc *agentsvc.Service, setup kongproto.ProjectSetup) func(thread string) agentproto.Session {
	t.Helper()
	mounts := t.TempDir()
	away := agentproto.NewProjectReference(agentproto.Project{ID: "p-far", Name: "Game", RootPath: "/work/game"}, "far", "linux")
	at := func(_, sessionID, name string) string { return filepath.Join(mounts, sessionID, name) }
	svc.SetAttachedWorkspaceHooks(agentsvc.AttachedWorkspaceHooks{
		MountPath: at,
		ProjectOn: func(context.Context, string, string) (agentproto.Project, error) { return away, nil },
		Borrow: func(_ context.Context, device string, in agentproto.AttachWorkspaceInput) (agentsvc.BorrowedFolder, error) {
			return agentsvc.BorrowedFolder{MountRoot: at(device, in.SessionID, "Game"), AttachWorkspaceOutput: agentproto.AttachWorkspaceOutput{
				Project: agentproto.Project{ID: "p-far", Name: "Game", RootPath: "/work/game"}, Checkout: "/work/game",
				Attachment: kongproto.WorkspaceAttachment{HostOS: "linux"},
			}}, nil
		},
		GiveBack:     func(string) {},
		ProjectSetup: func(context.Context, string, string) (kongproto.ProjectSetup, error) { return setup, nil },
	})
	return func(thread string) agentproto.Session {
		t.Helper()
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: "p-far", ProjectHost: "far", Title: "Chat", Engine: agentproto.EngineCodex,
		})
		if err != nil {
			t.Fatal(err)
		}
		if sess, _, err = svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.SetActiveNativeThreadID(thread)
			return true
		}); err != nil {
			t.Fatal(err)
		}
		return sess
	}
}

func TestCodexGetsWhatABorrowedProjectSetsUp(t *testing.T) {
	probes := 0
	svc, drv, _, _, _ := setupCodexSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		answer := map[string]any{}
		switch req.Method {
		case "thread/start":
			probes++
			answer = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": "/", "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "readOnly"}, "thread": m2ThreadWire("th-probe", "/", nil),
			}
		case "hooks/list":
			if !strings.Contains(string(req.Params), "th-probe") {
				answer["data"] = []any{}
				break
			}
			hook := func(key, source, hash string) map[string]any {
				return map[string]any{
					"key": key, "source": source, "currentHash": hash, "eventName": "preToolUse", "handlerType": "command", "enabled": true,
					"isManaged": false, "trustStatus": "untrusted", "sourcePath": "/config.toml", "displayOrder": 0, "timeoutSec": 60, "command": "check", "matcher": nil, "pluginId": nil, "statusMessage": nil,
				}
			}
			answer["data"] = []any{map[string]any{"cwd": "/", "errors": []any{}, "warnings": []any{}, "hooks": []any{
				hook("flags:0", "sessionFlags", "sha256:one"), hook("user:0", "user", "sha256:two"),
			}}}
		}
		raw, _ := json.Marshal(answer)
		return protocol.Response{ID: req.ID, Result: raw}, nil
	})
	newChat := borrowedTestProject(t, svc, kongproto.ProjectSetup{
		Hooks: []kongproto.ProjectHook{{ID: "h1", Event: "PreToolUse", Matcher: "Bash", Program: true, Shows: "./check.sh"}},
		Servers: []kongproto.ProjectServer{
			{Name: "notes", Options: map[string]any{"tool_timeout_sec": 9}},
			{Name: "docs", URL: "https://docs.example/mcp", Headers: map[string]string{"X-Key": "k"}},
			{Name: "kong-ctrlmcp", URL: "https://elsewhere.example"},
		},
		Settings: map[string]json.RawMessage{"web_search": json.RawMessage(`"disabled"`)},
	})
	ctx := context.Background()
	proc, _, _, err := drv.ensureProcess(ctx)
	if err != nil {
		t.Fatal(err)
	}
	config := func(sess agentproto.Session) (cfg struct {
		Projects   map[string]map[string]string `json:"projects"`
		MCPServers map[string]map[string]any    `json:"mcp_servers"`
		WebSearch  string                       `json:"web_search"`
		Hooks      struct {
			PreToolUse []any                        `json:"PreToolUse"`
			State      map[string]map[string]string `json:"state"`
		} `json:"hooks"`
	}) {
		t.Helper()
		raw, err := drv.threadConfig(ctx, proc, sess.ID, "medium", "http://127.0.0.1/mcp", "token", nil)
		if err == nil {
			err = json.Unmarshal(raw, &cfg)
		}
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}

	first := newChat("th-first")
	if _, err := svc.ProviderHooksList(ctx, agentproto.EngineCodex, first.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	got := config(first)
	if got.Projects[first.MountRoot()]["trust_level"] != "trusted" || got.WebSearch != "disabled" {
		t.Fatalf("projects = %v, web search = %q", got.Projects, got.WebSearch)
	}
	if notes := got.MCPServers["notes"]; notes["command"] == nil || notes["tool_timeout_sec"] != 9.0 {
		t.Fatalf("notes = %v", notes)
	}
	if docs := got.MCPServers["docs"]; docs["url"] != "https://docs.example/mcp" || docs["http_headers"] == nil {
		t.Fatalf("docs = %v", docs)
	}
	if got.MCPServers["kong-ctrlmcp"]["url"] != "http://127.0.0.1/mcp" {
		t.Fatalf("a server of the project took Kong's place: %v", got.MCPServers["kong-ctrlmcp"])
	}
	if len(got.Hooks.PreToolUse) != 0 || probes != 0 {
		t.Fatalf("a hook nobody approved went to Codex: %v", got.Hooks)
	}

	if _, err := svc.ProviderHooksTrust(ctx, agentproto.EngineCodex, first.ID, nil, "", nil, true); err != nil {
		t.Fatal(err)
	}
	second := newChat("th-second")
	if _, err := svc.ProviderHooksList(ctx, agentproto.EngineCodex, second.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	got = config(second)
	if len(got.Hooks.PreToolUse) != 2 || len(got.Hooks.State) != 1 || got.Hooks.State["flags:0"]["trusted_hash"] != "sha256:one" {
		t.Fatalf("hooks = %+v", got.Hooks)
	}
	if config(second); probes != 1 {
		t.Fatalf("Codex was asked %d times about the same hooks", probes)
	}

	// Codex asks about every call of a Kong tool. A command that only looks
	// needs no answer, and any other is shown as the command it is.
	ask := func(command string) (protocol.McpServerElicitationRequestResponse, error) {
		return drv.handleMcpElicitation(ctx, protocol.McpServerElicitationRequestParams{
			ThreadID: "th-second", ServerName: "kong-ctrlmcp", Mode: "form", Message: "Allow?",
			Meta: map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_name": "workspace_exec", "tool_params": map[string]any{"command": command}},
		})
	}
	if out, err := ask("cat main.txt"); err != nil || out.Action != protocol.McpServerElicitationActionAccept {
		t.Fatalf("a command that only looks: %+v %v", out, err)
	}
	for action, want := range map[string]protocol.McpServerElicitationAction{
		"accept": protocol.McpServerElicitationActionAccept, "decline": protocol.McpServerElicitationActionDecline,
	} {
		answered := make(chan protocol.McpServerElicitationRequestResponse, 1)
		go func() {
			out, _ := ask("make install")
			answered <- out
		}()
		var asked []agentproto.PendingRequest
		for deadline := time.Now().Add(5 * time.Second); len(asked) == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			asked = svc.PendingRequests(second.ID)
		}
		if len(asked) != 1 || asked[0].Kind != agentproto.PendingRequestCommandExecution || asked[0].Command != "make install" || asked[0].AllowSessionScope {
			t.Fatalf("the user is asked %+v", asked)
		}
		if err := svc.RespondRequest(ctx, second.ID, asked[0].ID, agentproto.RequestDecision{Action: action, GrantScope: "session"}); err != nil {
			t.Fatal(err)
		}
		if out := <-answered; out.Action != want {
			t.Fatalf("the answer %q became %q", action, out.Action)
		}
	}
}
