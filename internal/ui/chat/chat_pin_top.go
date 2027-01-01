package chat

import (
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

func clearChatPanePinTop(pv *PaneView) {
	if pv == nil {
		return
	}
	pv.ScrollAnchor.PinnedTopSessionID = ""
	pv.ScrollAnchor.PinnedTopStageKey = ""
	pv.ScrollAnchor.PinnedTopFollow = false
	pv.ScrollAnchor.PinnedTopJustArmed = false
	pv.ScrollAnchor.PinnedTopOutboxSpacerH = 0
	pv.ScrollAnchor.PinnedTopMsgHandle = ui.Handle{}
}

func (a *Controller) armChatPanePinTop(blockID, sessionID, itemKey string) {
	if a == nil || blockID == "" || itemKey == "" {
		return
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return
	}
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.IsBotChat() {
		// A messenger keeps the newest at the bottom.
		pv.Creating.PinnedBottom = true
		pv.carryToNewest(sessionID)
		return
	}
	pv.ScrollAnchor.PinnedTopSessionID = sessionID
	pv.ScrollAnchor.PinnedTopStageKey = itemKey
	pv.ScrollAnchor.PinnedTopFollow = true
	pv.ScrollAnchor.PinnedTopJustArmed = true
	pv.ScrollAnchor.PinnedTopOutboxSpacerH = 0
	pv.ScrollAnchor.PinnedTopMsgHandle = ui.Handle{}
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.Creating.PinnedBottom = false
	pv.carryToNewest(sessionID)
}

func (a *Controller) armSessionPinTop(sessionID, itemKey string) {
	if a == nil || a.Host == nil || sessionID == "" || itemKey == "" {
		return
	}
	layout := a.Host.EnsureLayout()
	if layout == nil {
		return
	}
	for _, blk := range layout.Blocks {
		if blk != nil && blk.SessionID == sessionID {
			a.armChatPanePinTop(blk.ID, sessionID, itemKey)
		}
	}
}

// releaseChatPanePinTopForSession drops a pinned turn when the session ends in
// error so the error banner and its Retry action return to view at the bottom.
func (a *Controller) releaseChatPanePinTopForSession(sessionID string) {
	if a == nil || a.Host == nil || sessionID == "" {
		return
	}
	layout := a.Host.EnsureLayout()
	if layout == nil {
		return
	}
	changed := false
	for _, blk := range layout.Blocks {
		if blk == nil || blk.SessionID != sessionID {
			continue
		}
		pv := a.State.Panes[blk.ID]
		if pv == nil || (pv.ScrollAnchor.PinnedTopStageKey == "" && pv.ScrollAnchor.PinnedTopSessionID == "") {
			continue
		}
		openAtNewestTurn(pv)
		changed = true
	}
	if changed {
		a.Host.InvalidateAllWindows()
	}
}

// pinnedMessageIsOld reports whether a newer turn, such as a goal's next
// step, started after the message the pane pinned to the top. That message
// then belongs to an older turn and the pane should follow the newest work
// instead.
func pinnedMessageIsOld(turns [][]AgentTurnSegment, key string) bool {
	if key == "" || strings.HasPrefix(key, "outbox-") {
		return false
	}
	newer := false
	for i := len(turns) - 1; i >= 0; i-- {
		starts := false
		for _, seg := range turns[i] {
			if seg.UserItem != nil && agentchat.ItemKey(seg.UserItem) == key {
				return newer
			}
			starts = starts || seg.UserItem != nil
		}
		newer = newer || starts
	}
	return false
}

// pinnedMessageIsGone reports whether the timeline no longer has the pinned
// message, such as one the user rolled back. A message in the outbox is not
// part of the turns yet.
func pinnedMessageIsGone(turns [][]AgentTurnSegment, key string) bool {
	if key == "" || strings.HasPrefix(key, "outbox-") {
		return false
	}
	return !slices.ContainsFunc(turns, func(turn []AgentTurnSegment) bool {
		return slices.ContainsFunc(turn, func(seg AgentTurnSegment) bool {
			return seg.UserItem != nil && agentchat.ItemKey(seg.UserItem) == key
		})
	})
}

// pinnedTurnFailed reports whether the turn of the pinned message ended in an
// error. A session that settles a turn first, such as a bot's, is only called
// failed in the session list, after the turn's last event.
func pinnedTurnFailed(sv *SessionView, sess agentproto.Session, key string) bool {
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

// settlePinForTurns lets the pane follow the newest work once a newer
// turn has passed the pinned message, or the message is gone from the
// timeline. A failed turn lets go too, so its error and Retry come into view.
func settlePinForTurns(pv *PaneView, sv *SessionView, sess agentproto.Session, turns [][]AgentTurnSegment) {
	key := pv.ScrollAnchor.PinnedTopStageKey
	gone := !pv.ScrollAnchor.PinnedTopJustArmed && pinnedMessageIsGone(turns, key)
	if gone || pinnedMessageIsOld(turns, key) || pinnedTurnFailed(sv, sess, key) {
		releaseOldPinTop(pv)
	}
}

// holdNewestMessage makes the newest message of the turn being worked on the
// one the pane keeps at the top, wherever it was sent from, so the answer grows
// below a message that stands still. A pane the user scrolled away from stays
// where it is.
func holdNewestMessage(pv *PaneView, sessionID, workingTurnID string, turn []AgentTurnSegment) {
	held := pv.ScrollAnchor.PinnedTopStageKey
	if workingTurnID == "" || pv.ScrollAnchor.PinnedTopJustArmed || strings.HasPrefix(held, "outbox-") {
		return
	}
	newest := ""
	for _, seg := range turn {
		if isPinnableMessage(seg.UserItem) && seg.UserItem.TurnID == workingTurnID {
			newest = agentchat.ItemKey(seg.UserItem)
		}
	}
	if newest == "" || newest == held {
		return
	}
	follow := pv.ScrollAnchor.PinnedTopFollow
	clearChatPanePinTop(pv)
	pv.ScrollAnchor.PinnedTopSessionID = sessionID
	pv.ScrollAnchor.PinnedTopStageKey = newest
	if follow {
		goOnToNewestTurn(pv, sessionID)
	}
}

// isPinnableMessage reports whether an item is a message the timeline draws as
// one, not a script or a handoff Kong wrote for the agent.
func isPinnableMessage(it *AgentRenderItem) bool {
	return it != nil && it.Source != "workflow_script" && !IsInternalSchedulerHandoffPrompt(it.Text)
}

// releaseOldPinTop drops a pin whose message a newer turn has passed. A pane
// still following the pin follows the bottom from then on; one the user
// scrolled away from stays where it is.
func releaseOldPinTop(pv *PaneView) {
	follow, sessionID := pv.ScrollAnchor.PinnedTopFollow, pv.ScrollAnchor.PinnedTopSessionID
	clearChatPanePinTop(pv)
	if follow {
		goOnToNewestTurn(pv, sessionID)
	}
}

// openAtNewestTurn forgets where the reader was in the pane and shows the
// newest turn, the place every session opens at.
func openAtNewestTurn(pv *PaneView) {
	clearChatPanePinTop(pv)
	followNewestTurn(pv)
}

func followNewestTurn(pv *PaneView) {
	pv.Creating.PinnedBottom = true
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.ScrollAnchor.carry = timelineCarry{}
	pv.Scroll.Y = math.MaxFloat32
}

// goOnToNewestTurn takes a chat that is on screen to a turn that began in it.
func goOnToNewestTurn(pv *PaneView, sessionID string) {
	pv.Creating.PinnedBottom = true
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.carryToNewest(sessionID)
}

type latestTurnPinStageOpts struct {
	pv           *PaneView
	turn         []AgentTurnSegment
	turnIdx      int
	isLatestTurn bool
	bottomPad    float32
}

// resolveLatestTurnPinStage returns where the held message stands in the
// latest turn, and the height that gives it room to stay at the top while
// little stands below it.
func resolveLatestTurnPinStage(o latestTurnPinStageOpts) (pinStageFrom int, stageH float32) {
	pinStageFrom = -1
	if !o.isLatestTurn || o.pv == nil || o.pv.ScrollAnchor.PinnedTopStageKey == "" {
		return pinStageFrom, 0
	}
	vh := o.pv.MdLayout.ChatViewportBounds.H
	if vh <= 0 {
		vh = o.pv.ScrollAnchor.LastViewportH
	}
	for idx, seg := range o.turn {
		if isPinnableMessage(seg.UserItem) && agentchat.ItemKey(seg.UserItem) == o.pv.ScrollAnchor.PinnedTopStageKey {
			pinStageFrom = idx
			break
		}
	}
	if pinStageFrom < 0 {
		return pinStageFrom, 0
	}
	topInset := float32(18)
	if o.turnIdx > 0 || pinStageFrom > 0 {
		topInset = 8
	}
	stageH = max(float32(0), vh-topInset-o.bottomPad)
	return pinStageFrom, stageH
}

// measureAfterTurns notes the height of what stands below the turns. The room
// under the held message gives way by as much, so that a notice is in view
// above the composer and not below the fold.
func measureAfterTurns(c *ui.Context, pv *PaneView, chatCol ui.Rect) {
	turns := pv.ScrollAnchor.turnsHandle.Bounds(c)
	if turns.H <= 0 || chatCol.H <= 0 {
		return
	}
	after := max(float32(0), chatCol.Y+chatCol.H-turns.Y-turns.H)
	if math.Abs(float64(after-pv.ScrollAnchor.afterTurnsH)) > 0.5 {
		pv.ScrollAnchor.afterTurnsH = after
		c.Invalidate()
	}
}

func (a *Controller) applyChatPanePinTopAnchor(c *ui.Context, pv *PaneView, rc *chatPaneRenderCtx, r ui.Rect) {
	if pv == nil || pv.ScrollAnchor.PinnedTopStageKey == "" {
		return
	}
	chatColRect := pv.MdLayout.ChatColHandle.Bounds(c)
	measureAfterTurns(c, pv, chatColRect)
	pinMsgRect := pv.ScrollAnchor.PinnedTopMsgHandle.Bounds(c)
	if chatColRect.H <= 0 || pinMsgRect.H <= 0 {
		return
	}
	if strings.HasPrefix(pv.ScrollAnchor.PinnedTopStageKey, "outbox-") && r.H > 0 {
		msgOffsetInCol := max(float32(0), pinMsgRect.Y-chatColRect.Y)
		topInset := float32(18)
		if msgOffsetInCol > 0.5 {
			topInset = 8
		}
		tailContentH := max(float32(0), (chatColRect.H-rc.pinOutboxSpacerUsed)-msgOffsetInCol)
		targetSpacer := max(float32(0), (r.H-topInset-rc.bottomPad)-tailContentH)
		if math.Abs(float64(targetSpacer-pv.ScrollAnchor.PinnedTopOutboxSpacerH)) > 0.5 {
			pv.ScrollAnchor.PinnedTopOutboxSpacerH = targetSpacer
			c.Invalidate()
		}
	} else if pv.ScrollAnchor.PinnedTopOutboxSpacerH != 0 {
		pv.ScrollAnchor.PinnedTopOutboxSpacerH = 0
	}
	justArmed := pv.ScrollAnchor.PinnedTopJustArmed
	pv.ScrollAnchor.PinnedTopJustArmed = false
	if !justArmed && pv.Scroll.Active() {
		pv.ScrollAnchor.PinnedTopFollow = false
		return
	}
	if pv.MdLayout.HasChatSelection {
		return
	}
	msgOffsetInCol := max(float32(0), pinMsgRect.Y-chatColRect.Y)
	topInset := float32(18)
	if msgOffsetInCol > 0.5 {
		topInset = 8
	}
	topY := msgOffsetInCol + (18 - topInset)
	targetY := max(float32(0), min(pv.Scroll.MaxY, topY))
	if !pv.ScrollAnchor.PinnedTopFollow {
		// At the bottom with all of the turn in view the message stands at the
		// top already: hold it there before the answer outgrows the view.
		if !pv.Creating.PinnedBottom || rc.flags.holdingDisclosure || math.Abs(float64(pv.Scroll.MaxY-topY)) > 1 {
			return
		}
		pv.ScrollAnchor.PinnedTopFollow = true
		pv.Creating.PinnedBottom = false
	}
	targetY = pv.carried(c, targetY, r.H, a.Host.AgentMotionDisabled(c))
	if math.Abs(float64(pv.Scroll.Y-targetY)) > 0.01 {
		pv.Scroll.Y = targetY
		pv.ScrollAnchor.LastMaxY = pv.Scroll.MaxY
		c.Invalidate()
	}
	pv.ScrollAnchor.LastRenderedScrollY = pv.Scroll.Y
}
