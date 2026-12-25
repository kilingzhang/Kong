//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// taskAnswer is what the task tool answers, as far as the tests read it.
type taskAnswer struct {
	Link, Before string
	Task         string   `json:"task"`
	Address      string   `json:"address"`
	Title        string   `json:"title"`
	Done         string   `json:"done"`
	Note         string   `json:"note"`
	State        string   `json:"state"`
	Doing        string   `json:"doing"`
	Labels       []string `json:"labels"`
	Tasks        []struct {
		Task  string `json:"task"`
		Holds string `json:"holds"`
	} `json:"tasks"`
	NotAnswered []string        `json:"computers_not_answered"`
	Linked      json.RawMessage `json:"linked"`
	raw         string
}

// task uses the tool as a chat of a computer does, or as the user without one.
func (b *issueBench) task(on *homeServer, sessionID string, args map[string]any) (taskAnswer, error) {
	b.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		b.t.Fatal(err)
	}
	var res agentproto.CapabilityInvokeResult
	reply, err := on.rpc.CallRaw(b.ctx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: agentproto.CtrlMCPToolTask, SessionID: sessionID, Args: raw})
	if err != nil {
		return taskAnswer{}, err
	}
	out := taskAnswer{}
	if json.Unmarshal(reply, &res) == nil && len(res.Result) > 0 {
		reply = res.Result
	}
	out.raw = string(reply)
	return out, json.Unmarshal(reply, &out)
}

func (b *issueBench) mustTask(on *homeServer, sessionID string, args map[string]any) taskAnswer {
	b.t.Helper()
	out, err := b.task(on, sessionID, args)
	if err != nil {
		b.t.Fatalf("task %v: %v", args, err)
	}
	return out
}

func (b *issueBench) taskRefused(on *homeServer, sessionID, why string, args map[string]any) {
	b.t.Helper()
	if out, err := b.task(on, sessionID, args); err == nil || !strings.Contains(err.Error(), why) {
		b.t.Errorf("task %v answers %s, %v; want a refusal that says %q", args, out.raw, err, why)
	}
}

// TestAgentReadsBeforeItWrites: a chat writes the description of its task only
// when it knows all of the one that stands, and leaves a closed task alone.
func TestAgentReadsBeforeItWrites(t *testing.T) {
	b := newIssueBench(t)
	far := b.make(b.project, "Fix the sign-in crash")
	name := agentproto.IssueURI(far.Ref())
	chat := b.create(t, b.ctx, nil)
	b.send(t, b.ctx, chat.ID, "Take it on. And open it again when I closed it.")
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "task": name})
	byUser := func(args map[string]any) {
		args["action"], args["task"] = "update", name
		b.mustTask(b.project, "", args)
	}
	text := func() string { return b.issue(b.project, far.ID).Description }
	write := func(to string) map[string]any { return map[string]any{"action": "update", "description": to} }

	long := strings.Repeat("What was found so far. ", 60)
	byUser(map[string]any{"description": long})
	b.taskRefused(b.chat, chat.ID, "only the beginning of the description", write("Short"))
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "title": "A title needs no reading"})
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "read"})
	byUser(map[string]any{"description": long + "And one thing more."})
	b.taskRefused(b.chat, chat.ID, "changed since this chat read the task", write("Short"))
	if text() != long+"And one thing more." {
		t.Fatalf("what the user added is gone: %q", text())
	}
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "read"})
	b.mustTask(b.chat, chat.ID, write("Short, with one thing more"))
	b.mustTask(b.chat, chat.ID, write("Shorter, with one thing more"))
	if text() != "Shorter, with one thing more" {
		t.Errorf("the chat that read it wrote %q", text())
	}

	byUser(map[string]any{"state": "completed"})
	b.taskRefused(b.chat, chat.ID, "closed", map[string]any{"action": "update", "stage": "test"})
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "stage": "test", "state": "open", "said": "open it again"})
	if got := b.issue(b.project, far.ID); got.State != agentproto.IssueOpenState || got.Stage != "test" {
		t.Errorf("opened again it is %s at %q", got.State, got.Stage)
	}
}

// TestAgentUsesTasks: what an agent finds, makes, and changes, and what it
// needs the user's word for.
func TestAgentUsesTasks(t *testing.T) {
	b := newIssueBench(t)
	far := b.make(b.project, "Fix the sign-in crash")
	farName := agentproto.IssueURI(far.Ref())
	chat := b.create(t, b.ctx, nil)
	b.send(t, b.ctx, chat.ID, "Make a task for the slow start, please.  And close the old one: it is   done.")

	// It makes a task here. The chat it was made in is linked, and does not work
	// on it.
	made := b.mustTask(b.chat, chat.ID, map[string]any{"action": "create", "title": "Start faster", "description": "- [ ] Measure\n- [ ] Fix", "labels": []string{"speed"}})
	ref, ok := agentproto.ParseIssueURI(made.Address)
	if !ok || ref.Device != b.chat.hostID || !strings.HasPrefix(made.Task, "T-") {
		t.Fatalf("made %+v", made)
	}
	is := b.issue(b.chat, ref.ID)
	if is.By.Kind != agentproto.IssueBySession || is.By.ID != chat.ID || is.Project == nil || is.Project.ID != b.projectID {
		t.Errorf("the task is by %+v in project %+v", is.By, is.Project)
	}
	if len(is.Links) != 1 || is.Links[0].ID != chat.ID || is.Links[0].Relation != agentproto.RelationMentions || b.session(t, chat.ID).Issue != nil {
		t.Errorf("a task made in a chat links %+v", is.Links)
	}

	// It finds the tasks of both computers.
	found := b.mustTask(b.chat, chat.ID, map[string]any{"action": "find"})
	if len(found.Tasks) != 2 || len(found.NotAnswered) != 0 {
		t.Errorf("find answers %s", found.raw)
	}
	if found = b.mustTask(b.chat, chat.ID, map[string]any{"action": "find", "query": "sign-in"}); len(found.Tasks) != 1 {
		t.Errorf("find by a word answers %s", found.raw)
	}
	if got := b.mustTask(b.chat, chat.ID, map[string]any{"action": "read", "task": farName}); got.Title != far.Title {
		t.Errorf("read answers %s", got.raw)
	}
	// Both computers of the bench have this one's name.
	b.taskRefused(b.chat, chat.ID, farName, map[string]any{"action": "read", "task": fmt.Sprintf("T-%d", far.Number)})
	b.taskRefused(b.chat, chat.ID, "works on no task", map[string]any{"action": "comment", "text": "Found it"})

	// It works on the far task, and then needs no name for it.
	if got := b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "task": farName}); !strings.Contains(got.Note, "from now on") {
		t.Errorf("link answers %s", got.raw)
	}
	link := b.link(b.project, far.ID, chat.ID, "the link", agentproto.ResourceLink.Current)
	if link.Relation != agentproto.RelationWorksOn || link.By.Kind != agentproto.IssueBySession {
		t.Errorf("the link is %+v", link)
	}
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "comment", "text": "The token is empty"})
	b.mustTask(b.chat, chat.ID, map[string]any{
		"action": "update", "stage": "build", "priority": "high", "labels": []string{"phone"}, "project_id": "this",
		"title": "Fix the crash at sign-in", "description": "The token is empty after a restart.",
	})
	got := b.issue(b.project, far.ID)
	if got.Stage != "build" || got.Priority != "high" || got.Title != "Fix the crash at sign-in" || got.Description != "The token is empty after a restart." ||
		len(got.Labels) != 1 || got.Project == nil || got.Project.ID != b.projectID || len(got.Comments) != 1 || len(got.Proposals) != 0 {
		t.Errorf("after the agent's changes the task is %+v, with %d comments and %d proposals", got.IssueSummary, len(got.Comments), len(got.Proposals))
	}
	// Of a task it does not work on, it proposes the text.
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "task": made.Address, "title": "Start in a second"})
	if got := b.issue(b.chat, ref.ID); got.Title != "Start faster" || len(got.Proposals) != 1 {
		t.Errorf("the other task is %q with %d proposals", got.Title, len(got.Proposals))
	}
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "priority": "none"})
	if got := b.issue(b.project, far.ID); got.Priority != agentproto.IssuePriorityNone {
		t.Errorf("without a priority it is %q", got.Priority)
	}
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "task": made.Address, "done": []string{"Measure"}})
	if got := b.issue(b.chat, ref.ID); got.Ticked != 1 || got.Boxes != 2 {
		t.Errorf("%d of %d boxes are done", got.Ticked, got.Boxes)
	}

	// A merge request on a server the user is not signed in to is linked as what
	// its address says, and nobody is asked about it.
	answer := b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "resource": "https://git.example.invalid/a/b/-/merge_requests/3/diffs"})
	got = b.issue(b.project, far.ID)
	at := slices.IndexFunc(got.Links, func(l agentproto.ResourceLink) bool { return l.Kind == agentproto.ResourceRequest })
	if at < 0 || got.Links[at].LinkID != answer.Link || got.Links[at].Number != 3 || got.Links[at].Relation != agentproto.RelationRelated {
		t.Errorf("the links are %+v", got.Links)
	}

	// Only the user's word closes it.
	b.taskRefused(b.chat, chat.ID, "own words in said", map[string]any{"action": "update", "state": "completed"})
	b.taskRefused(b.chat, chat.ID, "did not write that", map[string]any{"action": "update", "state": "completed", "said": "close it"})
	b.taskRefused(b.chat, chat.ID, "did not write that", map[string]any{"action": "comment", "decision": true, "text": "x", "said": "The token is empty"})
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "update", "state": "completed", "said": "Close the old one: it is done."})
	if got := b.issue(b.project, far.ID); got.State != agentproto.IssueClosedState || got.ClosedAs != agentproto.IssueCompleted {
		t.Errorf("the task is %s as %s", got.State, got.ClosedAs)
	}

	// The user's own command needs no quote, and does not work for a chat.
	b.mustTask(b.chat, "", map[string]any{"action": "update", "task": farName, "state": "open"})
	if got := b.issue(b.project, far.ID); got.State != agentproto.IssueOpenState {
		t.Errorf("the task is %s", got.State)
	}
	b.taskRefused(b.chat, "", "confirmation", map[string]any{"action": "delete", "task": farName})

	// Undo takes the chat and what it linked away again.
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "unlink", "undo": true})
	b.unlinked(b.project, far.ID, chat.ID)
	if got := b.issue(b.project, far.ID); len(got.Links) != 0 {
		t.Errorf("after undo the task links %+v", got.Links)
	}
	if b.session(t, chat.ID).Issue != nil {
		t.Error("the chat still works on the task")
	}

	// When it goes from one task to another, the answer says from which.
	if got := b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "task": made.Address}); got.Before != "" {
		t.Errorf("link answers %s", got.raw)
	}
	if got := b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "task": farName}); got.Before != made.Address {
		t.Errorf("a second link answers %s", got.raw)
	}
}

// TestQuoteOfAChatAnotherStarted: the first message of a chat that an agent
// started is that agent's. What the user wrote in the chat before it counts.
func TestQuoteOfAChatAnotherStarted(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.chat, "Fix the crash")
	chat := b.create(t, b.ctx, nil)
	b.send(t, b.ctx, chat.ID, "Fix it and close the task when the tests pass")
	started, err := b.chat.call(t, b.ctx, chat.ID, ctrlmcp.ToolSessionStart, map[string]any{"title": "Fix", "prompt": "Fix the crash and reopen nothing"})
	if err != nil {
		t.Fatal(err)
	}
	child, _ := started["session_id"].(string)
	b.taskRefused(b.chat, child, "did not write that", map[string]any{
		"action": "update", "task": agentproto.IssueURI(is.Ref()), "state": "completed", "said": "Fix the crash and reopen nothing",
	})
	b.mustTask(b.chat, child, map[string]any{
		"action": "update", "task": agentproto.IssueURI(is.Ref()), "state": "completed", "said": "close the task when the tests pass",
	})
	got := b.issue(b.chat, is.ID)
	at := slices.IndexFunc(got.Timeline, func(e agentproto.IssueEvent) bool { return e.Kind == agentproto.IssueRecordClose })
	if got.State != agentproto.IssueClosedState || at < 0 {
		t.Fatalf("the task is %s with %+v", got.State, got.Timeline)
	}
}

// TestAgentWritesToATaskOutOfReach: what a chat writes to its own task waits,
// and arrives once. A change to any other task fails and says why.
func TestAgentWritesToATaskOutOfReach(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Fix the crash")
	other := b.make(b.project, "Another")
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, b.ctx, b.chat.rpc, "agent.project.add", map[string]any{"name": "Site", "root_path": t.TempDir()}, &added)
	chat := b.create(t, b.ctx, map[string]any{"project_id": added.Project.ID, "project_host": ""})
	b.mustTask(b.chat, chat.ID, map[string]any{"action": "link", "task": agentproto.IssueURI(is.Ref())})
	b.link(b.project, is.ID, chat.ID, "the link", anyLink)

	b.project.stop()
	eventually(t, "the link between the servers to end", func() bool { return !b.chat.sees(b.project) })
	if got := b.mustTask(b.chat, chat.ID, map[string]any{"action": "comment", "text": "Found it"}); !strings.Contains(got.Done, "kept until") {
		t.Errorf("a comment to a task out of reach answers %s", got.raw)
	}
	b.taskRefused(b.chat, chat.ID, "not connected", map[string]any{"action": "comment", "task": agentproto.IssueURI(other.Ref()), "text": "Found it"})

	b.project = startHomeServer(t, b.ctx, b.project.dir, b.project.mounts)
	b.linkUp(t, b.ctx)
	eventually(t, "the comment that waited", func() bool { return len(b.issue(b.project, is.ID).Comments) == 1 })
}

// TestStagesOfAProject gives a project its own stages, which the tasks of it
// have on every computer.
func TestStagesOfAProject(t *testing.T) {
	b := newIssueBench(t)
	chat := b.create(t, b.ctx, nil)
	b.send(t, b.ctx, chat.ID, "Make a task for the new poster, please.")

	set := func(stages ...string) error {
		return b.project.rpc.Call(b.ctx, "agent.project.issue_stages.set", map[string]any{"project_id": b.projectID, "stages": stages}, nil)
	}
	if err := set("Reference", " Model  sheet ", "Render", ""); err != nil {
		t.Fatal(err)
	}
	if err := set("Model", "model"); err == nil {
		t.Error("two stages of one name were taken")
	}
	eventually(t, "the other computer knows the stages", func() bool {
		made, err := b.task(b.chat, chat.ID, map[string]any{"action": "create", "title": "Poster", "stage": "model sheet"})
		if err != nil {
			return false
		}
		ref, _ := agentproto.ParseIssueURI(made.Address)
		return b.issue(b.chat, ref.ID).Stage == "Model sheet"
	})
	b.taskRefused(b.chat, chat.ID, "Reference, Model sheet, Render", map[string]any{"action": "create", "title": "Another", "stage": "deploy"})

	// Naming the usual ones is having none.
	if err := set(agentproto.DefaultIssueStages...); err != nil {
		t.Fatal(err)
	}
	var index agentproto.IndexSnapshot
	if err := b.project.rpc.Call(b.ctx, "agent.index.list", nil, &index); err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(index.Projects, func(p agentproto.Project) bool { return p.ID == b.projectID })
	if at < 0 || len(index.Projects[at].IssueStages) != 0 {
		t.Errorf("the project has %+v", index.Projects)
	}
}
