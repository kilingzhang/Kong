//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"testing"
	"time"
)

func TestAllowForSessionIsRememberedByKong(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, err := svc.AddProject("Grants", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newSession := func() agentproto.Session {
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID, Engine: agentproto.EngineClaude, Title: "Grants", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	n := 0
	request := func(key string) ApprovalRequest {
		n++
		id := "req-" + string(rune('a'+n))
		return ApprovalRequest{RequestID: id, ItemID: id, Kind: agentproto.PendingRequestCommandExecution, ToolName: "Terminal", SessionGrantKey: key}
	}
	// asked has the agent ask, and answers with reply when the user is asked.
	asked := func(sessionID, key string, reply agentproto.RequestDecision) (agentproto.RequestDecision, bool) {
		t.Helper()
		req := request(key)
		got := make(chan agentproto.RequestDecision, 1)
		go func() {
			dec, _ := svc.handleDriverApproval(ctx, sessionID, req)
			got <- dec
		}()
		for {
			select {
			case dec := <-got:
				return dec, false
			case <-ctx.Done():
				t.Fatal("nobody was asked and nothing was answered")
			case <-time.After(5 * time.Millisecond):
			}
			if svc.RespondRequest(ctx, sessionID, req.RequestID, reply) == nil {
				return <-got, true
			}
		}
	}
	once := agentproto.RequestDecision{Action: "accept"}
	forSession := agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session"}
	expect := func(what, sessionID, key string, reply agentproto.RequestDecision, wantAsked bool) {
		t.Helper()
		dec, wasAsked := asked(sessionID, key, reply)
		if wasAsked != wantAsked || dec.Action == "" || dec.Action == "cancel" || dec.Action == "decline" {
			t.Fatalf("%s: asked = %v, want %v (answer %+v)", what, wasAsked, wantAsked, dec)
		}
	}

	sess, other := newSession(), newSession()
	expect("first", sess.ID, "go test", once, true)
	expect("allowed once only", sess.ID, "go test", forSession, true)
	expect("allowed for the session", sess.ID, "go test", once, false)
	expect("another command", sess.ID, "rm -rf build", once, true)
	expect("another session", other.ID, "go test", once, true)
	expect("nothing to recognize it by", sess.ID, "", forSession, true)
	expect("still nothing to recognize it by", sess.ID, "", once, true)

	setSession := func(fn func(*agentproto.Session)) {
		t.Helper()
		if _, _, err := svc.store.UpdateSession(sess.ID, fn); err != nil {
			t.Fatal(err)
		}
	}
	setSession(func(s *agentproto.Session) { s.RuntimeMode = agentproto.RuntimeModeReadOnly })
	expect("a stricter mode", sess.ID, "go test", once, true)
	setSession(func(s *agentproto.Session) { s.RuntimeMode = agentproto.RuntimeModeWorkspaceWrite })
	expect("back in the mode it was given in", sess.ID, "go test", once, false)

	// What Kong itself refuses stays refused.
	chain := NewHookChain(NewProfileRegistry())
	chain.Register(&stubSchedulerModule{id: "goal", order: OrderGoal, approvalFn: func(context.Context, *agentproto.Session, ApprovalRequest) (ApprovalDecision, error) {
		return ApprovalDecision{Action: ApprovalDeny, Reason: "gate"}, nil
	}})
	before := svc.HookChain()
	svc.SetHookChain(chain)
	setSession(func(s *agentproto.Session) { s.Schedulers.Goal = &agentproto.GoalState{Status: "active"} })
	if dec, wasAsked := asked(sess.ID, "go test", once); wasAsked || dec.Action != "decline" {
		t.Fatalf("a refused call was answered %+v, asked = %v", dec, wasAsked)
	}
	svc.SetHookChain(before)
	setSession(func(s *agentproto.Session) { s.Schedulers.Goal = nil })

	svc.dropSessionState(sess.ID)
	expect("after the session was dropped", sess.ID, "go test", once, true)
}
