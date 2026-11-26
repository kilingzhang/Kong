//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/termsvc"
)

type peerRemoteAttachKey struct {
	nodeID    string
	sessionID string
}

type peerConnectedSession struct {
	cli  *Client
	boot BootstrapOutput
}

type peerEntry struct {
	record HostRecord

	mu                   sync.RWMutex
	connector            *HostConnector[*peerConnectedSession]
	client               *Client
	online               bool
	connecting           bool
	activeRoute          string
	activeEndpoint       string
	irohPathKind         string
	rttMs                int
	disconnectCount      int
	lastDisconnectReason string
	authFailed           bool
	authError            string
	lastError            string
	channelStatuses      []ChannelStatus
	hostID          string
	label           string
	capabilities    *NodeCapabilities
	card            *NodeCard
	translateReady  bool
	allowBorrow     bool
	agentIndex      agentsvc.IndexSnapshot
	hasIndex        bool
	terminals       []termsvc.SessionInfo
	drafts          map[string]agentsvc.ComposerDraft
	nodeConfig      *NodeConfig
	extensions      []ExtensionStatusInfo
	selfLoop        bool
	closed          bool
}

// peerHub manages server-to-server mesh connections via HostConnector, aggregates
// the mesh-wide project/session index across online and offline-cached direct peers,
// replicates MeshProfile updates, and routes single-hop cross-node RPCs and streams.
type peerHub struct {
	server *Server

	mu            sync.RWMutex
	started       bool
	ctx           context.Context
	cancel        context.CancelFunc
	localNetFn    func(ctx context.Context) LocalNetSnapshot
	peers           map[string]*peerEntry // recordID -> peerEntry
	remoteSubs      map[peerRemoteAttachKey]map[*controlConn]struct{}
	connRemoteSub   map[*controlConn]map[peerRemoteAttachKey]struct{}
	nextObserverID  uint64
	sessionObs      map[string]map[uint64]func(agentsvc.SessionEvent)
}

func newPeerHub(s *Server) *peerHub {
	return &peerHub{
		server:        s,
		peers:         make(map[string]*peerEntry),
		remoteSubs:    make(map[peerRemoteAttachKey]map[*controlConn]struct{}),
		connRemoteSub: make(map[*controlConn]map[peerRemoteAttachKey]struct{}),
		sessionObs:    make(map[string]map[uint64]func(agentsvc.SessionEvent)),
	}
}

func (h *peerHub) Start(parent context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	h.ctx = ctx
	h.cancel = cancel
	h.started = true
	h.mu.Unlock()

	h.Reconcile()
}

func (h *peerHub) Stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	cancel := h.cancel
	h.started = false
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.peers = make(map[string]*peerEntry)
	h.remoteSubs = make(map[peerRemoteAttachKey]map[*controlConn]struct{})
	h.connRemoteSub = make(map[*controlConn]map[peerRemoteAttachKey]struct{})
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, p := range peers {
		h.closePeer(p)
	}
}

func (h *peerHub) closePeer(p *peerEntry) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	conn := p.connector
	cli := p.client
	p.connector = nil
	p.client = nil
	p.online = false
	p.connecting = false
	p.mu.Unlock()

	if conn != nil {
		conn.Stop()
	}
	if cli != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		cli.Close(closeCtx)
		closeCancel()
	}
}

// NotifyNetworkChanged wakes all peer connectors when the host OS network path changes.
func (h *peerHub) NotifyNetworkChanged() {
	if h == nil {
		return
	}
	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()
	for _, p := range peers {
		p.mu.RLock()
		conn := p.connector
		p.mu.RUnlock()
		if conn != nil {
			conn.NotifyNetworkChanged()
		}
	}
}

func dialInputFromHostRecord(rec HostRecord) HostDialInput {
	card := NodeCardFromHostRecord(rec)
	return HostDialInput{
		Card:         card,
		RawEndpoints: slices.Clone(rec.Endpoints),
		SSHEndpoint:  sshEndpointFromRecord(rec),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     true,
	}
}

// Reconcile aligns active peer connections with the server's HostStore.
// When zero remote hosts are configured, zero goroutines are spawned.
func (h *peerHub) Reconcile() {
	if h == nil || h.server == nil || h.server.hosts == nil {
		return
	}
	out, err := h.server.hosts.list(true)
	if err != nil {
		return
	}

	h.mu.Lock()
	if !h.started || h.ctx == nil {
		h.mu.Unlock()
		return
	}
	parentCtx := h.ctx

	desired := make(map[string]HostRecord, len(out.Hosts))
	var staleSelfIDs []string
	for _, rec := range out.Hosts {
		if rec.HostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), strings.TrimSpace(h.server.hostID)) {
			staleSelfIDs = append(staleSelfIDs, rec.ID)
			continue
		}
		if rec.Disabled || len(rec.Endpoints) == 0 {
			continue
		}
		desired[rec.ID] = rec
	}
	if len(staleSelfIDs) > 0 {
		go h.pruneSelfHostRecords(staleSelfIDs)
	}

	var toClose []*peerEntry
	var toUpdate []*peerEntry
	for id, p := range h.peers {
		rec, keep := desired[id]
		if !keep {
			delete(h.peers, id)
			toClose = append(toClose, p)
			continue
		}
		p.mu.Lock()
		credOrCardChanged := !slices.Equal(p.record.Endpoints, rec.Endpoints) ||
			p.record.Token != rec.Token ||
			p.record.RelayURL != rec.RelayURL ||
			p.record.TLSFingerprint != rec.TLSFingerprint ||
			p.record.IrohRelayURL != rec.IrohRelayURL ||
			!slices.Equal(p.record.IrohDirectAddrs, rec.IrohDirectAddrs) ||
			p.record.SSHAgent != rec.SSHAgent ||
			p.record.AuthFailed != rec.AuthFailed ||
			p.record.Label != rec.Label ||
			!nodeCardEqual(p.record.Card, rec.Card)
		if credOrCardChanged {
			p.record = rec
			p.authFailed = rec.AuthFailed
			p.authError = rec.AuthError
			nc := NodeCardFromHostRecord(rec)
			p.card = &nc
			toUpdate = append(toUpdate, p)
		}
		p.mu.Unlock()
	}

	var toStart []*peerEntry
	for id, rec := range desired {
		if _, exists := h.peers[id]; exists {
			continue
		}
		nc := NodeCardFromHostRecord(rec)
		p := &peerEntry{
			record:     rec,
			hostID:     rec.HostID,
			label:      rec.Label,
			authFailed: rec.AuthFailed,
			authError:  rec.AuthError,
			card:       &nc,
		}
		h.peers[id] = p
		toStart = append(toStart, p)
	}
	h.mu.Unlock()

	for _, p := range toClose {
		h.closePeer(p)
	}
	for _, p := range toUpdate {
		p.mu.RLock()
		conn := p.connector
		rec := p.record
		p.mu.RUnlock()
		if conn != nil {
			conn.UpdateInput(dialInputFromHostRecord(rec), !rec.AuthFailed)
		}
	}
	for _, p := range toStart {
		h.startPeerConnector(parentCtx, p)
	}
	if len(toClose) > 0 || len(toStart) > 0 || len(toUpdate) > 0 {
		h.broadcastMeshNodesChanged()
	}
}

func (h *peerHub) startPeerConnector(parent context.Context, p *peerEntry) {
	p.mu.RLock()
	rec := p.record
	initiallyAuthFailed := p.authFailed
	initialAuthErr := p.authError
	p.mu.RUnlock()

	source := peerSourceForHostRecord(rec)
	var connector *HostConnector[*peerConnectedSession]
	connector = NewHostConnector(HostConnectorConfig[*peerConnectedSession]{
		InitialInput: dialInputFromHostRecord(rec),
		Source:       source,
		LocalNet: func(ctx context.Context) LocalNetSnapshot {
			h.mu.RLock()
			fn := h.localNetFn
			h.mu.RUnlock()
			if fn != nil {
				return fn(ctx)
			}
			snap := DetectLocalNetSnapshot()
			if h.server != nil && h.server.tailnetReady() {
				snap.TailscaleReady = true
				snap.HasAnyNetwork = true
			}
			return snap
		},
		DialEndpoint: func(ctx context.Context, channel, endpoint string) (*peerConnectedSession, error) {
			p.mu.RLock()
			curRec := p.record
			p.mu.RUnlock()
			var tailnetDial func(ctx context.Context, network, addr string) (net.Conn, error)
			if channel == ChannelTailscale && h.server != nil {
				tailnetDial = h.server.embeddedTailnetDialFunc()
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
				IrohDirectAddrs: slices.Clone(curRec.IrohDirectAddrs),
				TailnetDial:     tailnetDial,
				ClientLabel:     "kongd-peer:" + h.server.hostID,
				ClientKind:      "mesh_peer",
				AgentIndexDelta: true,
				OnEvent: func(ev SequencedEvent) {
					h.handlePeerEvent(p, ev)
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
			_, bootErr := cli.Call(bootCtx, "server.bootstrap", BootstrapInput{WantDataTickets: false}, &boot)
			bootCancel()
			if bootErr != nil {
				cli.Close(context.Background())
				return nil, fmt.Errorf("peer bootstrap %s: %w", curRec.Label, bootErr)
			}
			return &peerConnectedSession{cli: cli, boot: boot}, nil
		},
		CloseConn: func(sess *peerConnectedSession) {
			if sess != nil && sess.cli != nil {
				sess.cli.Close(context.Background())
			}
		},
		OnConnected: func(out HostDialOutcome[*peerConnectedSession], upgraded bool) {
			sess := out.Conn
			if sess == nil || sess.cli == nil {
				return
			}
			boot := sess.boot

			// Refuse accidental self-loop back to this same kongd host and prune the stale record.
			if boot.ServerStatus.HostID != "" && strings.EqualFold(strings.TrimSpace(boot.ServerStatus.HostID), strings.TrimSpace(h.server.hostID)) {
				sess.cli.Close(context.Background())
				p.mu.Lock()
				p.selfLoop = true
				p.online = false
				p.connecting = false
				recID := p.record.ID
				p.mu.Unlock()
				h.mu.Lock()
				if h.peers[recID] == p {
					delete(h.peers, recID)
				}
				h.mu.Unlock()
				go func() {
					connector.Stop()
					h.pruneSelfHostRecords([]string{recID})
					h.broadcastMeshNodesChanged()
				}()
				return
			}

			var prevCli *Client
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				sess.cli.Close(context.Background())
				return
			}
			prevCli = p.client
			p.client = sess.cli
			p.online = true
			p.connecting = false
			p.activeRoute = out.Channel
			if p.activeRoute == "" {
				p.activeRoute = TransportForEndpoint(out.Endpoint)
			}
			p.activeEndpoint = out.Endpoint
			p.irohPathKind = ""
			if sess.cli != nil {
				if pi, ok := sess.cli.IrohPathInfo(); ok {
					p.irohPathKind = strings.TrimSpace(pi.PathKind)
				}
			}
			p.rttMs = out.RTTMs
			p.authFailed = false
			p.authError = ""
			p.lastError = ""
			p.channelStatuses = slices.Clone(out.Statuses)
			if boot.ServerStatus.HostID != "" {
				p.hostID = boot.ServerStatus.HostID
			}
			if boot.ServerStatus.HostLabel != "" {
				p.label = boot.ServerStatus.HostLabel
			}
			var bootCard *NodeCard
			if boot.ServerStatus.NodeCard != nil {
				nc := boot.ServerStatus.NodeCard.Normalized()
				p.card = &nc
				bootCard = &nc
			}
			p.capabilities = boot.ServerStatus.Capabilities
			p.agentIndex = boot.AgentIndex
			p.hasIndex = true
			p.terminals = slices.Clone(boot.Terminals)
			p.drafts = boot.Drafts
			p.nodeConfig = boot.NodeConfig
			p.extensions = slices.Clone(boot.Extensions)
			if boot.NodeConfig != nil {
				p.translateReady = boot.NodeConfig.Translation.Enabled
				p.allowBorrow = boot.NodeConfig.Translation.AllowMeshBorrow
			}
			recID := p.record.ID
			wasAuthFailed := p.record.AuthFailed
			p.record.AuthFailed = false
			p.record.AuthError = ""
			p.mu.Unlock()

			if prevCli != nil && prevCli != sess.cli {
				go prevCli.Close(context.Background())
			}
			if wasAuthFailed && h.server.hosts != nil {
				if listOut, changed, err := h.server.hosts.setAuthFailure(recID, false, ""); err == nil && changed {
					h.server.broadcastHostsChanged(listOut)
				}
			}
			if !upgraded {
				go h.syncMeshProfileWithPeer(parent, sess.cli)
			}
			if bootCard != nil && h.server != nil && h.server.hosts != nil {
				cardCopy := *bootCard
				go func() {
					if changed, listOut := h.server.hosts.applyNodeCard(cardCopy); changed {
						h.server.broadcastHostsChanged(listOut)
					}
				}()
			}
			h.reattachPeerSubscriptions(parent, p, sess.cli)
			h.broadcastMeshNodesChanged()
		},
		OnDisconnected: func(dErr error, statuses []ChannelStatus) {
			var staleCli *Client
			p.mu.Lock()
			staleCli = p.client
			p.client = nil
			p.online = false
			p.connecting = false
			p.disconnectCount++
			if dErr != nil {
				p.lastError = dErr.Error()
				p.lastDisconnectReason = dErr.Error()
			}
			if len(statuses) > 0 {
				p.channelStatuses = slices.Clone(statuses)
			}
			p.mu.Unlock()
			if staleCli != nil {
				go staleCli.Close(context.Background())
			}
			h.broadcastMeshNodesChanged()
		},
		OnStateChanged: func(state HostState, statuses []ChannelStatus, lastErr string) {
			p.mu.Lock()
			p.connecting = state == HostStateDialing
			if state != HostStateConnected {
				p.online = false
			}
			if lastErr != "" {
				p.lastError = lastErr
			}
			if len(statuses) > 0 {
				p.channelStatuses = slices.Clone(statuses)
			}
			p.mu.Unlock()
			h.broadcastMeshNodesChanged()
		},
		OnRefreshAuth: func(ctx context.Context) (HostDialInput, bool) {
			if h.server.meshRegistrar == nil {
				return HostDialInput{}, false
			}
			_ = h.server.meshRegistrar.syncNow(ctx)
			out, err := h.server.hosts.list(true)
			if err != nil {
				return HostDialInput{}, false
			}
			p.mu.RLock()
			wantID := p.record.ID
			oldTok := p.record.Token
			oldFP := p.record.TLSFingerprint
			p.mu.RUnlock()
			for _, updated := range out.Hosts {
				if updated.ID == wantID && (updated.Token != oldTok || updated.TLSFingerprint != oldFP) {
					p.mu.Lock()
					p.record = updated
					p.mu.Unlock()
					return dialInputFromHostRecord(updated), true
				}
			}
			return HostDialInput{}, false
		},
		OnAuthFailed: func(authErr string) {
			p.mu.Lock()
			p.authFailed = true
			p.authError = authErr
			p.lastError = authErr
			p.online = false
			p.connecting = false
			p.record.AuthFailed = true
			p.record.AuthError = authErr
			recID := p.record.ID
			p.mu.Unlock()
			if h.server.hosts != nil {
				if listOut, changed, err := h.server.hosts.setAuthFailure(recID, true, authErr); err == nil && changed {
					h.server.broadcastHostsChanged(listOut)
				}
			}
			h.broadcastMeshNodesChanged()
		},
	})

	if initiallyAuthFailed {
		connector.mu.Lock()
		connector.authFailed = true
		connector.authErr = initialAuthErr
		connector.mu.Unlock()
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.connector = connector
	p.mu.Unlock()

	connector.Start(parent)
}

func (h *peerHub) syncMeshProfileWithPeer(ctx context.Context, cli *Client) {
	if h == nil || h.server == nil || cli == nil {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	localProf := h.server.MeshProfileSnapshot()
	var out MeshProfileSyncOutput
	if _, err := cli.Call(syncCtx, "mesh.profile.sync", MeshProfileSyncInput{
		Profile:   localProf,
		Forwarded: true,
	}, &out); err != nil {
		return
	}
	_, _, _ = h.server.MergeIncomingMeshProfile(out.Profile)
}

// BroadcastMeshProfile asynchronously pushes a locally updated MeshProfile to
// all online direct peers (single hop: Forwarded=true prevents rebroadcast storms).
func (h *peerHub) BroadcastMeshProfile(profile MeshProfile) {
	if h == nil || h.server == nil {
		return
	}
	h.mu.RLock()
	var targets []*Client
	for _, p := range h.peers {
		p.mu.RLock()
		if p.online && p.client != nil {
			targets = append(targets, p.client)
		}
		p.mu.RUnlock()
	}
	h.mu.RUnlock()

	for _, cli := range targets {
		go func(c *Client) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var out MeshProfileSyncOutput
			if _, err := c.Call(ctx, "mesh.profile.sync", MeshProfileSyncInput{
				Profile:   profile,
				Forwarded: true,
			}, &out); err == nil {
				_, _, _ = h.server.MergeIncomingMeshProfile(out.Profile)
			}
		}(cli)
	}
}

func (h *peerHub) handlePeerEvent(p *peerEntry, ev SequencedEvent) {
	if h == nil || h.server == nil || p == nil {
		return
	}
	// Single-hop invariant: ignore downstream re-emitted events from another peer.
	if ev.NodeID != "" {
		return
	}
	nodeID := p.record.ID

	switch ev.Type {
	case "agent_index_changed":
		var snap agentsvc.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			p.mu.Lock()
			p.agentIndex = snap
			p.hasIndex = true
			p.mu.Unlock()
		}
	case "agent_index_delta":
		var delta agentsvc.IndexDelta
		if json.Unmarshal(ev.Data, &delta) == nil {
			var resyncCli *Client
			p.mu.Lock()
			if p.hasIndex {
				if applied, ok := agentsvc.ApplyIndexDelta(p.agentIndex, delta); ok {
					p.agentIndex = applied
				} else {
					resyncCli = p.client
				}
			} else {
				resyncCli = p.client
			}
			p.mu.Unlock()
			if resyncCli != nil {
				go h.resyncPeerAgentIndex(p, resyncCli)
			}
		}
	case "terminal_index_changed":
		var msg struct {
			Terminals []termsvc.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &msg) == nil {
			p.mu.Lock()
			p.terminals = msg.Terminals
			p.mu.Unlock()
		}
	case "draft_changed":
		var dev agentsvc.DraftEvent
		if json.Unmarshal(ev.Data, &dev) == nil {
			p.mu.Lock()
			if p.drafts == nil {
				p.drafts = make(map[string]agentsvc.ComposerDraft)
			}
			if dev.Action == "delete" {
				delete(p.drafts, dev.Key)
			} else if dev.Draft != nil {
				p.drafts[dev.Key] = *dev.Draft
			}
			p.mu.Unlock()
		}
	case "node_config_changed":
		var nc NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			p.mu.Lock()
			p.nodeConfig = &nc
			p.translateReady = nc.Translation.Enabled
			p.allowBorrow = nc.Translation.AllowMeshBorrow
			p.mu.Unlock()
		}
	case "extensions_changed":
		var snap PluginCatalogOutput
		if json.Unmarshal(ev.Data, &snap) == nil {
			p.mu.Lock()
			p.extensions = slices.Clone(snap.Extensions)
			p.mu.Unlock()
		}
	case "mesh_nodes_changed":
		return
	case "mesh_profile_changed":
		var mp MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			_, _, _ = h.server.MergeIncomingMeshProfile(mp)
		}
		return
	case "node_card_changed":
		var card NodeCard
		if json.Unmarshal(ev.Data, &card) == nil && card.HostID != "" {
			card = card.Normalized()
			caps := card.Capabilities
			var conn *HostConnector[*peerConnectedSession]
			var updatedRec HostRecord
			p.mu.Lock()
			p.capabilities = &caps
			cardCopy := card
			p.card = &cardCopy
			if card.Label != "" {
				p.label = card.Label
			}
			conn = p.connector
			updatedRec = p.record
			updatedRec.Card = &cardCopy
			updatedRec.Endpoints = card.AllEndpoints()
			p.record = updatedRec
			p.mu.Unlock()
			if conn != nil {
				conn.UpdateInput(dialInputFromHostRecord(updatedRec), false)
			}
			if h.server.hosts != nil {
				if changed, listOut := h.server.hosts.applyNodeCard(card); changed {
					h.server.broadcastHostsChanged(listOut)
				}
			}
			h.broadcastMeshNodesChanged()
			return
		}
	}

	// Route session-scoped events only to subscribed clients; broadcast global node events to all clients.
	switch ev.Type {
	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil && sev.SessionID != "" {
			h.notifySessionObservers(nodeID, sev)
			h.forwardRemoteSessionEvent(nodeID, sev.SessionID, ev.Type, ev.Data)
			return
		}
	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil && len(batch) > 0 {
			bySession := make(map[string][]agentsvc.SessionEvent, 1)
			var order []string
			for _, sev := range batch {
				if sev.SessionID == "" {
					continue
				}
				h.notifySessionObservers(nodeID, sev)
				if _, ok := bySession[sev.SessionID]; !ok {
					order = append(order, sev.SessionID)
				}
				bySession[sev.SessionID] = append(bySession[sev.SessionID], sev)
			}
			if len(order) == 1 {
				h.forwardRemoteSessionEvent(nodeID, order[0], ev.Type, ev.Data)
				return
			}
			for _, sid := range order {
				if subRaw, err := json.Marshal(bySession[sid]); err == nil {
					h.forwardRemoteSessionEvent(nodeID, sid, ev.Type, subRaw)
				}
			}
			return
		}
	case "agent/swarmBoardDelta":
		var delta struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(ev.Data, &delta) == nil && delta.SessionID != "" {
			h.forwardRemoteSessionEvent(nodeID, delta.SessionID, ev.Type, ev.Data)
			return
		}
	}

	switch ev.Type {
	case "agent_index_changed", "agent_index_delta", "agent_title_event",
		"terminal_index_changed", "terminal_event",
		"draft_changed", "node_config_changed",
		"extensions_changed", "device_state_changed",
		"usage_settings_changed", "account_rate_limits_updated",
		"agent_scheduled_tasks_changed",
		"worktree_setup_changed", "worktree_settings_changed",
		"agent_experimental_changed", "agent_archive_policy_changed",
		"session_overlay_updated", "server_settings_changed",
		"network_changed", "pairing_changed", "paired_client_changed",
		"hosts_changed", "client_changed", "client_joined", "client_left",
		"codex_binary_changed", "codex_status_changed",
		"antigravity_binary_changed", "antigravity_status_changed",
		"claude_status_changed", "external_cli_changed", "kong_cli_changed":
		h.server.mu.Lock()
		h.server.broadcastNodeEventRawLocked(nodeID, ev.Type, ev.Data)
		h.server.mu.Unlock()
	}
}

func (h *peerHub) resyncPeerAgentIndex(p *peerEntry, cli *Client) {
	if h == nil || h.server == nil || p == nil || cli == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var snap agentsvc.IndexSnapshot
	if _, err := cli.Call(ctx, "agent.index.list", nil, &snap); err != nil {
		return
	}
	p.mu.Lock()
	if p.client != cli {
		p.mu.Unlock()
		return
	}
	p.agentIndex = snap
	p.hasIndex = true
	nodeID := p.record.ID
	p.mu.Unlock()
	if raw, err := json.Marshal(snap); err == nil {
		h.server.mu.Lock()
		h.server.broadcastNodeEventRawLocked(nodeID, "agent_index_changed", raw)
		h.server.mu.Unlock()
	}
}

func (h *peerHub) forwardRemoteSessionEvent(nodeID, sessionID, evType string, raw json.RawMessage) {
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.RLock()
	subs := h.remoteSubs[key]
	var conns []*controlConn
	for cc := range subs {
		conns = append(conns, cc)
	}
	h.mu.RUnlock()
	for _, cc := range conns {
		cc.enqueueNodeEvent(nodeID, evType, raw)
	}
}

func (h *peerHub) trackRemoteAttach(cc *controlConn, nodeID, sessionID string) {
	if h == nil || cc == nil || nodeID == "" || sessionID == "" {
		return
	}
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.Lock()
	if h.remoteSubs[key] == nil {
		h.remoteSubs[key] = make(map[*controlConn]struct{})
	}
	h.remoteSubs[key][cc] = struct{}{}
	if h.connRemoteSub[cc] == nil {
		h.connRemoteSub[cc] = make(map[peerRemoteAttachKey]struct{})
	}
	h.connRemoteSub[cc][key] = struct{}{}
	h.mu.Unlock()
}

func (h *peerHub) trackRemoteDetach(cc *controlConn, nodeID, sessionID string) bool {
	if h == nil || cc == nil || nodeID == "" || sessionID == "" {
		return false
	}
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.Lock()
	defer h.mu.Unlock()
	if set := h.remoteSubs[key]; set != nil {
		delete(set, cc)
		if len(set) == 0 {
			delete(h.remoteSubs, key)
		}
	}
	if set := h.connRemoteSub[cc]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(h.connRemoteSub, cc)
		}
	}
	return len(h.remoteSubs[key]) == 0
}

func (h *peerHub) DetachAllForConn(cc *controlConn) {
	if h == nil || cc == nil {
		return
	}
	h.mu.Lock()
	keys := h.connRemoteSub[cc]
	delete(h.connRemoteSub, cc)
	var orphaned []peerRemoteAttachKey
	for key := range keys {
		if set := h.remoteSubs[key]; set != nil {
			delete(set, cc)
			if len(set) == 0 {
				delete(h.remoteSubs, key)
				orphaned = append(orphaned, key)
			}
		}
	}
	h.mu.Unlock()

	for _, key := range orphaned {
		peer := h.resolveDirectPeer(key.nodeID)
		if peer == nil {
			continue
		}
		peer.mu.RLock()
		cli := peer.client
		peer.mu.RUnlock()
		if cli == nil {
			continue
		}
		go func(c *Client, sid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _, _ = c.CallNodeForwarded(ctx, "", "agent.session.detach", map[string]string{"session_id": sid})
		}(cli, key.sessionID)
	}
}

func (h *peerHub) reattachPeerSubscriptions(ctx context.Context, p *peerEntry, cli *Client) {
	p.mu.RLock()
	recID := p.record.ID
	p.mu.RUnlock()

	h.mu.RLock()
	var sids []string
	for key := range h.remoteSubs {
		if key.nodeID == recID {
			sids = append(sids, key.sessionID)
		}
	}
	h.mu.RUnlock()
	for _, sid := range sids {
		aCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		_, _, _ = cli.CallNodeForwarded(aCtx, "", "agent.session.attach", map[string]any{
			"session_id": sid,
			"hydrate":    false,
		})
		cancel()
	}
}

// resolveDirectPeer returns the direct peer entry matching targetNodeID (by record ID or HostID).
func (h *peerHub) resolveDirectPeer(targetNodeID string) *peerEntry {
	want := strings.TrimSpace(targetNodeID)
	if want == "" || want == "self" || want == "local" || want == h.server.hostID {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if direct, ok := h.peers[want]; ok {
		return direct
	}
	for _, p := range h.peers {
		p.mu.RLock()
		hid := p.hostID
		p.mu.RUnlock()
		if hid != "" && strings.EqualFold(hid, want) {
			return p
		}
	}
	return nil
}

// IsLocalNodeID reports whether nodeID targets this Server itself.
func (s *Server) IsLocalNodeID(nodeID string) bool {
	n := strings.TrimSpace(nodeID)
	return n == "" || n == "self" || n == "local" || n == s.hostID
}

func isPrincipalLocalOnlyMethod(method string) bool {
	m := strings.TrimSpace(method)
	if m == "server.stop" || m == "management.pairing.mint" {
		return true
	}
	if strings.HasPrefix(m, "creation.") {
		switch m {
		case "creation.status", "creation.versions.list", "creation.patches.list", "creation.diff":
			return false
		default:
			return true
		}
	}
	return false
}

// RouteRequest forwards a single-hop cross-node RPC to a direct peer with
// strict Forwarded loop rejection and PrincipalLocal method blocking.
func (h *peerHub) RouteRequest(ctx context.Context, cc *controlConn, req RequestMessage) (json.RawMessage, *APIError) {
	if h == nil || h.server == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "peer hub unavailable")
	}
	if req.Forwarded {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "forwarded mesh request cannot be forwarded again")
	}
	if isPrincipalLocalOnlyMethod(req.Method) {
		return nil, NewAPIError(ErrCodeRefused, 403, fmt.Sprintf("method %q requires a direct local unix connection", req.Method))
	}
	peer := h.resolveDirectPeer(req.NodeID)
	if peer == nil {
		return nil, NewAPIError(ErrCodeNotFound, 404, fmt.Sprintf("mesh node %q not found", req.NodeID))
	}
	peer.mu.RLock()
	cli := peer.client
	online := peer.online
	targetCanonicalID := peer.record.ID
	peer.mu.RUnlock()
	if !online || cli == nil {
		return nil, NewAPIError(ErrCodeClientUnavailable, 503, fmt.Sprintf("mesh node %q is offline", req.NodeID))
	}

	switch req.Method {
	case "agent.session.attach", "agent.session.refresh":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(req.Payload, &in) == nil && strings.TrimSpace(in.SessionID) != "" {
			h.trackRemoteAttach(cc, targetCanonicalID, strings.TrimSpace(in.SessionID))
		}
	case "agent.session.detach":
		var in struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(req.Payload, &in) == nil && strings.TrimSpace(in.SessionID) != "" {
			if !h.trackRemoteDetach(cc, targetCanonicalID, strings.TrimSpace(in.SessionID)) {
				return json.RawMessage(`{"detached":true}`), nil
			}
		}
	}

	raw, _, err := cli.CallNodeForwarded(ctx, "", req.Method, req.Payload)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		return nil, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
	}
	if req.Method == "agent.session.create" && cc != nil {
		var created struct {
			Session struct {
				ID string `json:"id"`
			} `json:"session"`
		}
		if json.Unmarshal(raw, &created) == nil && strings.TrimSpace(created.Session.ID) != "" {
			h.trackRemoteAttach(cc, targetCanonicalID, strings.TrimSpace(created.Session.ID))
		}
	}
	return raw, nil
}

// effectivePrincipalForRequest enforces the two-tier cross-hop privilege boundary:
// any forwarded request executes strictly as PrincipalExternal, never inheriting
// local same-UID peer_credentials on the target host (even over SSH unix forwarding).
func effectivePrincipalForRequest(connPrincipal Principal, req RequestMessage) Principal {
	if !req.Forwarded {
		return connPrincipal
	}
	pairedID := connPrincipal.PairedClientID
	if pairedID == "" {
		pairedID = "mesh:forwarded"
	}
	return Principal{
		Kind:           PrincipalKindExternal,
		Admission:      AdmissionPairedBearer,
		Transport:      "mesh_forward",
		Path:           "mesh_forward",
		Display:        connPrincipal.Display,
		PairedClientID: pairedID,
	}
}

// PeerClient returns the active direct *Client for nodeID.
func (h *peerHub) PeerClient(nodeID string) (*Client, bool) {
	peer := h.resolveDirectPeer(nodeID)
	if peer == nil {
		return nil, false
	}
	peer.mu.RLock()
	cli := peer.client
	online := peer.online
	peer.mu.RUnlock()
	if !online || cli == nil {
		return nil, false
	}
	return cli, true
}

// SubscribePeerSessionEvents registers an internal observer for session events
// received from a direct peer over its live PeerHub connection.
func (h *peerHub) SubscribePeerSessionEvents(nodeID string, handler func(agentsvc.SessionEvent)) func() {
	if h == nil || handler == nil {
		return func() {}
	}
	peer := h.resolveDirectPeer(nodeID)
	key := strings.TrimSpace(nodeID)
	if peer != nil {
		key = peer.record.ID
	}
	if key == "" {
		return func() {}
	}
	h.mu.Lock()
	h.nextObserverID++
	obsID := h.nextObserverID
	if h.sessionObs == nil {
		h.sessionObs = make(map[string]map[uint64]func(agentsvc.SessionEvent))
	}
	if h.sessionObs[key] == nil {
		h.sessionObs[key] = make(map[uint64]func(agentsvc.SessionEvent))
	}
	h.sessionObs[key][obsID] = handler
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		if m := h.sessionObs[key]; m != nil {
			delete(m, obsID)
			if len(m) == 0 {
				delete(h.sessionObs, key)
			}
		}
		h.mu.Unlock()
	}
}

func (h *peerHub) notifySessionObservers(nodeID string, sev agentsvc.SessionEvent) {
	h.mu.RLock()
	m := h.sessionObs[nodeID]
	if len(m) == 0 {
		h.mu.RUnlock()
		return
	}
	cbs := make([]func(agentsvc.SessionEvent), 0, len(m))
	for _, fn := range m {
		cbs = append(cbs, fn)
	}
	h.mu.RUnlock()
	for _, fn := range cbs {
		fn(sev)
	}
}

// FindTranslationBorrowPeer returns an online direct peer advertising a ready
// local translation backend with allow_mesh_borrow=true.
func (h *peerHub) FindTranslationBorrowPeer() (nodeID string, cli *Client, ok bool) {
	if h == nil {
		return "", nil, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, p := range h.peers {
		p.mu.RLock()
		ready := p.online && p.client != nil && p.translateReady && p.allowBorrow
		c := p.client
		id := p.record.ID
		p.mu.RUnlock()
		if ready {
			return id, c, true
		}
	}
	return "", nil, false
}

// MeshNodes builds the unified mesh-wide node list (ingress self + all direct peers),
// including per-channel health statuses and live or offline-cached session indexes.
func (h *peerHub) MeshNodes(includeSelfLocalFlag bool) []MeshNodeSummary {
	if h == nil || h.server == nil {
		return nil
	}
	s := h.server
	nc := s.RedactedNodeConfig()
	var idx agentsvc.IndexSnapshot
	var drafts map[string]agentsvc.ComposerDraft
	if s.agent != nil {
		idx = agentsvc.ProjectIndexForWire(s.agent.Index())
		drafts = s.agent.ListDrafts()
	}
	var terms []termsvc.SessionInfo
	if s.terms != nil {
		terms = s.terms.List()
	}
	var exts []ExtensionStatusInfo
	if s.extMgr != nil {
		exts = s.extMgr.CatalogSnapshot(context.Background()).Extensions
	}
	s.mu.Lock()
	selfLabel := s.currentHostLabelLocked()
	selfCaps := s.nodeCapabilitiesLocked()
	selfCard := s.currentNodeCardLocked()
	s.mu.Unlock()
	if selfLabel == "" {
		selfLabel, _ = os.Hostname()
	}

	selfSummary := MeshNodeSummary{
		ID:              "self",
		HostID:          s.hostID,
		Label:           selfLabel,
		IsIngress:       true,
		IsLocalMachine:  includeSelfLocalFlag,
		Online:          true,
		Direct:          true,
		ActiveRoute:     "ingress",
		Capabilities:    selfCaps,
		NodeCard:        &selfCard,
		TranslateReady:  nc.Translation.Enabled,
		AllowMeshBorrow: nc.Translation.AllowMeshBorrow,
		AgentIndex:      idx,
		Terminals:       terms,
		Drafts:          drafts,
		NodeConfig:      &nc,
		Extensions:      exts,
	}

	seenHostIDs := map[string]bool{}
	if hid := strings.ToLower(strings.TrimSpace(s.hostID)); hid != "" {
		seenHostIDs[hid] = true
	}
	out := []MeshNodeSummary{selfSummary}

	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()

	sort.Slice(peers, func(i, j int) bool { return peers[i].record.ID < peers[j].record.ID })

	for _, p := range peers {
		p.mu.RLock()
		if p.selfLoop {
			p.mu.RUnlock()
			continue
		}
		hidKey := strings.ToLower(strings.TrimSpace(p.hostID))
		if hidKey != "" && seenHostIDs[hidKey] {
			p.mu.RUnlock()
			continue
		}
		label := strings.TrimSpace(p.label)
		if label == "" {
			label = strings.TrimSpace(p.record.Label)
		}
		var cardPtr *NodeCard
		if p.card != nil {
			cp := *p.card
			cardPtr = &cp
		}
		summary := MeshNodeSummary{
			ID:                   p.record.ID,
			HostID:               p.hostID,
			Label:                label,
			Online:               p.online,
			Connecting:           p.connecting,
			Direct:               true,
			ActiveRoute:          p.activeRoute,
			ActiveEndpoint:       p.activeEndpoint,
			IrohPathKind:         p.irohPathKind,
			RTTMs:                p.rttMs,
			DisconnectCount:      p.disconnectCount,
			LastDisconnectReason: p.lastDisconnectReason,
			AuthFailed:           p.authFailed,
			AuthError:       p.authError,
			LastError:       p.lastError,
			ChannelStatuses: slices.Clone(p.channelStatuses),
			Endpoints:       slices.Clone(p.record.Endpoints),
			TLSFingerprint:  p.record.TLSFingerprint,
			IrohRelayURL:    p.record.IrohRelayURL,
			IrohDirectAddrs: slices.Clone(p.record.IrohDirectAddrs),
			Capabilities:    p.capabilities,
			NodeCard:        cardPtr,
			TranslateReady:  p.translateReady,
			AllowMeshBorrow: p.allowBorrow,
			AgentIndex:      p.agentIndex,
			Terminals:       slices.Clone(p.terminals),
			Drafts:          p.drafts,
			NodeConfig:      p.nodeConfig,
			Extensions:      slices.Clone(p.extensions),
		}
		if hidKey != "" {
			seenHostIDs[hidKey] = true
		}
		p.mu.RUnlock()
		out = append(out, summary)
	}
	return out
}

func (h *peerHub) pruneSelfHostRecords(ids []string) {
	if h == nil || h.server == nil || h.server.hosts == nil || len(ids) == 0 {
		return
	}
	var lastList HostsListOutput
	anyChanged := false
	for _, id := range ids {
		removed, listOut, changed, err := h.server.hosts.remove(id, "", true)
		if err == nil && removed && changed {
			lastList = listOut
			anyChanged = true
		}
	}
	if anyChanged {
		h.server.broadcastHostsChanged(lastList)
	}
}

func (h *peerHub) broadcastMeshNodesChanged() {
	if h == nil || h.server == nil {
		return
	}
	remoteNodes := h.MeshNodes(false)
	localNodes := slices.Clone(remoteNodes)
	if len(localNodes) > 0 && localNodes[0].IsIngress {
		localNodes[0].IsLocalMachine = true
	}
	remoteRaw, _ := json.Marshal(MeshNodesListOutput{
		IngressHostID: h.server.hostID,
		Nodes:         remoteNodes,
	})
	localRaw, _ := json.Marshal(MeshNodesListOutput{
		IngressHostID: h.server.hostID,
		Nodes:         localNodes,
	})
	h.server.mu.Lock()
	for _, cl := range h.server.clients {
		if cl == nil || cl.ActiveConn == nil {
			continue
		}
		if sameUserManagement(cl.Principal) {
			cl.ActiveConn.enqueueEvent("mesh_nodes_changed", localRaw)
		} else {
			cl.ActiveConn.enqueueEvent("mesh_nodes_changed", remoteRaw)
		}
	}
	h.server.mu.Unlock()
}

func nodeCardEqual(a, b *NodeCard) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	na := a.Normalized()
	nb := b.Normalized()
	ra, errA := json.Marshal(na)
	rb, errB := json.Marshal(nb)
	if errA != nil || errB != nil {
		return false
	}
	return string(ra) == string(rb)
}

func (s *Server) tailnetReady() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	ready := strings.EqualFold(strings.TrimSpace(s.network.State), "connected")
	s.mu.Unlock()
	return ready
}

func (s *Server) embeddedTailnetDialFunc() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if s == nil || s.tailnet == nil {
		return nil
	}
	if provider, ok := s.tailnet.(interface {
		EmbeddedDialFunc() func(ctx context.Context, network, addr string) (net.Conn, error)
	}); ok {
		return provider.EmbeddedDialFunc()
	}
	return nil
}
