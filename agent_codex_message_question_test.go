package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

// Codex can ask while it keeps working (Persistent mode). As in T3 Code, the
// question is a card, not a reply, and holds up nothing. The answer reaches
// Codex as the user's message: into the running turn, or as a new turn once
// it ended. Skip closes the card and sends nothing.
func TestAgentCodexMessageQuestionCards(t *testing.T) {
	var (
		mu     sync.Mutex
		steers []string
		starts []string
	)
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "turn/steer":
			steers = append(steers, string(req.Params))
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: []byte(`{"turnId":"turn-m2-1"}`)}, true, nil
		case "turn/start":
			starts = append(starts, string(req.Params))
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.tx()
	sent := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return len(steers), len(starts)
	}
	_, startsBefore := sent()

	ask := func(itemID string, question map[string]any) {
		item := map[string]any{
			"type": "agentMessage", "id": itemID, "phase": "final_answer", "delivery": "async",
			"text": "raw question text " + itemID, "questions": []any{question},
		}
		h.tr.emitNotify(context.Background(), "item/started", map[string]any{"threadId": "thr-m2", "turnId": "turn-m2-1", "startedAtMs": time.Now().UnixMilli(), "item": item})
		h.tr.emitNotify(context.Background(), "item/completed", map[string]any{"threadId": "thr-m2", "turnId": "turn-m2-1", "completedAtMs": time.Now().UnixMilli(), "item": item})
		waitForPendingReqUI(t, h, a, tt, sess.ID)
		if h.svc.WaitsOnUser(sess.ID) {
			t.Fatal("a question asked without waiting must not hold up the turn")
		}
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.ItemByID[itemID] != nil {
			t.Fatalf("the question also showed as a reply: %+v", sv.ItemByID[itemID])
		}
		if tt.HasText("raw question text " + itemID) {
			t.Fatal("the raw question message is on screen")
		}
	}
	cardGone := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			h.pump(a, tt)
			tt.Frame()
			if sv := a.chatCtrl().State.Sessions[sess.ID]; sv == nil || len(sv.PendingRequests) == 0 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("the card stayed after it was answered")
	}
	clickText := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q, texts=%v", label, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
	}

	// 1. Answered while the turn runs: the answer steers that turn.
	ask("ask-1", map[string]any{"title": "Which branch should I deploy?", "options": []any{"main", "dev"}})
	if !tt.HasText("Which branch should I deploy?") || !tt.HasText("dev") {
		t.Fatalf("question card missing, texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "codex-message-question-card")
	clickText("dev")
	clickText(tx.AgentSubmit())
	cardGone()
	deadline := time.Now().Add(3 * time.Second)
	for n, _ := sent(); n == 0 && time.Now().Before(deadline); n, _ = sent() {
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if len(steers) != 1 || !strings.Contains(steers[0], `Which branch should I deploy?\ndev`) {
		mu.Unlock()
		t.Fatalf("answer did not steer the running turn: %v", steers)
	}
	mu.Unlock()

	// 2. Skip closes the card and sends nothing.
	ask("ask-2", map[string]any{"title": "Should I also update the docs?", "options": []any{"Yes", "No"}})
	clickText(tx.AgentSkip())
	cardGone()
	time.Sleep(100 * time.Millisecond)
	h.pump(a, tt)
	if s, st := sent(); s != 1 || st != startsBefore {
		t.Fatalf("Skip sent a message: steers=%d starts=%d", s, st-startsBefore)
	}

	// 3. Answered after the turn ended: the answer starts a new turn. A typed answer works too.
	ask("ask-3", map[string]any{"title": "What should the release be called?"})
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2", "turn": map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_completed")
	tt.Frame()
	if sv := a.chatCtrl().State.Sessions[sess.ID]; sv == nil || len(sv.PendingRequests) != 1 {
		t.Fatal("the card must outlive the turn that asked it")
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentOtherAnswer())
	if !ok {
		t.Fatalf("missing typed-answer field, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	tt.Frame()
	tt.Type("Northwind")
	tt.Frame()
	clickText(tx.AgentSubmit())
	cardGone()
	deadline = time.Now().Add(3 * time.Second)
	for _, st := sent(); st == startsBefore && time.Now().Before(deadline); _, st = sent() {
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != startsBefore+1 || !strings.Contains(starts[len(starts)-1], `What should the release be called?\nNorthwind`) {
		t.Fatalf("answer after the turn did not start a new one: %v", starts[startsBefore:])
	}
	if len(steers) != 1 {
		t.Fatal(fmt.Sprintf("unexpected extra steer: %v", steers))
	}
}
