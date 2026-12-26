package agentsvc

import (
	"context"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

// A chat takes up the task its user names, and not one that only stands in what
// they quote: a question about an answer had the chat work on whatever task the
// answer had mentioned (docs/specs/tasks.md 3.4).
func TestAQuoteNamesNoTask(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	proj, _, err := svc.AddProject("Demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, person := context.Background(), agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	var ids []string
	for _, title := range []string{"The pipeline", "The ledger"} {
		is, err := svc.CreateIssue(ctx, title, person, agentproto.IssueOpen{Title: title}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, is.ID)
	}
	quote := func(comment string) string {
		c, ok := citation.Selector("The pictures belong to T-1, I think.", 0, 28)
		if !ok {
			t.Fatal("nothing to quote")
		}
		c.EnvironmentID, c.ThreadID, c.MessageID = "local", "sess-1", "msg-1"
		if comment != "" {
			c = citation.WithComment(c, comment)
		}
		return citation.ExpandForProvider(citation.Serialize(c) + " ")
	}
	for _, one := range []struct{ name, prompt, want string }{
		{"named", "Go on with T-1", ids[0]},
		{"quoted", quote(""), ""},
		{"quoted, with a comment", quote("Show it only when it is there"), ""},
		{"named in the comment on a quote", quote("No, to T-2"), ids[1]},
	} {
		sess, _, err := svc.CreateSession(proj.ID, one.name, "", "")
		if err != nil {
			t.Fatal(err)
		}
		got, _ := svc.takeUpNamedIssue(ctx, sess, one.prompt)
		id := ""
		if got.Issue != nil {
			id = got.Issue.ID
		}
		if id != one.want {
			t.Errorf("%s: the chat works on %q, want %q; it was sent %q", one.name, id, one.want, one.prompt)
		}
	}
}
