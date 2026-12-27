//go:build !ios && !android

package workflow

import (
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// An agent at its usage limit that nobody can take over from waits, with its
// own words, and is not woken again and again.
func TestAnAgentAtItsLimitWaits(t *testing.T) {
	for name, who := range map[string]*agentproto.FlowWorker{
		"alone":                  nil,
		"the other computer off": {Others: []agentproto.FlowAgent{{Computer: "Attic"}}},
	} {
		b, _ := newPair(t)
		b.limited = func(string) bool { return true }
		f := b.draw(towerWork(who))
		if f = b.playBoth(f.ID); at(f) != "build:"+agentproto.FlowWaitLimit || waitOf(f, "build") != "You have hit your usage limit." || b.turns != 1 {
			t.Errorf("%s: it waits %q at %q after %d turns", name, waitOf(f, "build"), at(f), b.turns)
		}
		// Its session goes on once the limit is over, here because the user
		// writes to it.
		b.limited = nil
		b.mu.Lock()
		b.wakes = append(b.wakes, wake{b.sessionOf(f, "build"), ""})
		b.mu.Unlock()
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(b.sessions) != 1 {
			t.Errorf("%s: it goes on: %s at %q with %d sessions", name, f.State, at(f), len(b.sessions))
		}
	}

	// The same for a session on another computer.
	b, tower := newPair(t)
	tower.limited = func(string) bool { return true }
	f := b.draw(towerWork(onTower(agentproto.FlowAgent{Computer: "Attic"})))
	if f = b.playBoth(f.ID); at(f) != "build:"+agentproto.FlowWaitLimit || b.arrived("wake:true") != 1 {
		t.Errorf("it waits at %q, woken %d times", at(f), b.arrived("wake:true"))
	}
}

// The next agent the node names takes over from one at its limit, in the same
// round, and does the next round too.
func TestAnotherAgentTakesOverAtTheLimit(t *testing.T) {
	b, _ := newPair(t)
	fails := 1
	b.commands = func(string) ShellResult {
		if fails--; fails >= 0 {
			return ShellResult{Output: "FAIL"}
		}
		return ShellResult{OK: true}
	}
	b.limited = func(id string) bool { return strings.HasPrefix(id, "s1-") }
	f := b.draw(towerWork(&agentproto.FlowWorker{Others: []agentproto.FlowAgent{{Computer: "Attic"}, {Agent: agentproto.EngineAntigravity}}}))
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || way(f) != "start1 build1 check1 build2 check2 end1" || len(b.sessions) != 2 {
		t.Fatalf("the run is %s after %s at %q, with %d sessions", f.State, way(f), at(f), len(b.sessions))
	}
	for _, v := range f.Visits {
		if v.Node == "build" && v.Agent != agentproto.EngineAntigravity {
			t.Errorf("round %d was done by %s", v.Round, v.Agent)
		}
	}
	if first := f.Visits[1]; first.Head != 2 {
		t.Errorf("the agent of the first round is number %d", first.Head)
	}
}

// One whose computer is off takes over when it is back.
func TestAnotherAgentTakesOverWhenItsComputerIsBack(t *testing.T) {
	b, tower := newPair(t)
	b.limited = func(string) bool { return true }
	b.line(false)
	f := b.draw(towerWork(&agentproto.FlowWorker{Others: []agentproto.FlowAgent{{Computer: "Tower"}}}))
	if f = b.playBoth(f.ID); at(f) != "build:"+agentproto.FlowWaitLimit {
		t.Fatalf("it waits at %q", at(f))
	}
	b.line(true)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 || way(f) != "start1 build1 check1 end1" {
		t.Fatalf("it is done there: %s after %s with %d sessions", f.State, way(f), len(tower.sessions))
	}
}

// Of a session that gets nowhere another agent takes over, a fresh session of
// the same agent when the node names none, and the user is asked when the one
// it names cannot be reached.
func TestASessionThatGetsNowhereIsReplaced(t *testing.T) {
	for name, tc := range map[string]struct {
		who   *agentproto.FlowWorker
		agent string
		at    string
	}{
		"nobody named":       {nil, agentproto.EngineCodex, ""},
		"another agent":      {&agentproto.FlowWorker{Others: []agentproto.FlowAgent{{Agent: agentproto.EngineAntigravity}}}, agentproto.EngineAntigravity, ""},
		"one that is not up": {&agentproto.FlowWorker{Others: []agentproto.FlowAgent{{Computer: "Attic"}}}, agentproto.EngineCodex, "build:" + agentproto.FlowWaitStuck},
	} {
		b, _ := newPair(t)
		b.agent = func(node string, round int, brief string) *agentproto.FlowSay {
			if len(b.briefs[node]) <= 2 {
				return nil
			}
			return polite(node, round, brief)
		}
		f := b.draw(towerWork(tc.who))
		f = b.playBoth(f.ID)
		v := visitOf(f, "build")
		if at(f) != tc.at || v.Agent != tc.agent || tc.at == "" && (f.State != agentproto.FlowOver || len(b.sessions) != 2) {
			t.Errorf("%s: the run is %s at %q, done by %s, with %d sessions", name, f.State, at(f), v.Agent, len(b.sessions))
		}
	}
}

// A computer that comes and goes is told as away only once it has been away
// for long without a break.
func TestAnAbsenceIsCountedAnew(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver()
	tower.wakes, tower.sessions[b.sessionOf(b.flow(f.ID), "build")].Status = nil, "running"
	for range 3 {
		b.line(false)
		b.look(f.ID)
		b.later(awayFor * 2 / 3)
		if f = b.look(f.ID); at(f) != "build" {
			t.Fatalf("it is said to be away: %q", at(f))
		}
		b.line(true)
	}
}

// How soon Kong looks at a run again that has to do with another computer.
func TestHowSoonARunElsewhereIsLookedAtAgain(t *testing.T) {
	b, tower := newPair(t)
	soon := func(id, what string, want time.Duration) {
		t.Helper()
		b.m.mu.Lock()
		due := b.m.runs[id].due
		b.m.mu.Unlock()
		wait := due.Sub(b.clock()).Round(time.Second) // the clock moves on whenever it is read
		if want == 0 && !due.IsZero() || want != 0 && wait != want {
			t.Errorf("%s: it is looked at again %v from now, want %v", what, wait, want)
		}
	}
	d := towerWork(onTower())
	d.Nodes[1].Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "make lint"}}
	f := b.draw(d)
	b.link.deliver()
	tower.wakes, tower.sessions[b.sessionOf(b.flow(f.ID), "build")].Status = nil, "running"
	b.look(f.ID)
	soon(f.ID, "a session works there", lookAgain)
	b.line(false)
	b.look(f.ID)
	soon(f.ID, "its computer is off", awayLook)
	b.restart()
	soon(f.ID, "Kong restarted meanwhile", awayLook)
	b.line(true)
	soon(f.ID, "the computer is back", lookAgain)

	// Kong cannot tell yet whether the session works: it wakes nobody.
	b.mute(true)
	b.restart()
	if b.look(f.ID); b.arrived("wake:true") != 1 {
		t.Error("a session that may be at work was woken")
	}
	soon(f.ID, "the computer cannot say", awayLook)
	b.mute(false)
	b.look(f.ID)
	b.look(f.ID)
	if soon(f.ID, "it works there", lookAgain); b.arrived("wake:true") != 1 {
		t.Error("a session at work was woken")
	}

	// It is finished, and a command here judges it.
	b.hold = make(chan struct{})
	tower.sessions[b.sessionOf(b.flow(f.ID), "build")].Status = "idle"
	if _, err := b.m.Say(t.Context(), agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: b.sessionOf(b.flow(f.ID), "build"), Device: "win-1"}, b.sessionOf(b.flow(f.ID), "build"), agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}); err != nil {
		t.Fatal(err)
	}
	tower.link.Report("mac-1", agentproto.FlowReport{SessionID: b.sessionOf(b.flow(f.ID), "build"), Flow: f.ID, Turn: &agentproto.FlowTurnEnd{TurnID: "t1", Status: "completed"}})
	b.link.deliver()
	waitFor(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.ran) == 1 })
	b.m.Look(t.Context(), f.ID)
	soon(f.ID, "nothing goes on there", 0)
	close(b.hold)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}

	// A node that waits for a computer, and a script for a session there.
	b, tower = newPair(t)
	b.line(false)
	f = b.draw(towerWork(onTower()))
	soon(f.ID, "nobody does it yet", awayLook)
	b.line(true)
	f = b.draw(glued(code(`return {text: (await kong.agent("Look at it.", {computer: "Tower"})).text}`, agentproto.FlowGrants{Sessions: []string{"Tower"}})))
	waitFor(t, func() bool { b.link.deliver(); tower.mu.Lock(); defer tower.mu.Unlock(); return len(tower.wakes) == 2 })
	b.m.Look(t.Context(), f.ID)
	soon(f.ID, "a script waits for a session there", lookAgain)

	// It is time to try again, and the wake is on its way: Kong does not look
	// again and again until it has arrived.
	b, tower = newPair(t)
	tower.wakeErr = errors.New("the agent is signed out")
	f = b.draw(towerWork(onTower()))
	b.playBoth(f.ID)
	soon(f.ID, "no turn could start", wakeAgain)
	b.later(wakeAgain)
	b.m.Look(t.Context(), f.ID)
	soon(f.ID, "a wake is on its way", lookAgain)
}

// A time that has come while the user talks with the session of the node has
// Kong wait for the end of that turn, not look again and again.
func TestATimeThatComesDuringATurn(t *testing.T) {
	b := newBench(t)
	d := towerWork(nil)
	d.Nodes[1].Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactTime, AfterMs: time.Hour.Milliseconds()}}
	f := b.draw(d)
	b.play(f.ID)
	due := func() time.Duration {
		b.m.mu.Lock()
		defer b.m.mu.Unlock()
		return b.m.runs[f.ID].due.Sub(b.clock())
	}
	if wait := due(); wait < 58*time.Minute || wait > time.Hour {
		t.Fatalf("it is looked at again %v from now", wait)
	}
	session := b.sessionOf(b.flow(f.ID), d.Nodes[1].ID)
	b.m.mu.Lock()
	b.m.runs[f.ID].inTurn = map[string]bool{session: true}
	b.m.mu.Unlock()
	b.later(time.Hour)
	b.m.Look(t.Context(), f.ID)
	if wait := due(); at(b.flow(f.ID)) == "" || wait < lookAgain-time.Minute {
		t.Fatalf("at %q it is looked at again %v from now", at(b.flow(f.ID)), wait)
	}
	b.m.mu.Lock()
	b.m.runs[f.ID].inTurn = nil
	b.m.mu.Unlock()
	b.m.Look(t.Context(), f.ID)
	if f := b.play(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("the run is %s at %q", f.State, at(f))
	}
}
