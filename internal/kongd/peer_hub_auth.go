//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// recordLinkDevice returns the device a record introduces: its key and the
// roads it was last seen on.
func recordLinkDevice(rec kongproto.HostRecord) (meshconn.Device, bool) {
	key := recordDeviceKey(rec)
	if key == "" {
		return meshconn.Device{}, false
	}
	d := meshconn.Device{
		Key:         key,
		RelayURL:    strings.TrimSpace(rec.IrohRelayURL),
		DirectAddrs: kongproto.FilterDialableIrohDirectAddrs(rec.IrohDirectAddrs),
	}
	if rec.Card != nil {
		p := rec.Card.Channels.P2P
		if strings.EqualFold(strings.TrimSpace(p.EndpointID), key) {
			if d.RelayURL == "" {
				d.RelayURL = strings.TrimSpace(p.RelayURL)
			}
			d.DirectAddrs = kongproto.UniqueTrimmedStrings(append(d.DirectAddrs, kongproto.FilterDialableIrohDirectAddrs(p.DirectAddrs)...))
		}
		d.TailnetAddrs = rec.Card.Channels.Tailscale.LinkAddrs()
	}
	return d, true
}

// dialPeerSession opens the control session to a peer on its link and
// bootstraps it. done receives the reason once the session ends.
func (h *peerHub) dialPeerSession(ctx context.Context, p *peerEntry, link meshconn.Link) (*peerConnectedSession, <-chan error, error) {
	p.mu.Lock()
	curRec := p.record
	p.lastDialedToken = curRec.Token
	var knownRev uint64
	var knownInst string
	if p.idx.hasIndex && p.idx.lastInstanceID != "" {
		knownRev = p.idx.agentIndex.Revision
		knownInst = p.idx.lastInstanceID
	}
	p.mu.Unlock()

	endpoint := recordSSHEndpoint(curRec)
	if key := recordDeviceKey(curRec); key != "" && link.Kind() == "quic" {
		endpoint = kongproto.FormatIrohP2PEndpoint(key)
	}
	done := make(chan error, 1)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:        endpoint,
		Link:            link,
		HostLabel:       curRec.Label,
		SSHAgent:        curRec.SSHAgent,
		BearerToken:     curRec.Token,
		ClientLabel:     "kongd-peer:" + h.server.hostID,
		ClientKind:      "mesh_peer",
		AgentIndexDelta: true,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			h.handlePeerEvent(p, ev)
		},
		OnRTT: func(rttMs int) {
			p.mu.Lock()
			p.rttMs = rttMs
			p.mu.Unlock()
		},
		OnDisconnect: func(dErr error) {
			if dErr == nil {
				dErr = errors.New("session closed")
			}
			select {
			case done <- dErr:
			default:
			}
		},
	})
	if err != nil {
		return nil, nil, err
	}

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
		return nil, nil, fmt.Errorf("peer bootstrap %s: %w", curRec.Label, bootErr)
	}
	return &peerConnectedSession{cli: cli, boot: boot}, done, nil
}

// peerAuthRejected handles a refused credential: when the registry holds a
// newer one it is used at once; otherwise the peer is marked as failing
// authentication until its record changes or the user retries.
func (h *peerHub) peerAuthRejected(ctx context.Context, p *peerEntry, authErr error) (retryNow bool) {
	p.mu.RLock()
	rec := p.record
	wantID := p.record.ID
	dialedTok := p.lastDialedToken
	curTok := p.record.Token
	p.mu.RUnlock()
	if curTok != dialedTok {
		return true
	}
	if isTailscaleAutoMeshRecord(rec) {
		// The tailnet introduced it: ask it for a new token over the tailnet.
		if tok, err := h.server.refreshTailnetToken(ctx, rec); err == nil && tok != dialedTok {
			p.mu.Lock()
			p.record.Token = tok
			p.record.AuthFailed = false
			p.record.AuthError = ""
			p.mu.Unlock()
			return true
		}
	}
	if reg := h.server.meshSync.meshRegistrar; reg != nil {
		_ = reg.syncNow(ctx)
		if out, err := h.server.transports.hosts.list(true); err == nil {
			for _, updated := range out.Hosts {
				if updated.ID == wantID && updated.Token != dialedTok {
					updated.AuthFailed = false
					updated.AuthError = ""
					p.mu.Lock()
					p.record = updated
					p.mu.Unlock()
					return true
				}
			}
		}
	}
	h.handlePeerAuthFailed(p, authErr.Error())
	return false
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

// matchPeers returns the peers matching target (record ID, host ID, label,
// or device key); with an empty target, every peer for which all is true.
func (h *peerHub) matchPeers(target string, all func(*peerEntry) bool) []*peerEntry {
	clean := strings.TrimSpace(target)
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []*peerEntry
	for _, p := range h.peers {
		p.mu.RLock()
		var match bool
		if clean == "" {
			match = all != nil && all(p)
		} else {
			match = p.record.ID == clean ||
				(p.hostID != "" && strings.EqualFold(p.hostID, clean)) ||
				(p.record.HostID != "" && strings.EqualFold(p.record.HostID, clean)) ||
				(p.linkKey != "" && strings.EqualFold(p.linkKey, clean)) ||
				strings.EqualFold(p.record.Label, clean)
		}
		p.mu.RUnlock()
		if match {
			out = append(out, p)
		}
	}
	return out
}

// RetryPeer clears a latched authentication failure and reconnects one peer
// (by record ID, host ID, label or device key) at once, or every peer that
// is offline or failing authentication when target is empty.
func (h *peerHub) RetryPeer(target string) {
	if h == nil {
		return
	}
	matched := h.matchPeers(target, func(p *peerEntry) bool { return !p.online || p.authFailed })
	for _, p := range matched {
		p.mu.Lock()
		recID := p.record.ID
		wasAuthFailed := p.authFailed || p.record.AuthFailed
		p.authFailed = false
		p.authError = ""
		p.lastError = ""
		p.record.AuthFailed = false
		p.record.AuthError = ""
		key := p.linkKey
		p.mu.Unlock()
		if wasAuthFailed && h.server.transports.hosts != nil {
			if listOut, changed, err := h.server.transports.hosts.setAuthFailure(recID, false, ""); err == nil && changed {
				h.server.broadcastHostsChanged(listOut)
			}
		}
		if key != "" {
			h.server.transports.links.Kick(key)
		}
		p.wakeSession()
	}
	if len(matched) > 0 {
		h.broadcastMeshNodesChanged()
	}
}

// KickPeer redials one peer's link at once, for a sign of life from it.
func (h *peerHub) KickPeer(target string) {
	if h == nil || strings.TrimSpace(target) == "" {
		return
	}
	for _, p := range h.matchPeers(target, nil) {
		p.mu.RLock()
		key := p.linkKey
		p.mu.RUnlock()
		if key != "" {
			h.server.transports.links.Kick(key)
		}
		p.wakeSession()
	}
}

// NotifyTailscalePeerOnline redials the link of a peer whose Tailscale name
// or address just came online.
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
	matched := h.matchPeers("", func(p *peerEntry) bool {
		if p.caps.card == nil {
			return false
		}
		ts := p.caps.card.Channels.Tailscale
		if cleanDNS != "" && strings.TrimSuffix(strings.ToLower(strings.TrimSpace(ts.DNSName)), ".") == cleanDNS {
			return true
		}
		for _, addr := range ts.LinkAddrs() {
			if host, _, err := net.SplitHostPort(addr); err == nil {
				if _, ok := ipSet[host]; ok {
					return true
				}
			}
		}
		return false
	})
	for _, p := range matched {
		p.mu.RLock()
		key := p.linkKey
		p.mu.RUnlock()
		if key != "" {
			h.server.transports.links.Kick(key)
		}
	}
}
