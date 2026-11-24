package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

type threadShellEnvCapture struct {
	mu      sync.Mutex
	starts  []map[string]string
	resumes []map[string]string
	forks   []map[string]string
}

func shellEnvSetFromParams(raw json.RawMessage) map[string]string {
	var params struct {
		Config struct {
			ShellEnvironmentPolicy struct {
				Set map[string]string `json:"set"`
			} `json:"shell_environment_policy"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil
	}
	return params.Config.ShellEnvironmentPolicy.Set
}

func (c *threadShellEnvCapture) onSend(req protocol.Request) (protocol.Response, error) {
	switch req.Method {
	case "account/read":
		b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
		return protocol.Response{ID: req.ID, Result: b}, nil
	case "model/list":
		b, _ := json.Marshal(map[string]any{"data": []any{}})
		return protocol.Response{ID: req.ID, Result: b}, nil
	case "thread/start", "thread/resume":
		set := shellEnvSetFromParams(req.Params)
		c.mu.Lock()
		if req.Method == "thread/start" {
			c.starts = append(c.starts, set)
		} else {
			c.resumes = append(c.resumes, set)
		}
		c.mu.Unlock()
		b, _ := json.Marshal(map[string]any{
			"approvalPolicy":    "on-request",
			"approvalsReviewer": "user",
			"cwd":               "/tmp/repo",
			"model":             "gpt-5.4",
			"modelProvider":     "openai",
			"sandbox":           map[string]any{"type": "workspaceWrite"},
			"thread": map[string]any{
				"id": "thr-shell-env", "projectId": nil, "sessionId": "sess-shell-env", "cliVersion": "1.0.0",
				"createdAt": 1700000000, "cwd": "/tmp/repo", "modelProvider": "openai", "preview": "",
				"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
				"updatedAt": 1700000000, "ephemeral": false,
			},
		})
		return protocol.Response{ID: req.ID, Result: b}, nil
	case "turn/start":
		b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-shell-env", "status": "inProgress", "items": []any{}}})
		return protocol.Response{ID: req.ID, Result: b}, nil
	}
	return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (c *threadShellEnvCapture) snapshot() (starts, resumes []map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]string(nil), c.starts...), append([]map[string]string(nil), c.resumes...)
}

// TestSessionToolEnvTravelsWithEachAgentThread guards the per-thread shell
// environment path: one app-server process is shared by every Agent session,
// so the Kong session, project, and server endpoint variables must be set per
// thread and reused on subsequent turns.
func TestSessionToolEnvTravelsWithEachAgentThread(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	capture := &threadShellEnvCapture{}
	tr := &mockTransport{onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
		return capture.onSend(req)
	}}
	proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
	svc, err := New(Options{
		StateDir:         filepath.Join(tmp, "state"),
		ServerSocketPath: filepath.Join(tmp, "state", "server.sock"),
		ServerEndpoint:   "unix://" + filepath.Join(tmp, "state", "server.sock"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Shell env", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "SessionEnv", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "first", TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	starts, resumes := capture.snapshot()
	if len(starts) != 1 || len(resumes) != 0 {
		t.Fatalf("thread requests = %d starts, %d resumes; want 1/0", len(starts), len(resumes))
	}
	wantSocket := filepath.Join(tmp, "state", "server.sock")
	first := starts[0]
	if first["KONG_SESSION_ID"] != sess.ID {
		t.Fatalf("KONG_SESSION_ID = %q, want %q", first["KONG_SESSION_ID"], sess.ID)
	}
	if first["KONG_PROJECT_ID"] != proj.ID {
		t.Fatalf("KONG_PROJECT_ID = %q, want %q", first["KONG_PROJECT_ID"], proj.ID)
	}
	if first["KONG_PROJECT_ROOT"] != proj.RootPath {
		t.Fatalf("KONG_PROJECT_ROOT = %q, want %q", first["KONG_PROJECT_ROOT"], proj.RootPath)
	}
	if first["KONG_STATE_DIR"] != filepath.Join(tmp, "state") {
		t.Fatalf("KONG_STATE_DIR = %q", first["KONG_STATE_DIR"])
	}
	if first["KONG_SERVER_SOCK"] != wantSocket {
		t.Fatalf("KONG_SERVER_SOCK = %q", first["KONG_SERVER_SOCK"])
	}
	if first["KONG_SERVER"] != "unix://"+wantSocket {
		t.Fatalf("KONG_SERVER = %q", first["KONG_SERVER"])
	}

	// A second turn with the same tool env reuses the loaded thread.
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "second", TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	starts, resumes = capture.snapshot()
	if len(starts) != 1 || len(resumes) != 0 {
		t.Fatalf("unchanged tool env made a new request: %d starts, %d resumes", len(starts), len(resumes))
	}
}
