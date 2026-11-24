package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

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
		if got := sanitizeGeneratedSessionTitle(tc.raw); got != tc.want {
			t.Fatalf("sanitize(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestAutoSessionTitleGeneration(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		mu          sync.Mutex
		samples     []threadSampleParams
		upstreamSet []string
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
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
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/name/set":
			var p protocol.ThreadSetNameParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			upstreamSet = append(upstreamSet, p.Name)
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, err := New(Options{
		StateDir:      tmp,
		ServerVersion: "0.169.0",
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.ConfigureExperimental(ExperimentalConfig{PromptSuggestions: true})

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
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
	tr.emitNotify(context.Background(), protocol.NotifyTurnCompleted, map[string]any{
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
	if gotSamples[0].Prompt != SessionTitlePrompt || gotSamples[0].Effort != "low" || gotSamples[0].ExpectedTurnID != "turn-m2-1" {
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
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		mu      sync.Mutex
		samples []threadSampleParams
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-m2-2", "status": "inProgress", "items": []any{}},
					map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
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
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, err := New(Options{
		StateDir:      tmp,
		ServerVersion: "0.169.0",
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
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

func waitSessionTitle(t *testing.T, svc *Service, sessionID, want string) {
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
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		mu       sync.Mutex
		samples  []threadSampleParams
		nameSets []string
	)
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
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
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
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
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/name/set":
			var p protocol.ThreadSetNameParams
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			nameSets = append(nameSets, p.Name)
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, err := New(Options{
		StateDir:      tmp,
		ServerVersion: "0.169.0",
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	src, _, err := svc.CreateSession(proj.ID, "Source Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), src.ID, "original request", "", ""); err != nil {
		t.Fatal(err)
	}
	forked, _, err := svc.ForkSession(context.Background(), ForkSessionOptions{SessionID: src.ID})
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

	svc.markThreadLoaded(forked.ActiveNativeThreadID())
	if _, _, err := svc.StartTurn(context.Background(), forked.ID, "try a new cache strategy", "", ""); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), protocol.NotifyTurnCompleted, map[string]any{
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
