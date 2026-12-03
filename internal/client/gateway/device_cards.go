package gateway

import (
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
	cards := make([]kongproto.NodeCard, 0, len(byHost))
	for _, card := range byHost {
		cards = append(cards, card)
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
