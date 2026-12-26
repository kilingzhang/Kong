//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// steers has every steer join the running turn, and returns what was sent.
func (w *askWorld) steers(fail error) func() []string {
	var mu sync.Mutex
	var sent []string
	w.drv.mu.Lock()
	w.drv.steerHook = func(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
		if fail != nil {
			return "", false, fail
		}
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, req.Prompt)
		return req.TurnIDHint, true, nil
	}
	w.drv.mu.Unlock()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
}

// send has one session send another a message.
func (w *askWorld) send(from, to string, args map[string]any) map[string]any {
	w.t.Helper()
	args["session_id"] = to
	raw, _ := json.Marshal(args)
	res, err := w.svc.HandleSessionSendMCP(context.Background(), from, raw)
	if err != nil {
		w.t.Fatalf("session_send: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(res, &out); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestSteerWaitingNotice(t *testing.T) {
	t.Run("joins_the_running_turn_as_a_notice", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		sent := w.steers(nil)
		interjected := 0
		w.svc.RegisterUserInterjectionHandler(func(string, string) { interjected++ })
		w.send(lead.ID, other.ID, map[string]any{"prompt": "First"})
		w.send(lead.ID, other.ID, map[string]any{"prompt": "Use the new API"})
		waiting := w.svc.PendingSystemEvents(other.ID)
		if len(waiting) != 2 || !waiting[0].CanSteer || !waiting[1].CanSteer {
			t.Fatalf("expected two notices that can join the turn, got %+v", waiting)
		}

		res, err := w.svc.SteerQueuedTurn(context.Background(), other.ID, waiting[1].ID)
		if err != nil || !res.Steered || res.TurnID == "" {
			t.Fatalf("SteerQueuedTurn: %+v %v", res, err)
		}
		if got := sent(); len(got) != 1 || !strings.Contains(got[0], "Use the new API") || !agentproto.IsSystemEventPrompt(got[0]) {
			t.Fatalf("unexpected steer: %q", got)
		}
		if left := w.svc.PendingSystemEvents(other.ID); len(left) != 1 || left[0].ID != waiting[0].ID {
			t.Fatalf("expected only the first notice to go on waiting, got %+v", left)
		}
		if interjected != 0 || w.svc.sched.turnTrackBySess[other.ID].direction.userSteered {
			t.Fatal("a notice counted as the user speaking")
		}
		// Its turn may have come between the click and the call.
		if _, err := w.svc.SteerQueuedTurn(context.Background(), other.ID, waiting[1].ID); err != nil {
			t.Fatalf("a notice that was read already: %v", err)
		}

		w.end(other.ID, "Switched.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(other.ID)) == 2 }, "the first notice was never read")
		if p := w.prompt(other.ID, 1); !strings.Contains(p, "First") || strings.Contains(p, "Use the new API") {
			t.Fatalf("a steered notice ran again:\n%s", p)
		}
	})

	t.Run("shows_as_a_notice_live_and_afterwards", func(t *testing.T) {
		var mu sync.Mutex
		var live []agentproto.SessionEvent
		svc, err := New(Options{StateDir: t.TempDir(), OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			defer mu.Unlock()
			if ev.Item != nil && ev.Item.Output == "Use the new API" {
				live = append(live, ev)
			}
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		w := &askWorld{t: t, svc: svc, drv: &crossEngineSteerMockDriver{name: agentproto.DriverClaude}}
		svc.RegisterDriver(w.drv)
		if w.proj, _, err = svc.AddProject("Steer", t.TempDir()); err != nil {
			t.Fatal(err)
		}
		chat := func(title string) string {
			sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: w.proj.ID, Title: title, Engine: agentproto.EngineClaude, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite})
			if err != nil {
				t.Fatal(err)
			}
			return sess.ID
		}
		lead, other := chat("Lead"), chat("Other")
		if _, _, err := svc.StartTurnWithOptions(context.Background(), other, "Do the work", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
			t.Fatal(err)
		}
		w.turn(other)
		w.steers(nil)
		w.send(lead, other, map[string]any{"prompt": "Use the new API", "steer": true})
		w.end(other, "Switched.", "completed")

		mu.Lock()
		shown := append([]agentproto.SessionEvent(nil), live...)
		mu.Unlock()
		if len(shown) != 1 || shown[0].Status != agentproto.TurnItemKindNotification || shown[0].Phase != "" || shown[0].Text != "Lead" {
			t.Fatalf("live events of the notice: %+v", shown)
		}
		hist, err := svc.HydrateSession(context.Background(), other)
		if err != nil || len(hist.Turns) != 1 {
			t.Fatalf("history: %+v %v", hist.Turns, err)
		}
		var kinds []string
		for _, it := range hist.Turns[0].Items {
			kinds = append(kinds, it.Kind+":"+it.Source)
		}
		if got := strings.Join(kinds, " "); strings.Count(got, "notification:session_message") != 1 || strings.Count(got, "user:") != 1 {
			t.Fatalf("history shows %s", got)
		}
	})

	t.Run("goes_back_to_its_place_when_it_fails", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		w.steers(errors.New("no"))
		for _, p := range []string{"One", "Two", "Three"} {
			w.send(lead.ID, other.ID, map[string]any{"prompt": p})
		}
		before := w.svc.PendingSystemEvents(other.ID)
		if _, err := w.svc.SteerQueuedTurn(context.Background(), other.ID, before[1].ID); err == nil {
			t.Fatal("expected the failure to be reported")
		}
		after := w.svc.PendingSystemEvents(other.ID)
		if len(after) != 3 || after[0].ID != before[0].ID || after[1].ID != before[1].ID || after[2].ID != before[2].ID {
			t.Fatalf("order changed: %+v", after)
		}
	})

	t.Run("the_turn_that_took_an_ask_in_answers_it", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		w.steers(nil)
		out := w.send(lead.ID, other.ID, map[string]any{"prompt": "Which port?", "wake_when_done": true, "steer": true})
		if out["steered"] != true || out["queue_len"] != float64(0) {
			t.Fatalf("session_send with steer: %v", out)
		}
		w.end(lead.ID, "Asked.", "completed")
		w.end(other.ID, "Port 8080.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the lead was not woken")
		if wake := w.prompt(lead.ID, 1); !strings.Contains(wake, "Other answered:\nPort 8080.") {
			t.Fatalf("unexpected wake:\n%s", wake)
		}
	})

	// Such an agent takes a message in only by ending its turn and starting
	// another, and that end is not the end of the work.
	t.Run("an_agent_that_restarts_to_be_steered_still_answers", func(t *testing.T) {
		w := newAskWorld(t)
		restarts := &crossEngineSteerMockDriver{name: agentproto.DriverACP}
		w.svc.RegisterDriver(restarts)
		lead := w.root("Lead")
		w.drv = restarts
		sess, _, err := w.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: w.proj.ID, Title: "Grok", Engine: agentproto.EngineGrok, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite})
		if err != nil {
			t.Fatal(err)
		}
		w.send(lead.ID, sess.ID, map[string]any{"prompt": "Fix the parser", "wake_when_done": true})
		ps := w.turn(sess.ID)
		restarts.mu.Lock()
		restarts.steerHook = func(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
			ps.finishTurn("interrupted")
			time.Sleep(60 * time.Millisecond) // the agent settles before it takes the next prompt
			id, err := ps.StartTurn(ctx, req)
			return id, err == nil, err
		}
		restarts.mu.Unlock()
		if out := w.send(lead.ID, sess.ID, map[string]any{"prompt": "Leave the lexer alone", "steer": true}); out["steered"] != true {
			t.Fatalf("session_send with steer: %v", out)
		}
		time.Sleep(80 * time.Millisecond)
		if a := askFor(w.svc, sess.ID); a == nil || a.State != askPending {
			t.Fatalf("steering ended the ask: %+v", a)
		}
		// A message it does not take in waits for the turn's end, as any other.
		restarts.mu.Lock()
		restarts.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
			return "", false, errors.New("not now")
		}
		restarts.mu.Unlock()
		if out := w.send(lead.ID, sess.ID, map[string]any{"prompt": "And hurry", "steer": true}); out["steered"] != false {
			t.Fatalf("session_send that failed to steer: %v", out)
		}
		w.end(sess.ID, "Half way.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return strings.Contains(strings.Join(w.prompts(sess.ID), " "), "And hurry") }, "the message that failed to join was lost")
		w.end(sess.ID, "Parser fixed.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool {
			a := askFor(w.svc, sess.ID)
			return a != nil && a.State == askAnswered && a.Result == "Parser fixed."
		}, "the ask was not answered by the turn after it")
	})

	t.Run("an_agent_that_does_not_come_back_is_reported", func(t *testing.T) {
		w := newAskWorld(t)
		restarts := &crossEngineSteerMockDriver{name: agentproto.DriverACP}
		w.svc.RegisterDriver(restarts)
		lead := w.root("Lead")
		w.drv = restarts
		sess, _, err := w.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: w.proj.ID, Title: "Grok", Engine: agentproto.EngineGrok, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite})
		if err != nil {
			t.Fatal(err)
		}
		w.send(lead.ID, sess.ID, map[string]any{"prompt": "Fix the parser", "wake_when_done": true})
		ps := w.turn(sess.ID)
		restarts.mu.Lock()
		restarts.steerHook = func(context.Context, ProviderTurnRequest) (string, bool, error) {
			ps.finishTurn("interrupted")
			return "", false, errors.New("the agent is gone")
		}
		restarts.startErr = errors.New("the agent is gone")
		restarts.mu.Unlock()
		w.send(lead.ID, sess.ID, map[string]any{"prompt": "Leave the lexer alone", "steer": true})
		waitUntilWake(t, 3*time.Second, func() bool {
			a := askFor(w.svc, sess.ID)
			got, _, _ := w.svc.store.FindSession(sess.ID)
			return a != nil && a.State == askFailed && got.Status != "running"
		}, "the lead goes on waiting for an agent that stopped")
		// It is tried once more as a turn of its own, and then waits.
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.svc.PendingSystemEvents(sess.ID)) == 1 }, "the message was lost")
		time.Sleep(80 * time.Millisecond)
		if left := w.svc.PendingSystemEvents(sess.ID); len(left) != 1 {
			t.Fatalf("the message was lost: %+v", left)
		}
	})

	t.Run("a_send_that_cannot_join_waits", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		w.steers(errors.New("no"))
		out := w.send(lead.ID, other.ID, map[string]any{"prompt": "Now", "steer": true})
		if out["steered"] != false || out["waits_because"] != "no" || len(w.svc.PendingSystemEvents(other.ID)) != 1 {
			t.Fatalf("unexpected result %v", out)
		}
	})

	t.Run("other_notices_keep_their_own_turn", func(t *testing.T) {
		w := newAskWorld(t)
		other := w.root("Other")
		sent := w.steers(nil)
		for _, kind := range []string{agentproto.TurnItemSourceSchedulerRelay, agentproto.TurnItemSourceRoomWake, agentproto.TurnItemSourceWorktreeHandoff} {
			prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: kind, Title: kind, Body: "x"})
			id, _, err := w.svc.enqueuePendingSystemEvent(other.ID, prompt, agentproto.TurnOptions{}, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.SteerQueuedTurn(context.Background(), other.ID, id); err == nil {
				t.Errorf("%s joined a running turn", kind)
			}
		}
		if left := w.svc.PendingSystemEvents(other.ID); len(left) != 3 || len(sent()) != 0 {
			t.Fatalf("expected all to wait, got %+v", left)
		}
	})
}
