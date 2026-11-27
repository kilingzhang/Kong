//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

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
	var tailnetDial func(ctx context.Context, network, addr string) (net.Conn, error)
	if channel == ChannelTailscale && h.server != nil {
		tailnetDial = h.server.embeddedTailnetDialFunc()
	}
	directAddrs := FilterDialableIrohDirectAddrs(curRec.IrohDirectAddrs)
	var p2pDial func(ctx context.Context) (P2PDialResult, error)
	if channel == ChannelP2P && h.server != nil && h.server.transports.p2p != nil {
		if irohID, _, ok := ParseP2PTarget(endpoint); ok && irohID != "" {
			relayHint := strings.TrimSpace(curRec.IrohRelayURL)
			p2pSvc := h.server.transports.p2p
			p2pDial = func(dCtx context.Context) (P2PDialResult, error) {
				return p2pSvc.DialPeer(dCtx, IrohDialOptions{
					EndpointID:  irohID,
					RelayURL:    relayHint,
					DirectAddrs: directAddrs,
				})
			}
		}
	}
	var sessCli *Client
	cli, err := ConnectControl(ctx, ClientOptions{
		Endpoint:        endpoint,
		HostLabel:       curRec.Label,
		SSHAgent:        curRec.SSHAgent,
		BearerToken:     curRec.Token,
		RelayURL:        curRec.RelayURL,
		TLSFingerprint:  curRec.TLSFingerprint,
		IrohRelayURL:    curRec.IrohRelayURL,
		IrohDirectAddrs: directAddrs,
		TailnetDial:     tailnetDial,
		P2PDial:         p2pDial,
		ClientLabel:     "kongd-peer:" + h.server.hostID,
		ClientKind:      "mesh_peer",
		AgentIndexDelta: true,
		OnEvent: func(ev SequencedEvent) {
			h.handlePeerEvent(p, ev)
		},
		OnRTT: func(rttMs int) {
			p.mu.RLock()
			hc := p.connector
			p.mu.RUnlock()
			if hc != nil {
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
	var boot BootstrapOutput
	_, bootErr := cli.Call(bootCtx, "server.bootstrap", BootstrapInput{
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
	return &peerConnectedSession{cli: cli, boot: boot}, nil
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

func (h *peerHub) refreshPeerAuth(ctx context.Context, p *peerEntry) (HostDialInput, bool) {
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
		return HostDialInput{}, false
	}
	_ = h.server.meshSync.meshRegistrar.syncNow(ctx)
	out, err := h.server.transports.hosts.list(true)
	if err != nil {
		return HostDialInput{}, false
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
	return HostDialInput{}, false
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
	if !IsIrohEndpointID(wantID) {
		return
	}
	h.mu.RLock()
	var wake []*HostConnector[*peerConnectedSession]
	for _, p := range h.peers {
		p.mu.RLock()
		match := false
		if p.caps.card != nil && strings.EqualFold(strings.TrimSpace(p.caps.card.Channels.P2P.EndpointID), wantID) {
			match = true
		}
		if !match {
			for _, ep := range p.record.Endpoints {
				if id, _, ok := ParseP2PTarget(ep); ok && strings.EqualFold(id, wantID) {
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
