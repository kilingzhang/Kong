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
