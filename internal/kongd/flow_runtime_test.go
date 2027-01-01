//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

// flowBench is one computer with a Git project and an agent whose turns the
// test ends itself, so it can be the agent of a node.
type flowBench struct {
	t         *testing.T
	ctx       context.Context
	hs        *homeServer
	repo      string
	projectID string
	// seen is how many turns of the agent the test has taken up.
	seen int
}

func newFlowBench(t *testing.T, before ...func(*homeServer)) *flowBench {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.txt"), []byte("project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.com"},
		{"add", "."},
		{"commit", "-q", "-m", "first"},
	} {
		runGitTest(t, repo, args...)
	}
	b := &flowBench{t: t, ctx: ctx, repo: repo, hs: startHomeServer(t, ctx, shortDir(t), t.TempDir(), before...)}
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, ctx, b.hs.rpc, "agent.project.add", map[string]any{"name": "Game", "root_path": repo}, &added)
	b.projectID = added.Project.ID
	return b
}

// flowAnswer is what the flow tool answers, as far as the tests read it.
type flowAnswer struct {
	Run    string   `json:"run"`
	State  string   `json:"state"`
	At     []string `json:"at"`
	Asks   string   `json:"asks"`
	Path   string   `json:"path"`
	Folder string   `json:"folder"`
	Branch string   `json:"branch"`
	Ended  string   `json:"ended"`
	Note   string   `json:"note"`
	raw    string
}

// tool uses the flow tool as a chat does, or as the user without one.
func (b *flowBench) tool(sessionID string, args map[string]any) (flowAnswer, error) {
	b.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		b.t.Fatal(err)
	}
	reply, err := b.hs.rpc.CallRaw(b.ctx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: agentproto.CtrlMCPToolFlow, SessionID: sessionID, Args: raw})
	if err != nil {
		return flowAnswer{}, err
	}
	var res agentproto.CapabilityInvokeResult
	if json.Unmarshal(reply, &res) == nil && len(res.Result) > 0 {
		reply = res.Result
	}
	out := flowAnswer{raw: string(reply)}
	return out, json.Unmarshal(reply, &out)
}

func (b *flowBench) must(sessionID string, args map[string]any) flowAnswer {
	b.t.Helper()
	out, err := b.tool(sessionID, args)
	if err != nil {
		b.t.Fatalf("flow %v: %v", args, err)
	}
	return out
}

func (b *flowBench) refused(sessionID, why string, args map[string]any) {
	b.t.Helper()
	if out, err := b.tool(sessionID, args); err == nil || !strings.Contains(err.Error(), why) {
		b.t.Fatalf("flow %v answers %s, %v; want a refusal that says %q", args, out.raw, err, why)
	}
}

// listen is a second client of the server; what it hears of runs comes on the
// channel.
func (b *flowBench) listen() <-chan agentproto.FlowSummary {
	b.t.Helper()
	cfg := linkedTestConfig(daemonctl.Config{DisableMCPHTTP: true, StateDir: b.hs.dir, SocketPath: filepath.Join(b.hs.dir, "s.sock")})
	cfg.Endpoint = "unix://" + cfg.SocketPath
	heard := make(chan agentproto.FlowSummary, 256)
	cli, _, err := kongrpc.Connect(b.ctx, kongrpc.ClientOptions{
		Config: cfg, ClientLabel: "ui", AutoStart: false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			var sum agentproto.FlowSummary
			if ev.Type != "agent_flow_changed" || json.Unmarshal(ev.Data, &sum) != nil {
				return
			}
			select {
			case heard <- sum:
			default:
			}
		},
	})
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { cli.Close(context.Background()) })
	return heard
}

// run is the run as its computer has it.
func (b *flowBench) run(id string) agentproto.Flow {
	b.t.Helper()
	f, err := b.hs.agent.Flows().Flow(id)
	if err != nil {
		b.t.Fatal(err)
	}
	return f
}

// turns is how many turns the agent was given so far.
func (b *flowBench) turns() int {
	b.hs.engine.mu.Lock()
	defer b.hs.engine.mu.Unlock()
	return len(b.hs.engine.turns)
}

// working waits until the run stands at a node in a round and its session
// was given a new turn, and returns that session.
func (b *flowBench) working(id, node string, round int) string {
	b.t.Helper()
	sessionID := ""
	deadline := time.Now().Add(30 * time.Second)
	for {
		for _, v := range b.run(id).Visits {
			if v.Node == node && v.Round == round && v.LeftMs == 0 && !v.Off && v.Session != nil {
				sessionID = v.Session.SessionID
			}
		}
		if sessionID != "" && b.hs.agent.HasActiveTurn(sessionID) && b.turns() > b.seen {
			b.seen = b.turns()
			return sessionID
		}
		if time.Now().After(deadline) {
			f := b.run(id)
			story, _ := json.Marshal(f.Visits)
			b.t.Fatalf("timed out waiting for %s to be worked on in round %d: state %s, asks %q, why %q\n%s", node, round, f.State, f.Asks, f.Why, story)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// toldTo is what a chat's agent was given, turn by turn.
func (b *flowBench) toldTo(sessionID string) []string {
	b.hs.engine.mu.Lock()
	defer b.hs.engine.mu.Unlock()
	var prompts []string
	for _, req := range b.hs.engine.turns {
		if req.SessionID == sessionID {
			prompts = append(prompts, req.Prompt)
		}
	}
	return prompts
}

// lastTurn is what the agent got with its latest turn.
func (b *flowBench) lastTurn() (prompt, context string) {
	return b.lastTurnOf("")
}

// lastTurnOf is what a chat's agent got with its latest turn, "" for the
// latest turn of any.
func (b *flowBench) lastTurnOf(sessionID string) (prompt, context string) {
	b.hs.engine.mu.Lock()
	defer b.hs.engine.mu.Unlock()
	for i := len(b.hs.engine.turns) - 1; i >= 0; i-- {
		req := b.hs.engine.turns[i]
		if sessionID != "" && req.SessionID != sessionID {
			continue
		}
		// An agent without instructions of its own gets the context appended.
		return req.Prompt, strings.Join(append(append([]string{}, req.UserTurnContext...), req.AppendContext...), "\n")
	}
	b.t.Fatalf("the agent got no turn for %q", sessionID)
	return "", ""
}

// TestAWorkflowRunsOnThisComputer takes Small fix from the person's word to
// its end on a whole server: the run gets a worktree of its own, an ordinary
// chat does the node and says when it is done, Kong judges by the files, goes
// back when nothing changed, asks the person, and never touches their own
// checkout (docs/specs/workflows.md 6, 9).
func TestAWorkflowRunsOnThisComputer(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "The title has a typo. Run the small fix workflow on it.", "skip_translation": true}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)
	b.seen = b.turns()

	// An agent starts a run only in the person's words.
	start := map[string]any{"action": "start", "workflow": "Small fix", "wanted": "Fix the typo in the title."}
	b.refused(chat.ID, "only the person can", start)
	start["said"] = "Run the small fix workflow"
	started := b.must(chat.ID, start)
	if started.Run == "" || !strings.Contains(started.Note, "Do not do its nodes yourself") {
		t.Fatalf("started: %s", started.raw)
	}
	f := b.run(started.Run)
	if !f.Worktree || !strings.HasPrefix(f.Branch, "kong/wf-") || f.Folder == b.repo {
		t.Fatalf("the run works in %q on %q, worktree %v", f.Folder, f.Branch, f.Worktree)
	}
	if _, err := os.Stat(filepath.Join(f.Folder, "main.txt")); err != nil {
		t.Fatalf("the run's folder has no checkout: %v", err)
	}
	if f.Owner.Kind != agentproto.FlowOwnerChat || f.Owner.ID != chat.ID || f.Template != flow.BuiltInSmallFix {
		t.Fatalf("owner %+v, template %s", f.Owner, f.Template)
	}
	if leases := flowLeases(b.hs.agent, b.hs.agent.Worktrees()); len(leases) != 1 {
		t.Fatalf("the worktree of a run that is not over is kept from the sweep: %v", leases)
	}

	// An ordinary chat does the node, in the run's folder, and is told what
	// the node is.
	builder := b.working(f.ID, "build", 1)
	sess, _, ok := b.hs.agent.FindSession(builder)
	if !ok || sess.Lineage.Kind != agentproto.LineageKindFlowNode || sess.WorktreePath != f.Folder || sess.Title != "Small fix · Build" {
		t.Fatalf("the node's chat: %+v", sess)
	}
	// It stands under the chat the run belongs to.
	if owner, ok := sess.FlowOwner(); sess.Lineage.SpawnedBySessionID != chat.ID || agentproto.OwnerOf(&sess) != (agentproto.SessionOwner{Kind: agentproto.OwnerSession, ID: chat.ID}) || ok {
		t.Fatalf("the node's chat stands under %q and may own a run as %+v", sess.Lineage.SpawnedBySessionID, owner)
	}
	if sess.Schedulers.Flow == nil || sess.Schedulers.Flow.Flow != f.ID || sess.EffectiveUserSelectionEngine() != agentproto.EngineFake {
		t.Fatalf("the node's chat sits at %+v on %s", sess.Schedulers.Flow, sess.EffectiveUserSelectionEngine())
	}
	prompt, brief := b.lastTurn()
	if !agentproto.IsSystemEventPrompt(prompt) {
		t.Fatalf("the node's chat was not woken by Kong: %q", prompt)
	}
	for _, want := range []string{"Small fix", "Build", "Fix the typo in the title.", "Make the change."} {
		if !strings.Contains(brief, want) {
			t.Fatalf("the brief lacks %q:\n%s\nprompt: %s", want, brief, prompt)
		}
	}

	// The chat the run belongs to moves it only in the person's words, and
	// only the node's chat says that the node is done.
	b.refused(chat.ID, "only the person can", map[string]any{"action": "pause"})
	if _, err := b.tool(chat.ID, map[string]any{"action": "done", "text": "Done."}); err == nil {
		t.Fatal("a chat that does no node said done")
	}
	b.refused(builder, "does a node of the run", map[string]any{"action": "end", "said": "Run the small fix workflow"})
	b.refused(builder, "nodes start no runs", map[string]any{"action": "start", "workflow": "Small fix", "said": "x"})

	// It says done though nothing changed: Kong looks at the files and sends
	// it back with what it found.
	if note := b.must(builder, map[string]any{"action": "done", "text": "Fixed the typo.", "short": "The title is right."}).Note; !strings.Contains(note, "End your turn") {
		t.Fatalf("told: %q", note)
	}
	b.hs.engine.endHeldTurn("completed")
	if again := b.working(f.ID, "build", 2); again != builder {
		t.Fatalf("going back reached %s, not the session that built it (%s)", again, builder)
	}
	if _, brief = b.lastTurn(); !strings.Contains(brief, "Something was changed") {
		t.Fatalf("the second round is not told what did not hold:\n%s", brief)
	}

	// Now it changes a file. The check holds and the person is asked.
	if err := os.WriteFile(filepath.Join(f.Folder, "title.txt"), []byte("Title\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.must(builder, map[string]any{"action": "done", "text": "Fixed the typo in title.txt.", "short": "The title is right."})
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the person to be asked", func() bool { return b.run(f.ID).State == agentproto.FlowWaiting })
	// The chat the run belongs to is told that the run asks, so that its
	// agent can say so to the person.
	var told agentproto.SystemEventEnvelope
	eventually(t, "the chat to hear that the run asks", func() bool {
		for _, prompt := range b.toldTo(chat.ID) {
			if ev, ok := agentproto.ParseSystemEventPrompt(prompt); ok && ev.Kind == agentproto.TurnItemSourceFlowWake {
				told = ev
				return true
			}
		}
		return false
	})
	if told.Title != "Small fix" || told.Detail != "You accept" || told.Ref != f.ID || !strings.Contains(told.Body, "Is this what you wanted?") || !strings.Contains(told.Body, "Do not answer for them") {
		t.Fatalf("the chat was told %+v", told)
	}
	b.seen = b.turns()
	read := b.must(chat.ID, map[string]any{"action": "read"})
	if read.Run != f.ID || read.Asks != "Is this what you wanted?" || !strings.HasPrefix(read.Path, "start1 build1 check1 build2 check2 accept1") {
		t.Fatalf("read by the chat it belongs to: %s", read.raw)
	}
	b.refused(chat.ID, "only the person can", map[string]any{"action": "answer", "node": "accept", "exit": "ok"})

	// The person says yes, to the merge too. The session that built it merges.
	b.must("", map[string]any{"action": "answer", "run": f.ID, "node": "You accept", "exit": "ok", "yes": []string{"merge"}})
	if merger := b.working(f.ID, "merge", 1); merger != builder {
		t.Fatalf("the merge is done by %s, not by the session that built it", merger)
	}
	b.must(builder, map[string]any{"action": "done", "text": "Merged."})
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the run to end", func() bool { return b.run(f.ID).State == agentproto.FlowOver })
	if done := b.run(f.ID); done.EndedHow != agentproto.FlowEnded {
		t.Fatalf("ended %q", done.EndedHow)
	}
	if leases := flowLeases(b.hs.agent, b.hs.agent.Worktrees()); len(leases) != 0 {
		t.Fatalf("a run that is over still holds its worktree from the sweep: %v", leases)
	}

	// The person's own checkout never changed.
	if _, err := os.Stat(filepath.Join(b.repo, "title.txt")); err == nil {
		t.Fatal("the run wrote into the person's own checkout")
	}
	if out := runGitTest(t, b.repo, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("the person's checkout changed:\n%s", out)
	}
	found := b.must("", map[string]any{"action": "find", "over": true})
	if !strings.Contains(found.raw, f.ID) || !strings.Contains(found.raw, flow.BuiltInDevelopment) {
		t.Fatalf("find: %s", found.raw)
	}

	// The drawing of the run is kept as a Workflow of the person's own, and
	// taken away again: by the person, or by a chat with their words for it.
	// What comes with Kong stays.
	kept := b.must("", map[string]any{"action": "save_template", "run": f.ID, "name": "My small fix"})
	if !strings.Contains(kept.raw, `"My small fix"`) {
		t.Fatalf("save_template: %s", kept.raw)
	}
	if found := b.must("", map[string]any{"action": "find"}); !strings.Contains(found.raw, "My small fix") {
		t.Fatalf("the kept Workflow is not found: %s", found.raw)
	}
	// Every keeping is a version. An earlier one is read as it was, and is
	// brought back as the next version.
	renamed := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Over"}},
		Wires: []agentproto.FlowWire{{ID: "w", From: "start", Exit: agentproto.FlowExitOK, To: "end"}},
	}
	if second := b.must("", map[string]any{"action": "save_template", "workflow": "My small fix", "drawing": renamed, "text": "Left the work out."}); !strings.Contains(second.raw, `"version":2`) {
		t.Fatalf("the second version: %s", second.raw)
	}
	now := b.must("", map[string]any{"action": "read", "workflow": "My small fix"})
	if !strings.Contains(now.raw, `"version":2`) || !strings.Contains(now.raw, `"versions":[{"version":2,"changed":"Left the work out."`) || !strings.Contains(now.raw, `{"version":1,`) ||
		strings.Contains(now.raw, `"newest"`) || !strings.Contains(now.raw, `"name":"Over"`) {
		t.Fatalf("read of the newest version: %s", now.raw)
	}
	was := b.must("", map[string]any{"action": "read", "workflow": "My small fix", "version": 1})
	if !strings.Contains(was.raw, `"version":1,"newest":2`) || strings.Contains(was.raw, `"name":"Over"`) || !strings.Contains(was.raw, `"id":"build"`) {
		t.Fatalf("read of the first version: %s", was.raw)
	}
	b.refused("", "no version 9", map[string]any{"action": "read", "workflow": "My small fix", "version": 9})
	back := b.must("", map[string]any{"action": "save_template", "workflow": "My small fix", "version": 1})
	if !strings.Contains(back.raw, `"version":3`) {
		t.Fatalf("bringing the first version back: %s", back.raw)
	}
	if third := b.must("", map[string]any{"action": "read", "workflow": "My small fix"}); !strings.Contains(third.raw, `"versions":[{"version":3,"changed":"Brought back version 1."`) || !strings.Contains(third.raw, `"id":"build"`) {
		t.Fatalf("after the first version came back: %s", third.raw)
	}
	// One of Kong's has one version and lists none.
	if kongs := b.must("", map[string]any{"action": "read", "workflow": "Small fix"}); strings.Contains(kongs.raw, `"versions"`) {
		t.Fatalf("a Workflow of Kong lists versions: %s", kongs.raw)
	}
	b.refused(chat.ID, "", map[string]any{"action": "delete_template", "workflow": "My small fix"})
	b.refused(builder, "does a node of a run", map[string]any{"action": "delete_template", "workflow": "My small fix", "said": "x"})
	b.refused("", "comes with Kong", map[string]any{"action": "delete_template", "workflow": "Small fix"})
	if gone := b.must("", map[string]any{"action": "delete_template", "workflow": "My small fix"}); !strings.Contains(gone.raw, `"deleted"`) {
		t.Fatalf("delete_template: %s", gone.raw)
	}
	if found := b.must("", map[string]any{"action": "find"}); strings.Contains(found.raw, "My small fix") {
		t.Fatalf("the deleted Workflow is still found: %s", found.raw)
	}
	b.refused("", "no Workflow", map[string]any{"action": "delete_template", "workflow": "My small fix"})
}

// TestTheAppRunsAndRemovesAWorkflow covers the app's own calls: the user
// starts a run of a drawing, Kong runs its command in the run's folder with
// no session and no model, clients hear of every change, and removing the run
// takes its snapshots and its unused folder along while its branch stays.
func TestTheAppRunsAndRemovesAWorkflow(t *testing.T) {
	b := newFlowBench(t)
	events := b.listen()
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{
				{Kind: agentproto.FlowFactCommand, Command: "test -f main.txt && git rev-parse --abbrev-ref HEAD > branch.txt"},
			}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "End"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "check"},
			{ID: "w2", From: "check", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "begin-1", Drawing: &drawing, Name: "Only a check", ProjectID: b.projectID,
	}, &begun)
	id := begun.Flow.ID
	eventually(t, "the run to end", func() bool { return b.run(id).State == agentproto.FlowOver })
	f := b.run(id)
	if f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("ended %q: %+v", f.EndedHow, f.Visits)
	}
	// The command ran in the run's own folder, on the run's branch.
	wrote, err := os.ReadFile(filepath.Join(f.Folder, "branch.txt"))
	if err != nil || strings.TrimSpace(string(wrote)) != f.Branch {
		t.Fatalf("the command wrote %q, %v; the run's branch is %s", wrote, err, f.Branch)
	}
	if _, err := os.Stat(filepath.Join(b.repo, "branch.txt")); err == nil {
		t.Fatal("the command ran in the person's own checkout")
	}

	// The same start sent again is the same run.
	var again agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{Change: "begin-1", Drawing: &drawing, Name: "Only a check", ProjectID: b.projectID}, &again)
	var list agentproto.FlowListOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.list", nil, &list)
	if again.Flow.ID != id || len(list.Flows) != 1 {
		t.Fatalf("the same change made %s beside %s; %d runs", again.Flow.ID, id, len(list.Flows))
	}
	var got agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.get", agentproto.FlowGetInput{ID: id}, &got)
	var records agentproto.FlowRecordsOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.records", agentproto.FlowRecordsInput{ID: id}, &records)
	if got.Flow.Name != "Only a check" || len(records.Records) == 0 || records.Records[0].Kind != agentproto.FlowRecordStart {
		t.Fatalf("get %q, %d records", got.Flow.Name, len(records.Records))
	}
	var shelf agentproto.FlowShelfOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.shelf", nil, &shelf)
	if len(shelf.Templates) < 5 {
		t.Fatalf("the Workflows that come with Kong: %d", len(shelf.Templates))
	}

	// Clients heard that it changed, and how it ended.
	for heard, deadline := false, time.After(10*time.Second); !heard; {
		select {
		case sum := <-events:
			heard = sum.ID == id && sum.State == agentproto.FlowOver
		case <-deadline:
			t.Fatal("no client heard that the run ended")
		}
	}

	// While it is kept, its snapshots are named in the repository.
	if refs := runGitTest(t, b.repo, "for-each-ref", "--format=%(refname)", "refs/kong/flows/"); !strings.Contains(refs, "/start") {
		t.Fatalf("snapshots kept: %q", refs)
	}
	// It left work that is not committed, so removing it keeps the folder.
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.remove", agentproto.FlowGetInput{ID: id}, nil)
	if refs := runGitTest(t, b.repo, "for-each-ref", "--format=%(refname)", "refs/kong/flows/"); strings.TrimSpace(refs) != "" {
		t.Fatalf("snapshots of a removed run are still named: %q", refs)
	}
	if _, err := os.Stat(filepath.Join(f.Folder, "branch.txt")); err != nil {
		t.Fatalf("removing the run deleted work that was not committed: %v", err)
	}
	if _, err := b.hs.agent.Flows().Flow(id); err == nil {
		t.Fatal("the run is still there")
	}

	// A run that left nothing behind takes its folder along; its branch stays.
	drawing.Nodes[1].Holds[0].Command = "test -f main.txt"
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{Change: "begin-2", Drawing: &drawing, Name: "Clean", ProjectID: b.projectID}, &begun)
	clean := begun.Flow
	eventually(t, "the second run to end", func() bool { return b.run(clean.ID).State == agentproto.FlowOver })
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.remove", agentproto.FlowGetInput{ID: clean.ID}, nil)
	if _, err := os.Stat(clean.Folder); err == nil {
		t.Fatalf("the unused folder of a removed run is still there: %s", clean.Folder)
	}
	if out := runGitTest(t, b.repo, "branch", "--list", clean.Branch); !strings.Contains(out, clean.Branch) {
		t.Fatalf("the run's branch is gone: %q", out)
	}
	// A run that is not over cannot be removed.
	drawing.Nodes[1].Holds[0].Command = "sleep 30"
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{Change: "begin-3", Drawing: &drawing, Name: "Slow", ProjectID: b.projectID}, &begun)
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.remove", agentproto.FlowGetInput{ID: begun.Flow.ID}); err == nil {
		t.Fatal("a run that still runs was removed")
	}
	// Ending it stops the command it runs.
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: begun.Flow.ID, Change: "end-3", Do: agentproto.FlowDoEnd}, &got)
	if got.Flow.State != agentproto.FlowOver || got.Flow.EndedHow != agentproto.FlowStopped {
		t.Fatalf("ended by hand: %s %s", got.Flow.State, got.Flow.EndedHow)
	}
}

// Where a project has no Git a run works in the project's folder without being
// asked to. Where Git is there and a worktree cannot be made it does not start:
// it would work among the files of the user.
func TestARunWithoutAWorktree(t *testing.T) {
	b := newFlowBench(t)
	plain, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.project.add", map[string]any{"name": "Notes", "root_path": plain}, &added)
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "touch here.txt"}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "End"},
		},
		Wires: []agentproto.FlowWire{{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "check"}, {ID: "w2", From: "check", Exit: agentproto.FlowExitOK, To: "end"}},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{Change: "plain", Drawing: &drawing, Name: "Notes", ProjectID: added.Project.ID}, &begun)
	eventually(t, "the run to end", func() bool { return b.run(begun.Flow.ID).State == agentproto.FlowOver })
	if f := b.run(begun.Flow.ID); f.Worktree || f.Folder != plain || f.EndedHow != agentproto.FlowEnded {
		t.Fatalf("the run worked in %q, a worktree: %v, and ended %q", f.Folder, f.Worktree, f.EndedHow)
	}
	if _, err := os.Stat(filepath.Join(plain, "here.txt")); err != nil {
		t.Fatal(err)
	}

	// With a branch of this name there can be none called kong/something.
	runGitTest(t, b.repo, "branch", "kong")
	err = b.hs.rpc.Call(b.ctx, "agent.flow.begin", agentproto.FlowBegin{
		Change: "broken", Drawing: &drawing, Name: "Game", ProjectID: b.projectID,
	}, &begun)
	if err == nil || !strings.Contains(err.Error(), "cannot have a folder of its own") {
		t.Fatalf("a run without its worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.repo, "here.txt")); err == nil {
		t.Fatal("it worked among the files of the user")
	}
}

// TestAScriptNodeRunsOnThisComputer takes a Script node through a whole
// server: its command runs in the run's own folder and its file lands there,
// it asks the user with answers of its own, its message reaches the chat the
// run belongs to, and a session it starts does a piece of work and hands the
// result back (docs/specs/workflows.md 3.6).
func TestAScriptNodeRunsOnThisComputer(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "Ship it.", "skip_translation": true}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)

	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "ship", Kind: agentproto.FlowNodeScript, Name: "Ship", Exits: []agentproto.FlowExit{{ID: "later", Name: "Later"}}, Script: &agentproto.FlowScript{
				Words: "Note the branch, ask when to ship, then have the notes written.",
				Code: `
					const head = await kong.run("git rev-parse --abbrev-ref HEAD");
					await kong.files.write("notes/branch.txt", head.output);
					const when = await kong.ask("Ship " + flow.wanted + "?", [{ id: "now", name: "Now" }, { id: "wait", name: "Tomorrow" }]);
					if (when.answer !== "now") return { exit: "later", text: "Not today." };
					await kong.tell("Shipping now.");
					const notes = await kong.agent({ work: "Write the release notes.", name: "Notes" });
					return { text: notes.text, results: { notes: notes.results.file, said: when.text } };
				`,
				Grants: agentproto.FlowGrants{Commands: []string{"git rev-parse *"}, Files: true, Tell: true, Sessions: []string{"this"}},
			}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Shipped"},
			{ID: "later", Kind: agentproto.FlowNodeEnd, Name: "Put off"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "ship"},
			{ID: "w2", From: "ship", Exit: agentproto.FlowExitOK, To: "end"},
			{ID: "w3", From: "ship", Exit: "later", To: "later"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "ship-1", Drawing: &drawing, Name: "Release", Wanted: "1.4.2", From: chat.ID,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title},
	}, &begun)
	id := begun.Flow.ID
	visit := func() agentproto.FlowVisit {
		t.Helper()
		for _, v := range b.run(id).Visits {
			if v.Node == "ship" {
				return v
			}
		}
		return agentproto.FlowVisit{}
	}
	// told is what Kong woke the chat with about the run, newest last.
	told := func(detail string) (agentproto.SystemEventEnvelope, bool) {
		prompts := b.toldTo(chat.ID)
		for i := len(prompts) - 1; i >= 0; i-- {
			if ev, ok := agentproto.ParseSystemEventPrompt(prompts[i]); ok && ev.Kind == agentproto.TurnItemSourceFlowWake && ev.Ref == id && ev.Detail == detail {
				return ev, true
			}
		}
		return agentproto.SystemEventEnvelope{}, false
	}

	// The script ran its command in the run's own folder, wrote its file
	// there, and asks with the answers it named.
	eventually(t, "the script to ask", func() bool { return b.run(id).State == agentproto.FlowWaiting })
	f := b.run(id)
	if !f.Worktree || f.Folder == b.repo || f.Asks != "Ship 1.4.2?" {
		t.Fatalf("the run works in %q (worktree %v) and asks %q", f.Folder, f.Worktree, f.Asks)
	}
	if wrote, err := os.ReadFile(filepath.Join(f.Folder, "notes", "branch.txt")); err != nil || strings.TrimSpace(string(wrote)) != f.Branch {
		t.Fatalf("the script wrote %q, %v; the run's branch is %s", wrote, err, f.Branch)
	}
	if _, err := os.Stat(filepath.Join(b.repo, "notes")); err == nil {
		t.Fatal("the script wrote into the person's own checkout")
	}
	v := visit()
	if v.Wait == nil || v.Wait.Step != 3 || len(v.Wait.Answers) != 2 || v.Wait.Answers[1].ID != "wait" || v.Wait.Answers[1].Name != "Tomorrow" {
		t.Fatalf("the node waits on %+v", v.Wait)
	}
	if len(v.Steps) != 3 || v.Steps[0].Call != "run" || !strings.Contains(v.Steps[0].Result, f.Branch) || v.Steps[1].Call != "files.write" || v.Steps[2].Done != 0 {
		t.Fatalf("the steps so far: %+v", v.Steps)
	}
	// The chat the run belongs to hears that it asks, with the answers.
	var asked agentproto.SystemEventEnvelope
	eventually(t, "the chat to hear that the run asks", func() (ok bool) { asked, ok = told("Ship"); return ok })
	for _, want := range []string{"Ship 1.4.2?", "now (Now)", "wait (Tomorrow)", "Do not answer for them"} {
		if !strings.Contains(asked.Body, want) {
			t.Fatalf("the chat was told this, without %q:\n%s", want, asked.Body)
		}
	}
	read := b.must(chat.ID, map[string]any{"action": "read"})
	if !strings.Contains(read.raw, `"answers":["now (Now)","wait (Tomorrow)"]`) {
		t.Fatalf("read does not show the answers: %s", read.raw)
	}
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the chat's turn to end", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })

	// The node's own exits are no answers to the script's question. The user
	// answers with one the script named, and says something with it.
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "answer-0", Do: agentproto.FlowDoAnswer, Node: "ship", Exit: "later"}); err == nil {
		t.Fatal("an exit of the node was taken as an answer to the script's question")
	}
	b.must("", map[string]any{"action": "answer", "run": id, "node": "Ship", "exit": "now", "text": "After the demo."})

	// Its message reaches the chat, and the session it asks for is started.
	var said agentproto.SystemEventEnvelope
	eventually(t, "the chat to get the script's message", func() bool {
		ev, ok := told("Ship")
		said = ev
		return ok && strings.Contains(ev.Body, "Shipping now.")
	})
	if !strings.Contains(said.Body, "Pass it on to the user") {
		t.Fatalf("the chat was told %q", said.Body)
	}
	writer := ""
	eventually(t, "the script's session to work", func() bool {
		if steps := visit().Steps; len(steps) == 5 && steps[4].Session != nil {
			writer = steps[4].Session.SessionID
		}
		return writer != "" && b.hs.agent.HasActiveTurn(writer) && len(b.toldTo(writer)) > 0
	})
	sess, _, ok := b.hs.agent.FindSession(writer)
	if !ok || sess.Lineage.Kind != agentproto.LineageKindFlowNode || sess.WorktreePath != f.Folder || sess.Title != "Release · Notes" || sess.Lineage.SpawnedBySessionID != chat.ID {
		t.Fatalf("the script's session: %+v", sess)
	}
	_, brief := b.lastTurnOf(writer)
	for _, want := range []string{"Release", "Write the release notes.", `action "done"`} {
		if !strings.Contains(brief, want) {
			t.Fatalf("the brief lacks %q:\n%s", want, brief)
		}
	}
	// It moves the run no more than the session of a node does, and keeps
	// no nodes of the person's own. It can try a rule in its run.
	b.refused(writer, "does a node of the run", map[string]any{"action": "end", "said": "Ship it."})
	b.refused(writer, "does a node of a run", map[string]any{"action": "save_node", "said": "Ship it.", "kind": map[string]any{"name": "Mine", "script": map[string]any{"code": "return 1"}}})
	if tried := b.must(writer, map[string]any{"action": "try", "node": "ship", "rule": "wanted.length"}); !strings.Contains(tried.raw, `"gives":"5"`) {
		t.Fatalf("a rule tried by the script's session: %s", tried.raw)
	}
	if note := b.must(writer, map[string]any{"action": "done", "text": "Wrote NOTES.md.", "results": map[string]string{"file": "NOTES.md"}}).Note; !strings.Contains(note, "End your turn") {
		t.Fatalf("told: %q", note)
	}
	b.hs.engine.endHeldTurn("completed")
	eventually(t, "the run to end", func() bool { return b.run(id).State == agentproto.FlowOver })
	f, v = b.run(id), visit()
	if f.EndedHow != agentproto.FlowEnded || f.EndName != "Shipped" || v.Text != "Wrote NOTES.md." || v.Results["notes"] != "NOTES.md" || v.Results["said"] != "After the demo." {
		t.Fatalf("ended %q at %q; the script left %q %v", f.EndedHow, f.EndName, v.Text, v.Results)
	}
	if len(v.Steps) != 5 || v.Steps[2].Result != `{"answer":"now","text":"After the demo.","yes":false}` || v.Steps[3].Call != "tell" || v.Steps[4].Call != "agent" {
		t.Fatalf("the steps: %+v", v.Steps)
	}
}

// TestAgentsWriteTryAndKeepScripts covers what the flow tool has for rules
// and scripts: the guide, trying a rule and a script before they are put in,
// and the nodes of the person's own. Kong runs a script that may use
// something only with the person's yes, in a trial too
// (docs/specs/workflows.md 3.6, 9, 10).
func TestAgentsWriteTryAndKeepScripts(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "Keep the version bump as a node of my own. Then try the script that tags.", "skip_translation": true}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)

	// The guide names every mark a kind of the person's own can show.
	if guide := b.must(chat.ID, map[string]any{"action": "guide"}); !strings.Contains(guide.raw, "kong.run(command") || !strings.Contains(guide.raw, "GRANTS") ||
		!strings.Contains(guide.raw, "one of: "+strings.Join(agentproto.FlowKindMarks, ", ")+".") {
		t.Fatalf("the guide: %s", guide.raw)
	}

	// A node of the person's own is kept in their words only, and only when
	// its script can be read.
	kind := map[string]any{
		"name": "Bump version", "about": "Works out the next version.",
		"fields": []map[string]any{{"id": "part", "label": "Part", "default": "patch"}},
		"exits":  []map[string]any{{"id": "same", "name": "Nothing new"}},
		"script": map[string]any{"words": "Add one to the part.", "code": `return { text: "bump " + flow.fields.part };`},
	}
	b.refused(chat.ID, "only the person can", map[string]any{"action": "save_node", "kind": kind})
	said := "Keep the version bump as a node of my own"
	broken := map[string]any{"name": "Broken", "script": map[string]any{"code": "return ("}}
	if _, err := b.tool(chat.ID, map[string]any{"action": "save_node", "said": said, "kind": broken}); err == nil {
		t.Fatal("a node whose script cannot be read was kept")
	}
	// A mark the app cannot draw is refused with the ones it can.
	kind["mark"] = "rocket"
	b.refused(chat.ID, "is one of code, bolt, tag", map[string]any{"action": "save_node", "said": said, "kind": kind})
	kind["mark"] = "tag"
	saved := b.must(chat.ID, map[string]any{"action": "save_node", "said": said, "kind": kind})
	var kept struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal([]byte(saved.raw), &kept); err != nil || kept.ID == "" || kept.Version != 1 {
		t.Fatalf("save_node: %s", saved.raw)
	}
	if found := b.must(chat.ID, map[string]any{"action": "find"}); !strings.Contains(found.raw, `"own_nodes":[{"id":"`+kept.ID+`","name":"Bump version"`) {
		t.Fatalf("find does not list the node: %s", found.raw)
	}
	if read := b.must(chat.ID, map[string]any{"action": "read", "own": "bump version"}); !strings.Contains(read.raw, "flow.fields.part") || !strings.Contains(read.raw, `"default":"patch"`) {
		t.Fatalf("read of the node: %s", read.raw)
	}
	kind["id"], kind["about"] = "Bump version", "Works out the next version number."
	if again := b.must(chat.ID, map[string]any{"action": "save_node", "said": said, "kind": kind}); !strings.Contains(again.raw, `"version":2`) || !strings.Contains(again.raw, kept.ID) {
		t.Fatalf("the next version: %s", again.raw)
	}
	kind["id"] = "kind_none"
	b.refused(chat.ID, "Leave the id out", map[string]any{"action": "save_node", "said": said, "kind": kind})

	// A run that stands at a script of the person's own kind, which asks.
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "bump", Kind: agentproto.FlowNodeScript, Name: "Bump", Own: kept.ID, Fields: map[string]string{"part": "minor"}},
			{ID: "tag", Kind: agentproto.FlowNodeScript, Name: "Tag", Script: &agentproto.FlowScript{
				Code:   `const go = await kong.ask("Tag it?"); await kong.files.write("TAG", "v2"); return { text: "tagged" };`,
				Grants: agentproto.FlowGrants{Files: true},
			}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "bump"},
			{ID: "w2", From: "bump", Exit: agentproto.FlowExitOK, To: "tag"},
			{ID: "w3", From: "bump", Exit: "same", To: "end"},
			{ID: "w4", From: "tag", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "tag-1", Drawing: &drawing, Name: "Release", Wanted: "1.5.0", From: chat.ID,
		Mode:  agentproto.RuntimeModeWorkspaceWrite,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title},
	}, &begun)
	id := begun.Flow.ID
	eventually(t, "the script to ask", func() bool { return b.run(id).State == agentproto.FlowWaiting })
	f := b.run(id)
	if bump := f.Visits[1]; bump.Node != "bump" || bump.Text != "bump minor" {
		t.Fatalf("the node of the person's own kind left %+v", bump)
	}

	// A rule is tried without anybody's yes: it reaches nothing.
	rule := b.must(chat.ID, map[string]any{"action": "try", "node": "Tag", "rule": `nodes.bump.text + " in round " + round`})
	if !strings.Contains(rule.raw, `"now":true`) || !strings.Contains(rule.raw, `"gives":"\"bump minor in round 1\""`) || !strings.Contains(rule.raw, "No earlier decision") {
		t.Fatalf("the rule tried: %s", rule.raw)
	}
	// So is a script that may use nothing.
	plain := b.must(chat.ID, map[string]any{"action": "try", "node": "tag", "script": map[string]any{"code": `return { text: "for " + flow.wanted };`}})
	if !strings.Contains(plain.raw, `"text":"for 1.5.0"`) {
		t.Fatalf("a script without grants tried: %s", plain.raw)
	}
	// The script the person started the run with is tried as it stands: its
	// question is left out, and its file is written into the run's folder.
	own := b.must(chat.ID, map[string]any{"action": "try", "node": "tag"})
	if !strings.Contains(own.raw, `ask [\"Tag it?\"] (left out)`) || !strings.Contains(own.raw, `"text":"tagged"`) || !strings.Contains(own.raw, "left out") {
		t.Fatalf("the node's own script tried: %s", own.raw)
	}
	if wrote, err := os.ReadFile(filepath.Join(f.Folder, "TAG")); err != nil || string(wrote) != "v2" {
		t.Fatalf("the trial wrote %q, %v", wrote, err)
	}
	// A script an agent wrote, which may run commands, is tried only when
	// the person asked for the trial.
	reach := map[string]any{"code": `const out = await kong.run("git rev-parse --abbrev-ref HEAD"); return { text: out.output.trim() };`, "grants": map[string]any{"commands": []string{"git rev-parse *"}}}
	b.refused(chat.ID, "only the person can", map[string]any{"action": "try", "node": "tag", "script": reach})
	b.refused(chat.ID, "did not write that", map[string]any{"action": "try", "node": "tag", "script": reach, "said": "Run whatever you like"})
	if tried := b.must(chat.ID, map[string]any{"action": "try", "node": "tag", "script": reach, "said": "try the script that tags"}); !strings.Contains(tried.raw, `"text":"`+f.Branch+`"`) {
		t.Fatalf("the script tried in the person's words: %s", tried.raw)
	}
	// Nothing of the trials is kept in the run.
	if after := b.run(id); after.LastSeq != f.LastSeq {
		t.Fatalf("the trials changed the run: %d records, %d before", after.LastSeq, f.LastSeq)
	}

	// The app has the same: a trial, and the nodes of the person's own.
	var tried agentproto.FlowTryOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.try", agentproto.FlowTry{Flow: id, Node: "tag", Script: &agentproto.FlowScript{
		Code: `const out = await kong.run("git status --short"); return { text: String(out.ok) };`, Grants: agentproto.FlowGrants{Commands: []string{"git status --short"}},
	}}, &tried)
	if tried.Tried.Text != "true" || len(tried.Tried.Steps) != 1 {
		t.Fatalf("the app's trial: %+v", tried.Tried)
	}
	var made agentproto.FlowKindOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.kind.save", agentproto.FlowKindInput{Kind: agentproto.FlowKind{Name: "Tag it", Script: agentproto.FlowScript{Code: "return 1"}}}, &made)
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.kind.save", agentproto.FlowKindInput{Kind: agentproto.FlowKind{Name: "Broken", Script: agentproto.FlowScript{Code: "return ("}}}); err == nil {
		t.Fatal("the app kept a node whose script cannot be read")
	}
	var shelf agentproto.FlowShelfOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.shelf", nil, &shelf)
	if len(shelf.Kinds) != 2 || made.Kind.ID == "" {
		t.Fatalf("the nodes of the person's own: %+v", shelf.Kinds)
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.kind.delete", agentproto.FlowGetInput{ID: made.Kind.ID}, nil)

	// A node of the person's own goes in the person's words too. The run
	// that uses it keeps its copy.
	b.refused(chat.ID, "only the person can", map[string]any{"action": "delete_node", "own": "Bump version"})
	if gone := b.must(chat.ID, map[string]any{"action": "delete_node", "own": "Bump version", "said": said}); !strings.Contains(gone.raw, kept.ID) {
		t.Fatalf("delete_node: %s", gone.raw)
	}
	if found := b.must(chat.ID, map[string]any{"action": "find"}); strings.Contains(found.raw, "own_nodes") {
		t.Fatalf("the deleted nodes are still listed: %s", found.raw)
	}
	if node, _ := b.run(id).Drawing.Node("bump"); node.Script == nil || !strings.Contains(node.Script.Code, "flow.fields.part") {
		t.Fatalf("the run lost its copy of the node: %+v", node)
	}
}

// A task is handed to a Workflow: the task links the run, waits for the user
// while the run asks, is at the stage the run is at, and hears how it ended.
// While that run is not over the task takes no second one.
func TestATaskIsHandedToAWorkflow(t *testing.T) {
	b := newFlowBench(t)
	var made agentproto.IssueOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.issue.create", agentproto.IssueCreateInput{
		Change: "make-1", Open: agentproto.IssueOpen{Title: "The phone app closes after signing in"},
	}, &made)
	task := func() agentproto.Issue {
		t.Helper()
		var out agentproto.IssueOutput
		callInto(t, b.ctx, b.hs.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: made.Issue.ID}, &out)
		return out.Issue
	}
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "agree", Kind: agentproto.FlowNodeAsk, Name: "You agree", Work: "Is this the plan?", Stage: agentproto.IssueStagePlan},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Stage: agentproto.IssueStageTest, Holds: []agentproto.FlowCondition{
				{Kind: agentproto.FlowFactCommand, Command: "test -f main.txt"},
			}},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "agree"},
			{ID: "w2", From: "agree", Exit: agentproto.FlowExitOK, To: "check"},
			{ID: "w3", From: "check", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
	owner := agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, ID: made.Issue.ID, Title: made.Issue.Title}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "hand-1", Drawing: &drawing, Name: "Plan and check", ProjectID: b.projectID, Owner: owner,
	}, &begun)
	id := begun.Flow.ID
	link := func() *agentproto.ResourceLink {
		is := task()
		for i, l := range is.Links {
			if l.Kind == agentproto.ResourceFlow && l.ID == id {
				return &is.Links[i]
			}
		}
		return nil
	}
	eventually(t, "the task to wait for the user", func() bool {
		l := link()
		return l != nil && l.State == agentproto.SeenWaiting && task().Stage == agentproto.IssueStagePlan
	})
	if l := link(); l.Relation != agentproto.RelationWorksOn || l.Title != "Plan and check" || l.Note != "Is this the plan?" {
		t.Fatalf("the run is linked as %+v", l)
	}
	if now := task().IssueSummary.Now(nil, nil); now.Activity != agentproto.IssueWaiting {
		t.Fatalf("while the run asks, the task is %q", now.Activity)
	}

	// The task takes no second run while this one is not over.
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.begin", agentproto.FlowBegin{
		Change: "hand-2", Drawing: &drawing, Name: "Again", ProjectID: b.projectID, Owner: owner,
	}); err == nil {
		t.Fatal("the task took a second run")
	}

	// The user's yes lets it go on: the check passes and the run ends. The
	// task is at the stage of the check, and its timeline tells the end.
	var got agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{
		Flow: id, Change: "yes-1", Do: agentproto.FlowDoAnswer, Node: "agree", Exit: agentproto.FlowExitOK,
	}, &got)
	eventually(t, "the task to hear the end", func() bool {
		l := link()
		return l != nil && l.State == agentproto.SeenClosed && task().Stage == agentproto.IssueStageTest
	})
	is := task()
	ended := false
	for _, ev := range is.Timeline {
		ended = ended || ev.Link != nil && ev.Link.Kind == agentproto.ResourceFlow && ev.Now == agentproto.SeenClosed
	}
	if l := link(); !ended || l.Note != "Done" {
		t.Fatalf("the end is in the timeline: %v, the run ended as %q", ended, l.Note)
	}
	if now := is.IssueSummary.Now(nil, nil); now.Activity != agentproto.IssueStopped || is.State != agentproto.IssueOpenState {
		t.Fatalf("after the run the task is %q and %q", now.Activity, is.State)
	}
}

// In the app the user writes a sentence, and the AI provider of the settings
// writes the rule or the script that stands under it. Nothing is kept by it.
func TestCodeIsWrittenFromWords(t *testing.T) {
	b := newFlowBench(t)
	branch := agentproto.FlowNode{
		ID: "sort", Kind: agentproto.FlowNodeBranch, Name: "Docs only?",
		Exits: []agentproto.FlowExit{{ID: "docs", Name: "Docs only"}, {ID: "code", Name: "Code too"}},
		Rule:  &agentproto.FlowCondition{Kind: agentproto.FlowFactRule, Words: "Docs only when every changed file is under docs/."},
	}
	write := func(in agentproto.FlowWrite) (agentproto.FlowWritten, error) {
		raw, err := b.hs.rpc.CallRaw(b.ctx, "agent.flow.write", in)
		var out agentproto.FlowWriteOutput
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out.Written, err
	}
	rule := agentproto.FlowWrite{Node: branch, Cond: agentproto.FlowCondRule}

	// Without an AI provider it says what is missing.
	if _, err := write(rule); err == nil || !strings.Contains(err.Error(), "AI provider") {
		t.Fatalf("without a provider: %v", err)
	}
	m := newModelStub(t, b.hs)

	// A rule: the model is told the place, the exits, and the words, and a
	// semicolon after the expression is taken off.
	m.say("```js\nfiles.every(f => f.startsWith(\"docs/\")) ? \"docs\" : \"code\";\n```")
	got, err := write(rule)
	if err != nil || got.Rule != `files.every(f => f.startsWith("docs/")) ? "docs" : "code"` || got.Script != nil {
		t.Fatalf("the rule: %+v, %v", got, err)
	}
	for _, want := range []string{"the rule of this branch", `"docs" (Docs only)`, "Docs only when every changed file is under docs/.", "A RULE is one JavaScript expression"} {
		if !strings.Contains(m.asked, want) {
			t.Fatalf("the model was not told %q:\n%s", want, m.asked)
		}
	}
	if strings.Contains(m.asked, "GRANTS:") && strings.Contains(m.asked, "After the block") {
		t.Fatalf("a rule was asked for grants:\n%s", m.asked)
	}

	// A script comes with what it has to be granted, no more than its code uses,
	// and keeps its words.
	node := agentproto.FlowNode{ID: "tag", Kind: agentproto.FlowNodeScript, Name: "Tag", Script: &agentproto.FlowScript{
		Words: "Say which branch this is.", Code: "return 1;",
	}}
	m.say("Here it is.\n```js\nconst out = await kong.run(\"git rev-parse --abbrev-ref HEAD\");\nreturn { text: out.output.trim() };\n```\nGRANTS: {\"commands\": [\"git rev-parse --abbrev-ref HEAD\", \" \"], \"files\": true}\n")
	got, err = write(agentproto.FlowWrite{Node: node, Script: true})
	if err != nil || got.Script == nil || got.Rule != "" {
		t.Fatalf("the script: %+v, %v", got, err)
	}
	if s := got.Script; s.Words != "Say which branch this is." || !strings.HasPrefix(s.Code, "const out = await kong.run(") || strings.Contains(s.Code, "GRANTS") ||
		!slices.Equal(s.Grants.Commands, []string{"git rev-parse --abbrev-ref HEAD"}) || s.Grants.Files || s.Grants.Tell {
		t.Fatalf("the script: %+v", *s)
	}
	for _, want := range []string{"the script of this node", "THE CODE AS IT IS NOW", "return 1;", "After the block"} {
		if !strings.Contains(m.asked, want) {
			t.Fatalf("the model was not told %q:\n%s", want, m.asked)
		}
	}

	// The script of a kind of the user's own: the model is told the fields
	// whoever uses a node of it fills in, by the IDs the script reads.
	m.say("```js\nreturn { text: flow.fields.channel };\n```\nGRANTS: {}\n")
	got, err = write(agentproto.FlowWrite{Node: node, Script: true, Fields: []agentproto.FlowField{
		{ID: "channel", Label: "Channel", Kind: agentproto.FlowFieldChoice, Options: []string{"beta", "stable"}, Default: "beta"},
		{ID: "dry", Label: "Dry run", Kind: agentproto.FlowFieldSwitch},
		{ID: "notes", Label: "Notes", Kind: agentproto.FlowFieldLines},
		{ID: "tag", Label: "Tag"},
	}})
	if err != nil || got.Script == nil || got.Script.Code != "return { text: flow.fields.channel };" {
		t.Fatalf("the script of a kind: %+v, %v", got, err)
	}
	for _, want := range []string{"ITS FIELDS, each a string the script reads as flow.fields.<id>:", `- channel: "Channel", one of ["beta" "stable"], at first "beta"`, `- dry: "Dry run", a switch: "true" when on, empty when off`, `- notes: "Notes", several lines`, "- tag: \"Tag\"\n"} {
		if !strings.Contains(m.asked, want) {
			t.Fatalf("the model was not told %q:\n%s", want, m.asked)
		}
	}
	// A node with fields of its own, and no kind's, is told what they hold.
	filled := node
	filled.Fields = map[string]string{"channel": "stable"}
	m.say("```js\nreturn 1;\n```\nGRANTS: {}\n")
	if _, err = write(agentproto.FlowWrite{Node: filled, Script: true}); err != nil || !strings.Contains(m.asked, `ITS FIELDS (flow.fields): channel = "stable".`) || strings.Contains(m.asked, "ITS FIELDS, each a string") {
		t.Fatalf("a node with fields: %v\n%s", err, m.asked)
	}

	// Code that cannot be read goes back to the model once, and is not handed
	// on.
	m.say("```js\nreturn (\n```")
	if _, err := write(agentproto.FlowWrite{Node: node, Script: true}); err == nil || !strings.Contains(err.Error(), "nothing that can be used") {
		t.Fatalf("a script that cannot be read: %v", err)
	}
	if !strings.Contains(m.asked, "could not be used") {
		t.Fatalf("the model was not asked again:\n%s", m.asked)
	}
	m.say("```js\n```")
	if _, err := write(rule); err == nil || !strings.Contains(err.Error(), "no code") {
		t.Fatalf("an answer without code: %v", err)
	}
	m.say("```js\nfiles.every(\n```")
	if _, err := write(rule); err == nil || !strings.Contains(err.Error(), "nothing that can be used") || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("a rule that cannot be read: %v", err)
	}

	// Without words there is nothing to write from, and a place without a
	// rule has none.
	bare := branch
	bare.Rule = &agentproto.FlowCondition{Kind: agentproto.FlowFactRule}
	if _, err := write(agentproto.FlowWrite{Node: bare, Cond: agentproto.FlowCondRule}); err == nil || !strings.Contains(err.Error(), "in words") {
		t.Fatalf("a rule without words: %v", err)
	}
	if _, err := write(agentproto.FlowWrite{Node: branch, Cond: agentproto.FlowCondNeeded}); err == nil || !strings.Contains(err.Error(), "no rule at that place") {
		t.Fatalf("a place without a rule: %v", err)
	}
}
