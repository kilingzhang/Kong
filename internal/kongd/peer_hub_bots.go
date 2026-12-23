//go:build !ios && !android

package kongd

import (
	"slices"
	"sort"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// The peer hub keeps each linked computer's session list current, so agents
// and bots see the sessions on every computer without asking the computers.

// otherComputer is one of the user's other computers as this server holds
// it: its name, its client (nil while not connected), and its sessions.
type otherComputer struct {
	hostID   string
	name     string
	cli      *kongrpc.Client
	sessions []agentproto.Session
	projects []agentproto.Project
}

// otherComputers lists the user's other computers whose session list this
// server holds, including one that is not connected right now, once each.
func (h *peerHub) otherComputers() []otherComputer {
	if h == nil || h.server == nil {
		return nil
	}
	h.server.mu.Lock()
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(h.server.hostID)): true}
	h.server.mu.Unlock()
	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()
	sort.Slice(peers, func(i, j int) bool { return peers[i].record.ID < peers[j].record.ID })

	var out []otherComputer
	for _, p := range peers {
		p.mu.RLock()
		hid := strings.ToLower(strings.TrimSpace(p.hostID))
		if p.caps.selfLoop || !p.idx.hasIndex || (hid != "" && seen[hid]) {
			p.mu.RUnlock()
			continue
		}
		seen[hid] = hid != ""
		c := otherComputer{
			hostID:   firstNonEmptyString(p.hostID, p.record.ID),
			name:     pathfmt.DisplayHostLabel(firstNonEmptyString(p.label, p.record.Label)),
			sessions: slices.Clone(p.idx.agentIndex.Sessions),
			projects: slices.Clone(p.idx.agentIndex.Projects),
		}
		if p.online {
			c.cli = p.client
		}
		p.mu.RUnlock()
		out = append(out, c)
	}
	return out
}

// settlesSession reports whether delta shows a session that finished, failed,
// or waits on the user, which bots want to hear about. A session at work says
// nothing yet.
func settlesSession(delta agentproto.IndexDelta) bool {
	return slices.ContainsFunc(delta.UpsertedSessions, func(sess agentproto.Session) bool {
		return sess.PendingCount > 0 || !sess.HasActiveWork()
	})
}

// botDevices lists the user's computers for bots, this one included.
func (h *peerHub) botDevices() []agentsvc.BotDevice {
	if h == nil || h.server == nil {
		return nil
	}
	h.server.mu.Lock()
	self := agentsvc.BotDevice{HostID: h.server.hostID, Name: h.server.currentHostLabelLocked(), Online: true, Self: true}
	h.server.mu.Unlock()
	out := []agentsvc.BotDevice{self}
	for _, c := range h.otherComputers() {
		out = append(out, agentsvc.BotDevice{HostID: c.hostID, Name: c.name, Online: c.cli != nil})
	}
	return out
}
