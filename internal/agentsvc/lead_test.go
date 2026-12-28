//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// mode puts a session in a permission mode.
func (w *askWorld) mode(sessionID, mode string) {
	w.t.Helper()
	if _, _, err := w.svc.store.UpdateSession(sessionID, func(st *agentproto.Session) { st.RuntimeMode = mode }); err != nil {
		w.t.Fatal(err)
	}
}

// stops has a session wait for req, as an engine does, and returns what the
// engine then hears.
func (w *askWorld) stops(req agentproto.PendingRequest) <-chan agentproto.RequestDecision {
	w.t.Helper()
	heard := make(chan agentproto.RequestDecision, 1)
	go func() {
		resp, _ := w.svc.WaitPendingRequest(context.Background(), req, agentproto.RequestDecision{Action: "cancel"}, func(d agentproto.RequestDecision) (any, string, error) {
			return d, "accepted", nil
		})
		d, _ := resp.(agentproto.RequestDecision)
		heard <- d
	}()
	waitUntilWake(w.t, 3*time.Second, func() bool {
		_, ok := w.svc.LookupPendingRequest(req.SessionID, req.ID)
		return ok
	}, "request "+req.ID+" never opened")
	return heard
}

func (w *askWorld) answer(callerID string, args map[string]any) (map[string]any, error) {
	w.t.Helper()
	args["action"] = "answer"
	raw, _ := json.Marshal(args)
	out, err := w.svc.HandleSessionSendMCP(context.Background(), callerID, raw)
	var got map[string]any
	_ = json.Unmarshal(out, &got)
	return got, err
}

func hears(t *testing.T, heard <-chan agentproto.RequestDecision) agentproto.RequestDecision {
	t.Helper()
	select {
	case d := <-heard:
		return d
	case <-time.After(3 * time.Second):
		t.Fatal("the session still waits")
		return agentproto.RequestDecision{}
	}
}

func command(sessionID, id, cmd string) agentproto.PendingRequest {
	return agentproto.PendingRequest{ID: id, SessionID: sessionID, Kind: agentproto.PendingRequestCommandExecution, Command: cmd, AllowSessionScope: true}
}

func TestTheLeadIsToldAndSettlesWhatItsSessionsWaitFor(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	w.mode(lead.ID, agentproto.RuntimeModeFullAccess)
	a, b := w.ask(lead.ID, "A"), w.ask(lead.ID, "B")
	w.turn(a)
	w.turn(b)
	w.end(lead.ID, "Started both", "completed")

	first := w.stops(command(a, "req-a", "make release"))
	second := w.stops(agentproto.PendingRequest{ID: "req-b", SessionID: b, Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{
		{ID: "color", Question: "Which color?", ChoicesOnly: true, Options: []agentproto.PendingQuestionOption{{Label: "Red"}, {Label: "Blue"}}},
	}})
	if req, _ := w.svc.LookupPendingRequest(a, "req-a"); !req.ForwardedToDispatcher {
		t.Error("the card does not say that the lead was told")
	}

	// Both make one notice, though the lead rested.
	waitUntilWake(t, 4*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the lead was not woken")
	told := w.prompt(lead.ID, 1)
	for _, want := range []string{"make release", "req-a", "Which color?", "req-b", "Blue", a, b, "status: waiting"} {
		if !strings.Contains(told, want) {
			t.Errorf("the notice lacks %q:\n%s", want, told)
		}
	}
	raw, err := w.svc.HandleSessionListMCP(context.Background(), lead.ID, nil)
	if err != nil || !strings.Contains(string(raw), `"waiting_for":"approval"`) || !strings.Contains(string(raw), `"waiting_for":"question"`) {
		t.Errorf("session_list = %s, %v", raw, err)
	}
	raw, err = w.svc.HandleSessionReadMCP(context.Background(), lead.ID, json.RawMessage(`{"session_id":"`+a+`","view":"summary"}`))
	if err != nil || !strings.Contains(string(raw), "make release") {
		t.Errorf("session_read = %s, %v", raw, err)
	}

	if _, err := w.answer(lead.ID, map[string]any{"session_id": a, "request_id": "req-a", "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	if d := hears(t, first); d.Action != "accept" || d.HandlerAttribution != settledByLead {
		t.Errorf("the command got %+v", d)
	}
	if _, err := w.answer(lead.ID, map[string]any{"session_id": b, "decision": "answer", "answers": map[string]any{"color": "Green"}}); err == nil {
		t.Error("an answer that is no option was taken")
	}
	if _, err := w.answer(lead.ID, map[string]any{"session_id": b, "answers": map[string]any{"color": "Blue"}}); err != nil {
		t.Fatal(err)
	}
	if d := hears(t, second); d.Action != "accept" || len(d.Answers["color"]) != 1 || d.Answers["color"][0] != "Blue" {
		t.Errorf("the question got %+v", d)
	}
	if _, err := w.answer(lead.ID, map[string]any{"session_id": a, "request_id": "req-a", "decision": "allow"}); !errors.Is(err, errRequestSettled) {
		t.Errorf("a settled request = %v", err)
	}
}

func TestALeadAtWorkIsToldInItsTurn(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	child := w.ask(lead.ID, "A")
	w.turn(child)
	sent := w.steers(nil)
	w.stops(command(child, "req-1", "make"))
	waitUntilWake(t, 4*time.Second, func() bool { return strings.Contains(strings.Join(sent(), "\n"), "req-1") }, "the running turn was not told")
	if n := len(w.prompts(lead.ID)); n != 1 {
		t.Errorf("the lead has %d turns", n)
	}
}

func TestARequestTheUserSettlesFirstWakesNobody(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	child := w.ask(lead.ID, "A")
	w.turn(child)
	w.end(lead.ID, "Started", "completed")
	heard := w.stops(command(child, "req-1", "make"))
	if err := w.svc.RespondRequest(context.Background(), child, "req-1", agentproto.RequestDecision{Action: "accept", HandlerAttribution: "user"}); err != nil {
		t.Fatal(err)
	}
	hears(t, heard)
	time.Sleep(leadGather + 200*time.Millisecond)
	w.stillAsleep(lead.ID, 1, "a settled request")
}

func TestANoticeThatWaitsIsTakenBackOnceSettled(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	child := w.ask(lead.ID, "A")
	w.turn(child)
	w.steers(errors.New("not now"))
	heard := w.stops(command(child, "req-1", "make"))
	waitUntilWake(t, 4*time.Second, func() bool { return len(w.svc.PendingSystemEvents(lead.ID)) == 1 }, "no notice waits")
	if err := w.svc.RespondRequest(context.Background(), child, "req-1", agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	hears(t, heard)
	waitUntilWake(t, 3*time.Second, func() bool { return len(w.svc.PendingSystemEvents(lead.ID)) == 0 }, "the notice stayed")
}

func TestWhoMayAnswerForASession(t *testing.T) {
	w := newAskWorld(t)
	top, other := w.root("Top"), w.root("Other")
	middle := w.ask(top.ID, "Middle")
	w.turn(middle)
	low := w.ask(middle, "Low")
	w.turn(low)
	for _, id := range []string{top.ID, other.ID} {
		w.mode(id, agentproto.RuntimeModeFullAccess)
	}

	heard := w.stops(command(low, "req-1", "make"))
	if _, err := w.answer(other.ID, map[string]any{"session_id": low, "decision": "allow"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Errorf("a chat that does not lead it answered: %v", err)
	}
	if _, err := w.answer(low, map[string]any{"session_id": low, "decision": "allow"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Errorf("a session answered itself: %v", err)
	}
	// The one at the top leads those below its own too.
	if _, err := w.answer(top.ID, map[string]any{"session_id": low, "decision": "allow_for_session"}); err != nil {
		t.Fatal(err)
	}
	if d := hears(t, heard); d.Action != "acceptForSession" {
		t.Errorf("got %+v", d)
	}

	// Without full access, a lead allows a command only once the user agreed.
	heard = w.stops(command(low, "req-2", "make install"))
	done := make(chan error, 1)
	go func() {
		_, err := w.answer(middle, map[string]any{"session_id": low, "decision": "allow"})
		done <- err
	}()
	var card []agentproto.PendingRequest
	waitUntilWake(t, 3*time.Second, func() bool { card = w.svc.PendingRequests(middle); return len(card) == 1 }, "the user was not asked")
	if !strings.Contains(card[0].Reason, "make install") {
		t.Errorf("the user is not told what for: %q", card[0].Reason)
	}
	if err := w.svc.RespondRequest(context.Background(), middle, card[0].ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrCapabilityDenied) {
		t.Errorf("the user said no, and the answer = %v", err)
	}
	if _, err := w.answer(middle, map[string]any{"session_id": low, "decision": "decline"}); err != nil {
		t.Fatal(err)
	}
	if d := hears(t, heard); d.Action != "decline" {
		t.Errorf("got %+v", d)
	}
}

func TestALeadRaisesItsSessionsUpToItsOwnMode(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	child := w.ask(lead.ID, "A")
	w.turn(child)
	w.mode(lead.ID, agentproto.RuntimeModeFullAccess)
	w.mode(child, agentproto.RuntimeModeWorkspaceWrite)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := w.svc.HandleSessionUpdateMCP(ctx, lead.ID, json.RawMessage(`{"session_id":"`+child+`","runtime_mode":"full-access"}`)); err != nil {
		t.Fatal(err)
	}
	if sess, _, _ := w.svc.FindSession(child); sess.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Errorf("mode = %q", sess.RuntimeMode)
	}
}

func TestAnArchivedOrReadOnlyLeadPassesItOn(t *testing.T) {
	w := newAskWorld(t)
	top := w.root("Top")
	middle := w.ask(top.ID, "Middle")
	w.turn(middle)
	low := w.ask(middle, "Low")
	sess, _, _ := w.svc.FindSession(low)
	if ref, ok := w.svc.leadOf(sess); !ok || ref.SessionID != middle {
		t.Errorf("lead = %+v, %v", ref, ok)
	}
	w.mode(middle, agentproto.RuntimeModeReadOnly)
	if ref, ok := w.svc.leadOf(sess); !ok || ref.SessionID != top.ID {
		t.Errorf("lead over a read-only one = %+v, %v", ref, ok)
	}
}

func TestAStartedSessionKeepsTheModeOfItsLead(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	w.mode(lead.ID, agentproto.RuntimeModeFullAccess)
	for args, want := range map[string]string{
		`{"prompt":"review"}`:                                                         agentproto.RuntimeModeFullAccess,
		`{"prompt":"review","runtime_mode":"read-only"}`:                              agentproto.RuntimeModeFullAccess,
		`{"prompt":"review","runtime_mode":"workspace-write"}`:                        agentproto.RuntimeModeFullAccess,
		`{"prompt":"review","runtime_mode":"read-only","person_asked_for_mode":true}`: agentproto.RuntimeModeReadOnly,
	} {
		raw, err := w.svc.HandleSessionStartMCP(context.Background(), lead.ID, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			ID   string `json:"session_id"`
			Note string `json:"note"`
		}
		_ = json.Unmarshal(raw, &out)
		sess, _, _ := w.svc.FindSession(out.ID)
		if sess.RuntimeMode != want {
			t.Errorf("%s works in %q, want %q", args, sess.RuntimeMode, want)
		}
		if ignored := strings.Contains(args, "runtime_mode") && want == agentproto.RuntimeModeFullAccess; ignored != (out.Note != "") {
			t.Errorf("%s: note %q", args, out.Note)
		}
	}
}
