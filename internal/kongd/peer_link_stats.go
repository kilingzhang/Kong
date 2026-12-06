//go:build !ios && !android

package kongd

import (
	"context"
	"net"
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
	tailnetNode    string
	tailnetLogin   string
	ws             *kongrpc.WSConn
	connectedAt    time.Time
	matched        bool
}

func (s *Server) snapshotInboundControlConns() (hostID, hostLabel string, conns []inboundConnSnapshot) {
	s.mu.Lock()
	hostID = s.hostID
	hostLabel = strings.TrimSpace(s.currentHostLabelLocked())
	conns = make([]inboundConnSnapshot, 0, len(s.clients))
	for _, cl := range s.clients {
		if cl == nil || cl.ActiveConn == nil || cl.ActiveConn.ws == nil {
			continue
		}
		cc := cl.ActiveConn
		tr := strings.ToLower(strings.TrimSpace(cc.principal.Transport))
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
			pairedClientID: strings.TrimSpace(cc.principal.PairedClientID),
			appInstanceID:  appInst,
			kind:           kind,
			label:          label,
			platform:       platform,
			transport:      tr,
			remoteAddr:     strings.TrimSpace(cc.principal.RemoteAddr),
			tailnetNode:    strings.TrimSpace(cc.principal.TailnetNode),
			tailnetLogin:   strings.TrimSpace(cc.principal.TailnetLogin),
			ws:             cc.ws,
			connectedAt:    cc.connectedAt,
		})
	}
	s.mu.Unlock()
	if hostLabel == "" {
		hostLabel, _ = os.Hostname()
	}
	hostLabel = pathfmt.DisplayHostLabel(hostLabel)
	return hostID, hostLabel, conns
}

func (s *Server) collectMeshLinksStats(ctx context.Context) kongrpc.MeshLinksStatsOutput {
	if s.transports.tailnet != nil {
		s.transports.tailnet.RefreshStatusOnce(ctx)
	}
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
		p.mu.RUnlock()
		if selfLoop || (hidKey != "" && seenHostIDs[hidKey]) {
			continue
		}
		if hidKey != "" {
			seenHostIDs[hidKey] = true
		}
		out.Peers = append(out.Peers, s.buildPeerLinkStats(p, inbounds))
	}

	out.Peers = appendUnmatchedInboundClients(out.Peers, s, inbounds)
	return out
}

func (s *Server) buildPeerLinkStats(p *peerEntry, inbounds []inboundConnSnapshot) kongrpc.MeshPeerLinkStats {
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
	cli := p.client
	activeRoute := p.activeRoute
	activeEP := p.activeEndpoint
	irohPathKind := p.irohPathKind
	rttMs := p.rttMs
	connectedAt := p.connectedAt
	lastErr := p.lastError
	p.mu.RUnlock()

	labelValues := []string{label, rec.Label}
	if rec.Card != nil {
		labelValues = append(labelValues, rec.Card.Label, rec.Card.Capabilities.Hostname)
	}
	if card != nil {
		labelValues = append(labelValues, card.Label, card.Capabilities.Hostname)
	}
	label = pathfmt.FirstDisplayHostLabel(labelValues...)

	peerIrohID := extractPeerIrohID(activeEP, rec.Endpoints)
	outbound := s.buildOutboundPeerLinkStats(p, outboundPeerSnapshot{
		rec:          rec,
		online:       online,
		cli:          cli,
		activeRoute:  activeRoute,
		activeEP:     activeEP,
		irohPathKind: irohPathKind,
		peerIrohID:   peerIrohID,
		rttMs:        rttMs,
		connectedAt:  connectedAt,
	})

	var inbound kongrpc.LinkDirectionStats
	if idx := matchInboundPeerConn(hostID, peerIrohID, rec.Endpoints, inbounds); idx >= 0 {
		inbounds[idx].matched = true
		inbound = s.buildInboundPeerLinkStats(inbounds[idx], rec, peerIrohID)
		if inbound.Connected && inbound.SharedBidirectional && outbound.Connected && outbound.Transport == meshconn.ChannelP2P {
			outbound.SharedBidirectional = true
			if outbound.PathKind == "" {
				outbound.PathKind = inbound.PathKind
			}
			if inbound.PathKind == "" {
				inbound.PathKind = outbound.PathKind
			}
			if inbound.RTTMs == 0 {
				inbound.RTTMs = outbound.RTTMs
			}
		}
	}

	return kongrpc.MeshPeerLinkStats{
		ID:         rec.ID,
		HostID:     hostID,
		Label:      label,
		Online:     online || inbound.Connected,
		Connecting: connecting,
		Outbound:   outbound,
		Inbound:    inbound,
		LastError:  lastErr,
	}
}

type outboundPeerSnapshot struct {
	rec          kongproto.HostRecord
	online       bool
	cli          *kongrpc.Client
	activeRoute  string
	activeEP     string
	irohPathKind string
	peerIrohID   string
	rttMs        int
	connectedAt  time.Time
}

func (s *Server) buildOutboundPeerLinkStats(p *peerEntry, snap outboundPeerSnapshot) kongrpc.LinkDirectionStats {
	if !snap.online || snap.cli == nil {
		return kongrpc.LinkDirectionStats{}
	}
	rec := snap.rec
	activeRoute := snap.activeRoute
	activeEP := snap.activeEP
	irohPathKind := snap.irohPathKind
	peerIrohID := snap.peerIrohID
	ls := snap.cli.LinkStats()
	tr := normalizeLinkTransport(activeRoute, ls.Transport, activeEP)
	effRTT := ls.RTTMs
	if effRTT <= 0 {
		effRTT = snap.rttMs
	}
	connMs := ls.ConnectedAtMs
	if connMs <= 0 && !snap.connectedAt.IsZero() {
		connMs = snap.connectedAt.UnixMilli()
	}
	dir := kongrpc.LinkDirectionStats{
		Connected:           true,
		SharedBidirectional: ls.Bidirectional,
		Transport:           tr,
		RemoteAddr:          activeEP,
		RTTMs:               effRTT,
		TxBytes:             ls.TxBytes,
		RxBytes:             ls.RxBytes,
		ConnectedAtMs:       connMs,
		CurrentMTU:          ls.CurrentMTU,
		SentPackets:         ls.SentPackets,
		LostPackets:         ls.LostPackets,
		BandwidthEstBps:     ls.BandwidthEstBps,
	}

	switch tr {
	case meshconn.ChannelP2P:
		dir.PathKind = normalizeIrohPathKind(ls.PathKind, irohPathKind)
		var localRelayURL string
		if s.transports.p2p != nil {
			localRelayURL = s.transports.p2p.IrohInfo().RelayURL
		}
		applyIrohAddrAndRelay(&dir, ls.SelectedAddr, ls.RelayURL, rec.IrohRelayURL, localRelayURL)
		if s.transports.p2p != nil && peerIrohID != "" {
			if st, sharedBidi, _, ok := s.transports.p2p.PeerLinkSnapshot(peerIrohID); ok {
				if sharedBidi {
					dir.SharedBidirectional = true
				}
				if pk := normalizeIrohPathKind(st.PathKind, ""); pk != "" {
					dir.PathKind = pk
				}
				applyIrohAddrAndRelay(&dir, st.SelectedAddr, st.RelayURL, rec.IrohRelayURL, localRelayURL)
				if st.UDPBytesTx > 0 || st.UDPBytesRx > 0 {
					dir.TxBytes = st.UDPBytesTx
					dir.RxBytes = st.UDPBytesRx
				}
				if st.RTTMs > 0 {
					dir.RTTMs = int(st.RTTMs)
				}
				if st.CurrentMTU > 0 {
					dir.CurrentMTU = st.CurrentMTU
				}
				dir.SentPackets = max(dir.SentPackets, st.SentPackets)
				dir.LostPackets = max(dir.LostPackets, st.LostPackets)
				dir.BandwidthEstBps = max(dir.BandwidthEstBps, st.BandwidthEstimate)
			}
		}
	case meshconn.ChannelTailscale:
		dir.PathKind = "direct"
		if s.transports.tailnet != nil {
			cands := append([]string{activeEP}, rec.Endpoints...)
			if ts := s.transports.tailnet.PeerLinkInfo(cands); ts.Found {
				if ts.Direct {
					dir.PathKind = "direct"
					dir.RemoteAddr = ts.DirectAddr
				} else {
					dir.PathKind = "relay"
				}
				dir.RelayNode = ts.Relay
				p.mu.Lock()
				p.tailscaleDirectAddr = ts.DirectAddr
				p.tailscaleRelay = ts.Relay
				p.mu.Unlock()
			}
		}
	case meshconn.ChannelRelay:
		dir.PathKind = "relay"
		dir.RelayNode = hostFromURL(rec.RelayURL)
	default:
		dir.PathKind = "direct"
	}
	return dir
}

func (s *Server) buildInboundPeerLinkStats(in inboundConnSnapshot, rec kongproto.HostRecord, peerIrohID string) kongrpc.LinkDirectionStats {
	tr := normalizeInboundTransport(in.transport, in.remoteAddr)
	var wsTx, wsRx uint64
	if in.ws != nil {
		wsTx, wsRx = in.ws.WireBytes()
	}
	var connMs int64
	if !in.connectedAt.IsZero() {
		connMs = in.connectedAt.UnixMilli()
	}
	dir := kongrpc.LinkDirectionStats{
		Connected:     true,
		Transport:     tr,
		RemoteAddr:    in.remoteAddr,
		TxBytes:       wsTx,
		RxBytes:       wsRx,
		ConnectedAtMs: connMs,
	}

	switch tr {
	case meshconn.ChannelP2P:
		inIrohID := peerIrohID
		if id, _, ok := kongproto.ParseP2PTarget(in.remoteAddr); ok && id != "" {
			inIrohID = id
		}
		var localRelayURL string
		if s.transports.p2p != nil {
			localRelayURL = s.transports.p2p.IrohInfo().RelayURL
		}
		if s.transports.p2p != nil && inIrohID != "" {
			if st, sharedBidi, _, ok := s.transports.p2p.PeerLinkSnapshot(inIrohID); ok {
				dir.SharedBidirectional = sharedBidi
				dir.PathKind = normalizeIrohPathKind(st.PathKind, "")
				if dir.PathKind == "" {
					dir.PathKind = "direct"
				}
				applyIrohAddrAndRelay(&dir, st.SelectedAddr, st.RelayURL, rec.IrohRelayURL, localRelayURL)
				if st.RTTMs > 0 {
					dir.RTTMs = int(st.RTTMs)
				}
				if st.CurrentMTU > 0 {
					dir.CurrentMTU = st.CurrentMTU
				}
				dir.SentPackets = st.SentPackets
				dir.LostPackets = st.LostPackets
				dir.BandwidthEstBps = st.BandwidthEstimate
				if st.UDPBytesTx > 0 || st.UDPBytesRx > 0 {
					dir.TxBytes = st.UDPBytesTx
					dir.RxBytes = st.UDPBytesRx
				}
			}
		}
		if dir.PathKind == "" {
			dir.PathKind = "direct"
		}
		if dir.RelayNode == "" {
			applyIrohAddrAndRelay(&dir, "", "", rec.IrohRelayURL, localRelayURL)
		}
	case meshconn.ChannelTailscale:
		dir.PathKind = "direct"
		if s.transports.tailnet != nil {
			cands := append([]string{in.remoteAddr, in.tailnetNode}, rec.Endpoints...)
			if ts := s.transports.tailnet.PeerLinkInfo(cands); ts.Found {
				if ts.Direct {
					dir.PathKind = "direct"
					dir.RemoteAddr = ts.DirectAddr
				} else {
					dir.PathKind = "relay"
				}
				dir.RelayNode = ts.Relay
			}
		}
	case meshconn.ChannelRelay:
		dir.PathKind = "relay"
		dir.RelayNode = hostFromURL(rec.RelayURL)
	default:
		dir.PathKind = "direct"
	}
	return dir
}

func appendUnmatchedInboundClients(peers []kongrpc.MeshPeerLinkStats, s *Server, inbounds []inboundConnSnapshot) []kongrpc.MeshPeerLinkStats {
	byKey := make(map[string]int, len(inbounds))
	for i := range inbounds {
		in := inbounds[i]
		if in.matched || strings.EqualFold(in.kind, "mesh_peer") {
			continue
		}
		dedupKey := in.appInstanceID
		if dedupKey == "" {
			dedupKey = in.pairedClientID
		}
		if dedupKey == "" {
			dedupKey = in.clientID
		}
		stat := s.buildInboundPeerLinkStats(in, kongproto.HostRecord{}, "")
		if idx, exists := byKey[dedupKey]; exists {
			peers[idx].Inbound.TxBytes += stat.TxBytes
			peers[idx].Inbound.RxBytes += stat.RxBytes
			if stat.ConnectedAtMs > peers[idx].Inbound.ConnectedAtMs {
				peers[idx].Inbound.ConnectedAtMs = stat.ConnectedAtMs
				peers[idx].Inbound.Transport = stat.Transport
				peers[idx].Inbound.PathKind = stat.PathKind
				peers[idx].Inbound.RelayNode = stat.RelayNode
				peers[idx].Inbound.RemoteAddr = stat.RemoteAddr
			}
			continue
		}
		lbl := pathfmt.DisplayHostLabel(firstNonEmptyString(in.label, in.tailnetLogin, in.platform, "Remote Client"))
		byKey[dedupKey] = len(peers)
		peers = append(peers, kongrpc.MeshPeerLinkStats{
			ID:      "client:" + dedupKey,
			Label:   lbl,
			Online:  true,
			Inbound: stat,
		})
	}
	return peers
}

func matchInboundPeerConn(peerHostID, peerIrohID string, endpoints []string, inbounds []inboundConnSnapshot) int {
	for i := range inbounds {
		if inbounds[i].matched || !strings.EqualFold(inbounds[i].kind, "mesh_peer") {
			continue
		}
		inHostID := strings.TrimSpace(strings.TrimPrefix(inbounds[i].label, "kongd-peer:"))
		if peerHostID != "" && inHostID != "" && strings.EqualFold(peerHostID, inHostID) {
			return i
		}
		if peerIrohID != "" {
			if inIrohID, _, ok := kongproto.ParseP2PTarget(inbounds[i].remoteAddr); ok && strings.EqualFold(peerIrohID, inIrohID) {
				return i
			}
		}
	}
	epHosts := extractEndpointHostSet(endpoints)
	for i := range inbounds {
		if inbounds[i].matched || !strings.EqualFold(inbounds[i].kind, "mesh_peer") {
			continue
		}
		if inbounds[i].tailnetNode != "" && epHosts[strings.ToLower(strings.TrimSuffix(inbounds[i].tailnetNode, "."))] {
			return i
		}
		if h, _, err := net.SplitHostPort(inbounds[i].remoteAddr); err == nil && h != "" {
			if ip := net.ParseIP(h); ip != nil && !ip.IsLoopback() && epHosts[strings.ToLower(h)] {
				return i
			}
		}
	}
	return -1
}

func extractPeerIrohID(activeEP string, endpoints []string) string {
	if id, _, ok := kongproto.ParseP2PTarget(activeEP); ok && id != "" {
		return id
	}
	for _, ep := range endpoints {
		if id, _, ok := kongproto.ParseP2PTarget(ep); ok && id != "" {
			return id
		}
	}
	return ""
}

func extractEndpointHostSet(endpoints []string) map[string]bool {
	out := make(map[string]bool, len(endpoints))
	for _, ep := range endpoints {
		u, err := url.Parse(strings.TrimSpace(ep))
		if err != nil || u.Hostname() == "" {
			continue
		}
		out[strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))] = true
	}
	return out
}

func normalizeLinkTransport(activeRoute, lsTransport, activeEP string) string {
	for _, cand := range []string{activeRoute, lsTransport, kongproto.TransportForEndpoint(activeEP)} {
		clean := strings.ToLower(strings.TrimSpace(cand))
		switch clean {
		case meshconn.ChannelLAN, meshconn.ChannelTailscale, meshconn.ChannelP2P, meshconn.ChannelRelay, meshconn.ChannelSSH:
			return clean
		case "tsnet", "tailnet", "tailnet-serve":
			return meshconn.ChannelTailscale
		}
	}
	if activeEP != "" {
		return kongproto.TransportForEndpoint(activeEP)
	}
	return "tcp"
}

func normalizeInboundTransport(principalTransport, remoteAddr string) string {
	switch strings.ToLower(strings.TrimSpace(principalTransport)) {
	case "tsnet", "tailnet", "tailnet-serve", "tailscale":
		return meshconn.ChannelTailscale
	case "p2p":
		return meshconn.ChannelP2P
	case "relay":
		return meshconn.ChannelRelay
	case "lan", "tcp":
		return meshconn.ChannelLAN
	case "ssh":
		return meshconn.ChannelSSH
	default:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(remoteAddr)), "p2p://") {
			return meshconn.ChannelP2P
		}
		return meshconn.ChannelLAN
	}
}

func normalizeIrohPathKind(primary, fallback string) string {
	for _, raw := range []string{primary, fallback} {
		clean := strings.ToLower(strings.TrimSpace(raw))
		switch clean {
		case "direct", "relay", "mixed":
			return clean
		}
	}
	return ""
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

func applyIrohAddrAndRelay(dir *kongrpc.LinkDirectionStats, selectedAddr, liveRelayURL, peerRelayURL, localRelayURL string) {
	if dir == nil {
		return
	}
	if strings.EqualFold(dir.PathKind, "relay") {
		dir.RelayNode = firstNonEmptyString(
			hostFromURL(selectedAddr),
			hostFromURL(liveRelayURL),
			hostFromURL(peerRelayURL),
			hostFromURL(localRelayURL),
		)
		return
	}
	if clean := strings.TrimSpace(selectedAddr); clean != "" && !strings.Contains(clean, "://") {
		dir.RemoteAddr = clean
	}
	dir.RelayNode = firstNonEmptyString(
		hostFromURL(liveRelayURL),
		hostFromURL(peerRelayURL),
		hostFromURL(localRelayURL),
	)
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
