//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/chat"
	outboxui "kong/internal/ui/chat/outbox"
)

func TestMobileOfflineOutboxPersistenceOptimisticUIAndReconnectDrain(t *testing.T) {
	stateDir := t.TempDir()
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.chatCtrl().State.StateDir = stateDir
	a.setTestGateway(nil) // force disconnected state so offline outbox is exercised
	a.server.Connected = false
	a.server.Client = nil

	// 1. Submitting while disconnected queues durably into outbox instead of losing the prompt,
	// including when cached session status is still "running" and with attachments.
	pvInit := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pvInit.Attachments = []string{"/tmp/demo/plan.go"}
	a.chatCtrl().AgentSubmitPrompt(blk.ID, "Offline queued prompt 1", false)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "running"
	a.chatCtrl().AgentSubmitOrSteerMode(blk.ID, "Offline queued prompt 2", false)

	entries := a.outbox().EntriesForSession(sess.ID)
	if len(entries) != 2 {
		t.Fatalf("expected 2 queued outbox entries (including running-session offline send), got %d", len(entries))
	}
	if entries[0].State != outboxui.StateQueued || entries[1].Prompt != "Offline queued prompt 2" {
		t.Fatalf("unexpected outbox entries: %+v", entries)
	}
	if len(entries[0].Attachments) != 1 || entries[0].Attachments[0] != "/tmp/demo/plan.go" {
		t.Fatalf("expected attachment preserved in outbox entry 0, got %+v", entries[0].Attachments)
	}

	// 2. Render chat timeline and verify optimistic waiting bubble + attachment chip + Edit / Remove buttons appear.
	tx := a.tx()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if _, ok := tt.Find(tx.MobileOutboxWaiting()); !ok {
		t.Fatalf("expected %q status in optimistic timeline outbox bubble", tx.MobileOutboxWaiting())
	}
	if _, ok := tt.Find("plan.go"); !ok {
		t.Fatal("expected attachment filename chip 'plan.go' rendered inside optimistic outbox bubble")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileOutboxEdit()); !ok {
		t.Fatal("expected Edit button on queued outbox item")
	}

	// 3. Edit restores entry 2 back into composer draft and removes it from outbox.
	if !a.outbox().EditEntry(entries[1].ID, blk.ID) {
		t.Fatal("expected editMobileOutboxEntry to succeed")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if pv.Draft != "Offline queued prompt 2" {
		t.Fatalf("expected edited outbox prompt restored to draft, got %q", pv.Draft)
	}
	if got := len(a.outbox().EntriesForSession(sess.ID)); got != 1 {
		t.Fatalf("expected 1 outbox entry left after editing entry 2, got %d", got)
	}

	// 4. Simulate cold app restart sharing the same StateDir -> entry 1 reloads intact.
	a2, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a2.chatCtrl().State.StateDir = stateDir
	reloaded := a2.outbox().EntriesForSession(sess.ID)
	if len(reloaded) != 1 || reloaded[0].Prompt != "Offline queued prompt 1" {
		t.Fatalf("expected outbox entry persisted across restart, got %+v", reloaded)
	}

	// 5. Reconnect drain: transient network error re-queues cleanly; then success removes entry.
	calls := 0
	a2.outbox().TestSendHook = func(e outboxui.Entry) error {
		calls++
		if calls == 1 {
			return errors.New("connection reset by peer")
		}
		return nil
	}
	a2.outbox().DrainForServer(localServerID)
	if calls != 1 {
		t.Fatalf("expected 1 drain attempt on transient error, got %d", calls)
	}
	if got := a2.outbox().EntriesForSession(sess.ID); len(got) != 1 || got[0].State != outboxui.StateQueued {
		t.Fatalf("expected transient net error to re-queue entry, got %+v", got)
	}

	// Next reconnect drains cleanly and clears outbox file.
	a2.outbox().DrainForServer(localServerID)
	if calls != 2 {
		t.Fatalf("expected 2nd drain attempt on reconnect, got %d", calls)
	}
	if got := a2.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected outbox empty after successful drain, got %+v", got)
	}
}

func TestMobileOutboxRendersOnFreshEmptySessionWithoutHeroFallback(t *testing.T) {
	stateDir := t.TempDir()
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.chatCtrl().State.StateDir = stateDir
	a.setTestGateway(nil)
	a.server.Connected = false
	a.server.Client = nil

	// Simulate a brand-new titled session whose first turn has not reached a
	// provider thread yet (0 threads, 0 server items, status=idle) and fell into
	// the mobile offline outbox.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Title = "我希望输入的图片支持编辑功能"
			a.chatCtrl().State.Index.Sessions[i].ProviderThreads = nil
			a.chatCtrl().State.Index.Sessions[i].ActiveThreadRef = ""
			a.chatCtrl().State.Index.Sessions[i].MessageCount = 0
			a.chatCtrl().State.Index.Sessions[i].Status = "idle"
		}
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = nil
	sv.Status = "idle"
	sv.TurnError = ""
	sv.Hydration.RetryNotice = ""
	sv.Truncated = false

	a.chatCtrl().AgentSubmitPrompt(blk.ID, "我希望输入的图片支持编辑功能", false)
	if got := len(a.outbox().EntriesForSession(sess.ID)); got != 1 {
		t.Fatalf("expected 1 outbox entry on empty session, got %d", got)
	}

	tx := a.tx()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if _, ok := tt.Find(tx.MobileOutboxWaiting()); !ok {
		t.Fatalf("expected %q outbox indicator to render instead of empty hero; texts=%v", tx.MobileOutboxWaiting(), tt.Texts())
	}
	if tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("expected empty new-session hero %q to stay hidden while outbox entry is pending; texts=%v", tx.AgentEmptySessionReady(), tt.Texts())
	}
}

// newBusyOutboxTestApp returns an app whose session is busy with a turn that
// a first send of cmid started on the server, as when that send's reply was
// lost on the way back.
func newBusyOutboxTestApp(t *testing.T, prompt, cmid string) (*app, *FakeGateway, agentproto.Session, *UIBlock, *chat.SessionView, func() []agentproto.QueuedTurn) {
	t.Helper()
	a, svc, _, sess, blk, sv := newMobileAdaptiveTestApp(t, true)
	a.chatCtrl().State.StateDir = t.TempDir()
	a.outbox().ForceEnabled = true
	a.outbox().TestRetryDelay = time.Hour
	gw, _ := a.gwMgr().Gateway().(*FakeGateway)
	if gw == nil {
		t.Fatal("expected the in-memory gateway")
	}

	first, err := svc.StartTurnWithClientMessageID(context.Background(), sess.ID, prompt, agentproto.TurnOptions{
		ClientMessageID: cmid,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil || first.TurnID == "" {
		t.Fatalf("first send: res=%+v err=%v", first, err)
	}
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	if got, ok := a.chatCtrl().AgentFindSession(sess.ID); !ok || !got.HasActiveWork() {
		t.Fatalf("expected the delivered turn to keep the session busy, got %+v", got)
	}
	delivered := &chat.AgentRenderItem{ID: "u-delivered", TurnID: first.TurnID, Kind: "user", Status: "completed", Completed: true, Text: prompt}
	sv.Items = append(sv.Items, delivered)
	sv.IndexRenderItem(delivered)
	sv.ActiveTurnID = first.TurnID
	sv.Status = "running"
	return a, gw, sess, blk, sv, func() []agentproto.QueuedTurn { return svc.QueuedTurns(sess.ID) }
}

func countUserItems(sv *chat.SessionView, text string) int {
	n := 0
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" && strings.TrimSpace(it.Text) == text {
			n++
		}
	}
	return n
}

func turnStartClientIDs(t *testing.T, gw *FakeGateway) []string {
	t.Helper()
	var ids []string
	for _, call := range gw.Calls() {
		if call.Method != "agent.turn.start" {
			continue
		}
		var in struct {
			ClientMessageID string `json:"client_message_id"`
		}
		if err := json.Unmarshal(call.Params, &in); err != nil {
			t.Fatalf("decode agent.turn.start params: %v", err)
		}
		ids = append(ids, in.ClientMessageID)
	}
	return ids
}

// TestOutboxResendOfDeliveredTurnSettlesFromServerReplay covers a send that
// timed out after the server had already started its turn. The outbox resend
// must reach the server even though the session is busy with that turn, and
// the server's replay must clear the entry without showing the message twice.
func TestOutboxResendOfDeliveredTurnSettlesFromServerReplay(t *testing.T) {
	const prompt = "Delivered before the reply was lost"
	cmid := agentproto.NewClientMessageID()
	a, gw, sess, blk, sv, serverQueue := newBusyOutboxTestApp(t, prompt, cmid)

	a.outbox().Enqueue(outboxui.EnqueueRequest{SessionID: sess.ID, BlockID: blk.ID, Prompt: prompt, ClientMessageID: cmid})
	a.outbox().DrainForServer(localServerID)

	if ids := turnStartClientIDs(t, gw); len(ids) != 1 || ids[0] != cmid {
		t.Fatalf("expected one agent.turn.start resend carrying %q, got %v", cmid, ids)
	}
	if got := a.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected the replayed resend to clear the outbox, got %+v", got)
	}
	if n := countUserItems(sv, prompt); n != 1 {
		t.Fatalf("expected the delivered message exactly once in the transcript, got %d", n)
	}
	if q := serverQueue(); len(q) != 0 {
		t.Fatalf("expected the server not to queue the resend as a new message, got %+v", q)
	}
	if sv.Status != "running" {
		t.Fatalf("expected the session to stay running on its delivered turn, got %q", sv.Status)
	}
}

// TestOutboxSendToBusySessionQueuesOnServer covers an outbox entry that never
// reached the server, drained while the session runs another turn: the server
// queues it instead of the client failing it locally.
func TestOutboxSendToBusySessionQueuesOnServer(t *testing.T) {
	a, gw, sess, blk, sv, serverQueue := newBusyOutboxTestApp(t, "Earlier message", agentproto.NewClientMessageID())
	const prompt = "Written while offline"
	cmid := agentproto.NewClientMessageID()

	a.outbox().Enqueue(outboxui.EnqueueRequest{SessionID: sess.ID, BlockID: blk.ID, Prompt: prompt, ClientMessageID: cmid})
	a.outbox().DrainForServer(localServerID)

	if ids := turnStartClientIDs(t, gw); len(ids) != 1 || ids[0] != cmid {
		t.Fatalf("expected one agent.turn.start carrying %q, got %v", cmid, ids)
	}
	if got := a.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected the queued send to clear the outbox, got %+v", got)
	}
	if q := serverQueue(); len(q) != 1 || q[0].ClientMessageID != cmid {
		t.Fatalf("expected the server to queue the message once, got %+v", q)
	}
	if n := countUserItems(sv, prompt); n != 0 {
		t.Fatalf("expected the queued message to leave the transcript to the queue, got %d user items", n)
	}
	if len(sv.Sched.QueuedTurns) != 1 || sv.Sched.QueuedTurns[0].ClientMessageID != cmid {
		t.Fatalf("expected the client to show the server's queued turn, got %+v", sv.Sched.QueuedTurns)
	}
}

// newLostReplyTestApp returns an app on a live codex-backed session with the
// outbox on, for sends whose reply is lost after the server started the turn.
func newLostReplyTestApp(t *testing.T) (*app, *agentTestHarness, *FakeGateway, *testpreview.Tester, agentproto.Session, string, string) {
	t.Helper()
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var out any = map[string]any{}
		switch req.Method {
		case "thread/start", "thread/resume":
			out = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": h.repoDir,
				"model": "gpt-5.4", "modelProvider": "openai", "sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": mockThreadPayload("thr-lost-reply", h.repoDir),
			}
		case "turn/start":
			out = map[string]any{"turn": map[string]any{"id": "turn-lost-reply", "status": "inProgress", "items": []any{}}}
		}
		b, _ := json.Marshal(out)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	gw := a.setTestAgentService(h.svc)
	stateDir := t.TempDir()
	a.chatCtrl().State.StateDir = stateDir
	a.outbox().ForceEnabled = true
	a.outbox().TestRetryDelay = time.Hour
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Lost reply", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	h.pump(a, tt)
	return a, h, gw, tt, sess, a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID, stateDir
}

// TestTimedOutSendThatReachedServerShowsOnce covers a send whose reply missed
// its budget after the server had started the turn. The message must show
// once at every step: as the outbox entry while nothing came back, then as
// the server's copy, and the outbox must settle without sending it again.
func TestTimedOutSendThatReachedServerShowsOnce(t *testing.T) {
	a, h, gw, tt, sess, blockID, stateDir := newLostReplyTestApp(t)

	// The server starts the turn, but its reply misses the budget.
	gw.Handle("agent.turn.start", func(ctx context.Context, node string, params json.RawMessage) (any, error) {
		if _, err := gw.fallback(ctx, node, "agent.turn.start", params); err != nil {
			return nil, err
		}
		return nil, kongproto.ErrDeadlineExceeded("no reply within the budget")
	})
	const prompt = "Keep the old thread on the server"
	a.chatCtrl().AgentSubmitPrompt(blockID, prompt, false)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	entries := a.outbox().EntriesForSession(sess.ID)
	if len(entries) != 1 || entries[0].ClientMessageID == "" {
		t.Fatalf("expected the timed-out send in the outbox, got %+v", entries)
	}
	cmid := entries[0].ClientMessageID
	if n := countUserItems(sv, prompt); n != 0 {
		t.Fatalf("expected only the outbox entry while nothing came back, got %d transcript copies", n)
	}
	if n := countTexts(tt.Texts(), prompt); n != 1 {
		t.Fatalf("expected the message on screen once while waiting, got %d", n)
	}

	// The server's copy of the message arrives through events.
	deadline := time.Now().Add(3 * time.Second)
	for !sv.HasDeliveredClientMessage(cmid) {
		if time.Now().After(deadline) {
			t.Fatalf("server copy carrying %q never arrived; items=%+v", cmid, sv.Items)
		}
		h.pump(a, tt)
		time.Sleep(5 * time.Millisecond)
	}
	tt.Frame()
	if got := a.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected the delivered outbox entry hidden, got %+v", got)
	}
	if n := countUserItems(sv, prompt); n != 1 {
		t.Fatalf("expected the server's copy once in the transcript, got %d", n)
	}
	if n := countTexts(tt.Texts(), prompt); n != 1 {
		t.Fatalf("expected the message on screen once after delivery, got %d", n)
	}

	// Reconnecting settles the entry instead of sending the message again.
	a.outbox().DrainForServer(localServerID)
	if n := gw.CallCount("agent.turn.start"); n != 1 {
		t.Fatalf("expected no resend of a delivered message, got %d agent.turn.start calls", n)
	}
	if raw, err := os.ReadFile(filepath.Join(stateDir, outboxui.OutboxFileName)); err == nil && strings.Contains(string(raw), cmid) {
		t.Fatalf("expected the delivered entry removed from storage, got %s", raw)
	}
	if q := h.svc.QueuedTurns(sess.ID); len(q) != 0 {
		t.Fatalf("expected nothing queued on the server, got %+v", q)
	}
}

// TestTimedOutSendWhoseServerCopyArrivedFirstShowsOnce covers the same lost
// reply when the server's copy of the message reached the client before the
// send gave up: the message is delivered, so it never enters the outbox.
func TestTimedOutSendWhoseServerCopyArrivedFirstShowsOnce(t *testing.T) {
	a, h, gw, tt, sess, blockID, stateDir := newLostReplyTestApp(t)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	const prompt = "Keep the old thread on the server"
	gw.Handle("agent.turn.start", func(ctx context.Context, node string, params json.RawMessage) (any, error) {
		if _, err := gw.fallback(ctx, node, "agent.turn.start", params); err != nil {
			return nil, err
		}
		var in struct {
			ClientMessageID string `json:"client_message_id"`
		}
		_ = json.Unmarshal(params, &in)
		deadline := time.Now().Add(3 * time.Second)
		for !sv.HasDeliveredClientMessage(in.ClientMessageID) {
			if time.Now().After(deadline) {
				t.Errorf("server copy carrying %q never arrived", in.ClientMessageID)
				break
			}
			h.pump(a, tt)
			time.Sleep(5 * time.Millisecond)
		}
		return nil, kongproto.ErrDeadlineExceeded("no reply within the budget")
	})
	a.chatCtrl().AgentSubmitPrompt(blockID, prompt, false)
	tt.Frame()

	if got := a.outbox().EntriesForSession(sess.ID); len(got) != 0 {
		t.Fatalf("expected a delivered message to stay out of the outbox, got %+v", got)
	}
	if n := countUserItems(sv, prompt); n != 1 {
		t.Fatalf("expected the server's copy once in the transcript, got %d", n)
	}
	if n := countTexts(tt.Texts(), prompt); n != 1 {
		t.Fatalf("expected the message on screen once, got %d", n)
	}
	if n := gw.CallCount("agent.turn.start"); n != 1 {
		t.Fatalf("expected one agent.turn.start, got %d", n)
	}
	if sv.Status != "running" {
		t.Fatalf("expected the session to keep running its delivered turn, got %q", sv.Status)
	}
	if _, err := os.Stat(filepath.Join(stateDir, outboxui.OutboxFileName)); err == nil {
		t.Fatal("expected nothing stored in the outbox for a delivered message")
	}
}

func countTexts(texts []string, want string) int {
	n := 0
	for _, s := range texts {
		if strings.Contains(s, want) {
			n++
		}
	}
	return n
}
