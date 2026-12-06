package gateway

import (
	"sort"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// ServerLabel returns the human-readable label for a server or host ID.
func (g *Manager) ServerLabel(serverID string) string {
	if g == nil {
		return ""
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if label := g.ServerLabelOrEmpty(sid); label != "" {
		return label
	}
	if g.host == nil {
		return ""
	}
	if sid == LocalServerID {
		if g.host.IsDesktopPlatform() {
			return ""
		}
		return g.host.Msg().GatewayIngressTitle()
	}
	return g.host.Msg().DevicesPairedUnnamed()
}

// ServerLabelOrEmpty resolves a real human-readable device name for a server
// or host ID. Unlike ServerLabel it never substitutes a localized placeholder,
// so callers combining several label sources cannot let a placeholder mask a
// real record or card name.
func (g *Manager) ServerLabelOrEmpty(serverID string) string {
	if g == nil {
		return ""
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		if g.host == nil {
			return ""
		}
		if !g.host.IsDesktopPlatform() {
			return g.IngressGatewayDisplayLabel()
		}
		return pathfmt.DisplayDeviceLabel(g.LocalDeviceName())
	}
	g.rt.Mu.RLock()
	label := g.serverLabelLocked(sid)
	g.rt.Mu.RUnlock()
	if label != "" {
		return label
	}
	if g.srv != nil && strings.EqualFold(strings.TrimSpace(g.srv.Status.HostID), sid) {
		if lbl := hostDisplayName(g.srv.Status.HostLabel, g.srv.Status.Settings.Hostname); lbl != "" {
			return lbl
		}
	}
	return ""
}

// ConnectServerLabel names the active server attached at connect time. Desktop
// connects to its own daemon, while mobile connects to a remote ingress host
// and must never label it with the phone's local device name.
func (g *Manager) ConnectServerLabel() string {
	if g == nil {
		return ""
	}
	if g.host != nil && g.host.IsDesktopPlatform() {
		return g.LocalDeviceName()
	}
	return g.IngressGatewayDisplayLabel()
}

func (g *Manager) serverLabelLocked(sid string) string {
	type candidate struct {
		key  string
		node *MeshNodeState
		rank int
	}
	matches := make([]candidate, 0, 4)
	for id, node := range g.rt.Nodes {
		if node == nil {
			continue
		}
		rank := meshNodeMatchRank(id, node, sid)
		if rank == 0 {
			continue
		}
		matches = append(matches, candidate{key: id, node: node, rank: rank})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank > matches[j].rank
		}
		return meshNodeCandidateLess(matches[i].key, matches[i].node, matches[j].key, matches[j].node)
	})
	for _, match := range matches {
		if lbl := meshNodeDisplayLabel(match.node); lbl != "" {
			return lbl
		}
	}
	for _, h := range g.rt.Hosts {
		if !hostRecordMatchesID(h, sid) {
			continue
		}
		if lbl := hostRecordDisplayLabel(h); lbl != "" {
			return lbl
		}
	}
	return ""
}

func meshNodeMatchRank(id string, node *MeshNodeState, sid string) int {
	if node == nil {
		return 0
	}
	match := func(value string) bool {
		return strings.EqualFold(strings.TrimSpace(value), sid)
	}
	switch {
	case match(id):
		return 3
	case match(node.Summary.ID) || match(node.Record.ID):
		return 2
	case match(node.Summary.HostID) || match(node.Record.HostID):
		return 1
	default:
		return 0
	}
}

// meshNodeCandidateLess keeps host-ID resolution deterministic when several
// cached nodes share an identity. The map key is the final tie-break.
func meshNodeCandidateLess(aKey string, a *MeshNodeState, bKey string, b *MeshNodeState) bool {
	if a.Summary.IsIngress != b.Summary.IsIngress {
		return a.Summary.IsIngress
	}
	if aKey != bKey {
		return aKey < bKey
	}
	if a.Summary.ID != b.Summary.ID {
		return a.Summary.ID < b.Summary.ID
	}
	if a.Record.ID != b.Record.ID {
		return a.Record.ID < b.Record.ID
	}
	if a.Summary.HostID != b.Summary.HostID {
		return a.Summary.HostID < b.Summary.HostID
	}
	if a.Record.HostID != b.Record.HostID {
		return a.Record.HostID < b.Record.HostID
	}
	if a.Summary.Label != b.Summary.Label {
		return a.Summary.Label < b.Summary.Label
	}
	return a.Record.Label < b.Record.Label
}

func meshNodeDisplayLabel(node *MeshNodeState) string {
	if node == nil {
		return ""
	}
	values := []string{node.Summary.Label, node.Record.Label, node.Status.HostLabel, node.Status.Settings.Hostname}
	if node.Summary.Capabilities != nil {
		values = append(values, node.Summary.Capabilities.Hostname)
	}
	if node.Summary.NodeCard != nil {
		values = append(values, node.Summary.NodeCard.Label, node.Summary.NodeCard.Capabilities.Hostname)
	}
	if node.Record.Card != nil {
		values = append(values, node.Record.Card.Label, node.Record.Card.Capabilities.Hostname)
	}
	if node.Status.NodeCard != nil {
		values = append(values, node.Status.NodeCard.Label, node.Status.NodeCard.Capabilities.Hostname)
	}
	return hostDisplayName(values...)
}

func serverStatusNodeCardName(card *kongproto.NodeCard) string {
	if card == nil {
		return ""
	}
	return hostDisplayName(card.Label, card.Capabilities.Hostname)
}

func hostRecordMatchesID(record kongproto.HostRecord, sid string) bool {
	return strings.EqualFold(strings.TrimSpace(record.ID), sid) ||
		strings.EqualFold(strings.TrimSpace(record.HostID), sid)
}

func hostRecordDisplayLabel(record kongproto.HostRecord) string {
	values := []string{record.Label}
	if record.Card != nil {
		values = append(values, record.Card.Label, record.Card.Capabilities.Hostname)
	}
	return hostDisplayName(values...)
}

func meshNodeSummaryDisplayLabel(node kongrpc.MeshNodeSummary) string {
	values := []string{node.Label}
	if node.Capabilities != nil {
		values = append(values, node.Capabilities.Hostname)
	}
	if node.NodeCard != nil {
		values = append(values, node.NodeCard.Label, node.NodeCard.Capabilities.Hostname)
	}
	return hostDisplayName(values...)
}

// hostDisplayName returns the first value that is a real device name, skipping
// blank placeholders, raw machine identifiers, and generated remote-node
// labels when a better name is available.
func hostDisplayName(values ...string) string {
	fallback := ""
	for _, value := range values {
		if pathfmt.IsGenericHostLabel(value) {
			continue
		}
		lbl := pathfmt.DisplayHostLabel(value)
		if lbl == "" || IsGenericClientLabel(lbl) {
			continue
		}
		if pathfmt.IsSyntheticHostLabel(lbl) {
			if fallback == "" {
				fallback = lbl
			}
			continue
		}
		return lbl
	}
	return fallback
}

// IsGenericClientLabel reports whether a label is a placeholder rather than a
// human-readable device name.
func IsGenericClientLabel(label string) bool {
	return pathfmt.IsGenericHostLabel(label)
}
