//go:build !ios && !android

package kongd

import (
	"context"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

type inboundConnSnapshot struct {
	clientID       string
	pairedClientID string
	appInstanceID  string
	kind           string
	label          string
	platform       string
	transport      string
	remoteAddr     string
	tailnetLogin   string
	connectedAt    time.Time
	matched        bool
}

func (s *Server) snapshotInboundControlConns() (hostID, hostLabel string, conns []inboundConnSnapshot) {
	s.mu.Lock()
	hostID = s.hostID
	hostLabel = strings.TrimSpace(s.currentHostLabelLocked())
	conns = make([]inboundConnSnapshot, 0, len(s.clients))
	for _, cl := range s.clients {
		if cl == nil || !cl.connected() {
			continue
		}
		tr := strings.ToLower(strings.TrimSpace(cl.Principal.Transport))
		if tr == "unix" || tr == "internal" {
			continue
		}
		var kind, label, platform, appInst string
		if cl.Info != nil {
			kind = strings.TrimSpace(cl.Info.Kind)
			label = strings.TrimSpace(pathfmt.DisplayHostLabel(cl.Info.Label))
			platform = strings.TrimSpace(cl.Info.Platform)
			appInst = strings.TrimSpace(cl.Info.AppInstanceID)
		}
		conns = append(conns, inboundConnSnapshot{
			clientID:       cl.ID,
			pairedClientID: strings.TrimSpace(cl.Principal.PairedClientID),
			appInstanceID:  appInst,
			kind:           kind,
			label:          label,
			platform:       platform,
			transport:      tr,
			remoteAddr:     strings.TrimSpace(cl.Principal.RemoteAddr),
			tailnetLogin:   strings.TrimSpace(cl.Principal.TailnetLogin),
			connectedAt:    cl.connectedAt,
		})
	}
	s.mu.Unlock()
	if hostLabel == "" {
		hostLabel, _ = os.Hostname()
	}
	hostLabel = pathfmt.DisplayHostLabel(hostLabel)
	return hostID, hostLabel, conns
}

// collectMeshLinksStats reports the one link to every other device: the
// computers in the registry, then the apps connected to this server.
func (s *Server) collectMeshLinksStats(_ context.Context) kongrpc.MeshLinksStatsOutput {
	selfHostID, selfLabel, inbounds := s.snapshotInboundControlConns()
	out := kongrpc.MeshLinksStatsOutput{
		SampledAtMs:   time.Now().UnixMilli(),
		IngressHostID: selfHostID,
		IngressLabel:  selfLabel,
	}

	seenHostIDs := map[string]bool{}
	if hid := strings.ToLower(strings.TrimSpace(selfHostID)); hid != "" {
		seenHostIDs[hid] = true
	}

	hub := s.transports.peerHub
	var peers []*peerEntry
	if hub != nil {
		hub.mu.RLock()
		peers = make([]*peerEntry, 0, len(hub.peers))
		for _, p := range hub.peers {
			peers = append(peers, p)
		}
		hub.mu.RUnlock()
		sort.Slice(peers, func(i, j int) bool { return peers[i].record.ID < peers[j].record.ID })
	}

	for _, p := range peers {
		p.mu.RLock()
		selfLoop := p.caps.selfLoop
		hidKey := strings.ToLower(strings.TrimSpace(p.hostID))
		linkKey := p.linkKey
		p.mu.RUnlock()
		if selfLoop || (hidKey != "" && seenHostIDs[hidKey]) {
			continue
		}
		if hidKey != "" {
			seenHostIDs[hidKey] = true
		}
		markInboundPeerConns(inbounds, hidKey, linkKey)
		out.Peers = append(out.Peers, s.buildPeerLinkStats(p))
	}

	out.Peers = s.appendInboundClients(out.Peers, inbounds)
	return out
}

func (s *Server) buildPeerLinkStats(p *peerEntry) kongrpc.MeshPeerLinkStats {
	p.mu.RLock()
	rec := p.record
	hostID := strings.TrimSpace(p.hostID)
	if hostID == "" {
		hostID = strings.TrimSpace(rec.HostID)
	}
	label := strings.TrimSpace(p.label)
	if label == "" {
		label = strings.TrimSpace(rec.Label)
	}
	var card *kongproto.NodeCard
	if p.caps.card != nil {
		cardCopy := *p.caps.card
		card = &cardCopy
	}
	online := p.online
	connecting := p.connecting
	linkKey := p.linkKey
	link := p.link
	connectedAt := p.connectedAt
	lastErr := p.lastError
	p.mu.RUnlock()

	stat := linkStats(link)
	if stat.Connected && stat.ConnectedAtMs == 0 && !connectedAt.IsZero() {
		stat.ConnectedAtMs = connectedAt.UnixMilli()
	}

	labelValues := []string{label, rec.Label}
	if rec.Card != nil {
		labelValues = append(labelValues, rec.Card.Label, rec.Card.Capabilities.Hostname)
	}
	if card != nil {
		labelValues = append(labelValues, card.Label, card.Capabilities.Hostname)
	}
	return kongrpc.MeshPeerLinkStats{
		ID:         rec.ID,
		HostID:     hostID,
		DeviceKey:  linkKey,
		Label:      pathfmt.FirstDisplayHostLabel(labelValues...),
		Online:     online,
		Connecting: connecting,
		Link:       stat,
		LastError:  lastErr,
	}
}

// markInboundPeerConns marks the sessions a peer opened to us, so they are
// not listed again as apps.
func markInboundPeerConns(inbounds []inboundConnSnapshot, hostIDLower, linkKey string) {
	for i := range inbounds {
		if inbounds[i].matched || !strings.EqualFold(inbounds[i].kind, "mesh_peer") {
			continue
		}
		inHostID := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(inbounds[i].label, "kongd-peer:")))
		inKey, _ := kongproto.ParseP2PEndpoint(inbounds[i].remoteAddr)
		if (hostIDLower != "" && inHostID == hostIDLower) || (linkKey != "" && strings.EqualFold(inKey, linkKey)) {
			inbounds[i].matched = true
		}
	}
}

// linkStats reads the live path and counters of a link.
func linkStats(l meshconn.Link) kongrpc.MeshLinkStats {
	if l == nil || l.State() != meshconn.LinkUp {
		return kongrpc.MeshLinkStats{}
	}
	out := kongrpc.MeshLinkStats{Connected: true, Transport: l.Kind()}
	if since := meshconn.LinkUpSince(l); !since.IsZero() {
		out.ConnectedAtMs = since.UnixMilli()
	}
	if l.Kind() == "ssh" {
		out.PathKind = "ssh"
		return out
	}
	if info, ok := meshconn.LinkPath(l); ok {
		out.PathKind = info.PathKind
		out.RTTMs = int(info.RTTMs)
		if info.PathKind == "relay" {
			out.RelayNode = firstNonEmptyString(hostFromURL(info.SelectedAddr), hostFromURL(info.RelayURL))
		} else {
			out.RemoteAddr = info.SelectedAddr
		}
		for _, pi := range info.Paths {
			if pi.Selected {
				out.LossPermille = pi.LossPermille
			}
			addr := pi.Addr
			if pi.Kind == "relay" {
				addr = firstNonEmptyString(hostFromURL(addr), addr)
			}
			out.Paths = append(out.Paths, kongrpc.MeshPathStats{
				Kind: pi.Kind, Addr: addr, RTTMs: pi.RTTMs, LossPermille: pi.LossPermille,
				Selected: pi.Selected, Alive: pi.Alive,
			})
		}
	}
	if st, ok := meshconn.LinkConnStats(l); ok {
		out.TxBytes = st.UDPBytesTx
		out.RxBytes = st.UDPBytesRx
		out.CurrentMTU = st.CurrentMTU
		out.SentPackets = st.SentPackets
		out.LostPackets = st.LostPackets
	}
	return out
}

// appendInboundClients lists the apps connected to this server, each with
// the link it came in on.
func (s *Server) appendInboundClients(peers []kongrpc.MeshPeerLinkStats, inbounds []inboundConnSnapshot) []kongrpc.MeshPeerLinkStats {
	byKey := make(map[string]int, len(inbounds))
	for i := range inbounds {
		in := inbounds[i]
		if in.matched || strings.EqualFold(in.kind, "mesh_peer") {
			continue
		}
		dedupKey := firstNonEmptyString(in.appInstanceID, in.pairedClientID, in.clientID)
		if _, exists := byKey[dedupKey]; exists {
			continue
		}
		var stat kongrpc.MeshLinkStats
		key, ok := kongproto.ParseP2PEndpoint(in.remoteAddr)
		if ok {
			stat = linkStats(s.transports.links.Link(key))
		} else {
			stat = kongrpc.MeshLinkStats{Connected: true, Transport: in.transport, RemoteAddr: in.remoteAddr}
			if !in.connectedAt.IsZero() {
				stat.ConnectedAtMs = in.connectedAt.UnixMilli()
			}
		}
		byKey[dedupKey] = len(peers)
		peers = append(peers, kongrpc.MeshPeerLinkStats{
			ID:        "client:" + dedupKey,
			DeviceKey: key,
			Label:     pathfmt.DisplayHostLabel(firstNonEmptyString(in.label, in.tailnetLogin, in.platform, "Remote Client")),
			Online:    true,
			Link:      stat,
		})
	}
	return peers
}

func hostFromURL(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	if strings.Contains(clean, ",") {
		clean = strings.TrimSpace(strings.Split(clean, ",")[0])
	}
	if u, err := url.Parse(clean); err == nil && u.Hostname() != "" {
		return strings.TrimSuffix(u.Hostname(), ".")
	}
	return strings.TrimSuffix(clean, ".")
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
