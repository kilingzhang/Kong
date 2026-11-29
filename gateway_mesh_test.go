package main

import (
	"kong/internal/ui/kit"
	"kong/internal/kongproto"
	terminalui "kong/internal/ui/terminal"
)

func (a *app) onRemoteTerminalServerConnected(serverID string, list []kongproto.SessionInfo) {
	sid := normalizeServerID(serverID)
	qualified := a.gwMgr().ApplyRemoteTerminalSessionIndex(sid, list)

	var toReattach []struct {
		id string
		v  *terminalui.BlockView
	}
	if a.layout != nil {
		for id, blk := range a.layout.Blocks {
			if blk == nil || kit.ServerIDForBlock(blk) != sid {
				continue
			}
			if v := a.term.View(id); v != nil && v.Term == nil && !v.Attaching {
				toReattach = append(toReattach, struct {
					id string
					v  *terminalui.BlockView
				}{id: id, v: v})
			}
		}
	}

	for _, item := range toReattach {
		a.term.ReattachView(item.id, item.v)
	}
	a.reconcileServerSessionTerminals(qualified)
}
