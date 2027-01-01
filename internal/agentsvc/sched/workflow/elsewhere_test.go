//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// benchLink joins two benches as Kong's network joins two computers: notes
// arrive in order, also after one of the two was off.
type benchLink struct {
	near, far *bench
	net       *benchNet
}

type benchNet struct {
	mu    sync.Mutex
	down  bool
	notes []benchNote
	// seen are all the notes that arrived, as "kind session".
	seen []string
	// refuse fails the question for the part of a turn, and mute has no
	// computer tell what its sessions do.
	refuse error
	mute   bool
}

type benchNote struct {
	to   *bench
	kind string
	body []byte
}

// newPair is two computers: the first, Studio, keeps the runs and their
// project, and Tower runs agents for it.
func newPair(t *testing.T) (studio, tower *bench) {
	t.Helper()
	net := &benchNet{}
	near, far := &benchLink{net: net}, &benchLink{net: net}
	studio = newBench(t, func(b *bench) { near.near, far.far, b.link = b, b, near })
	tower = newBench(t, func(b *bench) { far.near, near.far, b.link, b.device = b, b, far, "win-1" })
	return studio, tower
}

func (l *benchLink) Find(name string) (string, error) {
	id, ok := map[string]string{"studio": "mac-1", "tower": "win-1", "attic": "attic-1"}[strings.ToLower(name)]
	switch {
	case !ok && l.Name(name) == "":
		return "", fmt.Errorf("%q is not one of the user's computers", name)
	case !ok:
		id = name
	}
	if id == l.near.device {
		return "", nil
	}
	return id, nil
}

// Name knows a third computer too, which is always off.
func (l *benchLink) Name(computer string) string {
	return map[string]string{"mac-1": "Studio", "win-1": "Tower", "attic-1": "Attic"}[computer]
}

func (l *benchLink) Reachable(computer string) bool {
	l.net.mu.Lock()
	defer l.net.mu.Unlock()
	return !l.net.down && computer != "attic-1"
}

func (l *benchLink) Works(computer, sessionID string) (works, known bool) {
	l.net.mu.Lock()
	for _, n := range l.net.notes {
		var news agentproto.FlowNews
		if n.to == l.far && n.kind == agentproto.PeerNoteFlowNews && json.Unmarshal(n.body, &news) == nil && news.SessionID == sessionID && news.Wake != "" {
			l.net.mu.Unlock()
			return true, true
		}
	}
	silent := l.net.down || l.net.mute
	l.net.mu.Unlock()
	if silent {
		return false, false
	}
	sess, _, ok := l.far.FindSession(sessionID)
	return sess.Status == "running", ok
}

func (l *benchLink) note(kind string, body any) {
	raw, _ := json.Marshal(body)
	l.net.mu.Lock()
	l.net.notes = append(l.net.notes, benchNote{l.far, kind, raw})
	l.net.mu.Unlock()
}

func (l *benchLink) News(_ string, n agentproto.FlowNews) { l.note(agentproto.PeerNoteFlowNews, n) }
func (l *benchLink) Report(_ string, r agentproto.FlowReport) {
	l.note(agentproto.PeerNoteFlowReport, r)
}

func (l *benchLink) Turn(ctx context.Context, _ string, sess agentproto.Session) (*agentproto.FlowTurn, error) {
	l.deliver()
	if !l.Reachable(l.far.device) {
		return nil, agentsvc.ErrPeerOffline
	}
	if l.net.refuse != nil {
		return nil, l.net.refuse
	}
	return l.far.m.NodeTurn(ctx, l.near.device, agentproto.CallerRecord(sess))
}

// start makes the chat of a node on the other computer, as its Kong does.
func (l *benchLink) start(c NodeChat) (agentproto.Session, error) {
	if !l.Reachable(c.At) {
		return agentproto.Session{}, fmt.Errorf("%s is offline", l.Name(c.At))
	}
	at := c.At
	c.At = ""
	sess, err := l.far.Start(context.Background(), c)
	if err != nil {
		return sess, err
	}
	if at != l.far.device {
		return sess, fmt.Errorf("the chat was to be on %s", at)
	}
	l.far.mu.Lock()
	defer l.far.mu.Unlock()
	made := l.far.sessions[sess.ID]
	made.ProjectHost = l.near.device
	made.Schedulers.Flow = &agentproto.FlowSeat{Home: l.near.device, Flow: c.FlowID, Node: c.Node.ID}
	return agentproto.CloneSession(*made), nil
}

// deliver brings the notes that wait over, and reports whether one arrived.
func (l *benchLink) deliver() bool {
	did := false
	for {
		l.net.mu.Lock()
		if l.net.down || len(l.net.notes) == 0 {
			l.net.mu.Unlock()
			return did
		}
		n := l.net.notes[0]
		l.net.notes = l.net.notes[1:]
		l.net.mu.Unlock()
		from, ctx := n.to.link.far.device, context.Background()
		var err error
		if n.kind == agentproto.PeerNoteFlowNews {
			var news agentproto.FlowNews
			_ = json.Unmarshal(n.body, &news)
			l.saw(fmt.Sprintf("news %s wake:%v stop:%v", news.SessionID, news.Wake != "", news.Stop))
			if err = n.to.m.TakeNews(ctx, from, news); news.Wake != "" && !news.Stop {
				n.to.link.awaitWake(news.SessionID)
			}
		} else {
			var rep agentproto.FlowReport
			_ = json.Unmarshal(n.body, &rep)
			l.saw(fmt.Sprintf("report %s failed:%v lost:%v gone:%v", rep.SessionID, rep.Turn != nil && rep.Turn.TurnID == "", rep.Lost, rep.Gone))
			err = n.to.m.TakeReport(ctx, from, rep)
		}
		if err != nil {
			n.to.t.Errorf("a note was not taken: %v", err)
		}
		did = true
	}
}

func (l *benchLink) saw(what string) {
	l.net.mu.Lock()
	l.net.seen = append(l.net.seen, what)
	l.net.mu.Unlock()
}

// awaitWake waits until a wake that arrived has asked for its turn, or has
// come to something else.
func (l *benchLink) awaitWake(session string) {
	for range 1000 {
		l.near.mu.Lock()
		s := l.near.sessions[session]
		done := s == nil || s.Status == "running" || l.near.wakeErr != nil || slices.ContainsFunc(l.near.wakes, func(w wake) bool { return w.session == session })
		l.near.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if l.near.wakeErr != nil {
		time.Sleep(5 * time.Millisecond) // its report is on the way
	}
}

// line takes the connection of two benches down or up.
func (b *bench) line(up bool) {
	b.link.net.mu.Lock()
	b.link.net.down = !up
	b.link.net.mu.Unlock()
	if up {
		b.m.ComputerBack(context.Background())
	}
}

func (b *bench) mute(on bool) {
	b.link.net.mu.Lock()
	b.link.net.mute = on
	b.link.net.mu.Unlock()
}

func (b *bench) later(d time.Duration) {
	b.mu.Lock()
	b.now = b.now.Add(d)
	b.mu.Unlock()
}

// playBoth runs turns on both computers until the run asks for nothing more.
func (b *bench) playBoth(id string) agentproto.Flow {
	b.t.Helper()
	for range 400 {
		if b.link.deliver() || b.turn() || b.link.far.turn() {
			continue
		}
		if b.busy(id) {
			time.Sleep(time.Millisecond)
			continue
		}
		break
	}
	return b.flow(id)
}

// look has the engine look at a run once more, as its timer does.
func (b *bench) look(id string) agentproto.Flow {
	b.m.Look(context.Background(), id)
	return b.playBoth(id)
}

func onTower(others ...agentproto.FlowAgent) *agentproto.FlowWorker {
	return &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Computer: "Tower"}, Others: others}
}

// towerWork is a run whose first node is done on Tower, with a command Kong
// judges by here.
func towerWork(who *agentproto.FlowWorker) agentproto.FlowDrawing {
	return agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build it.", Who: who},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "make check"}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "End"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: yes, To: "build"}, {ID: "w2", From: "build", Exit: yes, To: "check"},
			{ID: "w3", From: "check", Exit: yes, To: "end"}, {ID: "w4", From: "check", Exit: agentproto.FlowExitNo, To: "build"},
		},
	}
}

func (b *bench) arrived(what string) int {
	b.link.net.mu.Lock()
	defer b.link.net.mu.Unlock()
	n := 0
	for _, s := range b.link.net.seen {
		if strings.Contains(s, what) {
			n++
		}
	}
	return n
}

func TestANodeIsDoneOnAnotherComputer(t *testing.T) {
	b, tower := newPair(t)
	fails := 1
	b.commands = func(string) ShellResult {
		if fails--; fails >= 0 {
			return ShellResult{Output: "FAIL TestExport"}
		}
		return ShellResult{OK: true}
	}
	b.spends = func(string) (agentproto.ModelUse, time.Duration) {
		return agentproto.ModelUse{Tokens: 1000}, time.Minute
	}
	f := b.draw(towerWork(onTower()))
	f = b.playBoth(f.ID)
	if f.State != agentproto.FlowOver || way(f) != "start1 build1 check1 build2 check2 end1" {
		t.Fatalf("the run is %s after %s, at %q", f.State, way(f), at(f))
	}
	c, _ := b.chat("build")
	if c.At != "win-1" || c.ProjectID != "p1" || c.Folder == "" || len(tower.sessions) != 1 || len(b.sessions) != 0 {
		t.Fatalf("the node's session was started with %+v; Tower has %d, Studio %d", c, len(tower.sessions), len(b.sessions))
	}
	// Both rounds are done by the one session there, with what was found.
	for _, v := range f.Visits {
		if v.Node == "build" && (v.Session == nil || v.Session.Device != "win-1" || tower.sessions[v.Session.SessionID] == nil || v.Agent != agentproto.EngineCodex) {
			t.Errorf("round %d was done by %+v on %q", v.Round, v.Session, v.Agent)
		}
	}
	briefs := b.briefs["build"]
	if len(briefs) != 2 || !strings.Contains(briefs[0], "Build it.") || !strings.Contains(briefs[1], "FAIL TestExport") {
		t.Errorf("its session was given %q", briefs)
	}
	if first := f.Visits[1]; f.Use.Tokens != 2000 || first.Use.Tokens != 1000 || first.WorkMs != time.Minute.Milliseconds() {
		t.Errorf("what its turns used is counted as %+v, the first %+v in %d ms", f.Use, first.Use, first.WorkMs)
	}
	if b.placed[b.sessionOf(f, "build")] != f.Folder {
		t.Errorf("the session works in %q for the second round", b.placed[b.sessionOf(f, "build")])
	}
}

func TestASilentSessionElsewhereIsAskedAgain(t *testing.T) {
	b, tower := newPair(t)
	silent := 2
	b.agent = func(string, int, string) *agentproto.FlowSay {
		if silent--; silent >= 0 {
			return nil
		}
		return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
	}
	f := b.draw(towerWork(onTower()))
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 2 {
		t.Fatalf("a fresh session takes over there: %s at %q with %d sessions", f.State, at(f), len(tower.sessions))
	}
	// Its limit there is reported as such, and another agent takes over.
	b, tower = newPair(t)
	f = b.draw(towerWork(onTower(agentproto.FlowAgent{Agent: agentproto.EngineClaude, Computer: "win-1"})))
	b.link.deliver()
	session := b.sessionOf(b.flow(f.ID), "build")
	tower.wakes = nil
	b.link.far.link.Report("mac-1", agentproto.FlowReport{SessionID: session, Flow: f.ID, Turn: &agentproto.FlowTurnEnd{TurnID: "t1", Status: "failed", Error: "limit", Limited: true}})
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.made[len(b.made)-1].Who.Agent != agentproto.EngineClaude {
		t.Fatalf("the other agent takes over: %s at %q on %+v", f.State, at(f), b.made)
	}
}

func TestATurnThatDoesNotStartElsewhereIsTriedAgain(t *testing.T) {
	b, tower := newPair(t)
	tower.wakeErr = errors.New("the agent is signed out")
	f := b.draw(towerWork(onTower()))
	f = b.playBoth(f.ID)
	if at(f) != "build:"+agentproto.FlowWaitAway || !strings.Contains(waitOf(f, "build"), "signed out") || b.arrived("failed:true") != 1 {
		t.Fatalf("the node says why: %q, %q", at(f), waitOf(f, "build"))
	}
	// Not before a minute has passed.
	if f = b.look(f.ID); b.arrived("wake:true") != 1 {
		t.Fatalf("it was woken again at once")
	}
	tower.mu.Lock()
	tower.wakeErr = nil
	tower.mu.Unlock()
	b.later(wakeAgain)
	if f = b.look(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("it goes on: %s at %q: %s", f.State, at(f), waitOf(f, "build"))
	}
}

func waitOf(f agentproto.Flow, node string) string {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		if v := f.Visits[i]; v.Node == node && v.Wait != nil {
			return v.Wait.Text
		}
	}
	return ""
}

func TestANodeWaitsForItsComputer(t *testing.T) {
	b, tower := newPair(t)
	b.line(false)
	f := b.draw(towerWork(onTower()))
	f = b.playBoth(f.ID)
	if at(f) != "build:"+agentproto.FlowWaitAway || !strings.HasPrefix(waitOf(f, "build"), "Tower ") || len(tower.sessions) != 0 {
		t.Fatalf("the node waits for its computer: %q, %q", at(f), waitOf(f, "build"))
	}
	records := f.LastSeq
	if f = b.look(f.ID); f.LastSeq != records {
		t.Error("looking again writes the same again")
	}
	b.line(true)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("it goes on once the computer is back: %s at %q", f.State, at(f))
	}
}

func TestAComputerThatGoesOffInTheMiddle(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver() // the wake is there, and its turn begins
	b.agent = func(string, int, string) *agentproto.FlowSay {
		b.line(false)
		return nil
	}
	tower.turn()
	b.agent = func(string, int, string) *agentproto.FlowSay {
		return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
	}
	if f = b.look(f.ID); at(f) != "build" {
		t.Fatalf("a short absence says nothing: %q", at(f))
	}
	b.later(awayFor)
	if f = b.look(f.ID); at(f) != "build:"+agentproto.FlowWaitAway || !strings.HasPrefix(waitOf(f, "build"), "Tower ") {
		t.Fatalf("a long one is told: %q", at(f))
	}
	// The end of the turn there arrives when it is back, and the node goes on
	// with the same session.
	b.line(true)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 {
		t.Fatalf("it goes on: %s at %q with %d sessions", f.State, at(f), len(tower.sessions))
	}
}

func TestATurnThatOutlivesTheConnection(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver()
	b.agent = func(string, int, string) *agentproto.FlowSay {
		b.line(false)
		b.later(awayFor)
		b.m.Look(context.Background(), f.ID)
		b.later(awayFor)
		b.m.Look(context.Background(), f.ID)
		if got := b.flow(f.ID); at(got) != "build:"+agentproto.FlowWaitAway {
			t.Errorf("the run says that the computer is away: %q", at(got))
		}
		b.line(true)
		if got := b.flow(f.ID); at(got) != "build" {
			t.Errorf("it works on, so nothing waits: %q", at(got))
		}
		return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
	}
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 || b.arrived("wake:true") != 1 {
		t.Fatalf("the one turn finishes the node: %s at %q, woken %d times", f.State, at(f), b.arrived("wake:true"))
	}
}

func TestAnotherComputerTakesOverAfterAWhile(t *testing.T) {
	t.Run("Kong runs on", func(t *testing.T) { takesOver(t, false) })
	t.Run("Kong restarts meanwhile", func(t *testing.T) { takesOver(t, true) })
}

func takesOver(t *testing.T, restart bool) {
	b, tower := newPair(t)
	fails := 1
	b.commands = func(string) ShellResult {
		if fails--; fails >= 0 {
			return ShellResult{Output: "FAIL"}
		}
		return ShellResult{OK: true}
	}
	// Only computers the node names itself, and only one that is there.
	f := b.draw(towerWork(onTower(agentproto.FlowAgent{Computer: "Attic"}, agentproto.FlowAgent{Computer: "Studio"})))
	b.link.deliver()
	first := b.sessionOf(b.flow(f.ID), "build")
	tower.wakes, tower.sessions[first].Status = nil, "running"
	b.line(false)
	if restart {
		b.restart()
	}
	b.look(f.ID)
	b.later(awayFor - time.Minute)
	if f = b.look(f.ID); len(b.sessions) != 0 {
		t.Fatal("not before half an hour")
	}
	b.later(2 * time.Minute)
	f = b.look(f.ID)
	if f.State != agentproto.FlowOver || len(b.sessions) != 1 || f.Visits[1].Session.Device != "" || way(f) != "start1 build1 check1 build2 check2 end1" {
		t.Fatalf("both rounds are done here: %s at %q by %+v", f.State, at(f), f.Visits[1].Session)
	}
	// The session there is told to stop when it is back.
	b.line(true)
	b.playBoth(f.ID)
	if b.arrived("news "+first+" wake:false stop:true") != 1 || !slices.Contains(tower.stopped, first) {
		t.Errorf("the session there works on: %d stops, stopped %v", b.arrived("stop:true"), tower.stopped)
	}
}

func TestARestartKnowsWhatRunsElsewhere(t *testing.T) {
	t.Run("the computer of the run, while the session works", func(t *testing.T) {
		b, _ := newPair(t)
		f := b.draw(towerWork(onTower()))
		b.link.deliver()
		b.agent = func(string, int, string) *agentproto.FlowSay {
			b.restart()
			return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
		}
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("wake:true") != 1 {
			t.Fatalf("the turn there goes on: %s at %q, woken %d times", f.State, at(f), b.arrived("wake:true"))
		}
	})
	t.Run("the computer of the run, before the wake is sent", func(t *testing.T) {
		b, _ := newPair(t)
		f := b.draw(towerWork(onTower()))
		b.restart()
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("wake:true") != 1 {
			t.Fatalf("the wake is on its way: %s at %q, woken %d times", f.State, at(f), b.arrived("wake:true"))
		}
	})
	t.Run("the computer of the run, after the turn was lost", func(t *testing.T) {
		b, tower := newPair(t)
		f := b.draw(towerWork(onTower()))
		b.link.deliver()
		tower.wakes = nil
		b.line(false)
		b.restart()
		if f = b.look(f.ID); b.arrived("wake:true") != 1 {
			t.Fatal("Kong cannot tell while the computer is away, and wakes nothing")
		}
		b.later(awayFor)
		if f = b.look(f.ID); at(f) != "build:"+agentproto.FlowWaitAway {
			t.Fatalf("a long absence is told: %q", at(f))
		}
		b.line(true)
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("wake:true") != 2 {
			t.Fatalf("it is woken again: %s at %q, %d times", f.State, at(f), b.arrived("wake:true"))
		}
	})
	t.Run("both, and the session cannot be asked", func(t *testing.T) {
		b, tower := newPair(t)
		f := b.draw(towerWork(onTower()))
		b.link.deliver()
		b.mute(true)
		b.restart()
		tower.wakes = nil
		tower.link.Report("mac-1", agentproto.FlowReport{SessionID: b.sessionOf(b.flow(f.ID), "build"), Flow: f.ID, Lost: true})
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("wake:true") != 2 {
			t.Fatalf("its computer says that the turn is lost: %s at %q, woken %d times", f.State, at(f), b.arrived("wake:true"))
		}
	})
	t.Run("the computer of the session", func(t *testing.T) {
		b, tower := newPair(t)
		f := b.draw(towerWork(onTower()))
		b.link.deliver()
		tower.restart()
		var chats []agentproto.Session
		for _, s := range tower.sessions {
			chats = append(chats, *s)
		}
		tower.m.ReportRestart(chats)
		if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("wake:true") != 2 || b.arrived("lost:true") != 1 {
			t.Fatalf("its turn is started again: %s at %q, woken %d times", f.State, at(f), b.arrived("wake:true"))
		}
	})
}

// What a session elsewhere does for a run is all told to the run: which node
// it does, and whether it got somewhere.
func TestASessionElsewhereDoesTheNextNodeToo(t *testing.T) {
	b, tower := newPair(t)
	d := towerWork(onTower())
	d.Nodes[2] = agentproto.FlowNode{ID: "check", Kind: agentproto.FlowNodeAgent, Name: "Notes", Work: "Write the notes.", Who: &agentproto.FlowWorker{Same: "build"}}
	d.Wires = d.Wires[:3]
	b.agent = func(node string, _ int, _ string) *agentproto.FlowSay {
		for id, s := range tower.sessions {
			if s.Schedulers.Flow.Node != node {
				t.Errorf("%s does %s, and its computer has it do %s", id, node, s.Schedulers.Flow.Node)
			}
		}
		return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
	}
	f := b.draw(d)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 {
		t.Fatalf("the run is %s at %q with %d sessions there", f.State, at(f), len(tower.sessions))
	}

	b, tower = newPair(t)
	b.agent = silent
	b.touched = func(string) []string { return []string{"signin.go"} }
	f = b.draw(towerWork(onTower()))
	for range 5 {
		b.link.deliver()
		tower.turn()
	}
	b.link.deliver()
	if v := visitOf(b.flow(f.ID), "build"); v.Nudges != 0 || v.Head != 0 || len(tower.sessions) != 1 {
		t.Fatalf("a session that gets somewhere is only asked to go on: %+v, with %d sessions", v, len(tower.sessions))
	}
}

func TestAPauseReachesTheSessionElsewhere(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver()
	session := b.sessionOf(b.flow(f.ID), "build")
	tower.sessions[session].Status = "running"
	b.do(f.ID, agentproto.FlowDoPause, "", "", "")
	b.link.deliver()
	if !slices.Contains(tower.stopped, session) {
		t.Fatalf("its turn goes on: stopped %v", tower.stopped)
	}
	tower.sessions[session].Status = "idle"
	tower.link.Report("mac-1", agentproto.FlowReport{SessionID: session, Flow: f.ID, Turn: &agentproto.FlowTurnEnd{TurnID: "t1", Status: "interrupted"}})
	if f = b.playBoth(f.ID); f.State != agentproto.FlowPaused {
		t.Fatalf("the run is %s", f.State)
	}
	b.do(f.ID, agentproto.FlowDoResume, "", "", "")
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 {
		t.Fatalf("it goes on with the same session: %s at %q", f.State, at(f))
	}
}

func TestAStopComesBeforeItsWake(t *testing.T) {
	// The wake and the stop arrive together: no turn starts, and the run is
	// told that there is none.
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	session := b.sessionOf(b.flow(f.ID), "build")
	b.do(f.ID, agentproto.FlowDoPause, "", "", "")
	if b.link.deliver(); b.arrived("report "+session+" failed:false lost:true") != 1 || len(tower.wakes) != 0 {
		t.Errorf("the run is told that nothing ran: %v; %d turns are about to begin", b.link.net.seen, len(tower.wakes))
	}
	// The stop comes while the wake is about to ask for its turn.
	ctx, wake := context.Background(), agentproto.FlowNews{SessionID: session, Flow: f.ID, Node: "build", Wake: agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceFlowWake})}
	sess, _, _ := tower.FindSession(session)
	before := tower.m.dropped[session]
	if err := tower.m.TakeNews(ctx, "mac-1", agentproto.FlowNews{SessionID: session, Flow: f.ID, Stop: true}); err != nil {
		t.Fatal(err)
	}
	if tower.m.wakeHere(ctx, "mac-1", sess, wake, before); len(tower.wakes) != 0 {
		t.Error("a stopped session begins a turn")
	}
	// One that is in a turn already gets no second one.
	tower.sessions[session].Status = "running"
	if tower.m.wakeHere(ctx, "mac-1", sess, wake, before+1); len(tower.wakes) != 0 {
		t.Error("a session in a turn is woken")
	}
	tower.sessions[session].Status = "idle"
	if tower.m.wakeHere(ctx, "mac-1", sess, wake, before+1); len(tower.wakes) != 1 {
		t.Error("a session at rest is not woken")
	}
	// A computer that is not the one of the run has nothing to say to it.
	if err := tower.m.TakeNews(ctx, "attic-1", agentproto.FlowNews{SessionID: session, Flow: "f9", Node: "x", Wake: "go"}); err != nil {
		t.Fatal(err)
	}
	if seat := tower.sessions[session].Schedulers.Flow; seat.Flow != f.ID || seat.Home != "mac-1" {
		t.Errorf("another computer took the session: %+v", seat)
	}
}

// A session elsewhere hears when its run needs it no more, so that its computer
// can put it away, and is the run's again when it is woken.
func TestASessionElsewhereIsReleased(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver()
	session := b.sessionOf(b.flow(f.ID), "build")
	if seat := tower.sessions[session].Schedulers.Flow; seat == nil || seat.Over {
		t.Fatalf("its node goes on: %+v", seat)
	}
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver {
		t.Fatalf("the run is %s", f.State)
	}
	b.link.deliver()
	if seat := tower.sessions[session].Schedulers.Flow; seat == nil || !seat.Over || seat.Flow != f.ID || seat.Node != "build" {
		t.Fatalf("after the run: %+v", seat)
	}
	if err := tower.m.TakeNews(context.Background(), "mac-1", agentproto.FlowNews{SessionID: session, Flow: f.ID, Node: "build"}); err != nil {
		t.Fatal(err)
	}
	if seat := tower.sessions[session].Schedulers.Flow; seat.Over {
		t.Fatalf("a session that has a node again is released: %+v", seat)
	}
}

func TestASessionElsewhereThatIsGone(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	first := b.sessionOf(b.flow(f.ID), "build")
	delete(tower.sessions, first)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.arrived("gone:true") != 1 || b.sessionOf(f, "build") == first {
		t.Fatalf("a new session does the node: %s at %q by %s", f.State, at(f), b.sessionOf(f, "build"))
	}
	// One that is archived while the computers are connected.
	b, tower = newPair(t)
	f = b.draw(towerWork(onTower()))
	b.link.deliver()
	tower.wakes = nil
	first = b.sessionOf(b.flow(f.ID), "build")
	b.m.ChatGone(context.Background(), "mac-9", first)
	if got := b.sessionOf(b.flow(f.ID), "build"); got != first {
		t.Fatal("a computer that does not have the session says that it is gone")
	}
	// Its computer goes off right after: the node waits for that one.
	b.line(false)
	b.m.ChatGone(context.Background(), "win-1", first)
	if got := b.flow(f.ID); at(got) != "build:"+agentproto.FlowWaitAway || !strings.HasPrefix(waitOf(got, "build"), "Tower ") {
		t.Fatalf("it waits for its computer: %q, %q", at(got), waitOf(got, "build"))
	}
	b.line(true)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.sessionOf(f, "build") == first {
		t.Fatalf("a new session does the node: %s at %q", f.State, at(f))
	}
}

func TestOnlyItsOwnComputerSpeaksForASession(t *testing.T) {
	b, _ := newPair(t)
	f := b.draw(towerWork(onTower()))
	session := b.sessionOf(b.flow(f.ID), "build")
	ctx, sess := context.Background(), &agentproto.Session{ID: b.sessionOf(b.flow(f.ID), "build")}
	if turn, err := b.m.NodeTurn(ctx, "attic-1", sess); turn != nil || err != nil {
		t.Errorf("another computer gets the brief: %+v, %v", turn, err)
	}
	if turn, err := b.m.NodeTurn(ctx, "win-1", &agentproto.Session{ID: "s9"}); turn != nil || err != nil {
		t.Errorf("a session without a node gets one: %+v, %v", turn, err)
	}
	if err := b.m.TakeReport(ctx, "attic-1", agentproto.FlowReport{SessionID: session, Turn: &agentproto.FlowTurnEnd{Status: "failed", Error: "no"}}); err != nil || at(b.flow(f.ID)) != "build" {
		t.Errorf("another computer reports for it: %v at %q", err, at(b.flow(f.ID)))
	}
	if turn, err := b.m.NodeTurn(ctx, "win-1", sess); err != nil || turn == nil || !strings.Contains(turn.Brief, "Build it.") {
		t.Errorf("its own gets %+v, %v", turn, err)
	}
	// Until the runs are open nothing is taken, so that it comes again.
	m, err := New(b, Options{Flows: b.fl, Now: b.clock, Link: b.link})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.TakeReport(ctx, "win-1", agentproto.FlowReport{SessionID: session, Gone: true}); err == nil {
		t.Error("a report was taken before the runs were open")
	}
	if _, err := m.NodeTurn(ctx, "win-1", sess); err == nil {
		t.Error("a turn was answered before the runs were open")
	}
}

func TestATurnWaitsForTheComputerOfItsRun(t *testing.T) {
	b, tower := newPair(t)
	b.draw(towerWork(onTower()))
	b.link.deliver()
	w := tower.wakes[0]
	sess := agentproto.CloneSession(*tower.sessions[w.session])
	b.line(false)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := tower.m.BeforeTurnStart(ctx, &sess, &agentsvc.TurnPlan{}); !errors.Is(err, agentsvc.ErrPeerOffline) || !strings.Contains(err.Error(), "Studio") {
		t.Errorf("a turn without its run: %v", err)
	}
	// It starts once that computer is back.
	plan := &agentsvc.TurnPlan{}
	time.AfterFunc(50*time.Millisecond, func() { b.line(true) })
	if err := tower.m.BeforeTurnStart(context.Background(), &sess, plan); err != nil || len(plan.UserTurnContext) != 1 || !strings.Contains(plan.UserTurnContext[0], "Build it.") {
		t.Errorf("the run is back: %v, %q", err, plan.UserTurnContext)
	}
	b.link.net.refuse = errors.New("its database is locked")
	if err := tower.m.BeforeTurnStart(context.Background(), &sess, &agentsvc.TurnPlan{}); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Errorf("a run that cannot answer: %v", err)
	}
}

func TestANodeGivenToAnotherComputer(t *testing.T) {
	// From the next round on a fresh session does it there.
	b, tower := newPair(t)
	b.commands = func(string) ShellResult { return ShellResult{Output: "FAIL"} }
	f := b.draw(towerWork(nil))
	b.turn()
	for b.busy(f.ID) {
		time.Sleep(time.Millisecond)
	}
	b.commands = nil
	if f = b.flow(f.ID); at(f) != "build" || f.Visits[len(f.Visits)-1].Session.Device != "" {
		t.Fatalf("the second round is here at first: %q", at(f))
	}
	node, _ := f.Drawing.Node("build")
	node.Who = onTower()
	if _, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: f.ID, Do: agentproto.FlowDoChange, Text: "It needs Windows.", Ops: []agentproto.FlowOp{{Op: agentproto.FlowOpSet, Node: &node}}}); err != nil {
		t.Fatal(err)
	}
	b.do(f.ID, agentproto.FlowDoBack, "build", "", "")
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || len(tower.sessions) != 1 {
		t.Fatalf("the node is done there: %s at %q with %d sessions", f.State, at(f), len(tower.sessions))
	}
}

// give has somebody else do the node build of a run from now on.
func (b *bench) give(id string, who agentproto.FlowAgent) error {
	_, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoGive, Node: "build", Who: &who})
	return err
}

// A node under way moves to another computer and back at one press.
func TestANodeUnderWayIsGivenToAnotherComputer(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(nil))
	here := b.sessionOf(b.flow(f.ID), "build")
	w := b.wakes[0]
	b.wakes = nil
	sess, _, _ := b.FindSession(w.session)
	if err := b.m.BeforeTurnStart(context.Background(), &sess, &agentsvc.TurnPlan{}); err != nil {
		t.Fatal(err)
	}
	if err := b.give(f.ID, agentproto.FlowAgent{Computer: "tower"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(b.stopped, here) {
		t.Fatalf("whoever did it is stopped: %v", b.stopped)
	}
	f = b.playBoth(f.ID)
	node, _ := f.Drawing.Node("build")
	if f.State != agentproto.FlowOver || way(f) != "start1 build1 check1 end1" || len(tower.sessions) != 1 || node.Who.Computer != "win-1" {
		t.Fatalf("it is done there: %s after %s, at %q, by %+v", f.State, way(f), at(f), node.Who)
	}
	if briefs := b.briefs["build"]; !strings.Contains(briefs[len(briefs)-1], "Another session began this node") {
		t.Fatalf("whoever takes it over is told:\n%s", briefs[len(briefs)-1])
	}
}

// A node that waits for a computer that is off is done here at one press, and
// the session there is stopped when its computer is back.
func TestANodeIsTakenFromAComputerThatIsOff(t *testing.T) {
	b, tower := newPair(t)
	f := b.draw(towerWork(onTower()))
	b.link.deliver()
	there := b.sessionOf(b.flow(f.ID), "build")
	tower.wakes, tower.sessions[there].Status = nil, "running"
	b.line(false)
	b.look(f.ID)
	b.later(awayFor)
	if f = b.look(f.ID); at(f) != "build:"+agentproto.FlowWaitAway {
		t.Fatalf("it waits for Tower: %q", at(f))
	}
	if err := b.give(f.ID, agentproto.FlowAgent{Computer: "Cellar"}); !errors.Is(err, flow.ErrRefused) || !strings.Contains(err.Error(), "Cellar") {
		t.Fatalf("a computer nobody has: %v", err)
	}
	if err := b.give(f.ID, agentproto.FlowAgent{Computer: "Studio"}); err != nil {
		t.Fatal(err)
	}
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.sessionOf(f, "build") == there || len(b.sessions) != 1 {
		t.Fatalf("it is done here: %s at %q by %s", f.State, at(f), b.sessionOf(f, "build"))
	}
	b.line(true)
	if b.playBoth(f.ID); !slices.Equal(tower.stopped, []string{there}) {
		t.Fatalf("the session there is not stopped: %v, %v", tower.stopped, b.link.net.seen)
	}
}

// Given away between two rounds, the next one is done by a fresh session. A
// change of the node that names nobody else leaves it to its session.
func TestANodeGivenToAnotherAgent(t *testing.T) {
	b := newBench(t)
	fails := 2
	b.commands = func(string) ShellResult {
		if fails--; fails >= 0 {
			return ShellResult{Output: "FAIL"}
		}
		return ShellResult{OK: true}
	}
	asked := towerWork(&agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Agent: agentproto.EngineCodex, Model: "small"}})
	asked.Wires[3].To = "look"
	asked.Nodes = append(asked.Nodes, agentproto.FlowNode{ID: "look", Kind: agentproto.FlowNodeAsk, Name: "Look", Work: "Once more?"})
	asked.Wires = append(asked.Wires, agentproto.FlowWire{ID: "w5", From: "look", Exit: yes, To: "build"}, agentproto.FlowWire{ID: "w6", From: "look", Exit: agentproto.FlowExitNo, To: "end"})
	f := b.play(b.draw(asked).ID)
	first := b.sessionOf(f, "build")
	if err := b.give(f.ID, agentproto.FlowAgent{Model: "large"}); err != nil {
		t.Fatal(err)
	}
	b.do(f.ID, agentproto.FlowDoAnswer, "look", yes, "")
	if f = b.play(f.ID); at(f) != "look:"+agentproto.FlowWaitUser || b.sessionOf(f, "build") != first {
		t.Fatalf("the same agent goes on: at %q, %s", at(f), b.sessionOf(f, "build"))
	}
	if err := b.give(f.ID, agentproto.FlowAgent{Agent: agentproto.EngineAntigravity}); err != nil {
		t.Fatal(err)
	}
	b.do(f.ID, agentproto.FlowDoAnswer, "look", yes, "")
	if f = b.play(f.ID); f.State != agentproto.FlowOver || b.sessionOf(f, "build") == first {
		t.Fatalf("a session of the other agent does it: %s at %q", f.State, at(f))
	}
	if c, _ := b.chat("build"); c.Who.Agent != agentproto.EngineAntigravity || c.Who.Model != "" {
		t.Fatalf("it is started with %+v", c.Who)
	}
}

func TestAHiveIsLedFromAnotherComputer(t *testing.T) {
	b, tower := newPair(t)
	b.agent = silent
	who := onTower()
	who.Hive = []agentproto.FlowAgent{{Agent: agentproto.EngineClaude}}
	f := b.draw(towerWork(who))
	f = b.playBoth(f.ID)
	if len(b.hives) != 1 || b.hives[0].Lead.Device != "win-1" || tower.sessions[b.hives[0].Lead.SessionID] == nil {
		t.Fatalf("the hive is led by %+v", b.hives)
	}
	b.hive(1, finish("All of it works."))
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || b.hives[0].brought != 1 {
		t.Fatalf("its work comes in: %s at %q", f.State, at(f))
	}
}

// What cannot be looked at says nothing against the work: the node waits and
// is not sent back.
func TestAFactThatCannotBeReadIsWaitedFor(t *testing.T) {
	b, _ := newPair(t)
	b.open, b.total, b.unread = nil, 2, agentsvc.ErrPeerOffline
	d := towerWork(nil)
	d.Nodes[2].Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactItems}}
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Change: "task", Drawing: &d, ProjectID: "p1", Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "win-1", ID: "t1", Title: "Export"},
	})
	if err != nil {
		t.Fatal(err)
	}
	waits := func() string {
		f = b.playBoth(f.ID)
		if at(f) != "check:"+agentproto.FlowWaitFact {
			t.Fatalf("at %q after %s", at(f), way(f))
		}
		return lastVisit(f, "check").Wait.Text
	}
	if got := waits(); got != agentproto.FlowWhyComputer.Text("Tower") {
		t.Fatalf("it waits for: %q", got)
	}
	b.mu.Lock()
	b.unread = errors.New("the database is locked")
	b.mu.Unlock()
	b.m.Look(context.Background(), f.ID)
	if got := waits(); got != agentproto.FlowWhyUnread.Text("Export", "the database is locked") {
		t.Fatalf("it waits for: %q", got)
	}
	b.mu.Lock()
	b.unread = nil
	b.mu.Unlock()
	b.line(true)
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || way(f) != "start1 build1 check1 end1" {
		t.Fatalf("it goes on when it can be read: %s after %s", f.State, way(f))
	}

	b.unread = errors.New("connection reset")
	d = towerWork(nil)
	d.Nodes[2].Holds = []agentproto.FlowCondition{{Kind: agentproto.FlowFactRequest, Request: agentproto.FlowRequestChecks}}
	f = b.draw(d)
	if got := waits(); !strings.HasSuffix(got, "could not be looked at: connection reset") {
		t.Fatalf("it waits for: %q", got)
	}
}

func TestAScriptHasASessionWorkElsewhere(t *testing.T) {
	node := code(`const r = await kong.agent("Look at it.", {computer: "Tower"}); return {text: r.done + " " + (r.why || "") + " " + r.text}`,
		agentproto.FlowGrants{Sessions: []string{"Tower"}})
	b, tower := newPair(t)
	f := b.draw(glued(node))
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || lastVisit(f, "glue").Text != "true  Done." || len(tower.sessions) != 1 {
		t.Fatalf("a session there does it: %s at %q, %q, %d sessions", f.State, at(f), lastVisit(f, "glue").Text, len(tower.sessions))
	}

	// A script hears at once of a computer that is off when it asks.
	b, _ = newPair(t)
	b.line(false)
	f = b.draw(glued(node))
	if f = b.playBoth(f.ID); f.State != agentproto.FlowOver || !strings.HasPrefix(lastVisit(f, "glue").Text, "false away Tower") {
		t.Fatalf("the script hears it: %s at %q, %q", f.State, at(f), lastVisit(f, "glue").Text)
	}

	// Of one that goes off later it hears after half an hour, and the session
	// is told to stop.
	b, tower = newPair(t)
	f = b.draw(glued(node))
	for len(tower.wakes) == 0 {
		b.link.deliver()
		time.Sleep(time.Millisecond)
	}
	b.line(false)
	b.m.Look(context.Background(), f.ID)
	time.Sleep(20 * time.Millisecond)
	if f = b.flow(f.ID); f.State == agentproto.FlowOver {
		t.Fatal("not at once")
	}
	b.later(awayFor)
	for deadline := time.Now().Add(5 * time.Second); f.State != agentproto.FlowOver && time.Now().Before(deadline); f = b.flow(f.ID) {
		b.m.Look(context.Background(), f.ID)
		time.Sleep(time.Millisecond)
	}
	if !strings.HasPrefix(lastVisit(f, "glue").Text, "false away Tower") {
		t.Fatalf("the script hears it later: %s, %q", f.State, lastVisit(f, "glue").Text)
	}
	b.line(true)
	if b.playBoth(f.ID); len(tower.wakes) != 0 || b.arrived("stop:true") != 1 {
		t.Errorf("the session there still works for it: %d wakes, %d stops", len(tower.wakes), b.arrived("stop:true"))
	}
}
