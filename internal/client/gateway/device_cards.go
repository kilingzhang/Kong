package gateway

import (
	"sort"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

func (g *Manager) DeviceNodeCards() []kongproto.NodeCard {
	if g == nil {
		return nil
	}
	byHost := make(map[string]kongproto.NodeCard)
	add := func(fallbackID string, card *kongproto.NodeCard) {
		if card == nil {
			return
		}
		key := card.HostID
		if key == "" {
			key = fallbackID
		}
		if previous, exists := byHost[key]; !exists || card.UpdatedAtMs >= previous.UpdatedAtMs {
			byHost[key] = *card
		}
	}
	for _, host := range g.RemoteHostsSnapshot() {
		add(host.ID, host.Card)
	}
	add(LocalServerID, g.srv.Status.NodeCard)
	for _, node := range g.MeshNodesSnapshot() {
		add(node.ID, node.NodeCard)
	}
	type entry struct {
		key  string
		card kongproto.NodeCard
	}
	entries := make([]entry, 0, len(byHost))
	for key, card := range byHost {
		entries = append(entries, entry{key: key, card: card})
	}
	ingressHostID := ""
	if g.srv != nil {
		ingressHostID = strings.TrimSpace(g.srv.Status.HostID)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		iIngress := ingressHostID != "" && strings.EqualFold(strings.TrimSpace(a.card.HostID), ingressHostID)
		jIngress := ingressHostID != "" && strings.EqualFold(strings.TrimSpace(b.card.HostID), ingressHostID)
		if iIngress != jIngress {
			return iIngress
		}
		iKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(a.card.HostID, a.key)))
		jKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(b.card.HostID, b.key)))
		if iKey != jKey {
			return iKey < jKey
		}
		iLabel := strings.ToLower(hostDisplayName(a.card.Label, a.card.Capabilities.Hostname))
		jLabel := strings.ToLower(hostDisplayName(b.card.Label, b.card.Capabilities.Hostname))
		if iLabel != jLabel {
			return iLabel < jLabel
		}
		return a.key < b.key
	})
	cards := make([]kongproto.NodeCard, len(entries))
	for i, entry := range entries {
		cards[i] = entry.card
	}
	return cards
}

func (g *Manager) ApplyDeviceNodeCard(serverID string, card kongproto.NodeCard) {
	if pathfmt.NormalizeServerID(serverID) == LocalServerID {
		g.srv.Status.NodeCard = &card
	}
	g.rt.Mu.Lock()
	for _, node := range g.rt.Nodes {
		if node != nil && (node.Summary.ID == serverID || (card.HostID != "" && node.Summary.HostID == card.HostID) || (node.Summary.IsIngress && pathfmt.NormalizeServerID(serverID) == LocalServerID)) {
			node.Summary.NodeCard = &card
			node.Record.Card = &card
			node.Status.NodeCard = &card
		}
	}
	for index := range g.rt.Hosts {
		if g.rt.Hosts[index].ID == serverID || g.rt.Hosts[index].ID == card.HostID {
			g.rt.Hosts[index].Card = &card
		}
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
}
