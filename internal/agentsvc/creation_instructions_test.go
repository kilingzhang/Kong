package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCreationRolePersistenceAndDeveloperInstructions(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := filepath.Join(stateDir, "creation", "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		capturedInstr   []string
		capturedMethods []string
	)
	tr := &codexMockTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		mu.Lock()
		capturedMethods = append(capturedMethods, req.Method)
		mu.Unlock()
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{
				"id": "gpt-5.4", "model": "gpt-5.4", "displayName": "GPT-5.4", "isDefault": true,
				"defaultReasoningEffort": "medium",
			}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start", "thread/resume":
			var p struct {
				DeveloperInstructions string `json:"developerInstructions"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			capturedInstr = append(capturedInstr, p.DeveloperInstructions)
			seq := len(capturedInstr)
			mu.Unlock()
			thID := "th-self-1"
			if seq > 1 {
				thID = "th-normal-2"
			}
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": thID, "projectId": nil, "sessionId": "sess-wire-1", "cliVersion": "1.0.0", "createdAt": 1700000000,
					"cwd": repoDir, "modelProvider": "openai", "preview": "", "source": "exec",
					"status": map[string]any{"type": "idle"}, "turns": []any{}, "updatedAt": 1700000000, "ephemeral": false,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		CreationModeEnabled: func() bool { return true },
		StateDir:            stateDir,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	proj, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation Mode", false)
	if err != nil {
		t.Fatalf("EnsureCreationSession: %v", err)
	}
	if !proj.IsCreation() || !sess.IsCreation() || proj.Name != agentproto.CreationProjectName {
		t.Fatalf("expected IsCreation project (%q) & session, got proj=%+v sess=%+v", agentproto.CreationProjectName, proj, sess)
	}
	if sess.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("new Creation Mode session runtime mode = %q, want full access", sess.RuntimeMode)
	}

	// Reusing without createNew returns the exact same session.
	_, sessAgain, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation Mode", false)
	if err != nil || sessAgain.ID != sess.ID {
		t.Fatalf("expected session reuse, got %q vs %q (err=%v)", sessAgain.ID, sess.ID, err)
	}

	// Creating a second session under the Creation Mode project automatically inherits Role=creation and developer instructions.
	sess2, _, err := svc.CreateSession(proj.ID, "Second Kong Chat", "", "")
	if err != nil {
		t.Fatalf("CreateSession on creation project: %v", err)
	}
	if sess2.ID == sess.ID || !sess2.IsCreation() {
		t.Fatalf("expected distinct second creation session, got %+v (first=%+v)", sess2, sess)
	}

	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "Add badge", "", ""); err != nil {
		t.Fatalf("StartTurn creation: %v", err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess2.ID, "Add shortcut", "", ""); err != nil {
		t.Fatalf("StartTurn second creation: %v", err)
	}

	// Normal session must NOT receive creation instructions.
	normalDir := filepath.Join(stateDir, "normal-proj")
	_ = os.MkdirAll(normalDir, 0o755)
	nProj, _, err := svc.AddProject("Normal", normalDir)
	if err != nil {
		t.Fatal(err)
	}
	if nProj.IsCreation() {
		t.Fatalf("normal project should not be IsCreation")
	}
	nSess, _, err := svc.CreateSession(nProj.ID, "Regular", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), nSess.ID, "Hi", "", ""); err != nil {
		t.Fatalf("StartTurn normal: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(capturedInstr) < 3 {
		t.Fatalf("expected >= 3 thread starts (methods=%v), got %d", capturedMethods, len(capturedInstr))
	}
	for i := 0; i < 2; i++ {
		if !strings.Contains(capturedInstr[i], "cmd/kong-host/") || !strings.Contains(capturedInstr[i], repoDir) || !strings.Contains(capturedInstr[i], "locales/en.json") {
			t.Fatalf("missing safety/i18n instructions in creation thread/start[%d]:\n%s", i, capturedInstr[i])
		}
	}
	if strings.Contains(capturedInstr[2], "cmd/kong-host/") || strings.Contains(capturedInstr[2], "locales/en.json") {
		t.Fatalf("normal session should not receive creation DeveloperInstructions, got %q", capturedInstr[2])
	}
	if !strings.Contains(capturedInstr[2], "render_html") {
		t.Fatalf("normal root session should receive visual answer guidance, got %q", capturedInstr[2])
	}

	// Reload store from disk and verify project Meta + session Role survived.
	reloaded, err := agentsvc.NewStore(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatal(err)
	}
	rSess, rProj, ok := reloaded.FindSession(sess.ID)
	if !ok || !rSess.IsCreation() || !rProj.IsCreation() {
		t.Fatalf("reloaded creation metadata lost: ok=%v sess=%+v proj=%+v", ok, rSess, rProj)
	}
	rSess2, _, ok2 := reloaded.FindSession(sess2.ID)
	if !ok2 || !rSess2.IsCreation() {
		t.Fatalf("reloaded second creation session lost: ok=%v sess=%+v", ok2, rSess2)
	}
}

func TestVisualAnswerGuidanceReachesRootSessionsOnly(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	root := agentproto.Session{ID: "sess-root"}
	child := agentproto.Session{ID: "sess-child", Lineage: agentproto.SessionLineage{ParentSessionID: "sess-root"}}
	side := agentproto.Session{ID: "sess-side", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting}}

	composers := []struct {
		name  string
		build func(agentproto.Session) string
	}{
		{"base", func(s agentproto.Session) string {
			return svc.SessionBaseInstructions(s, agentproto.Project{})
		}},
		{"session developer instructions", func(s agentproto.Session) string {
			return svc.ComposeSessionDeveloperInstructions(s, agentproto.Project{})
		}},
		{"codex developer instructions", func(s agentproto.Session) string {
			got, _ := svc.ComposeCodexDeveloperInstructions(s, agentproto.Project{}, agentsvc.TurnPlan{}, agentproto.ExecutionProfile{})
			return got
		}},
	}
	for _, c := range composers {
		if got := c.build(root); !strings.Contains(got, "render_html") || !strings.Contains(got, "chart") {
			t.Fatalf("%s root instructions missing visual guidance: %q", c.name, got)
		} else if !strings.Contains(got, "remote_control") {
			t.Fatalf("%s root instructions leave system popups to the user: %q", c.name, got)
		}
		if got := c.build(child); strings.Contains(got, "render_html") || strings.Contains(got, "remote_control") {
			t.Fatalf("%s child instructions name tools it lacks: %q", c.name, got)
		}
		if got := c.build(side); strings.Contains(got, "render_html") {
			t.Fatalf("%s sidechat instructions should not advertise render_html: %q", c.name, got)
		}
	}
}
