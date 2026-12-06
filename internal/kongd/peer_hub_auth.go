//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"net"
	"strings"
	"time"
)

func buildPeerTransportDialers(
	s *Server,
	rec kongproto.HostRecord,
	channel string,
	endpoint string,
) (
	tailnetDial func(context.Context, string, string) (net.Conn, error),
	p2pDial func(context.Context) (meshconn.P2PDialResult, error),
	irohRelayURL string,
	directAddrs []string,
) {
	if channel == meshconn.ChannelTailscale && s != nil {
		tailnetDial = s.embeddedTailnetDialFunc()
	}
	irohRelayURL = strings.TrimSpace(rec.IrohRelayURL)
	directAddrs = kongproto.FilterDialableIrohDirectAddrs(rec.IrohDirectAddrs)
	p2pPolicy := kongproto.NormalizeHostP2PPolicy(rec.P2PPolicy)
	relayOnly := p2pPolicy.RelayOnly()
	if relayOnly {
		if fixed := strings.TrimSpace(p2pPolicy.RelayURL); fixed != "" {
			irohRelayURL = fixed
		}
		directAddrs = nil
	}
	if channel == meshconn.ChannelP2P {
		if irohID, _, ok := kongproto.ParseP2PTarget(endpoint); ok && irohID != "" {
			var p2pSvc *p2pListenerService
			if s != nil {
				p2pSvc = s.transports.p2p
			}
			if relayOnly || p2pSvc == nil {
				p2pDial = func(dCtx context.Context) (meshconn.P2PDialResult, error) {
					return meshconn.DialIrohP2P(dCtx, nil, meshconn.IrohDialOptions{
						EndpointID:  irohID,
						RelayURL:    irohRelayURL,
						DirectAddrs: directAddrs,
						RelayOnly:   relayOnly,
					})
				}
			} else {
				p2pDial = func(dCtx context.Context) (meshconn.P2PDialResult, error) {
					return p2pSvc.DialPeer(dCtx, meshconn.IrohDialOptions{
						EndpointID:  irohID,
						RelayURL:    irohRelayURL,
						DirectAddrs: directAddrs,
					})
				}
			}
		}
	}
	return tailnetDial, p2pDial, irohRelayURL, directAddrs
}

func (h *peerHub) dialPeerSession(ctx context.Context, p *peerEntry, channel, endpoint string) (*peerConnectedSession, error) {
	p.mu.Lock()
	curRec := p.record
	p.lastDialedToken = curRec.Token
	p.lastDialedFP = curRec.TLSFingerprint
	var knownRev uint64
	var knownInst string
	if p.idx.hasIndex && p.idx.lastInstanceID != "" {
		knownRev = p.idx.agentIndex.Revision
		knownInst = p.idx.lastInstanceID
	}
	p.mu.Unlock()
	tailnetDial, p2pDial, irohRelayURL, directAddrs := buildPeerTransportDialers(h.server, curRec, channel, endpoint)
	var sessCli *kongrpc.Client
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:        endpoint,
		HostLabel:       curRec.Label,
		SSHAgent:        curRec.SSHAgent,
		BearerToken:     curRec.Token,
		RelayURL:        curRec.RelayURL,
		TLSFingerprint:  curRec.TLSFingerprint,
		IrohRelayURL:    irohRelayURL,
		IrohDirectAddrs: directAddrs,
		TailnetDial:     tailnetDial,
		P2PDial:         p2pDial,
		ClientLabel:     "kongd-peer:" + h.server.hostID,
		ClientKind:      "mesh_peer",
		AgentIndexDelta: true,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			h.handlePeerEvent(p, ev)
		},
		OnRTT: func(rttMs int) {
			var (
				hc          *meshconn.HostConnector[*peerConnectedSession]
				isRelayed   bool
				hasPath     bool
				pathChanged bool
			)
			if sessCli != nil {
				if pi, ok := sessCli.IrohPathInfo(); ok {
					kind := strings.TrimSpace(pi.PathKind)
					hasPath = true
					isRelayed = strings.EqualFold(kind, "relay")
					p.mu.Lock()
					if p.client == sessCli {
						if p.irohPathKind != kind {
							p.irohPathKind = kind
							pathChanged = true
						}
					}
					hc = p.connector
					p.mu.Unlock()
				}
			}
			if !hasPath {
				var tsInfo tailnetPeerLinkInfo
				if channel == meshconn.ChannelTailscale && h.server != nil && h.server.transports.tailnet != nil {
					tsInfo = h.server.transports.tailnet.PeerLinkInfo([]string{endpoint})
				}
				p.mu.Lock()
				if p.client == sessCli && channel == meshconn.ChannelTailscale && tsInfo.Found {
					if p.tailscaleDirectAddr != tsInfo.DirectAddr || p.tailscaleRelay != tsInfo.Relay {
						p.tailscaleDirectAddr = tsInfo.DirectAddr
						p.tailscaleRelay = tsInfo.Relay
						pathChanged = true
					}
				}
				hc = p.connector
				p.mu.Unlock()
			}
			if pathChanged {
				h.scheduleMeshNodesChanged()
			}
			if hc != nil {
				if hasPath {
					hc.ReportLivePathRelayed(channel, endpoint, isRelayed)
				}
				hc.ReportLiveRTT(channel, endpoint, rttMs)
			}
		},
		OnDisconnect: func(dErr error) {
			p.mu.RLock()
			activeCli := p.client
			connRef := p.connector
			p.mu.RUnlock()
			if sessCli != nil && activeCli == sessCli && connRef != nil {
				connRef.NotifySessionLost(dErr)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	sessCli = cli

	bootCtx, bootCancel := context.WithTimeout(ctx, 10*time.Second)
	var boot kongrpc.BootstrapOutput
	_, bootErr := cli.Call(bootCtx, "server.bootstrap", kongrpc.BootstrapInput{
		WantDataTickets:    false,
		PeerOnly:           true,
		OmitArchived:       true,
		KnownIndexRevision: knownRev,
		KnownInstanceID:    knownInst,
	}, &boot)
	bootCancel()
	if bootErr != nil {
		cli.Close(context.Background())
		return nil, fmt.Errorf("peer bootstrap %s: %w", curRec.Label, bootErr)
	}
	probeRTTMs := cli.HandshakeRTTMs()
	if probeRTTMs >= 180 {
		pingCtx, pingCancel := context.WithTimeout(ctx, 2*time.Second)
		pingStart := time.Now()
		if cli.Ping(pingCtx) == nil {
			warmRTT := int(time.Since(pingStart).Milliseconds())
			if warmRTT <= 0 {
				warmRTT = 1
			}
			probeRTTMs = warmRTT
		}
		pingCancel()
	}
	return &peerConnectedSession{cli: cli, boot: boot, probeRTTMs: probeRTTMs}, nil
}

// RetryPeer clears any latched auth failure / LAN cooldown and triggers an immediate
// reconnect for one matching peer (by record ID, HostID, or label) or for all
// currently offline/auth-failed peers when target is empty.
func (h *peerHub) RetryPeer(target string) {
	if h == nil {
		return
	}
	cleanTarget := strings.TrimSpace(target)
	h.mu.RLock()
	matched := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		p.mu.RLock()
		isMatch := false
		if cleanTarget == "" {
			isMatch = !p.online || p.authFailed
		} else {
			isMatch = p.record.ID == cleanTarget ||
				(p.hostID != "" && strings.EqualFold(p.hostID, cleanTarget)) ||
				(p.record.HostID != "" && strings.EqualFold(p.record.HostID, cleanTarget)) ||
				strings.EqualFold(p.record.Label, cleanTarget)
		}
		p.mu.RUnlock()
		if isMatch {
			matched = append(matched, p)
		}
	}
	h.mu.RUnlock()

	if len(matched) == 0 {
		return
	}
	for _, p := range matched {
		p.mu.Lock()
		recID := p.record.ID
		wasAuthFailed := p.authFailed || p.record.AuthFailed
		p.authFailed = false
		p.authError = ""
		p.lastError = ""
		p.record.AuthFailed = false
		p.record.AuthError = ""
		conn := p.connector
		p.mu.Unlock()
		if wasAuthFailed && h.server != nil && h.server.transports.hosts != nil {
			if listOut, changed, err := h.server.transports.hosts.setAuthFailure(recID, false, ""); err == nil && changed {
				h.server.broadcastHostsChanged(listOut)
			}
		}
		if conn != nil {
			conn.TriggerReconnect()
		}
	}
	h.broadcastMeshNodesChanged()
}

func (h *peerHub) refreshPeerAuth(ctx context.Context, p *peerEntry) (meshconn.HostDialInput, bool) {
	p.mu.RLock()
	wantID := p.record.ID
	dialedTok := p.lastDialedToken
	dialedFP := p.lastDialedFP
	if dialedTok == "" {
		dialedTok = p.record.Token
	}
	if dialedFP == "" {
		dialedFP = p.record.TLSFingerprint
	}
	alreadyUpdated := p.record.Token != dialedTok || p.record.TLSFingerprint != dialedFP
	curRec := p.record
	p.mu.RUnlock()
	if alreadyUpdated {
		curRec.AuthFailed = false
		curRec.AuthError = ""
		return dialInputFromHostRecord(curRec), true
	}
	if h.server.meshSync.meshRegistrar == nil {
		return meshconn.HostDialInput{}, false
	}
	_ = h.server.meshSync.meshRegistrar.syncNow(ctx)
	out, err := h.server.transports.hosts.list(true)
	if err != nil {
		return meshconn.HostDialInput{}, false
	}
	for _, updated := range out.Hosts {
		if updated.ID == wantID && (updated.Token != dialedTok || updated.TLSFingerprint != dialedFP) {
			updated.AuthFailed = false
			updated.AuthError = ""
			p.mu.Lock()
			p.record = updated
			p.authFailed = false
			p.authError = ""
			p.mu.Unlock()
			return dialInputFromHostRecord(updated), true
		}
	}
	return meshconn.HostDialInput{}, false
}

func (h *peerHub) handlePeerAuthFailed(p *peerEntry, authErr string) {
	p.mu.Lock()
	dialedTok := p.lastDialedToken
	if dialedTok == "" {
		dialedTok = p.record.Token
	}
	if p.record.Token != dialedTok {
		p.mu.Unlock()
		return
	}
	p.authFailed = true
	p.authError = authErr
	p.lastError = authErr
	p.online = false
	p.connecting = false
	p.record.AuthFailed = true
	p.record.AuthError = authErr
	recID := p.record.ID
	p.mu.Unlock()
	if h.server.transports.hosts != nil {
		if listOut, changed, err := h.server.transports.hosts.setAuthFailureForToken(recID, dialedTok, true, authErr); err == nil && changed {
			h.server.broadcastHostsChanged(listOut)
		}
	}
	h.broadcastMeshNodesChanged()
}

// NotifyPeerP2PReady wakes any disconnected peer connector whose configured P2P
// target matches remoteEndpointID so it immediately reuses the freshly promoted
// bidirectional QUIC connection without waiting for backoff.
func (h *peerHub) NotifyPeerP2PReady(remoteEndpointID string) {
	if h == nil {
		return
	}
	wantID := strings.ToLower(strings.TrimSpace(remoteEndpointID))
	if !kongproto.IsIrohEndpointID(wantID) {
		return
	}
	h.mu.RLock()
	var wake []*meshconn.HostConnector[*peerConnectedSession]
	for _, p := range h.peers {
		p.mu.RLock()
		match := false
		if p.caps.card != nil && strings.EqualFold(strings.TrimSpace(p.caps.card.Channels.P2P.EndpointID), wantID) {
			match = true
		}
		if !match {
			for _, ep := range p.record.Endpoints {
				if id, _, ok := kongproto.ParseP2PTarget(ep); ok && strings.EqualFold(id, wantID) {
					match = true
					break
				}
			}
		}
		conn := p.connector
		p.mu.RUnlock()
		if match && conn != nil {
			wake = append(wake, conn)
		}
	}
	h.mu.RUnlock()
	for _, conn := range wake {
		conn.WakeIfDisconnected()
	}
}

// ProbePeerOnce performs a single on-demand probe for one uncertain offline peer
// without waking explicitly stopped or sleeping hosts.
func (h *peerHub) ProbePeerOnce(target string) {
	if h == nil {
		return
	}
	cleanTarget := strings.TrimSpace(target)
	if cleanTarget == "" {
		return
	}
	h.mu.RLock()
	var conns []*meshconn.HostConnector[*peerConnectedSession]
	for _, p := range h.peers {
		p.mu.RLock()
		isMatch := p.record.ID == cleanTarget ||
			(p.hostID != "" && strings.EqualFold(p.hostID, cleanTarget)) ||
			(p.record.HostID != "" && strings.EqualFold(p.record.HostID, cleanTarget)) ||
			strings.EqualFold(p.record.Label, cleanTarget)
		conn := p.connector
		p.mu.RUnlock()
		if isMatch && conn != nil {
			conns = append(conns, conn)
		}
	}
	h.mu.RUnlock()
	for _, conn := range conns {
		conn.ProbeOnceIfOffline()
	}
}

// NotifyPeerInboundConnected wakes any dormant peer connector matching an inbound
// authenticated mesh_peer HostID across LAN, Tailscale, P2P, Relay, or SSH.
func (h *peerHub) NotifyPeerInboundConnected(peerHostID string) {
	if h == nil {
		return
	}
	wantID := strings.TrimSpace(peerHostID)
	if wantID == "" {
		return
	}
	h.mu.RLock()
	var wake []*meshconn.HostConnector[*peerConnectedSession]
	for _, p := range h.peers {
		p.mu.RLock()
		match := strings.EqualFold(strings.TrimSpace(p.hostID), wantID) ||
			strings.EqualFold(strings.TrimSpace(p.record.HostID), wantID)
		conn := p.connector
		p.mu.RUnlock()
		if match && conn != nil {
			wake = append(wake, conn)
		}
	}
	h.mu.RUnlock()
	for _, conn := range wake {
		conn.WakeFromPeerSignal("")
	}
}

// NotifyTailscalePeerOnline wakes any dormant peer connector whose Tailscale DNS name
// or IP addresses match a peer that just transitioned online in Tailscale.
func (h *peerHub) NotifyTailscalePeerOnline(dnsName string, ips []string) {
	if h == nil {
		return
	}
	cleanDNS := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(dnsName)), ".")
	ipSet := make(map[string]struct{}, len(ips))
	for _, ip := range ips {
		if trimmed := strings.TrimSpace(ip); trimmed != "" {
			ipSet[trimmed] = struct{}{}
		}
	}
	if cleanDNS == "" && len(ipSet) == 0 {
		return
	}
	h.mu.RLock()
	var wake []*meshconn.HostConnector[*peerConnectedSession]
	for _, p := range h.peers {
		p.mu.RLock()
		match := false
		if cleanDNS != "" && p.caps.card != nil &&
			strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.caps.card.Channels.Tailscale.DNSName)), ".") == cleanDNS {
			match = true
		}
		if !match {
			for _, ep := range p.record.Endpoints {
				if host := tailscaleEndpointHost(ep); host != "" {
					if cleanDNS != "" && strings.EqualFold(host, cleanDNS) {
						match = true
						break
					}
					if _, ok := ipSet[host]; ok {
						match = true
						break
					}
				}
			}
		}
		conn := p.connector
		p.mu.RUnlock()
		if match && conn != nil {
			wake = append(wake, conn)
		}
	}
	h.mu.RUnlock()
	for _, conn := range wake {
		conn.WakeFromPeerSignal("")
	}
}

func tailscaleEndpointHost(ep string) string {
	trimmed := strings.TrimSpace(ep)
	idx := strings.Index(trimmed, "://")
	if idx < 0 {
		return ""
	}
	rest := trimmed[idx+3:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if host, _, err := net.SplitHostPort(rest); err == nil {
		return strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	}
	return strings.TrimSuffix(strings.Trim(rest, "[]"), ".")
}
