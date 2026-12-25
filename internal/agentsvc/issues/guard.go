//go:build !ios && !android

package issues

import (
	"strings"

	"kong/internal/agentproto"
)

// guard checks a new record against what an agent may do now. Records that are
// stored already are not checked again: they were allowed when they came.
func (s *State) guard(rec agentproto.IssueRecord) error {
	if !rec.By.IsAgent() || rec.Edit == nil && rec.Box == nil {
		return nil
	}
	if s.closed() {
		return refuse("the task is closed and stays as it is, unless the person asks to open it again")
	}
	if e := rec.Edit; e != nil && (e.Title != nil || e.Description != nil) && e.Read > 0 && s.rewritten(rec.By, e.Read) {
		return refuse("the title or the description changed since this chat read the task. Read it, and write again with that change kept")
	}
	return nil
}

// rewritten reports whether somebody else changed the title, the description,
// or a box in it after the record that by read last.
func (s *State) rewritten(by agentproto.IssueAuthor, read int64) bool {
	for i := len(s.timeline) - 1; i >= 0 && s.timeline[i].Seq > read; i-- {
		if e := s.timeline[i]; isText(e) && !e.By.Same(by) {
			return true
		}
	}
	return false
}

func isText(e agentproto.IssueEvent) bool {
	return e.Kind == agentproto.IssueRecordBox ||
		sets(e, agentproto.IssueFieldTitle) || sets(e, agentproto.IssueFieldDescription)
}

// sets reports whether an event gave a field of the task a new value.
func sets(e agentproto.IssueEvent, field string) bool {
	return (e.Kind == agentproto.IssueRecordEdit || e.Kind == agentproto.IssueRecordProposal) && e.Field == field
}

// takeBackFields gives the title, the description, the priority, and the labels
// the values from before a session wrote them. What somebody else wrote after
// that stands.
func (s *State) takeBackFields(wrote func(agentproto.IssueAuthor, int64) bool) {
	before := func(field string) (was string, since int64) {
		for i := len(s.timeline) - 1; i >= 0; i-- {
			e := s.timeline[i]
			if !sets(e, field) {
				continue
			}
			if !wrote(e.By, e.Seq) {
				break
			}
			was, since = e.Was, e.Seq
		}
		return was, since
	}
	if was, since := before(agentproto.IssueFieldTitle); since != 0 {
		s.title = was
	}
	if was, since := before(agentproto.IssueFieldPriority); since != 0 {
		s.priority = was
	}
	if was, since := before(agentproto.IssueFieldLabels); since != 0 {
		s.labels = agentproto.CleanLabels(strings.Split(was, ", "))
	}
	if was, since := before(agentproto.IssueFieldDescription); since != 0 {
		s.description = was
		// Boxes that others ticked in the session's text stay ticked in this one.
		for _, t := range s.ticks {
			if t.seq < since || wrote(t.by, t.seq) {
				continue
			}
			if b, ok := agentproto.FindTextBox(agentproto.TextBoxes(s.description), t.index, t.text); ok && b.On != t.on {
				s.description = agentproto.SetTextBox(s.description, b, t.on)
			}
		}
	}
}
