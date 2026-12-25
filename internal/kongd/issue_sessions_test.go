//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

// issueBench has tasks on the project's computer and chats on the other one.
type issueBench struct {
	*chatHomePair
	t   *testing.T
	ctx context.Context
	n   int
}

func newIssueBench(t *testing.T) *issueBench {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return &issueBench{chatHomePair: newChatHomePair(t, ctx), t: t, ctx: ctx}
}

func (b *issueBench) make(on *homeServer, title string, records ...agentproto.IssueRecord) agentproto.Issue {
	b.t.Helper()
	b.n++
	var out agentproto.IssueOutput
	callInto(b.t, b.ctx, on.rpc, "agent.issue.create", agentproto.IssueCreateInput{
		Change: fmt.Sprintf("make-%d", b.n), Open: agentproto.IssueOpen{Title: title}, Records: records,
	}, &out)
	return out.Issue
}

func (b *issueBench) change(on *homeServer, id string, records ...agentproto.IssueRecord) agentproto.Issue {
	b.t.Helper()
	b.n++
	var out agentproto.IssueOutput
	callInto(b.t, b.ctx, on.rpc, "agent.issue.change", agentproto.IssueChangeInput{ID: id, Change: fmt.Sprintf("change-%d", b.n), Records: records}, &out)
	return out.Issue
}

func (b *issueBench) issue(on *homeServer, id string) agentproto.Issue {
	b.t.Helper()
	var out agentproto.IssueOutput
	callInto(b.t, b.ctx, on.rpc, "agent.issue.get", agentproto.IssueGetInput{ID: id}, &out)
	return out.Issue
}

// link is the task's link to a chat, once it is as wanted.
func (b *issueBench) link(on *homeServer, id, sessionID, what string, ok func(agentproto.ResourceLink) bool) agentproto.ResourceLink {
	b.t.Helper()
	var last agentproto.ResourceLink
	eventually(b.t, what, func() bool {
		for _, l := range b.issue(on, id).Links {
			if l.Kind == agentproto.ResourceSession && l.ID == sessionID {
				last = l
				return ok(l)
			}
		}
		return false
	})
	return last
}

func (b *issueBench) unlinked(on *homeServer, id, sessionID string) {
	b.t.Helper()
	eventually(b.t, "the link to be gone", func() bool {
		return !slices.ContainsFunc(b.issue(on, id).Links, func(l agentproto.ResourceLink) bool { return l.ID == sessionID })
	})
}

// told is what the last turn of the chat's computer carried of a task.
func (b *issueBench) told() string {
	b.chat.engine.mu.Lock()
	defer b.chat.engine.mu.Unlock()
	return taskNotes(b.chat.engine.turns)
}

// reminder is what every later turn says of the task, also when nothing on it is
// new.
const reminder = "Keep the task up to date"

// taskNotes is what the last message of a list carried of a task, but for the
// reminder.
func taskNotes(sent []agentsvc.ProviderTurnRequest) string {
	if len(sent) == 0 {
		return ""
	}
	last := sent[len(sent)-1]
	var out []string
	for _, c := range append(slices.Clone(last.AppendContext), last.UserTurnContext...) {
		if strings.Contains(c, "kong_task") && !strings.Contains(c, reminder) {
			out = append(out, c)
		}
	}
	return strings.Join(out, "\n")
}

func decide(text string) agentproto.IssueRecord {
	yes := true
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text, Decision: &yes}}
}

func anyLink(agentproto.ResourceLink) bool { return true }

// TestChatWorksOnATaskElsewhere: a chat on one computer and its task on
// another, from the message that names it until the user takes it off.
func TestChatWorksOnATaskElsewhere(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the sign-in crash", decide("Keep the old page"))
	home := b.project.hostID // what the bench calls it

	chat := b.create(t, b.ctx, nil)
	b.send(t, b.ctx, chat.ID, "Say hello")
	if got := b.told(); got != "" {
		t.Errorf("a chat without a task is told:\n%s", got)
	}

	b.send(t, b.ctx, chat.ID, fmt.Sprintf("Look into T-%d %s, please", is.Number, home))
	got := b.told()
	for _, want := range []string{fmt.Sprintf("T-%d · ", is.Number), "Fix the sign-in crash", "Keep the old page"} {
		if !strings.Contains(got, want) {
			t.Errorf("the brief lacks %q:\n%s", want, got)
		}
	}
	link := b.link(b.project, is.ID, chat.ID, "the link with the state after the turn", func(l agentproto.ResourceLink) bool {
		return l.State == agentproto.SeenIdle
	})
	if link.Relation != agentproto.RelationWorksOn || link.Device != b.chat.hostID || link.By.Kind != agentproto.IssueByPerson || link.Why == "" ||
		len(link.Spans) != 1 || link.Spans[0].FromMs == 0 || !link.Current() {
		t.Errorf("the link is %+v", link)
	}

	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("nothing changed, and the chat is told:\n%s", got)
	}
	b.chat.engine.mu.Lock()
	last := b.chat.engine.turns[len(b.chat.engine.turns)-1]
	b.chat.engine.mu.Unlock()
	if all := strings.Join(append(slices.Clone(last.AppendContext), last.UserTurnContext...), "\n"); strings.Count(all, reminder) != 1 {
		t.Errorf("a later turn does not remind the chat of its task:\n%s", all)
	}
	b.change(b.project, is.ID, decide("Ship on Friday"))
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); !strings.Contains(got, "Ship on Friday") || strings.Contains(got, "old page") {
		t.Errorf("the chat is told of a new decision as:\n%s", got)
	}

	// Both computers start again: nothing is told twice.
	b.restart(t, b.ctx, &b.chat)
	b.restart(t, b.ctx, &b.project)
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("after a restart the chat is told again:\n%s", got)
	}

	// A copy goes on with the task and knows what the chat knew.
	var forked struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.chat.rpc, "agent.session.fork", map[string]any{"session_id": chat.ID}, &forked)
	if forked.Session.Issue == nil || forked.Session.Issue.ID != is.ID {
		t.Fatalf("the copy works on %+v", forked.Session.Issue)
	}
	b.link(b.project, is.ID, forked.Session.ID, "the link of the copy", anyLink)
	b.send(t, b.ctx, forked.Session.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("the copy is told again:\n%s", got)
	}

	// Another task takes its place. The first keeps its stretch.
	second := b.make(b.chat, "Rename the button")
	var bound agentproto.IssueBindOutput
	callInto(t, b.ctx, b.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: chat.ID, Issue: agentproto.IssueRef{ID: second.ID}}, &bound)
	if bound.Session.Issue == nil || bound.Session.Issue.Number != second.Number || bound.Session.Issue.Device != b.chat.hostID {
		t.Fatalf("the chat works on %+v", bound.Session.Issue)
	}
	b.link(b.project, is.ID, chat.ID, "the end of the first stretch", func(l agentproto.ResourceLink) bool { return !l.Current() })
	b.link(b.chat, second.ID, chat.ID, "the link of the second task", agentproto.ResourceLink.Current)

	// It never got to work on it, so nothing stays there.
	callInto(t, b.ctx, b.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: chat.ID, Issue: is.Ref()}, nil)
	b.unlinked(b.chat, second.ID, chat.ID)
	back := b.link(b.project, is.ID, chat.ID, "the second stretch", agentproto.ResourceLink.Current)
	if len(back.Spans) != 2 {
		t.Errorf("the chat came back to the task with the stretches %+v", back.Spans)
	}

	// The user takes the chat off on the task's own page.
	b.change(b.project, is.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{LinkID: back.LinkID}})
	b.send(t, b.ctx, chat.ID, "Go on")
	if sess := b.session(t, chat.ID); sess.Issue != nil || b.told() != "" {
		t.Errorf("the chat still works on %+v and is told:\n%s", sess.Issue, b.told())
	}
}

// TestTaskNamedInARunningTurn: a message sent into a running turn that names a
// task has the chat take it up, and its agent hears of it once.
func TestTaskNamedInARunningTurn(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the sign-in crash")
	chat := b.create(t, b.ctx, nil)
	engine := b.chat.engine
	steer := func(prompt string) string {
		t.Helper()
		callInto(t, b.ctx, b.chat.rpc, "agent.turn.steer", map[string]any{"session_id": chat.ID, "prompt": prompt, "skip_translation": true}, nil)
		engine.mu.Lock()
		defer engine.mu.Unlock()
		if len(engine.steers) == 0 || !strings.Contains(engine.steers[len(engine.steers)-1].Prompt, prompt) {
			t.Fatalf("the running turn did not get %q", prompt)
		}
		return taskNotes(engine.steers)
	}
	engine.setHold(true)
	callInto(t, b.ctx, b.chat.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "Look around", "skip_translation": true}, nil)
	name := fmt.Sprintf("T-%d %s", is.Number, b.project.hostID)
	if got := steer("This is for " + name); !strings.Contains(got, "Fix the sign-in crash") {
		t.Errorf("the message that names the task carries:\n%s", got)
	}
	if got := steer("Still for " + name); got != "" {
		t.Errorf("a second message for the same task carries:\n%s", got)
	}
	b.link(b.project, is.ID, chat.ID, "the link", func(l agentproto.ResourceLink) bool {
		return l.By.Kind == agentproto.IssueByPerson && l.Current()
	})
	engine.setHold(false)
	engine.endHeldTurn("completed")
	eventually(t, "the turn to end", func() bool { return !b.chat.agent.HasActiveTurn(chat.ID) })
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("the next turn tells of the task again:\n%s", got)
	}
}

// TestChatStartedForATask: an agent that starts a chat for a task it names
// links that chat to it, and not to its own task.
func TestChatStartedForATask(t *testing.T) {
	b := newIssueBench(t)
	own, other := b.make(b.chat, "Fix the crash"), b.make(b.project, "Rename the button")
	chat := b.create(t, b.ctx, map[string]any{"title": "Morning"})
	callInto(t, b.ctx, b.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: chat.ID, Issue: own.Ref()}, nil)
	start := func(prompt string) string {
		t.Helper()
		out, err := b.chat.call(t, b.ctx, chat.ID, ctrlmcp.ToolSessionStart, map[string]any{"title": "Part", "prompt": prompt})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := out["session_id"].(string)
		return id
	}
	same := b.link(b.chat, own.ID, start("Write the test"), "the link of a chat for the same task", anyLink)
	named := b.link(b.project, other.ID, start("Do "+agentproto.IssueURI(other.Ref())), "the link of a chat for the named task", anyLink)
	for _, l := range []agentproto.ResourceLink{same, named} {
		if l.By.Kind != agentproto.IssueByKong || !strings.Contains(l.Why, "Morning") {
			t.Errorf("the link says %q by %s", l.Why, l.By.Kind)
		}
	}
}

// TestTaskHomeOutOfReach: a chat goes on while its task's computer is off, and
// what happened meanwhile arrives when it is back.
func TestTaskHomeOutOfReach(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the crash")
	// The chat's own project is on its computer.
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, b.ctx, b.chat.rpc, "agent.project.add", map[string]any{"name": "Site", "root_path": t.TempDir()}, &added)
	chat := b.create(t, b.ctx, map[string]any{"project_id": added.Project.ID, "project_host": ""})
	b.project.stop()
	eventually(t, "the link between the servers to end", func() bool { return !b.chat.sees(b.project) })

	callInto(t, b.ctx, b.chat.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: chat.ID, Issue: is.Ref()}, nil)
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); !strings.Contains(got, "Fix the crash") || !strings.Contains(got, "cannot be reached") {
		t.Errorf("the chat is told of a task out of reach as:\n%s", got)
	}
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); got != "" {
		t.Errorf("the chat is told a second time that it is out of reach:\n%s", got)
	}

	b.project = startHomeServer(t, b.ctx, b.project.dir, b.project.mounts)
	b.linkUp(t, b.ctx)
	b.link(b.project, is.ID, chat.ID, "the link that waited", func(l agentproto.ResourceLink) bool { return l.State == agentproto.SeenIdle })
	b.send(t, b.ctx, chat.ID, "Go on")
	if got := b.told(); !strings.Contains(got, "Keep the task true") {
		t.Errorf("the first turn with the task in reach is told:\n%s", got)
	}
}

// TestChatFollowsAMovedTask: the task moves to the chat's computer, and the
// chat and a note that was on its way find it there.
func TestChatFollowsAMovedTask(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the crash")
	var made struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.chat.rpc, "agent.session.create", map[string]any{
		"project_id": b.projectID, "project_host": b.project.hostID, "engine": agentproto.EngineFake, "title": "Chat", "issue": is.Ref(),
	}, &made)
	b.link(b.project, is.ID, made.Session.ID, "the link", anyLink)

	callInto(t, b.ctx, b.project.rpc, "agent.issue.move", agentproto.IssueMoveInput{ID: is.ID, Change: "move", To: b.chat.hostID}, nil)
	b.send(t, b.ctx, made.Session.ID, "Go on")
	b.link(b.chat, is.ID, made.Session.ID, "the state at the new home", func(l agentproto.ResourceLink) bool { return l.State == agentproto.SeenIdle })
	eventually(t, "the chat to know the new home", func() bool {
		if got := b.session(t, made.Session.ID).Issue; got != nil && got.Device == b.chat.hostID {
			return true
		}
		b.send(t, b.ctx, made.Session.ID, "Go on")
		return false
	})

	// Undone, the task shows nothing of the chat.
	callInto(t, b.ctx, b.chat.rpc, "agent.issue.unbind", agentproto.IssueUnbindInput{SessionID: made.Session.ID, Undo: true}, nil)
	b.unlinked(b.chat, is.ID, made.Session.ID)
}
