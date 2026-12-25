package agentchat

import (
	"slices"
	"strconv"

	"kong/internal/agentproto"
)

// A change shows before the home of the task has answered. The home's rules
// decide in the end; here a record only changes what the user sees meanwhile.

// issueWith returns is with a record applied.
func issueWith(is agentproto.Issue, r agentproto.IssueRecord) agentproto.Issue {
	is.UpdatedAtMs = max(is.UpdatedAtMs, r.AtMs)
	switch r.Kind {
	case agentproto.IssueRecordEdit:
		ed := r.Edit
		set(&is.Title, ed.Title)
		set(&is.Description, ed.Description)
		set(&is.Priority, ed.Priority)
		set(&is.Stage, ed.Stage)
		if ed.Labels != nil {
			is.Labels = agentproto.CleanLabels(*ed.Labels)
		}
		if ed.Project != nil {
			if is.Project = ed.Project; ed.Project.ID == "" {
				is.Project = nil
			}
		}
	case agentproto.IssueRecordBox:
		if b, ok := agentproto.FindTextBox(agentproto.TextBoxes(is.Description), r.Box.Index, r.Box.Text); ok && b.On != r.Box.On {
			is.Description = agentproto.SetTextBox(is.Description, b, r.Box.On)
			if r.Box.On {
				is.Ticked++
			} else {
				is.Ticked--
			}
		}
	case agentproto.IssueRecordComment:
		is = withComment(is, r)
	case agentproto.IssueRecordLink:
		l := *r.Link
		l.AtMs, l.By = r.AtMs, r.By
		is.Links = slices.Clone(is.Links)
		same := func(o agentproto.ResourceLink) bool {
			return l.LinkID != "" && o.LinkID == l.LinkID || o.Key() == l.Key() && o.Relation == l.Relation
		}
		if i := slices.IndexFunc(is.Links, same); i >= 0 {
			l.LinkID = is.Links[i].LinkID
			is.Links[i] = l
		} else {
			is.Links = append(is.Links, l)
		}
	case agentproto.IssueRecordUnlink:
		if len(r.Unlink.Spans) > 0 {
			break
		}
		is.Links = slices.DeleteFunc(slices.Clone(is.Links), func(l agentproto.ResourceLink) bool {
			return r.Unlink.LinkID != "" && l.LinkID == r.Unlink.LinkID || r.Unlink.Resource != nil && l.Key() == r.Unlink.Resource.Key()
		})
	case agentproto.IssueRecordProposal:
		i := slices.IndexFunc(is.Proposals, func(p agentproto.IssueProposal) bool { return p.ID == r.Proposal.ID })
		if i < 0 {
			break
		}
		if p := is.Proposals[i]; r.Proposal.Action == agentproto.ProposalAccept {
			set(&is.Title, p.Title)
			set(&is.Description, p.Description)
		}
		is.Proposals = slices.Delete(slices.Clone(is.Proposals), i, i+1)
		is.ProposalCount = len(is.Proposals)
	case agentproto.IssueRecordClose:
		is.State, is.ClosedAs, is.ClosedAtMs = agentproto.IssueClosedState, r.Close.As, r.AtMs
	case agentproto.IssueRecordReopen:
		is.State, is.ClosedAs, is.ClosedAtMs = agentproto.IssueOpenState, "", 0
	case agentproto.IssueRecordDelete:
		is.DeletedAtMs = r.AtMs
	case agentproto.IssueRecordRestore:
		is.DeletedAtMs = 0
	}
	return is
}

func set(to, from *string) {
	if from != nil {
		*to = *from
	}
}

// withComment adds, changes, or takes away a comment.
func withComment(is agentproto.Issue, r agentproto.IssueRecord) agentproto.Issue {
	cm := r.Comment
	is.Comments = slices.Clone(is.Comments)
	i := slices.IndexFunc(is.Comments, func(o agentproto.IssueCommentView) bool { return o.ID == cm.ID })
	switch {
	case i < 0 && cm.ID == "":
		v := agentproto.IssueCommentView{
			ID: "ahead-" + strconv.FormatInt(r.AtMs, 10), By: r.By, AtMs: r.AtMs, Files: cm.Files, Decision: cm.Decision != nil && *cm.Decision,
		}
		set(&v.Text, cm.Text)
		is.Comments = append(is.Comments, v)
		is.Timeline = append(slices.Clone(is.Timeline), agentproto.IssueEvent{AtMs: r.AtMs, By: r.By, Kind: agentproto.IssueRecordComment, Comment: v.ID})
		is.CommentCount++
	case i < 0:
	case cm.Removed:
		id := cm.ID
		is.Comments = slices.Delete(is.Comments, i, i+1)
		is.Timeline = slices.DeleteFunc(slices.Clone(is.Timeline), func(ev agentproto.IssueEvent) bool { return ev.Comment == id })
		is.CommentCount--
	default:
		v := &is.Comments[i]
		if cm.Text != nil {
			v.Text, v.EditedMs = *cm.Text, r.AtMs
		}
		if cm.Decision != nil {
			v.Decision = *cm.Decision
		}
	}
	return is
}

// withEarlier puts what old has from before the timeline of is in front of it.
func withEarlier(is, old agentproto.Issue) agentproto.Issue {
	first := int64(0)
	if len(is.Timeline) > 0 {
		first = is.Timeline[0].Seq
	}
	var before []agentproto.IssueEvent
	shown := map[string]bool{}
	for _, ev := range old.Timeline {
		if first == 0 || ev.Seq < first {
			before = append(before, ev)
			shown[ev.Comment] = true
		}
	}
	var said []agentproto.IssueCommentView
	for _, cm := range old.Comments {
		if shown[cm.ID] {
			said = append(said, cm)
		}
	}
	is.Timeline, is.Comments, is.Earlier = append(before, is.Timeline...), append(said, is.Comments...), old.Earlier
	return is
}
