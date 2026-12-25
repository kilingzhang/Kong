//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/codehost"
)

// TestLinkedRequestsAreFollowed: Kong reads the requests that open tasks link,
// each once, says what became of them, and closes only the task whose user asked
// for that.
func TestLinkedRequestsAreFollowed(t *testing.T) {
	w := newIssueWorld(t, "mac")
	svc := w.svc["mac"]
	now := time.Now()
	state, asked, out := "OPEN", 0, false
	svc.issues.hosts = codehost.Reader{
		Now:   func() time.Time { return now },
		Hosts: func() map[string]codehost.Site { return map[string]codehost.Site{"github.com": codehost.GitHub} },
		Run: func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
			asked++
			if out {
				return nil, errors.New("could not connect")
			}
			return fmt.Appendf(nil, `{"number":7,"title":"Fix","state":%q,"headRefName":"fix"}`, state), nil
		},
	}
	person := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	const address = "https://github.com/acme/app/pull/7"
	task := func(title string, close bool) string {
		t.Helper()
		link := agentproto.ResourceLink{
			Resource: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: address}, Relation: agentproto.RelationProduced, CloseWhenMerged: close,
			From: agentproto.LinkFromRequest,
		}
		is, err := svc.Issues().Create(title, person, agentproto.IssueOpen{Title: title}, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
		if err != nil {
			t.Fatal(err)
		}
		return is.ID
	}
	reminded, closes := task("Only remind me", false), task("Close it", true)
	is := func(id string) agentproto.Issue {
		t.Helper()
		is, err := svc.Issues().Issue(id)
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	look := func(what string, want int) {
		t.Helper()
		before := asked
		svc.readHostLinks(t.Context(), "", openLinkAge)
		if asked-before != want {
			t.Errorf("%s: the host was asked %d times, want %d", what, asked-before, want)
		}
	}

	look("two tasks with one request", 1)
	for _, id := range []string{reminded, closes} {
		if l := is(id).Links[0]; l.State != agentproto.SeenOpen || l.Title != "Fix" || l.Branch != "fix" {
			t.Errorf("the link looks like %+v", l.ResourceSeen)
		}
	}
	seenAt := is(reminded).Links[0].SeenAtMs
	look("again at once", 0)
	now = now.Add(time.Second)
	svc.branchPushed("fix")
	look("after a push to its branch", 1)
	if got := is(reminded).Links[0].SeenAtMs; got != seenAt {
		t.Errorf("nothing changed, and the task noted it at %d in place of %d", got, seenAt)
	}
	// Out of reach, the last known state stays.
	out = true
	svc.branchPushed("fix")
	look("while the host is out of reach", 1)
	if l := is(reminded).Links[0]; l.State != agentproto.SeenOpen {
		t.Errorf("the state is %q", l.State)
	}
	out, state = false, "MERGED"
	svc.branchPushed("fix")
	look("after the merge", 1)
	if got := is(reminded); got.State != agentproto.IssueOpenState || got.Links[0].State != agentproto.SeenMerged {
		t.Errorf("the task is %q, its request %q", got.State, got.Links[0].State)
	}
	got := is(closes)
	if last := got.Timeline[len(got.Timeline)-1]; got.State == agentproto.IssueOpenState || last.Now != agentproto.IssueCompleted || last.Link == nil || last.Link.ID != address {
		t.Errorf("the task that closes with it is %q, its last event %+v", got.State, last)
	}
	svc.issues.links.forget(address)
	look("a merged one", 0)
}
