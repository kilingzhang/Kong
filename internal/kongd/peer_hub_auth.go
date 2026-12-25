//go:build !ios && !android

package kongd

import (
	"context"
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
		Relays:      kongproto.UniqueTrimmedStrings(rec.IrohRelayURLs),
		DirectAddrs: kongproto.FilterDialableIrohDirectAddrs(rec.IrohDirectAddrs),
	}
	if rec.Card != nil {
		p := rec.Card.Channels.P2P
		if strings.EqualFold(strings.TrimSpace(p.EndpointID), key) {
			if len(p.RelayURLs) > 0 {
				// The card is the device's own word on the relays it holds.
				d.Relays = kongproto.UniqueTrimmedStrings(p.RelayURLs)
			}
			d.DirectAddrs = kongproto.UniqueTrimmedStrings(append(d.DirectAddrs, kongproto.FilterDialableIrohDirectAddrs(p.DirectAddrs)...))
		}
		d.TailnetAddrs = rec.Card.Channels.Tailscale.LinkAddrs()
	}
	return d, true
}

// dialPeerSession opens the session to a peer on its link. The session's
// events stream reopens by itself after a drop, with the peer's state when it
// lost events; a reopen the peer refuses ends the session through sess.ended.
func (h *peerHub) dialPeerSession(ctx context.Context, p *peerEntry, link meshconn.Link) (*peerConnectedSession, error) {
	p.mu.RLock()
	curRec := p.record
	p.mu.RUnlock()

	endpoint := recordSSHEndpoint(curRec)
	if key := recordDeviceKey(curRec); key != "" && link.Kind() == "quic" {
		endpoint = kongproto.FormatIrohP2PEndpoint(key)
	}
	sess := &peerConnectedSession{ended: make(chan error, 1)}
	device := peerDeviceID(curRec)
	// installed is the client once the hub took the session over, which it
	// does before it hears of anything else the client reports.
	var installed *kongrpc.Client
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:          endpoint,
		Link:              link,
		HostLabel:         curRec.Label,
		SSHAgent:          curRec.SSHAgent,
		ClientLabel:       "kongd-peer:" + h.server.hostID,
		ClientKind:        "mesh_peer",
		AgentIndexDelta:   true,
		OmitMutationIndex: true,
		Bootstrap:         p.bootstrapInput,
		OnBootstrap: func(cli *kongrpc.Client, boot kongrpc.BootstrapOutput) {
			installed = cli
			if !h.handlePeerConnected(ctx, p, cli, boot) {
				sess.end(errPeerSessionOver)
			}
		},
		OnFlood: func(rec kongrpc.FloodRecord) {
			h.server.recordFlood(device, rec)
		},
		OnPause: func(rec kongrpc.PauseRecord) {
			h.server.recordPause(device, rec)
		},
		OnRequest: func(rec kongrpc.RequestRecord) {
			h.server.recordRequest(device, rec)
		},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			h.handlePeerEvent(p, ev)
		},
		OnDisconnect: func(err error) { h.setPeerStreamDown(p, installed, err) },
		OnReconnect:  func(bool) { h.setPeerStreamUp(p, installed) },
		OnReopenError: func(err error) {
			if kongrpc.IsAuthRejection(err) {
				sess.end(err)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	sess.cli = cli
	return sess, nil
}

// bootstrapInput asks a peer for what this server mirrors of it.
func (p *peerEntry) bootstrapInput() kongrpc.BootstrapInput {
	p.mu.RLock()
	defer p.mu.RUnlock()
	known := p.idx.log.cursor()
	return kongrpc.BootstrapInput{
		PeerOnly:           true,
		OmitArchived:       true,
		KnownIndexRevision: known.Revision,
		KnownInstanceID:    known.InstanceID,
	}
}

// setPeerStreamDown records that a session's events stream dropped; the
// session reopens it by itself.
func (h *peerHub) setPeerStreamDown(p *peerEntry, cli *kongrpc.Client, endErr error) {
	p.mu.Lock()
	if p.client != cli {
		p.mu.Unlock()
		return
	}
	p.online = false
	p.connecting = p.linkReturningLocked()
	p.connectedAt = time.Time{}
	p.disconnectCount++
	if endErr != nil {
		p.lastError = endErr.Error()
		p.lastDisconnectReason = endErr.Error()
	}
	p.setOfflinePresenceLocked()
	if p.presence.state == kongproto.NodePresenceStopped || p.presence.state == kongproto.NodePresenceSleeping {
		p.lastDisconnectReason = p.presence.reason
	}
	p.mu.Unlock()
	p.proxyTransport.Close()
	h.broadcastMeshNodesChanged()
}

// setPeerStreamUp records that a session's events stream came back with
// every event it missed.
func (h *peerHub) setPeerStreamUp(p *peerEntry, cli *kongrpc.Client) {
	p.mu.Lock()
	if p.client != cli {
		p.mu.Unlock()
		return
	}
	p.online = true
	p.connecting = false
	p.connectedAt = time.Now()
	p.lastError = ""
	p.notice = peerPresenceState{}
	p.presence = peerPresenceState{state: kongproto.NodePresenceOnline, lastSeenMs: time.Now().UnixMilli()}
	p.mu.Unlock()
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

// RetryPeer reconnects one peer (by record ID, host ID, label or device key)
// at once, or every offline peer when target is empty.
func (h *peerHub) RetryPeer(target string) {
	if h == nil {
		return
	}
	matched := h.matchPeers(target, func(p *peerEntry) bool { return !p.online })
	for _, p := range matched {
		p.mu.Lock()
		p.refused = false
		p.lastError = ""
		key := p.linkKey
		p.mu.Unlock()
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
