package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func batch1SessionEventWait(t *testing.T, ch <-chan agentproto.SessionEvent, pred func(agentproto.SessionEvent) bool) agentproto.SessionEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for expected SessionEvent")
			return agentproto.SessionEvent{}
		}
	}
}

func TestBatch1ThreadItemsNotificationsAndApprovals(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	hydratedItems := []any{
		map[string]any{"type": "enteredReviewMode", "id": "rev-en-1", "review": "Checking uncommitted diffs"},
		map[string]any{
			"type":          "imageGeneration",
			"id":            "img-gen-1",
			"status":        "completed",
			"fileId":        "file-gen-1",
			"result":        "generated",
			"savedPath":     filepath.Join(repoDir, "gen.png"),
			"revisedPrompt": "Warm clay geometric icon",
		},
		map[string]any{
			"type":   "imageGeneration",
			"id":     "img-gen-fail",
			"fileId": "file-gen-fail",
			"status": "failed",
			"failure": map[string]any{
				"type":    "usageLimitExceeded",
				"limitId": "img-daily",
			},
		},
		map[string]any{
			"type": "hookPrompt",
			"id":   "hk-1",
			"fragments": []any{
				map[string]any{"hookRunId": "run-7", "text": "Pre-commit hook hint"},
			},
		},
		map[string]any{"type": "sleep", "id": "slp-1", "durationMs": 2500},
		map[string]any{
			"type":      "functionCallOutput",
			"id":        "fco-1",
			"name":      "lookupDocs",
			"namespace": "docs",
			"output":    "matched 3 pages",
		},
		map[string]any{"type": "exitedReviewMode", "id": "rev-ex-1", "review": "2 findings noted"},
		map[string]any{"type": "futureWidgetAlpha", "id": "unk-alpha", "payload": 1},
		map[string]any{"type": "futureWidgetBeta", "id": "unk-beta", "payload": 2},
	}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{
					map[string]any{
						"id":         "turn-hyd-1",
						"status":     "completed",
						"durationMs": 500,
						"items":      hydratedItems,
					},
				}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	evCh := make(chan agentproto.SessionEvent, 128)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evCh <- ev
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("Batch1-Items", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Items & Approvals", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 9 {
		t.Fatalf("expected 9 converted Batch 1 items, got %+v", hyd.Turns)
	}
	gotKinds := make([]string, 0, 9)
	gotIDs := make([]string, 0, 9)
	for _, it := range hyd.Turns[0].Items {
		gotKinds = append(gotKinds, it.Kind)
		gotIDs = append(gotIDs, it.ID)
	}
	wantKinds := []string{"review_entered", "image_gen", "image_gen", "hook_prompt", "sleep", "tool_output", "review_exited", "unknown_item", "unknown_item"}
	if !slices.Equal(gotKinds, wantKinds) {
		t.Fatalf("kinds=%v, want %v", gotKinds, wantKinds)
	}
	if hyd.Turns[0].Items[7].ID != "unk-alpha" || hyd.Turns[0].Items[8].ID != "unk-beta" {
		t.Fatalf("unknown item IDs collision: %q %q", gotIDs[7], gotIDs[8])
	}
	if len(hyd.Turns[0].Items[1].Media) != 1 || hyd.Turns[0].Items[2].Status != "failed" || !strings.Contains(hyd.Turns[0].Items[2].Output, "img-daily") {
		t.Fatalf("image_gen conversion mismatch: ok=%+v fail=%+v", hyd.Turns[0].Items[1], hyd.Turns[0].Items[2])
	}

	// 2. Interactive DynamicToolCall -> Accept with text, and another -> Decline ensuring non-null contentItems: []
	var wg sync.WaitGroup
	wg.Add(1)
	var interactiveResp protocol.Response
	go func() {
		defer wg.Done()
		interactiveResp, _ = tr.sendServerRequest(context.Background(), "dyn-ui-1", "item/tool/call", map[string]any{
			"callId":    "c-ui-1",
			"threadId":  "thr-m2",
			"turnId":    "turn-m2-1",
			"tool":      "userConfirmDeploy",
			"namespace": "ops",
			"arguments": map[string]any{"env": "staging"},
		})
	}()
	req1 := waitForPendingReq(t, svc, sess.ID)
	if req1.Kind != agentproto.PendingRequestDynamicToolCall || req1.ToolName != "userConfirmDeploy" || req1.ToolNamespace != "ops" {
		t.Fatalf("unexpected PendingRequestDynamicToolCall: %+v", req1)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req1.ID, agentproto.RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"output": {"approved token"}},
	}); err != nil {
		t.Fatalf("RespondRequest accept dynamic tool: %v", err)
	}
	wg.Wait()
	if !strings.Contains(string(interactiveResp.Result), `"success":true`) || !strings.Contains(string(interactiveResp.Result), "approved token") {
		t.Fatalf("unexpected interactive dynamic tool accept response: %s", string(interactiveResp.Result))
	}

	wg.Add(1)
	var declineResp protocol.Response
	go func() {
		defer wg.Done()
		declineResp, _ = tr.sendServerRequest(context.Background(), "dyn-ui-2", "item/tool/call", map[string]any{
			"callId":    "c-ui-2",
			"threadId":  "thr-m2",
			"turnId":    "turn-m2-1",
			"tool":      "dangerTool",
			"arguments": map[string]any{},
		})
	}()
	req2 := waitForPendingReq(t, svc, sess.ID)
	if err := svc.RespondRequest(context.Background(), sess.ID, req2.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatalf("RespondRequest decline dynamic tool: %v", err)
	}
	wg.Wait()
	if !strings.Contains(string(declineResp.Result), `"contentItems":[]`) || !strings.Contains(string(declineResp.Result), `"success":false`) {
		t.Fatalf("decline dynamic tool response must have non-null empty contentItems array, got: %s", string(declineResp.Result))
	}

	ctx := context.Background()
	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      "thr-m2",
		"turnId":        "turn-m2-1",
		"completedAtMs": 1700000600,
		"item": map[string]any{
			"type":   "fileChange",
			"id":     "fc-m2-diff-1",
			"status": "completed",
			"changes": []any{
				map[string]any{
					"path": "x.go",
					"kind": map[string]any{"type": "update"},
					"diff": "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n",
				},
			},
		},
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "turn_diff_updated" && strings.HasPrefix(e.Text, "diff --git a/x.go b/x.go\n") && strings.Contains(e.Text, "+new")
	})

	tr.emitNotify(ctx, "warning", map[string]any{
		"threadId": "thr-m2",
		"message":  "approaching quota",
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "warning" && e.Text == "approaching quota"
	})

	tr.emitNotify(ctx, "guardianWarning", map[string]any{
		"threadId": "thr-m2",
		"message":  "unsafe path warning",
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "guardian_warning" && e.Text == "unsafe path warning"
	})

	rationale := "Denied rm -rf by guardian"
	targetItem := "cmd-denied-1"
	tr.emitNotify(ctx, "item/autoApprovalReview/completed", map[string]any{
		"action":         map[string]any{"cmd": "rm -rf"},
		"completedAtMs":  1700000500,
		"decisionSource": "agent",
		"review": map[string]any{
			"status":    "denied",
			"rationale": rationale,
		},
		"reviewId":     "rev-g-1",
		"startedAtMs":  1700000400,
		"targetItemId": targetItem,
		"threadId":     "thr-m2",
		"turnId":       "turn-m2-1",
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "guardian_warning" && e.Text == rationale
	})

	tr.emitNotify(ctx, "model/rerouted", map[string]any{
		"fromModel": "gpt-5.4",
		"toModel":   "gpt-5.4-safe",
		"reason":    "highRiskCyberActivity",
		"threadId":  "thr-m2",
		"turnId":    "turn-m2-1",
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "model_rerouted" && strings.Contains(e.Text, "gpt-5.4-safe")
	})

	tr.emitNotify(ctx, "thread/goal/updated", map[string]any{
		"threadId": "thr-m2",
		"goal": map[string]any{
			"createdAt":       1,
			"objective":       "Updated Objective",
			"status":          "active",
			"threadId":        "thr-m2",
			"timeUsedSeconds": 3,
			"tokensUsed":      50,
			"updatedAt":       2,
		},
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		return e.Type == "thread_goal_updated" && e.Goal != nil && e.Goal.Objective == "Updated Objective"
	})

	hydAfter, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hydAfter.TurnDiff == "" || hydAfter.Goal == nil || hydAfter.Goal.Objective != "Updated Objective" ||
		len(hydAfter.Warnings) != 3 || hydAfter.ModelReroute == "" {
		t.Fatalf("hydrate missing Batch 1 runtime metadata: diff=%q goal=%+v warns=%v reroute=%q",
			hydAfter.TurnDiff, hydAfter.Goal, hydAfter.Warnings, hydAfter.ModelReroute)
	}

	tr.emitNotify(ctx, "thread/goal/cleared", map[string]any{"threadId": "thr-m2"})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool { return e.Type == "thread_goal_cleared" })
}

func TestCodexGoalNotificationsIgnoredWhenCrossEngineSchedulerActive(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)

	evCh := make(chan agentproto.SessionEvent, 64)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evCh <- ev
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	svc.RegisterSlashCommandHandler(func(context.Context, string, string, bool) (agentsvc.SlashCommandResult, error) {
		return agentsvc.SlashCommandResult{}, nil
	})

	proj, _, err := svc.AddProject("GoalIgnore", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Goal Guard", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.Schedulers.Goal = &agentproto.GoalState{
			Status:    "active",
			Objective: "Archive entire site",
			CreatedAt: 100,
			UpdatedAt: 100,
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	tr.emitNotify(ctx, "thread/goal/cleared", map[string]any{"threadId": "thr-m2"})
	tr.emitNotify(ctx, "thread/goal/updated", map[string]any{
		"threadId": "thr-m2",
		"goal": map[string]any{
			"createdAt": 1,
			"objective": "Stale Codex Goal",
			"status":    "paused",
			"threadId":  "thr-m2",
			"updatedAt": 2,
		},
	})

	tr.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      "thr-m2",
		"turnId":        "turn-check",
		"completedAtMs": 1700000700,
		"item": map[string]any{
			"type":   "fileChange",
			"id":     "fc-check-1",
			"status": "completed",
			"changes": []any{
				map[string]any{
					"path": "x",
					"kind": map[string]any{"type": "update"},
					"diff": "@@ -1 +1 @@\n-a\n+b\n",
				},
			},
		},
	})
	batch1SessionEventWait(t, evCh, func(e agentproto.SessionEvent) bool {
		if e.Type == "thread_goal_cleared" || e.Type == "thread_goal_updated" {
			t.Fatalf("unexpected Codex native goal event while cross-engine scheduler is active: %+v", e)
		}
		return e.Type == "turn_diff_updated"
	})

	gotSess, _, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatal("session missing")
	}
	if gotSess.Schedulers.Goal == nil || gotSess.Schedulers.Goal.Objective != "Archive entire site" || gotSess.Schedulers.Goal.Status != "active" {
		t.Fatalf("cross-engine goal state was overwritten by Codex notification: %+v", gotSess.Schedulers.Goal)
	}
	gotGoal, err := svc.GetThreadGoal(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotGoal == nil || gotGoal.Objective != "Archive entire site" {
		t.Fatalf("GetThreadGoal did not return Kong scheduler goal: %+v", gotGoal)
	}
}

func TestBatch1RollbackUsesThreadRevertOnModernCodex0169(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}

	var (
		mu            sync.Mutex
		legacyMode    bool
		descTurns     = []string{"turn-3", "turn-2", "turn-1"}
		rollbackCalls int
		revertCalls   []protocol.ThreadRevertParams
	)
	makeTurnWire := func(id string) map[string]any {
		return map[string]any{
			"id":         id,
			"status":     "completed",
			"durationMs": 50,
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "item-" + id, "text": "reply-" + id},
			},
		}
	}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/resume":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			if in.ThreadID == "" {
				in.ThreadID = "thr-m2"
			}
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/rollback":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			rollbackCalls++
			legacy := legacyMode
			mu.Unlock()
			if !legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32600, Message: "Invalid request: unknown variant `thread/rollback`"},
				}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/turns/list":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			legacy := legacyMode
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			if legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32601, Message: "Method not found"},
				}, true, nil
			}
			data := make([]any, 0, len(turnsCopy))
			if in.ThreadID != "thr-zero" {
				for _, tid := range turnsCopy {
					data = append(data, makeTurnWire(tid))
				}
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/revert":
			var in protocol.ThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			legacy := legacyMode
			if !legacy {
				revertCalls = append(revertCalls, in)
				idx := slices.Index(descTurns, in.BeforeTurnID)
				if idx >= 0 {
					descTurns = descTurns[idx+1:]
				}
			}
			mu.Unlock()
			if legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32601, Message: "Method not found"},
				}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/read":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			if in.ThreadID == "thr-zero" {
				b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-zero", repoDir, []any{})})
				return protocol.Response{ID: req.ID, Result: b}, true, nil
			}
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			asc := make([]any, 0, len(turnsCopy))
			for i := len(turnsCopy) - 1; i >= 0; i-- {
				asc = append(asc, makeTurnWire(turnsCopy[i]))
			}
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire(in.ThreadID, repoDir, asc)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	ctx := context.Background()
	proj, _, err := svc.AddProject("Batch1", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "ModernRevert", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	hyd1, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1): %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 1 || revertCalls[0].BeforeTurnID != "turn-3" {
		mu.Unlock()
		t.Fatalf("expected 1 thread/revert(beforeTurnId=turn-3) and 0 rollbacks, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	descTurns = []string{"turn-3", "turn-2", "turn-1"}
	mu.Unlock()
	if len(hyd1.Turns) != 2 || hyd1.Turns[0].TurnID != "turn-1" || hyd1.Turns[1].TurnID != "turn-2" {
		t.Fatalf("expected retained turns [turn-1 turn-2], got %+v", hyd1.Turns)
	}

	hyd2, err := svc.RollbackSession(ctx, sess.ID, 2)
	if err != nil {
		t.Fatalf("RollbackSession(2): %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 2 || revertCalls[1].BeforeTurnID != "turn-2" {
		mu.Unlock()
		t.Fatalf("expected 2nd thread/revert(beforeTurnId=turn-2) and 0 rollbacks, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	mu.Unlock()
	if len(hyd2.Turns) != 1 || hyd2.Turns[0].TurnID != "turn-1" {
		t.Fatalf("expected retained turn [turn-1], got %+v", hyd2.Turns)
	}

	zeroSess, _, err := svc.CreateSession(proj.ID, "ZeroTurns", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(zeroSess.ID, false, func(s *agentproto.Session) bool {
		s.SetActiveNativeThreadID("thr-zero")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	zeroHyd, err := svc.RollbackSession(ctx, zeroSess.ID, 1)
	if err != nil {
		t.Fatalf("zero-turn RollbackSession: %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 2 {
		mu.Unlock()
		t.Fatalf("expected zero-turn rollback not to invoke RPC rewind, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	mu.Unlock()
	if len(zeroHyd.Turns) != 0 {
		t.Fatalf("expected zero-turn hydrate empty, got %+v", zeroHyd.Turns)
	}

	revertErrRes, err := svc.RevertSession(ctx, sess.ID, "turn-missing")
	_ = revertErrRes
	mu.Lock()

	legacyMode = true
	descTurns = []string{"turn-3", "turn-2", "turn-1"}
	mu.Unlock()
	if _, err := svc.RollbackSession(ctx, sess.ID, 1); err == nil {
		t.Fatalf("expected v2 RollbackSession to propagate turns/list/revert error without calling thread/rollback")
	}
	mu.Lock()
	if rollbackCalls != 0 {
		mu.Unlock()
		t.Fatalf("expected v2 server never to call thread/rollback, got %d", rollbackCalls)
	}
	mu.Unlock()

	trLegacy := &mockTransport{}
	var (
		legacyMu       sync.Mutex
		legacyCalls    []string
		legacyNumTurns []uint32
	)
	m2BaseTransportHandlers(repoDir, trLegacy, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		legacyMu.Lock()
		legacyCalls = append(legacyCalls, req.Method)
		legacyMu.Unlock()
		switch req.Method {
		case "thread/rollback":
			var p protocol.ThreadRollbackParams
			_ = json.Unmarshal(req.Params, &p)
			legacyMu.Lock()
			legacyNumTurns = append(legacyNumTurns, p.NumTurns)
			legacyMu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{
					makeTurnWire("turn-1"),
					makeTurnWire("turn-2"),
					makeTurnWire("turn-3"),
				}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/turns/list", "thread/revert":
			return protocol.Response{
				ID:    req.ID,
				Error: &protocol.Error{Code: -32601, Message: "Method not found"},
			}, true, nil
		}
		return protocol.Response{}, false, nil
	})
	legacySvc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir:      filepath.Join(tmp, "state-legacy"),
		ServerVersion: "0.110.0",
	}, trLegacy, "/opt/homebrew/bin/codex")
	_ = drv
	if legacySvc.ProtocolProfile().Mode != agentsvc.ProtocolModeLegacy || legacySvc.ProtocolProfile().UseThreadRevert {
		t.Fatalf("expected legacy protocol profile for 0.110.0, got %+v", legacySvc.ProtocolProfile())
	}
	lProj, _, err := legacySvc.AddProject("LegacyBatch1", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	lSess, _, err := legacySvc.CreateSession(lProj.ID, "Legacy", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := legacySvc.StartTurn(ctx, lSess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := legacySvc.RollbackSession(ctx, lSess.ID, 1); err != nil {
		t.Fatalf("legacy RollbackSession: %v", err)
	}
	if _, err := legacySvc.RevertSession(ctx, lSess.ID, "turn-2"); err != nil {
		t.Fatalf("legacy RevertSession: %v", err)
	}
	if _, err := legacySvc.RevertSession(ctx, lSess.ID, "turn-missing"); err == nil {
		t.Fatalf("expected legacy RevertSession for missing turn to fail")
	}
	legacyMu.Lock()
	gotCalls := append([]string(nil), legacyCalls...)
	gotNumTurns := append([]uint32(nil), legacyNumTurns...)
	legacyMu.Unlock()
	if slices.Contains(gotCalls, "thread/turns/list") || slices.Contains(gotCalls, "thread/revert") {
		t.Fatalf("expected legacy profile not to invoke v2 turns/list or revert, got %v", gotCalls)
	}
	if len(gotNumTurns) != 2 || gotNumTurns[0] != 1 || gotNumTurns[1] != 2 {
		t.Fatalf("expected legacy thread/rollback numTurns [1 2], got %v", gotNumTurns)
	}
}

func TestCodexRevertSuppressesDuplicateUpstreamThreadReverted(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	var (
		mu        sync.Mutex
		descTurns = []string{"turn-2", "turn-1"}
		events    []agentproto.SessionEvent
	)
	makeTurnWire := func(id string) map[string]any {
		return map[string]any{
			"id":     id,
			"status": "completed",
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "item-" + id, "text": "reply-" + id},
			},
		}
	}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/turns/list":
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			data := make([]any, 0, len(turnsCopy))
			for _, tid := range turnsCopy {
				data = append(data, makeTurnWire(tid))
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/revert":
			var in protocol.ThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			if idx := slices.Index(descTurns, in.BeforeTurnID); idx >= 0 {
				descTurns = descTurns[idx+1:]
			}
			mu.Unlock()
			// Mirror real Codex app-server: emit thread/reverted notification right after RPC result.
			go func(tid string) {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "thread/reverted", map[string]any{"threadId": tid})
			}(in.ThreadID)
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			asc := make([]any, 0, len(turnsCopy))
			for i := len(turnsCopy) - 1; i >= 0; i-- {
				asc = append(asc, makeTurnWire(turnsCopy[i]))
			}
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, asc)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, _ := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	}, tr, "/opt/homebrew/bin/codex")

	ctx := context.Background()
	proj, _, err := svc.AddProject("DupRevert", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "DupRevert", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	hyd, err := svc.RevertSession(ctx, sess.ID, "turn-2")
	if err != nil {
		t.Fatalf("RevertSession: %v", err)
	}
	// Give the delayed upstream thread/reverted notification time to fire.
	time.Sleep(40 * time.Millisecond)

	countReverted := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, ev := range events {
			if ev.Type == "thread_reverted" {
				n++
			}
		}
		return n
	}
	if got := countReverted(); got != 1 {
		t.Fatalf("expected exactly 1 thread_reverted event during local revert, got %d", got)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != "turn-1" {
		t.Fatalf("expected [turn-1] after revert, got %+v", hyd.Turns)
	}
	if hyd.LastSeq != svc.SessionLastSeq(sess.ID) {
		t.Fatalf("hyd.LastSeq = %d, want SessionLastSeq = %d", hyd.LastSeq, svc.SessionLastSeq(sess.ID))
	}

	// An unprompted upstream thread/reverted notification must still propagate.
	tr.emitNotify(ctx, "thread/reverted", map[string]any{"threadId": "thr-m2"})
	if got := countReverted(); got != 2 {
		t.Fatalf("expected external thread/reverted to emit 2nd event, got %d", got)
	}
}

func TestCodexRewindSyncsMessageCountAndPrunesSchedulerEvents(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	var (
		mu        sync.Mutex
		descTurns = []string{"turn-2", "turn-1"}
	)
	makeTurnWire := func(id string) map[string]any {
		return map[string]any{
			"id":     id,
			"status": "completed",
			"items": []any{
				map[string]any{"type": "userMessage", "id": "u-" + id, "content": []any{map[string]any{"type": "text", "text": "prompt-" + id}}},
				map[string]any{"type": "agentMessage", "id": "a-" + id, "text": "reply-" + id},
			},
		}
	}
	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/turns/list":
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			data := make([]any, 0, len(turnsCopy))
			for _, tid := range turnsCopy {
				data = append(data, makeTurnWire(tid))
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/revert":
			var in protocol.ThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			if idx := slices.Index(descTurns, in.BeforeTurnID); idx >= 0 {
				descTurns = descTurns[idx+1:]
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire(in.ThreadID, repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			asc := make([]any, 0, len(turnsCopy))
			for i := len(turnsCopy) - 1; i >= 0; i-- {
				asc = append(asc, makeTurnWire(turnsCopy[i]))
			}
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, asc)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, _ := newCodexDriverService(t, agentsvc.Options{StateDir: filepath.Join(tmp, "state")}, tr, "/opt/homebrew/bin/codex")
	ctx := context.Background()
	proj, _, err := svc.AddProject("CodexPruneProj", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "CodexPrune", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "goal",
		EventKind:    "goal_set",
		Title:        "keep-codex-turn1-card",
		TargetTurnID: "turn-1",
		CreatedAtMs:  now - 2000,
	})
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "goal",
		EventKind:    "goal_resumed",
		Title:        "drop-codex-turn2-card",
		TargetTurnID: "turn-2",
		CreatedAtMs:  now - 1000,
	})
	_, _, _ = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.AwaitingInput = true
		st.MessageCount = 5
	})

	hyd, err := svc.RevertSession(ctx, sess.ID, "turn-2")
	if err != nil {
		t.Fatalf("RevertSession(turn-2): %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != "turn-1" {
		t.Fatalf("expected [turn-1], got %+v", hyd.Turns)
	}
	if hyd.Session.MessageCount != 1 || hyd.Session.AwaitingInput {
		t.Fatalf("expected MessageCount=1 and AwaitingInput=false, got %+v", hyd.Session)
	}
	var sawKeep, sawDrop bool
	for _, tItem := range hyd.Turns[0].Items {
		if strings.Contains(tItem.Text, "keep-codex-turn1-card") {
			sawKeep = true
		}
		if strings.Contains(tItem.Text, "drop-codex-turn2-card") {
			sawDrop = true
		}
	}
	if !sawKeep || sawDrop {
		t.Fatalf("scheduler card survival mismatch: keep=%v drop=%v items=%+v", sawKeep, sawDrop, hyd.Turns[0].Items)
	}

	hyd0, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(last): %v", err)
	}
	if len(hyd0.Turns) != 0 || hyd0.Session.MessageCount != 0 {
		t.Fatalf("expected empty 0 turns and MessageCount=0, got turns=%d msg=%d", len(hyd0.Turns), hyd0.Session.MessageCount)
	}
	if len(hyd0.Session.ProviderThreads) != 0 || hyd0.Session.ActiveNativeThreadID() != "" {
		t.Fatalf("expected stale provider threads cleared after full rewind, got threads=%+v active=%q",
			hyd0.Session.ProviderThreads, hyd0.Session.ActiveNativeThreadID())
	}
	if ps := svc.ActiveProviderSession(sess.ID); ps != nil {
		t.Fatalf("expected live provider session closed after full rewind, got %+v", ps)
	}
	decision := agentsvc.NewProviderSwitchService().Evaluate(hyd0.Session, agentsvc.LiveSessionSnapshot{}, agentsvc.TargetTurnConfig{
		Profile: sess.UserSelection,
		Cwd:     repoDir,
	})
	if decision.Kind != agentsvc.TransitionReuse || decision.ResumeNativeThreadID != "" {
		t.Fatalf("expected the next turn to open a fresh thread after full rewind, got %+v", decision)
	}
}
