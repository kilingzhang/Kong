package agentsvc

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A message that comes after a turn ended, while Kong still settles it, finds
// the session running and is queued. It must start the next turn by itself.
func TestMessageDuringSettlementStartsTheNextTurn(t *testing.T) {
	e := newBotEnv(t, nil)
	proj, _, err := e.svc.AddProject("repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := e.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "test"}
	}); err != nil {
		t.Fatal(err)
	}
	sent := false
	hc := NewHookChain(e.svc.ProfileRegistry())
	hc.Register(&stubSchedulerModule{id: "goal", order: OrderGoal,
		settledFn: func(ctx context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			if !sent {
				sent = true
				res, err := e.svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "And one more thing"})
				if err != nil || res.Dispatched {
					t.Errorf("sent during settlement = %+v, %v, want it queued", res, err)
				}
			}
			return SettledAction{Kind: SettledLetRest}, nil
		},
	})
	e.svc.SetHookChain(hc)
	if _, _, err := e.svc.StartTurnWithOptions(context.Background(), sess.ID, "First", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	botWait(t, "the queued message to start a turn", func() bool { return len(e.driver.allPrompts()) == 2 })
	botWait(t, "the session to rest", func() bool {
		st, _, _ := e.svc.store.FindSession(sess.ID)
		return st.Status == "idle" && !e.svc.hasQueuedTurns(sess.ID)
	})
	time.Sleep(50 * time.Millisecond)
	if n := len(e.driver.allPrompts()); n != 2 {
		t.Fatalf("%d turns, want 2", n)
	}
}

// A turn may be over before the one who starts it from the queue is done with
// it, for example when the agent refuses at once. The message behind it goes out
// all the same, and the chat comes to rest.
func TestTurnsThatEndAtOnceEmptyTheQueue(t *testing.T) {
	e := newBotEnv(t, nil)
	proj, _, err := e.svc.AddProject("repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const chats, messages = 40, 5
	var ids []string
	for range chats {
		sess, _, err := e.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sess.ID)
		for range messages {
			if _, err := e.svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "Next"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range ids {
		botWait(t, "the chat to come to rest with nothing left to send", func() bool {
			st, _, _ := e.svc.store.FindSession(id)
			return st.Status == "idle" && !e.svc.hasQueuedTurns(id)
		})
	}
	if n := len(e.driver.allPrompts()); n != chats*messages {
		t.Fatalf("%d turns, want %d", n, chats*messages)
	}
}
