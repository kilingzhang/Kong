//go:build !ios && !android

package kongd

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/kongrpc"
)

// startedByMessage is what a message that starts a Workflow answers.
type startedByMessage struct {
	Session agentproto.Session       `json:"session"`
	Index   agentproto.IndexSnapshot `json:"index"`
	Flow    agentproto.Flow          `json:"flow"`
	Message agentproto.FlowMessage   `json:"message"`
}

// userWords is what the user wrote in a chat, as an app that opens it shows it.
func userWords(t *testing.T, ctx context.Context, rpc *kongrpc.Client, sessionID string) []string {
	t.Helper()
	var res agentproto.HydrateResult
	callInto(t, ctx, rpc, "agent.session.attach", map[string]any{"session_id": sessionID, "hydrate": true}, &res)
	var said []string
	for _, turn := range res.Turns {
		for _, item := range turn.Items {
			if item.Kind == "user" && !agentproto.IsSystemEventPrompt(item.Text) {
				said = append(said, item.Text)
			}
		}
	}
	return said
}

func smallFixMessage(b *flowBench, prompt string, extra map[string]any) map[string]any {
	params := map[string]any{
		"project_id": b.projectID, "engine": agentproto.EngineFake,
		"initial_turn": map[string]any{"prompt": prompt, "attachments": []string{"/tmp/shots/title.png"}, "skip_translation": true},
		"workflow":     agentproto.FlowBegin{Template: flow.BuiltInSmallFix, Folder: agentproto.FlowFolderOwn, Change: "msg-1"},
	}
	for k, v := range extra {
		params[k] = v
	}
	return params
}

// TestAMessageStartsAWorkflow: the user writes what they want in a new chat
// with a Workflow on. The chat keeps the message, the run belongs to it, both
// work in one folder, and the chat's agent gets no turn for it: it learns of
// the message with its next one (docs/specs/workflows.md 4.7).
func TestAMessageStartsAWorkflow(t *testing.T) {
	b := newFlowBench(t)
	b.hs.engine.setHold(true)
	const words = "Fix the typo in the title."
	var began startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", smallFixMessage(b, words, nil), &began)
	chat, f := began.Session, b.run(began.Flow.ID)
	if f.Owner.Kind != agentproto.FlowOwnerChat || f.Owner.ID != chat.ID || f.Wanted != words || !f.Worktree {
		t.Fatalf("the run: owner %+v, wanted %q, worktree %v", f.Owner, f.Wanted, f.Worktree)
	}
	if chat.Status != "idle" || chat.WorktreePath != f.Folder || chat.Branch != f.Branch {
		t.Fatalf("the chat is %s in %q on %q; the run in %q on %q", chat.Status, chat.WorktreePath, chat.Branch, f.Folder, f.Branch)
	}
	if began.Message.Item.ClientMessageID != "msg-1" || began.Message.Item.Source != agentproto.TurnItemSourceFlowStart || began.Message.Item.Text != words || !slices.Equal(began.Message.Item.Attachments, []string{"/tmp/shots/title.png"}) {
		t.Fatalf("the message: %+v", began.Message.Item)
	}
	if records, err := b.hs.agent.Flows().Records(f.ID, 0); err != nil || records[0].By.Kind != agentproto.IssueByPerson {
		t.Fatalf("started by %+v, %v", records, err)
	}

	builder := b.working(f.ID, "build", 1)
	if _, brief := b.lastTurnOf(builder); !strings.Contains(brief, words) || !strings.Contains(brief, "/tmp/shots/title.png") {
		t.Fatalf("the node is not told what the user wants, with their file:\n%s", brief)
	}
	if told := b.toldTo(chat.ID); len(told) != 0 {
		t.Fatalf("the chat's agent got a turn: %q", told)
	}
	if said := userWords(t, b.ctx, b.hs.rpc, chat.ID); !slices.Equal(said, []string{words}) {
		t.Fatalf("the chat says %q", said)
	}

	// The agent hears of the message once, with what the user says next.
	b.hs.engine.setHold(false)
	say := func(prompt string) string {
		callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": prompt, "skip_translation": true}, nil)
		eventually(t, "the chat's turn to settle", func() bool { return b.hs.idle(chat.ID) })
		_, context := b.lastTurnOf(chat.ID)
		return context
	}
	if context := say("How does it stand?"); !strings.Contains(context, "<kong_workflow>") || !strings.Contains(context, f.ID) || !strings.Contains(context, words) || !strings.Contains(context, "do not do it here") {
		t.Fatalf("the agent is not told of the message:\n%s", context)
	}
	if context := say("And now?"); strings.Contains(context, words) || strings.Contains(context, "do not do it here") {
		t.Fatalf("the agent is told of the message twice:\n%s", context)
	} else if !strings.Contains(context, "is under way") || !strings.Contains(context, f.ID) {
		t.Fatalf("the agent does not know of the run while it is under way:\n%s", context)
	}
	if said := userWords(t, b.ctx, b.hs.rpc, chat.ID); !slices.Equal(said, []string{words, "How does it stand?", "And now?"}) {
		t.Fatalf("the chat says %q", said)
	}
}

// TestAMessageStartsAWorkflowInAChat: the same in a chat that exists. It
// starts once however often it is sent, and a run that asks the user shows on
// the chat until they answer.
func TestAMessageStartsAWorkflowInAChat(t *testing.T) {
	b := newFlowBench(t)
	var created startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	params := map[string]any{
		"session_id": chat.ID, "client_message_id": "msg-1", "message": map[string]any{"prompt": "Look at it."},
		"workflow": agentproto.FlowBegin{Name: "Look", Folder: agentproto.FlowFolderProject, Drawing: &agentproto.FlowDrawing{
			Nodes: []agentproto.FlowNode{
				{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
				{ID: "accept", Kind: agentproto.FlowNodeAsk, Name: "You accept", Work: "Is it right?"},
				{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
			},
			Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: agentproto.FlowExitOK, To: "accept"}, {ID: "b", From: "accept", Exit: agentproto.FlowExitOK, To: "end"}},
		}},
	}
	var first, again startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin_in_chat", params, &first)
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin_in_chat", params, &again)
	if first.Flow.ID == "" || again.Flow.ID != first.Flow.ID || again.Message.Item.ID != first.Message.Item.ID || len(b.hs.agent.Flows().Flows()) != 1 {
		t.Fatalf("sent twice, it started %q and %q", first.Flow.ID, again.Flow.ID)
	}
	if first.Session.WorktreePath != chat.WorktreePath {
		t.Fatalf("the chat moved to %q", first.Session.WorktreePath)
	}
	waiting := func() int {
		index := b.hs.agent.Index()
		i := slices.IndexFunc(index.Sessions, func(s agentproto.Session) bool { return s.ID == chat.ID })
		return index.Sessions[i].FlowsWaiting
	}
	eventually(t, "the chat to show that its run asks", func() bool { return waiting() == 1 })
	b.must("", map[string]any{"action": "answer", "run": first.Flow.ID, "node": "You accept", "exit": "ok"})
	eventually(t, "the chat to show that nothing asks", func() bool { return waiting() == 0 })
}

// TestAWorkflowFromTheChatOfATaskCountsForTheTask: a task is handed to a
// Workflow in the message box of a chat that works on it. The run belongs to
// the chat, which shows what it asks, and counts for the task: the task links
// it, is at its stage, and takes no second one beside it.
func TestAWorkflowFromTheChatOfATaskCountsForTheTask(t *testing.T) {
	b := newFlowBench(t)
	b.hs.engine.setHold(true)
	var made agentproto.IssueOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.issue.create", agentproto.IssueCreateInput{Change: "make-1", Open: agentproto.IssueOpen{Title: "The title has a typo"}}, &made)
	ref := agentproto.IssueRef{ID: made.Issue.ID, Title: made.Issue.Title}
	params := smallFixMessage(b, "The title has a typo", map[string]any{"issue": ref})
	var began startedByMessage
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", params, &began)
	chat, f := began.Session, b.run(began.Flow.ID)
	if task, ok := f.Owner.ForTask(); f.Owner.Kind != agentproto.FlowOwnerChat || f.Owner.ID != chat.ID || !ok || task.ID != ref.ID {
		t.Fatalf("the run belongs to %+v", f.Owner)
	}
	task := func() agentproto.Issue {
		var out agentproto.IssueOutput
		callInto(t, b.ctx, b.hs.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: ref.ID}, &out)
		return out.Issue
	}
	links := func(kind, id string) bool {
		return slices.ContainsFunc(task().Links, func(l agentproto.ResourceLink) bool {
			return l.Kind == kind && l.ID == id && l.Relation == agentproto.RelationWorksOn
		})
	}
	eventually(t, "the task to link the run and be at its stage", func() bool {
		return links(agentproto.ResourceFlow, f.ID) && task().Stage == agentproto.IssueStageBuild
	})
	builder, _, ok := b.hs.agent.Store().FindSession(b.working(f.ID, "build", 1))
	if !ok || builder.Lineage.SpawnedBySessionID != chat.ID || builder.Issue == nil || builder.Issue.ID != ref.ID {
		t.Fatalf("the chat of the node: %+v", builder)
	}
	params["workflow"] = agentproto.FlowBegin{Template: flow.BuiltInSmallFix, Folder: agentproto.FlowFolderOwn, Change: "msg-2"}
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.session.create", params); err == nil || !strings.Contains(err.Error(), f.ID) {
		t.Fatalf("a second run beside it: %v", err)
	}
	if got := b.hs.agent.Flows().OfOwner(agentproto.FlowOwnerTask, "", ref.ID); len(got) != 1 {
		t.Fatalf("the task has %d runs", len(got))
	}
}

// TestAWorkflowThatCannotStartLeavesNoChat: what the user wrote goes back to
// their message box, and no empty chat stays behind.
func TestAWorkflowThatCannotStartLeavesNoChat(t *testing.T) {
	b := newFlowBench(t)
	params := smallFixMessage(b, "Fix it.", map[string]any{"workflow": agentproto.FlowBegin{Template: "gone", Change: "msg-1"}})
	if _, err := b.hs.rpc.CallRaw(b.ctx, "agent.session.create", params); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("a Workflow that is gone: %v", err)
	}
	if left := b.hs.agent.Index().Sessions; len(left) != 0 {
		t.Fatalf("%d chats stay behind: %+v", len(left), left)
	}
}

// TestAMessageStartsAWorkflowElsewhere: the project is on another computer.
// The run starts there, the chat and the message stay here.
func TestAMessageStartsAWorkflowElsewhere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	p, hands, template := releasePair(t, ctx)
	// The Workflow is one of the chat's computer: it goes along.
	drawing := releaseWorkflow().Drawing
	params := map[string]any{
		"project_id": p.projectID, "project_host": p.project.hostID, "engine": agentproto.EngineFake,
		"initial_turn": map[string]any{"prompt": "Release the export.", "skip_translation": true},
		"workflow":     agentproto.FlowBegin{Template: template, TemplateHome: p.chat.hostID, Version: 1, Drawing: &drawing, Folder: agentproto.FlowFolderOwn, Change: "msg-1"},
	}
	var began startedByMessage
	callInto(t, ctx, p.chat.rpc, "agent.session.create", params, &began)
	id := began.Flow.ID
	if len(p.chat.agent.Flows().Flows()) != 0 || began.Flow.Home != p.project.hostID {
		t.Fatalf("it started at %q", began.Flow.Home)
	}
	f := p.run(t, hands, id, "the run to ask", func(f agentproto.Flow) bool { return f.State == agentproto.FlowWaiting })
	if f.Owner.Device != p.chat.hostID || f.Owner.ID != began.Session.ID || f.TemplateHome != p.chat.hostID || f.Wanted != "Release the export." {
		t.Fatalf("it belongs to %+v, from %q, for %q", f.Owner, f.TemplateHome, f.Wanted)
	}
	if sess := p.session(t, began.Session.ID); sess.WorktreePath != f.Folder || sess.ProjectHost != p.project.hostID {
		t.Fatalf("the chat works in %q on %q; the run in %q", sess.WorktreePath, sess.ProjectHost, f.Folder)
	}
	waiting := func() int {
		index := p.chat.agent.Index()
		i := slices.IndexFunc(index.Sessions, func(s agentproto.Session) bool { return s.ID == began.Session.ID })
		return index.Sessions[i].FlowsWaiting
	}
	eventually(t, "the chat to show that its run asks", func() bool { return waiting() == 1 })
	if said := userWords(t, ctx, p.chat.rpc, began.Session.ID); !slices.Contains(said, "Release the export.") {
		t.Fatalf("the chat says %q", said)
	}
	callInto(t, ctx, p.chat.rpc, "agent.flow.answer_in_chat", map[string]any{
		"session_id": began.Session.ID, "client_message_id": "msg-2", "message": map[string]any{"prompt": "Good."},
		"answer": agentproto.FlowAnswerInChat{Home: p.project.hostID, Act: agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoAnswer, Node: "accept", Exit: agentproto.FlowExitOK}},
	}, nil)
	p.run(t, hands, id, "the run to end", isOver)
	eventually(t, "the chat to show that nothing asks", func() bool { return waiting() == 0 })
}
