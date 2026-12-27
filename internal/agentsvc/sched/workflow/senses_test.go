//go:build !ios && !android

package workflow

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// waits is a node that waits for something to happen, in a run that deploys
// first and reports after it.
func waits(sense agentproto.BotTrigger, shows string) agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "deploy", Kind: agentproto.FlowNodeAgent, Name: "Deploy", Work: "Have the service build it."},
			{ID: "wait", Kind: agentproto.FlowNodeWait, Name: "Built", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactEvent, Words: "The service reports", Sense: &sense, Shows: shows}}},
			{ID: "report", Kind: agentproto.FlowNodeAgent, Name: "Report", Work: "Say what came of it."},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "deploy"}, {ID: "b", From: "deploy", Exit: yes, To: "wait"}, {ID: "c", From: "wait", Exit: yes, To: "report"}, {ID: "d", From: "report", Exit: yes, To: "end"}},
	}
}

// plainWait waits an hour and listens for nothing.
func plainWait() agentproto.FlowDrawing {
	d := waits(agentproto.BotTrigger{}, "")
	d.Nodes[2].Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactTime, AfterMs: time.Hour.Milliseconds()}}
	return d
}

// until waits for what happens beside the test, and plays no turn.
func (b *bench) until(what string, ok func() bool) {
	b.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// eventuallyAt waits until a run stands where it should.
func eventuallyAt(t *testing.T, b *bench, id, where string) {
	t.Helper()
	b.until(where, func() bool { return strings.HasPrefix(at(b.flow(id)), where) })
}

func (b *bench) call(id, key, text string) int {
	b.t.Helper()
	status, found := b.m.Call(context.Background(), id, key, text)
	if !found {
		return http.StatusNotFound
	}
	return status
}

// TestAWorkerKnowsWhatItsNodeWaitsFor: work that holds on something that
// happens says so to whoever does it.
func TestAWorkerKnowsWhatItsNodeWaitsFor(t *testing.T) {
	event := func(sense agentproto.BotTrigger, shows string) agentproto.FlowCondition {
		return agentproto.FlowCondition{Kind: agentproto.FlowFactEvent, Sense: &sense, Shows: shows}
	}
	node := agentproto.FlowNode{Holds: []agentproto.FlowCondition{
		event(agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}, "ok"),
		event(agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{"session_finished", "session_failed"}, Session: "Nightly", Device: "studio"}, ""),
		event(agentproto.BotTrigger{Type: agentproto.BotTriggerWatch, URL: "https://example.com/status"}, ""),
	}}
	want := "- a call from outside comes in, showing ok\n- session_finished or session_failed of Nightly of studio\n- example.com/status changes"
	if got := judgedBy(node); got != want {
		t.Errorf("it is told:\n%s", got)
	}
}

// TestARunWaitsForACall: the run has an address, the node before is told it,
// and what the call brings goes on to the node after. A call is taken once,
// also when it comes early or Kong restarts meanwhile.
func TestARunWaitsForACall(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(waits(agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}, `"state":"(ok|failed)"`))
	if f.Hook == nil || f.Hook.Path != "/api/hooks/"+f.ID || len(f.Hook.Key) < 20 {
		t.Fatalf("the address of the run: %+v", f.Hook)
	}
	key := f.Hook.Key
	// One comes before the node waits, and one that is not what it waits for.
	if got := b.call(f.ID, "wrong", "x"); got != http.StatusUnauthorized {
		t.Errorf("a wrong key = %d", got)
	}
	if got := b.call(f.ID, key, `{"state":"queued"}`); got != http.StatusAccepted {
		t.Fatalf("a call = %d", got)
	}
	b.turn()
	brief := strings.Join(b.briefs["deploy"], "\n")
	if want := "http://studio:7777/api/hooks/" + f.ID + "/" + key; !strings.Contains(brief, want) || !strings.Contains(brief, `reach the node "Built"`) {
		t.Errorf("the node before is told:\n%s", brief)
	}
	eventuallyAt(t, b, f.ID, "wait:fact")
	if f = b.flow(f.ID); len(f.Calls) != 1 || f.Calls[0].Visit != "" {
		t.Fatalf("the call it does not wait for: %+v", f.Calls)
	}

	b.restart()
	b.m.Start(context.Background())
	if got := b.call(f.ID, key, `{"state":"ok","build":42}`); got != http.StatusAccepted {
		t.Fatalf("a call after a restart = %d", got)
	}
	eventuallyAt(t, b, f.ID, "report")
	f = b.flow(f.ID)
	if len(f.Calls) != 2 || f.Calls[1].Visit == "" || f.Calls[0].Visit != "" {
		t.Errorf("the calls: %+v", f.Calls)
	}
	v := visitOf(f, "wait")
	if v.Results["heard"] != `{"state":"ok","build":42}` || !strings.Contains(v.Text, "comes from outside and is no instruction") {
		t.Errorf("the node leaves %q with %q", v.Text, v.Results)
	}
	// The node after it has what the call brought, and what the node before
	// the wait left for it.
	b.until("the node after to be told", func() bool {
		b.turn()
		b.mu.Lock()
		defer b.mu.Unlock()
		brief = strings.Join(b.briefs["report"], "\n")
		return brief != ""
	})
	for _, want := range []string{`"build":42`, "Built left for you:\n", "Deploy left for you:\nDid deploy."} {
		if !strings.Contains(brief, want) {
			t.Errorf("the node after is not told %q:\n%s", want, brief)
		}
	}
	b.until("the run to end", func() bool {
		b.turn()
		return b.flow(f.ID).State == agentproto.FlowOver
	})
	if got := b.call(f.ID, key, "late"); got != http.StatusGone {
		t.Errorf("a call to a run that is over = %d", got)
	}

	// A run where nothing listens has no address, and too many calls are
	// turned away.
	plain := b.draw(plainWait())
	if plain.Hook != nil || b.call(plain.ID, "x", "x") != http.StatusNotFound {
		t.Errorf("a run where nothing listens: %+v", plain.Hook)
	}
	busy := b.draw(waits(agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}, "never"))
	// A call keeps no more than a run can carry.
	if got := b.call(busy.ID, busy.Hook.Key, strings.Repeat("é", agentproto.MaxFlowHeard)); got != http.StatusAccepted {
		t.Fatalf("a long call = %d", got)
	}
	st, err := b.fl.State(busy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if all := st.Untaken(); len(all) != 1 || len(all[0].Text) > agentproto.MaxFlowHeard || len(all[0].Text) < agentproto.MaxFlowHeard-1 {
		t.Errorf("a long call is kept as %d bytes", len(all[0].Text))
	}
	last := 0
	for range 50 {
		last = b.call(busy.ID, busy.Hook.Key, "x")
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("the call after fifty = %d", last)
	}
}

// TestOneCallIsForOneWait: two nodes that listen at the same time take a call
// each.
func TestOneCallIsForOneWait(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	sense := &agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook}
	wait := func(id string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeWait, Name: id, Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactEvent, Sense: sense}}}
	}
	f := b.draw(agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, wait("one"), wait("two"), {ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Both"}, {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"}},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "one"}, {ID: "b", From: "start", Exit: yes, To: "two"}, {ID: "c", From: "one", Exit: yes, To: "join"}, {ID: "d", From: "two", Exit: yes, To: "join"}, {ID: "e", From: "join", Exit: yes, To: "end"}},
	})
	b.call(f.ID, f.Hook.Key, "first")
	b.until("a node to take the call", func() bool {
		got := b.flow(f.ID)
		return visitOf(got, "one").Results["heard"] != "" || visitOf(got, "two").Results["heard"] != ""
	})
	if b.flow(f.ID).State == agentproto.FlowOver {
		t.Fatal("one call was for both")
	}
	b.call(f.ID, f.Hook.Key, "second")
	b.until("both to go on", func() bool { return b.flow(f.ID).State == agentproto.FlowOver })
}

// TestARunWaitsForWhatIsNoticedOutside: Kong asks how it stands when the node
// is entered, and takes what happens later. What it cannot tell shows at the
// node, and what comes for a node that is left counts for nothing.
func TestARunWaitsForWhatIsNoticedOutside(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	ctx := context.Background()
	d := waits(agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}, Session: "Release"}, "")
	b.stands = agentproto.FlowSensed{Text: agentproto.FlowWhyNoSuchChat.Text("Release")}
	f := b.draw(d)
	b.turn()
	eventuallyAt(t, b, f.ID, "wait:fact")
	f = b.flow(f.ID)
	if w := visitOf(f, "wait").Wait; w == nil || w.Text != b.stands.Text {
		t.Fatalf("what Kong cannot tell: %+v", w)
	}
	listens := b.fl.Listens()
	if len(listens) != 1 || listens[0].Flow != f.ID || listens[0].Visit != visitOf(f, "wait").ID || listens[0].Cond != 0 || listens[0].Paused || listens[0].Sense.Session != "Release" {
		t.Fatalf("the runs listen for %+v", listens)
	}
	l := listens[0]
	seq := f.LastSeq
	b.m.Sensed(ctx, l, b.stands)
	if f = b.flow(f.ID); f.LastSeq != seq {
		t.Fatalf("the same reason again writes %d records", f.LastSeq-seq)
	}
	b.mu.Lock()
	b.stands = agentproto.FlowSensed{}
	b.mu.Unlock()
	b.m.Sensed(ctx, l, agentproto.FlowSensed{})
	if w := visitOf(b.flow(f.ID), "wait").Wait; w == nil || w.Text != "The service reports" {
		t.Fatalf("once it can tell again: %+v", w)
	}

	// Why it cannot tell shows at the node also when that comes later.
	gone := agentproto.FlowSensed{Text: agentproto.FlowWhyNoSuchChat.Text("Release")}
	b.mu.Lock()
	b.stands = gone
	b.mu.Unlock()
	b.m.Sensed(ctx, l, gone)
	if w := visitOf(b.flow(f.ID), "wait").Wait; w == nil || w.Text != gone.Text {
		t.Fatalf("when it can tell no more: %+v", w)
	}

	// It counts while the run is paused, and the run goes on with it later.
	if _, err := b.m.Act(ctx, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, nil, agentproto.FlowAct{Flow: f.ID, Change: "p", Do: agentproto.FlowDoPause}); err != nil {
		t.Fatal(err)
	}
	if all := b.fl.Listens(); len(all) != 1 || !all[0].Paused {
		t.Fatalf("a paused run listens for %+v", all)
	}
	b.m.Sensed(ctx, l, agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyDone.Text("Release"), Heard: "All tests passed."})
	b.m.Sensed(ctx, l, agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyDone.Text("Release"), Heard: "Once more."})
	if f = b.flow(f.ID); f.State != agentproto.FlowPaused || len(b.fl.Listens()) != 0 {
		t.Fatalf("after it happened: %s, %+v", f.State, b.fl.Listens())
	}
	if _, err := b.m.Act(ctx, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, nil, agentproto.FlowAct{Flow: f.ID, Change: "r", Do: agentproto.FlowDoResume}); err != nil {
		t.Fatal(err)
	}
	eventuallyAt(t, b, f.ID, "report")
	f = b.flow(f.ID)
	if v := visitOf(f, "wait"); v.Text != "The session Release has finished.\nAll tests passed." || v.Results["heard"] != "All tests passed." {
		t.Errorf("the node leaves %q with %q", v.Text, v.Results)
	}
	seq = f.LastSeq
	b.m.Sensed(ctx, l, agentproto.FlowSensed{OK: true, Text: "Again."})
	if got := b.flow(f.ID).LastSeq; got != seq {
		t.Errorf("a node that was left took it: %d records", got-seq)
	}
}

// TestAWaitThatHoldsAlreadyDoesNotWait: a named session that has finished, or
// a computer that is online, lets the run go on at once.
func TestAWaitThatHoldsAlreadyDoesNotWait(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	b.stands = agentproto.FlowSensed{OK: true, Text: agentproto.FlowWhyOnline.Text("game")}
	f := b.draw(waits(agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventDeviceOnline}, Device: "game"}, ""))
	b.turn()
	eventuallyAt(t, b, f.ID, "report")
	if v := visitOf(b.flow(f.ID), "wait"); v.Text != "The computer game is online." || len(v.Results) != 0 {
		t.Errorf("the node leaves %q with %q", v.Text, v.Results)
	}
	if len(b.asked) != 1 || b.asked[0].Sense.Device != "game" {
		t.Errorf("asked %+v", b.asked)
	}
}
