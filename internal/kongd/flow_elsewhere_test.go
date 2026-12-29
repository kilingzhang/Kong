//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

// flowHands are agents that do the nodes of a run as their briefs say, on
// whichever computer they are.
type flowHands struct {
	mu     sync.Mutex
	given  map[string][]string // the turns of each chat
	failed []string
	// does is what the agent of a chat does in a turn; it returns what it says
	// to its run, nil for nothing.
	does func(a *flowHand) map[string]any
}

// flowHand is an agent in a turn.
type flowHand struct {
	h     *flowHands
	ctx   context.Context
	hs    *homeServer
	sess  agentproto.Session
	brief string
	turn  int // of this chat, from 1
}

func newFlowHands(does func(a *flowHand) map[string]any) *flowHands {
	return &flowHands{given: map[string][]string{}, does: does}
}

func (h *flowHands) on(hs *homeServer) {
	hs.agent.RegisterDriver(&handDriver{scriptedMockDriver: newScriptedMockDriver(agentproto.EngineCodex, func(ctx context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		brief := req.Prompt + "\n" + strings.Join(req.UserTurnContext, "\n")
		h.mu.Lock()
		h.given[req.SessionID] = append(h.given[req.SessionID], brief)
		n := len(h.given[req.SessionID])
		h.mu.Unlock()
		sess, _, _ := hs.agent.FindSession(req.SessionID)
		a := &flowHand{h: h, ctx: context.WithoutCancel(ctx), hs: hs, sess: sess, brief: brief, turn: n}
		if say := h.does(a); say != nil {
			if _, err := a.flow(say); err != nil {
				h.trouble("%s says %v: %v", sess.Title, say, err)
			}
		}
		status := "completed"
		if ps.InterruptCount() > 0 {
			status = "interrupted"
		}
		ps.CompleteTurn(turnID, status, "I am finished.", "")
	})})
}

func (h *flowHands) trouble(format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failed = append(h.failed, fmt.Sprintf(format, args...))
}

func (h *flowHands) turns(sessionID string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.given[sessionID])
}

func (a *flowHand) call(tool string, args map[string]any) (string, error) {
	raw, _ := json.Marshal(args)
	out, err := a.hs.sched.Gateway.CallTool(a.ctx, a.sess.ID, tool, raw)
	return string(out), err
}

func (a *flowHand) flow(args map[string]any) (string, error) { return a.call(ctrlmcp.ToolFlow, args) }

// judges reports whether the agent was asked for a verdict.
func (a *flowHand) judges() bool { return strings.Contains(a.brief, `action "verdict"`) }

// write puts a file where the agent works, by its own way there.
func (a *flowHand) write(name string) {
	sess, _, _ := a.hs.agent.FindSession(a.sess.ID)
	if sess.ProjectHost == "" {
		if err := os.WriteFile(filepath.Join(sess.WorktreePath, name), []byte(name), 0o600); err != nil {
			a.h.trouble("write %s: %v", name, err)
		}
		return
	}
	if out, err := a.call(ctrlmcp.ToolWorkspaceExec, map[string]any{"command": "printf " + name + " > " + name}); err != nil || !strings.Contains(out, `"exit_code":0`) {
		a.h.trouble("write %s: %s %v", name, out, err)
	}
}

// begin starts a run on the computer of the project.
func (p *chatHomePair) begin(t *testing.T, ctx context.Context, in agentproto.FlowBegin) string {
	t.Helper()
	in.ProjectID, in.Change = p.projectID, "begin-"+in.Name
	var out agentproto.FlowOutput
	callInto(t, ctx, p.project.rpc, "agent.flow.begin", in, &out)
	return out.Flow.ID
}

// give has the person give the node build of a run to somebody else.
func (p *chatHomePair) give(t *testing.T, ctx context.Context, id string, who map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": "give", "run": id, "node": "Build", "who": who})
	out, err := p.project.agent.HandleFlowToolMCP(ctx, "", raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// run waits until a run stands as it should, and tells its story when it never
// does.
func (p *chatHomePair) run(t *testing.T, h *flowHands, id, what string, ok func(agentproto.Flow) bool) agentproto.Flow {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		f, err := p.project.agent.Flows().Flow(id)
		if err == nil && ok(f) {
			return f
		}
		if time.Now().After(deadline) {
			story, _ := json.MarshalIndent(f.Visits, "", " ")
			h.mu.Lock()
			defer h.mu.Unlock()
			t.Fatalf("timed out waiting for %s: %s %q %q, %v\n%s\ntrouble: %v\ngiven: %q", what, f.State, f.Asks, f.Why, err, story, h.failed, h.given)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isOver(f agentproto.Flow) bool { return f.State == agentproto.FlowOver }

// elsewhereDrawing has one node done on another computer, a command that
// judges it with the project, and a review.
func elsewhereDrawing(computer string) *agentproto.FlowDrawing {
	return &agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Write one.txt and two.txt.", Who: &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Computer: computer}}},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "test -f one.txt && test -f two.txt"}}},
			{ID: "review", Kind: agentproto.FlowNodeReview, Name: "Review", Work: "Is it all there?"},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "check"},
			{ID: "w3", From: "check", Exit: agentproto.FlowExitOK, To: "review"},
			{ID: "w4", From: "check", Exit: agentproto.FlowExitNo, To: "build"},
			{ID: "w5", From: "review", Exit: agentproto.FlowExitOK, To: "end"},
			{ID: "w6", From: "review", Exit: agentproto.FlowExitNo, To: "build"},
		},
	}
}

// buildAndReview writes one file for each round of building, and judges that
// all is well.
func buildAndReview(a *flowHand) map[string]any {
	if a.judges() {
		return map[string]any{"action": "verdict", "holds": true}
	}
	name := "one.txt"
	if strings.Contains(a.brief, "Still open") {
		name = "two.txt"
	}
	a.write(name)
	return map[string]any{"action": "done", "text": "Wrote " + name + ".", "short": "The file is there.", "results": map[string]string{"file": name}}
}

// TestARunOnTwoComputers has the session of a node live on the computer of its
// agent while the run stays with the project, though either of the two
// restarts in the middle (docs/specs/workflows.md 8.1).
func TestARunOnTwoComputers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restart func(*chatHomePair) **homeServer
	}{
		{name: "both stay on"},
		{name: "the computer of the session restarts", restart: func(p *chatHomePair) **homeServer { return &p.chat }},
		{name: "the computer of the project restarts", restart: func(p *chatHomePair) **homeServer { return &p.project }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
			defer cancel()
			stopped, goOn := make(chan struct{}, 1), make(chan struct{})
			var once sync.Once
			hands := newFlowHands(func(a *flowHand) map[string]any {
				if tc.restart != nil {
					cut := false
					once.Do(func() {
						stopped <- struct{}{}
						<-goOn
						cut = true
					})
					if cut {
						return nil // whatever it was about to do, its computer or its project's went off
					}
				}
				return buildAndReview(a)
			})
			p := newChatHomePair(t, ctx, hands.on)
			id := p.begin(t, ctx, agentproto.FlowBegin{Name: "Export", Wanted: "Both files are there.", Drawing: elsewhereDrawing(p.chat.card.HostID), Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Mode: agentproto.RuntimeModeWorkspaceWrite})
			f := p.run(t, hands, id, "the node's session", func(f agentproto.Flow) bool { return len(f.Visits) > 1 && f.Visits[1].Session != nil })
			ref := *f.Visits[1].Session
			if ref.Device != p.chat.hostID {
				t.Fatalf("the node is done by %+v", ref)
			}
			sess := p.session(t, ref.SessionID)
			seat := sess.Schedulers.Flow
			if sess.ProjectHost != p.project.hostID || sess.WorktreePath != f.Folder || sess.WorktreeLeaseID == "" || sess.Branch != f.Branch || seat == nil ||
				seat.Home != p.project.hostID || seat.Flow != id || seat.Node != "build" || sess.Lineage.Kind != agentproto.LineageKindFlowNode || sess.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
				t.Fatalf("its session there: %+v, seat %+v", sess, seat)
			}
			if loan, ok := p.loan(ref.SessionID); !ok || loan.WorktreePath != f.Folder {
				t.Fatalf("the run's folder is not lent to it: %+v", loan)
			}
			if _, _, here := p.project.agent.FindSessionAny(ref.SessionID); here {
				t.Fatal("its session is on both computers")
			}
			if tc.restart != nil {
				select {
				case <-stopped:
				case <-ctx.Done():
					t.Fatal("no turn began")
				}
				p.restart(t, ctx, tc.restart(p))
				close(goOn)
			}
			f = p.run(t, hands, id, "the run to end", isOver)
			if f.EndName != "Done" || f.EndedHow != agentproto.FlowEnded {
				t.Fatalf("it ended %s at %q", f.EndedHow, f.EndName)
			}
			for _, name := range []string{"one.txt", "two.txt"} {
				if got, err := os.ReadFile(filepath.Join(f.Folder, name)); err != nil || string(got) != name {
					t.Fatalf("%s in the run's folder: %q, %v", name, got, err)
				}
				if _, err := os.Stat(filepath.Join(p.repo, name)); err == nil {
					t.Fatalf("%s is in the person's own checkout", name)
				}
			}
			hands.mu.Lock()
			failed := slices.Clone(hands.failed)
			hands.mu.Unlock()
			if len(failed) > 0 && tc.restart == nil {
				t.Fatalf("the agents ran into:\n%s", strings.Join(failed, "\n"))
			}
			// Both rounds are that one session's; the judge, which names no
			// computer, is with the project.
			var builds []agentproto.FlowVisit
			for _, v := range f.Visits {
				switch v.Node {
				case "build":
					builds = append(builds, v)
				case "review":
					if v.Session == nil || v.Session.Device != "" {
						t.Errorf("the review was done by %+v", v.Session)
					}
				}
			}
			if len(builds) != 2 || *builds[1].Session != ref || builds[0].Results["file"] == "" {
				t.Fatalf("the rounds: %+v", builds)
			}
			told := hands.turns(ref.SessionID)
			if last := told[len(told)-1]; !strings.Contains(last, "two.txt") || strings.Contains(last, f.Folder) {
				t.Fatalf("its last turn was given:\n%s", last)
			}
		})
	}
}

// TestTheSessionOfARunElsewhereUsesItsTool has the calls of a node's session
// made on the computer of its run, with the user's words looked up where they
// wrote them (docs/specs/workflows.md 9).
func TestTheSessionOfARunElsewhereUsesItsTool(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	begun, goOn := make(chan *flowHand, 4), make(chan struct{})
	hands := newFlowHands(func(a *flowHand) map[string]any {
		if a.judges() {
			return buildAndReview(a)
		}
		begun <- a
		<-goOn
		a.write("one.txt")
		a.write("two.txt")
		return map[string]any{"action": "done", "text": "Both are there."}
	})
	p := newChatHomePair(t, ctx, hands.on)
	letGo := sync.OnceFunc(func() { close(goOn) })
	t.Cleanup(letGo)
	id := p.begin(t, ctx, agentproto.FlowBegin{Name: "Export", Wanted: "Both files are there.", Drawing: elsewhereDrawing(p.chat.card.HostID), Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Mode: agentproto.RuntimeModeWorkspaceWrite})
	var a *flowHand
	select {
	case a = <-begun:
	case <-ctx.Done():
		t.Fatal("no turn began")
	}
	f, err := p.project.agent.Flows().Flow(id)
	if err != nil {
		t.Fatal(err)
	}
	mount := p.session(t, a.sess.ID).MountRoot()
	read, err := a.flow(map[string]any{"action": "read"})
	if err != nil || !strings.Contains(read, id) || !strings.Contains(read, `"folder":"`+mount) || strings.Contains(read, f.Folder) {
		t.Fatalf("it reads %s, %v; its folder is %s", read, err, mount)
	}
	// It fits its own run, in its own name.
	if _, err := a.flow(map[string]any{"action": "change", "text": "Nobody needs it.", "ops": []any{map[string]any{"op": "off", "id": "review"}}}); err != nil {
		t.Fatal(err)
	}
	f, _ = p.project.agent.Flows().Flow(id)
	if len(f.Fits) != 1 || f.Fits[0].By.ID != a.sess.ID || f.Fits[0].By.Device != p.chat.hostID {
		t.Fatalf("the change is by %+v", f.Fits)
	}
	// Words nobody wrote are refused there, before the run hears of them, and
	// a session cannot vouch for the user itself.
	if _, err := a.flow(map[string]any{"action": "change", "said": "Leave the check out.", "text": "They asked.", "ops": []any{map[string]any{"op": "off", "id": "check"}}}); err == nil || !strings.Contains(err.Error(), "did not write that") {
		t.Fatalf("a made-up quote: %v", err)
	}
	if _, err := a.flow(map[string]any{"action": "end", "said": "Stop it."}); err == nil {
		t.Fatal("the session of a node ends its run")
	}
	// A chat that does no node of a run there has nothing run for it.
	other := p.create(t, ctx, nil)
	in := agentproto.SessionToolInput{Tool: ctrlmcp.ToolFlow, Args: json.RawMessage(`{"action":"pause","run":"` + id + `","said":"Stop it."}`), Caller: agentproto.SessionCaller{Device: p.chat.hostID, Session: agentproto.CallerRecord(other)}}
	if _, err := p.project.runOwnerTool(ctx, in); err == nil || !strings.Contains(err.Error(), "did not write that") {
		t.Fatalf("a chat of the other computer pauses the run without the user's word: %v", err)
	}
	letGo()
	if f = p.run(t, hands, id, "the run to end", isOver); f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("it ended %s", f.EndedHow)
	}
	if len(hands.failed) > 0 {
		t.Fatalf("the agents ran into: %v", hands.failed)
	}
}

// TestAHiveOfARunOnTwoComputers has a hive do a node that is led from another
// computer, with members on both: what they made comes into the run's folder,
// and what all of them used counts at the node (docs/specs/workflows.md 3.3,
// 8.5).
func TestAHiveOfARunOnTwoComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	hands := newHiveHands()
	hands.uses = 1000
	p := newChatHomePair(t, ctx, hands.on)
	d := elsewhereDrawing(p.chat.hostID)
	d.Nodes[1].Who.Hive = []agentproto.FlowAgent{{Agent: agentproto.EngineCodex}, {}}
	d.Nodes[2].Holds[0].Command = "test -f one.txt && test -f two.txt && test -f three.txt"
	d.Nodes, d.Wires = slices.Delete(d.Nodes, 3, 4), []agentproto.FlowWire{
		{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
		{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "check"},
		{ID: "w3", From: "check", Exit: agentproto.FlowExitOK, To: "end"},
		{ID: "w4", From: "check", Exit: agentproto.FlowExitNo, To: "build"},
	}
	id := p.begin(t, ctx, agentproto.FlowBegin{Name: "Export", Wanted: "All three files are there.", Drawing: d, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Mode: agentproto.RuntimeModeWorkspaceWrite})
	f := p.run(t, newFlowHands(nil), id, "the run to end", func(f agentproto.Flow) bool {
		hands.mu.Lock()
		defer hands.mu.Unlock()
		return isOver(f) || len(hands.failed) > 0 || len(f.Visits) > 1 && f.Visits[1].Wait != nil && f.Visits[1].Wait.For == agentproto.FlowWaitStuck
	})
	if len(hands.failed) > 0 || f.EndedHow != agentproto.FlowEnded || len(f.Visits) != 4 {
		t.Fatalf("it ended %s: %+v\nthe agents ran into %v", f.EndedHow, f.Visits, hands.failed)
	}
	v := f.Visits[1]
	hive, ok := p.project.sched.Room.Room(v.Hive)
	if !ok || hive.State != agentproto.RoomStateEnded || hive.Home != v.Session.SessionID || len(hive.Members) != 3 {
		t.Fatalf("the hive: %+v", hive)
	}
	for i, at := range []string{p.chat.hostID, "", p.chat.hostID} {
		if got := hive.Members[i].Computer; got != at {
			t.Errorf("member %d is on %q, not on %q", i, got, at)
		}
	}
	for _, name := range []string{"one", "two", "three"} {
		if got, err := os.ReadFile(filepath.Join(f.Folder, name+".txt")); err != nil || string(got) != name {
			t.Fatalf("%s.txt in the run's folder: %q, %v", name, got, err)
		}
	}
	// Every turn of every member, and each of them once.
	used := func() (want, got int64) {
		hands.mu.Lock()
		defer hands.mu.Unlock()
		for _, turns := range hands.given {
			want += int64(len(turns)) * hands.uses
		}
		now, _ := p.project.agent.Flows().Flow(id)
		return want, now.Visits[1].Use.Tokens
	}
	eventually(t, "the turns of the hive to be counted", func() bool { want, got := used(); return want == got })
	if len(hands.given) < 2 {
		t.Fatalf("only the lead worked: %v", hands.given)
	}
}

// TestARunForATaskElsewhere works for a task that lives on another computer:
// the task knows its run, and a check that waits for the boxes of the task
// waits for its computer too (docs/specs/workflows.md 7, 8.1).
func TestARunForATaskElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	built := make(chan struct{}, 8)
	hands := newFlowHands(func(a *flowHand) map[string]any {
		built <- struct{}{}
		return map[string]any{"action": "done", "text": "It is written.", "short": "It is written."}
	})
	p := newChatHomePair(t, ctx, hands.on)
	var made agentproto.IssueOutput
	callInto(t, ctx, p.chat.rpc, "agent.issue.create", agentproto.IssueCreateInput{Change: "make", Open: agentproto.IssueOpen{Title: "Export", Description: "- [ ] The button"}}, &made)
	d := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build it."},
			{ID: "ready", Kind: agentproto.FlowNodeAsk, Name: "Ready", Work: "Tick the task."},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactItems}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "ready"},
			{ID: "w3", From: "ready", Exit: agentproto.FlowExitOK, To: "check"},
			{ID: "w4", From: "check", Exit: agentproto.FlowExitOK, To: "end"},
			{ID: "w5", From: "check", Exit: agentproto.FlowExitNo, To: "build"},
		},
	}
	id := p.begin(t, ctx, agentproto.FlowBegin{Name: "Export", Wanted: "A button.", Drawing: &d, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: p.chat.hostID, ID: made.Issue.ID, Title: "Export"}})
	asks := func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting }
	yes := func(change string) {
		callInto(t, ctx, p.project.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: change, Do: agentproto.FlowDoAnswer, Node: "ready", Exit: agentproto.FlowExitOK}, nil)
	}
	task := func() agentproto.Issue {
		var out agentproto.IssueOutput
		callInto(t, ctx, p.chat.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: made.Issue.ID}, &out)
		return out.Issue
	}
	p.run(t, hands, id, "the first question", asks)
	eventually(t, "the task to have its run", func() bool {
		return slices.ContainsFunc(task().Links, func(l agentproto.ResourceLink) bool {
			return l.Kind == agentproto.ResourceFlow && l.ID == id && l.Device == p.project.hostID && l.Relation == agentproto.RelationWorksOn
		})
	})
	// Its box is open: back to build, with that as the finding.
	yes("yes-1")
	f := p.run(t, hands, id, "the second round", func(f agentproto.Flow) bool { return asks(f) && f.Round == 2 })
	if v := f.Visits[4]; v.Node != "build" || len(v.Given) != 1 || !strings.Contains(v.Given[0].Output, "The button") {
		t.Fatalf("build is given %+v", v)
	}
	done := "- [x] The button"
	callInto(t, ctx, p.chat.rpc, "agent.issue.change", agentproto.IssueChangeInput{ID: made.Issue.ID, Change: "tick", Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Description: &done}}}}, nil)
	p.chat.stop()
	eventually(t, "the project's computer to see it gone", func() bool { return !p.project.sees(p.chat) })
	yes("yes-2")
	last := func(f agentproto.Flow) agentproto.FlowVisit { return f.Visits[len(f.Visits)-1] }
	f = p.run(t, hands, id, "the check to wait", func(f agentproto.Flow) bool { return last(f).Node == "check" && last(f).Wait != nil })
	if w := last(f).Wait; w.For != agentproto.FlowWaitFact || !strings.Contains(w.Text, "is out of reach") {
		t.Fatalf("it waits for %+v", w)
	}
	p.chat = startHomeServer(t, ctx, p.chat.dir, p.chat.mounts, p.chat.before...)
	p.linkUp(t, ctx)
	if f = p.run(t, hands, id, "the run to end", isOver); f.EndedHow != agentproto.FlowEnded || len(built) != 2 {
		t.Fatalf("it ended %s after %d rounds", f.EndedHow, len(built))
	}
	eventually(t, "the task to hear that the run is over", func() bool {
		return slices.ContainsFunc(task().Links, func(l agentproto.ResourceLink) bool { return l.ID == id && l.State == agentproto.SeenClosed })
	})
}

// TestANodeThatCannotRunElsewhere says at the node why, in words the user can
// act on.
func TestANodeThatCannotRunElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	hands := newFlowHands(func(a *flowHand) map[string]any {
		a.write("one.txt")
		a.write("two.txt")
		if a.judges() {
			return buildAndReview(a)
		}
		return map[string]any{"action": "done", "text": "Both are there."}
	})
	p := newChatHomePair(t, ctx, hands.on)
	waits := func(f agentproto.Flow) bool { return len(f.Visits) > 1 && f.Visits[1].Wait != nil }

	d := elsewhereDrawing(p.chat.card.HostID)
	d.Nodes[1].Who.Agent = "nobody"
	id := p.begin(t, ctx, agentproto.FlowBegin{Name: "No agent", Drawing: d})
	if f := p.run(t, hands, id, "why", waits); !strings.Contains(f.Visits[1].Wait.Text, "nobody is not installed on") {
		t.Fatalf("an agent that is not there: %q", f.Visits[1].Wait.Text)
	}
	// The person gives it to one that is, on the computer it stays on.
	p.give(t, ctx, id, map[string]any{"agent": agentproto.EngineCodex})
	f := p.run(t, hands, id, "the run to end", isOver)
	if by := f.Visits[2]; by.Node != "build" || by.Round != 1 || by.Session == nil || by.Session.Device != p.chat.hostID || !f.Visits[1].Off {
		t.Fatalf("the node is done by %+v", by)
	}
	id = p.begin(t, ctx, agentproto.FlowBegin{Name: "No computer", Drawing: elsewhereDrawing("Attic")})
	if f := p.run(t, hands, id, "why", waits); !strings.Contains(f.Visits[1].Wait.Text, `"Attic" is not one of the user's computers`) {
		t.Fatalf("a computer nobody has: %q", f.Visits[1].Wait.Text)
	}

	// One that is off is waited for, and the run goes on when it is back.
	p.chat.stop()
	eventually(t, "the project's computer to see it gone", func() bool { return !p.project.sees(p.chat) })
	id = p.begin(t, ctx, agentproto.FlowBegin{Name: "Off", Drawing: elsewhereDrawing(p.chat.card.HostID), Mode: agentproto.RuntimeModeWorkspaceWrite})
	f = p.run(t, hands, id, "why", waits)
	if w := f.Visits[1].Wait; w.For != agentproto.FlowWaitAway || !strings.Contains(w.Text, "is out of reach") {
		t.Fatalf("a computer that is off: %+v", w)
	}
	// Another one that waits for it is done with the project, at the person's
	// word, and does not wait on.
	taken := p.begin(t, ctx, agentproto.FlowBegin{Name: "Taken", Drawing: elsewhereDrawing(p.chat.card.HostID), Mode: agentproto.RuntimeModeWorkspaceWrite, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}})
	p.run(t, hands, taken, "why", waits)
	if read := p.give(t, ctx, taken, map[string]any{"computer": p.project.agent.FlowLink().Name(p.project.hostID)}); strings.Contains(read, p.project.hostID) {
		t.Fatalf("an agent reads the ID of a computer:\n%s", read)
	}
	f = p.run(t, hands, taken, "the run to end", isOver)
	if node, _ := f.Drawing.Node("build"); f.Visits[2].Session == nil || f.Visits[2].Session.Device != "" || node.Who.Computer != p.project.hostID {
		t.Fatalf("the node is done by %+v, given to %+v", f.Visits[2].Session, node.Who)
	}
	p.chat = startHomeServer(t, ctx, p.chat.dir, p.chat.mounts, p.chat.before...)
	p.linkUp(t, ctx)
	if f = p.run(t, hands, id, "the run to end", isOver); f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("it ended %s", f.EndedHow)
	}
	if _, err := p.project.agent.FlowLink().Find("Attic"); err == nil || errors.Is(err, agentsvc.ErrPeerOffline) {
		t.Fatalf("a computer nobody has: %v", err)
	}
}
