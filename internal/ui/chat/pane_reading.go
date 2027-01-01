package chat

import (
	"math"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// What is said in a chat comes up from below, out of the message box, and what
// stood there before moves up to make room for it. The message stands still at
// the top from then on, while the answer grows below it.

// carryLasts is how long after a new message the messages move to their place.
// Later changes, such as the computer's copy of the message taking the place of
// this one, show at once.
const carryLasts = 600 * time.Millisecond

// paneReading is where the reader of a pane is in the messages.
type paneReading struct {
	// boxPrefix is for a pane beside another of the same chat, see boxScrollKey.
	boxPrefix string
	// Held is the message that stands at the top while its turn is worked on, by
	// its key, and HeldIn the session it was sent in, empty until the computer
	// has made one. justHeld is set until the messages were drawn with it.
	Held     string
	HeldIn   string
	justHeld bool
	// came is when something new began to come up from below.
	came time.Time
	// list is what shows the messages, nil while the pane shows none.
	list *paneList
}

// paneList is how the list of messages answers the pane.
type paneList struct {
	// toNewest goes to the end, at once or in steps the eye can follow.
	toNewest func(glide bool)
	// follows reports whether the list goes on with what comes in: it shows its
	// end, or the message held at the top.
	follows func() bool
	now     func() time.Time
}

// Follows reports whether the pane goes on with what comes in. One that shows no
// messages does once it will.
func (pv *PaneView) Follows() bool {
	return pv.Reading.list == nil || pv.Reading.list.follows()
}

// letGo has no message stand at the top any more.
func (pv *PaneView) letGo() {
	pv.Reading.Held, pv.Reading.HeldIn, pv.Reading.justHeld = "", "", false
}

// showNewest goes to the newest turn at once.
func (pv *PaneView) showNewest() {
	pv.Reading.came = time.Time{}
	if pv.Reading.list != nil {
		pv.Reading.list.toNewest(false)
		return
	}
	pv.Scroll.ScrollTo(0, math.MaxFloat32)
}

// carryToNewest goes to what was just said in a session, in steps the eye can
// follow if the pane shows that session. One just opened starts there.
func (pv *PaneView) carryToNewest(sessionID string) {
	if list := pv.Reading.list; list != nil && sessionID != "" && pv.Shown == sessionID {
		pv.Reading.came = list.now()
		list.toNewest(true)
		return
	}
	pv.showNewest()
}

// OpenAtNewest forgets where the reader was in the pane and shows the newest
// turn, where every session opens.
func (pv *PaneView) OpenAtNewest() {
	pv.letGo()
	pv.showNewest()
}

func (a *Controller) armChatPanePinTop(blockID, sessionID, itemKey string) {
	if a == nil || blockID == "" || itemKey == "" {
		return
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return
	}
	// A messenger keeps the newest at the bottom.
	if sess, ok := a.AgentFindSession(sessionID); !ok || !sess.IsBotChat() {
		pv.Reading.Held, pv.Reading.HeldIn, pv.Reading.justHeld = itemKey, sessionID, true
	}
	pv.carryToNewest(sessionID)
}

// panesOf are the panes that show a session.
func (a *Controller) panesOf(sessionID string) map[string]*PaneView {
	panes := map[string]*PaneView{}
	if a == nil || a.Host == nil || sessionID == "" {
		return panes
	}
	layout := a.Host.EnsureLayout()
	if layout == nil {
		return panes
	}
	for _, blk := range layout.Blocks {
		if blk != nil && blk.SessionID == sessionID && a.State.Panes[blk.ID] != nil {
			panes[blk.ID] = a.State.Panes[blk.ID]
		}
	}
	return panes
}

func (a *Controller) armSessionPinTop(sessionID, itemKey string) {
	for blockID := range a.panesOf(sessionID) {
		a.armChatPanePinTop(blockID, sessionID, itemKey)
	}
}

// releaseChatPanePinTopForSession lets go of a message when its session ends in
// error, so that the error and its Retry come back into view at the bottom.
func (a *Controller) releaseChatPanePinTopForSession(sessionID string) {
	changed := false
	for _, pv := range a.panesOf(sessionID) {
		if pv.Reading.Held != "" {
			pv.OpenAtNewest()
			changed = true
		}
	}
	if changed {
		a.Host.InvalidateAllWindows()
	}
}

// heldIsOld reports whether a newer turn, such as a goal's next step, started
// after the message held at the top. It then belongs to an older turn, and the
// pane should follow the newest work instead.
func heldIsOld(turns [][]AgentTurnSegment, key string) bool {
	if key == "" || strings.HasPrefix(key, outboxRowPrefix) {
		return false
	}
	newer := false
	for _, turn := range slices.Backward(turns) {
		starts := false
		for _, seg := range turn {
			if seg.UserItem != nil && agentchat.ItemKey(seg.UserItem) == key {
				return newer
			}
			starts = starts || seg.UserItem != nil
		}
		newer = newer || starts
	}
	return false
}

// heldIsGone reports whether the chat no longer has the message, such as one the
// user rolled back. One in the outbox is not part of the turns yet.
func heldIsGone(turns [][]AgentTurnSegment, key string) bool {
	if key == "" || strings.HasPrefix(key, outboxRowPrefix) {
		return false
	}
	return !slices.ContainsFunc(turns, func(turn []AgentTurnSegment) bool {
		return slices.ContainsFunc(turn, func(seg AgentTurnSegment) bool {
			return seg.UserItem != nil && agentchat.ItemKey(seg.UserItem) == key
		})
	})
}

// heldTurnFailed reports whether the turn of the message ended in an error. A
// session that settles a turn first, such as a bot's, is only called failed in
// the session list, after the turn's last event.
func heldTurnFailed(sv *SessionView, sess agentproto.Session, key string) bool {
	if key == "" || sv == nil || sess.Status != "error" {
		return false
	}
	for _, it := range slices.Backward(sv.Items) {
		if it != nil && it.Kind == "user" && agentchat.ItemKey(it) == key {
			return it.TurnID != "" && sv.TurnStatus[it.TurnID] == "failed"
		}
	}
	return false
}

// settleHeld keeps the message held at the top in step with the turns: a newer
// one takes its place, and one whose turn is over with an error, or that is gone,
// is let go of.
func (pv *PaneView) settleHeld(sv *SessionView, sess agentproto.Session, turns [][]AgentTurnSegment) {
	at := &pv.Reading
	if at.HeldIn == "" && at.Held != "" && sess.ID != "" {
		at.HeldIn = sess.ID
	} else if at.HeldIn != "" && at.HeldIn != sess.ID {
		pv.letGo()
	}
	gone := !at.justHeld && heldIsGone(turns, at.Held)
	if gone || heldIsOld(turns, at.Held) || heldTurnFailed(sv, sess, at.Held) {
		// One that the user scrolled away from stays where it is.
		follows := pv.Follows()
		pv.letGo()
		if follows {
			pv.carryToNewest(sess.ID)
		}
	}
	if n := len(turns); n > 0 && !sess.IsBotChat() {
		pv.holdNewest(sess.ID, sv.ActiveTurnID, turns[n-1])
	}
}

// holdNewest holds the newest message of the turn being worked on at the top,
// wherever it was sent from, so that the answer grows below a message that stands
// still. A pane that the user scrolled away from stays where it is.
func (pv *PaneView) holdNewest(sessionID, workingTurnID string, turn []AgentTurnSegment) {
	at := &pv.Reading
	if workingTurnID == "" || at.justHeld || strings.HasPrefix(at.Held, outboxRowPrefix) {
		return
	}
	newest := ""
	for _, seg := range turn {
		if isPinnableMessage(seg.UserItem) && seg.UserItem.TurnID == workingTurnID {
			newest = agentchat.ItemKey(seg.UserItem)
		}
	}
	if newest == "" || newest == at.Held {
		return
	}
	follows := at.Held != "" && pv.Follows()
	at.Held, at.HeldIn, at.justHeld = newest, sessionID, false
	if follows {
		pv.carryToNewest(sessionID)
	}
}

// isPinnableMessage reports whether an item is a message the chat shows as one,
// not a script or a handoff Kong wrote for the agent.
func isPinnableMessage(it *AgentRenderItem) bool {
	return it != nil && it.Source != "workflow_script" && !IsInternalSchedulerHandoffPrompt(it.Text)
}
