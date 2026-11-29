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

// newTitleEventHarness builds a service whose app-server answers title samples
// with sampleReply, and records the title events it reports.
func newTitleEventHarness(t *testing.T, sampleReply func(ctx context.Context, req agentsvc.MockJSONRPCRequest, params threadSampleParams) (agentsvc.MockJSONRPCResponse, bool, error)) (*agentsvc.Service, string, func() []agentproto.TitleEvent) {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := &codexMockTransport{}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "thread/sample":
			var p threadSampleParams
			_ = json.Unmarshal(req.Params, &p)
			return sampleReply(ctx, req, p)
		case "thread/name/set":
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})

	var (
		mu     sync.Mutex
		events []agentproto.TitleEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      tmp,
		ServerVersion: "0.169.0",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "mock-codex", nil
		},
		OnTitleEvent: func(ev agentproto.TitleEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := codex.NewDriver(codex.Options{Service: svc})
	svc.RegisterDriver(drv)
	t.Cleanup(func() { _ = svc.Close() })
	if err := drv.EnsureProcessReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	takeEvents := func() []agentproto.TitleEvent {
		mu.Lock()
		defer mu.Unlock()
		out := append([]agentproto.TitleEvent(nil), events...)
		events = nil
		return out
	}
	return svc, repoDir, takeEvents
}

func seedThreadSession(t *testing.T, svc *agentsvc.Service, repoDir, title string) agentproto.Session {
	t.Helper()
	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, title, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("thr-title")
	}); err != nil {
		t.Fatal(err)
	}
	return sess
}

func waitTitleEvent(t *testing.T, take func() []agentproto.TitleEvent, wantStatus string) agentproto.TitleEvent {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range take() {
			if ev.Status == wantStatus {
				return ev
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a %q title event", wantStatus)
	return agentproto.TitleEvent{}
}

func TestRegenerateSessionTitleCapsPreviousTitleInPrompt(t *testing.T) {
	var (
		mu     sync.Mutex
		prompt string
	)
	svc, repoDir, takeEvents := newTitleEventHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, p threadSampleParams) (agentsvc.MockJSONRPCResponse, bool, error) {
		mu.Lock()
		prompt = p.Prompt
		mu.Unlock()
		b, _ := json.Marshal(map[string]any{
			"responseId":   "title-1",
			"sourceTurnId": p.ExpectedTurnID,
			"text":         "新的标题",
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})

	longTitle := strings.Repeat("很长的旧标题", 500)
	sess := seedThreadSession(t, svc, repoDir, longTitle)
	if _, _, err := svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	waitTitleEvent(t, takeEvents, agentproto.TitleStatusUpdated)

	mu.Lock()
	got := prompt
	mu.Unlock()
	if got == "" {
		t.Fatal("expected a title sample prompt")
	}
	if n := len([]rune(got)); n > 2600 {
		t.Fatalf("regeneration prompt carries the whole previous title: %d runes", n)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("expected a shortened previous title, got %q", got[:min(len(got), 300)])
	}
	if strings.Contains(got, strings.Repeat("很长的旧标题", 60)) {
		t.Fatal("previous title was not capped")
	}
}

func TestManualTitleFailureReportsEvent(t *testing.T) {
	svc, repoDir, takeEvents := newTitleEventHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, _ threadSampleParams) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Error: &agentsvc.MockJSONRPCError{Code: -32000, Message: "sample failed"}}, true, nil
	})

	sess := seedThreadSession(t, svc, repoDir, "旧标题")
	if _, _, err := svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	ev := waitTitleEvent(t, takeEvents, agentproto.TitleStatusFailed)
	if ev.SessionID != sess.ID || ev.Kind != agentproto.TitleEventSingle {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if !strings.Contains(ev.Error, "sample failed") {
		t.Fatalf("expected the sample error to reach the client, got %q", ev.Error)
	}
	if cur, _, _ := svc.FindSession(sess.ID); cur.TitlePending || cur.Title != "旧标题" {
		t.Fatalf("expected a cleared pending state and unchanged title, got %+v", cur)
	}
}

func TestManualTitleUnchangedReportsEvent(t *testing.T) {
	svc, repoDir, takeEvents := newTitleEventHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, p threadSampleParams) (agentsvc.MockJSONRPCResponse, bool, error) {
		b, _ := json.Marshal(map[string]any{
			"responseId":   "title-1",
			"sourceTurnId": p.ExpectedTurnID,
			"text":         "旧标题",
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})

	sess := seedThreadSession(t, svc, repoDir, "旧标题")
	if _, _, err := svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	ev := waitTitleEvent(t, takeEvents, agentproto.TitleStatusUnchanged)
	if ev.SessionID != sess.ID {
		t.Fatalf("unexpected event: %+v", ev)
	}
}
