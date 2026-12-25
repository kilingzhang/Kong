package agentproto

import (
	"testing"
)

func issueLink(kind, id, relation, state string) ResourceLink {
	return ResourceLink{Resource: Resource{Kind: kind, ID: id}, Relation: relation, ResourceSeen: ResourceSeen{State: state, SeenAtMs: 7}}
}

// TestIssueNow goes through the rules of docs/specs/tasks.md 4.1: with
// everything true at once the first decides, and taking away what it rests on
// each time leaves the next.
func TestIssueNow(t *testing.T) {
	links := []ResourceLink{
		issueLink(ResourceSession, "asks", RelationWorksOn, SeenWaiting),
		issueLink(ResourceHive, "busy", RelationWorksOn, SeenRunning),
		issueLink(ResourceIssue, "first", RelationBlockedBy, SeenOpen),
		issueLink(ResourceRequest, "pr", RelationProduced, SeenOpen),
		issueLink(ResourceCommit, "abc", RelationProduced, ""),
		// None of these is work on the issue.
		issueLink(ResourceSession, "named", RelationMentions, SeenRunning),
		issueLink(ResourceRequest, "other", RelationRelated, SeenOpen),
		issueLink(ResourceBot, "bot", RelationWorksOn, SeenRunning),
		issueLink(ResourceIssue, "old", RelationBlockedBy, SeenClosed),
	}
	for i, want := range []struct{ activity, by string }{
		{IssueWaiting, "asks"}, {IssueWorking, "busy"}, {IssueBlocked, "first"}, {IssueInReview, "pr"}, {IssueStopped, "abc"}, {IssueNotStarted, ""},
	} {
		now := IssueSummary{State: IssueOpenState, Links: links[i:]}.Now(nil, nil)
		by := ""
		if now.Link != nil {
			by = now.Link.ID
		}
		if now.Activity != want.activity || by != want.by {
			t.Errorf("without the first %d: %s because of %q, want %s because of %q", i, now.Activity, by, want.activity, want.by)
		}
		if now.Link != nil && now.KnownAtMs != 7 {
			t.Errorf("%s was last seen at %d", now.Activity, now.KnownAtMs)
		}
	}
}

// TestIssueNowLive: what is known now stands over what was last seen, and a
// state that is current carries no time.
func TestIssueNowLive(t *testing.T) {
	s := IssueSummary{State: IssueOpenState, Links: []ResourceLink{
		issueLink(ResourceSession, "away", RelationWorksOn, SeenRunning),
		issueLink(ResourceSession, "here", RelationWorksOn, SeenWaiting),
	}}
	state := SeenRunning
	live := func(r Resource) (ResourceSeen, bool) {
		return ResourceSeen{State: state, Title: "Now"}, r.ID == "here"
	}
	now := s.Now(live, nil)
	if now.Activity != IssueWorking || now.Link.ID != "here" || now.Link.Title != "Now" || now.KnownAtMs != 0 {
		t.Errorf("got %+v", now)
	}
	state = SeenIdle
	if now := s.Now(live, nil); now.Activity != IssueWorking || now.Link.ID != "away" || now.KnownAtMs != 7 {
		t.Errorf("a chat out of reach was last seen busy, got %+v", now)
	}
}

// TestIssueBlockers: an issue is blocked also when only the other one says so,
// as long as that one is open.
func TestIssueBlockers(t *testing.T) {
	blocker := IssueSummary{ID: "a", State: IssueOpenState, Links: []ResourceLink{issueLink(ResourceIssue, "b", RelationBlocks, "")}}
	blocked := IssueSummary{ID: "b", State: IssueOpenState}
	by := IssueBlockers([]IssueSummary{blocker, blocked})
	if now := blocked.Now(nil, by["b"]); now.Activity != IssueBlocked || now.Blocker == nil || now.Blocker.ID != "a" {
		t.Errorf("got %+v", now)
	}
	blocker.State = IssueClosedState
	if by := IssueBlockers([]IssueSummary{blocker}); len(by) != 0 {
		t.Errorf("a closed task blocks: %+v", by)
	}
}

// TestMerged: the user is asked about a merge once, and only about a request
// that came out of the work.
func TestMerged(t *testing.T) {
	merged := issueLink(ResourceRequest, "pr", RelationProduced, SeenMerged)
	s := IssueSummary{State: IssueOpenState, Links: []ResourceLink{issueLink(ResourceRequest, "x", RelationMentions, SeenMerged), merged}}
	if got := s.Merged(nil); got == nil || got.ID != "pr" {
		t.Errorf("got %+v", got)
	}
	s.Links[1].KeptOpen = true
	if got := s.Merged(nil); got != nil {
		t.Errorf("asked again about %s", got.ID)
	}
}

// TestSessionSeen: one state for every session, the user's turn before the
// agent's.
func TestSessionSeen(t *testing.T) {
	at := int64(1)
	busy := Session{Status: "running"}
	asks := Session{Status: "running", PendingCount: 1, TopPending: &PendingRequestSummary{Command: "make deploy\n"}}
	plan := Session{Status: "idle", Triage: &SessionTriageState{PlanReady: true, Summary: "\nThe plan\nmore"}}
	over := plan
	over.SettledAt = &at
	failed := Session{Status: "error", SessionErrorState: SessionErrorState{LastError: "no quota"}}
	for name, c := range map[string]struct {
		sess        Session
		state, note string
	}{
		"busy": {busy, SeenRunning, ""}, "asks": {asks, SeenWaiting, "make deploy"}, "plan": {plan, SeenWaiting, "The plan"},
		"settled": {over, SeenIdle, "The plan"}, "failed": {failed, SeenFailed, "no quota"}, "idle": {Session{Status: "idle"}, SeenIdle, ""},
	} {
		if got := SessionSeen(c.sess, 5); got.State != c.state || got.Note != c.note || got.SeenAtMs != 5 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
