//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// sideBySide draws two nodes that change files at the same time, each judged
// by a command, and one after the Join. The server is done by a session of the
// given computer.
func sideBySide(computer string) *agentproto.FlowDrawing {
	agent := func(id, name, work string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeAgent, Name: name, Work: work}
	}
	check := func(id, name, command string) agentproto.FlowNode {
		return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeCheck, Name: name, Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: command}}}
	}
	server := agent("server", "Server", "Write server.txt.")
	server.Who = &agentproto.FlowWorker{FlowAgent: agentproto.FlowAgent{Computer: computer}}
	wire := func(from, exit, to string) agentproto.FlowWire {
		return agentproto.FlowWire{ID: from + "-" + exit + "-" + to, From: from, Exit: exit, To: to}
	}
	ok, no := agentproto.FlowExitOK, agentproto.FlowExitNo
	return &agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			agent("app", "App", "Write app.txt."), check("app-ok", "App runs", "test -f app.txt && test -f more.txt"),
			server, check("server-ok", "Server runs", "test -f server.txt"),
			{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Join"},
			agent("notes", "Notes", "Write notes.txt."),
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			wire("start", ok, "app"), wire("start", ok, "server"),
			wire("app", ok, "app-ok"), wire("app-ok", ok, "join"), wire("app-ok", no, "app"),
			wire("server", ok, "server-ok"), wire("server-ok", ok, "join"), wire("server-ok", no, "server"),
			wire("join", ok, "notes"), wire("notes", ok, "end"),
		},
	}
}

// sh runs a command where the agent works, by its own way there.
func (a *flowHand) sh(command string) string {
	sess, _, _ := a.hs.agent.FindSession(a.sess.ID)
	if sess.ProjectHost == "" {
		cmd := exec.CommandContext(a.ctx, "sh", "-c", command)
		cmd.Dir = sess.WorktreePath
		out, err := cmd.CombinedOutput()
		if err != nil {
			a.h.trouble("%s: %v\n%s", command, err, out)
		}
		return string(out)
	}
	raw, err := a.call(ctrlmcp.ToolWorkspaceExec, map[string]any{"command": command})
	var res struct {
		Output string `json:"output"`
		Stdout string `json:"stdout"`
		Exit   int    `json:"exit_code"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &res)
	}
	if err != nil || res.Exit != 0 {
		a.h.trouble("%s: %v %s", command, err, raw)
	}
	if res.Stdout != "" {
		return res.Stdout
	}
	return res.Output
}

// node is the node the agent does, as its brief names it.
func (a *flowHand) node() string {
	_, rest, _ := strings.Cut(a.brief, "Your node: ")
	name, _, _ := strings.Cut(rest, "\n")
	name, _, _ = strings.Cut(name, ", round")
	return strings.TrimSpace(name)
}

func visitsOf(f agentproto.Flow, node string) (out []agentproto.FlowVisit) {
	for _, v := range f.Visits {
		if v.Node == node && !v.Off {
			out = append(out, v)
		}
	}
	return out
}

// TestNodesSideBySideWorkInFoldersOfTheirOwn has two nodes change the same
// file at the same time, one of them from another computer. Each works in a
// copy, Kong merges the work of each into the run's folder, a conflict goes
// back to the session that ran into it, and starting one over leaves the other
// as it is (docs/specs/workflows.md 3.5).
func TestNodesSideBySideWorkInFoldersOfTheirOwn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	var p *chatHomePair
	var id string
	begun := make(chan struct{})
	var both sync.WaitGroup // the first turn of each: they really work at the same time
	both.Add(2)
	var mu sync.Mutex
	saw := map[string]string{} // what lay in the folder when a turn began
	hands := newFlowHands(func(a *flowHand) map[string]any {
		<-begun
		node := a.node()
		mu.Lock()
		saw[fmt.Sprintf("%s %d", node, a.turn)] = strings.Join(strings.Fields(a.sh("ls *.txt")), " ")
		mu.Unlock()
		switch {
		case node == "Notes":
			a.sh("cat app.txt server.txt shared.txt > notes.txt")
		case node == "Server":
			both.Done()
			both.Wait()
			a.sh("echo server > server.txt; echo server > shared.txt")
		case strings.Contains(a.brief, "do not merge: shared.txt"):
			_, rest, _ := strings.Cut(a.brief, "run `git merge ")
			branch, _, _ := strings.Cut(rest, "`")
			a.sh("git merge " + branch + " || true; echo both > shared.txt; git add -A; git commit -q -m Resolve")
		case strings.Contains(a.brief, "Another way."):
			a.sh("echo another > app.txt; echo more > more.txt")
		case strings.Contains(a.brief, "Still open"):
			a.sh("echo more > more.txt")
		default:
			both.Done()
			both.Wait()
			a.sh("echo app > app.txt; echo app > shared.txt")
			// The other one is in before this one says that it is finished.
			p.run(t, a.h, id, "the server's work to come in", func(f agentproto.Flow) bool {
				vs := visitsOf(f, "server")
				return len(vs) == 1 && vs[0].Copy != nil && vs[0].Copy.In
			})
		}
		return map[string]any{"action": "done", "text": "Did " + node + "."}
	})
	p = newChatHomePair(t, ctx, hands.on)
	id = p.begin(t, ctx, agentproto.FlowBegin{Name: "Export", Wanted: "All files are there.", Drawing: sideBySide(p.chat.card.HostID), Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Mode: agentproto.RuntimeModeWorkspaceWrite})

	// While both are at work, neither copy is taken for an orphan.
	f := p.run(t, hands, id, "both to have a copy", func(f agentproto.Flow) bool {
		return len(visitsOf(f, "app")) > 0 && visitsOf(f, "app")[0].Session != nil && len(visitsOf(f, "server")) > 0 && visitsOf(f, "server")[0].Session != nil
	})
	if leases := flowLeases(p.project.agent, p.project.agent.Worktrees()); len(leases) != 3 {
		t.Errorf("%d worktrees are kept from the sweep, want the run's and two copies", len(leases))
	}
	for _, node := range []string{"app", "server"} {
		v := visitsOf(f, node)[0]
		if v.Copy == nil || v.Copy.Branch != f.Branch+"-"+node || v.Copy.Folder == f.Folder {
			t.Fatalf("%s works in %+v", node, v.Copy)
		}
		hs := p.project
		if node == "server" {
			hs = p.chat
		}
		sess, _, ok := hs.agent.FindSession(v.Session.SessionID)
		if !ok || sess.WorktreePath != v.Copy.Folder || sess.Branch != v.Copy.Branch || sess.WorktreeLeaseID == "" {
			t.Fatalf("the session of %s: %+v", node, sess)
		}
	}
	close(begun)
	f = p.run(t, hands, id, "the run to end", isOver)
	trouble := func() {
		t.Helper()
		hands.mu.Lock()
		defer hands.mu.Unlock()
		if len(hands.failed) > 0 {
			t.Fatalf("the agents ran into:\n%s", strings.Join(hands.failed, "\n"))
		}
	}
	trouble()
	read := func(name string) string {
		body, _ := os.ReadFile(filepath.Join(f.Folder, name))
		return strings.Join(strings.Fields(string(body)), " ")
	}
	if f.EndedHow != agentproto.FlowEnded || read("notes.txt") != "app server both" || read("more.txt") != "more" {
		t.Fatalf("it ended %s, notes.txt is %q, more.txt is %q", f.EndedHow, read("notes.txt"), read("more.txt"))
	}
	// The app was told of the conflict in its first round, and went back once
	// after that: in the same copy, brought up to what the run has.
	apps := visitsOf(f, "app")
	if len(apps) != 2 || *apps[0].Session != *apps[1].Session || apps[0].Copy.Folder != apps[1].Copy.Folder || apps[1].Copy.Commit == "" || apps[0].Copy.Commit == apps[1].Copy.Commit {
		t.Fatalf("the rounds of the app: %+v", apps)
	}
	for turn, want := range map[string]string{
		"App 1": "main.txt", "Server 1": "main.txt", "App 2": "app.txt main.txt shared.txt",
		"App 3": "app.txt main.txt server.txt shared.txt", "Notes 1": "app.txt main.txt more.txt server.txt shared.txt",
	} {
		if saw[turn] != want {
			t.Errorf("%s began with %q, want %q", turn, saw[turn], want)
		}
	}
	if len(visitsOf(f, "server")) != 1 || len(visitsOf(f, "notes")) != 1 {
		t.Fatalf("a node beside it was done again: %+v", f.Visits)
	}

	// Starting the app over takes back what it did, and nothing else.
	var out agentproto.FlowOutput
	callInto(t, ctx, p.project.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "over", Do: agentproto.FlowDoBack, Node: "app", How: agentproto.FlowStartOver, Text: "Another way."}, &out)
	f = p.run(t, hands, id, "the run to end again", func(f agentproto.Flow) bool { return isOver(f) && len(visitsOf(f, "notes")) == 2 })
	trouble()
	apps = visitsOf(f, "app")
	last := apps[len(apps)-1]
	if len(visitsOf(f, "server")) != 1 || last.Copy.Branch != f.Branch+"-app-over1" || *last.Session == *apps[0].Session {
		t.Fatalf("after starting over: %+v", last)
	}
	if got := saw["App 1"]; got != "main.txt notes.txt server.txt shared.txt" {
		t.Errorf("the app started over with %q", got)
	}
	if read("app.txt") != "another" || read("notes.txt") != "another server server" {
		t.Errorf("app.txt is %q, notes.txt is %q", read("app.txt"), read("notes.txt"))
	}

	// Nothing of this came into the person's own checkout. Once the run is over
	// its folders go by the rules for the worktrees of chats, also when the run
	// is removed: the chats that worked in them still have them.
	if entries, _ := filepath.Glob(filepath.Join(p.repo, "*.txt")); len(entries) != 1 {
		t.Errorf("the person's checkout has %v", entries)
	}
	if leases := flowLeases(p.project.agent, p.project.agent.Worktrees()); len(leases) != 0 {
		t.Errorf("a run that is over still holds %d worktrees from the sweep", len(leases))
	}
	callInto(t, ctx, p.project.rpc, "agent.flow.remove", agentproto.FlowGetInput{ID: id}, nil)
	for _, v := range apps {
		if _, err := os.Stat(v.Copy.Folder); err != nil {
			t.Errorf("the folder of a chat that is still there: %v", err)
		}
	}
	if branches := strings.Fields(runGitTest(t, p.repo, "branch", "--format=%(refname:short)", "--list", f.Branch+"*")); len(branches) != 4 {
		t.Errorf("the branches of the run are %v", branches)
	}
}

// TestCopiesOutliveARestart has the computer of the project go off while two
// nodes work in copies: both go on in them, with what they had written.
func TestCopiesOutliveARestart(t *testing.T) {
	stopped, goOn := make(chan string, 2), make(chan struct{})
	hands := newFlowHands(func(a *flowHand) map[string]any {
		node := strings.ToLower(a.node())
		if a.turn == 1 && node != "notes" {
			a.sh("echo half > " + node + ".txt")
			stopped <- node
			<-goOn
			return nil
		}
		if node != "notes" {
			a.sh("test \"$(cat " + node + ".txt)\" = half && echo whole >> " + node + ".txt && echo more > more-" + node + ".txt")
		}
		return map[string]any{"action": "done", "text": "Did it."}
	})
	b := newFlowBench(t, hands.on)
	d := sideBySide("")
	d.Nodes[2].Holds[0].Command = "test -f more-app.txt"
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{Name: "Export", Change: "begin", ProjectID: b.projectID, Drawing: d, Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex}, Mode: agentproto.RuntimeModeWorkspaceWrite}, &begun)
	for range 2 {
		select {
		case <-stopped:
		case <-b.ctx.Done():
			t.Fatal("the two did not begin")
		}
	}
	old := b.hs
	old.stop()
	b.hs = startHomeServer(t, b.ctx, old.dir, old.mounts, old.before...)
	close(goOn)
	id := begun.Flow.ID
	deadline := time.Now().Add(60 * time.Second)
	for !isOver(b.run(id)) {
		if time.Now().After(deadline) {
			story, _ := json.MarshalIndent(b.run(id).Visits, "", " ")
			t.Fatalf("the run does not end\n%s\ntrouble: %q", story, hands.failed)
		}
		time.Sleep(20 * time.Millisecond)
	}
	f := b.run(id)
	for _, node := range []string{"app", "server"} {
		body, err := os.ReadFile(filepath.Join(f.Folder, node+".txt"))
		if err != nil || strings.Join(strings.Fields(string(body)), " ") != "half whole" {
			t.Errorf("%s.txt is %q, %v", node, body, err)
		}
		if vs := visitsOf(f, node); len(vs) != 1 || vs[0].Copy == nil || !vs[0].Copy.In {
			t.Errorf("the visits of %s: %+v", node, vs)
		}
	}
}
