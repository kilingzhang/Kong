//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
)

// What the user accepts of an analysis (issue_analysis.go), and one step that
// takes all of it back.

// AcceptIssues links what the user left of an analysis.
func (s *Service) AcceptIssues(ctx context.Context, in agentproto.IssueAcceptInput) (agentproto.IssueAcceptOutput, error) {
	sess, proj, ok := s.store.FindSessionAny(strings.TrimSpace(in.SessionID))
	if !ok {
		return agentproto.IssueAcceptOutput{}, ErrSessionNotFound
	}
	if !sess.MayWorkOnIssue() {
		return agentproto.IssueAcceptOutput{}, errors.New("this chat cannot work on a task by itself")
	}
	before, _, _ := s.chatStretches(ctx, sess)
	undo := agentproto.IssueUndo{SessionID: sess.ID}
	list, made, err := s.acceptedStretches(ctx, sess, proj, in)
	if err != nil {
		return agentproto.IssueAcceptOutput{}, err
	}
	undo.Made = made

	s.issues.binding.Lock()
	now := s.issueNow(sess)
	sess, undo.Was = s.bindingNow(sess)
	undo.Before = withBinding(before, undo.Was, now)
	undo.After = undo.Before
	why := map[string]agentproto.IssueStretch{}
	for _, st := range list {
		if st.Relation == agentproto.RelationWorksOn && !st.Linked {
			undo.After = issues.Give(undo.After, issues.Owned{Issue: st.Issue, Span: st.Span})
			why[st.Issue.ID] = st
		}
	}
	// The turns to come are for the task the user named, whatever the last
	// stretch was.
	open := agentproto.IssueSpan{FromMs: now}
	if later := in.Later; later < 1 || list[later-1].Relation != agentproto.RelationWorksOn {
		undo.After = issues.Take(undo.After, open)
	} else if last := openStretch(undo.After); last == nil || !last.Issue.Is(list[later-1].Issue) {
		undo.After = issues.Give(undo.After, issues.Owned{Issue: list[later-1].Issue, Span: open})
	}
	s.moveStretches(sess, undo.Before, undo.After, false, in.Except, func(ref agentproto.IssueRef) agentproto.ResourceLink {
		st := why[ref.ID]
		return agentproto.ResourceLink{From: agentproto.LinkFromProposal, Why: st.Why, Said: st.Said}
	})
	sess, err = s.bindTo(sess, openStretch(undo.After), undo.Was, why)
	if err == nil {
		s.runsInStretches(sess, undo.Before, undo.After)
	}
	s.issues.binding.Unlock()
	if err != nil {
		return agentproto.IssueAcceptOutput{}, err
	}

	for _, st := range list {
		if st.Relation != agentproto.RelationWorksOn {
			link := agentproto.ResourceLink{
				Resource: *s.sessionResource(sess), Relation: st.Relation, From: agentproto.LinkFromProposal, Why: st.Why, Said: st.Said,
				Spans: []agentproto.IssueSpan{st.Span}, ResourceSeen: agentproto.SessionSeen(sess, s.currentTime().UnixMilli()),
			}
			s.tellIssueForUser(st.Issue, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
			undo.Mentions = append(undo.Mentions, st.Issue)
			continue
		}
		for _, chat := range st.Chats {
			if s.bindElsewhere(ctx, chat, st.Issue) {
				undo.Chats = append(undo.Chats, chat)
			}
		}
	}
	return agentproto.IssueAcceptOutput{Session: sess, Undo: undo}, nil
}

// acceptedStretches checks what the user accepted and makes the new tasks. It
// changes nothing else, so a device that is out of reach stops it in time.
func (s *Service) acceptedStretches(ctx context.Context, sess agentproto.Session, proj agentproto.Project, in agentproto.IssueAcceptInput) (list []agentproto.IssueStretch, made []agentproto.IssueRef, err error) {
	if in.Later > len(in.Stretches) {
		return nil, nil, errors.New("the turns to come are for one of the accepted stretches")
	}
	for i, st := range in.Stretches {
		switch {
		case st.Span.FromMs < 0 || st.Span.ToMs != 0 && st.Span.ToMs <= st.Span.FromMs:
			return nil, nil, fmt.Errorf("stretch %d ends before it begins", i+1)
		case st.Issue.ID == "" && strings.TrimSpace(st.Issue.Title) == "":
			return nil, nil, fmt.Errorf("stretch %d has no task", i+1)
		}
		if st.Relation == "" {
			st.Relation = agentproto.RelationWorksOn
		}
		if st.Issue.ID != "" {
			if st.Issue, err = s.pickedIssue(ctx, st.Issue); err != nil {
				return nil, nil, err
			}
		}
		list = append(list, st)
	}
	home := firstNonEmptyString(in.Home, s.thisComputer())
	byTitle := map[string]agentproto.IssueRef{}
	for i := range list {
		if list[i].Issue.ID != "" {
			continue
		}
		title := oneLine(list[i].Issue.Title)
		ref, ok := byTitle[title]
		if !ok {
			open := agentproto.IssueOpen{Title: title}
			if proj.ID != "" && !proj.IsSystem() {
				open.Project = s.issueProject(ctx, proj)
			}
			is, err := s.makeIssue(ctx, home, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, open, nil)
			if err != nil {
				s.removeIssues(ctx, made)
				return nil, nil, fmt.Errorf("the task %q could not be made on %s: %w", title, s.computerName(home), err)
			}
			ref = is.Ref()
			byTitle[title], made = ref, append(made, ref)
		}
		list[i].Issue = ref
	}
	return list, made, nil
}

// openStretch is the stretch that goes on, or nil.
func openStretch(owned []issues.Owned) *issues.Owned {
	for i := range owned {
		if owned[i].Span.ToMs == 0 {
			return &owned[i]
		}
	}
	return nil
}

// bindingNow is a chat with its task as they are now.
func (s *Service) bindingNow(sess agentproto.Session) (agentproto.Session, *agentproto.IssueBinding) {
	if latest, _, ok := s.store.FindSessionAny(sess.ID); ok {
		sess = latest
	}
	return sess, sess.Issue.Clone()
}

// bindTo has a chat work on the task of the stretch that goes on, or on none.
// What it was told of a task it had before stays known.
func (s *Service) bindTo(sess agentproto.Session, on *issues.Owned, was *agentproto.IssueBinding, why map[string]agentproto.IssueStretch) (agentproto.Session, error) {
	var b *agentproto.IssueBinding
	if on != nil {
		b = &agentproto.IssueBinding{IssueRef: on.Issue, SinceMs: on.Span.FromMs, From: agentproto.LinkFromProposal, Why: why[on.Issue.ID].Why, Worked: true}
		if was != nil && was.Is(on.Issue) {
			b = was.Clone()
			b.SinceMs = on.Span.FromMs
		}
	}
	updated, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.Issue = b
		return true
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	return updated, err
}

// moveStretches tells every task what changed of the chat's stretches, and the
// ledger whose the changes are that the chat made in them. link says how a
// task got a stretch.
func (s *Service) moveStretches(sess agentproto.Session, from, to []issues.Owned, undo bool, except []string, link func(agentproto.IssueRef) agentproto.ResourceLink) {
	refs := map[string]agentproto.IssueRef{}
	var order []string
	var taken []agentproto.IssueSpan
	for _, o := range slices.Concat(from, to) {
		if _, ok := refs[o.Issue.ID]; !ok {
			order = append(order, o.Issue.ID)
		}
		refs[o.Issue.ID] = o.Issue
	}
	for _, o := range to {
		taken = append(taken, o.Span)
	}
	for _, id := range order {
		ref := refs[id]
		have, want := issues.SpansOf(from, ref), issues.SpansOf(to, ref)
		if add := issues.MinusSpans(want, have); len(add) > 0 {
			l := link(ref)
			l.Resource, l.Relation, l.Spans = *s.sessionResource(sess), agentproto.RelationWorksOn, add
			l.ResourceSeen = agentproto.SessionSeen(sess, s.currentTime().UnixMilli())
			s.tellIssueForUser(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &l})
			for _, span := range add {
				s.claimWork(sess, agentproto.IssueClaim{Issue: ref, FromMs: span.FromMs, ToMs: span.ToMs, Except: except})
			}
		}
		gone := issues.MinusSpans(have, want)
		if len(gone) > 0 {
			s.tellIssueForUser(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{
				Resource: s.sessionResource(sess), Spans: gone, Undo: undo,
			}})
		}
		for _, span := range issues.MinusSpans(gone, taken) {
			s.claimWork(sess, agentproto.IssueClaim{FromMs: span.FromMs, ToMs: span.ToMs})
		}
	}
}

// tellIssueForUser brings a task what the user did.
func (s *Service) tellIssueForUser(ref agentproto.IssueRef, records ...agentproto.IssueRecord) {
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: newID("change"), By: agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, Records: records,
	})
}

// bindElsewhere has a chat, on any computer, work on a task.
func (s *Service) bindElsewhere(ctx context.Context, chat agentproto.Resource, ref agentproto.IssueRef) bool {
	in := agentproto.IssueBindInput{SessionID: chat.ID, Issue: ref}
	var err error
	if chat.Device == s.thisComputer() {
		_, err = s.BindIssue(ctx, in)
	} else {
		var out agentproto.IssueBindOutput
		err = s.callAgentAPI(ctx, chat.Device, "agent.issue.bind", in, &out)
	}
	return err == nil
}

// UndoIssues takes one acceptance back.
func (s *Service) UndoIssues(ctx context.Context, in agentproto.IssueUndo) (agentproto.Session, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(in.SessionID))
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	s.issues.binding.Lock()
	sess, now := s.bindingNow(sess)
	if open := openStretch(in.After); (now == nil) != (open == nil) || now != nil && !now.Is(open.Issue) {
		s.issues.binding.Unlock()
		return sess, errors.New("the chat works on another task by now, so this cannot be undone in one step")
	}
	s.moveStretches(sess, in.After, in.Before, true, nil, func(ref agentproto.IssueRef) agentproto.ResourceLink {
		if in.Was != nil && in.Was.Is(ref) {
			return agentproto.ResourceLink{From: in.Was.From, Why: in.Was.Why}
		}
		return agentproto.ResourceLink{From: agentproto.LinkFromRequest, Why: "it belonged to the task before"}
	})
	was := in.Was.Clone()
	if was != nil && now != nil && was.Is(now.IssueRef) {
		was.Told, was.ToldAtMs = maps.Clone(now.Told), now.ToldAtMs
	}
	sess, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.Issue = was
		return true
	})
	if err == nil {
		s.runsInStretches(sess, in.After, in.Before)
	}
	s.issues.binding.Unlock()
	if err != nil {
		return sess, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	for _, ref := range in.Mentions {
		s.tellIssueForUser(ref, s.unlinkedSession(sess, false))
	}
	for _, chat := range in.Chats {
		out := agentproto.IssueUnbindInput{SessionID: chat.ID, Undo: true}
		if chat.Device == s.thisComputer() {
			_, _ = s.LeaveIssue(out.SessionID, out.Undo)
		} else {
			_ = s.callAgentAPI(ctx, chat.Device, "agent.issue.unbind", out, nil)
		}
	}
	s.removeIssues(ctx, in.Made)
	return sess, nil
}

// removeIssues deletes tasks that were made a moment ago.
func (s *Service) removeIssues(ctx context.Context, refs []agentproto.IssueRef) {
	for _, ref := range refs {
		_, err := s.changeIssue(ctx, ref, newID("change"), agentproto.IssueAuthor{Kind: agentproto.IssueByPerson},
			[]agentproto.IssueRecord{{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}}})
		if err != nil {
			s.diagEvent("issues", "undo_failed", map[string]any{"issue": ref.ID, "error": err.Error()})
		}
	}
}
