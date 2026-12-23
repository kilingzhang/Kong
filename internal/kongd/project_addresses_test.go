package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// These tests cover the tool servers and hooks of a project that are at an
// address which only the project's computer reaches (docs/specs/chat-home.md 6).

// guarded lets only requests with the project's key through.
func guarded(t *testing.T, next http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "secret" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAProjectsToolServerAtAnAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	asked := make(chan string, 4)
	tools := mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "1"}, nil)
	tools.AddTool(&mcp.Tool{Name: "open", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct {
				File string `json:"file"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			asked <- args.File
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "opened " + args.File}}}, nil
		})
	p := newChatHomePair(t, ctx, asCodex)
	srv := guarded(t, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, nil))
	p.write(t, ".codex/config.toml", fmt.Sprintf("[mcp_servers.notes]\nurl = %q\nhttp_headers = { X-Key = \"secret\" }\n", srv.URL))
	sess := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex})
	p.send(t, ctx, sess.ID, "first")

	// The address means nothing on the chat's computer, so it does not get it.
	var setup kongproto.ProjectSetup
	if err := p.ask(t, ctx, sess.ID, "workspace.setup", map[string]any{"engine": agentproto.EngineCodex}, &setup); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(setup); len(setup.Servers) != 1 || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), srv.URL) {
		t.Fatalf("setup = %s", raw)
	}

	stream, err := p.chat.rpc.OpenToolServer(ctx, kongproto.SessionServerPath, kongproto.SessionServerOpen{SessionID: sess.ID, Name: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	// The agent's side is a client of a server that it started.
	agent, err := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: stream, Writer: stream}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	listed, err := agent.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 1 || listed.Tools[0].Name != "open" {
		t.Fatalf("tools = %+v, %v", listed, err)
	}
	mine := sess.MountRoot() + "/main.txt"
	got, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"file": mine}})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := got.Content[0].(*mcp.TextContent); text == nil || text.Text != "opened "+mine {
		t.Fatalf("the agent heard %+v, want the file as it has it", got.Content[0])
	}
	if file := <-asked; file != p.repo+"/main.txt" {
		t.Fatalf("the server was asked for %q, want the project's own file", file)
	}
}

func TestAProjectsHookAtAnAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	asked, answer := make(chan string, 4), http.StatusOK
	p := newChatHomePair(t, ctx)
	srv := guarded(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked <- string(body)
		w.WriteHeader(answer)
		fmt.Fprintf(w, `{"reason":"see %s/main.txt"}`, p.repo)
	}))
	p.write(t, ".claude/settings.json", fmt.Sprintf(`{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "http", "url": %q, "headers": {"X-Key": "secret"}}]}]}}`, srv.URL))
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")

	about := map[string]any{"engine": agentproto.EngineClaude}
	var setup kongproto.ProjectSetup
	if err := p.ask(t, ctx, sess.ID, "workspace.setup", about, &setup); err != nil {
		t.Fatal(err)
	}
	// The user sees where it goes, and the key stays with the project.
	if raw, _ := json.Marshal(setup); len(setup.Hooks) != 1 || setup.Hooks[0].Shows != srv.URL || strings.Contains(string(raw), "secret") {
		t.Fatalf("setup = %s", raw)
	}
	about["id"] = setup.Hooks[0].ID
	about["input"] = `{"tool_input":{"command":"cat ` + sess.MountRoot() + `/main.txt"}}`
	var out kongproto.ProjectHookOutput
	if err := p.ask(t, ctx, sess.ID, "workspace.hook", about, &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || out.Stdout != `{"reason":"see `+sess.MountRoot()+`/main.txt"}` {
		t.Fatalf("hook = %+v", out)
	}
	if got := <-asked; !strings.Contains(got, "cat "+p.repo+"/main.txt") {
		t.Fatalf("the hook was asked %s", got)
	}

	// An address that fails never stops the agent.
	answer, out = http.StatusInternalServerError, kongproto.ProjectHookOutput{}
	if err := p.ask(t, ctx, sess.ID, "workspace.hook", about, &out); err != nil || out.ExitCode != 1 || !strings.Contains(out.Stderr, "500") {
		t.Fatalf("a hook whose address fails = %+v, %v", out, err)
	}
}
