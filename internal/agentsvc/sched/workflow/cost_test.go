//go:build !ios && !android

package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow/script"
)

func use(tokens int64) agentproto.ModelUse { return agentproto.ModelUse{Calls: 1, Tokens: tokens} }

// spentBy says what every round of a run used: node, round, tokens, seconds.
func spentBy(f agentproto.Flow) string {
	var out []string
	for _, v := range f.Visits {
		if v.Use.Tokens > 0 {
			out = append(out, fmt.Sprintf("%s%d=%d/%d", v.Node, v.Round, v.Use.Tokens, v.WorkMs/1000))
		}
	}
	return strings.Join(out, " ")
}

// ended ends a turn of a session, as Kong's turn loop does.
func (b *bench) ended(session, turn string, tokens int64) {
	b.t.Helper()
	sess, _, _ := b.FindSession(session)
	if err := b.m.OnSessionIdle(context.Background(), &sess, agentsvc.TurnOutcome{TurnID: turn, Status: "completed", Use: use(tokens), DurationMs: 1000}); err != nil {
		b.t.Fatal(err)
	}
}

func TestEveryTurnCountsForTheRoundItWasFor(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	tries := 0
	b.commands = func(string) ShellResult {
		b.mu.Lock()
		defer b.mu.Unlock()
		tries++
		return ShellResult{OK: tries > 1, Output: "FAIL"}
	}
	n := int64(0)
	b.spends = func(string) (agentproto.ModelUse, time.Duration) {
		n++
		return use(n * 100), time.Duration(n) * time.Minute
	}
	f := b.play(b.draw(checked("make test")).ID)
	if got := spentBy(f); got != "build1=100/60 build2=200/120" || f.Use.Tokens != 300 || f.Use.Calls != 2 {
		t.Fatalf("spent: %s, in all %+v", got, f.Use)
	}
	// The same turn told twice counts once, and a turn after the run is over
	// was used all the same.
	who := b.sessionOf(f, "build")
	b.ended(who, "turn-2", 200)
	b.ended(who, "late", 7)
	if f = b.flow(f.ID); f.Use.Tokens != 307 || lastVisit(f, "build").Use.Tokens != 207 {
		t.Fatalf("after the end: %s, in all %d", spentBy(f), f.Use.Tokens)
	}
	b.restart()
	if again := b.flow(f.ID); again.Use != f.Use || spentBy(again) != spentBy(f) {
		t.Fatalf("read back: %s", spentBy(again))
	}
	// A turn that used nothing, and a chat that belongs to no run.
	b.ended(who, "none", 0)
	b.mu.Lock()
	b.sessions["alone"] = &agentproto.Session{ID: "alone"}
	b.mu.Unlock()
	b.ended("alone", "alone-1", 1000)
	if again := b.flow(f.ID); again.Use.Tokens != 307 {
		t.Fatalf("a chat of the user's own counted: %d", again.Use.Tokens)
	}
}

// The run goes back while a turn works: the turn was for the round it began
// in, and not for the new one of the same session.
func TestATurnThatWasSentBackCountsForItsOwnRound(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	f := b.draw(checked("true"))
	b.mu.Lock()
	w := b.wakes[0]
	b.sessions[w.session].Status = "running"
	b.wakes = nil
	b.mu.Unlock()
	sess, _, _ := b.FindSession(w.session)
	_ = b.m.BeforeTurnStart(context.Background(), &sess, &agentsvc.TurnPlan{})
	b.do(f.ID, agentproto.FlowDoBack, "build", "", "Keep the old name.")
	b.mu.Lock()
	b.sessions[w.session].Status = "idle"
	b.mu.Unlock()
	sess, _, _ = b.FindSession(w.session)
	if err := b.m.OnSessionIdle(context.Background(), &sess, agentsvc.TurnOutcome{TurnID: "cut", Status: "interrupted", Use: use(40), DurationMs: 1000}); err != nil {
		t.Fatal(err)
	}
	b.spends = func(string) (agentproto.ModelUse, time.Duration) { return use(5), time.Second }
	f = b.play(f.ID)
	if got := spentBy(f); got != "build1=40/1 build1=5/1" || b.sessionOf(f, "build") != w.session {
		t.Fatalf("spent: %s", got)
	}
	// A turn whose start was not seen counts where the session works now.
	b.ended(w.session, "unseen", 2)
	if got := spentBy(b.flow(f.ID)); got != "build1=40/1 build1=7/2" {
		t.Fatalf("spent: %s", got)
	}
}

func TestAHiveCountsAtItsNode(t *testing.T) {
	b := newBench(t)
	b.agent = silent
	b.spends = func(string) (agentproto.ModelUse, time.Duration) { return use(10), time.Second }
	f := b.play(b.draw(hiveDrawing()).ID)
	rested := func(hive, session, turn string, tokens int64) {
		b.m.HiveRested(hive, session, agentproto.RoomTurnEnd{Status: "completed", TurnID: turn, Use: use(tokens), WorkMs: 1000})
	}
	rested("hive1", "member", "m1", 300)
	rested("hive9", "stranger", "s1", 9000)
	if got := spentBy(b.flow(f.ID)); got != "build1=310/2" {
		t.Fatalf("the node of the hive: %s", got)
	}
	// After a restart too.
	b.restart()
	rested("hive1", "member", "m2", 1)
	if got := spentBy(b.flow(f.ID)); got != "build1=311/3" {
		t.Fatalf("after a restart: %s", got)
	}
	// Its lead is the node's session and a member: its turn counts once.
	lead := b.sessionOf(f, "build")
	b.ended(lead, "l2", 5)
	rested("hive1", lead, "l2", 5)
	if got := spentBy(b.flow(f.ID)); got != "build1=316/4" {
		t.Fatalf("the turn of the lead: %s", got)
	}
}

func TestSessionsOfAScriptCountAtItsNode(t *testing.T) {
	b := newBench(t)
	b.agent = func(string, int, string) *agentproto.FlowSay { return done("Yes.") }
	b.spends = func(string) (agentproto.ModelUse, time.Duration) { return use(10), time.Second }
	f := b.waitOn(b.draw(glued(code(`
		await Promise.all([kong.agent("One."), kong.agent("Two.")]);
		return "Both.";
	`, agentproto.FlowGrants{Sessions: []string{"this"}}))).ID, over)
	if script.CallAsk != agentproto.FlowCallAsk || script.CallAgent != agentproto.FlowCallAgent || script.CallWait != agentproto.FlowCallWait {
		t.Fatal("the rules know the calls that wait under other names than the engine of scripts")
	}
	if v := lastVisit(f, "glue"); v.Use.Tokens != 20 || f.Use.Tokens != 20 || v.WorkMs < 2000 {
		t.Fatalf("two sessions: %+v, %d ms", v.Use, v.WorkMs)
	}
}

// What runs inside a node used counts in their own run, and at the node.
func TestRunsInsideANodeCountAtIt(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	b.spends = func(string) (agentproto.ModelUse, time.Duration) { return use(100), time.Second }
	body := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart},
			{ID: "try", Kind: agentproto.FlowNodeAgent, Name: "Try it", Work: "Try the change."},
			{ID: "end", Kind: agentproto.FlowNodeEnd},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "try"}, {ID: "b", From: "try", Exit: yes, To: "end"}},
	}
	f := b.play(b.draw(agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart},
			{ID: "first", Kind: agentproto.FlowNodeAgent, Name: "First", Work: "Look around."},
			{ID: "each", Kind: agentproto.FlowNodeEach, Name: "Each", Rule: &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Rule: `["Mac","iPhone"]`}, Body: &body},
			{ID: "end", Kind: agentproto.FlowNodeEnd},
		},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: yes, To: "first"}, {ID: "c", From: "first", Exit: yes, To: "each"}, {ID: "b", From: "each", Exit: yes, To: "end"}},
	}).ID)
	if got := spentBy(f); got != "first1=100/1 each1=200/2" || f.Use.Tokens != 300 {
		t.Fatalf("the run: %s, in all %d", got, f.Use.Tokens)
	}
	for _, id := range visitOf(f, "each").Flows {
		if got := spentBy(b.flow(id)); got != "try1=100/1" {
			t.Fatalf("a run inside: %s", got)
		}
	}
}

func TestARunAtItsLimitPausesAndAsks(t *testing.T) {
	b := newBench(t)
	b.agent = polite
	b.spends = func(string) (agentproto.ModelUse, time.Duration) { return use(600), time.Second }
	f := b.draw(checked("true"))
	limit := func(n int64) error {
		_, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: f.ID, Change: fmt.Sprint("limit-", n), Do: agentproto.FlowDoLimit, Tokens: n})
		return err
	}
	if err := limit(500); err != nil {
		t.Fatal(err)
	}
	f = b.play(f.ID)
	if f.State != agentproto.FlowPaused || f.Why != agentproto.FlowWhySpent.Text("600", "500") || at(f) != "build" && at(f) != "check" {
		t.Fatalf("at its limit: %s at %q, %q", f.State, at(f), f.Why)
	}
	if spentBy(f) != "build1=600/1" {
		t.Fatalf("what reached it is counted: %s", spentBy(f))
	}
	// The user says yes: it goes on to the end and asks no more.
	b.do(f.ID, agentproto.FlowDoResume, "", "", "")
	if f = b.play(f.ID); at(f) != "accept:user" || f.State != agentproto.FlowWaiting || f.Limit != 0 {
		t.Fatalf("after the yes: %s at %q, limit %d", f.State, at(f), f.Limit)
	}
}
