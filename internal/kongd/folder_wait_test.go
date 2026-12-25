package kongd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// quietFolder makes the project's computer reachable but silent when it is
// asked for its folder, as on a road whose delay is above every time limit.
func quietFolder(p *chatHomePair) *atomic.Bool {
	quiet := new(atomic.Bool)
	hooks := p.chat.buildAttachedWorkspaceHooks()
	borrow := hooks.Borrow
	hooks.Borrow = func(ctx context.Context, device string, in agentproto.AttachWorkspaceInput) (agentsvc.BorrowedFolder, error) {
		if quiet.Load() {
			return agentsvc.BorrowedFolder{}, kongproto.NewAPIError(kongproto.ErrCodeDeadlineExceeded, 504, "no answer")
		}
		return borrow(ctx, device, in)
	}
	p.chat.agent.SetAttachedWorkspaceHooks(hooks)
	return quiet
}

func (p *chatHomePair) prompts() []string {
	p.chat.engine.mu.Lock()
	defer p.chat.engine.mu.Unlock()
	var out []string
	for _, turn := range p.chat.engine.turns {
		out = append(out, turn.Prompt)
	}
	return out
}

func (p *chatHomePair) sentOnce(t *testing.T, prompt string) {
	t.Helper()
	eventually(t, "the message to reach the agent", func() bool {
		return slices.ContainsFunc(p.prompts(), func(got string) bool { return strings.Contains(got, prompt) })
	})
	n := 0
	for _, got := range p.prompts() {
		if strings.Contains(got, prompt) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the agent got %q %d times", prompt, n)
	}
}

func TestAMessageWaitsForAProjectThatDoesNotAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	quiet := quietFolder(p)
	quiet.Store(true)

	// A new chat opens at once, and says that its message did not start.
	var created struct {
		Session     agentproto.Session `json:"session"`
		TurnStarted bool               `json:"turn_started"`
	}
	callInto(t, ctx, p.chat.rpc, "agent.session.create", map[string]any{
		"project_id": p.projectID, "project_host": p.project.hostID, "engine": agentproto.EngineFake,
		"initial_turn": map[string]any{"prompt": "hello there", "skip_translation": true},
	}, &created)
	if created.Session.ID == "" || created.TurnStarted {
		t.Fatalf("created = %+v", created)
	}

	var sent agentproto.EnqueueTurnResult
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{
		"session_id": created.Session.ID, "prompt": "hello there", "skip_translation": true, "client_message_id": "m1",
	}, &sent)
	if sent.Queued == nil {
		t.Fatalf("the message does not wait: %+v", sent)
	}
	got := p.session(t, created.Session.ID)
	if got.FolderWait == nil || got.Status == "error" || got.LastError != "" {
		t.Fatalf("waiting chat = wait %+v, status %q, error %q", got.FolderWait, got.Status, got.LastError)
	}

	quiet.Store(false)
	p.sentOnce(t, "hello there")
	eventually(t, "the wait to end", func() bool {
		s := p.session(t, created.Session.ID)
		return s.FolderWait == nil && s.Status != "error" && len(p.chat.agent.QueuedTurns(s.ID)) == 0
	})
}

// The folder answered, and stopped to just as the agent went into it.
func TestAnAgentThatCannotEnterTheFolderStartsAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.chat.engine.failOpen(errors.New("claude initialize failed: claude process exited: line 1: cd: /ws/g0: Operation timed out"), 2)

	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "once only", "skip_translation": true}, nil)
	p.sentOnce(t, "once only")
	eventually(t, "the wait to end", func() bool { return p.session(t, sess.ID).FolderWait == nil })
	if got := p.session(t, sess.ID); got.Status == "error" || got.LastError != "" {
		t.Fatalf("chat = %q, %q", got.Status, got.LastError)
	}
}

func TestAWaitingMessageCanBeTakenBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	quiet := quietFolder(p)
	hold := func(prompt string) (string, string) {
		sess := p.create(t, ctx, nil)
		quiet.Store(true)
		var sent agentproto.EnqueueTurnResult
		callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": prompt, "skip_translation": true}, &sent)
		if sent.Queued == nil {
			t.Fatalf("%q does not wait", prompt)
		}
		return sess.ID, sent.Queued.ID
	}

	removed, queueID := hold("removed")
	if _, _, ok, err := p.chat.agent.RemoveQueuedTurn(removed, queueID); !ok || err != nil {
		t.Fatalf("remove = %v, %v", ok, err)
	}
	quiet.Store(false)
	stopped, _ := hold("stopped")
	if err := p.chat.agent.InterruptTurn(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	quiet.Store(false)

	eventually(t, "both waits to end", func() bool {
		return p.session(t, removed).FolderWait == nil && p.session(t, stopped).FolderWait == nil
	})
	time.Sleep(3 * time.Second)
	if got := p.prompts(); len(got) != 0 {
		t.Fatalf("the agent got %q", got)
	}
	if got := p.chat.agent.QueuedTurns(stopped); len(got) != 1 {
		t.Fatalf("a stopped message is lost: %+v", got)
	}
}

func TestAWaitingMessageOutlivesARestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	quietFolder(p).Store(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "after a restart", "skip_translation": true}, nil)
	if p.session(t, sess.ID).FolderWait == nil {
		t.Fatal("the message does not wait")
	}
	p.restart(t, ctx, &p.chat)
	p.sentOnce(t, "after a restart")
}

// "Send now" cannot make a silent computer answer. It must not lose the
// message or its wait either, and a message that was stopped waits again.
func TestSendNowKeepsAWaitingMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	quiet := quietFolder(p)
	quiet.Store(true)
	var ids []string
	for _, prompt := range []string{"written first", "sent now"} {
		var sent agentproto.EnqueueTurnResult
		callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": prompt, "skip_translation": true}, &sent)
		if sent.Queued == nil {
			t.Fatalf("%q does not wait", prompt)
		}
		ids = append(ids, sent.Queued.ID)
	}
	sendNow := func() {
		t.Helper()
		var res agentproto.SteerQueuedTurnResult
		callInto(t, ctx, p.chat.rpc, "agent.turn.queue.steer", map[string]any{"session_id": sess.ID, "queue_id": ids[1]}, &res)
		got := p.session(t, sess.ID)
		if res.TurnID != "" || len(res.QueuedTurns) != 2 || res.QueuedTurns[0].ID != ids[1] || got.FolderWait == nil || got.Status == "error" {
			t.Fatalf("after Send now: %+v, wait %+v, status %q", res, got.FolderWait, got.Status)
		}
	}
	sendNow()
	if err := p.chat.agent.InterruptTurn(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the wait to stop", func() bool { return p.session(t, sess.ID).FolderWait == nil })
	sendNow()

	quiet.Store(false)
	p.sentOnce(t, "sent now")
	p.sentOnce(t, "written first")
	if got := p.prompts(); !strings.Contains(got[0], "sent now") {
		t.Fatalf("order = %q", got)
	}
}
