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
	"time"
)

type threadSampleParams struct {
	ThreadID       string `json:"threadId"`
	ExpectedTurnID string `json:"expectedTurnId"`
	Prompt         string `json:"prompt"`
	Effort         string `json:"effort,omitempty"`
}

func TestSanitizeGeneratedSessionTitle(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`  "Fix session title fallback"  `, "Fix session title fallback"},
		{"Title: **修复会话标题显示**\n", "修复会话标题显示"},
		{"### 排查会话标题来源", "排查会话标题来源"},
		{`{"title":"Regenerate session titles"}`, "Regenerate session titles"},
		{"New thread", ""},
		{"", ""},
		{"fix the session list title...", "fix the session list title"},
		{strings.Repeat("很长", 40), strings.Repeat("很长", 21) + "很…"},
	}
	for _, tc := range cases {
		if got := agentsvc.SanitizeGeneratedSessionTitle(tc.raw); got != tc.want {
			t.Fatalf("sanitize(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func newSessionTitleTestHarness(t *testing.T, handler func(context.Context, agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error)) (*agentsvc.Service, *codexMockTransport, agentproto.Project) {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &codexMockTransport{}
	m2BaseTransportHandlers(repoDir, tr, handler)

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      tmp,
		ServerVersion: "0.169.0",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	return svc, tr, proj
}

func TestAutoSessionTitleGeneration(t *testing.T) {
	var (
		mu          sync.Mutex
		samples     []threadSampleParams
		upstreamSet []string
	)
	svc, tr, proj := newSessionTitleTestHarness(t, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/sample":
			var p threadSampleParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			samples = append(samples, p)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"responseId":   "title-1",
				"sourceTurnId": p.ExpectedTurnID,
				"text":         "  修复会话标题显示  ",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/name/set":
			var p struct {
				ThreadID string `json:"threadId"`
				Name     string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			upstreamSet = append(upstreamSet, p.Name)
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	svc.ConfigureExperimental(agentproto.ExperimentalConfig{PromptSuggestions: true})
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "首句标题",
		TitleAuto: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sess.TitleAuto {
		t.Fatal("expected new session title to be marked auto")
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "排查会话标题", "", ""); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})

	waitSessionTitle(t, svc, sess.ID, "修复会话标题显示")

	var gotSamples []threadSampleParams
	var gotSet []string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotSamples = append([]threadSampleParams(nil), samples...)
		gotSet = append([]string(nil), upstreamSet...)
		mu.Unlock()
		if len(gotSet) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(gotSamples) != 1 {
		t.Fatalf("expected exactly 1 title sample and no prompt suggestion, got %+v", gotSamples)
	}
	if gotSamples[0].Prompt != agentsvc.SessionTitlePrompt || gotSamples[0].Effort != "low" || gotSamples[0].ExpectedTurnID != "turn-m2-1" {
		t.Fatalf("unexpected title sample params: %+v", gotSamples[0])
	}
	if len(gotSet) != 1 || gotSet[0] != "修复会话标题显示" {
		t.Fatalf("expected generated title to be written upstream, got %v", gotSet)
	}
	updated, _, found := svc.FindSession(sess.ID)
	if !found || updated.TitleAuto || updated.TitlePending {
		t.Fatalf("expected settled generated title, got %+v", updated)
	}
}

func TestRegenerateSessionTitleUsesConversation(t *testing.T) {
	var (
		mu      sync.Mutex
		samples []threadSampleParams
	)
	svc, _, proj := newSessionTitleTestHarness(t, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-m2-2", "status": "inProgress", "items": []any{}},
					map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/sample":
			var p threadSampleParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			samples = append(samples, p)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"responseId":   "title-2",
				"sourceTurnId": p.ExpectedTurnID,
				"text":         "整理会话标题生成逻辑",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	sess, _, err := svc.CreateSession(proj.ID, "旧标题", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "整理标题", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	waitSessionTitle(t, svc, sess.ID, "整理会话标题生成逻辑")

	mu.Lock()
	got := append([]threadSampleParams(nil), samples...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("expected 1 regeneration sample, got %d", len(got))
	}
	if !strings.Contains(got[0].Prompt, "旧标题") || got[0].ExpectedTurnID != "turn-m2-1" {
		t.Fatalf("unexpected regeneration params: %+v", got[0])
	}
}

func waitSessionTitle(t *testing.T, svc *agentsvc.Service, sessionID, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess, _, ok := svc.FindSession(sessionID); ok && strings.TrimSpace(sess.Title) == want && !sess.TitlePending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	sess, _, _ := svc.FindSession(sessionID)
	t.Fatalf("timed out waiting for title %q, got %+v", want, sess)
}

func TestForkSessionGeneratesTitleAfterFirstMessage(t *testing.T) {
	var (
		mu       sync.Mutex
		samples  []threadSampleParams
		nameSets []string
		repoDir  string
	)
	svc, tr, proj := newSessionTitleTestHarness(t, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/fork":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-forked-1", repoDir, []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/sample":
			var p threadSampleParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			samples = append(samples, p)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"responseId":   "title-fork",
				"sourceTurnId": p.ExpectedTurnID,
				"text":         "缓存方案新分支",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/name/set":
			var p struct {
				ThreadID string `json:"threadId"`
				Name     string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			nameSets = append(nameSets, p.Name)
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	repoDir = proj.RootPath
	src, _, err := svc.CreateSession(proj.ID, "Source Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), src.ID, "original request", "", ""); err != nil {
		t.Fatal(err)
	}
	forked, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{SessionID: src.ID})
	if err != nil {
		t.Fatal(err)
	}
	if forked.Title != "Source Session (Fork)" || !forked.TitleAuto {
		t.Fatalf("expected a placeholder fork title marked auto, got %+v", forked)
	}
	mu.Lock()
	if len(nameSets) != 0 {
		t.Fatalf("placeholder fork title must not be written upstream, got %v", nameSets)
	}
	mu.Unlock()

	if _, _, err := svc.StartTurn(context.Background(), forked.ID, "try a new cache strategy", "", ""); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": forked.ActiveNativeThreadID(),
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	waitSessionTitle(t, svc, forked.ID, "缓存方案新分支")

	mu.Lock()
	gotSamples := append([]threadSampleParams(nil), samples...)
	gotNames := append([]string(nil), nameSets...)
	mu.Unlock()
	if len(gotSamples) != 1 {
		t.Fatalf("expected 1 fork title sample, got %+v", gotSamples)
	}
	if !strings.Contains(gotSamples[0].Prompt, "Source Session") || !strings.Contains(gotSamples[0].Prompt, "fork") {
		t.Fatalf("fork prompt lost its source context: %q", gotSamples[0].Prompt)
	}
	if len(gotNames) != 1 || gotNames[0] != "缓存方案新分支" {
		t.Fatalf("expected generated fork title upstream, got %v", gotNames)
	}
}
