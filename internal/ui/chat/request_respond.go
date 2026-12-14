package chat

import (
	"context"
	"errors"
	"reflect"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func mergeOverlayMapInto(dst *map[string]*agentproto.TurnItemOverlay, src map[string]*agentproto.TurnItemOverlay, fromDiskCache bool) bool {
	if len(src) == 0 {
		return false
	}
	changed := false
	for pid, ov := range src {
		if ov == nil || (fromDiskCache && gateway.TransientOverlayStatus(ov.Status)) {
			continue
		}
		if *dst == nil {
			*dst = make(map[string]*agentproto.TurnItemOverlay, len(src))
		}
		cur := (*dst)[pid]
		if cur == nil || ov.UpdatedAtMs >= cur.UpdatedAtMs || gateway.TransientOverlayStatus(cur.Status) {
			if !reflect.DeepEqual(cur, ov) {
				(*dst)[pid] = ov.Clone()
				changed = true
			}
		}
	}
	return changed
}

func mergePendingRequestsPreservingOverlays(prev, next []agentproto.PendingRequest, fromDiskCache bool) []agentproto.PendingRequest {
	out := agentchat.ClonePendingRequests(next)
	if len(out) == 0 || len(prev) == 0 {
		return out
	}
	prevByID := make(map[string]agentproto.PendingRequest, len(prev))
	for _, p := range prev {
		if p.ID != "" && len(p.ExtensionOverlays) > 0 {
			prevByID[p.ID] = p
		}
	}
	for i := range out {
		old, ok := prevByID[out[i].ID]
		if !ok {
			continue
		}
		for pid, oldOv := range old.ExtensionOverlays {
			if oldOv == nil || (fromDiskCache && gateway.TransientOverlayStatus(oldOv.Status)) {
				continue
			}
			cur := out[i].ExtensionOverlays[pid]
			if cur == nil || (oldOv.UpdatedAtMs > cur.UpdatedAtMs && !gateway.TransientOverlayStatus(oldOv.Status)) {
				if out[i].ExtensionOverlays == nil {
					out[i].ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(old.ExtensionOverlays))
				}
				out[i].ExtensionOverlays[pid] = oldOv.Clone()
			}
		}
	}
	return out
}

func (a *Controller) recordRequestTranslationFailure(sessionID, requestID, errMsg string, dec agentproto.RequestDecision) {
	wl := a.Host.EnsureLayout()
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		blk := wl.Blocks[blockID]
		if pv.ReqDeck.ReqActiveID == requestID || (blk != nil && blk.SessionID == sessionID) {
			if pv.ReqDeck.ReqTranslationErrors == nil {
				pv.ReqDeck.ReqTranslationErrors = make(map[string]string, 1)
			}
			if pv.ReqDeck.ReqFailedDecisions == nil {
				pv.ReqDeck.ReqFailedDecisions = make(map[string]agentproto.RequestDecision, 1)
			}
			pv.ReqDeck.ReqTranslationErrors[requestID] = errMsg
			pv.ReqDeck.ReqFailedDecisions[requestID] = dec
		}
	}
}

func (a *Controller) AgentRespondRequest(sessionID, requestID string, decision agentproto.RequestDecision) {
	if sessionID == "" || requestID == "" {
		return
	}
	if a.State.ReqInFlight == nil {
		a.State.ReqInFlight = make(map[string]bool)
	}
	if a.State.ReqInFlight[requestID] {
		return
	}
	wl := a.Host.EnsureLayout()
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		if pv.ReqDeck.ReqActiveID == requestID && pv.ReqDeck.reqSubmitting {
			return
		}
		if blk := wl.Blocks[blockID]; blk != nil && blk.SessionID == sessionID && (pv.ReqDeck.ReqActiveID == "" || pv.ReqDeck.ReqActiveID == requestID) {
			pv.ReqDeck.reqSubmitting = true
		}
		if pv.ReqDeck.ReqActiveID == requestID {
			pv.ReqDeck.reqSubmitting = true
		}
		if pv.ReqDeck.ReqTranslationErrors != nil {
			delete(pv.ReqDeck.ReqTranslationErrors, requestID)
		}
		if pv.ReqDeck.ReqFailedDecisions != nil {
			delete(pv.ReqDeck.ReqFailedDecisions, requestID)
		}
	}
	a.State.ReqInFlight[requestID] = true
	a.Host.InvalidateAllWindows()

	sv := a.State.EnsureSessionView(sessionID)
	finish := func(err error) {
		delete(a.State.ReqInFlight, requestID)
		curLayout := a.Host.EnsureLayout()
		for blockID, pv := range a.State.Panes {
			if pv == nil {
				continue
			}
			blk := curLayout.Blocks[blockID]
			if pv.ReqDeck.ReqActiveID == requestID || (blk != nil && blk.SessionID == sessionID) {
				pv.ReqDeck.reqSubmitting = false
			}
		}
		if err == nil || errors.Is(err, agentproto.ErrRequestNotFound) {
			a.applyAgentRequestResolved(sv, agentproto.SessionEvent{
				SessionID: sessionID,
				RequestID: requestID,
			})
		} else {
			RollbackAnsweredUserInput(sv, requestID)
			if msg, isTransErr := translationui.SendErrorMessage(err); isTransErr {
				sv.ClearTurnError()
				sv.ContentSeq++
				a.recordRequestTranslationFailure(sessionID, requestID, msg, decision)
			} else {
				sv.SetTurnError(err.Error(), "", "")
				sv.ContentSeq++
				a.ShowAgentActionFailure(sessionID, err.Error())
			}
		}
		a.Host.InvalidateAllWindows()
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		err := a.chatPort().RespondRequest(ctx, sid, sessionID, requestID, decision)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	})
}
