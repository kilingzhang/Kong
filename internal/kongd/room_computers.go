//go:build !ios && !android

package kongd

import (
	"fmt"
	"strings"

	"kong/internal/agentsvc/sched/room"
)

// roomComputers tells rooms which of the user's computers exist and which
// Kong's network reaches now (docs/specs/hive.md 4.9).
type roomComputers struct{ s *Server }

var _ room.Computers = roomComputers{}

// peerReach is one other computer as rooms see it.
type peerReach struct {
	id, label string
	online    bool
}

func (c roomComputers) peers() []peerReach {
	h := c.s.transports.peerHub
	if h == nil {
		return nil
	}
	h.mu.RLock()
	entries := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		entries = append(entries, p)
	}
	h.mu.RUnlock()
	var out []peerReach
	for _, p := range entries {
		p.mu.RLock()
		if !p.caps.selfLoop && !p.closed {
			id := strings.TrimSpace(p.hostID)
			if id == "" {
				id = strings.TrimSpace(p.record.ID)
			}
			label := strings.TrimSpace(p.label)
			if label == "" {
				label = strings.TrimSpace(p.record.Label)
			}
			out = append(out, peerReach{id: id, label: label, online: p.online})
		}
		p.mu.RUnlock()
	}
	return out
}

func (c roomComputers) Resolve(ref string) (string, string, bool, error) {
	ref = strings.TrimSpace(ref)
	c.s.mu.Lock()
	selfID, selfLabel := c.s.hostID, c.s.currentHostLabelLocked()
	c.s.mu.Unlock()
	if ref == "" || strings.EqualFold(ref, "local") || strings.EqualFold(ref, selfID) || strings.EqualFold(ref, selfLabel) {
		return selfID, selfLabel, true, nil
	}
	for _, p := range c.peers() {
		if strings.EqualFold(ref, p.id) || strings.EqualFold(ref, p.label) {
			return p.id, p.label, false, nil
		}
	}
	return "", "", false, fmt.Errorf("no computer called %s among the user's devices", ref)
}

func (c roomComputers) Reachable(id string) bool {
	for _, p := range c.peers() {
		if strings.EqualFold(id, p.id) {
			return p.online
		}
	}
	return false
}
