package main

import (
	chat "kong/internal/ui/chat"
	"encoding/json"
	"fmt"
	"kong/internal/client/agentchat"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentTurnCanForkExcludesOnlyActiveTurn(t *testing.T) {
	sv := &chat.SessionView{SessionCore: agentchat.SessionCore{Status: "running", ActiveTurnID: "turn-active"}}
	cases := []struct {
		name string
		sv   *chat.SessionView
		item *chat.AgentRenderItem
		want bool
	}{
		{
			name: "completed historical turn",
			sv:   sv,
			item: &chat.AgentRenderItem{TurnID: "turn-done", Status: "completed", Completed: true},
			want: true,
		},
		{
			name: "active turn",
			sv:   sv,
			item: &chat.AgentRenderItem{TurnID: "turn-active", Status: "completed", Completed: true},
			want: false,
		},
		{
			name: "running item",
			sv:   sv,
			item: &chat.AgentRenderItem{TurnID: "turn-done", Status: "running"},
			want: false,
		},
		{
			name: "missing turn id",
			sv:   sv,
			item: &chat.AgentRenderItem{Status: "completed", Completed: true},
			want: false,
		},
		{
			name: "nil view",
			sv:   nil,
			item: &chat.AgentRenderItem{TurnID: "turn-done", Status: "completed", Completed: true},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chat.AgentTurnCanFork(tc.sv, tc.item); got != tc.want {
				t.Fatalf("agentTurnCanFork() = %v, want %v", got, tc.want)
			}
		})
	}
}

type mockThreadForkParams struct {
	ThreadID   string  `json:"threadId"`
	LastTurnID *string `json:"lastTurnId,omitempty"`
}

func TestAgentRunningSessionKeepsForkOnCompletedTurns(t *testing.T) {
	var (
		mu     sync.Mutex
		forks  []mockThreadForkParams
		forkCh = make(chan mockThreadForkParams, 1)
	)
	_, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method != "thread/fork" {
			return agentsvc.MockJSONRPCResponse{}, false, nil
		}
		var in mockThreadForkParams
		_ = json.Unmarshal(req.Params, &in)
		mu.Lock()
		forks = append(forks, in)
		mu.Unlock()
		forkCh <- in
		b, _ := json.Marshal(map[string]any{
			"approvalPolicy":    "on-request",
			"approvalsReviewer": "user",
			"cwd":               h.repoDir,
			"model":             "gpt-5.4",
			"modelProvider":     "openai",
			"sandbox":           map[string]any{"type": "workspaceWrite"},
			"thread":            mockThreadPayload("thr-fork-running", h.repoDir),
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})
	tx := a.msg()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if sv == nil {
		t.Fatal("missing session view")
	}
	now := time.Now().UnixMilli()
	sv.Items = nil
	for i := 1; i <= 3; i++ {
		turnID := fmt.Sprintf("turn-%d", i)
		sv.Items = append(sv.Items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("u-%d", i), TurnID: turnID, Kind: "user",
				Text: fmt.Sprintf("Question %d", i), Status: "completed", Completed: true,
				SentAtMs: now + int64(i*1000),
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("a-%d", i), TurnID: turnID, Kind: "assistant", Phase: "final_answer",
				Text: fmt.Sprintf("Answer %d", i), Status: "completed", Completed: true,
				StartedAtMs: now + int64(i*1000), CompletedAtMs: now + int64(i*1000+500),
			},
		)
	}
	sv.Status = "running"
	sv.ActiveTurnID = "turn-3"
	sv.Hydration.Hydrated = true
	sv.ContentSeq++
	tt.Frame()

	forkName := tx.AgentTurnForkAction()
	var forkButtons []ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == forkName {
			forkButtons = append(forkButtons, info.Bounds)
		}
	}
	if len(forkButtons) != 2 {
		t.Fatalf("running session exposed %d fork buttons, want 2 completed historical turns; texts=%v", len(forkButtons), tt.Texts())
	}
	if active, ok := tt.Find("Answer 3"); ok && active.H > 0 {
		for _, r := range forkButtons {
			if r.Y >= active.Y && r.Y <= active.Y+active.H+40 {
				t.Fatalf("active turn exposed a fork button at %+v (answer=%+v)", r, active)
			}
		}
	}

	first, ok := tt.Find("Answer 1")
	if !ok {
		t.Fatalf("first completed answer not rendered; texts=%v", tt.Texts())
	}
	tt.Move(first.X+first.W/2, first.Y+first.H/2)
	tt.Frame()
	forkBtn := requireButtonByAccessOrText(t, tt, forkName)
	tt.ClickAt(forkBtn.X+forkBtn.W/2, forkBtn.Y+forkBtn.H/2)
	tt.Frame()

	select {
	case got := <-forkCh:
		if got.LastTurnID == nil || *got.LastTurnID != "turn-1" {
			t.Fatalf("fork lastTurnId = %v, want turn-1", got.LastTurnID)
		}
	case <-time.After(3 * time.Second):
		mu.Lock()
		calls := append([]mockThreadForkParams(nil), forks...)
		mu.Unlock()
		t.Fatalf("timed out waiting for thread/fork, calls=%+v", calls)
	}
}
