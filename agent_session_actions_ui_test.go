package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
)

type mockThreadRevertParams struct {
	ThreadID     string `json:"threadId"`
	BeforeTurnID string `json:"beforeTurnId"`
}

func TestAgentBatch1SlashReviewGoalForkRollbackAndDiffPreview(t *testing.T) {
	var (
		mu              sync.Mutex
		reviewRequests  []map[string]any
		goalObjective   string
		goalStatus      string
		forkCount       int
		revertCalls     []mockThreadRevertParams
		revertedThreads = map[string]bool{}
		revertFail      bool
		goalFail        bool
	)
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "review/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			reviewRequests = append(reviewRequests, raw)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"reviewThreadId": "thr-m2",
				"turn":           map[string]any{"id": "turn-rev-ui", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/goal/get":
			mu.Lock()
			objective := goalObjective
			status := goalStatus
			mu.Unlock()
			if objective == "" {
				b, _ := json.Marshal(map[string]any{"goal": nil})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"goal": map[string]any{
					"createdAt":       1700000100,
					"objective":       objective,
					"status":          status,
					"threadId":        "thr-m2",
					"timeUsedSeconds": 1,
					"tokensUsed":      500,
					"updatedAt":       1700000200,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/goal/set":
			var p struct {
				Objective   *string `json:"objective"`
				Status      *string `json:"status"`
				TokenBudget *int64  `json:"tokenBudget"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			fail := goalFail
			if !fail && p.Objective != nil {
				goalObjective = *p.Objective
				goalStatus = "active"
			}
			if !fail && p.Status != nil {
				goalStatus = *p.Status
			}
			objective := goalObjective
			status := goalStatus
			mu.Unlock()
			if fail {
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Error: &agentsvc.MockJSONRPCError{Code: -32000, Message: "goal save failed: upstream timeout"}}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"goal": map[string]any{
					"createdAt":       1700000100,
					"objective":       objective,
					"status":          status,
					"threadId":        "thr-m2",
					"timeUsedSeconds": 1,
					"tokensUsed":      500,
					"updatedAt":       1700000200,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/goal/clear":
			mu.Lock()
			goalObjective = ""
			goalStatus = ""
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"cleared": true})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/fork":
			mu.Lock()
			forkCount++
			fid := fmt.Sprintf("thr-fork-%d", forkCount)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread": func() map[string]any {
					th := mockThreadPayload(fid, h.repoDir)
					th["turns"] = []any{
						map[string]any{
							"id":         "turn-m2-1",
							"status":     "completed",
							"durationMs": 120,
							"items": []any{
								map[string]any{"type": "userMessage", "id": "fork-u-1", "content": []any{map[string]any{"type": "text", "text": "Branched prompt"}}},
								map[string]any{"type": "agentMessage", "id": "fork-a-1", "text": "Branched reply"},
							},
						},
					}
					return th
				}(),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/rollback":
			return agentsvc.MockJSONRPCResponse{
				ID:    req.ID,
				Error: &agentsvc.MockJSONRPCError{Code: -32600, Message: "Invalid request: unknown variant `thread/rollback`"},
			}, true, nil

		case "thread/turns/list":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			reverted := revertedThreads[in.ThreadID]
			mu.Unlock()
			data := []any{}
			if !reverted {
				data = []any{
					map[string]any{
						"id":         "turn-m2-1",
						"status":     "completed",
						"durationMs": 120,
						"items":      []any{},
					},
				}
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/revert":
			var in mockThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			fail := revertFail
			if !fail {
				revertCalls = append(revertCalls, in)
				revertedThreads[in.ThreadID] = true
			}
			mu.Unlock()
			if fail {
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Error: &agentsvc.MockJSONRPCError{Code: -32000, Message: "revert failed: upstream timeout"}}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"thread": mockThreadPayload(in.ThreadID, h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "thread/read":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			reverted := revertedThreads[in.ThreadID]
			mu.Unlock()
			if !reverted && (in.ThreadID == "thr-m2" || strings.HasPrefix(in.ThreadID, "thr-fork-")) {
				item := map[string]any{"type": "agentMessage", "id": "fork-a-1", "text": "Branched reply"}
				userItem := map[string]any{
					"type": "userMessage", "id": "fork-u-1",
					"content": []any{map[string]any{"type": "text", "text": "Branched prompt"}},
				}
				if in.ThreadID == "thr-m2" {
					item = map[string]any{"type": "agentMessage", "id": "a-1", "text": "Checked changes."}
					userItem = map[string]any{
						"type": "userMessage", "id": "u-1",
						"content": []any{map[string]any{"type": "text", "text": "Check changes."}},
					}
				}
				items := []any{userItem}
				if strings.HasPrefix(in.ThreadID, "thr-fork-") {
					items = append(items, map[string]any{
						"type": "fileChange", "id": "fork-fc-1", "status": "completed",
						"changes": []any{
							map[string]any{
								"path": filepath.Join(h.repoDir, "README.md"),
								"kind": map[string]any{"type": "update"},
								"diff": "@@ -1 +1 @@\n-oldLine\n+newLine",
							},
						},
					})
				}
				items = append(items, item)
				th := mockThreadPayload(in.ThreadID, h.repoDir)
				th["turns"] = []any{
					map[string]any{
						"id":         "turn-m2-1",
						"status":     "completed",
						"startedAt":  time.Now().Add(-2 * time.Minute).Unix(),
						"durationMs": 95000,
						"items":      items,
					},
				}
				b, _ := json.Marshal(map[string]any{"thread": th})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = proj
	savePNG := func(name string) {
		dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.Sessions[sess.ID]
	_, initTurnID, err := h.svc.StartTurn(context.Background(), sess.ID, "init", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if initTurnID == "" {
		initTurnID = "turn-m2-1"
	}
	waitSessionStatus := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			for _, st := range h.svc.Index().Sessions {
				if st.ID == sess.ID && st.Status == want {
					return
				}
			}
			pumpWithAdvance(h, a, tt, 10*time.Millisecond)
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("session %s never reached status %q", sess.ID, want)
	}
	waitSessionStatus("running")
	// The mock emits turn/started from a goroutine 5ms after turn/start, so a
	// completion sent too early can be overwritten by that late start. Repeat
	// the completion until the session settles on idle.
	completeTurnAndSettle := func(turnID string, durationMs int) {
		t.Helper()
		if turnID == "" {
			for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); {
				pumpWithAdvance(h, a, tt, 10*time.Millisecond)
				if sv.ActiveTurnID != "" {
					turnID = sv.ActiveTurnID
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		if turnID == "" {
			return
		}
		settled := false
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			if sv.ActiveTurnID != "" {
				turnID = sv.ActiveTurnID
			}
			completed := map[string]any{
				"threadId": "thr-m2",
				"turn": map[string]any{
					"id":         turnID,
					"status":     "completed",
					"durationMs": durationMs,
					"items":      []any{},
				},
			}
			h.tr.emitNotify(context.Background(), "turn/completed", completed)
			pumpWithAdvance(h, a, tt, 40*time.Millisecond)
			idle := false
			for _, st := range h.svc.Index().Sessions {
				if st.ID == sess.ID && st.Status == "idle" {
					idle = true
				}
			}
			if idle && sv.Status == "idle" {
				// A started notification can still be in flight; keep the session
				// idle across a settle window before trusting it.
				pumpWithAdvance(h, a, tt, 50*time.Millisecond)
				time.Sleep(15 * time.Millisecond)
				pumpWithAdvance(h, a, tt, 50*time.Millisecond)
				for _, st := range h.svc.Index().Sessions {
					if st.ID == sess.ID && st.Status != "idle" {
						idle = false
					}
				}
				if idle && sv.Status == "idle" {
					settled = true
					break
				}
			}
		}
		if !settled {
			t.Fatalf("session %s never settled on idle after completing %s", sess.ID, turnID)
		}
	}
	completeTurnAndSettle("turn-m2-1", 95000)
	if initTurnID != "turn-m2-1" {
		completeTurnAndSettle(initTurnID, 95000)
	}

	// Give session one real turn so timeline footer actions mount.
	sentAt := time.Now().Add(-2 * time.Minute).UnixMilli()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "turn-m2-1", Kind: "user", Text: "Audit Batch 1 diff", Status: "completed", Completed: true, SentAtMs: sentAt},
		{ID: "a-1", TurnID: "turn-m2-1", Kind: "assistant", Text: "Checked changes.", Status: "completed", Completed: true},
	}
	sv.Disclosures.TurnDurationMs["turn-m2-1"] = 95000
	sv.Status = "idle"
	sv.ContentSeq++
	tt.Frame()

	// 1. Stream turn/diff/updated -> sv.TurnDiff updates, regular Agent Chat header shows the 3 T3 Code buttons (without "Diff"), and turn diff opens Split FilePreview in Diff mode.
	diffText := "--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-oldLine\n+newLine\n"
	h.tr.emitNotify(context.Background(), "turn/diff/updated", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-m2-1",
		"diff":     diffText,
	})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)

	if sv.TurnDiff != diffText {
		t.Fatalf("expected sv.TurnDiff=%q, got %q", diffText, sv.TurnDiff)
	}
	_ = requireButtonByAccessOrText(t, tt, tx.WorkspaceToggleChangesTooltip())
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentHeaderDiffAction()); ok {
		t.Fatalf("expected regular Agent Chat header not to expose %q button", tx.AgentHeaderDiffAction())
	}
	a.chatCtrl().AgentOpenTurnDiffPreview(blkID, sess.ID, tx)
	tt.Frame()
	if fpBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview); fpBlk == nil {
		t.Fatalf("expected agentOpenTurnDiffPreview to open split FilePreview")
	} else if _, ok := a.explorer().PreviewSnapshot(fpBlk.ID); !ok {
		t.Fatalf("expected agentOpenTurnDiffPreview to populate FilePreview snapshot for %q", fpBlk.ID)
	}

	// 2. T3-style /goal command: the slash item seeds an editable native command
	// instead of opening a separate goal dialog.
	compR := requireButtonByAccessOrText(t, tt, tx.AgentComposerPlaceholder())
	tt.ClickAt(compR.X+20, compR.Y+10)
	tt.Frame()
	tt.Type("/goal")
	tt.Frame()
	if _, ok := tt.Find(tx.AgentSlashGoalDesc()); !ok {
		t.Fatalf("expected /goal slash command item in popup, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pv.Draft != "/goal " {
		t.Fatalf("expected accepting /goal to seed the command, draft=%q", pv.Draft)
	}
	waitGoalCond := func(cond func() bool) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			pumpWithAdvance(h, a, tt, 20*time.Millisecond)
			if cond() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	tt.Type("Keep CPU at zero when idle")
	tt.Key(0, ui.KeyEnter)
	waitGoalCond(func() bool { return sv.Goal != nil && sv.Goal.Objective == "Keep CPU at zero when idle" })
	if sv.Goal == nil || sv.Goal.Objective != "Keep CPU at zero when idle" {
		t.Fatalf("expected native /goal to set the thread goal, goal=%+v draft=%q status=%q err=%q", sv.Goal, pv.Draft, sv.Status, sv.TurnError)
	}
	if _, ok := tt.Find("Keep CPU at zero when idle"); !ok {
		t.Fatalf("expected goal line rendered at the end of the timeline, texts=%v", tt.Texts())
	}
	savePNG("goal-01-line")

	// Live language switch EN -> zh-Hans preserves the goal line and its state.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if _, ok := tt.Find("Keep CPU at zero when idle"); !ok {
		t.Fatalf("expected the goal line preserved after live language switch")
	}
	if !tt.HasText(a.msg().AgentGoalStatusPursuing()) {
		t.Fatalf("expected localized goal status after live language switch, texts=%v", tt.Texts())
	}
	savePNG("goal-02-zh-hans")
	a.prefs.Interface.Language = "en"
	tt.Frame()

	// Complete the goal turn and clear it through the same native command path.
	completeTurnAndSettle(sv.ActiveTurnID, 100)
	h.tr.emitNotify(context.Background(), "thread/goal/updated", map[string]any{
		"threadId": "thr-m2",
		"goal": map[string]any{
			"createdAt":       1700000100,
			"objective":       "Keep CPU at zero when idle",
			"status":          "paused",
			"threadId":        "thr-m2",
			"timeUsedSeconds": 1,
			"tokensUsed":      500,
			"updatedAt":       1700000300,
		},
	})
	pumpWithAdvance(h, a, tt, 20*time.Millisecond)
	if !tt.HasText(tx.AgentGoalResumeAction()) {
		t.Fatalf("expected Resume in the paused goal row, texts=%v", tt.Texts())
	}
	savePNG("goal-03-paused")
	resumeR := requireButtonByAccessOrText(t, tt, tx.AgentGoalResumeAction())
	tt.ClickAt(resumeR.X+resumeR.W/2, resumeR.Y+resumeR.H/2)
	waitGoalCond(func() bool {
		return sv.Goal != nil && agentproto.NormalizeThreadGoalStatus(sv.Goal.Status) == "active"
	})
	if sv.Goal == nil || agentproto.NormalizeThreadGoalStatus(sv.Goal.Status) != "active" {
		t.Fatalf("expected Resume to activate the goal, got %+v", sv.Goal)
	}
	completeTurnAndSettle(sv.ActiveTurnID, 100)
	a.chatCtrl().AgentSubmitPrompt(blkID, "/goal clear", false)
	waitGoalCond(func() bool { return sv.Goal == nil })
	if sv.Goal != nil {
		t.Fatalf("expected /goal clear to remove the native goal, got %+v", sv.Goal)
	}

	// A failed /goal set reports the provider error without inventing a goal.
	mu.Lock()
	goalFail = true
	mu.Unlock()
	a.chatCtrl().AgentSubmitPrompt(blkID, "/goal Rejected objective", false)
	waitGoalCond(func() bool { return strings.TrimSpace(sv.TurnError) != "" })
	mu.Lock()
	goalFail = false
	mu.Unlock()
	if sv.Goal != nil {
		t.Fatalf("expected the failed goal save to leave no goal, got %+v", sv.Goal)
	}
	if strings.TrimSpace(sv.TurnError) == "" {
		t.Fatal("expected the failed goal save to report an error")
	}
	sv.TurnError = ""
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	tt.Frame()

	// 3. Open /review slash command, switch target to baseBranch, enter branch, submit inline review.
	tt.ClickAt(compR.X+20, compR.Y+10)
	tt.Frame()
	tt.Type("/review")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !pv.ReqDeck.ReviewPopoverOpen {
		t.Fatalf("expected /review to open Review popover")
	}
	branchTab := requireButtonByAccessOrText(t, tt, tx.AgentReviewBaseBranch())
	tt.ClickAt(branchTab.X+branchTab.W/2, branchTab.Y+branchTab.H/2)
	tt.Frame()
	branchIn, ok := tt.Find(tx.AgentReviewBranchPlaceholder())
	if !ok {
		t.Fatalf("missing review branch input")
	}
	tt.ClickAt(branchIn.X+12, branchIn.Y+8)
	tt.Type("main")
	startRev := requireButtonByAccessOrText(t, tt, tx.AgentReviewStartAction())
	tt.ClickAt(startRev.X+startRev.W/2, startRev.Y+startRev.H/2)
	tt.Frame()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(reviewRequests)
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for review/start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	rp := reviewRequests[0]
	mu.Unlock()
	if rp["delivery"] != "inline" {
		t.Fatalf("expected inline delivery, got %v", rp["delivery"])
	}

	// 4. Footer Fork & Rollback pills (and live Animation Style: Off check).
	// Settle the review op and show its failure inline while the popover is still
	// open, then dismiss the popover so the fork check runs in the normal chat
	// state where the floating chip sits just above the composer.
	a.chatCtrl().FinishAgentPendingOp(chat.AgentPendingOpKey(chat.AgentPendingReview, sess.ID))
	pv.ReqDeck.ReviewPopoverOpen = true
	pv.ReqDeck.ReviewError = "review failed: upstream timeout"
	tt.Frame()
	if !tt.HasText("review failed: upstream timeout") {
		t.Fatalf("expected the review popover to show its failure, texts=%v", tt.Texts())
	}
	savePNG("review-01-failed")
	pv.ReqDeck.ReviewError = ""
	pv.ReqDeck.ReviewPopoverOpen = false
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected zero idle FramePending with motionOff at rest")
	}
	// A fork in flight swaps the footer icon for the shared loading glyph and
	// ignores extra clicks, then returns to the fork icon once it settles.
	forkKey := chat.AgentPendingOpKey(chat.AgentPendingFork, sess.ID)
	if !a.chatCtrl().BeginAgentPendingOp(forkKey, time.Minute, "") {
		t.Fatal("expected pending fork op to start")
	}
	tt.Frame()
	savePNG("fork-00-pending")
	if !tt.HasText(tx.AgentForkingAction()) {
		t.Fatalf("expected the floating fork progress chip, texts=%v", tt.Texts())
	}
	forkBusyR := requireButtonByAccessOrText(t, tt, tx.AgentForkingAction())
	tt.ClickAt(forkBusyR.X+forkBusyR.W/2, forkBusyR.Y+forkBusyR.H/2)
	tt.Frame()
	mu.Lock()
	pendingForkCount := forkCount
	mu.Unlock()
	if pendingForkCount != 0 {
		t.Fatalf("expected a pending fork to ignore duplicate clicks, got %d forks", pendingForkCount)
	}
	a.chatCtrl().FinishAgentPendingOp(forkKey)
	tt.Frame()
	// A failure swaps the same chip to its error summary in place, so the result
	// lands where the user watched the spinner instead of at the transcript end.
	a.chatCtrl().ShowAgentActionFailure(sess.ID, "fork failed: upstream timeout")
	tt.Frame()
	if !tt.HasText("fork failed: upstream timeout") {
		t.Fatalf("expected the floating chip to show the fork failure, texts=%v", tt.Texts())
	}
	savePNG("fork-01-failed")
	a.chatCtrl().ClearAgentActionNotices()
	tt.Frame()
	// Compaction started from /compact has no popover to report progress, so the
	// same floating chip carries its running state.
	sv.Compacting = true
	tt.Frame()
	if !tt.HasText(tx.AgentCompactingAction()) {
		t.Fatalf("expected the floating chip to show compaction progress, texts=%v", tt.Texts())
	}
	savePNG("compact-01-pending")
	sv.Compacting = false
	tt.Frame()
	forkBtnR := requireButtonByAccessOrText(t, tt, tx.AgentTurnForkAction())
	tt.ClickAt(forkBtnR.X+forkBtnR.W/2, forkBtnR.Y+forkBtnR.H/2)
	tt.Frame()
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	if blk == nil || blk.SessionID == sess.ID {
		mu.Lock()
		fc := forkCount
		mu.Unlock()
		t.Fatalf("expected active pane to switch to forked session, still on %q (forkCount=%d turnError=%q forkBtnR=%+v sessions=%d)", blk.SessionID, fc, sv.TurnError, forkBtnR, len(a.chatCtrl().State.Index.Sessions))
	}
	if _, ok := tt.Find("Branched reply"); !ok {
		t.Fatalf("expected forked session hydrated content, texts=%v", tt.Texts())
	}
	if !tt.HasText("Ended ") {
		t.Fatalf("expected assistant footer to show the turn end time, texts=%v", tt.Texts())
	}
	savePNG("rollback-01-user-meta")

	rbBtnR := requireButtonByAccessOrText(t, tt, tx.AgentTurnRollbackAction())
	tt.ClickAt(rbBtnR.X+rbBtnR.W/2, rbBtnR.Y+rbBtnR.H/2)
	tt.Frame()
	if _, ok := tt.Find(tx.AgentRollbackConfirmTitle()); !ok {
		t.Fatalf("expected rollback confirmation dialog, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentRollbackFilesTitle()) || !tt.HasText("README.md") {
		t.Fatalf("expected rollback dialog to list affected file changes, texts=%v", tt.Texts())
	}
	if len(a.chatCtrl().State.MediaModals.RollbackConfirm.ExpandedFiles) != 0 {
		t.Fatalf("expected rollback file diffs collapsed by default, got %+v", a.chatCtrl().State.MediaModals.RollbackConfirm.ExpandedFiles)
	}
	savePNG("rollback-02-confirm")

	// A rewind in flight replaces the dialog actions with the shared loading
	// state and comes back once it settles.
	rewindKey := chat.AgentPendingOpKey(chat.AgentPendingRewind, blk.SessionID)
	if !a.chatCtrl().BeginAgentPendingOp(rewindKey, time.Minute, "") {
		t.Fatal("expected pending rewind op to start")
	}
	tt.Frame()
	if !tt.HasText(tx.AgentRollingBackAction()) {
		t.Fatalf("expected rollback dialog busy state, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(tx.AgentRollbackConfirmAction()); ok {
		t.Fatal("expected rollback confirm action to hide while the rewind runs")
	}
	savePNG("rollback-02-pending")
	a.chatCtrl().FinishAgentPendingOp(rewindKey)
	tt.Frame()
	if _, ok := tt.Find(tx.AgentRollbackConfirmAction()); !ok {
		t.Fatalf("expected rollback confirm action back after the rewind settles, texts=%v", tt.Texts())
	}
	var fileR ui.Rect
	fileFound := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "README.md" && info.Bounds.W > 0 {
			fileR = info.Bounds
			fileFound = true
		}
	}
	if !fileFound {
		t.Fatalf("expected rollback dialog file row, texts=%v", tt.Texts())
	}
	tt.ClickAt(fileR.X+fileR.W/2, fileR.Y+fileR.H/2)
	tt.Frame()
	if !a.chatCtrl().State.MediaModals.RollbackConfirm.ExpandedFiles[0] {
		t.Fatalf("expected rollback file row to expand its diff on click")
	}
	if !tt.HasText("oldLine") && !tt.HasText("newLine") {
		t.Fatalf("expected expanded rollback file to render its diff, texts=%v", tt.Texts())
	}
	savePNG("rollback-02b-confirm-expanded")

	// A failed revert keeps the dialog open with the reason at the confirm point
	// instead of closing it and leaving the error at the transcript end.
	mu.Lock()
	revertFail = true
	mu.Unlock()
	failConfirmR := requireButtonByAccessOrText(t, tt, tx.AgentRollbackConfirmAction())
	tt.ClickAt(failConfirmR.X+failConfirmR.W/2, failConfirmR.Y+failConfirmR.H/2)
	failDeadline := time.Now().Add(2 * time.Second)
	for a.chatCtrl().State.MediaModals.RollbackConfirm.Err == "" {
		if time.Now().After(failDeadline) {
			t.Fatalf("timed out waiting for the rollback failure, dialog=%+v", a.chatCtrl().State.MediaModals.RollbackConfirm)
		}
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if !a.chatCtrl().State.MediaModals.RollbackConfirm.Open {
		t.Fatal("expected the rollback dialog to stay open after a failed revert")
	}
	if !tt.HasText("revert failed: upstream timeout") {
		t.Fatalf("expected the rollback dialog to show the failure, texts=%v", tt.Texts())
	}
	if got := a.chatCtrl().AgentActionNoticeActive(nil, blk.SessionID); got == "" {
		t.Fatal("expected the floating chip to carry the rollback failure too")
	}
	if _, ok := tt.Find(tx.AgentRollbackConfirmAction()); !ok {
		t.Fatalf("expected the confirm action back after the failed rewind settles, texts=%v", tt.Texts())
	}
	savePNG("rollback-02-failed")
	mu.Lock()
	revertFail = false
	revertCalls = nil
	mu.Unlock()
	tt.Frame()

	confirmR := requireButtonByAccessOrText(t, tt, tx.AgentRollbackConfirmAction())
	tt.ClickAt(confirmR.X+confirmR.W/2, confirmR.Y+confirmR.H/2)
	tt.Frame()
	mu.Lock()
	revs := append([]mockThreadRevertParams(nil), revertCalls...)
	mu.Unlock()
	if len(revs) != 1 || !strings.HasPrefix(revs[0].ThreadID, "thr-fork-") || revs[0].BeforeTurnID != "turn-m2-1" {
		t.Fatalf("expected footer rollback to call thread/revert for thr-fork-* before turn-m2-1, got %+v", revs)
	}
	if curSV := a.chatCtrl().State.Sessions[blk.SessionID]; curSV == nil || curSV.TurnError != "" || len(curSV.Items) != 0 {
		t.Fatalf("expected thread/revert to clear single-turn items without error, got %+v", curSV)
	}
	if pv := a.chatCtrl().State.EnsurePaneView(blk.ID); pv == nil || pv.Draft != "Branched prompt" {
		t.Fatalf("expected reverted message restored to composer, got %+v", pv)
	}
	savePNG("rollback-03-restored")

	// 5. Switch back to parent session and invoke /rollback slash command -> must also route through thread/revert.
	a.chatCtrl().SwitchBlockSessionWithDraftProject(blk, sess.ID, "")
	tt.Frame()
	parentRewindKey := chat.AgentPendingOpKey(chat.AgentPendingRewind, sess.ID)
	if !a.chatCtrl().BeginAgentPendingOp(parentRewindKey, time.Minute, "") {
		t.Fatal("expected parent rewind op to start")
	}
	tt.Frame()
	if !tt.HasText(tx.AgentRollingBackAction()) {
		t.Fatalf("expected a rewind started without a dialog to show the floating progress chip, texts=%v", tt.Texts())
	}
	a.chatCtrl().FinishAgentPendingOp(parentRewindKey)
	tt.Frame()
	compR2 := requireButtonByAccessOrText(t, tt, tx.AgentComposerPlaceholder())
	tt.ClickAt(compR2.X+20, compR2.Y+10)
	tt.Frame()
	tt.Type("/rollback")
	tt.Frame()
	if _, ok := tt.Find(tx.AgentSlashRollbackDesc()); !ok {
		t.Fatalf("expected /rollback slash command item in popup, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if _, ok := tt.Find(tx.AgentRollbackConfirmAction()); ok {
		slashConfirmR := requireButtonByAccessOrText(t, tt, tx.AgentRollbackConfirmAction())
		tt.ClickAt(slashConfirmR.X+slashConfirmR.W/2, slashConfirmR.Y+slashConfirmR.H/2)
		tt.Frame()
	}
	mu.Lock()
	revs = append([]mockThreadRevertParams(nil), revertCalls...)
	mu.Unlock()
	if len(revs) != 2 || revs[1].ThreadID != "thr-m2" || revs[1].BeforeTurnID != "turn-m2-1" {
		t.Fatalf("expected /rollback slash command to call thread/revert for thr-m2 before turn-m2-1, got %+v", revs)
	}
	origSV := a.chatCtrl().State.Sessions[sess.ID]
	nonSchedItems := 0
	if origSV != nil {
		for _, it := range origSV.Items {
			if it != nil && it.Kind != "scheduler_event" {
				nonSchedItems++
			}
		}
	}
	if origSV == nil || origSV.TurnError != "" || nonSchedItems != 0 {
		t.Fatalf("expected /rollback via thread/revert to clear parent turn without -32600 error, got %+v", origSV)
	}
}

func TestAgentBatch1ItemsInterleavingDynamicToolSidebarAndTrackScroll(t *testing.T) {
	var (
		thrMu     sync.Mutex
		threadSeq int
	)
	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "thread/start":
			thrMu.Lock()
			threadSeq++
			n := threadSeq
			thrMu.Unlock()
			if n >= 2 {
				tid := fmt.Sprintf("thr-m2-%d", n)
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               h.repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread":            mockThreadPayload(tid, h.repoDir),
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
		case "turn/start":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			if in.ThreadID != "thr-m2" {
				turnObj := map[string]any{"id": "turn-" + in.ThreadID, "status": "completed", "items": []any{}}
				b, _ := json.Marshal(map[string]any{"turn": turnObj})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
			}
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.Sessions[sess.ID]
	if _, _, err := h.svc.StartTurn(context.Background(), sess.ID, "init", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	pumpWithAdvance(h, a, tt, 20*time.Millisecond)

	// Create local PNG image for image_gen preview.
	genImgPath := filepath.Join(proj.RootPath, "generated-clay.png")
	if err := os.WriteFile(genImgPath, makeM2TestPNG(20, 16, color.RGBA{R: 210, G: 112, B: 74, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Chronological interleaving: thought + all 6+1 new ThreadItem types + overflowing pre-history for TrackScroll.
	var items []*chat.AgentRenderItem
	for i := 1; i <= 10; i++ {
		tid := fmt.Sprintf("t-pre-%d", i)
		items = append(items,
			&chat.AgentRenderItem{ID: fmt.Sprintf("pre-u-%d", i), TurnID: tid, Kind: "user", Text: fmt.Sprintf("Audit turn %d", i), Status: "completed", Completed: true},
			&chat.AgentRenderItem{
				ID:        fmt.Sprintf("pre-a-%d", i),
				TurnID:    tid,
				Kind:      "assistant",
				Text:      fmt.Sprintf("Pre-history section %d\n- Verified scroll lock\n- Checked timeline interleaving\n- Audited borders", i),
				Status:    "completed",
				Completed: true,
			},
		)
	}
	items = append(items,
		&chat.AgentRenderItem{ID: "th-1", TurnID: "t-b1", Kind: "thought", ThoughtSummary: "Checking diff first", Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "rev-en", TurnID: "t-b1", Kind: "review_entered", Text: "Inspecting changed packages", Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "img-1", TurnID: "t-b1", Kind: "image_gen", Query: genImgPath, Text: "Clay icon prism", Media: []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: genImgPath, Name: "generated-clay.png"}}, Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "hk-1", TurnID: "t-b1", Kind: "hook_prompt", Query: "run-42", Text: "Pre-flight check passed", Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "slp-1", TurnID: "t-b1", Kind: "sleep", Query: "2000", DurationMs: 2000, Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "fco-1", TurnID: "t-b1", Kind: "tool_output", ToolServer: "mcp", ToolName: "fetchDoc", Output: "Doc result summary", Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "rev-ex", TurnID: "t-b1", Kind: "review_exited", Text: "Review clean", Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "unk-1", TurnID: "t-b1", Kind: "unknown_item", ToolName: "futureCard", Output: `{"v":2}`, Status: "completed", Completed: true},
		&chat.AgentRenderItem{ID: "ans-b1", TurnID: "t-b1", Kind: "assistant", Text: "All 6+1 Batch 1 item kinds rendered in order.", Status: "completed", Completed: true},
	)
	sv.Items = items
	sv.Warnings = []string{"Sandbox token warning"}
	sv.ModelReroute = "gpt-5.4 → gpt-5.4-safe (highRiskCyberActivity)"
	sv.Goal = &agentproto.GoalState{Objective: "Maintain zero idle redraws"}
	sv.Status = "running"
	sv.ActiveTurnID = "t-b1"
	sv.ContentSeq++
	tt.Frame()

	// Verify banner texts and trace toggle expansion works independently without stealing TrackScroll.
	for _, want := range []string{"Maintain zero idle redraws", "Sandbox token warning", tx.AgentModelReroutedFmt(sv.ModelReroute)} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("missing banner text %q in texts=%v", want, tt.Texts())
		}
	}

	// Dismiss warning banner -> removed cleanly.
	if dismR, ok := tt.Find(tx.AgentDismissNotice()); ok {
		tt.ClickAt(dismR.X+dismR.W/2, dismR.Y+dismR.H/2)
		tt.Frame()
	}

	// Verify 3-input TrackScroll works properly with Goal/Warning bars mounted.
	if pv.Scroll.MaxY < 60 {
		t.Fatalf("expected scrollable timeline MaxY >= 60, got %.1f", pv.Scroll.MaxY)
	}
	tt.Wheel(650, 320, 0, -140)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatalf("wheel up failed to unpin")
	}
	tt.Wheel(650, 320, 0, pv.Scroll.MaxY+500)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("wheel down failed to re-pin")
	}
	for i := 0; i < 5; i++ {
		tt.Scroll(650, 320, 0, -8)
		tt.Frame()
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatalf("small trackpad swipe up failed to unpin")
	}
	tt.Scroll(650, 320, 0, pv.Scroll.MaxY+500)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("trackpad down failed to re-pin")
	}
	inR, _ := tt.Find(tx.AgentComposerPlaceholder())
	trackX := float32(1120 - 7)
	thumbY := inR.Y - 36
	tt.Move(trackX, thumbY)
	tt.Frame()
	tt.Press(trackX, thumbY)
	tt.Frame()
	tt.Move(trackX, thumbY-110)
	tt.Frame()
	tt.Release(trackX, thumbY-110)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatalf("scrollbar drag up failed to unpin")
	}
	tt.Move(trackX, thumbY-110)
	tt.Frame()
	tt.Press(trackX, thumbY-110)
	tt.Frame()
	tt.Move(trackX, thumbY+200)
	tt.Frame()
	tt.Release(trackX, thumbY+200)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("scrollbar drag down failed to re-pin")
	}

	// 2. Interactive DynamicToolCall approval card -> fill output & click Return output.
	sv.Status = "running"
	respCh := make(chan agentsvc.MockJSONRPCResponse, 1)
	go func() {
		r, _ := emitM2ServerRequest(h.tr, "dyn-ui-app", "item/tool/call", map[string]any{
			"callId":    "call-ui",
			"threadId":  "thr-m2",
			"turnId":    "t-b1",
			"tool":      "fetchSecret",
			"namespace": "vault",
			"arguments": map[string]any{"key": "api"},
		})
		respCh <- r
	}()
	for range 30 {
		pumpWithAdvance(h, a, tt, 15*time.Millisecond)
		if _, ok := tt.Find(tx.AgentReqDynamicToolTitle()); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := tt.Find(tx.AgentReqDynamicToolTitle()); !ok {
		t.Fatalf("expected DynamicToolCall title in request tray, texts=%v", tt.Texts())
	}
	outIn, ok := tt.Find(tx.AgentReqDynamicToolOutputPlaceholder())
	if !ok {
		if info, aok := tt.AccessByRole(ui.RoleTextField, tx.AgentReqDynamicToolTitle()); aok {
			outIn, ok = info.Bounds, true
		}
	}
	if !ok {
		t.Fatalf("missing DynamicToolCall output input; reqs=%d texts=%v", len(sv.PendingRequests), tt.Texts())
	}
	tt.ClickAt(outIn.X+14, outIn.Y+8)
	tt.Type("token-ok")
	allowR := requireButtonByAccessOrText(t, tt, tx.AgentReqDynamicToolRunAllow())
	tt.ClickAt(allowR.X+allowR.W/2, allowR.Y+allowR.H/2)
	tt.Frame()
	select {
	case r := <-respCh:
		if !strings.Contains(string(r.Result), "token-ok") {
			t.Fatalf("unexpected DynamicToolCall accept payload: %s", string(r.Result))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DynamicToolCall response")
	}

	// 3. Unread pixel dot + Archived Drawer (Unarchive + Delete).
	sess2, _, err := h.svc.CreateSession(proj.ID, "Unread Archived Candidate", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	// Start a turn on sess2 so it is non-empty and owns a real thread, then mark unread via notification.
	_, turnID, err := h.svc.StartTurn(context.Background(), sess2.ID, "hello second session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	started, _, ok := h.svc.FindSession(sess2.ID)
	if !ok || started.ActiveNativeThreadID() == "" {
		t.Fatalf("expected started session to own a thread, got %+v", started)
	}
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	sv2 := a.chatCtrl().State.EnsureSessionView(sess2.ID)
	sv2.Items = []*chat.AgentRenderItem{{ID: "u2", TurnID: "t2", Kind: "user", Text: "hi", Status: "completed", Completed: true}}
	h.tr.emitNotify(context.Background(), "thread/readState/changed", map[string]any{
		"threadId":  started.ActiveNativeThreadID(),
		"readState": map[string]any{"revision": "r3", "firstUnread": map[string]any{"type": "turn", "turnId": "t-b1"}},
	})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(sess2.ID); !ok || cur.Status != "running" || cur.HasUnread {
		t.Fatalf("expected a running session to carry no unread state while running, got %+v", cur)
	}
	if _, ok := tt.Find(tx.AgentUnreadBadgeTooltip()); ok {
		t.Fatal("expected unread badge to stay hidden while the session is running")
	}
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": started.ActiveNativeThreadID(),
		"turn":     map[string]any{"id": turnID, "status": "completed", "items": []any{}},
	})
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	tt.Frame()
	if _, ok := tt.Find(tx.AgentUnreadBadgeTooltip()); !ok {
		t.Fatal("expected unread badge on the unselected session after the turn completed")
	}
	rowR := requireButtonByAccessOrText(t, tt, "Unread Archived Candidate")
	tt.ClickAt(rowR.X+rowR.W/2, rowR.Y+rowR.H/2)
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(sess2.ID); !ok || cur.HasUnread {
		t.Fatalf("expected clicking unread session to call MarkSessionRead and clear HasUnread, got %+v", cur)
	}

	// Archive sess2 -> Settings > Archive -> click Unarchive -> re-archive -> click Delete.
	a.chatCtrl().AgentArchiveSession(sess2.ID)
	tt.Frame()
	archiveSettingsTester := testpreview.NewTester(t, a.settingsView, 900, 580)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	archiveSettingsTester.Frame()
	unarchR := requireButtonByAccessOrText(t, archiveSettingsTester, tx.ArchiveRestoreThread("Unread Archived Candidate"))
	archiveSettingsTester.ClickAt(unarchR.X+unarchR.W/2, unarchR.Y+unarchR.H/2)
	archiveSettingsTester.Frame()
	if _, ok := a.chatCtrl().AgentFindSession(sess2.ID); !ok {
		t.Fatalf("expected Unarchive to restore session to active Sessions")
	}

	a.chatCtrl().AgentArchiveSession(sess2.ID)
	archiveSettingsTester.Frame()
	delR := requireButtonByAccessOrText(t, archiveSettingsTester, tx.ArchiveDeleteThread("Unread Archived Candidate"))
	archiveSettingsTester.ClickAt(delR.X+delR.W/2, delR.Y+delR.H/2)
	archiveSettingsTester.Frame()
	confirmR := requireButtonByAccessOrText(t, archiveSettingsTester, tx.ArchiveDeleteConfirmAction())
	archiveSettingsTester.ClickAt(confirmR.X+confirmR.W/2, confirmR.Y+confirmR.H/2)
	archiveSettingsTester.Frame()
	if _, ok := a.chatCtrl().AgentFindSessionAny(sess2.ID); ok {
		t.Fatalf("expected permanent Delete to remove session from ArchivedSessions")
	}

	if tt.FramePending() {
		t.Fatalf("expected 0 idle FramePending with motionOff at test end")
	}
}

func TestAgentBatch1RenderArtifacts(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	h, a, tt, proj, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tt.SetSize(1200, 780)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.Sessions[sess.ID]
	if _, _, err := h.svc.StartTurn(context.Background(), sess.ID, "init", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	pumpWithAdvance(h, a, tt, 20*time.Millisecond)
	genImgPath := filepath.Join(proj.RootPath, "shot-img.png")
	_ = os.WriteFile(genImgPath, makeM2TestPNG(36, 24, color.RGBA{R: 224, G: 118, B: 68, A: 255}), 0o644)

	a.chatCtrl().ApplyAgentIndex(h.svc.Index())
	sv.TurnDiff = "--- a/app.go\n+++ b/app.go\n@@ -1,2 +1,3 @@\n func main() {\n+\tlog.Println(\"ok\")\n }\n"
	sv.Goal = &agentproto.GoalState{Objective: "Wire 100% of codex-sdk-go Batch 1"}
	sv.ModelReroute = "gpt-5.4 → gpt-5.4-safe (highRiskCyberActivity)"
	sv.Warnings = []string{"Guardian flagged unverified URL"}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-r", TurnID: "t-r", Kind: "user", Text: "Run code review & show diff", Status: "completed", Completed: true},
		{ID: "rev-r", TurnID: "t-r", Kind: "review_entered", Text: "Analyzing uncommitted edits", Status: "completed", Completed: true},
		{ID: "img-r", TurnID: "t-r", Kind: "image_gen", Query: genImgPath, Text: "Architectural diagram", Media: []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: genImgPath, Name: "shot-img.png"}}, Status: "completed", Completed: true},
		{ID: "a-r", TurnID: "t-r", Kind: "assistant", Text: "Review ready. Header Diff shows the full patch.", Status: "completed", Completed: true},
	}
	sv.Disclosures.ExpandedTools["img-r"] = true
	a.chatCtrl().AgentOpenReviewPopover(pv, time.Now())

	// Dark Glass EN (idle session)
	sv.Status = "idle"
	tt.SetDark(true)
	a.prefs.Interface.Scheme = 2
	a.material = 0
	a.prefs.Interface.Language = "en"
	save(tt, "batch1-dark-glass-en")

	// Light Classic ZH-Hans + DynamicToolCall
	pv.ReqDeck.ReviewPopoverOpen = false
	sv.Status = "running"
	go func() {
		_, _ = emitM2ServerRequest(h.tr, "dyn-shot", "item/tool/call", map[string]any{
			"callId":    "call-shot",
			"threadId":  "thr-m2",
			"turnId":    "t-r",
			"tool":      "inspectSchema",
			"namespace": "db",
			"arguments": map[string]any{"table": "sessions"},
		})
	}()
	pumpWithAdvance(h, a, tt, 30*time.Millisecond)
	tt.SetDark(false)
	a.prefs.Interface.Scheme = 1
	a.material = 1
	a.prefs.Interface.Language = "zh-Hans"
	save(tt, "batch1-light-classic-zh-dyntool")
}

func TestAgentRemoteRollbackNeverFlashesNewSessionPane(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script mock")
	}

	tmp := t.TempDir()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "preferences.json"))
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", tmp)
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "1")

	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mockCodexBin := filepath.Join(tmp, "codex")
	if err := os.WriteFile(mockCodexBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  echo \"codex-cli 0.169.0\"\n  exit 0\nfi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &testMockTransport{}

	var (
		mu              sync.Mutex
		turnSeq         int
		turnOrder       []string
		turnPrompts     = map[string]string{}
		turnReplies     = map[string]string{}
		revertDelayRead bool
	)
	makeTurn := func(tid string) map[string]any {
		return map[string]any{
			"id":         tid,
			"status":     "completed",
			"durationMs": 80,
			"items": []any{
				map[string]any{"type": "userMessage", "id": "u-" + tid, "content": []any{map[string]any{"type": "text", "text": turnPrompts[tid]}}},
				map[string]any{"type": "agentMessage", "id": "msg-" + tid, "text": turnReplies[tid], "phase": "final_answer"},
			},
		}
	}
	makeThread := func(threadID string, turns []any) map[string]any {
		return map[string]any{
			"id":            threadID,
			"projectId":     nil,
			"sessionId":     "rb-remote-sess",
			"cliVersion":    "0.169.0",
			"createdAt":     1700000000,
			"cwd":           repoDir,
			"modelProvider": "openai",
			"preview":       "",
			"source":        "exec",
			"status":        map[string]any{"type": "idle"},
			"turns":         turns,
			"updatedAt":     1700000000,
			"ephemeral":     false,
		}
	}
	snapshotTurnsLocked := func() []any {
		out := make([]any, 0, len(turnOrder))
		for _, tid := range turnOrder {
			out = append(out, makeTurn(tid))
		}
		return out
	}

	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "skills/list":
			b, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"cwd": repoDir, "errors": []any{}, "skills": []any{}}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start", "thread/resume":
			mu.Lock()
			turns := snapshotTurnsLocked()
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            makeThread("thr-rb-remote", turns),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var in struct {
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &in)
			prompt := ""
			for _, it := range in.Input {
				if it.Type == "text" {
					prompt = it.Text
					break
				}
			}
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-%d", turnSeq)
			reply := fmt.Sprintf("Turn %d reply.", turnSeq)
			turnOrder = append(turnOrder, tid)
			turnPrompts[tid] = prompt
			turnReplies[tid] = reply
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
			})
			go func(id, text string, seq int) {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-rb-remote",
					"turn":     map[string]any{"id": id, "status": "inProgress", "items": []any{}},
				})
				ts := int64(1700000000000 + seq*1000)
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-rb-remote",
					"turnId":        id,
					"completedAtMs": ts,
					"item": map[string]any{
						"type": "agentMessage",
						"id":   "msg-" + id,
						"text": text,
					},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-rb-remote",
					"turn":     map[string]any{"id": id, "status": "completed", "durationMs": 80, "items": []any{}},
				})
			}(tid, reply, turnSeq)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/turns/list":
			mu.Lock()
			desc := make([]any, 0, len(turnOrder))
			for i := len(turnOrder) - 1; i >= 0; i-- {
				desc = append(desc, makeTurn(turnOrder[i]))
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"data": desc})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/revert":
			var in mockThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			if idx := slices.Index(turnOrder, in.BeforeTurnID); idx >= 0 {
				turnOrder = turnOrder[:idx]
			}
			revertDelayRead = true
			turns := snapshotTurnsLocked()
			mu.Unlock()
			tr.emitNotify(context.Background(), "thread/reverted", map[string]any{
				"threadId": in.ThreadID,
			})
			b, _ := json.Marshal(map[string]any{
				"thread": makeThread(in.ThreadID, turns),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			mu.Lock()
			delay := revertDelayRead
			revertDelayRead = false
			mu.Unlock()
			if delay {
				time.Sleep(90 * time.Millisecond)
			}
			mu.Lock()
			turns := snapshotTurnsLocked()
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": makeThread("thr-rb-remote", turns)})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(resolved, log.New(io.Discard, "", 0), kongd.WithServerDeps(kongd.ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, mockCodexBin, nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		qMu   sync.Mutex
		queue []func()
	)
	enqueue := func(fn func()) {
		qMu.Lock()
		queue = append(queue, fn)
		qMu.Unlock()
	}
	drain := func() {
		for {
			qMu.Lock()
			if len(queue) == 0 {
				qMu.Unlock()
				return
			}
			cur := append([]func(){}, queue...)
			queue = nil
			qMu.Unlock()
			for _, fn := range cur {
				fn()
			}
		}
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.OnboardingCompleted = true
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueue

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cl, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "ui-rollback-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_index_changed", "agent_session_event", "agent_session_events_batch", "provider_binary_changed", "agent_experimental_changed":
				evCopy := ev
				enqueue(func() {
					a.chatCtrl().HandleAgentServerEvent(evCopy.Type, evCopy.Data)
				})
			}
		},
	})
	if err != nil {
		t.Fatalf("kongd.Connect: %v", err)
	}
	t.Cleanup(func() { cl.Close(context.Background()) })

	a.server.Cfg = resolved
	a.server.Client = cl
	a.server.Connected = true
	a.server.Gen = 1
	a.gwMgr().ApplyServerState(boot.State)
	a.chatCtrl().ApplyAgentIndex(boot.AgentIndex)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: mockCodexBin}

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{"name": "Repo", "root_path": repoDir}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessResp struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{"project_id": projResp.Project.ID, "title": "Rollback Session"}, &sessResp); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sessID := sessResp.Session.ID

	for _, prompt := range []string{"Turn 1 prompt", "Turn 2 prompt"} {
		before := func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(turnOrder)
		}()
		if _, err := cl.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessID, "prompt": prompt}, nil); err != nil {
			t.Fatalf("agent.turn.start(%q): %v", prompt, err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(turnOrder)
			mu.Unlock()
			if n > before {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		// Give turn/completed handler a moment to clear active turn state cleanly.
		time.Sleep(35 * time.Millisecond)
	}

	drain()
	var latestIdx agentproto.IndexSnapshot
	if _, err := cl.Call(ctx, "agent.index.list", nil, &latestIdx); err != nil {
		t.Fatalf("agent.index.list: %v", err)
	}
	a.chatCtrl().ApplyAgentIndex(latestIdx)
	a.chatCtrl().BindActivePaneToSession(sessID)
	a.chatCtrl().State.Attached[sessID] = true
	a.chatCtrl().AgentRehydrateSessionWithReset(sessID, false)

	tt := newTester(t, a)
	tx := a.msg()
	var blk *UIBlock
	for _, cand := range a.wsCtrl().EnsureLayout().Blocks {
		if cand != nil && cand.SessionID == sessID {
			blk = cand
			break
		}
	}
	if blk == nil {
		t.Fatal("missing bound block for session")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	sv := a.chatCtrl().State.Sessions[sessID]

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		drain()
		tt.Frame()
		if len(sv.Items) >= 4 && tt.HasText("Turn 1 prompt") && tt.HasText("Turn 2 reply.") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !tt.HasText("Turn 1 prompt") || !tt.HasText("Turn 2 reply.") {
		t.Fatalf("timed out loading 2 turns; items=%d texts=%v", len(sv.Items), tt.Texts())
	}

	assertNotNewSessionPane := func(stage string) {
		t.Helper()
		if a.chatCtrl().State.MediaModals.RollbackConfirm.Open {
			// While the modal confirmation dialog stays open in mygo v0.10.0,
			// background nodes are inert to AccessByRole; verify via rendered label box
			// that the composer stays docked at the bottom rather than hero-centered.
			compR, ok := tt.Find(tx.AgentComposerPlaceholder())
			if !ok || compR.Y < 520 {
				t.Fatalf("%s: expected bottom composer to stay docked in timeline behind modal dialog (ok=%v bounds=%+v)", stage, ok, compR)
			}
			return
		}
		if _, onHero := tt.AccessByRole(ui.RoleHeading, tx.AgentEmptySessionReady()); onHero {
			t.Fatalf("%s: unexpectedly jumped to New Session hero pane while rewinding active session (items=%d rewindInFlight=%d)", stage, len(sv.Items), sv.RewindInFlight)
		}
		comp, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder())
		if !ok || comp.Bounds.Y < 520 {
			t.Fatalf("%s: expected bottom composer to stay docked in timeline (ok=%v bounds=%+v)", stage, ok, comp.Bounds)
		}
	}

	clickBottomRollbackAndConfirm := func() {
		t.Helper()
		var best ui.AccessInfo
		found := false
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == tx.AgentTurnRollbackAction() {
				if !found || info.Bounds.Y > best.Bounds.Y {
					best = info
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("missing %q button; texts=%v", tx.AgentTurnRollbackAction(), tt.Texts())
		}
		tt.ClickAt(best.Bounds.X+best.Bounds.W/2, best.Bounds.Y+best.Bounds.H/2)
		tt.Frame()
		confirmR := requireButtonByAccessOrText(t, tt, tx.AgentRollbackConfirmAction())
		tt.ClickAt(confirmR.X+confirmR.W/2, confirmR.Y+confirmR.H/2)
		tt.Frame()
	}

	// 1. Roll back Turn 2 -> check EVERY frame across delayed post-revert hydration.
	clickBottomRollbackAndConfirm()
	rb2Deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(rb2Deadline) {
		drain()
		tt.Frame()
		assertNotNewSessionPane("rollback-turn-2")
		if sv.RewindInFlight > 0 && len(sv.Items) < 2 {
			t.Fatalf("rollback-turn-2 cleared items mid-flight before HydrateResult arrived: len=%d", len(sv.Items))
		}
		if sv.RewindInFlight == 0 && len(sv.Items) == 2 && pv.Draft == "Turn 2 prompt" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	assertNotNewSessionPane("rollback-turn-2-settled")
	if len(sv.Items) != 2 || !tt.HasText("Turn 1 prompt") || !tt.HasText("Turn 1 reply.") || tt.HasText("Turn 2 reply.") || pv.Draft != "Turn 2 prompt" {
		t.Fatalf("unexpected state after turn-2 rollback: items=%d draft=%q texts=%v", len(sv.Items), pv.Draft, tt.Texts())
	}

	// 2. Roll back Turn 1 -> remaining turns become 0, session must STILL stay on timeline pane (never jump to New Session hero).
	clickBottomRollbackAndConfirm()
	rb1Deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(rb1Deadline) {
		drain()
		tt.Frame()
		assertNotNewSessionPane("rollback-turn-1")
		if sv.RewindInFlight == 0 && len(sv.Items) == 0 && pv.Draft == "Turn 1 prompt" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	assertNotNewSessionPane("rollback-turn-1-settled")
	if len(sv.Items) != 0 || pv.Draft != "Turn 1 prompt" {
		t.Fatalf("unexpected state after turn-1 rollback: items=%d draft=%q", len(sv.Items), pv.Draft)
	}
}
