//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/kongproto"
)

// flowPlaces is a computer, the Mac, with two others: the Studio, which is
// connected as long as on says so, and the Cabin, which is off.
type flowPlaces struct {
	*Service
	engine *beginner

	mu    sync.Mutex
	on    bool
	chats []agentproto.Session
	calls func(device, method string, in, out any) error
	turns func(device string, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error)
	// tools and starts say why the others refuse a tool and a node's chat.
	tools, starts error
	asked         agentproto.FlowChatStart
}

func newFlowPlaces(t *testing.T) *flowPlaces {
	t.Helper()
	p := &flowPlaces{Service: newPropService(t, Options{StateDir: t.TempDir()}), on: true}
	p.engine = &beginner{mod: p.Flows()}
	p.SetFlowEngine(p.engine)
	p.connect()
	return p
}

func (p *flowPlaces) connect() {
	p.SetBotDevices(func() []BotDevice { return []BotDevice{{HostID: "mac", Name: "Mac", Online: true, Self: true}} })
	p.SetSessionDirectory(SessionDirectory{
		Self: "mac",
		Computers: func() []SessionComputer {
			p.mu.Lock()
			defer p.mu.Unlock()
			return []SessionComputer{
				{HostID: "studio", Name: "Studio", Online: p.on, Sessions: slices.Clone(p.chats), Projects: []agentproto.Project{{ID: "there", Name: "Site"}}},
				{HostID: "cabin", Name: "Cabin"},
			}
		},
		AgentAPI: func(_ context.Context, device, method string, in, out any) error {
			if p.calls == nil {
				return ErrPeerOffline
			}
			return p.calls(device, method, in, out)
		},
		Call: func(context.Context, string, agentproto.SessionToolInput) (json.RawMessage, error) {
			return json.RawMessage(`{}`), p.tools
		},
		FlowStart: func(_ context.Context, _ string, in agentproto.FlowChatStart) (agentproto.Session, error) {
			p.asked = in
			return agentproto.Session{}, p.starts
		},
		OwnerTurn: func(_ context.Context, device string, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error) {
			return p.turns(device, in)
		},
	})
}

func (p *flowPlaces) set(on bool, chats ...agentproto.Session) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.on, p.chats = on, chats
}

func (p *flowPlaces) chat(t *testing.T, projectID, title string) agentproto.Session {
	t.Helper()
	sess, _, err := p.CreateSession(projectID, title, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func (p *flowPlaces) project(t *testing.T, name string) agentproto.Project {
	t.Helper()
	proj, _, err := p.AddProject(name, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return proj
}

func (p *flowPlaces) call(in flowToolInput, caller *agentproto.Session) flowCall {
	return flowCall{Service: p.Service, ctx: context.Background(), in: in, caller: caller, engine: p.engine}
}

// Agents call the user's computers by their names, everywhere a node can name
// one, and a drawing keeps their IDs. An agent that reads it sees the names.
func TestAgentsNameComputersAsTheUserDoes(t *testing.T) {
	p := newFlowPlaces(t)
	node := func(id string) agentproto.FlowNode {
		at := func(name string) agentproto.FlowAgent { return agentproto.FlowAgent{Agent: "codex", Computer: name} }
		return agentproto.FlowNode{ID: id, Who: &agentproto.FlowWorker{
			FlowAgent: at("studio"), Others: []agentproto.FlowAgent{at("Cabin"), {Agent: "pi"}}, Hive: []agentproto.FlowAgent{at("Mac"), at("STUDIO")},
		}}
	}
	drawing := func() *agentproto.FlowDrawing {
		each := agentproto.FlowNode{ID: "each", Body: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{node("inside")}}}
		return &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{node("build"), {ID: "end"}, each}}
	}
	names := func(n agentproto.FlowNode) string {
		var out []string
		_ = eachAgent(&n, func(a *agentproto.FlowAgent) error { out = append(out, a.Computer); return nil })
		return strings.Join(out, " ")
	}

	op := node("build")
	in := flowToolInput{Who: &agentproto.FlowAgent{Computer: "Studio"}, Drawing: drawing(), Ops: []agentproto.FlowOp{{Op: "remove", ID: "x"}, {Op: "add", Node: &op}}}
	c := p.call(in, nil)
	if err := c.computersByID(); err != nil {
		t.Fatal(err)
	}
	const ids = "studio cabin  mac studio"
	if in.Who.Computer != "studio" {
		t.Errorf("who is on %q", in.Who.Computer)
	}
	for what, n := range map[string]agentproto.FlowNode{"an op": op, "the drawing": in.Drawing.Nodes[0], "the inside of an Each": in.Drawing.Nodes[2]} {
		if got := names(n); got != ids {
			t.Errorf("%s names %q, want %q", what, got, ids)
		}
	}
	c.computersByName(*in.Drawing)
	if got := names(in.Drawing.Nodes[2]); got != "Studio Cabin  Mac Studio" {
		t.Errorf("an agent reads %q", got)
	}

	wrong := agentproto.FlowNode{ID: "x", Who: &agentproto.FlowWorker{Hive: []agentproto.FlowAgent{{Computer: "Attic"}}}}
	for what, in := range map[string]flowToolInput{
		"who":     {Who: &agentproto.FlowAgent{Computer: "Attic"}},
		"an op":   {Ops: []agentproto.FlowOp{{Op: "add", Node: &wrong}}},
		"a node":  {Drawing: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{wrong}}},
		"an Each": {Drawing: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: "each", Body: &agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{wrong}}}}}},
	} {
		if err := p.call(in, nil).computersByID(); err == nil || !strings.Contains(err.Error(), `"Attic"`) {
			t.Errorf("a computer nobody has, in %s: %v", what, err)
		}
	}
}

// A chat here keeps the last word of its runs on other computers, also over a
// restart, and is woken for each thing they have to say, once.
func TestAChatKnowsItsRunsElsewhere(t *testing.T) {
	p := newFlowPlaces(t)
	chat := p.chat(t, p.project(t, "Kong").ID, "Export")
	woken := make(chan string, 10)
	p.sched.flows.mu.Lock()
	p.sched.flows.wakeChat = func(_ context.Context, sessionID, prompt string) error {
		woken <- sessionID + "\n" + prompt
		return nil
	}
	p.sched.flows.mu.Unlock()
	wakes := func(when string, want int) {
		t.Helper()
		for i := range want {
			select {
			case <-woken:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: %d wakes, want %d", when, i, want)
			}
		}
		select {
		case got := <-woken:
			t.Fatalf("%s: one wake too many: %s", when, got)
		case <-time.After(40 * time.Millisecond):
		}
	}
	hear := func(id, state string, news bool, owner agentproto.FlowOwner) {
		t.Helper()
		sum := agentproto.FlowSummary{ID: id, Name: "Development", State: state, UpdatedAtMs: 5, Owner: owner}
		if state == agentproto.FlowWaiting {
			sum.Asks = "Is the plan good?"
		}
		if err := p.applyFlowStands(context.Background(), "studio", agentproto.FlowStands{Flow: sum, News: news}); err != nil {
			t.Fatal(err)
		}
	}
	mine := agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, Device: "mac", ID: chat.ID}

	hear("run-1", agentproto.FlowRunning, false, mine)
	wakes("at work", 0)
	hear("run-1", agentproto.FlowWaiting, true, mine)
	hear("run-1", agentproto.FlowWaiting, true, mine)
	wakes("the same question twice", 1)
	hear("run-1", agentproto.FlowWaiting, false, mine)
	hear("run-1", agentproto.FlowRunning, false, mine)
	hear("run-1", agentproto.FlowWaiting, false, mine)
	wakes("what is no news", 0)
	hear("run-1", agentproto.FlowRunning, false, mine)
	hear("run-1", agentproto.FlowWaiting, true, mine)
	wakes("asked anew", 1)

	for _, nobody := range []agentproto.FlowOwner{{Kind: agentproto.FlowOwnerChat, ID: "gone"}, {Kind: agentproto.FlowOwnerBot, ID: "gone"}, {Kind: agentproto.FlowOwnerTask, ID: chat.ID}} {
		hear("run-of-nobody", agentproto.FlowWaiting, true, nobody)
		if _, ok := p.followedFlow("run-of-nobody"); ok {
			t.Errorf("a run of %+v is kept", nobody)
		}
	}
	wakes("runs of nobody here", 0)

	kept := func(when string, want bool) {
		t.Helper()
		n, ok := p.followedFlow("run-1")
		if ok != want || ok && (n.Flow.Home != "studio" || n.Flow.Asks != "Is the plan good?" || n.News || n.Flow.Owner.Device != "") {
			t.Errorf("%s: %v %+v", when, ok, n)
		}
		if got := len(p.flowsOf(agentproto.FlowOwnerChat, chat.ID)); got != map[bool]int{true: 1}[want] {
			t.Errorf("%s: the chat has %d runs", when, got)
		}
	}
	restart := func() {
		t.Helper()
		if err := p.readFollowedFlows(); err != nil {
			t.Fatal(err)
		}
	}
	kept("now", true)
	restart()
	kept("after a restart", true)
	if err := p.applyFlowStands(context.Background(), "studio", agentproto.FlowStands{Flow: agentproto.FlowSummary{ID: "run-1", EndedAtMs: -1, Owner: mine}}); err != nil {
		t.Fatal(err)
	}
	kept("removed", false)
	restart()
	kept("removed, after a restart", false)
}

// The computer of a run tells that of its Bot how the run stands: with each
// change, once, with what its nodes found when the Bot has to hear of it, and
// as it stands by then.
func TestTheComputerOfABotHearsHowItsRunStands(t *testing.T) {
	p := newFlowPlaces(t)
	p.set(false)
	mod := p.Flows()
	begun, err := mod.Start("start", agentproto.IssueAuthor{Kind: agentproto.IssueByBot, ID: "bot-1", Device: "studio"}, nil, agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, Device: "studio", ID: "bot-1"}, Name: "Export",
		Template: flow.BuiltInDevelopment, Drawing: must(mod.Whole(flow.BuiltInDevelopment, 0)).Drawing,
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &botFlowEnv{engine: p.engine}
	// notes are what waits for the Studio, once as many as want are there.
	notes := func(when string, want int) []agentproto.FlowStands {
		t.Helper()
		var out []agentproto.FlowStands
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
			rows, err := p.db.ListPeerNotes("studio", 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) >= want || time.Now().After(end) {
				time.Sleep(30 * time.Millisecond)
				if rows, _ = p.db.ListPeerNotes("studio", 100); len(rows) != want {
					t.Fatalf("%s: %d notes, want %d", when, len(rows), want)
				}
				for _, r := range rows {
					var n agentproto.FlowStands
					if err := json.Unmarshal([]byte(r.BodyJSON), &n); err != nil || r.Kind != agentproto.PeerNoteFlowStands {
						t.Fatalf("a note of kind %s: %v", r.Kind, err)
					}
					out = append(out, n)
				}
				return out
			}
		}
	}
	first := notes("begun", 1)[0]
	if first.Flow.ID != begun.ID || first.News || first.Digest != "" {
		t.Errorf("the start: %+v", first)
	}
	env.kong(t, begun.ID, begunRecord(), enterRecord("plan", 1))
	notes("at the plan", 2)
	env.kong(t, begun.ID, workRecord("plan", "One file, one button.", nil))
	notes("the plan is ready, and the run stands as before", 2)
	env.kong(t, begun.ID, leaveRecord("plan", agentproto.FlowExitOK), enterRecord("agree", 1), waitRecord("agree", "Is the plan good to build?"))
	asks := notes("it asks", 3)[2]
	if !asks.News || asks.Node != "agree" || len(asks.Answers) == 0 || !strings.Contains(asks.Digest, "One file, one button.") {
		t.Errorf("the question: %+v", asks)
	}
	// By the time a word of the past is told, the run has gone on.
	past := asks.Flow
	past.State = agentproto.FlowPaused
	if n := p.flowStands(past, false); n.Node != "" || n.Answers != nil || n.Digest != "" {
		t.Errorf("a run that has gone on still asks: %+v", n)
	}
	env.kong(t, begun.ID, endRecord("Merged"))
	notes("over", 4)
	if err := mod.Remove(begun.ID); err != nil {
		t.Fatal(err)
	}
	if last := notes("removed", 5)[4]; last.Flow.EndedAtMs != -1 {
		t.Errorf("the last word: %+v", last.Flow)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A wake for a chat on another computer that has not arrived yet counts as
// work, whether that computer is there or not.
func TestAWakeOnItsWayCountsAsWork(t *testing.T) {
	p := newFlowPlaces(t)
	link := p.FlowLink()
	works := func(when, id string, works, known bool) {
		t.Helper()
		if w, k := link.Works("studio", id); w != works || k != known {
			t.Errorf("%s: works %v known %v, want %v %v", when, w, k, works, known)
		}
	}
	idle := agentproto.Session{ID: "chat-1"}
	works("a chat nobody has", "chat-1", false, false)
	p.set(true, idle)
	works("idle", "chat-1", false, true)
	p.set(false, idle)
	works("out of reach", "chat-1", false, false)
	link.News("studio", agentproto.FlowNews{SessionID: "chat-1"})
	link.News("studio", agentproto.FlowNews{SessionID: "chat-2", Wake: "Go on."})
	works("news without a wake", "chat-1", false, false)
	works("a wake for another", "chat-2", true, true)
	link.News("studio", agentproto.FlowNews{SessionID: "chat-1", Wake: "Go on."})
	works("a wake on its way", "chat-1", true, true)
	p.set(true, idle)
	works("a wake on its way, and connected", "chat-1", true, true)
}

// The run hears how the last turn ended before it is asked for its part of the
// next one.
func TestARunHearsOfATurnBeforeTheNext(t *testing.T) {
	p := newFlowPlaces(t)
	var mu sync.Mutex
	var heard []string
	p.SetPeerNoteDeliverer(func(_ context.Context, _ string, notes []agentproto.PeerNote) (int64, error) {
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		for _, n := range notes {
			heard = append(heard, n.Kind)
		}
		return notes[len(notes)-1].Seq, nil
	})
	p.turns = func(device string, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error) {
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(heard, []string{agentproto.PeerNoteFlowReport}) || device != "studio" || in.Flow != "run-1" || in.Device != "mac" {
			t.Errorf("asked %s for run %s by %s when it had heard %v", device, in.Flow, in.Device, heard)
		}
		return agentproto.OwnerTurnOutput{Flow: &agentproto.FlowTurn{Brief: "Build it."}}, nil
	}
	chat := agentproto.Session{ID: "chat-1"}
	chat.Schedulers.Flow = &agentproto.FlowSeat{Home: "studio", Flow: "run-1", Node: "build"}
	p.FlowLink().Report("studio", agentproto.FlowReport{SessionID: "chat-1", Flow: "run-1", Turn: &agentproto.FlowTurnEnd{TurnID: "t1", Status: "completed"}})
	if turn, err := p.FlowLink().Turn(context.Background(), "studio", chat); err != nil || turn == nil || turn.Brief != "Build it." {
		t.Errorf("the part of the run: %+v, %v", turn, err)
	}
}

// restarted is an engine that writes down which chats lost their turns.
type restarted struct {
	FlowEngine
	chats []string
}

func (r *restarted) ReportRestart(chats []agentproto.Session) {
	for _, c := range chats {
		r.chats = append(r.chats, c.Title)
	}
}

// After a restart the runs on other computers hear of the chats that wait for a
// turn: not of those of runs here, and not of those that were put away.
func TestRunsElsewhereHearOfARestart(t *testing.T) {
	p := newFlowPlaces(t)
	proj := p.project(t, "Kong")
	now := time.Now().UnixMilli()
	for title, change := range map[string]func(*agentproto.Session){
		"an ordinary one": func(*agentproto.Session) {},
		"of a run here":   func(s *agentproto.Session) { s.Schedulers.Flow = &agentproto.FlowSeat{Flow: "run-0"} },
		"of a run there":  func(s *agentproto.Session) { s.Schedulers.Flow = &agentproto.FlowSeat{Home: "studio", Flow: "run-1"} },
		"archived": func(s *agentproto.Session) {
			s.Schedulers.Flow, s.ArchivedAt = &agentproto.FlowSeat{Home: "studio", Flow: "run-1"}, &now
		},
		"settled": func(s *agentproto.Session) {
			s.Schedulers.Flow, s.SettledAt = &agentproto.FlowSeat{Home: "studio", Flow: "run-1"}, &now
		},
	} {
		if _, _, err := p.store.UpdateSession(p.chat(t, proj.ID, title).ID, change); err != nil {
			t.Fatal(err)
		}
	}
	engine := &restarted{}
	p.SetFlowEngine(engine)
	p.TellFlowsOfRestart()
	if !slices.Equal(engine.chats, []string{"of a run there"}) {
		t.Errorf("told of %q", engine.chats)
	}

	far := func(host string, schedulers agentproto.SessionSchedulers) bool {
		return ownerElsewhere(agentproto.Session{ProjectHost: host, Schedulers: schedulers})
	}
	there, here := &agentproto.FlowSeat{Home: "studio"}, &agentproto.FlowSeat{}
	if !far("studio", agentproto.SessionSchedulers{Flow: there}) || far("studio", agentproto.SessionSchedulers{Flow: here}) || far("", agentproto.SessionSchedulers{Flow: there}) || far("studio", agentproto.SessionSchedulers{}) {
		t.Error("whose run is on another computer is not told apart")
	}
}

// A run starts on the computer of its project: the one that is named, else the
// chat's, else the task's. A computer that is named has the run without a
// project when neither is there.
func TestWhereARunStarts(t *testing.T) {
	p := newFlowPlaces(t)
	here := p.project(t, "Kong").ID
	chatHere := p.chat(t, here, "Here")
	chatThere := agentproto.Session{ID: "far", ProjectID: "there", ProjectHost: "studio", RuntimeMode: agentproto.RuntimeModeReadOnly}
	bots := agentproto.Session{ID: "bots"}
	taskThere := &agentproto.Issue{Project: &agentproto.IssueProject{ID: "there", Device: "studio"}}
	for _, tc := range []struct {
		what              string
		chat              *agentproto.Session
		project, computer string
		task              *agentproto.Issue
		at, in, refused   string
	}{
		{what: "a chat here", chat: &chatHere, in: here},
		{what: "a chat here, with a task of another project", chat: &chatHere, task: taskThere, in: here},
		{what: "a chat here that names this computer", chat: &chatHere, computer: "Mac", in: here},
		{what: "a chat here that names another", chat: &chatHere, computer: "Studio", at: "studio"},
		{what: "a chat here that names the computer of its task", chat: &chatHere, computer: "Studio", task: taskThere, at: "studio", in: "there"},
		{what: "a chat with a project there", chat: &chatThere, at: "studio", in: "there"},
		{what: "a chat with a project there that names it", chat: &chatThere, computer: "Studio", at: "studio", in: "there"},
		{what: "a chat with a project there that names this one", chat: &chatThere, computer: "Mac"},
		{what: "a chat without a project", chat: &bots, task: taskThere, at: "studio", in: "there"},
		{what: "a chat without a project that names another computer", chat: &bots, task: taskThere, computer: "Cabin", at: "cabin"},
		{what: "a project that is named", chat: &chatHere, project: "there", at: "studio", in: "there"},
		{what: "a project and its computer", chat: &chatHere, project: "there", computer: "Studio", at: "studio", in: "there"},
		{what: "a project and another computer", chat: &chatHere, project: "there", computer: "Cabin", refused: "the project is on Studio"},
		{what: "a computer nobody has", chat: &chatHere, computer: "Attic", refused: `"Attic"`},
		{what: "the user, without a chat"},
	} {
		begin := agentproto.FlowBegin{ProjectID: tc.project, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat}}
		if tc.chat != nil {
			begin.From = tc.chat.ID
		}
		at, err := p.call(flowToolInput{Computer: tc.computer}, tc.chat).startsOn(&begin, tc.task)
		if tc.refused != "" {
			if err == nil || !strings.Contains(err.Error(), tc.refused) {
				t.Errorf("%s: %v, want %q", tc.what, err, tc.refused)
			}
			continue
		}
		if err != nil || at != tc.at || begin.ProjectID != tc.in {
			t.Errorf("%s: at %q in %q, %v, want %q %q", tc.what, at, begin.ProjectID, err, tc.at, tc.in)
		}
		// A chat whose project is not there says nothing about the work.
		if from := tc.chat != nil && (at == "" || at == tc.chat.ProjectHost); (begin.From != "") != from {
			t.Errorf("%s: the run starts from the folder of %q", tc.what, begin.From)
		}
		if want := map[bool]string{true: "mac"}[at != ""]; begin.Owner.Device != want {
			t.Errorf("%s: the owner is on %q", tc.what, begin.Owner.Device)
		}
	}
}

// A call that came from another computer never goes on to a third one, and one
// without a name is about the run of the chat that is not over.
func TestWhereAFlowCallGoes(t *testing.T) {
	p := newFlowPlaces(t)
	chat := p.chat(t, p.project(t, "Kong").ID, "Export")
	hear := func(id, state string, at int64) {
		t.Helper()
		if err := p.applyFlowStands(context.Background(), "studio", agentproto.FlowStands{Flow: agentproto.FlowSummary{
			ID: id, State: state, UpdatedAtMs: at, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	goes := func(what string, c flowCall, want string) {
		t.Helper()
		if at, err := c.elsewhere(); err != nil || at != want {
			t.Errorf("%s goes to %q, %v, want %q", what, at, err, want)
		}
	}
	goes("a chat without a run", p.call(flowToolInput{Action: "read"}, &chat), "")
	hear("old", agentproto.FlowRunning, 1)
	hear("new", agentproto.FlowOver, 2)
	goes("its own run", p.call(flowToolInput{Action: "read"}, &chat), "studio")
	if sum, ok := p.call(flowToolInput{}, &chat).ownFlow(); !ok || sum.ID != "old" {
		t.Errorf("its run is %q, not the one that is not over", sum.ID)
	}
	hear("old", agentproto.FlowOver, 3)
	hear("new", agentproto.FlowOver, 4)
	if sum, ok := p.call(flowToolInput{}, &chat).ownFlow(); !ok || sum.ID != "new" {
		t.Errorf("its last run is %q", sum.ID)
	}
	goes("a run by its ID", p.call(flowToolInput{Action: "pause", Run: "old"}, nil), "studio")
	goes("a run here", p.call(flowToolInput{Action: "pause", Run: "x"}, &chat), "")
	goes("a Workflow", p.call(flowToolInput{Action: "read", Workflow: "x"}, &chat), "")
	goes("a guide", p.call(flowToolInput{Action: "guide"}, &chat), "")
	goes("a search", p.call(flowToolInput{Action: "find"}, &chat), "")
	goes("a start", p.call(flowToolInput{Action: "start", Computer: "Studio"}, &chat), "")
	goes("a computer that is named", p.call(flowToolInput{Action: "find", Computer: "Studio"}, &chat), "studio")
	from := p.call(flowToolInput{Action: "find", Computer: "Studio"}, &chat)
	from.ctx = WithCallerElsewhere(from.ctx, agentproto.SessionCaller{Device: "cabin", Session: &chat})
	goes("a call from another computer", from, "")
}

// A run starts from the folder its chat works in, also when that chat lives on
// another computer, and from the project's own folder otherwise.
func TestTheFolderARunStartsFrom(t *testing.T) {
	p := newFlowPlaces(t)
	proj, other := p.project(t, "Kong"), p.project(t, "Site")
	own := t.TempDir()
	if _, err := p.store.putLoan("far", func(l *agentproto.LentWorkspace) {
		l.ChatHost, l.ProjectID, l.WorktreePath = "studio", proj.ID, own
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ what, project, from, want string }{
		{"the user", proj.ID, "", proj.RootPath},
		{"a chat there with a folder of its own here", proj.ID, "far", own},
		{"the same chat, for another project", other.ID, "far", other.RootPath},
	} {
		if _, dir, err := p.FlowFolder(tc.project, tc.from); err != nil || dir != tc.want {
			t.Errorf("%s: %q, %v, want %q", tc.what, dir, err, tc.want)
		}
	}
}

// A run for a task is to reach what the task is called, unless the call says
// it in other words. One for the task of its chat belongs to the chat and counts
// for the task; one for another task belongs to that one.
func TestWhatARunForATaskIsToReach(t *testing.T) {
	p := newFlowPlaces(t)
	made, err := p.Issues().Create("made", agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, agentproto.IssueOpen{Title: "The app closes after signing in"})
	if err != nil {
		t.Fatal(err)
	}
	chat := p.chat(t, p.project(t, "Kong").ID, "Here")
	chat.Issue = &agentproto.IssueBinding{IssueRef: agentproto.IssueRef{Device: "mac", ID: made.ID, Title: "An older title"}}
	for given, want := range map[string]string{"": made.Title, "Only on a phone": "Only on a phone"} {
		begin := agentproto.FlowBegin{Wanted: given}
		task, err := p.call(flowToolInput{}, &chat).startsFor(&begin)
		if err != nil || task == nil || begin.Wanted != want || begin.From != chat.ID {
			t.Errorf("wanted %q: %+v, %v", given, begin, err)
		}
		if o := begin.Owner; o.Kind != agentproto.FlowOwnerChat || o.ID != chat.ID || o.Task != (agentproto.IssueRef{Device: "mac", ID: made.ID, Title: made.Title}) {
			t.Errorf("it belongs to %+v", o)
		}
	}
	other, err := p.Issues().Create("other", agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, agentproto.IssueOpen{Title: "The list jumps"})
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[agentproto.IssueRef]agentproto.FlowOwner{
		made.Ref():  {Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title, Task: agentproto.IssueRef{Device: "mac", ID: made.ID, Title: made.Title}},
		other.Ref(): {Kind: agentproto.FlowOwnerTask, Device: "mac", ID: other.ID, Title: other.Title},
	} {
		var begin agentproto.FlowBegin
		name := p.issueNameOf(ref)
		if _, err := p.call(flowToolInput{Task: name}, &chat).startsFor(&begin); err != nil || begin.Owner.Kind != want.Kind || begin.Owner.ID != want.ID || begin.Owner.Task.ID != want.Task.ID {
			t.Errorf("for the task %q it belongs to %+v, %v", name, begin.Owner, err)
		}
	}
}

// The boxes of a task are read where the task is. A computer that does not
// answer is not the same as a task that is not there.
func TestTheBoxesOfATaskElsewhere(t *testing.T) {
	p := newFlowPlaces(t)
	run := agentproto.Flow{Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "studio", ID: "task-1"}}
	if _, _, err := p.FlowItems(context.Background(), run); !errors.Is(err, ErrPeerOffline) {
		t.Errorf("out of reach: %v", err)
	}
	p.calls = func(_, _ string, _, _ any) error { return errors.New("the connection broke") }
	if _, _, err := p.FlowItems(context.Background(), run); !errors.Is(err, ErrPeerOffline) {
		t.Errorf("no answer: %v", err)
	}
	p.calls = func(_, _ string, _, _ any) error {
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "there is no such task")
	}
	if _, _, err := p.FlowItems(context.Background(), run); err == nil || errors.Is(err, ErrPeerOffline) {
		t.Errorf("a task that is not there: %v", err)
	}
	p.calls = func(device, method string, _, out any) error {
		if device != "studio" || method != "agent.issue.get" {
			t.Errorf("asked %s for %s", device, method)
		}
		out.(*agentproto.IssueOutput).Issue.Description = "- [x] One\n- [ ] Two\n- [ ] Three"
		return nil
	}
	if open, total, err := p.FlowItems(context.Background(), run); err != nil || total != 3 || !slices.Equal(open, []string{"Two", "Three"}) {
		t.Errorf("%q of %d, %v", open, total, err)
	}
}

// What a node runs on when it names no agent: what the chats of its project
// used last, then what the computer of the run would take, then Codex, then
// whatever there is.
func TestTheAgentOfANodeThatNamesNone(t *testing.T) {
	p := newFlowPlaces(t)
	proj, other := p.project(t, "Kong"), p.project(t, "Site")
	chat := func(projectID, engine string, change func(*agentproto.Session)) agentproto.Session {
		t.Helper()
		sel := agentproto.NewUserSelectionProfile(engine, "model-of-"+engine, "high", "")
		sess, _, err := p.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{ProjectID: projectID, Title: engine, UserSelection: &sel})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // each was used later than the one before
		if sess, _, err = p.store.UpdateSession(sess.ID, change); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	as := func(*agentproto.Session) {}
	own := chat(proj.ID, agentproto.EngineFake, as)
	chat(proj.ID, agentproto.EnginePi, as)
	chat(proj.ID, agentproto.EngineGrok, func(s *agentproto.Session) { s.Lineage.Kind = agentproto.LineageKindFlowNode })
	chat(proj.ID, agentproto.EngineGrok, func(s *agentproto.Session) { s.BotID = "bot-1" })
	chat(other.ID, agentproto.EngineGrok, as)

	runs := func(what, under string, who agentproto.FlowAgent, want string) {
		t.Helper()
		sel, err := p.flowAgent(context.Background(), proj.ID, under, who, agentproto.FlowAgent{})
		if got := agentproto.EngineForProfile(sel) + " " + sel.Model + " " + sel.Effort; err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", what, got, err, want)
		}
	}
	runs("the chat it was started from", own.ID, agentproto.FlowAgent{}, "fake model-of-fake high")
	runs("the project's last chat", "", agentproto.FlowAgent{}, "pi model-of-pi high")
	runs("only another effort", own.ID, agentproto.FlowAgent{Effort: "low"}, "fake model-of-fake low")

	like := agentproto.FlowAgent{Agent: agentproto.EnginePi, Model: "m", Effort: "low"}
	for _, tc := range []struct {
		agents []string
		like   agentproto.FlowAgent
		want   string
	}{
		{[]string{agentproto.EngineCodex, agentproto.EnginePi}, like, "pi m"},
		{[]string{agentproto.EngineGrok, agentproto.EngineCodex}, like, "codex "},
		{[]string{agentproto.EngineGrok, agentproto.EngineCodex}, agentproto.FlowAgent{}, "codex "},
		{[]string{agentproto.EngineGrok, agentproto.EngineCursor}, like, "grok "},
	} {
		sel := agentAmong(tc.agents, tc.like)
		if got := agentproto.EngineForProfile(sel) + " " + sel.Model; got != tc.want {
			t.Errorf("of %v, like %q: %q, want %q", tc.agents, tc.like.Agent, got, tc.want)
		}
	}
}

// shelf has the Studio answer with one Workflow of its own, one that comes with
// Kong, and one run.
func (p *flowPlaces) shelf(t *testing.T) {
	t.Helper()
	draw := agentproto.FlowDrawing{Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart}}}
	own := agentproto.FlowTemplate{ID: "own", Name: "Sweep", Version: 3}
	p.calls = func(device, method string, in, out any) error {
		switch out := out.(type) {
		case *agentproto.FlowShelfOutput:
			out.Templates = []agentproto.FlowTemplate{own, {ID: flow.BuiltInSmallFix, Name: "Small fix", BuiltIn: true}}
		case *agentproto.FlowListOutput:
			out.Flows = []agentproto.FlowSummary{{ID: "run-1", Name: "Sweeping", State: agentproto.FlowRunning, UpdatedAtMs: 1}}
		case *agentproto.FlowTemplateOutput:
			if ask := in.(agentproto.FlowTemplateGetInput); ask.ID != "own" || !ask.Whole {
				t.Errorf("asked for %+v", ask)
			}
			out.Template = own
			out.Template.Drawing = draw
		default:
			t.Errorf("asked %s for %s", device, method)
		}
		return nil
	}
}

// An agent finds the Workflows and runs of every computer, each with its
// computer, and hears which one did not answer. What comes with Kong is on all
// of them and named once.
func TestFindLooksOnEveryComputer(t *testing.T) {
	p := newFlowPlaces(t)
	p.shelf(t)
	raw, err := p.HandleFlowToolMCP(context.Background(), "", json.RawMessage(`{"action":"find"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Workflows []struct{ Name, Computer string }
		Runs      []struct{ Run, Computer string }
		Silent    []string `json:"computers_not_answered"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	places := map[string][]string{}
	for _, w := range got.Workflows {
		places[w.Name] = append(places[w.Name], w.Computer)
	}
	if !slices.Equal(places["Sweep"], []string{"Studio"}) || !slices.Equal(places["Small fix"], []string{""}) {
		t.Errorf("the Workflows are on %v", places)
	}
	if len(got.Runs) != 1 || got.Runs[0].Computer != "Studio" || !slices.Equal(got.Silent, []string{"Cabin"}) {
		t.Errorf("the runs %+v, no answer from %q", got.Runs, got.Silent)
	}
}

// A Workflow goes along whole to a computer that does not have it, and only
// its ID to one that does.
func TestAWorkflowGoesWhereItIsMissing(t *testing.T) {
	p := newFlowPlaces(t)
	p.shelf(t)
	for _, tc := range []struct{ to, name, home string }{
		{"studio", "Sweep", ""}, {"studio", "small fix", ""}, {"", "small fix", ""}, {"cabin", "small fix", ""}, {"", "Sweep", "studio"}, {"cabin", "Sweep", "studio"},
	} {
		var begin agentproto.FlowBegin
		if _, _, err := p.call(flowToolInput{}, nil).workflowFor(tc.to, tc.name, &begin); err != nil || begin.Template == "" {
			t.Errorf("%s for %q: %+v, %v", tc.name, tc.to, begin, err)
		}
		if whole := begin.Drawing != nil; whole != (tc.home != "") || begin.TemplateHome != tc.home {
			t.Errorf("%s for %q comes from %q, whole %v", tc.name, tc.to, begin.TemplateHome, whole)
		}
	}
	// Of two with one name it is the one of the computer the run is on, else
	// the one here.
	mine, err := p.Flows().SaveTemplate(agentproto.FlowTemplate{Name: "Sweep", Drawing: must(p.Flows().Whole(flow.BuiltInSmallFix, 0)).Drawing}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ to, id, home string }{{"studio", "own", ""}, {"", mine.ID, ""}, {"cabin", mine.ID, "mac"}} {
		var begin agentproto.FlowBegin
		if _, _, err := p.call(flowToolInput{}, nil).workflowFor(tc.to, "Sweep", &begin); err != nil || begin.Template != tc.id || begin.TemplateHome != tc.home {
			t.Errorf("one of two for %q: %+v, %v", tc.to, begin, err)
		}
	}
	if _, _, err := p.call(flowToolInput{}, nil).workflowFor("", "Mend", &agentproto.FlowBegin{}); !errors.Is(err, errNoWorkflow) || !strings.Contains(err.Error(), "Cabin did not answer") {
		t.Errorf("one that nobody has: %v", err)
	}
}

// A computer whose Kong is too old or that is off is named in words the user
// can act on.
func TestWhyAnotherComputerRefuses(t *testing.T) {
	p := newFlowPlaces(t)
	old := "the Kong on Studio has to be updated first"
	for _, tc := range []struct {
		err         error
		tool, start string
	}{
		{kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "no such method"), old, old},
		{kongproto.NewAPIError(kongproto.ErrCodeUnsupportedByPeer, 501, "not supported"), old, old},
		{ErrPeerOffline, "Studio, which is offline", "Studio is offline"},
		{errors.New("no disk space"), "Studio: no disk space", "no disk space"},
	} {
		p.tools, p.starts = tc.err, tc.err
		if _, err := p.HandleFlowToolMCP(context.Background(), "", json.RawMessage(`{"action":"pause","run":"run-1","computer":"Studio"}`)); err == nil || !strings.Contains(err.Error(), tc.tool) {
			t.Errorf("the tool says %v, want %q", err, tc.tool)
		}
		if _, err := p.startFlowChatOn(context.Background(), "studio", agentproto.FlowChatStart{}); err == nil || err.Error() != tc.start {
			t.Errorf("the node says %v, want %q", err, tc.start)
		}
	}
}

// What a node's chat comes from is on this computer, unless it says otherwise:
// the computer that makes the chat has to know where to look.
func TestWhereTheChatOfANodeComesFrom(t *testing.T) {
	p := newFlowPlaces(t)
	p.starts = errors.New("enough")
	for _, tc := range []struct{ in, want agentproto.FlowChatStart }{
		{agentproto.FlowChatStart{}, agentproto.FlowChatStart{Host: "mac"}},
		{
			agentproto.FlowChatStart{SpawnedBy: agentproto.SessionRef{SessionID: "chat"}, BotID: "bot"},
			agentproto.FlowChatStart{SpawnedBy: agentproto.SessionRef{SessionID: "chat", Device: "mac"}, BotID: "bot", BotHost: "mac", Host: "mac"},
		},
		{
			agentproto.FlowChatStart{SpawnedBy: agentproto.SessionRef{SessionID: "chat", Device: "cabin"}, BotID: "bot", BotHost: "studio"},
			agentproto.FlowChatStart{SpawnedBy: agentproto.SessionRef{SessionID: "chat", Device: "cabin"}, BotID: "bot", BotHost: "studio", Host: "mac"},
		},
	} {
		_, _ = p.startFlowChatOn(context.Background(), "studio", tc.in)
		if !reflect.DeepEqual(p.asked, tc.want) {
			t.Errorf("asked for %+v, want %+v", p.asked, tc.want)
		}
	}
}

// A Bot's run on another computer has its nodes done here, where the Bot is:
// their chats belong to the Bot's chat, and run on the Bot's agent. The Bot
// knows how the run stands.
func TestTheNodesOfABotsRunElsewhere(t *testing.T) {
	env := newBotFlowEnv(t)
	env.svc.SetSessionDirectory(SessionDirectory{Self: "mac", Computers: func() []SessionComputer {
		return []SessionComputer{{HostID: "studio", Name: "Studio", Online: true}}
	}})
	lender := &folderLender{branch: "main"}
	env.svc.SetAttachedWorkspaceHooks(AttachedWorkspaceHooks{
		MountPath:   func(_, sessionID, name string) string { return filepath.Join("/mounts", sessionID, name) },
		Borrow:      lender.borrow,
		FolderThere: func(string, string) bool { return false },
		GiveBack:    func(string) {},
		ProjectOn: func(context.Context, string, string) (agentproto.Project, error) {
			return agentproto.NewProjectReference(agentproto.Project{ID: "there", Name: "Site", RootPath: "/site"}, "studio", ""), nil
		},
	})
	sess, err := env.svc.StartFlowChat(context.Background(), agentproto.FlowChatStart{
		ProjectID: "there", Host: "studio", Title: "Build", BotID: env.bot.ID, BotHost: "mac", Flow: "run-1", Node: "build",
	})
	if err != nil {
		t.Fatal(err)
	}
	bots, _, _ := env.svc.store.FindSession(env.bot.ChatSessionID)
	if l := sess.Lineage; l.Kind != agentproto.LineageKindFlowNode || l.SpawnedBySessionID != bots.ID || l.SpawnedByDevice != "" || sess.BotHost != "" {
		t.Errorf("the chat comes from %+v", l)
	}
	if got, want := agentproto.EngineForProfile(sess.EffectiveUserSelection()), agentproto.EngineForProfile(bots.EffectiveUserSelection()); got != want {
		t.Errorf("it runs on %q, the Bot on %q", got, want)
	}
	if seat := sess.Schedulers.Flow; seat == nil || seat.Home != "studio" || seat.Flow != "run-1" || seat.Node != "build" {
		t.Errorf("its seat: %+v", seat)
	}

	if err := env.svc.applyFlowStands(context.Background(), "studio", agentproto.FlowStands{Flow: agentproto.FlowSummary{
		ID: "run-1", Name: "Export", State: agentproto.FlowRunning, UpdatedAtMs: 5, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, Device: "mac", ID: env.bot.ID},
	}}); err != nil {
		t.Fatal(err)
	}
	if lines := env.svc.botFlowLines(env.bot.ID); len(lines) != 1 || !strings.Contains(lines[0], `"Export" (run-1) on Studio: at work`) {
		t.Errorf("the Bot's desk says %q", lines)
	}
}
