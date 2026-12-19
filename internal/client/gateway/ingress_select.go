package gateway

import (
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/locales"
)

// The phone links to one computer, its ingress. This file lists the
// computers it can choose and switches between them.

type IngressGatewayOption struct {
	ID       string
	Label    string
	Subtitle string
	IsLocal  bool
	Active   bool
}

func (g *Manager) HasIngressGatewayTarget() bool {
	if g == nil {
		return false
	}
	if g.srv.Connected || g.srv.Connecting {
		return true
	}
	g.rt.Mu.RLock()
	hasID := g.rt.ActiveGatewayID != "" || strings.TrimSpace(g.rt.IngressGatewayID) != ""
	g.rt.Mu.RUnlock()
	if hasID {
		return true
	}
	_, ok := g.selectedBootstrapGateway()
	return ok
}

func (g *Manager) IngressGatewayDisplayLabel() string {
	if g == nil {
		return ""
	}
	if g.host != nil && g.host.IsDesktopPlatform() {
		if name := pathfmt.DisplayDeviceLabel(g.LocalDeviceName()); name != "" {
			return name
		}
	}
	g.rt.Mu.RLock()
	lbl := hostDisplayName(g.rt.ActiveGatewayLabel)
	g.rt.Mu.RUnlock()
	if g.srv != nil && g.srv.Connected {
		if name := hostDisplayName(g.srv.Status.HostLabel, g.srv.Status.Settings.Hostname); name != "" {
			return name
		}
	}
	if lbl != "" && !IsGenericClientLabel(lbl) {
		return lbl
	}
	if g.srv != nil {
		if name := hostDisplayName(g.srv.Status.HostLabel, g.srv.Status.Settings.Hostname); name != "" {
			return name
		}
	}
	g.rt.Mu.RLock()
	var ingress *MeshNodeState
	ingressKey := ""
	for key, st := range g.rt.Nodes {
		if st == nil || !st.Summary.IsIngress {
			continue
		}
		if meshNodeDisplayLabel(st) == "" {
			continue
		}
		if ingress == nil || meshNodeCandidateLess(key, st, ingressKey, ingress) {
			ingress = st
			ingressKey = key
		}
	}
	ingressLabel := meshNodeDisplayLabel(ingress)
	g.rt.Mu.RUnlock()
	if ingressLabel != "" {
		return ingressLabel
	}
	if gw, ok := g.selectedBootstrapGateway(); ok {
		if bl := bootstrapGatewayDisplayLabel(gw); bl != "" {
			return bl
		}
	}
	return ""
}

// meshNodeDeviceKey is the device key a mesh node is linked to by.
func meshNodeDeviceKey(n kongrpc.MeshNodeSummary) string {
	return kongproto.NodeCardFromHostRecord(kongproto.HostRecord{
		Card:      n.NodeCard,
		HostID:    n.HostID,
		Endpoints: n.Endpoints,
	}).DeviceKey()
}

// CanLinkToNode reports whether the phone knows a computer's device key, so
// it can use that computer as its ingress.
func (g *Manager) CanLinkToNode(n kongrpc.MeshNodeSummary) bool {
	if meshNodeDeviceKey(n) != "" {
		return true
	}
	for _, h := range g.RemoteHostsSnapshot() {
		if h.Disabled {
			continue
		}
		if (h.ID != "" && h.ID == n.ID) || (n.HostID != "" && h.HostID != "" && strings.EqualFold(h.HostID, n.HostID)) {
			if kongproto.NodeCardFromHostRecord(h).DeviceKey() != "" {
				return true
			}
		}
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		for _, gw := range store.List() {
			if (gw.ID != "" && gw.ID == n.ID) || (n.HostID != "" && gw.HostID != "" && strings.EqualFold(gw.HostID, n.HostID)) {
				if _, ok := bootstrapGatewayKey(gw); ok {
					return true
				}
			}
		}
	}
	return false
}

// ingressGatewayCandidates returns explicit mobile ingress server options.
// Desktop always uses its fixed local unix:// server and never switches ingress.
func (g *Manager) IngressGatewayCandidates(tx locales.Messages) []IngressGatewayOption {
	if g.host.IsDesktopPlatform() {
		return []IngressGatewayOption{{
			ID:      LocalServerID,
			Label:   g.host.LocalSettingsTargetLabel(tx),
			IsLocal: true,
			Active:  true,
		}}
	}
	activeID, _, activeRoute, _, _ := g.ActiveGatewaySummary()
	activeRouteLabel := ""
	if activeRoute != "" && activeRoute != "local" {
		activeRouteLabel = g.host.TransportBadgeText(tx, activeRoute)
	}

	nodes := g.MeshNodesSnapshot()
	if len(nodes) > 0 {
		opts := make([]IngressGatewayOption, 0, len(nodes))
		inMeshHostIDs := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			if hid := strings.ToLower(strings.TrimSpace(n.HostID)); hid != "" {
				inMeshHostIDs[hid] = true
			}
			if n.IsIngress {
				opts = append(opts, IngressGatewayOption{
					ID:       pathfmt.FirstNonEmptyString(n.HostID, n.ID, activeID),
					Label:    pathfmt.FirstNonEmptyString(meshNodeSummaryDisplayLabel(n), g.IngressGatewayDisplayLabel()),
					Subtitle: activeRouteLabel,
					Active:   true,
				})
				continue
			}
			if !g.CanLinkToNode(n) {
				continue
			}
			sub := ""
			if n.Online && n.LinkPath != "" {
				sub = g.host.TransportBadgeText(tx, n.LinkPath)
			}
			opts = append(opts, IngressGatewayOption{
				ID:       n.ID,
				Label:    pathfmt.FirstNonEmptyString(meshNodeSummaryDisplayLabel(n), g.ServerLabel(n.ID)),
				Subtitle: sub,
				Active:   false,
			})
		}

		g.rt.Mu.RLock()
		store := g.rt.BootstrapStore
		g.rt.Mu.RUnlock()
		if store != nil {
			for _, bootstrap := range store.List() {
				if bootstrap.ID == "" {
					continue
				}
				if hid := strings.ToLower(strings.TrimSpace(bootstrap.HostID)); hid != "" && inMeshHostIDs[hid] {
					continue
				}
				opts = append(opts, IngressGatewayOption{
					ID:    bootstrap.ID,
					Label: pathfmt.FirstNonEmptyString(bootstrapGatewayDisplayLabel(bootstrap), g.host.Msg().DevicesUnnamed()),
				})
			}
		}
		return opts
	}

	opts := make([]IngressGatewayOption, 0, 4)
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		selectedID := store.SelectedGatewayID()
		for _, bootstrap := range store.List() {
			if bootstrap.ID == "" {
				continue
			}
			isActive := (activeID != "" && (strings.EqualFold(bootstrap.ID, activeID) || (bootstrap.HostID != "" && strings.EqualFold(bootstrap.HostID, activeID)))) ||
				(activeID == "" && selectedID != "" && strings.EqualFold(bootstrap.ID, selectedID))
			sub := ""
			if isActive {
				sub = activeRouteLabel
			}
			opts = append(opts, IngressGatewayOption{
				ID:       bootstrap.ID,
				Label:    pathfmt.FirstNonEmptyString(bootstrapGatewayDisplayLabel(bootstrap), g.host.Msg().DevicesUnnamed()),
				Subtitle: sub,
				Active:   isActive,
			})
		}
	}
	return opts
}

func (g *Manager) LookupBootstrapGatewayForSwitch(targetID string) (BootstrapGateway, kongproto.HostRecord, bool) {
	var hostRec kongproto.HostRecord
	hasHost := false
	for _, h := range g.RemoteHostsSnapshot() {
		if h.ID == targetID || (h.HostID != "" && strings.EqualFold(h.HostID, targetID)) {
			hostRec = h
			hasHost = true
			break
		}
	}
	var meshNode kongrpc.MeshNodeSummary
	hasMesh := false
	for _, n := range g.MeshNodesSnapshot() {
		if n.ID == targetID || (n.HostID != "" && strings.EqualFold(n.HostID, targetID)) {
			meshNode = n
			hasMesh = true
			break
		}
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store != nil {
		for _, g := range store.List() {
			if g.ID == targetID ||
				(g.HostID != "" && strings.EqualFold(g.HostID, targetID)) ||
				(hasMesh && meshNode.HostID != "" && strings.EqualFold(g.HostID, meshNode.HostID)) ||
				(hasHost && hostRec.HostID != "" && strings.EqualFold(g.HostID, hostRec.HostID)) {
				return g, hostRec, true
			}
		}
	}
	if hasHost {
		if gw, ok := linkedBootstrapGateway(hostRec); ok {
			return gw, hostRec, true
		}
	}
	if hasMesh {
		if gw, ok := linkedBootstrapGateway(kongproto.HostRecord{
			ID: meshNode.ID, HostID: meshNode.HostID, Label: meshNode.Label, Endpoints: meshNode.Endpoints,
			IrohRelayURLs: meshNode.IrohRelayURLs, IrohDirectAddrs: meshNode.IrohDirectAddrs, Card: meshNode.NodeCard,
		}); ok {
			return gw, hostRec, true
		}
	}
	return BootstrapGateway{}, kongproto.HostRecord{}, false
}

// linkedBootstrapGateway is the gateway a phone links to a computer by, or
// false when the record names no device key.
func linkedBootstrapGateway(rec kongproto.HostRecord) (BootstrapGateway, bool) {
	key := kongproto.NodeCardFromHostRecord(rec).DeviceKey()
	if key == "" {
		return BootstrapGateway{}, false
	}
	return BootstrapGateway{
		ID:              rec.ID,
		HostID:          rec.HostID,
		Label:           rec.Label,
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohRelayURLs:   append([]string(nil), rec.IrohRelayURLs...),
		IrohDirectAddrs: append([]string(nil), rec.IrohDirectAddrs...),
		Card:            rec.Card,
	}, true
}

// SwitchIngressGatewayAsync sends the phone through targetID, a computer it
// was just added to or the one the user pinned. The phone stays there while
// it can reach it (ingress_move.go). Desktop never switches ingress.
func (g *Manager) SwitchIngressGatewayAsync(targetID string) {
	if g == nil || g.host.IsDesktopPlatform() {
		return
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	g.rt.Mu.Lock()
	g.rt.SwitchErr = ""
	if g.rt.Switching {
		g.rt.Mu.Unlock()
		return
	}
	g.rt.Switching = true
	store := g.rt.BootstrapStore
	g.rt.Mu.Unlock()
	g.host.InvalidateAllWindows()

	gw, _, ok := g.LookupBootstrapGatewayForSwitch(targetID)
	if !ok {
		g.rt.Mu.Lock()
		g.rt.Switching = false
		g.rt.SwitchErr = "no reachable endpoint for gateway"
		g.rt.Mu.Unlock()
		g.host.InvalidateAllWindows()
		return
	}
	if store != nil {
		_ = store.Put(gw)
		_ = store.SetSelectedGatewayID(gw.ID)
	}
	g.StartMobileIngress(true)
}
