//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
)

// hiveAgent is a test's agent under the name of one that is installed, so that
// a hive can name it. Its chats are in turns side by side, and the test ends
// each one's.
type hiveAgent struct {
	*recordingDriver
	mu    sync.Mutex
	emits map[string]func(agentproto.SessionEvent)
}

func (d *hiveAgent) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	ps, err := d.recordingDriver.OpenSession(ctx, cfg)
	d.mu.Lock()
	d.emits[cfg.SessionID] = cfg.OnEvent
	d.mu.Unlock()
	return &hiveAgentSession{ProviderSession: ps, end: func(status string) { d.end(cfg.SessionID, status) }}, err
}

func (d *hiveAgent) end(sessionID, status string) {
	d.mu.Lock()
	emit := d.emits[sessionID]
	d.mu.Unlock()
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: status})
}

type hiveAgentSession struct {
	agentsvc.ProviderSession
	end func(status string)
}

func (s *hiveAgentSession) InterruptTurn(context.Context, string) error {
	s.end("interrupted")
	return nil
}

func (d *hiveAgent) BinaryStatus(context.Context) (agentproto.ProviderBinaryState, error) {
	return agentproto.ProviderBinaryState{Driver: d.name, Installed: true}, nil
}

func (d *hiveAgent) ConfigureBinary(ctx context.Context, _ agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *hiveAgent) AutoCheckBinary(ctx context.Context, _ bool) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

// room uses a tool of a hive as one of its chats does.
func (b *flowBench) room(sessionID, tool string, args map[string]any) string {
	b.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		b.t.Fatal(err)
	}
	out, err := b.hs.sched.Gateway.CallTool(b.ctx, sessionID, tool, raw)
	if err != nil {
		b.t.Fatalf("%s %v: %v", tool, args, err)
	}
	return string(out)
}

// turnsOf waits until a chat was given its n-th turn and is in it.
func (b *flowBench) turnsOf(sessionID string, n int) {
	b.t.Helper()
	eventually(b.t, fmt.Sprintf("turn %d of %s", n, sessionID), func() bool {
		return len(b.toldTo(sessionID)) >= n && b.hs.agent.HasActiveTurn(sessionID)
	})
}

// TestAHiveDoesANodeOfAWorkflow has two agents do a node together: the chat of
// the node leads, the other works in a copy of its own that starts from all
// the run has, and what it finished is in the run's folder before Kong judges
// the node. Going back brings the same two together again
// (docs/specs/workflows.md 3.3, docs/specs/hive.md).
func TestAHiveDoesANodeOfAWorkflow(t *testing.T) {
	agent := &hiveAgent{emits: map[string]func(agentproto.SessionEvent){}}
	b := newFlowBench(t, func(hs *homeServer) {
		hs.engine = &recordingDriver{name: agentproto.EngineCodex, hold: true, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})}
		agent.recordingDriver = hs.engine
		hs.agent.RegisterDriver(agent)
	})
	codex := agentproto.FlowAgent{Agent: agentproto.EngineCodex}
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart},
			{ID: "notes", Kind: agentproto.FlowNodeAgent, Name: "Notes", Work: "Write notes.txt."},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Build the export.", Who: &agentproto.FlowWorker{Hive: []agentproto.FlowAgent{codex}}},
			{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{{Kind: agentproto.FlowFactCommand, Command: "test -f export.txt && test -f tests.txt"}}},
			{ID: "end", Kind: agentproto.FlowNodeEnd},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "notes"},
			{ID: "w2", From: "notes", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w3", From: "build", Exit: agentproto.FlowExitOK, To: "check"},
			{ID: "w4", From: "check", Exit: agentproto.FlowExitOK, To: "end"},
			{ID: "w5", From: "check", Exit: agentproto.FlowExitNo, To: "build"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "hive-1", Drawing: &drawing, Name: "Export", Wanted: "The table can be exported.", ProjectID: b.projectID, Who: codex,
	}, &begun)
	id := begun.Flow.ID

	// The node before leaves its file uncommitted.
	writer := b.working(id, "notes", 1)
	f := b.run(id)
	if err := os.WriteFile(filepath.Join(f.Folder, "notes.txt"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.must(writer, map[string]any{"action": "done", "text": "See notes.txt."})
	agent.end(writer, "completed")

	// Its chat leads a hive, in a copy that has the notes.
	lead := b.working(id, "build", 1)
	eventually(t, "the run to name the hive", func() bool { return b.visit(id, "build", 1).Hive != "" })
	hive, ok := b.hs.sched.Room.Room(b.visit(id, "build", 1).Hive)
	if !ok || hive.Home != lead || len(hive.Members) != 2 || hive.Files != agentproto.RoomFilesOwn || hive.BaseBranch != f.Branch || hive.Title != "Export · Build" {
		t.Fatalf("the hive of the node: %+v", hive)
	}
	for _, want := range []string{"Build the export.", "The table can be exported.", "See notes.txt."} {
		if !strings.Contains(hive.Goal, want) {
			t.Fatalf("the goal lacks %q:\n%s", want, hive.Goal)
		}
	}
	if read := b.must(lead, map[string]any{"action": "read"}); !strings.Contains(read.raw, `"hive":"`+hive.ID+`"`) {
		t.Fatalf("the tool does not name the hive of the node:\n%s", read.raw)
	}
	mate := hive.Members[1].SessionID
	for _, chat := range []string{lead, mate} {
		at := b.folder(chat)
		if at == f.Folder {
			t.Fatalf("%s works in the run's folder itself", chat)
		}
		if _, err := os.Stat(filepath.Join(at, "notes.txt")); err != nil {
			t.Fatalf("the copy of %s lacks what the node before left: %v", chat, err)
		}
	}
	if _, told := b.lastTurnOf(lead); !strings.Contains(told, "Your hive does one node of the Workflow run") || !strings.Contains(told, "You are the opener") {
		t.Fatalf("the lead was told:\n%s", told)
	}

	// The lead alone cannot finish the node.
	b.refused(lead, "finished when the hive is", map[string]any{"action": "done", "text": "Done."})
	b.room(lead, ctrlmcp.ToolRoomTask, map[string]any{"action": "add", "tasks": []any{map[string]any{"title": "Write the export", "details": "export.txt", "for": hive.Members[1].Name}}})
	b.turnsOf(mate, 1)
	b.used(lead, 5000)
	agent.end(lead, "completed")
	b.room(mate, ctrlmcp.ToolRoomTask, map[string]any{"action": "take", "task": "t1"})
	if err := os.WriteFile(filepath.Join(b.folder(mate), "export.txt"), []byte("export\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.room(mate, ctrlmcp.ToolRoomTask, map[string]any{"action": "done", "result": "The export is written."})
	b.used(mate, 30_000)
	agent.end(mate, "completed")
	b.turnsOf(lead, 2)
	// Both turns count at the node, that of the lead once.
	eventually(t, "the hive's turns to be counted", func() bool { return b.visit(id, "build", 1).Use.Tokens >= 35_000 })
	if v := b.visit(id, "build", 1); v.Use.Tokens != 35_000 {
		t.Fatalf("the node of the hive used %d tokens", v.Use.Tokens)
	}
	b.room(lead, ctrlmcp.ToolRoomTask, map[string]any{"action": "done", "result": "The export works.\nIt writes export.txt."})
	if v := b.visit(id, "build", 1); v.LeftMs != 0 || v.Work != agentproto.FlowWorkStarted {
		t.Fatalf("the node waits for the turn that finished the hive: %+v", v)
	}
	agent.end(lead, "completed")

	// The export is in the run's folder, the tests are missing: back to build,
	// with the same two chats, told what is open.
	eventually(t, "the second hive", func() bool { return b.visit(id, "build", 2).Hive != "" })
	if v := b.visit(id, "build", 1); !strings.HasPrefix(v.Text, "The export works.") || v.LeftMs == 0 {
		t.Fatalf("the first round: %+v", v)
	}
	if _, err := os.Stat(filepath.Join(f.Folder, "export.txt")); err != nil {
		t.Fatalf("the hive's work is not in the run's folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.repo, "export.txt")); err == nil {
		t.Fatal("the person's own checkout was changed")
	}
	if was, _ := b.hs.sched.Room.Room(hive.ID); was.State != agentproto.RoomStateEnded {
		t.Fatalf("the first hive is %s", was.State)
	}
	again, _ := b.hs.sched.Room.Room(b.visit(id, "build", 2).Hive)
	if again.Home != lead || again.Members[1].SessionID != mate || again.Members[1].Name != hive.Members[1].Name || !strings.Contains(again.Goal, "Still open") {
		t.Fatalf("the second hive: %+v", again)
	}
	for _, chat := range []string{lead, mate} {
		if _, err := os.Stat(filepath.Join(b.folder(chat), "export.txt")); err != nil {
			t.Fatalf("the second round of %s does not start from the first: %v", chat, err)
		}
	}

	// The run is paused: the hive stands, and goes on with it.
	b.turnsOf(lead, 3)
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "pause-1", Do: agentproto.FlowDoPause}, nil)
	eventually(t, "the hive to stand", func() bool {
		r, _ := b.hs.sched.Room.Room(again.ID)
		return r.State == agentproto.RoomStatePaused && !b.hs.agent.HasActiveTurn(lead)
	})
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "resume-1", Do: agentproto.FlowDoResume}, nil)
	if r, _ := b.hs.sched.Room.Room(again.ID); r.State != agentproto.RoomStateWorking {
		t.Fatalf("the hive goes on: %s", r.State)
	}

	// The person ends the run: the hive ends, and its chats stay.
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Flow: id, Change: "end-1", Do: agentproto.FlowDoEnd}, nil)
	eventually(t, "the hive to end", func() bool {
		r, _ := b.hs.sched.Room.Room(again.ID)
		return r.State == agentproto.RoomStateEnded
	})
	eventually(t, "the lead to be back in the run's folder", func() bool { return b.folder(lead) == f.Folder })
	if _, _, ok := b.hs.agent.FindSession(mate); !ok {
		t.Fatal("the chat of the other member is gone")
	}
}

func (b *flowBench) folder(sessionID string) string {
	b.t.Helper()
	sess, _, ok := b.hs.agent.FindSession(sessionID)
	if !ok {
		b.t.Fatalf("no session %s", sessionID)
	}
	return sess.WorktreePath
}

// visit is a node's visit of a round, or an empty one.
func (b *flowBench) visit(id, node string, round int) agentproto.FlowVisit {
	b.t.Helper()
	for _, v := range b.run(id).Visits {
		if v.Node == node && v.Round == round && !v.Off {
			return v
		}
	}
	return agentproto.FlowVisit{}
}
