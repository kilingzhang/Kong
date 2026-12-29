package agentproto

import "strings"

// What an open issue is doing now (docs/specs/tasks.md 4.1), in the order in
// which the rules are tried and the groups are shown.
const (
	IssueWaiting    = "waiting" // for the user
	IssueWorking    = "working"
	IssueBlocked    = "blocked"
	IssueInReview   = "in_review"
	IssueStopped    = "stopped"
	IssueNotStarted = "not_started"
)

// IssueActivities lists the activities in their order.
var IssueActivities = []string{IssueWaiting, IssueWorking, IssueBlocked, IssueInReview, IssueStopped, IssueNotStarted}

// IssueNow is what an issue is doing now, and because of what.
type IssueNow struct {
	Activity string
	// Link is the resource that decided it, as it is seen now. It is nil for
	// an issue that has not started, and for one that stands still when
	// nothing is known of what was done.
	Link *ResourceLink
	// Blocker is the other issue that says it blocks this one, when this one
	// has no link of its own to it.
	Blocker *IssueSummary
	// KnownAtMs is when the state that decided it was last seen, for a
	// resource that is out of reach now. It is 0 when the state is current.
	KnownAtMs int64
}

// IssueLive looks a resource up as it is right now. It answers false when that
// is not known, as for a session on a device that is out of reach.
type IssueLive func(Resource) (ResourceSeen, bool)

// Counts reports whether a link counts for the progress of its issue.
func (l ResourceLink) Counts() bool {
	return l.Relation == RelationWorksOn || l.Relation == RelationProduced
}

// Now works out what an open issue is doing: the first rule that fits decides.
// blockers are the open issues that say they block this one (IssueBlockers).
func (s IssueSummary) Now(live IssueLive, blockers []IssueSummary) IssueNow {
	type seenLink struct {
		ResourceLink
		current bool
	}
	links := make([]seenLink, len(s.Links))
	for i, l := range s.Links {
		links[i] = seenLink{ResourceLink: l}
		if live == nil {
			continue
		}
		if seen, ok := live(l.Resource); ok {
			links[i].ResourceSeen, links[i].current = seen, true
		}
	}
	decide := func(activity string, fits func(ResourceLink) bool) (IssueNow, bool) {
		var best *seenLink
		for i := range links {
			// What is known now says more than what was last seen.
			if fits(links[i].ResourceLink) && (best == nil || links[i].current && !best.current) {
				best = &links[i]
			}
		}
		if best == nil {
			return IssueNow{}, false
		}
		now := IssueNow{Activity: activity, Link: &best.ResourceLink}
		if !best.current {
			now.KnownAtMs = best.SeenAtMs
		}
		return now, true
	}
	works := func(state string) func(ResourceLink) bool {
		return func(l ResourceLink) bool {
			return l.Relation == RelationWorksOn && l.Current() && (l.Kind == ResourceSession || l.Kind == ResourceHive || l.Kind == ResourceFlow) && l.State == state
		}
	}
	if now, ok := decide(IssueWaiting, works(SeenWaiting)); ok {
		return now
	}
	if now, ok := decide(IssueWorking, works(SeenRunning)); ok {
		return now
	}
	if now, ok := decide(IssueBlocked, func(l ResourceLink) bool {
		return l.Relation == RelationBlockedBy && l.State != SeenClosed && l.State != SeenGone
	}); ok {
		return now
	}
	if len(blockers) > 0 {
		return IssueNow{Activity: IssueBlocked, Blocker: &blockers[0]}
	}
	if now, ok := decide(IssueInReview, func(l ResourceLink) bool {
		return l.Kind == ResourceRequest && l.Counts() && (l.State == SeenOpen || l.State == SeenDraft)
	}); ok {
		return now
	}
	if now, ok := decide(IssueStopped, func(l ResourceLink) bool {
		return l.Counts() && l.Kind != ResourceBot && l.Kind != ResourceSchedule
	}); ok {
		return now
	}
	return IssueNow{Activity: IssueNotStarted}
}

// Finished returns what may have finished an open issue and what the user has
// not been asked about yet: requests that were merged, and then runs of a
// Workflow that reached their end while nothing works on the issue any more. An
// issue that a schedule works on is never finished by one of its runs.
func (s IssueSummary) Finished(live IssueLive) []ResourceLink {
	if s.State != IssueOpenState {
		return nil
	}
	var merged, ended []ResourceLink
	busy := false
	for _, l := range s.Links {
		if !l.Counts() {
			continue
		}
		if live != nil && (l.Kind == ResourceRequest || l.Kind == ResourceFlow || l.Kind == ResourceSession || l.Kind == ResourceHive) {
			if seen, ok := live(l.Resource); ok {
				l.ResourceSeen = seen
			}
		}
		switch l.Kind {
		case ResourceRequest:
			if l.State == SeenMerged && !l.KeptOpen {
				merged = append(merged, l)
			}
		case ResourceFlow:
			busy = busy || l.State == SeenRunning || l.State == SeenWaiting || l.State == SeenIdle
			if l.EndedWell() && !l.KeptOpen {
				ended = append(ended, l)
			}
		case ResourceSession, ResourceHive:
			busy = busy || l.Current() && (l.State == SeenRunning || l.State == SeenWaiting)
		case ResourceSchedule:
			busy = busy || l.Relation == RelationWorksOn && l.State != SeenClosed && l.State != SeenGone
		}
	}
	if busy {
		return merged
	}
	return append(merged, ended...)
}

// EndedWell reports whether the link is a run that reached an end, and was not
// stopped.
func (l ResourceLink) EndedWell() bool {
	return l.Kind == ResourceFlow && l.State == SeenClosed && l.Note != ""
}

// IssueBlockers lists, for every issue, the open ones that say they block it.
// The key is IssueKey.
func IssueBlockers(all []IssueSummary) map[string][]IssueSummary {
	out := map[string][]IssueSummary{}
	for _, s := range all {
		if s.State != IssueOpenState || s.DeletedAtMs != 0 || s.MovedTo != "" {
			continue
		}
		for _, l := range s.Links {
			if l.Kind == ResourceIssue && l.Relation == RelationBlocks {
				out[l.ID] = append(out[l.ID], s)
			}
		}
	}
	return out
}

// Seen is how the issue looks to another one that links it.
func (s IssueSummary) Seen(nowMs int64) ResourceSeen {
	seen := ResourceSeen{Title: s.Title, State: SeenOpen, Number: s.Number, SeenAtMs: nowMs}
	switch {
	case s.DeletedAtMs != 0:
		seen.State = SeenGone
	case s.State == IssueClosedState:
		seen.State = SeenClosed
	}
	return seen
}

// SessionSeen is how a session looks to an issue that links it.
func SessionSeen(sess Session, nowMs int64) ResourceSeen {
	seen := ResourceSeen{
		Title: sess.Title, State: SeenIdle, Branch: sess.Branch, Agent: sess.EffectiveEngine(), SeenAtMs: nowMs,
	}
	if sess.Triage != nil {
		seen.Note = firstLine(sess.Triage.Summary)
	}
	switch {
	case sess.ArchivedAt != nil || sess.SettledAt != nil && !sess.HasActiveWork():
	case sess.PendingCount > 0 || sess.PendingApprovalCount > 0 || sess.AwaitingInput:
		seen.State = SeenWaiting
		if p := sess.TopPending; p != nil {
			seen.Note = firstLine(firstOf(p.Reason, p.Command, p.TargetPath, p.ToolName, seen.Note))
		}
	case sess.HasActiveWork():
		seen.State = SeenRunning
		seen.Note = ""
	case sess.Triage != nil && sess.Triage.PlanReady:
		seen.State = SeenWaiting
	case sess.Status == "error":
		seen.State = SeenFailed
		seen.Note = firstLine(sess.LastError)
	}
	return seen
}

// RoomSeen is how a hive looks to an issue that links it.
func RoomSeen(r Room, nowMs int64) ResourceSeen {
	seen := ResourceSeen{Title: r.Title, State: SeenIdle, Note: firstLine(r.Conclusion), Branch: r.Branch, SeenAtMs: nowMs}
	switch r.State {
	case RoomStateDeleted:
		seen.State = SeenGone
	case RoomStateWorking, RoomStateReviewing:
		seen.State = SeenRunning
		if r.AskedBy != "" {
			seen.State = SeenWaiting
		}
		for _, t := range r.Tasks {
			if t.State == RoomTaskAsking {
				seen.State, seen.Note = SeenWaiting, firstLine(t.Question)
				break
			}
		}
	}
	return seen
}

// FlowSeen is how a run of a Workflow looks to an issue that links it: at
// work, waiting for the user with what it asks, standing still while it is
// paused, and closed once it is over, with the name of the end it reached. One
// that was stopped has no such name.
func FlowSeen(sum FlowSummary, nowMs int64) ResourceSeen {
	seen := ResourceSeen{Title: sum.Name, State: SeenIdle, SeenAtMs: nowMs}
	switch {
	case sum.EndedAtMs < 0:
		seen.State = SeenGone
	case sum.State == FlowOver:
		seen.State = SeenClosed
		if sum.EndedHow != FlowStopped {
			seen.Note = firstOf(sum.EndName, "Done")
		}
	case sum.State == FlowWaiting:
		seen.State, seen.Note = SeenWaiting, firstLine(sum.Asks)
	case sum.State == FlowRunning:
		seen.State = SeenRunning
	case sum.State == FlowPaused:
		seen.Note = firstLine(sum.Why)
	}
	return seen
}

func firstLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return ShortText(line, 200)
		}
	}
	return ""
}

func firstOf(all ...string) string {
	for _, s := range all {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
