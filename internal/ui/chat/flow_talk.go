package chat

import (
	"math"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A chat about a Workflow or a run (docs/specs/workflows.md 4.8): beside the
// canvas, or as a screen of a phone.

// paneAbout is what a new chat of a pane is started for. It is sent along with
// the first message.
type paneAbout struct {
	Issue *agentproto.IssueRef // a task
	Talk  agentproto.FlowTalk  // a Workflow or a run
	// ApartDraft says that the pane was opened for one of them, so that its text
	// does not mix with what is written for the next new chat of the project.
	ApartDraft bool
}

// TalkOf is what the chat of a pane is about, and working whether its agent is
// at work.
func (a *Controller) TalkOf(blk *kit.UIBlock) (talk agentproto.FlowTalk, working bool) {
	if blk == nil {
		return talk, false
	}
	if blk.SessionID == "" {
		pv := a.State.EnsurePaneView(blk.ID)
		return pv.Talk, pv.Creating.CreatingSession
	}
	sess, _ := a.AgentFindSession(blk.SessionID)
	return sess.Talk, sess.HasActiveWork()
}

// StartTalkChat opens a new chat about a Workflow or a run: in blk, the tab
// beside the canvas, or for nil where new chats open. The text of another such
// chat that has not begun yet is kept for when the user comes back to it.
func (a *Controller) StartTalkChat(talk agentproto.FlowTalk, projectID string, blk *kit.UIBlock) *kit.UIBlock {
	about := paneAbout{Talk: talk, ApartDraft: true}
	if blk == nil {
		if blk = a.startDraft(projectID, "", about); blk != nil {
			a.bringTalk(a.State.EnsurePaneView(blk.ID))
		}
		return blk
	}
	pv := a.State.EnsurePaneView(blk.ID)
	if blk.SessionID == "" && pv.Talk == talk {
		return blk
	}
	a.leaveTalk(blk, pv)
	a.leaveFlow(blk, pv)
	pv.paneAbout = paneAbout{ApartDraft: true}
	a.SwitchChatBlockToDraft(blk, projectID)
	pv.paneAbout, pv.TargetProjectID = about, projectID
	a.bringTalk(pv)
	a.Host.InvalidateAllWindows()
	return blk
}

// leaveTalk keeps what stands in the message box of a chat about a Workflow
// that has not begun, before the pane shows something else.
func (a *Controller) leaveTalk(blk *kit.UIBlock, pv *PaneView) {
	if blk.SessionID != "" || pv.Talk == (agentproto.FlowTalk{}) || pv.Creating.CreatingSession {
		return
	}
	if a.talksLeft == nil {
		a.talksLeft = make(map[agentproto.FlowTalk]*SessionView)
	}
	left := NewAgentSessionView()
	ApplyAgentPaneDraftToSession(left, pv)
	a.talksLeft[pv.Talk] = left
}

func (a *Controller) bringTalk(pv *PaneView) {
	if left := a.talksLeft[pv.Talk]; left != nil {
		restoreAgentPaneDraftFromSession(pv, left)
		delete(a.talksLeft, pv.Talk)
	}
}

// WriteTalk puts words into the message box of blk for the user to send: in
// place of was, or after what they wrote themselves.
func (a *Controller) WriteTalk(blk *kit.UIBlock, was, words string) {
	pv := a.State.EnsurePaneView(blk.ID)
	if pv.Draft != "" && pv.Draft != was {
		words = pv.Draft + "\n" + words
	}
	// Put in as if it were typed, which leaves the caret behind it.
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: words}
	pv.CompFocus.ComposerHandle.Focus()
	a.Host.InvalidateAllWindows()
}

// talkGreeting is the title over the message box of a new chat.
func (a *Controller) talkGreeting(tx locales.Messages, blk *kit.UIBlock) string {
	if talk, _ := a.TalkOf(blk); talk.About != "" {
		return a.Host.FlowTalkName(tx, talk)
	}
	return tx.AgentEmptySessionReady()
}

// talkPlaceholder says what to write in a chat about a Workflow or a run, ""
// for any other.
func (a *Controller) talkPlaceholder(tx locales.Messages, blk *kit.UIBlock) string {
	talk, _ := a.TalkOf(blk)
	switch a.Host.FlowTalkNow(blk, talk).About {
	case agentproto.FlowTalkNew:
		return tx.FlowTalkMake()
	case agentproto.FlowTalkWorkflow, agentproto.FlowTalkRun:
		return tx.FlowTalkChange()
	}
	return ""
}
