package main

import (
	"kong/internal/kongproto"
)
import ()

func (a *app) onRemoteTerminalServerConnected(serverID string, list []kongproto.SessionInfo) {
	sid := normalizeServerID(serverID)
	qualified := a.applyRemoteTerminalSessionIndex(sid, list)

	var toReattach []struct {
		id string
		v  *terminalBlockView
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || a.layout == nil {
			continue
		}
		blk := a.layout.Blocks[id]
		if blk == nil || serverIDForBlock(blk) != sid {
			continue
		}
		if v.term == nil && !v.attaching {
			toReattach = append(toReattach, struct {
				id string
				v  *terminalBlockView
			}{id: id, v: v})
		}
	}
	a.term.mu.Unlock()

	for _, item := range toReattach {
		a.reattachTerminalView(item.id, item.v)
	}
	a.reconcileServerSessionTerminals(qualified)
}
