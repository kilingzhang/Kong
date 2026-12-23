//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// memoryCodex keeps threads the way Codex 0.179.0 does: a fork copies the turns
// up to lastTurnId with their IDs and leaves the original alone.
type memoryCodex struct {
	mu            sync.Mutex
	repo          string
	tr            *mockTransport
	threads       map[string][]string // turn IDs, oldest first
	prompts       map[string]string
	archived      []string
	deleted       []string
	seq           int
	ignoresTarget bool // a Codex that does not know lastTurnId
	holdTurns     bool // turns run until they are interrupted
	noRevert      bool // a Codex without thread/revert
	diesInRevert  bool // the server dies while it waits for thread/revert
	revertLies    bool // thread/revert answers without removing anything
}

func (m *memoryCodex) turnWire(id string) map[string]any {
	return map[string]any{"id": id, "status": "completed", "items": []any{
		map[string]any{"type": "userMessage", "id": "u-" + id, "content": []any{map[string]any{"type": "text", "text": m.prompts[id]}}},
		map[string]any{"type": "agentMessage", "id": "a-" + id, "text": "ok"},
	}}
}

func (m *memoryCodex) finish(threadID, turnID, status string) {
	m.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": threadID, "turn": map[string]any{"id": turnID, "status": status, "items": []any{}},
	})
}

func (m *memoryCodex) handle(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
	var in struct {
		ThreadID   string `json:"threadId"`
		LastTurnID string `json:"lastTurnId"`
		BeforeTurn string `json:"beforeTurnId"`
		TurnID     string `json:"turnId"`
		Limit      int    `json:"limit"`
		Input      []struct {
			Text string `json:"text"`
		} `json:"input"`
	}
	_ = json.Unmarshal(req.Params, &in)
	m.mu.Lock()
	defer m.mu.Unlock()
	reply := func(v any) (protocol.Response, bool, error) {
		b, _ := json.Marshal(v)
		return protocol.Response{ID: req.ID, Result: b}, true, nil
	}
	fail := func(msg string) (protocol.Response, bool, error) {
		return protocol.Response{ID: req.ID, Error: &protocol.Error{Code: -32600, Message: msg}}, true, nil
	}
	opened := func(id string) (protocol.Response, bool, error) {
		return reply(map[string]any{
			"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": m.repo, "model": "gpt-5.4",
			"modelProvider": "openai", "sandbox": map[string]any{"type": "workspaceWrite"}, "thread": m2ThreadWire(id, m.repo, []any{}),
		})
	}
	switch req.Method {
	case "thread/start":
		m.seq++
		id := fmt.Sprintf("thr-%d", m.seq)
		m.threads[id] = nil
		return opened(id)
	case "thread/resume":
		return opened(in.ThreadID)
	case "thread/fork":
		turns := m.threads[in.ThreadID]
		if in.LastTurnID != "" && !m.ignoresTarget {
			i := slices.Index(turns, in.LastTurnID)
			if i < 0 {
				return fail("turn not found")
			}
			turns = turns[:i+1]
		}
		m.seq++
		id := fmt.Sprintf("thr-%d", m.seq)
		m.threads[id] = slices.Clone(turns)
		return opened(id)
	case "thread/revert":
		i := slices.Index(m.threads[in.ThreadID], in.BeforeTurn)
		if m.diesInRevert {
			panic("server dies")
		}
		if m.noRevert || i < 0 {
			return fail("cannot revert")
		}
		if !m.revertLies {
			m.threads[in.ThreadID] = slices.Clone(m.threads[in.ThreadID][:i])
		}
		go m.tr.emitNotify(context.Background(), "thread/reverted", map[string]any{"threadId": in.ThreadID})
		return reply(map[string]any{"thread": m2ThreadWire(in.ThreadID, m.repo, []any{})})
	case "turn/start":
		m.seq++
		id := fmt.Sprintf("turn-%d", m.seq)
		for _, it := range in.Input {
			m.prompts[id] += it.Text
		}
		m.threads[in.ThreadID] = append(m.threads[in.ThreadID], id)
		if !m.holdTurns {
			time.AfterFunc(5*time.Millisecond, func() { m.finish(in.ThreadID, id, "completed") })
		}
		return reply(map[string]any{"turn": map[string]any{"id": id, "status": "inProgress", "items": []any{}}})
	case "turn/interrupt":
		time.AfterFunc(5*time.Millisecond, func() { m.finish(in.ThreadID, in.TurnID, "interrupted") })
		return reply(map[string]any{})
	case "thread/turns/list":
		data := []any{}
		for _, id := range slices.Backward(m.threads[in.ThreadID]) {
			if in.Limit > 0 && len(data) == in.Limit {
				break
			}
			data = append(data, m.turnWire(id))
		}
		return reply(map[string]any{"data": data})
	case "thread/read":
		turns := []any{}
		for _, id := range m.threads[in.ThreadID] {
			turns = append(turns, m.turnWire(id))
		}
		return reply(map[string]any{"thread": m2ThreadWire(in.ThreadID, m.repo, turns)})
	case "thread/archive":
		m.archived = append(m.archived, in.ThreadID)
	case "thread/delete":
		m.deleted = append(m.deleted, in.ThreadID)
	}
	return protocol.Response{}, false, nil
}

func (m *memoryCodex) knows(threadID, text string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.threads[threadID], func(id string) bool { return strings.Contains(m.prompts[id], text) })
}

func (m *memoryCodex) isArchived(threadID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.archived, threadID)
}

type codexBranchChat struct {
	*memoryCodex
	t      *testing.T
	svc    *agentsvc.Service
	dir    string
	sess   agentproto.Session
	events chan agentproto.SessionEvent
}

func newCodexBranchChat(t *testing.T, prompts ...string) *codexBranchChat {
	t.Helper()
	repo, tr := t.TempDir(), &mockTransport{}
	c := &codexBranchChat{t: t, dir: filepath.Join(t.TempDir(), "state"), events: make(chan agentproto.SessionEvent, 1024),
		memoryCodex: &memoryCodex{repo: repo, tr: tr, threads: map[string][]string{}, prompts: map[string]string{}}}
	m2BaseTransportHandlers(repo, tr, c.handle)
	c.svc, _ = newCodexDriverService(t, agentsvc.Options{
		StateDir:       c.dir,
		OnSessionEvent: func(ev agentproto.SessionEvent) { c.events <- ev },
	}, tr, "/opt/homebrew/bin/codex")
	proj, _, err := c.svc.AddProject("proj", repo)
	if err != nil {
		t.Fatal(err)
	}
	if c.sess, _, err = c.svc.CreateSession(proj.ID, "chat", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	for _, p := range prompts {
		c.say(p)
	}
	return c
}

func (c *codexBranchChat) say(text string) {
	c.t.Helper()
	if _, _, err := c.svc.StartTurn(context.Background(), c.sess.ID, text, "gpt-5.4", "medium"); err != nil {
		c.t.Fatalf("StartTurn(%s): %v", text, err)
	}
	c.await("reply to "+text, func() bool {
		cur, _, _ := c.svc.FindSession(c.sess.ID)
		c.sess = cur
		return cur.Status == "idle" && !c.svc.IsTurnActive(cur.ID)
	})
}

func (c *codexBranchChat) await(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	c.t.Fatalf("timed out waiting for %s", what)
}

func (c *codexBranchChat) rollback(n uint32) agentproto.HydrateResult {
	c.t.Helper()
	res, err := c.svc.RollbackSession(context.Background(), c.sess.ID, n)
	if err != nil {
		c.t.Fatal(err)
	}
	return res
}

// Codex takes the messages out of its own thread. That is final, so no undo is offered.
func TestCodexRollbackUsesItsOwnRevert(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo", "word-charlie")
	id := c.sess.ActiveNativeThreadID()
	pre, err := c.svc.PreviewRollback(context.Background(), c.sess.ID, c.threads[id][1])
	if err != nil || pre.Summary || pre.Messages != 2 {
		t.Fatalf("preview = %+v, %v", pre, err)
	}
	res := c.rollback(2)
	if res.Session.ActiveNativeThreadID() != id || len(res.Turns) != 1 || res.Session.MessageCount != 1 {
		t.Fatalf("thread %q (was %q), %d turns, %d messages", res.Session.ActiveNativeThreadID(), id, len(res.Turns), res.Session.MessageCount)
	}
	if res.Session.Rollback != nil || len(res.Session.RetiredThreads) != 0 || len(c.threads) != 1 {
		t.Fatalf("mark %+v, retired %v, threads %v", res.Session.Rollback, res.Session.RetiredThreads, c.threads)
	}
	if _, err := c.svc.UndoRollback(context.Background(), c.sess.ID); err == nil {
		t.Fatal("undo must be refused")
	}
	c.say("word-delta")
	if !c.knows(id, "word-alpha") || c.knows(id, "word-bravo") || c.knows(id, "word-charlie") || !c.knows(id, "word-delta") {
		t.Fatalf("thread %v", c.threads[id])
	}
}

// An answer is not enough: the thread must end at the kept message.
func TestCodexRollbackChecksItsRevert(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo")
	c.revertLies = true
	old := c.sess.ActiveNativeThreadID()
	id := c.rollback(1).Session.ActiveNativeThreadID()
	if id == old || id == "" || !c.knows(id, "word-alpha") || c.knows(id, "word-bravo") {
		t.Fatalf("continues on %q, which knows %v", id, c.threads[id])
	}
	c.await("the replaced thread to be archived", func() bool { return c.isArchived(old) })
}

func TestCodexRollbackBranchesWithoutRevert(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo", "word-charlie")
	c.noRevert = true
	old := c.sess.ActiveNativeThreadID()
	now := time.Now().UnixMilli()
	c.svc.EmitSchedulerEvent(c.sess.ID, agentproto.SchedulerEventMeta{Module: "goal", EventKind: "goal_set", Title: "kept-card",
		TargetTurnID: c.threads[old][0], CreatedAtMs: now - 60_000})
	c.svc.EmitSchedulerEvent(c.sess.ID, agentproto.SchedulerEventMeta{Module: "goal", EventKind: "goal_resumed", Title: "removed-card",
		TargetTurnID: c.threads[old][2], CreatedAtMs: now})

	res := c.rollback(1)
	branch := res.Session.ActiveNativeThreadID()
	if branch == "" || branch == old || len(res.Turns) != 2 || res.Session.MessageCount != 2 {
		t.Fatalf("thread %q, %d turns, %d messages", branch, len(res.Turns), res.Session.MessageCount)
	}
	if raw, _ := json.Marshal(res.Turns); !strings.Contains(string(raw), "kept-card") || strings.Contains(string(raw), "removed-card") {
		t.Fatalf("cards after rollback: %s", raw)
	}

	c.say("word-delta")
	if !c.knows(branch, "word-bravo") || c.knows(branch, "word-charlie") || !c.knows(branch, "word-delta") || c.knows(old, "word-delta") {
		t.Fatalf("branch %v, original %v", c.threads[branch], c.threads[old])
	}
	c.await("the original to be archived", func() bool { return c.isArchived(old) })

	// Back past the point the branch was made at.
	second := c.rollback(2).Session.ActiveNativeThreadID()
	if !c.knows(second, "word-alpha") || c.knows(second, "word-bravo") || c.knows(second, "word-delta") {
		t.Fatalf("second branch %v", c.threads[second])
	}

	if _, err := c.svc.DeleteSession(context.Background(), c.sess.ID); err != nil {
		t.Fatal(err)
	}
	// Codex keeps a thread while a branch refers to it, so it has to be tried after its branches.
	c.mu.Lock()
	defer c.mu.Unlock()
	last := func(id string) int {
		at := -1
		for i, d := range c.deleted {
			if d == id {
				at = i
			}
		}
		return at
	}
	if last(old) < last(branch) || last(branch) < last(second) {
		t.Fatalf("delete order %v, want %s, %s, %s", c.deleted, second, branch, old)
	}
}

func TestCodexRollbackToTheStartOpensANewThread(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo")
	old := c.sess.ActiveNativeThreadID()
	res := c.rollback(5)
	if len(res.Turns) != 0 || res.Session.MessageCount != 0 || len(res.Session.ProviderThreads) != 0 || res.Session.Rollback.Summary {
		t.Fatalf("after full rollback: %+v", res.Session)
	}
	if c.svc.ActiveProviderSession(c.sess.ID) != nil {
		t.Fatal("the live session must be closed")
	}
	c.say("word-charlie")
	if id := c.sess.ActiveNativeThreadID(); id == old || c.knows(id, "word-alpha") {
		t.Fatalf("thread %q knows %v", id, c.threads[id])
	}
}

// A Codex that does not know lastTurnId copies the whole thread.
func TestCodexRollbackThatFailsKeepsTheChat(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo")
	c.noRevert, c.ignoresTarget = true, true
	id := c.sess.ActiveNativeThreadID()
	if _, err := c.svc.RollbackSession(context.Background(), c.sess.ID, 1); err == nil {
		t.Fatal("a rollback Codex cannot do must fail")
	}
	cur, _, _ := c.svc.FindSession(c.sess.ID)
	if cur.ActiveNativeThreadID() != id || cur.Rollback != nil || cur.MessageCount != 2 {
		t.Fatalf("the chat changed: %+v", cur)
	}
	c.say("word-charlie")
	if !c.knows(id, "word-alpha") || !c.knows(id, "word-bravo") || !c.knows(id, "word-charlie") {
		t.Fatalf("thread %v", c.threads[id])
	}
}

// The server dies while Codex rewinds. The chat shows Codex's own thread, so it
// stays on it, whether or not Codex got to removing the message.
func TestCodexKeepsItsThreadAfterACrash(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo")
	id := c.sess.ActiveNativeThreadID()
	c.diesInRevert = true
	func() {
		defer func() { _ = recover() }()
		_, _ = c.svc.RollbackSession(context.Background(), c.sess.ID, 1)
	}()
	if cur, _, _ := c.svc.FindSession(c.sess.ID); cur.Rollback == nil || !cur.Rollback.Unfinished {
		t.Fatalf("the rollback was not marked: %+v", cur.Rollback)
	}
	again, err := agentsvc.New(agentsvc.Options{StateDir: c.dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	cur, _, _ := again.FindSession(c.sess.ID)
	if cur.ActiveNativeThreadID() != id || cur.Rollback != nil || cur.SideChat != nil {
		t.Fatalf("thread %q (was %q), rollback %+v, side chat %+v", cur.ActiveNativeThreadID(), id, cur.Rollback, cur.SideChat)
	}
}

func TestCodexRollbackWhileReplyingStopsTheReply(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha")
	c.mu.Lock()
	c.holdTurns = true
	c.mu.Unlock()
	if _, _, err := c.svc.StartTurn(context.Background(), c.sess.ID, "word-bravo", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	res := c.rollback(1)
	if len(res.Turns) != 1 || res.Session.Status != "idle" || c.svc.IsTurnActive(c.sess.ID) || c.knows(res.Session.ActiveNativeThreadID(), "word-bravo") {
		t.Fatalf("after rollback: %d turns, status %q", len(res.Turns), res.Session.Status)
	}
}

func TestCodexRollbackToAMissingMessageChangesNothing(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha", "word-bravo")
	if _, err := c.svc.RevertSession(context.Background(), c.sess.ID, "turn-missing", ""); err == nil {
		t.Fatal("want an error")
	}
	cur, _, _ := c.svc.FindSession(c.sess.ID)
	if cur.ActiveNativeThreadID() != c.sess.ActiveNativeThreadID() || cur.Rollback != nil || cur.MessageCount != 2 {
		t.Fatalf("session changed: %+v", cur)
	}
}

// Another Codex client can still cut a thread Kong shows.
func TestCodexReportsAThreadRevertedElsewhere(t *testing.T) {
	c := newCodexBranchChat(t, "word-alpha")
	for len(c.events) > 0 {
		<-c.events
	}
	c.tr.emitNotify(context.Background(), "thread/reverted", map[string]any{"threadId": c.sess.ActiveNativeThreadID()})
	c.await("thread_reverted", func() bool {
		for len(c.events) > 0 {
			if ev := <-c.events; ev.Type == "thread_reverted" {
				return true
			}
		}
		return false
	})
}
