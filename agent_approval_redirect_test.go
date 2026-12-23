package main

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

// A message sent next to an approval card redirects the agent, as in T3 Code:
// the approval is declined and the message steers the turn, also when follow-ups
// are set to queue.
func TestAgentMessageDeclinesShownApproval(t *testing.T) {
	var (
		mu     sync.Mutex
		steers []string
	)
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/steer" {
			mu.Lock()
			steers = append(steers, string(req.Params))
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: []byte(`{"turnId":"turn-m2-1"}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	a.prefs.Interface.FollowUpBehavior = "queue"
	tx := a.msg()

	reply := make(chan string, 1)
	go func() {
		r, err := emitM2ServerRequest(h.tr, 301, "item/commandExecution/requestApproval", map[string]any{
			"threadId": "thr-m2", "turnId": "turn-m2-1", "itemId": "cmd-1", "startedAtMs": 1000,
			"command": "rm -rf build", "cwd": h.repoDir, "availableDecisions": []any{"accept", "decline", "cancel"},
		})
		if err != nil {
			reply <- err.Error()
			return
		}
		reply <- string(r.Result)
	}()
	waitForPendingReqUI(t, h, a, tt, sess.ID)

	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Keep the build folder, clean the cache instead")
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); !ok {
		t.Fatalf("expected Steer while an approval is shown, texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "approval-redirect")
	tt.Key(0, ui.KeyEnter)

	deadline := time.After(3 * time.Second)
	var decision string
	for decision == "" {
		h.pump(a, tt)
		select {
		case decision = <-reply:
		case <-deadline:
			t.Fatal("the approval was not declined")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if !strings.Contains(decision, `"decline"`) {
		t.Fatalf("approval answered with %s", decision)
	}
	steered := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), steers...)
	}
	for until := time.Now().Add(3 * time.Second); len(steered()) == 0 && time.Now().Before(until); {
		h.pump(a, tt)
		time.Sleep(5 * time.Millisecond)
	}
	if got := steered(); len(got) != 1 || !strings.Contains(got[0], "clean the cache instead") {
		t.Fatalf("message did not steer the turn: %v", got)
	}
	pumpWithAdvance(h, a, tt, 300*time.Millisecond)
	if sv := a.chatCtrl().State.Sessions[sess.ID]; len(sv.PendingRequests) != 0 || len(h.svc.QueuedTurns(sess.ID)) != 0 {
		t.Fatalf("card or queued message left: %+v %+v", sv.PendingRequests, h.svc.QueuedTurns(sess.ID))
	}
}
