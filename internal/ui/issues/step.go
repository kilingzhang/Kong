package issues

import (
	"slices"

	"kong/internal/agentproto"
	"kong/locales"
)

// Step is what an agent did with its tool for tasks, by the tool's answer.
type Step struct {
	// Address names the task, and Made says that it was made in this step.
	Address string
	Made    bool
	// Link is the ID of a link that was made. Self says that the chat works on the
	// task since then, and Before is the address of the one it had until then.
	Link   string
	Self   bool
	Before string
}

// StepActs are what the chat offers next to such a step: to open the task, and
// to take back what was done. undo is nil once that is gone or changed since.
func (ctl *Controller) StepActs(tx locales.Messages, sess agentproto.Session, s Step) (open, undo func()) {
	ref, ok := agentproto.ParseIssueURI(s.Address)
	if !ok {
		return nil, nil
	}
	e, ok := ctl.issues().Get(ref.ID)
	if !ok || e.DeletedAtMs != 0 {
		return nil, nil
	}
	open = func() { ctl.host.OpenBeside(sess.ID, ref.ID) }
	if !ctl.issues().Reachable(e) {
		return open, nil
	}
	chat := ctl.host.ChatLink(sess)
	works := sess.Issue != nil && sess.Issue.Is(ref)
	fail := func(err error) { ctl.fail(tx, err) }
	// leave has the chat go back to what it worked on before.
	leave := func(then func()) {
		if !works {
			then()
			return
		}
		ctl.issues().Unbind(sess.ID, true, func(err error) {
			if err != nil {
				fail(err)
				return
			}
			if before, ok := agentproto.ParseIssueURI(s.Before); ok {
				ctl.issues().Bind(sess.ID, before, fail)
			}
			then()
		})
	}
	if s.Made {
		others := func(l agentproto.ResourceLink) bool { return isChat(l) && l.Key() != chat.Key() }
		if !e.Open() || slices.ContainsFunc(e.Links, others) {
			return open, nil
		}
		return open, func() {
			leave(func() {
				ctl.change(tx, ref.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}})
			})
		}
	}
	switch {
	case s.Self && works:
		return open, func() { leave(func() {}) }
	case s.Link != "" && slices.ContainsFunc(e.Links, func(l agentproto.ResourceLink) bool { return l.LinkID == s.Link }):
		return open, func() {
			ctl.change(tx, ref.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{LinkID: s.Link, Undo: true}})
		}
	}
	return open, nil
}
