package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type promptSuggestionTestEnv struct {
	svc      *agentsvc.Service
	tr       *codexMockTransport
	stateDir string
	repoDir  string
	eventsCh chan agentproto.SessionEvent
}

func newPromptSuggestionTestEnv(
	t *testing.T,
	serverVersion string,
	onEvent func(agentproto.SessionEvent),
	handler func(repoDir string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error),
) promptSuggestionTestEnv {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := &codexMockTransport{}
	var extra func(context.Context, agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error)
	if handler != nil {
		extra = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			return handler(repoDir, ctx, req)
		}
	}
	m2BaseTransportHandlers(repoDir, tr, extra)

	var eventsCh chan agentproto.SessionEvent
	if onEvent == nil {
		eventsCh = make(chan agentproto.SessionEvent, 32)
		onEvent = func(ev agentproto.SessionEvent) {
			eventsCh <- ev
		}
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       tmp,
		ServerVersion:  serverVersion,
		OnSessionEvent: onEvent,
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	return promptSuggestionTestEnv{svc: svc, tr: tr, stateDir: tmp, repoDir: repoDir, eventsCh: eventsCh}
}

func TestPromptSuggestionSamplingAndGating(t *testing.T) {
	ctx := context.Background()

	t.Run("default off sends no thread/sample requests", func(t *testing.T) {
		var (
			mu          sync.Mutex
			sampleCalls int
		)
		env := newPromptSuggestionTestEnv(t, "0.169.0", nil, func(_ string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			if req.Method == "thread/sample" {
				mu.Lock()
				sampleCalls++
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{"responseId": "r1", "sourceTurnId": "turn-m2-1", "text": "Run tests"})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
			return agentsvc.MockJSONRPCResponse{}, false, nil
		})
		svc, tr, repoDir := env.svc, env.tr, env.repoDir

		if svc.PromptSuggestionsEnabled() {
			t.Fatal("expected prompt suggestions disabled by default")
		}
		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Existing Session", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		gotCalls := sampleCalls
		mu.Unlock()
		if gotCalls != 0 {
			t.Fatalf("expected 0 thread/sample calls when toggle is off, got %d", gotCalls)
		}
	})

	t.Run("enabled 0.169.0 samples on turn completed and hydrates", func(t *testing.T) {
		var (
			mu         sync.Mutex
			sampleReqs []threadSampleParams
			reqIDs     []any
		)
		env := newPromptSuggestionTestEnv(t, "0.169.0", nil, func(repoDir string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			switch req.Method {
			case "thread/sample":
				var p threadSampleParams
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				sampleReqs = append(sampleReqs, p)
				reqIDs = append(reqIDs, req.ID.Value)
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"responseId":   "resp-1",
					"sourceTurnId": p.ExpectedTurnID,
					"text":         "  Run go test ./... and inspect failures  ",
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			case "thread/read":
				b, _ := json.Marshal(map[string]any{
					"thread": m2ThreadWire("thr-m2", repoDir, []any{
						map[string]any{
							"id":     "turn-m2-1",
							"status": "completed",
							"items":  []any{},
						},
					}),
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
			return agentsvc.MockJSONRPCResponse{}, false, nil
		})
		svc, tr, tmp, repoDir, eventsCh := env.svc, env.tr, env.stateDir, env.repoDir, env.eventsCh

		st := svc.ConfigureExperimental(agentproto.ExperimentalConfig{PromptSuggestions: true})
		if !st.Config.PromptSuggestions || !st.SupportsPromptSuggestion {
			t.Fatalf("unexpected experimental status: %+v", st)
		}

		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Existing Session", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "explain codebase", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})

		ev := batch1SessionEventWait(t, eventsCh, func(ev agentproto.SessionEvent) bool {
			return ev.Type == "prompt_suggestion"
		})
		if ev.TurnID != "turn-m2-1" || ev.Text != "Run go test ./... and inspect failures" {
			t.Fatalf("unexpected prompt_suggestion event: %+v", ev)
		}

		mu.Lock()
		gotReqs := append([]threadSampleParams(nil), sampleReqs...)
		gotIDs := append([]any(nil), reqIDs...)
		mu.Unlock()
		if len(gotReqs) != 1 {
			t.Fatalf("expected 1 thread/sample call, got %d", len(gotReqs))
		}
		if gotReqs[0].ThreadID != "thr-m2" || gotReqs[0].ExpectedTurnID != "turn-m2-1" || gotReqs[0].Effort != "low" || gotReqs[0].Prompt != agentsvc.PromptSuggestionPrompt {
			t.Fatalf("unexpected thread/sample params: %+v", gotReqs[0])
		}
		if idStr, ok := gotIDs[0].(string); !ok || idStr == "" {
			t.Fatalf("expected string request ID for thread/sample, got %#v", gotIDs[0])
		}

		hyd, err := svc.HydrateSession(ctx, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		if hyd.PromptSuggestion == nil || hyd.PromptSuggestion.TurnID != "turn-m2-1" || hyd.PromptSuggestion.Text != "Run go test ./... and inspect failures" {
			t.Fatalf("expected hydrated PromptSuggestion, got %+v", hyd.PromptSuggestion)
		}

		// Re-initializing Service reads persisted experimental config from stateDir.
		svc2, err := agentsvc.New(agentsvc.Options{StateDir: tmp})
		if err != nil {
			t.Fatal(err)
		}
		svc2.RegisterDriver(codex.NewDriver(codex.Options{Service: svc2}))
		defer svc2.Close()
		if !svc2.PromptSuggestionsEnabled() {
			t.Fatal("expected persisted experimental config reloaded on startup")
		}
	})

	t.Run("version gate skips < 0.165.0", func(t *testing.T) {
		var (
			mu          sync.Mutex
			sampleCalls int
		)
		env := newPromptSuggestionTestEnv(t, "0.164.0", nil, func(_ string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			if req.Method == "thread/sample" {
				mu.Lock()
				sampleCalls++
				mu.Unlock()
			}
			return agentsvc.MockJSONRPCResponse{}, false, nil
		})
		svc, tr, repoDir := env.svc, env.tr, env.repoDir

		st := svc.ConfigureExperimental(agentproto.ExperimentalConfig{PromptSuggestions: true})
		if st.SupportsPromptSuggestion {
			t.Fatalf("expected SupportsPromptSuggestion=false for 0.164.0")
		}
		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Existing Session", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		gotCalls := sampleCalls
		mu.Unlock()
		if gotCalls != 0 {
			t.Fatalf("expected 0 thread/sample calls on 0.164.0, got %d", gotCalls)
		}
	})

	t.Run("creation session skipped even when enabled", func(t *testing.T) {
		var (
			mu          sync.Mutex
			sampleCalls int
		)
		env := newPromptSuggestionTestEnv(t, "0.169.0", nil, func(_ string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			if req.Method == "thread/sample" {
				mu.Lock()
				sampleCalls++
				mu.Unlock()
			}
			return agentsvc.MockJSONRPCResponse{}, false, nil
		})
		svc, tr, repoDir := env.svc, env.tr, env.repoDir

		svc.SetPromptSuggestionsEnabled(true)
		proj, _, err := svc.TestStore().EnsureCreationProject(agentproto.CreationProjectName, repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Self Edit", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !sess.IsCreation() {
			t.Fatalf("expected creation role on session %+v", sess)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "patch app", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})
		time.Sleep(80 * time.Millisecond)

		mu.Lock()
		gotCalls := sampleCalls
		mu.Unlock()
		if gotCalls != 0 {
			t.Fatalf("expected 0 thread/sample calls on creation session, got %d", gotCalls)
		}
	})

	t.Run("cancels in-flight sample and sends thread/sample/cancel when new turn starts", func(t *testing.T) {
		sampleStarted := make(chan struct{}, 1)
		releaseSample := make(chan struct{})
		cancelCh := make(chan string, 1)

		env := newPromptSuggestionTestEnv(t, "0.169.0", nil, func(_ string, ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
			switch req.Method {
			case "thread/sample":
				select {
				case sampleStarted <- struct{}{}:
				default:
				}
				select {
				case <-releaseSample:
				case <-ctx.Done():
					return agentsvc.MockJSONRPCResponse{}, true, ctx.Err()
				}
				b, _ := json.Marshal(map[string]any{"responseId": "r-stale", "sourceTurnId": "turn-m2-1", "text": "Stale suggestion"})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			case "thread/sample/cancel":
				var p struct {
					RequestID string `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				select {
				case cancelCh <- p.RequestID:
				default:
				}
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
			}
			return agentsvc.MockJSONRPCResponse{}, false, nil
		})
		svc, tr, repoDir, eventsCh := env.svc, env.tr, env.repoDir, env.eventsCh

		svc.SetPromptSuggestionsEnabled(true)
		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Existing Session", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "turn 1", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})

		select {
		case <-sampleStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for thread/sample to start")
		}

		// Starting turn 2 must cancel the in-flight sample and notify thread/sample/cancel.
		if _, _, err := svc.StartTurn(ctx, sess.ID, "turn 2", "", ""); err != nil {
			t.Fatal(err)
		}
		select {
		case cancelledID := <-cancelCh:
			if cancelledID == "" {
				t.Fatal("expected non-empty requestId in thread/sample/cancel")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for thread/sample/cancel")
		}
		close(releaseSample)
		time.Sleep(60 * time.Millisecond)

		close(eventsCh)
		for ev := range eventsCh {
			if ev.Type == "prompt_suggestion" {
				t.Fatalf("unexpected stale prompt_suggestion emitted after next turn started: %+v", ev)
			}
		}
	})

	t.Run("server thread/prediction/updated notification emits prompt_suggestion", func(t *testing.T) {
		env := newPromptSuggestionTestEnv(t, "0.169.0", nil, nil)
		svc, tr, repoDir, eventsCh := env.svc, env.tr, env.repoDir, env.eventsCh

		svc.SetPromptSuggestionsEnabled(true)
		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSession(proj.ID, "Existing Session", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurn(ctx, sess.ID, "turn 1", "", ""); err != nil {
			t.Fatal(err)
		}
		tr.emitNotify(ctx, "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
		})
		tr.emitNotify(ctx, "thread/prediction/updated", map[string]any{
			"threadId":     "thr-m2",
			"sourceTurnId": "turn-m2-1",
			"result": map[string]any{
				"type": "completed",
				"text": "Commit the changes and open a PR",
			},
		})

		ev := batch1SessionEventWait(t, eventsCh, func(ev agentproto.SessionEvent) bool {
			return ev.Type == "prompt_suggestion"
		})
		if ev.TurnID != "turn-m2-1" || ev.Text != "Commit the changes and open a PR" {
			t.Fatalf("unexpected pushed prediction event: %+v", ev)
		}
	})

	t.Run("driver prompt_suggestion before and after turn completion persists for hydrate and attach", func(t *testing.T) {
		var mu sync.Mutex
		var events []agentproto.SessionEvent
		env := newPromptSuggestionTestEnv(t, "0.169.0", func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		}, nil)
		svc, repoDir := env.svc, env.repoDir

		svc.SetPromptSuggestionsEnabled(true)
		proj, _, err := svc.AddProject("Repo", repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Claude Session",
			Engine:    agentproto.EngineClaude,
		})
		if err != nil {
			t.Fatal(err)
		}

		// 1. Driver emits prompt_suggestion BEFORE turn_completed while activeTurnBySession is set.
		p := svc.TestBeginTurnStart(sess.ID, "")
		svc.TestFinishTurnStart(sess.ID, p, "claude-turn-1")
		svc.TestHandleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
			Type:   "turn_started",
			TurnID: "claude-turn-1",
		})
		svc.TestHandleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
			Type:   "prompt_suggestion",
			TurnID: "claude-turn-1",
			Text:   "Run focused Claude tests",
		})

		mu.Lock()
		for _, ev := range events {
			if ev.Type == "prompt_suggestion" {
				t.Fatalf("prompt_suggestion must wait until turn_completed, got early event %+v", ev)
			}
		}
		mu.Unlock()

		svc.TestHandleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
			Type:   "turn_completed",
			TurnID: "claude-turn-1",
			Status: "completed",
		})

		// Verify turn_completed is emitted before prompt_suggestion.
		findEventIndices := func() (int, int) {
			mu.Lock()
			defer mu.Unlock()
			compIdx, suggIdx := -1, -1
			for i, ev := range events {
				if ev.TurnID != "claude-turn-1" {
					continue
				}
				if ev.Type == "turn_completed" && compIdx < 0 {
					compIdx = i
				}
				if ev.Type == "prompt_suggestion" && suggIdx < 0 {
					suggIdx = i
				}
			}
			return compIdx, suggIdx
		}
		var compIdx, suggIdx int
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			compIdx, suggIdx = findEventIndices()
			if compIdx >= 0 && suggIdx > compIdx {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if compIdx < 0 || suggIdx <= compIdx {
			t.Fatalf("expected turn_completed before prompt_suggestion, got compIdx=%d suggIdx=%d", compIdx, suggIdx)
		}

		// Calling maybeSamplePromptSuggestion on a non-Codex session must not wipe the suggestion.
		svc.TestMaybeSamplePromptSuggestion(sess, "claude-native-1", "claude-turn-1")

		if ps := svc.PromptSuggestionForAttach(sess.ID); ps == nil || ps.TurnID != "claude-turn-1" || ps.Text != "Run focused Claude tests" {
			t.Fatalf("expected PromptSuggestionForAttach for Claude, got %+v", ps)
		}
		hyd, err := svc.HydrateSession(ctx, sess.ID)
		if err != nil {
			t.Fatalf("HydrateSession: %v", err)
		}
		if hyd.PromptSuggestion == nil || hyd.PromptSuggestion.TurnID != "claude-turn-1" || hyd.PromptSuggestion.Text != "Run focused Claude tests" {
			t.Fatalf("expected HydrateSession PromptSuggestion for Claude, got %+v", hyd.PromptSuggestion)
		}

		// 2. Driver emits updated prompt_suggestion AFTER turn_completed while idle.
		svc.TestHandleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
			Type:   "prompt_suggestion",
			TurnID: "claude-turn-1",
			Text:   "Inspect git diff",
		})
		if ps := svc.PromptSuggestionForAttach(sess.ID); ps == nil || ps.Text != "Inspect git diff" {
			t.Fatalf("expected updated PromptSuggestionForAttach, got %+v", ps)
		}
	})
}
