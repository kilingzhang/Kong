//go:build !ios && !android

package antigravity

import (
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// OnAnsweredInputRecorded appends answered interactive items onto active Antigravity turns.
func (d *Driver) OnAnsweredInputRecorded(req agentproto.PendingRequest, item agentproto.TurnItem) {
	if d == nil || d.svc == nil {
		return
	}
	d.agy.rt.mu.Lock()
	var ts *agyActiveTurnState
	if req.ThreadID != "" {
		ts = d.agy.rt.activeTurns[req.ThreadID]
	}
	if ts == nil && req.SessionID != "" {
		for _, cand := range d.agy.rt.activeTurns {
			if cand != nil && cand.sessionID == req.SessionID && (req.TurnID == "" || cand.turnID == req.TurnID) {
				ts = cand
				break
			}
		}
	}
	d.agy.rt.mu.Unlock()
	if ts == nil {
		return
	}

	var preClose *agentproto.SessionEvent
	ts.mu.Lock()
	if ev, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	replaced := false
	for i := range ts.items {
		if ts.items[i].ID == item.ID {
			ts.items[i] = agentsvc.CloneTurnItem(item)
			replaced = true
			break
		}
	}
	if !replaced {
		ts.items = append(ts.items, agentsvc.CloneTurnItem(item))
	}
	ts.mu.Unlock()

	if preClose != nil {
		d.svc.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		d.svc.EmitSessionEvent(*preClose)
	}
}
