package sidebar

import (
	"strconv"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// How a row stands: the chat itself, and those that work for it, which have no
// row of their own (docs/specs/session-list.md).
func (ctl *Controller) helpers(id string) agentproto.HelperState {
	return ctl.h.SessionRows().Helpers(id)
}

// OwnPendingCounts counts what waits for the user in a chat itself.
func (ctl *Controller) OwnPendingCounts(sess agentproto.Session) (total, approvals int) {
	total = sess.PendingCount
	approvals = sess.PendingApprovalCount
	if info := ctl.h.SessionViewInfo(sess.ID); info.PendingRequests > 0 {
		if info.PendingRequests >= total {
			total = info.PendingRequests
			approvals = info.PendingApprovals
		} else if info.PendingApprovals > approvals {
			approvals = info.PendingApprovals
		}
	}
	return total + sess.FlowsWaiting, approvals
}

// SessionPendingCounts counts what waits for the user in the row of a chat: its
// own questions, those of its helpers, and those of the hive that lives in it.
func (ctl *Controller) SessionPendingCounts(sess agentproto.Session) (total, approvals int) {
	total, approvals = ctl.OwnPendingCounts(sess)
	h := ctl.helpers(sess.ID)
	total, approvals = total+h.Waiting, approvals+h.Approvals
	if r, room := ctl.roomRow(sess.ID); room {
		total = max(total, r.Waiting)
	}
	return total, approvals
}

func (ctl *Controller) SessionPendingCount(sess agentproto.Session) int {
	total, _ := ctl.SessionPendingCounts(sess)
	return total
}

// rowAsksApproval reports whether something in a row waits for an approval, and
// not only for an answer.
func (ctl *Controller) rowAsksApproval(sess agentproto.Session, pending, approvals int) bool {
	if own, ownApprovals := ctl.OwnPendingCounts(sess); own > 0 {
		return approvals > ownApprovals || kit.SessionHasPendingApproval(sess, own, ownApprovals)
	}
	return pending > 0 && approvals > 0
}

// AsksInRow is the helper whose question the row of a chat shows, "" when the
// chat asks something itself or nobody does.
func (ctl *Controller) AsksInRow(sess agentproto.Session) string {
	if own, _ := ctl.OwnPendingCounts(sess); own > 0 {
		return ""
	}
	return ctl.helpers(sess.ID).WaitingID
}

// RowWorks reports whether the chat of a row or something that works for it is
// at work.
func (ctl *Controller) RowWorks(sess agentproto.Session) bool {
	if kit.SessionHasActiveWork(sess) || ctl.helpers(sess.ID).Working > 0 {
		return true
	}
	r, room := ctl.roomRow(sess.ID)
	return room && r.Busy
}

// RowUnread reports whether a row has something to read. While it works it says
// so instead.
func (ctl *Controller) RowUnread(sess agentproto.Session) bool {
	return (sess.HasUnread || ctl.helpers(sess.ID).Unread) && !ctl.RowWorks(sess)
}

type sidebarSessionPriority int

const (
	sidebarNeedsInput sidebarSessionPriority = iota
	sidebarUnreadFailure
	sidebarUnreadResult
	sidebarOrdinarySession
)

func (ctl *Controller) rowPriority(sess agentproto.Session) sidebarSessionPriority {
	switch {
	case ctl.SessionPendingCount(sess) > 0:
		return sidebarNeedsInput
	case !ctl.RowUnread(sess):
		return sidebarOrdinarySession
	case sess.Status == "error":
		return sidebarUnreadFailure
	}
	return sidebarUnreadResult
}

// RowHelp says in the second line of a row how far the work done for the chat
// is: the step of its run, or how many helpers are at work. It is "" when none
// is done.
func (ctl *Controller) RowHelp(tx locales.Messages, sess agentproto.Session) string {
	if at, of := agentproto.FlowStepAt(sess.FlowSteps); of > 0 {
		return tx.SidebarFlowStepFmt(at, of)
	}
	switch h := ctl.helpers(sess.ID); {
	case h.Working == 0:
		return ""
	case h.All == 1:
		return tx.SidebarHelperAtWork()
	default:
		return tx.SidebarHelpersAtWorkFmt(h.Working, h.All)
	}
}

// rowHelpShort is RowHelp for a row of one line.
func (ctl *Controller) rowHelpShort(sess agentproto.Session) string {
	at, of := agentproto.FlowStepAt(sess.FlowSteps)
	if of == 0 {
		h := ctl.helpers(sess.ID)
		if h.All <= 1 {
			return "" // that one works is what the row shows already
		}
		at, of = h.Working, h.All
	}
	return strconv.Itoa(at) + "/" + strconv.Itoa(of)
}
