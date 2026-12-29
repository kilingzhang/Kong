package agentproto

import (
	"strings"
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

// TestFinished: the user is asked once whether a merge finished an issue, and
// whether a run of a Workflow that reached its end did, and only about what came
// out of the work. A run is not asked about while something still works on the
// issue, or when a schedule starts one after the other.
func TestFinished(t *testing.T) {
	merged := issueLink(ResourceRequest, "pr", RelationProduced, SeenMerged)
	ended := issueLink(ResourceFlow, "run", RelationWorksOn, SeenClosed)
	ended.Note = "Done"
	stopped := issueLink(ResourceFlow, "stopped", RelationWorksOn, SeenClosed)
	keep := func(l ResourceLink) ResourceLink { l.KeptOpen = true; return l }
	for name, c := range map[string]struct {
		links []ResourceLink
		want  string
	}{
		"a merge":                       {[]ResourceLink{issueLink(ResourceRequest, "x", RelationMentions, SeenMerged), merged}, "pr"},
		"a merge the user saw":          {[]ResourceLink{keep(merged)}, ""},
		"a run":                         {[]ResourceLink{ended}, "run"},
		"a run the user saw":            {[]ResourceLink{keep(ended)}, ""},
		"a run that was stopped":        {[]ResourceLink{stopped}, ""},
		"a run of another task":         {[]ResourceLink{{Resource: ended.Resource, Relation: RelationMentions, ResourceSeen: ended.ResourceSeen}}, ""},
		"both, the merge first":         {[]ResourceLink{ended, merged}, "pr run"},
		"with another run at work":      {[]ResourceLink{ended, issueLink(ResourceFlow, "next", RelationWorksOn, SeenWaiting)}, ""},
		"with a run that stands still":  {[]ResourceLink{ended, issueLink(ResourceFlow, "next", RelationWorksOn, SeenIdle)}, ""},
		"with a chat at work":           {[]ResourceLink{ended, issueLink(ResourceSession, "s", RelationWorksOn, SeenRunning)}, ""},
		"with a chat that rests":        {[]ResourceLink{ended, issueLink(ResourceSession, "s", RelationWorksOn, SeenIdle)}, "run"},
		"a merge with a chat at work":   {[]ResourceLink{merged, issueLink(ResourceSession, "s", RelationWorksOn, SeenRunning)}, "pr"},
		"of a schedule":                 {[]ResourceLink{ended, issueLink(ResourceSchedule, "daily", RelationWorksOn, SeenIdle)}, ""},
		"beside a schedule it mentions": {[]ResourceLink{ended, issueLink(ResourceSchedule, "daily", RelationMentions, SeenIdle)}, "run"},
	} {
		var got []string
		for _, l := range (IssueSummary{State: IssueOpenState, Links: c.links}).Finished(nil) {
			got = append(got, l.ID)
		}
		if words := strings.Join(got, " "); words != c.want {
			t.Errorf("%s: asked about %q, want %q", name, words, c.want)
		}
		if closed := (IssueSummary{State: IssueClosedState, Links: c.links}).Finished(nil); len(closed) > 0 {
			t.Errorf("%s: a closed task asks about %+v", name, closed)
		}
	}
	if seen := FlowSeen(FlowSummary{State: FlowOver, EndedHow: FlowEnded, EndedAtMs: 1}, 2); !(ResourceLink{Resource: Resource{Kind: ResourceFlow}, ResourceSeen: seen}).EndedWell() {
		t.Errorf("a run whose end has no name is taken for a stopped one: %+v", seen)
	}
	if seen := FlowSeen(FlowSummary{State: FlowOver, EndedHow: FlowStopped, EndedAtMs: 1}, 2); (ResourceLink{Resource: Resource{Kind: ResourceFlow}, ResourceSeen: seen}).EndedWell() {
		t.Errorf("a stopped run is taken for one that ended: %+v", seen)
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
