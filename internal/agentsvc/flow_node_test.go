//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// What a Request node reads from the pull or merge requests of the run's
// branch: what holds, what still waits, and what failed for good.
func TestARequestNodeReadsTheNewestRequestOfTheBranch(t *testing.T) {
	seen := func(state, review, checks string) []agentproto.ResourceSeen {
		return []agentproto.ResourceSeen{{Number: 7, Title: "Fix the door", State: state, Review: review, Checks: checks}}
	}
	for _, c := range []struct {
		name, what  string
		requests    []agentproto.ResourceSeen
		ok, pending bool
		says        string
	}{
		{"no request yet", agentproto.FlowRequestMerged, nil, false, true, "has no pull or merge request yet"},
		{"merged holds for every question", agentproto.FlowRequestChecks, seen(agentproto.SeenMerged, "", agentproto.SeenBroken), true, false, "#7 Fix the door is merged."},
		{"closed fails for good", agentproto.FlowRequestApproved, seen(agentproto.SeenClosed, agentproto.SeenApproved, ""), false, false, "closed without a merge"},
		{"open waits for the merge", agentproto.FlowRequestMerged, seen("open", "", ""), false, true, "not merged yet"},
		{"approved", agentproto.FlowRequestApproved, seen("open", agentproto.SeenApproved, ""), true, false, "is approved"},
		{"changes requested", agentproto.FlowRequestApproved, seen("open", agentproto.SeenChanges, ""), false, false, "changes were requested"},
		{"waits for a review", agentproto.FlowRequestApproved, seen("open", "", ""), false, true, "waits for a review"},
		{"checks green", agentproto.FlowRequestChecks, seen("open", "", agentproto.SeenPassed), true, false, "are green"},
		{"checks failed", agentproto.FlowRequestChecks, seen("open", "", agentproto.SeenBroken), false, false, "failed"},
		{"checks still run", agentproto.FlowRequestChecks, seen("open", "", agentproto.SeenPending), false, true, "still run"},
		{"no checks cannot fail", agentproto.FlowRequestChecks, seen("open", "", ""), true, false, "has no checks"},
		{"a question Kong does not know", "liked", seen("open", "", ""), false, false, "does not know"},
	} {
		ok, pending, text := FlowRequestStands(c.what, "kong/wf-1", c.requests)
		if ok != c.ok || pending != c.pending || !strings.Contains(text, c.says) {
			t.Errorf("%s: ok %v, pending %v, %q", c.name, ok, pending, text)
		}
	}
}
