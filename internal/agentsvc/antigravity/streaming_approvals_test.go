//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAntigravityStreamingInterleavingApprovalsQuestionsAndHistory(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	ctx := context.Background()

	// Configure API key auth so client starts immediately.
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestRuntimeKey",
	}); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n"), 0644)

	proj, _, err := svc.AddProject("AgyRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Agy Runtime Test",
		Engine:          agentproto.EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("Session.EffectiveEngine() = %q, want %q", sess.EffectiveEngine(), agentproto.EngineAntigravity)
	}

	// Turn 1:
	// thought #1 -> command approval (acceptForSession) -> second command (auto-approved!) ->
	// file diff tool call -> ask_question elicitation (select_0 + write_in_0) ->
	// thought #2 (chronologically AFTER tools, never merged into thought #1!) -> assistant reply + usage_update.
	secondCmdPrompted := atomic.Bool{}
	var capturedElicitation map[string]any

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "First I will inspect the repository and ask about deployment."},
		})

		// Command #1 permission request -> user grants acceptForSession.
		permRes1, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "cmd-1",
				"title":      "go test ./...",
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": "go test ./...", "Cwd": repoDir},
			},
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
				{"optionId": "allow-always", "name": "Always Allow", "kind": "allow_always"},
				{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		})
		if err != nil {
			return "", err
		}
		if !strings.Contains(string(permRes1), "allow-always") {
			return "", fmt.Errorf("expected allow-always from acceptForSession, got %s", string(permRes1))
		}

		// Command #2 permission request -> should auto-resolve immediately from session approval memory!
		doneCmd2 := make(chan struct{})
		go func() {
			time.Sleep(150 * time.Millisecond)
			select {
			case <-doneCmd2:
			default:
				secondCmdPrompted.Store(true)
			}
		}()
		permRes2, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "cmd-2",
				"title":      "go vet ./...",
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": "go vet ./...", "Cwd": repoDir},
			},
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
				{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		})
		close(doneCmd2)
		if err != nil || !strings.Contains(string(permRes2), "allow-once") {
			return "", fmt.Errorf("expected immediate auto-allow for second command, got %s (%v)", string(permRes2), err)
		}

		// Emit completed command tool call + file diff tool call.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "cmd-1",
			"title":         "go test ./...",
			"kind":          "execute",
			"status":        "completed",
			"rawInput":      map[string]any{"CommandLine": "go test ./...", "Cwd": repoDir},
			"rawOutput":     map[string]any{"output": "ok  example 0.01s\n", "exitCode": 0},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "edit-1",
			"title":         "Edit main.go",
			"kind":          "edit",
			"status":        "completed",
			"locations":     []map[string]any{{"path": filepath.Join(repoDir, "main.go")}},
			"content": []map[string]any{
				{
					"type":    "diff",
					"path":    filepath.Join(repoDir, "main.go"),
					"oldText": "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n",
					"newText": "package main\n\nfunc main() {\n\tprintln(\"new\")\n}\n",
				},
			},
		})

		// Interaction_* permission request -> converted into single-select PendingRequestUserInput Ask Card!
		interRes, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "interaction_001",
				"title":      "Proceed with rollout?",
				"kind":       "other",
			},
			"options": []map[string]any{
				{"optionId": "opt-yes", "name": "Yes, proceed"},
				{"optionId": "opt-no", "name": "Cancel rollout"},
			},
		})
		if err != nil || !strings.Contains(string(interRes), "opt-yes") {
			return "", fmt.Errorf("expected opt-yes from interaction_001 Ask Card, got %s (%v)", string(interRes), err)
		}

		// Elicitation ask_question with select_0 + write_in_0 custom answer.
		elicRaw, err := conn.callClient("elicitation/create", map[string]any{
			"sessionId":     sessionID,
			"mode":          "form",
			"elicitationId": "elic-1",
			"message":       "Choose target region",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"select_0": map[string]any{
						"type":        "string",
						"title":       "Region",
						"description": "Select primary region",
						"enum":        []string{"us-west1", "asia-east1"},
					},
					"write_in_0": map[string]any{
						"type":        "string",
						"description": "Custom region override",
					},
				},
			},
		})
		if err != nil {
			return "", err
		}
		_ = json.Unmarshal(elicRaw, &capturedElicitation)

		// Second thought block AFTER tool calls — must stay separate from first thought block!
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Region confirmed; summarizing changes."},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Updated `main.go` and verified tests."},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "usage_update",
			"used":          4200,
			"size":          1000000,
		})
		return "end_turn", nil
	}

	_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "Update main.go", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	// Wait for command approval request and respond with acceptForSession.
	waitAndRespond := func(wantKind agentproto.PendingRequestKind, dec agentproto.RequestDecision) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			reqs := svc.PendingRequests(sess.ID)
			for _, r := range reqs {
				if r.Kind == wantKind {
					if err := svc.RespondRequest(ctx, sess.ID, r.ID, dec); err != nil {
						t.Fatalf("RespondRequest(%s): %v", wantKind, err)
					}
					return
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pending request kind %q", wantKind)
	}

	waitAndRespond(agentproto.PendingRequestCommandExecution, agentproto.RequestDecision{Action: "acceptForSession"})
	waitAndRespond(agentproto.PendingRequestUserInput, agentproto.RequestDecision{
		Answers: map[string][]string{
			"interaction_001": {"Yes, proceed"},
		},
	})
	waitAndRespond(agentproto.PendingRequestUserInput, agentproto.RequestDecision{
		Answers: map[string][]string{
			"select_0": {"eu-central1-custom"},
		},
	})

	// Wait for turn to settle.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if secondCmdPrompted.Load() {
		t.Fatal("expected second command in same session to auto-approve after acceptForSession")
	}

	contentMap, _ := capturedElicitation["content"].(map[string]any)
	if capturedElicitation["action"] != "accept" || contentMap["write_in_0"] != "eu-central1-custom" {
		t.Fatalf("expected custom answer routed to write_in_0, got %+v", capturedElicitation)
	}

	// Verify HydrateSession preserves exact chronological order:
	// user -> thought #1 -> command -> file_change -> answered_input (x2) -> thought #2 -> assistant (8 items, 2 separate thoughts!)
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != turnID {
		t.Fatalf("unexpected hydrated turns: %+v", hyd.Turns)
	}
	items := hyd.Turns[0].Items
	wantKinds := []string{"user", "thought", "command", "file_change", agentproto.TurnItemKindAnsweredInput, agentproto.TurnItemKindAnsweredInput, "thought", "assistant"}
	if len(items) != len(wantKinds) {
		t.Fatalf("hydrated item kinds = %v (len %d), want %v", itemKinds(items), len(items), wantKinds)
	}
	for i, wk := range wantKinds {
		if items[i].Kind != wk {
			t.Fatalf("item[%d].Kind = %q, want %q (all=%v)", i, items[i].Kind, wk, itemKinds(items))
		}
	}
	if items[4].AnsweredInput == nil || !slices.Contains(items[4].AnsweredInput.Answers["interaction_001"], "Yes, proceed") {
		t.Fatalf("expected interaction_001 answered_input at items[4], got %+v", items[4].AnsweredInput)
	}
	if items[5].AnsweredInput == nil || !slices.Contains(items[5].AnsweredInput.Answers["select_0"], "eu-central1-custom") {
		t.Fatalf("expected select_0 answered_input at items[5], got %+v", items[5].AnsweredInput)
	}
	if !strings.Contains(hyd.TurnDiff, "-	println(\"old\")") || !strings.Contains(hyd.TurnDiff, "+	println(\"new\")") {
		t.Fatalf("expected unified diff in HydrateResult.TurnDiff, got:\n%s", hyd.TurnDiff)
	}
	if hyd.TokenUsage == nil || hyd.TokenUsage.LastTurnTotalTokens != 4200 || hyd.TokenUsage.TotalTokens != 4200 || hyd.TokenUsage.LastInputTokens != 0 {
		t.Fatalf("expected un-broken-down usage_update LastTurnTotalTokens=4200 TotalTokens=4200 LastInputTokens=0, got %+v", hyd.TokenUsage)
	}

	// Verify SideChat creation + ForkSession + RollbackSession.
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: sess.ID,
		Title:           "Side branch",
	})
	if err != nil {
		t.Fatalf("CreateSideChat: %v", err)
	}
	if side.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("sidechat EffectiveEngine = %q, want %q", side.EffectiveEngine(), agentproto.EngineAntigravity)
	}

	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
		SessionID: sess.ID,
		Title:     "Forked Agy",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("forked EffectiveEngine = %q, want %q", forked.EffectiveEngine(), agentproto.EngineAntigravity)
	}
	forkHyd, err := svc.HydrateSession(ctx, forked.ID)
	if err != nil || len(forkHyd.Turns) != 1 {
		t.Fatalf("expected forked session to retain turn history, got (%+v, %v)", forkHyd, err)
	}

	rewound, err := svc.RollbackSession(ctx, forked.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(rewound.Turns) != 0 {
		t.Fatalf("expected 0 turns after rolling back 1 turn, got %d", len(rewound.Turns))
	}

	// Verify SQLite step_type == 17 429 quota outcome marks turn failed with LastError when sqlite3 is available.
	if _, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		curSess, _, _ := svc.FindSession(sess.ID)
		dbPath := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "conversations", curSess.ActiveNativeThreadID()+".db")
		_ = os.Remove(dbPath)
		quotaPayload := []byte("Error 429, Message: Quota exhausted [reason:QUOTA_EXHAUSTED quotaResetDelay:45m], Status: RESOURCE_EXHAUSTED")
		peer.promptHandler = func(_ *mockACPPeerConn, _ string, _ []map[string]any) (string, error) {
			sql := "CREATE TABLE IF NOT EXISTS steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, step_payload blob);\n" +
				"INSERT INTO steps (idx, step_type, step_payload) VALUES (1, 17, X'" + hex.EncodeToString(quotaPayload) + "');\n"
			if out, cErr := exec.Command("sqlite3", dbPath, sql).CombinedOutput(); cErr != nil {
				return "", fmt.Errorf("sqlite3: %v (%s)", cErr, string(out))
			}
			return "end_turn", nil
		}
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Trigger quota check", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(sess.ID)
			if ok && cur.Status == "error" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cur, _, _ := svc.FindSession(sess.ID)
		if cur.Status != "error" || !strings.Contains(cur.LastError, "Antigravity quota") {
			t.Fatalf("expected SQLite 429 quota error on session, got status=%q err=%q", cur.Status, cur.LastError)
		}
	}

	// Verify external Antigravity thread import + transcript.jsonl hydration.
	extDir := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
	extConvDir := filepath.Join(extDir, "conversations")
	extLogDir := filepath.Join(extDir, "brain", "ext-conv-77", ".system_generated", "logs")
	if err := os.MkdirAll(extConvDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extLogDir, 0700); err != nil {
		t.Fatal(err)
	}
	metaRaw, _ := json.Marshal(map[string]any{
		"cwd":       repoDir,
		"title":     "External CLI Investigation",
		"createdAt": "2026-11-19T01:00:00Z",
		"updatedAt": "2026-11-19T02:00:00Z",
	})
	_ = os.WriteFile(filepath.Join(extConvDir, "ext-conv-77.meta"), metaRaw, 0600)
	transcript := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","content":"Explain the router layout."}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","thinking":"Reading router files first.","tool_calls":[{"id":"tc-ext-1","name":"read_file","args":{"Path":"` + filepath.Join(repoDir, "main.go") + `"}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","thinking":"Synthesizing answer.","content":"The router starts in main.go."}`,
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(extLogDir, "transcript.jsonl"), []byte(transcript), 0600)

	imported, snap, err := mustAgyDriver(t, svc).syncExternalThreadsSelected(ctx, proj.ID, true, nil)
	if err != nil {
		t.Fatalf("SyncExternalAntigravityThreads: %v", err)
	}
	if imported != 1 {
		t.Fatalf("imported = %d, want 1", imported)
	}
	var extSessID string
	for _, s := range snap.Sessions {
		if s.ActiveNativeThreadID() == "ext-conv-77" {
			extSessID = s.ID
			if s.EffectiveEngine() != agentproto.EngineAntigravity {
				t.Fatalf("imported session EffectiveEngine = %q, want %q", s.EffectiveEngine(), agentproto.EngineAntigravity)
			}
			break
		}
	}
	if extSessID == "" {
		t.Fatal("imported session ext-conv-77 not found in IndexSnapshot")
	}
	extHyd, err := svc.HydrateSession(ctx, extSessID)
	if err != nil {
		t.Fatalf("HydrateSession(ext): %v", err)
	}
	if len(extHyd.Turns) != 1 {
		t.Fatalf("expected 1 hydrated external turn, got %+v", extHyd.Turns)
	}
	extWantKinds := []string{"user", "thought", "command", "thought", "assistant"}
	if got := itemKinds(extHyd.Turns[0].Items); fmt.Sprint(got) != fmt.Sprint(extWantKinds) {
		t.Fatalf("external hydrated item kinds = %v, want %v", got, extWantKinds)
	}
	if len(extHyd.Turns[0].Items[2].Actions) != 1 || extHyd.Turns[0].Items[2].Actions[0].Kind != "read" {
		t.Fatalf("expected external read_file CommandActionMeta kind=read, got %+v", extHyd.Turns[0].Items[2].Actions)
	}
}


func TestAntigravityT3CodeWireAndIsolationParity(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "leaked-host-project")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "leaked-host-location")
	t.Setenv("AGY_ACP_CCPA_PROJECT", "leaked-ccpa-project")

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()

	// 1. Pre-existing external tokens in ~/.gemini must NEVER be copied or treated as signed-in.
	homeDir := os.Getenv("HOME")
	for _, rel := range []string{
		filepath.Join(".gemini", "oauth_creds.json"),
		filepath.Join(".gemini", "antigravity", "acp_token.json"),
		filepath.Join(".gemini", "antigravity-cli", "acp_token.json"),
	} {
		p := filepath.Join(homeDir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		_ = os.WriteFile(p, []byte(`{"client_id":"ext-cid","client_secret":"ext-sec","refresh_token":"ext-rtok"}`), 0600)
	}
	if st := mustAgyDriver(t, svc).antigravityStatus(ctx); st.Account.SignedIn {
		t.Fatalf("expected external ~/.gemini tokens to remain ignored, got %+v", st.Account)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json")); err == nil {
		t.Fatal("expected Kong profile acp_token.json NOT to be copied from ~/.gemini")
	}

	// 2. oauth-business requires BOTH GCPProject and GCPLocation.
	ownTokenPath := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json")
	_ = os.MkdirAll(filepath.Dir(ownTokenPath), 0700)
	_ = os.WriteFile(ownTokenPath, []byte(`{"client_id":"kong-cid","client_secret":"kong-sec","refresh_token":"kong-rtok","email":"ent@example.com"}`), 0600)

	stBizIncomplete, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:     agentproto.AntigravityAuthOAuthBusiness,
		GCPProject: "ent-proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stBizIncomplete.Account.SignedIn {
		t.Fatalf("expected oauth-business without GCPLocation to stay signed out, got %+v", stBizIncomplete.Account)
	}
	stBizReady, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthBusiness,
		GCPProject:  "ent-proj",
		GCPLocation: "global",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stBizReady.Account.SignedIn {
		t.Fatalf("expected oauth-business with project + location + own token to be ready, got %+v", stBizReady.Account)
	}

	// 3. Conversational turn checks:
	// - settings.json has ONLY `auth` and `gcp` (no `autoUpdate`)
	// - env scrubs GOOGLE_CLOUD_PROJECT / GOOGLE_CLOUD_LOCATION / AGY_ACP_CCPA_PROJECT
	// - initialize negotiates protocolVersion=2, fs.readTextFile=true, clientInfo.name="kong"
	// - model switch uses session/set_config_option(configId="model"), NOT session/set_model
	// - fs/read_text_file serves in-workspace UTF-8 line slices, blocks escapes with -32602, missing with -32002,
	//   and repairs subagent `Running client_view_file` status to completed!
	repoDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("top-secret"), 0600)
	samplePath := filepath.Join(repoDir, "sample.txt")
	_ = os.WriteFile(samplePath, []byte("alpha\nbeta\ngamma\ndelta"), 0644)
	escapeLink := filepath.Join(repoDir, "escape-link.txt")
	_ = os.Symlink(outsideFile, escapeLink)

	proj, _, err := svc.AddProject("ParityRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parity Session",
		Engine:    agentproto.EngineAntigravity,
		Model:     "claude-opus-5-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	var readSlice string
	var escapeCode, symlinkCode, missingCode int

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		rawOK, rpcErr, cErr := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      samplePath,
			"line":      2,
			"limit":     2,
		})
		if cErr != nil || rpcErr != nil {
			return "", fmt.Errorf("read_text_file ok failed: err=%v rpcErr=%v", cErr, rpcErr)
		}
		var okDoc struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(rawOK, &okDoc)
		readSlice = okDoc.Content

		_, escErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      outsideFile,
		})
		if escErr != nil {
			escapeCode = escErr.Code
		}
		_, symErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      escapeLink,
		})
		if symErr != nil {
			symlinkCode = symErr.Code
		}
		_, missErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      filepath.Join(repoDir, "does-not-exist.txt"),
		})
		if missErr != nil {
			missingCode = missErr.Code
		}

		// Simulate Antigravity subagent `client_view_file` tool update stuck in `failed` after we served samplePath.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "sub-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "failed",
			"rawInput":      map[string]any{"Path": samplePath},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Done."},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Check parity", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if readSlice != "beta\ngamma" {
		t.Fatalf("fs/read_text_file slice = %q, want %q", readSlice, "beta\ngamma")
	}
	if escapeCode != -32602 || symlinkCode != -32602 || missingCode != -32002 {
		t.Fatalf("unexpected fs/read_text_file error codes: escape=%d symlink=%d missing=%d", escapeCode, symlinkCode, missingCode)
	}

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 {
		t.Fatalf("HydrateSession: (%+v, %v)", hyd, err)
	}
	var subReadStatus string
	for _, it := range hyd.Turns[0].Items {
		if it.ID == "sub-read-1" {
			subReadStatus = it.Status
		}
	}
	if subReadStatus != "completed" {
		t.Fatalf("expected client_view_file tool status repaired to completed, got %q", subReadStatus)
	}

	peer.mu.Lock()
	initP := peer.lastInitParams
	spawnSpec := peer.lastSpawnSpec
	sessNewReq := peer.lastSessionNewReq
	setCfg := append([]string(nil), peer.setConfigCalls...)
	setMod := append([]string(nil), peer.setModelCalls...)
	peer.mu.Unlock()

	if pv, _ := initP["protocolVersion"].(float64); int(pv) != 2 {
		t.Fatalf("initialize protocolVersion = %v, want 2", initP["protocolVersion"])
	}
	cc, _ := initP["clientCapabilities"].(map[string]any)
	fsCap, _ := cc["fs"].(map[string]any)
	if fsCap["readTextFile"] != true || fsCap["writeTextFile"] != false {
		t.Fatalf("unexpected initialize fs capabilities: %+v", fsCap)
	}
	ci, _ := initP["clientInfo"].(map[string]any)
	if ci["name"] != "kong" {
		t.Fatalf("expected honest clientInfo.name == \"kong\", got %+v", ci)
	}
	if len(setCfg) == 0 || setCfg[0] != "model=claude-opus-5-5" || len(setMod) != 0 {
		t.Fatalf("expected model switch via session/set_config_option only, got setConfig=%v setModel=%v", setCfg, setMod)
	}
	addDirs, _ := sessNewReq["additionalDirectories"].([]any)
	if len(addDirs) != 1 {
		t.Fatalf("expected 1 additionalDirectory (session media dir), got %+v", sessNewReq["additionalDirectories"])
	}

	// Verify settings.json contains ONLY `auth` and `gcp` (never `autoUpdate`), and env scrubs GCP vars.
	settingsRaw, err := os.ReadFile(filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settingsMap map[string]any
	if err := json.Unmarshal(settingsRaw, &settingsMap); err != nil {
		t.Fatal(err)
	}
	if _, hasAuto := settingsMap["autoUpdate"]; hasAuto || len(settingsMap) != 2 {
		t.Fatalf("settings.json must contain only auth and gcp, got: %s", string(settingsRaw))
	}
	for _, entry := range spawnSpec.Env {
		for _, forbidden := range []string{"GOOGLE_CLOUD_PROJECT=", "GOOGLE_CLOUD_LOCATION=", "AGY_ACP_CCPA_PROJECT="} {
			if strings.HasPrefix(entry, forbidden) {
				t.Fatalf("forbidden env %q leaked into agy acp spawn spec", entry)
			}
		}
	}

	// 4. Cold LogoutAntigravity (after recycling live client) invokes `logout` `{}` on a disposable runtime.
	mustAgyDriver(t, svc).recycleAntigravityClient()
	time.Sleep(30 * time.Millisecond)
	peer.mu.Lock()
	beforeLogout := peer.logoutCalls
	peer.mu.Unlock()

	if _, err := mustAgyDriver(t, svc).logout(ctx); err != nil {
		t.Fatalf("cold LogoutAntigravity: %v", err)
	}
	peer.mu.Lock()
	afterLogout := peer.logoutCalls
	peer.mu.Unlock()
	if afterLogout <= beforeLogout {
		t.Fatalf("expected disposable ACP `logout` RPC on cold LogoutAntigravity, before=%d after=%d", beforeLogout, afterLogout)
	}
}

func TestAntigravitySystemPromptAndMCPParityWithT3Code(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}

	// 1. Verify selectAntigravitySessionMCPServers capability negotiation priority: acp > http > stdio (v1 vs v2).
	cfg := agentproto.AntigravitySessionMCPConfig{
		MCPOverHTTP: true,
		StdioServers: []agentproto.AntigravityMCPServer{{
			Name:    "kong",
			Command: "/usr/local/bin/kong",
			Args:    []string{"mcp-bridge"},
			Env:     []agentproto.AntigravityMCPKeyValue{{Name: "KONG_TOKEN", Value: "sec"}},
		}},
		HTTPServers: []agentproto.AntigravityMCPServer{{
			Type:    "http",
			Name:    "kong",
			URL:     "http://127.0.0.1:41234/mcp",
			Headers: []agentproto.AntigravityMCPKeyValue{{Name: "Authorization", Value: "Bearer tok"}},
		}},
		ACPServers: []agentproto.AntigravityMCPServer{{
			Type:     "acp",
			Name:     "kong",
			ServerID: "kong",
		}},
	}
	var initNone, initHTTP, initACP agyInitResult
	initHTTP.AgentCapabilities.MCPCapabilities.HTTP = true
	initACP.AgentCapabilities.MCPCapabilities.HTTP = true
	initACP.AgentCapabilities.MCPCapabilities.ACP = true

	selACP := selectAntigravitySessionMCPServers(initACP, cfg, false)
	if len(selACP) != 1 || selACP[0]["type"] != "acp" || selACP[0]["serverId"] != "kong" {
		t.Fatalf("expected ACP transport priority, got %+v", selACP)
	}
	selHTTP := selectAntigravitySessionMCPServers(initHTTP, cfg, false)
	if len(selHTTP) != 1 || selHTTP[0]["type"] != "http" || selHTTP[0]["url"] != "http://127.0.0.1:41234/mcp" {
		t.Fatalf("expected HTTP transport priority, got %+v", selHTTP)
	}
	selStdioV1 := selectAntigravitySessionMCPServers(initNone, cfg, false)
	if len(selStdioV1) != 1 || selStdioV1[0]["command"] != "/usr/local/bin/kong" {
		t.Fatalf("expected stdio v1 fallback, got %+v", selStdioV1)
	}
	if _, hasType := selStdioV1[0]["type"]; hasType {
		t.Fatalf("expected ACP v1 stdio server to omit type, got %+v", selStdioV1[0])
	}
	selStdioV2 := selectAntigravitySessionMCPServers(initNone, cfg, true)
	if len(selStdioV2) != 1 || selStdioV2[0]["type"] != "stdio" {
		t.Fatalf("expected ACP v2 stdio server to include type=stdio, got %+v", selStdioV2)
	}

	// 2. Verify isAntigravityProfileCleanForHelper matches T3 Code isAntigravityTextGenerationAvailable.
	profDir := t.TempDir()
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected clean profile when hooks.json and mcp_config.json are absent")
	}
	cfgDir := filepath.Join(profDir, "config")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(""), 0600) // CLI 1.5.8 0-byte file
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected 0-byte mcp_config.json to be treated as clean")
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(`{"mcpServers":{}}`), 0600)
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected empty mcpServers object to be treated as clean")
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(`{"mcpServers":{"bad":{"command":"do-not-run"}}}`), 0600)
	if isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected non-empty mcp_config.json to fail helper cleanliness check")
	}

	// 3. End-to-end conversational session tests:
	//    - systemPrompt.append on initialize capability vs fallback when unadvertised
	//    - Turn 1 wraps <kong_instructions> + <user_request> AND appends trailing <runtime_info>
	//    - Turn 2 deduplicates both when mode/model/effort unchanged
	//    - Turn 3 native `/compact` slash command skips all wrappers & <runtime_info>
	//    - Turn 4 after compaction_update(completed) re-delivers both; duplicate compactionId does not re-trigger
	//    - Turn 5 mode switch to read-only re-delivers Read-only instructions
	//    - Conversational session sends HTTP MCP server; disposable RefreshAntigravityModels sends mcpServers=[]
	//    - Global ~/.gemini/config/mcp_config.json is never linked into private GEMINI_HOME
	peer := newMockACPPeer(t)
	peer.initCapabilities = map[string]any{
		"mcpCapabilities": map[string]any{"http": true},
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"systemPrompt": map[string]any{"append": true},
			},
		},
	}

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	globalMCP := filepath.Join(homeDir, ".gemini", "config", "mcp_config.json")
	_ = os.MkdirAll(filepath.Dir(globalMCP), 0700)
	_ = os.WriteFile(globalMCP, []byte(`{"mcpServers":{"global":{"command":"should-stay-isolated"}}}`), 0600)

	binDir := t.TempDir()
	agyBin := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	stateDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		Version:        "test",
		PurePATHOnly:   false,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{
		Service:     svc,
		ConnFactory: peer.factory(),
		MCPProvider: func(_ context.Context, _ agentproto.Session, _ agentproto.Project) agentproto.AntigravitySessionMCPConfig {
			return cfg
		},
	})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	ctx := context.Background()

	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyParityKey",
	}); err != nil {
		t.Fatal(err)
	}

	// Disposable model refresh must pass mcpServers=[] and NO systemPrompt.
	if _, err := mustAgyDriver(t, svc).refreshModels(ctx); err != nil {
		t.Fatalf("RefreshAntigravityModels: %v", err)
	}
	peer.mu.Lock()
	if len(peer.sessionNewReqs) != 1 {
		peer.mu.Unlock()
		t.Fatalf("expected 1 disposable session/new, got %d", len(peer.sessionNewReqs))
	}
	dispReq := peer.sessionNewReqs[0]
	peer.mu.Unlock()
	if dispMCP, _ := dispReq["mcpServers"].([]any); len(dispMCP) != 0 {
		t.Fatalf("disposable refresh must send mcpServers=[], got %+v", dispReq["mcpServers"])
	}
	if _, hasMeta := dispReq["_meta"]; hasMeta {
		t.Fatalf("disposable refresh must omit _meta.systemPrompt, got %+v", dispReq["_meta"])
	}

	// Verify ~/.gemini/config/mcp_config.json was NOT linked into Kong's private GEMINI_HOME.
	if _, err := os.Lstat(filepath.Join(stateDir, "providers", "antigravity", "default", "config", "mcp_config.json")); err == nil {
		t.Fatal("expected private GEMINI_HOME to isolate global mcp_config.json")
	}

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("PromptMCPParity", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Parity",
		Engine:          agentproto.EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var receivedPrompts [][]map[string]any
	var lastPeerConn *mockACPPeerConn
	var activeThreadID string

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		mu.Lock()
		lastPeerConn = conn
		activeThreadID = sessionID
		copied := make([]map[string]any, len(prompt))
		copy(copied, prompt)
		receivedPrompts = append(receivedPrompts, copied)
		mu.Unlock()
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "OK"},
		})
		return "end_turn", nil
	}

	runTurnAndWait := func(text string, opts agentproto.TurnOptions) []map[string]any {
		t.Helper()
		mu.Lock()
		before := len(receivedPrompts)
		mu.Unlock()
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, text, opts); err != nil {
			t.Fatalf("StartTurn(%q): %v", text, err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(sess.ID)
			if ok && cur.Status == "idle" {
				mu.Lock()
				n := len(receivedPrompts)
				mu.Unlock()
				if n > before {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(receivedPrompts) <= before {
			t.Fatalf("turn %q did not reach mock ACP peer", text)
		}
		return receivedPrompts[len(receivedPrompts)-1]
	}

	// Turn 1: first turn wraps <kong_instructions> + <user_request> and appends trailing <runtime_info>.
	p1 := runTurnAndWait("Inspect main.go", agentproto.TurnOptions{})
	if len(p1) != 2 {
		t.Fatalf("Turn 1 expected 2 text blocks (wrapped prompt + runtime_info), got %+v", p1)
	}
	t1Main, _ := p1[0]["text"].(string)
	t1Info, _ := p1[1]["text"].(string)
	if !strings.Contains(t1Main, "<kong_instructions>") || !strings.Contains(t1Main, "## Kong interaction mode: Default") || !strings.Contains(t1Main, "<user_request>\nInspect main.go\n</user_request>") {
		t.Fatalf("Turn 1 unexpected prompt wrapper:\n%s", t1Main)
	}
	if !strings.Contains(t1Info, "<runtime_info>") || !strings.Contains(t1Info, "you are running in Kong through the Antigravity harness") || !strings.Contains(t1Info, "gemini-4-carbon") {
		t.Fatalf("Turn 1 unexpected runtime_info:\n%s", t1Info)
	}
	// Verify conversational session/new passed HTTP MCP server negotiated from mcpCapabilities.http=true.
	peer.mu.Lock()
	convReq := peer.lastSessionNewReq
	peer.mu.Unlock()
	convMCP, _ := convReq["mcpServers"].([]any)
	if len(convMCP) != 1 {
		t.Fatalf("expected 1 negotiated HTTP MCP server on conversational session/new, got %+v", convReq["mcpServers"])
	}
	firstMCP, _ := convMCP[0].(map[string]any)
	if firstMCP["type"] != "http" || firstMCP["url"] != "http://127.0.0.1:41234/mcp" {
		t.Fatalf("expected HTTP MCP server entry, got %+v", firstMCP)
	}
	// Verify hydrated user item keeps raw prompt text without XML wrappers.
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 || hyd.Turns[0].Items[0].Text != "Inspect main.go" {
		t.Fatalf("expected raw user text in hydration, got %+v err=%v", hyd.Turns, err)
	}

	// Turn 2: unchanged state deduplicates both <kong_instructions> and <runtime_info>.
	p2 := runTurnAndWait("Second turn", agentproto.TurnOptions{})
	if len(p2) != 1 || p2[0]["text"] != "Second turn" {
		t.Fatalf("Turn 2 expected bare prompt without repeated instructions, got %+v", p2)
	}

	// Turn 3: native `/` slash command bypasses all wrappers & <runtime_info> even on mode change.
	p3 := runTurnAndWait("/compact keep summary", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p3) != 1 || p3[0]["text"] != "/compact keep summary" {
		t.Fatalf("Turn 3 native slash command must remain unwrapped, got %+v", p3)
	}

	// Emit idle compaction_update(completed) twice with the same compactionId -> must mark compacted once!
	mu.Lock()
	connRef := lastPeerConn
	tid := activeThreadID
	mu.Unlock()
	for i := 0; i < 2; i++ {
		connRef.sendUpdate(tid, map[string]any{
			"sessionUpdate": "compaction_update",
			"compactionId":  "cmp-1",
			"status":        "completed",
		})
	}
	time.Sleep(40 * time.Millisecond)

	// Turn 4: after compaction + Read-only mode switch, re-delivers BOTH Read-only instructions AND <runtime_info>!
	p4 := runTurnAndWait("Check diff", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p4) != 2 {
		t.Fatalf("Turn 4 after compaction expected 2 blocks, got %+v", p4)
	}
	if main4, _ := p4[0]["text"].(string); !strings.Contains(main4, "## Kong interaction mode: Read-only") {
		t.Fatalf("Turn 4 expected Read-only mode instructions, got:\n%s", main4)
	}
	if info4, _ := p4[1]["text"].(string); !strings.Contains(info4, "<runtime_info>") {
		t.Fatalf("Turn 4 expected re-delivered <runtime_info>, got:\n%s", info4)
	}

	// Turn 5: same Read-only state with no new compaction -> deduplicated again!
	p5 := runTurnAndWait("Still read-only", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p5) != 1 || p5[0]["text"] != "Still read-only" {
		t.Fatalf("Turn 5 expected deduplicated prompt after compaction consumed, got %+v", p5)
	}

	// 4. Verify Creation Mode session: uses _meta.antigravity.systemPrompt.append when advertised,
	//    and falls back to <kong_instructions> when unadvertised.
	createProj, createSess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation Parity", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.Store().UpdateSession(createSess.ID, func(st *agentproto.Session) {
		st.UserSelection.Driver = agentproto.DriverACP
		st.UserSelection.ProviderInstanceID = "acp:antigravity"
		st.UserSelection.Model = "gemini-4-carbon"
	})
	if err != nil {
		t.Fatal(err)
	}
	sess = createSess
	_ = createProj
	pCreateAdv := runTurnAndWait("Build feature", agentproto.TurnOptions{})
	peer.mu.Lock()
	createNewAdv := peer.lastSessionNewReq
	peer.mu.Unlock()
	metaAdv, _ := createNewAdv["_meta"].(map[string]any)
	agyAdv, _ := metaAdv["antigravity"].(map[string]any)
	if sp, _ := agyAdv["systemPrompt"].(map[string]any); sp == nil || !strings.Contains(fmt.Sprint(sp["append"]), "Creation Mode") {
		t.Fatalf("expected Creation Mode instructions in _meta.antigravity.systemPrompt.append, got %+v", createNewAdv["_meta"])
	}
	if tMain, _ := pCreateAdv[0]["text"].(string); strings.Contains(tMain, "Creation Mode engineering agent") {
		t.Fatalf("expected Creation Mode instructions NOT duplicated in prompt when systemPrompt.append is advertised")
	}

	// Now disable systemPrompt.append advertisement, start a fresh client & new Creation session, verify fallback!
	peer.mu.Lock()
	peer.initCapabilities = map[string]any{}
	peer.mu.Unlock()
	mustAgyDriver(t, svc).recycleAntigravityClient()
	time.Sleep(30 * time.Millisecond)
	_, _, _ = svc.Store().UpdateSession(createSess.ID, func(st *agentproto.Session) {
		st.ProviderThreads = nil
		st.ActiveThreadRef = ""
		if st.SideChat != nil {
			st.SideChat.ContextDelivered = false
		}
	})
	pCreateFB := runTurnAndWait("Build fallback", agentproto.TurnOptions{})
	peer.mu.Lock()
	createNewFB := peer.lastSessionNewReq
	peer.mu.Unlock()
	if metaFB, ok := createNewFB["_meta"].(map[string]any); ok {
		if agyFB, ok2 := metaFB["antigravity"].(map[string]any); ok2 {
			if _, hasSP := agyFB["systemPrompt"]; hasSP {
				t.Fatalf("expected no _meta.antigravity.systemPrompt when unadvertised, got %+v", createNewFB["_meta"])
			}
		}
	}
	if tFB, _ := pCreateFB[0]["text"].(string); !strings.Contains(tFB, "Creation Mode engineering agent") {
		t.Fatalf("expected Creation Mode instructions to fall back into <kong_instructions> when unadvertised, got:\n%s", tFB)
	}
}


func TestAntigravityTurnObservesStepsSettlesSchedulerAndPreservesUserSelection(t *testing.T) {
	peer := newMockACPPeer(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       t.TempDir(),
		Version:        "test",
		PurePATHOnly:   false,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{
		Service:     svc,
		ConnFactory: peer.factory(),
	})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	ctx := context.Background()

	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyOrchKey",
	}); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("AgyOrch", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	// Session's persisted UserSelection is Codex (gpt-5.4); scheduler overrides turn to Antigravity.
	sess, _, err := svc.CreateSession(proj.ID, "AgyOrchSess", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled: true,
			Phase:   "plan",
		}
	}); err != nil {
		t.Fatal(err)
	}

	execOverride := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		Driver:             agentproto.DriverACP,
		ProviderInstanceID: "acp:antigravity",
		Model:              "gemini-4-carbon",
		Effort:             "high",
	}
	mod := &agyMockSettledModule{
		nextAction: agentsvc.SettledAction{
			Kind:            agentsvc.SettledContinueTurn,
			Tier:            agentsvc.TierIntraTurnPhase,
			NextPrompt:      "Execute plan now",
			ProfileOverride: &execOverride,
		},
	}
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mod)
	svc.SetHookChain(hc)

	var (
		mu          sync.Mutex
		promptCount int
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		mu.Lock()
		promptCount++
		n := promptCount
		mu.Unlock()
		if n == 2 {
			// Emit a completed command tool call + completed compaction on the executor turn.
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "tc-cmd-1",
				"kind":          "execute",
				"title":         "go test ./...",
				"status":        "completed",
				"rawInput":      map[string]any{"CommandLine": "go test ./..."},
				"rawOutput":     map[string]any{"exitCode": 0, "output": "ok"},
			})
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "compaction_update",
				"compactionId":  "cmp-agy-1",
				"status":        "completed",
			})
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": fmt.Sprintf("Done turn %d", n)},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurn(ctx, sess.ID, "Plan and run", "", ""); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mod.mu.Lock()
		settledN := len(mod.settled)
		mod.mu.Unlock()
		if settledN >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mod.mu.Lock()
	gotSettled := append([]agentsvc.TurnOutcome(nil), mod.settled...)
	gotSteps := append([]agentsvc.StepEvent(nil), mod.steps...)
	mod.mu.Unlock()

	if len(gotSettled) != 2 {
		t.Fatalf("expected 2 OnTurnSettled callbacks (plan + auto-continued execute), got %d (%+v)", len(gotSettled), gotSettled)
	}
	hasCmdStep := false
	hasCmpStep := false
	for _, st := range gotSteps {
		if st.Kind == agentsvc.StepKindCommand && st.Command == "go test ./..." {
			hasCmdStep = true
		}
		if st.Kind == agentsvc.StepKindCompaction {
			hasCmpStep = true
		}
	}
	if !hasCmdStep || !hasCmpStep {
		t.Fatalf("expected both StepKindCommand and StepKindCompaction observed on Antigravity turn, got %+v", gotSteps)
	}

	// Verify persisted UserSelection was NOT overwritten by scheduled Antigravity ProfileOverride.
	cur, _, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	if cur.UserSelection.Driver != agentproto.DriverCodex || cur.UserSelection.Model != "gpt-5.4" {
		t.Fatalf("expected persisted UserSelection untouched (codex/gpt-5.4), got %+v", cur.UserSelection)
	}
}


func TestAntigravityImmediateClientViewFileCompletion(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		evMu         sync.Mutex
		completedEvs []agentproto.SessionEvent
	)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "item_completed" && ev.ItemID == "sub-open-read-1" {
			evMu.Lock()
			completedEvs = append(completedEvs, ev)
			evMu.Unlock()
		}
	})
	writeMockAntigravityToken(t, stateDir)
	ctx := context.Background()

	repoDir := t.TempDir()
	targetFile := filepath.Join(repoDir, "notes.txt")
	if err := os.WriteFile(targetFile, []byte("line1\nline2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("ReadImmediateRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Immediate Client Read",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	immediateCompletedObserved := atomic.Bool{}
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		// 1. Send open `client_view_file` tool_call FIRST.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "sub-open-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "in_progress",
			"rawInput":      map[string]any{"Path": targetFile},
		})
		time.Sleep(40 * time.Millisecond)

		// 2. Serve fs/read_text_file SECOND -> Kong must emit item_completed immediately.
		if _, rpcErr, cErr := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      targetFile,
		}); cErr != nil || rpcErr != nil {
			return "", fmt.Errorf("fs/read_text_file failed: err=%v rpcErr=%v", cErr, rpcErr)
		}

		// Verify completion arrived BEFORE the turn finishes (and even if agy later sends stale failed).
		waitUntil := time.Now().Add(time.Second)
		for time.Now().Before(waitUntil) {
			evMu.Lock()
			n := len(completedEvs)
			evMu.Unlock()
			if n > 0 {
				immediateCompletedObserved.Store(true)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 3. Late stale `failed` update must NOT revert the already-repaired completed status.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "sub-open-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "failed",
			"rawInput":      map[string]any{"Path": targetFile},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Read done."},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Read notes", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !immediateCompletedObserved.Load() {
		t.Fatal("expected item_completed for sub-open-read-1 to fire immediately upon fs/read_text_file")
	}
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 {
		t.Fatalf("HydrateSession: (%+v, %v)", hyd, err)
	}
	var gotStatus string
	for _, it := range hyd.Turns[0].Items {
		if it.ID == "sub-open-read-1" {
			gotStatus = it.Status
		}
	}
	if gotStatus != "completed" {
		t.Fatalf("expected hydrated sub-open-read-1 status == completed, got %q", gotStatus)
	}
}


