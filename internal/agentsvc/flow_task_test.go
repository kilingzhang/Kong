//go:build !ios && !android

package agentsvc

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/issues"
)

// TestRunsBelongToTheStretchTheyBeganIn: when a chat is sorted into tasks, each
// run under way counts for the task whose stretch it began in, and one the
// user tied to another task stays with that one. Taking the sorting back takes
// that back too.
func TestRunsBelongToTheStretchTheyBeganIn(t *testing.T) {
	p := newFlowPlaces(t)
	chat := p.chat(t, p.project(t, "Kong").ID, "Two things")
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}, {ID: "ask", Kind: agentproto.FlowNodeAsk, Name: "Ask", Work: "Well?"}, {ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"}},
		Wires: []agentproto.FlowWire{{ID: "a", From: "start", Exit: agentproto.FlowExitOK, To: "ask"}, {ID: "b", From: "ask", Exit: agentproto.FlowExitOK, To: "end"}},
	}
	begin := func(change string, task agentproto.IssueRef) agentproto.Flow {
		t.Helper()
		f, err := p.Flows().Start(change, you, nil, agentproto.FlowStart{Name: change, Drawing: drawing, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Task: task}})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a, b, c := agentproto.IssueRef{Device: "mac", ID: "a"}, agentproto.IssueRef{Device: "mac", ID: "b"}, agentproto.IssueRef{Device: "mac", ID: "c"}
	early := begin("early", agentproto.IssueRef{})
	other := begin("other", c)
	middle := max(early.StartedAtMs, other.StartedAtMs) + 1
	counts := func(want map[string]string) {
		t.Helper()
		for id, task := range want {
			f, err := p.Flows().Flow(id)
			if err != nil {
				t.Fatal(err)
			}
			if ref, _ := f.Owner.ForTask(); ref.ID != task {
				t.Errorf("%s counts for %q, want %q", f.Name, ref.ID, task)
			}
		}
	}
	to := []issues.Owned{{Issue: a, Span: agentproto.IssueSpan{ToMs: middle}}, {Issue: b, Span: agentproto.IssueSpan{FromMs: middle}}}
	p.runsInStretches(chat, nil, to)
	counts(map[string]string{early.ID: "a", other.ID: "c"})
	p.runsInStretches(chat, to, []issues.Owned{{Issue: b, Span: agentproto.IssueSpan{}}})
	counts(map[string]string{early.ID: "b", other.ID: "c"})
	p.runsInStretches(chat, []issues.Owned{{Issue: b, Span: agentproto.IssueSpan{}}}, nil)
	counts(map[string]string{early.ID: "", other.ID: "c"})

	// A run that is over stays where it was when its chat turns to another task.
	if _, _, err := p.Flows().Do(early.ID, "end", you, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	p.runsInStretches(chat, nil, to)
	counts(map[string]string{early.ID: ""})
}

func TestAFindingAsATask(t *testing.T) {
	for _, tc := range []struct {
		finding            agentproto.FlowFinding
		title, description string
	}{
		{agentproto.FlowFinding{Text: "The word is too long."}, "The word is too long", ""},
		{agentproto.FlowFinding{Text: "退出后旧的登录还在。换一个账号会看到上一个人的数据。", Where: "auth/session.go:40"}, "退出后旧的登录还在", "退出后旧的登录还在。换一个账号会看到上一个人的数据。\n\n`auth/session.go:40`"},
		{
			agentproto.FlowFinding{Text: "The test reads the notes with open(...).read() without closing the file, which warns in every run."},
			"The test reads the notes with open(...).read() without closing the file",
			"The test reads the notes with open(...).read() without closing the file, which warns in every run.",
		},
		{agentproto.FlowFinding{Text: "It fails", Output: "a\n```\nb"}, "It fails", "````\na\n```\nb\n````"},
	} {
		if title, description := findingAsIssue(tc.finding); title != tc.title || description != tc.description {
			t.Errorf("%q became %q with %q", tc.finding.Text, title, description)
		}
	}
}
