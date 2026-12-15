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
		pv.Scroll.Y = math.MaxFloat32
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
	pv.Scroll.Y = math.MaxFloat32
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
		clearChatPanePinTop(pv)
		pv.Creating.PinnedBottom = true
		pv.ScrollAnchor.HoldScrollFrames = 0
		pv.Scroll.Y = math.MaxFloat32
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
// turn has passed the pinned message, whether the pane watched it
// arrive or comes back to the session after it. A failed turn lets go too,
// so its error and Retry come into view.
func settlePinForTurns(pv *PaneView, sv *SessionView, sess agentproto.Session, turns [][]AgentTurnSegment) {
	key := pv.ScrollAnchor.PinnedTopStageKey
	if pinnedMessageIsOld(turns, key) || pinnedTurnFailed(sv, sess, key) {
		releaseOldPinTop(pv)
	}
	if key := pv.ScrollAnchor.RestoredPinKey; key != "" {
		pv.ScrollAnchor.RestoredPinKey = ""
		if pinnedMessageIsOld(turns, key) {
			followNewestTurn(pv)
		}
	}
}

// releaseOldPinTop drops a pin whose message a newer turn has passed. A pane
// still following the pin follows the bottom from then on; one the user
// scrolled away from stays where it is.
func releaseOldPinTop(pv *PaneView) {
	follow := pv.ScrollAnchor.PinnedTopFollow
	clearChatPanePinTop(pv)
	if follow {
		followNewestTurn(pv)
	}
}

func followNewestTurn(pv *PaneView) {
	pv.Creating.PinnedBottom = true
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.Scroll.Y = math.MaxFloat32
}

type latestTurnPinStageOpts struct {
	pv                           *PaneView
	turn                         []AgentTurnSegment
	turnIdx                      int
	turnCount                    int
	isLatestTurn                 bool
	latestTurnActive             bool
	latestTurnHasCompletedAnswer bool
	bottomPad                    float32
}

func resolveLatestTurnPinStage(o latestTurnPinStageOpts) (pinStageFrom int, stageH float32) {
	pinStageFrom = -1
	if !o.isLatestTurn || o.pv == nil {
		return pinStageFrom, 0
	}
	vh := o.pv.MdLayout.ChatViewportBounds.H
	if vh <= 0 {
		vh = o.pv.ScrollAnchor.LastViewportH
	}
	if o.pv.ScrollAnchor.PinnedTopStageKey != "" {
		for idx, seg := range o.turn {
			if seg.UserItem != nil && seg.UserItem.Source != "workflow_script" && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
				if agentchat.ItemKey(seg.UserItem) == o.pv.ScrollAnchor.PinnedTopStageKey {
					pinStageFrom = idx
					break
				}
			}
		}
	} else if o.latestTurnActive && !o.latestTurnHasCompletedAnswer && o.turnCount >= 2 {
		pinStageFrom = 0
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

func (a *Controller) applyChatPanePinTopAnchor(c *ui.Context, pv *PaneView, rc *chatPaneRenderCtx, r ui.Rect) {
	if pv == nil || pv.ScrollAnchor.PinnedTopStageKey == "" {
		return
	}
	chatColRect := pv.MdLayout.ChatColHandle.Bounds(c)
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
	if !pv.ScrollAnchor.PinnedTopFollow {
		return
	}
	justArmed := pv.ScrollAnchor.PinnedTopJustArmed
	pv.ScrollAnchor.PinnedTopJustArmed = false
	if !justArmed && (pv.Scroll.Active() || rc.flags.holdingDisclosure) {
		pv.ScrollAnchor.PinnedTopFollow = false
		return
	}
	if pv.MdLayout.ResizeFreeze.frozen || pv.MdLayout.HasChatSelection {
		return
	}
	msgOffsetInCol := max(float32(0), pinMsgRect.Y-chatColRect.Y)
	topInset := float32(18)
	if msgOffsetInCol > 0.5 {
		topInset = 8
	}
	targetY := max(float32(0), min(pv.Scroll.MaxY, msgOffsetInCol+(18-topInset)))
	if math.Abs(float64(pv.Scroll.Y-targetY)) > 0.5 {
		pv.Scroll.Y = targetY
		pv.ScrollAnchor.LastMaxY = pv.Scroll.MaxY
		c.Invalidate()
	}
	pv.ScrollAnchor.LastRenderedScrollY = pv.Scroll.Y
}
