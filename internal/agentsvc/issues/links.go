//go:build !ios && !android

package issues

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// onDevice are the resources that are on one device.
var onDevice = map[string]bool{
	agentproto.ResourceSession:  true,
	agentproto.ResourceHive:     true,
	agentproto.ResourceBot:      true,
	agentproto.ResourceSchedule: true,
	agentproto.ResourceProject:  true,
	agentproto.ResourceWorktree: true,
	agentproto.ResourceFile:     true,
	agentproto.ResourceIssue:    true,
	agentproto.ResourceFlow:     true,
}

// inRepo are the resources of a repository, which may be on a device, on a code
// host, or both.
var inRepo = map[string]bool{
	agentproto.ResourceBranch: true,
	agentproto.ResourceCommit: true,
	agentproto.ResourceCode:   true,
}

var relations = map[string]bool{
	agentproto.RelationWorksOn:     true,
	agentproto.RelationProduced:    true,
	agentproto.RelationMentions:    true,
	agentproto.RelationBlocks:      true,
	agentproto.RelationBlockedBy:   true,
	agentproto.RelationDuplicateOf: true,
	agentproto.RelationSplitFrom:   true,
	agentproto.RelationRelated:     true,
}

// betweenIssues are the relations only two tasks have to each other.
var betweenIssues = map[string]bool{
	agentproto.RelationBlocks:      true,
	agentproto.RelationBlockedBy:   true,
	agentproto.RelationDuplicateOf: true,
	agentproto.RelationSplitFrom:   true,
}

// workers are the resources that can work on a task.
var workers = map[string]bool{
	agentproto.ResourceSession:  true,
	agentproto.ResourceHive:     true,
	agentproto.ResourceBot:      true,
	agentproto.ResourceSchedule: true,
	agentproto.ResourceFlow:     true,
}

func (s *State) linkIndex(linkID string) int {
	return slices.IndexFunc(s.links, func(l link) bool { return l.LinkID == linkID })
}

// linkOf finds a link by its name, or by what it links.
func (s *State) linkOf(linkID string, r *agentproto.Resource) (int, error) {
	if linkID != "" || r == nil {
		if i := s.linkIndex(linkID); i >= 0 {
			return i, nil
		}
		return -1, refuse("no link %s", linkID)
	}
	if i := slices.IndexFunc(s.links, func(l link) bool { return l.Key() == r.Key() }); i >= 0 {
		return i, nil
	}
	return -1, refuse("the task does not link that %s", r.Kind)
}

func (s *State) checkLink(l *agentproto.ResourceLink) error {
	if !slices.Contains(agentproto.ResourceKinds, l.Kind) {
		return refuse("unknown kind of resource %q", l.Kind)
	}
	if strings.TrimSpace(l.ID) == "" {
		return refuse("a link names its resource")
	}
	if !relations[l.Relation] {
		return refuse("unknown relation %q", l.Relation)
	}
	if betweenIssues[l.Relation] && l.Kind != agentproto.ResourceIssue {
		return refuse("only another task can be %q", l.Relation)
	}
	if l.Relation == agentproto.RelationWorksOn && !workers[l.Kind] {
		return refuse("a %s cannot work on a task", l.Kind)
	}
	if l.Kind == agentproto.ResourceIssue && l.ID == s.id {
		return refuse("a task cannot link itself")
	}
	for _, span := range l.Spans {
		if l.Kind != agentproto.ResourceSession || span.FromMs < 0 || span.ToMs != 0 && span.ToMs <= span.FromMs {
			return refuse("only a chat has stretches, and each ends after it begins")
		}
	}
	switch {
	case onDevice[l.Kind] && l.Device == "":
		return refuse("a %s is on a device", l.Kind)
	case inRepo[l.Kind] && l.Device == "" && l.Repo == "":
		return refuse("a %s is on a device or in a repository", l.Kind)
	case l.Device != "" && !onDevice[l.Kind] && !inRepo[l.Kind]:
		return refuse("a %s is not on a device", l.Kind)
	}
	return nil
}

// applyLink adds a link, or changes the one the issue has to this resource.
func (s *State) applyLink(rec agentproto.IssueRecord) error {
	l := *rec.Link
	if err := s.checkLink(&l); err != nil {
		return err
	}
	if l.CloseWhenMerged && l.Kind != agentproto.ResourceRequest {
		return refuse("only a pull or merge request can close a task")
	}
	if l.KeptOpen && l.Kind != agentproto.ResourceRequest && l.Kind != agentproto.ResourceFlow {
		return refuse("only a pull or merge request, or a run of a Workflow, asks whether to close a task")
	}
	i := slices.IndexFunc(s.links, func(o link) bool { return o.Resource.Key() == l.Resource.Key() })
	asked := forUser(rec.By, l.Said, "") == nil
	if i < 0 {
		if l.CloseWhenMerged && !asked {
			return refuse("only the user lets a merge close the task")
		}
		l.LinkID, l.By, l.AtMs, l.Change = fmt.Sprintf("l%d", rec.Seq), rec.By, rec.AtMs, rec.Change
		s.links = append(s.links, link{ResourceLink: l, seq: rec.Seq})
		if !comesAndGoes(l) {
			s.event(rec, agentproto.IssueEvent{Link: &l, Now: l.Relation})
		}
		return nil
	}
	was := s.links[i].ResourceLink
	l.LinkID, l.By, l.AtMs, l.Change = was.LinkID, was.By, was.AtMs, was.Change
	l.Spans = mergeSpans(was.Spans, l.Spans)
	if !asked {
		l.CloseWhenMerged, l.KeptOpen = was.CloseWhenMerged, was.KeptOpen
	}
	if rec.By.Kind == agentproto.IssueByKong && was.From == agentproto.LinkFromRequest && l.Relation == was.Relation {
		// Who linked it says more than what Kong found out about it.
		l.From, l.Why = was.From, was.Why
	}
	if l.SeenAtMs < was.SeenAtMs {
		l.ResourceSeen = was.ResourceSeen
	}
	for _, via := range was.Via {
		if !slices.Contains(l.Via, via) {
			l.Via = append(slices.Clone(l.Via), via)
		}
	}
	if sameLink(l, was) {
		return refuse("nothing would change")
	}
	if l.Relation != was.Relation {
		s.event(rec, agentproto.IssueEvent{Link: &l, Was: was.Relation, Now: l.Relation})
	}
	s.links[i].ResourceLink = l
	return nil
}

// comesAndGoes reports whether a link says only what is not committed yet. The
// timeline tells of the commit in its place.
func comesAndGoes(l agentproto.ResourceLink) bool {
	return l.Kind == agentproto.ResourceWorktree && l.From == agentproto.LinkFromFact
}

// mergeSpans changes the stretches that add names, by their beginning, and adds
// the others. A chat goes on in one stretch at a time: a new one ends the one
// before it.
func mergeSpans(have, add []agentproto.IssueSpan) []agentproto.IssueSpan {
	out := slices.Clone(have)
	for _, a := range add {
		if i := slices.IndexFunc(out, func(o agentproto.IssueSpan) bool { return o.FromMs == a.FromMs }); i >= 0 {
			out[i] = a
			continue
		}
		out = append(out, a)
	}
	slices.SortStableFunc(out, func(a, b agentproto.IssueSpan) int { return cmp.Compare(a.FromMs, b.FromMs) })
	for i := 0; i+1 < len(out); i++ {
		if next := out[i+1].FromMs; end(out[i]) > next {
			out[i].ToMs = next
		}
	}
	return joinSpans(out)
}

func sameLink(a, b agentproto.ResourceLink) bool {
	return a.Relation == b.Relation && a.From == b.From && a.Why == b.Why && a.CloseWhenMerged == b.CloseWhenMerged &&
		a.KeptOpen == b.KeptOpen &&
		a.ResourceSeen.SameState(b.ResourceSeen) && slices.Equal(a.Spans, b.Spans) && len(a.Via) == len(b.Via) &&
		slices.Equal(a.Files, b.Files) && slices.Equal(a.ChangedSince, b.ChangedSince)
}

func (s *State) applyUnlink(rec agentproto.IssueRecord) error {
	i, err := s.linkOf(rec.Unlink.LinkID, rec.Unlink.Resource)
	if err != nil {
		return err
	}
	gone := s.links[i]
	if len(rec.Unlink.Spans) > 0 && gone.Kind == agentproto.ResourceSession {
		have := gone.Spans
		if len(have) == 0 {
			have = []agentproto.IssueSpan{{}}
		}
		left := joinSpans(MinusSpans(have, rec.Unlink.Spans))
		if slices.Equal(left, joinSpans(have)) {
			return refuse("nothing would change")
		}
		if len(left) > 0 {
			s.links[i].Spans = left
			return nil
		}
	}
	code := gone.Kind == agentproto.ResourceCommit || gone.Kind == agentproto.ResourceWorktree
	if code && rec.By.Kind == agentproto.IssueByKong && gone.From != agentproto.LinkFromFact {
		return refuse("Kong takes away only the commits it linked by itself")
	}
	s.links = slices.Delete(s.links, i, i+1)
	if !comesAndGoes(gone.ResourceLink) {
		s.event(rec, agentproto.IssueEvent{Link: &gone.ResourceLink, Was: gone.Relation})
	}
	if rec.Unlink.Undo && gone.Kind == agentproto.ResourceSession {
		s.takeBack(gone)
	}
	return nil
}

// takeBack takes back what a session wrote to the issue since it was linked,
// and the links only its work brought.
func (s *State) takeBack(gone link) {
	wrote := func(by agentproto.IssueAuthor, seq int64) bool {
		return seq > gone.seq && by.Kind == agentproto.IssueBySession && by.Device == gone.Device && by.ID == gone.ID
	}
	s.comments = slices.DeleteFunc(s.comments, func(c comment) bool { return wrote(c.By, c.seq) })
	s.proposals = slices.DeleteFunc(s.proposals, func(p proposal) bool { return wrote(p.By, p.seq) })
	s.stages = slices.DeleteFunc(s.stages, func(g setting) bool { return wrote(g.by, g.seq) })
	s.checks = slices.DeleteFunc(s.checks, func(c agentproto.IssueCheck) bool {
		return c.Device == gone.Device && c.SessionID == gone.ID
	})

	last := map[string]tick{}
	for _, t := range s.ticks {
		last[t.text] = t
	}
	for _, t := range s.ticks {
		if last[t.text] != t || !wrote(t.by, t.seq) {
			continue
		}
		if b, ok := agentproto.FindTextBox(agentproto.TextBoxes(s.description), t.index, t.text); ok && b.On == t.on {
			s.description = agentproto.SetTextBox(s.description, b, !t.on)
		}
	}
	s.takeBackFields(wrote)
	s.ticks = slices.DeleteFunc(s.ticks, func(t tick) bool { return wrote(t.by, t.seq) })

	via := SessionVia(gone.Device, gone.ID)
	s.links = slices.DeleteFunc(s.links, func(l link) bool { return len(l.Via) == 1 && l.Via[0] == via })
	for i := range s.links {
		if slices.Contains(s.links[i].Via, via) {
			s.links[i].Via = slices.DeleteFunc(slices.Clone(s.links[i].Via), func(v string) bool { return v == via })
		}
	}
}

// SessionVia names a session for ResourceLink.Via.
func SessionVia(device, sessionID string) string { return device + "/" + sessionID }

func (s *State) applySeen(rec agentproto.IssueRecord) error {
	if rec.By.Kind != agentproto.IssueByKong {
		return refuse("only Kong records what it saw")
	}
	i, err := s.linkOf(rec.Seen.LinkID, rec.Seen.Resource)
	if err != nil {
		return err
	}
	seen := rec.Seen.ResourceSeen
	if seen.SeenAtMs == 0 {
		seen.SeenAtMs = rec.AtMs
	}
	was := s.links[i].ResourceSeen
	if seen.SeenAtMs < was.SeenAtMs {
		return refuse("the link was seen later than this")
	}
	if seen.SameState(was) {
		return refuse("nothing would change")
	}
	// What a gone resource last looked like stays.
	if seen.State == agentproto.SeenGone {
		kept := was
		kept.State, kept.SeenAtMs = seen.State, seen.SeenAtMs
		seen = kept
	}
	s.links[i].ResourceSeen = seen
	// A chat goes from busy to idle all day; the timeline tells what became
	// of what the work is for.
	switch s.links[i].Kind {
	case agentproto.ResourceRequest, agentproto.ResourceHostIssue, agentproto.ResourceIssue:
		if seen.State != was.State {
			now := s.links[i].ResourceLink
			s.event(rec, agentproto.IssueEvent{Link: &now, Was: was.State, Now: seen.State})
		}
	case agentproto.ResourceFlow:
		// A run works, asks, and works again; the timeline tells that it is
		// over, and that it went on after that.
		if over := seen.State == agentproto.SeenClosed; over != (was.State == agentproto.SeenClosed) && seen.State != agentproto.SeenGone {
			// One that goes on may end anew, and the user is asked again then.
			s.links[i].KeptOpen = false
			now := s.links[i].ResourceLink
			s.event(rec, agentproto.IssueEvent{Link: &now, Was: was.State, Now: seen.State})
		}
	}
	return nil
}
