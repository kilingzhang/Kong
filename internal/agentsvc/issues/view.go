//go:build !ios && !android

package issues

import (
	"slices"

	"kong/internal/agentproto"
)

// Summary is the issue as a list shows it.
func (s *State) Summary() agentproto.IssueSummary {
	out := agentproto.IssueSummary{
		ID: s.id, MovedTo: s.movedTo, Number: s.number, Names: slices.Clone(s.earlier), Title: s.title, Project: s.project,
		Labels: slices.Clone(s.labels), Priority: s.priority, Stage: s.stage(),
		State: agentproto.IssueOpenState, ClosedAs: s.closedAs, ClosedAtMs: s.closedMs, DeletedAtMs: s.deletedMs,
		CommentCount: len(s.comments), ProposalCount: len(s.proposals),
		By: s.by, CreatedAtMs: s.createdMs, UpdatedAtMs: s.updateMs, LastSeq: s.lastSeq,
	}
	if s.closed() {
		out.State = agentproto.IssueClosedState
	}
	for _, l := range s.links {
		short := l.ResourceLink
		short.Why, short.Said, short.Files, short.ChangedSince = "", nil, nil, nil
		out.Links = append(out.Links, short)
	}
	for _, b := range agentproto.TextBoxes(s.description) {
		out.Boxes++
		if b.On {
			out.Ticked++
		}
	}
	return out
}

// View is the whole issue.
func (s *State) View() agentproto.Issue {
	out := agentproto.Issue{
		IssueSummary: s.Summary(),
		Description:  s.description,
		Checks:       slices.Clone(s.checks),
		Timeline:     slices.Clone(s.timeline),
	}
	out.Links = nil
	for _, l := range s.links {
		out.Links = append(out.Links, l.ResourceLink)
	}
	for _, c := range s.comments {
		out.Comments = append(out.Comments, c.IssueCommentView)
	}
	for _, p := range s.proposals {
		shown := p.IssueProposal
		shown.Outdated = s.outdated(p)
		out.Proposals = append(out.Proposals, shown)
	}
	return out
}
