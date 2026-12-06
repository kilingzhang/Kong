//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// handlePeerAgentIndexDelta applies one peer agent_index_delta event, resetting
// the relay delta ring on same-revision runtime projections and returning true
// when an asynchronous full resync was started.
func (h *peerHub) handlePeerAgentIndexDelta(p *peerEntry, data json.RawMessage) bool {
	var delta agentproto.IndexDelta
	if json.Unmarshal(data, &delta) != nil {
		return false
	}
	var resyncCli *kongrpc.Client
	var appliedDelta bool
	p.mu.Lock()
	if p.idx.hasIndex {
		if applied, ok := agentproto.ApplyIndexDelta(p.idx.agentIndex, delta); ok {
			p.idx.agentIndex = applied
			if delta.Revision <= p.idx.deltaRing.latestRev && agentproto.IndexDeltaHasChanges(delta) {
				p.idx.deltaRing.reset(0)
			} else {
				p.idx.deltaRing.record(delta)
			}
			appliedDelta = true
		} else if !p.idx.resyncingIndex {
			p.idx.resyncingIndex = true
			resyncCli = p.client
		}
	} else if !p.idx.resyncingIndex {
		p.idx.resyncingIndex = true
		resyncCli = p.client
	}
	p.mu.Unlock()
	if appliedDelta {
		h.schedulePeerIndexCacheSave(p)
	}
	if resyncCli != nil {
		go h.resyncPeerAgentIndex(p, resyncCli)
		return true
	}
	return false
}

func (h *peerHub) handlePeerEvent(p *peerEntry, ev kongrpc.SequencedEvent) {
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
		var snap agentproto.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			p.mu.Lock()
			p.idx.agentIndex = snap
			p.idx.hasIndex = true
			p.idx.deltaRing.reset(snap.Revision)
			p.mu.Unlock()
			h.schedulePeerIndexCacheSave(p)
		}
	case "agent_index_delta":
		if h.handlePeerAgentIndexDelta(p, ev.Data) {
			return
		}
	case "terminal_index_changed":
		var msg struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &msg) == nil {
			p.mu.Lock()
			p.terminals = msg.Terminals
			p.mu.Unlock()
		}
	case "draft_changed":
		var dev agentproto.DraftEvent
		if json.Unmarshal(ev.Data, &dev) == nil {
			p.mu.Lock()
			if p.drafts == nil {
				p.drafts = make(map[string]agentproto.ComposerDraft)
			}
			if dev.Action == "delete" {
				delete(p.drafts, dev.Key)
			} else if dev.Draft != nil {
				p.drafts[dev.Key] = *dev.Draft
			}
			p.mu.Unlock()
		}
	case "node_config_changed":
		var nc kongproto.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			res := kongproto.ResolveTranslationBackend(nc)
			p.mu.Lock()
			p.nodeConfig = &nc
			p.caps.translateReady = res.Enabled
			p.caps.allowBorrow = res.AllowMeshBorrow
			p.mu.Unlock()
		}
	case "extensions_changed":
		var snap kongrpc.PluginCatalogOutput
		if json.Unmarshal(ev.Data, &snap) == nil {
			p.mu.Lock()
			p.extensions = slices.Clone(snap.Extensions)
			p.mu.Unlock()
		}
	case "account_rate_limits_updated":
		var lim kongproto.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil && lim.Driver != "" {
			p.mu.Lock()
			p.accountLimits, _ = kongproto.UpsertProviderAccountLimit(p.accountLimits, lim)
			p.mu.Unlock()
		}
	case "mesh_nodes_changed":
		return
	case "mesh_profile_changed":
		var mp kongproto.MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			if merged, changed, err := h.server.MergeIncomingMeshProfile(mp); err == nil && changed {
				h.BroadcastMeshProfileExcept(merged, nodeID, 1)
			}
		}
		return
	case "server_stopping", "server_presence_changed":
		h.handlePeerPresenceEvent(p, ev)
		return
	case "node_card_changed":
		h.handlePeerNodeCardEvent(p, ev.Data)
		return
	}

	// Route session-scoped events only to subscribed clients; broadcast global node events to all clients.
	switch ev.Type {
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil && sev.SessionID != "" {
			h.recordRemoteSubSeq(nodeID, sev.SessionID, sev.Seq)
			h.notifySessionObservers(nodeID, sev)
			h.forwardRemoteSessionEvent(nodeID, sev.SessionID, ev.Type, ev.Data)
			return
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil && len(batch) > 0 {
			bySession := make(map[string][]agentproto.SessionEvent, 1)
			var order []string
			for _, sev := range batch {
				if sev.SessionID == "" {
					continue
				}
				h.recordRemoteSubSeq(nodeID, sev.SessionID, sev.Seq)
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
		"network_changed", "pairing_changed", "paired_client_changed", "paired_device_connections_changed",
		"provider_binary_changed", "provider_status_changed", "kong_cli_changed":
		h.server.mu.Lock()
		h.server.broadcastNodeEventRawLocked(nodeID, ev.Type, ev.Data)
		h.server.mu.Unlock()
	}
}

func (h *peerHub) handlePeerPresenceEvent(p *peerEntry, ev kongrpc.SequencedEvent) {
	var (
		state       kongproto.NodePresenceState
		reason      string
		epoch       string
		changedMs   int64
		shouldApply bool
	)
	switch ev.Type {
	case "server_stopping":
		var stopEv kongproto.ServerStoppingEvent
		_ = json.Unmarshal(ev.Data, &stopEv)
		state = kongproto.NormalizeNodePresenceState(stopEv.State)
		if state == "" {
			if strings.EqualFold(strings.TrimSpace(stopEv.Reason), kongproto.StopReasonRestarting) {
				state = kongproto.NodePresenceRestarting
			} else {
				state = kongproto.NodePresenceStopped
			}
		}
		reason = stopEv.Reason
		epoch = stopEv.Epoch
		changedMs = stopEv.ChangedAtMs
		shouldApply = true
	case "server_presence_changed":
		var presEv kongproto.ServerPresenceEvent
		if json.Unmarshal(ev.Data, &presEv) == nil {
			state = kongproto.NormalizeNodePresenceState(presEv.State)
			reason = presEv.Reason
			epoch = presEv.Epoch
			changedMs = presEv.ChangedAtMs
			shouldApply = state != ""
		}
	}
	if !shouldApply {
		return
	}
	if changedMs == 0 {
		changedMs = time.Now().UnixMilli()
	}
	p.mu.Lock()
	p.presence = peerPresenceState{
		state:      state,
		reason:     strings.TrimSpace(reason),
		lastSeenMs: changedMs,
		dormant:    kongproto.IsDormantPresenceState(state),
	}
	if state == kongproto.NodePresenceStopped || state == kongproto.NodePresenceSleeping {
		p.lastError = ""
	}
	conn := p.connector
	p.mu.Unlock()
	if conn != nil {
		conn.NotifyRemotePresence(state, reason, epoch, changedMs)
	}
	h.scheduleMeshNodesChanged()
}

func (h *peerHub) handlePeerNodeCardEvent(p *peerEntry, raw json.RawMessage) {
	var card kongproto.NodeCard
	if json.Unmarshal(raw, &card) != nil || card.HostID == "" {
		return
	}
	card = card.Normalized()
	caps := card.Capabilities
	var conn *meshconn.HostConnector[*peerConnectedSession]
	var updatedRec kongproto.HostRecord
	p.mu.Lock()
	p.caps.capabilities = &caps
	cardCopy := card
	p.caps.card = &cardCopy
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
	if h.server.transports.hosts != nil {
		if changed, listOut := h.server.transports.hosts.applyNodeCard(card); changed {
			h.server.broadcastHostsChanged(listOut)
		}
	}
	h.broadcastMeshNodesChanged()
}

func (h *peerHub) resyncPeerAgentIndex(p *peerEntry, cli *kongrpc.Client) {
	if p != nil {
		defer func() {
			p.mu.Lock()
			p.idx.resyncingIndex = false
			p.mu.Unlock()
		}()
	}
	if h == nil || h.server == nil || p == nil || cli == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	var snap agentproto.IndexSnapshot
	if _, err := cli.Call(ctx, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &snap); err != nil {
		return
	}
	p.mu.Lock()
	if p.client != cli {
		p.mu.Unlock()
		return
	}
	p.idx.agentIndex = snap
	p.idx.hasIndex = true
	p.idx.deltaRing.reset(snap.Revision)
	nodeID := p.record.ID
	p.mu.Unlock()
	h.schedulePeerIndexCacheSave(p)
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
		go func(c *kongrpc.Client, sid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _, _ = c.CallNodeForwarded(ctx, "", "agent.session.detach", map[string]string{"session_id": sid})
		}(cli, key.sessionID)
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
func (h *peerHub) RouteRequest(ctx context.Context, cc *controlConn, req kongproto.RequestMessage) (json.RawMessage, *kongproto.APIError) {
	if h == nil || h.server == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "peer hub unavailable")
	}
	if req.Forwarded {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "forwarded mesh request cannot be forwarded again")
	}
	if isPrincipalLocalOnlyMethod(req.Method) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, fmt.Sprintf("method %q requires a direct local unix connection", req.Method))
	}
	peer := h.resolveDirectPeer(req.NodeID)
	if peer == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("mesh node %q not found", req.NodeID))
	}
	peer.mu.RLock()
	cli := peer.client
	online := peer.online
	targetCanonicalID := peer.record.ID
	peer.mu.RUnlock()
	if !online || cli == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("mesh node %q is offline", req.NodeID))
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

	omitIndex := cc != nil && cc.supportsFeature(kongproto.FeatureAgentIndexDelta) && cc.supportsFeature(kongproto.FeatureOmitMutationIndex)
	raw, _, err := cli.CallNodeForwardedWithOmitIndex(ctx, "", req.Method, req.Payload, omitIndex)
	if err != nil {
		var apiErr *kongproto.APIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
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
func effectivePrincipalForRequest(connPrincipal kongproto.Principal, req kongproto.RequestMessage) kongproto.Principal {
	if !req.Forwarded {
		return connPrincipal
	}
	pairedID := connPrincipal.PairedClientID
	if pairedID == "" {
		pairedID = "mesh:forwarded"
	}
	return kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		Transport:      "mesh_forward",
		Path:           "mesh_forward",
		Display:        connPrincipal.Display,
		PairedClientID: pairedID,
	}
}

// PeerClient returns the active direct *Client for nodeID.
func (h *peerHub) PeerClient(nodeID string) (*kongrpc.Client, bool) {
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

// PeerProxyTransport returns the active direct *Client and its pooled proxy *http.Transport for nodeID.
func (h *peerHub) PeerProxyTransport(nodeID string) (*kongrpc.Client, *http.Transport, bool) {
	peer := h.resolveDirectPeer(nodeID)
	if peer == nil {
		return nil, nil, false
	}
	peer.mu.RLock()
	cli := peer.client
	online := peer.online
	peer.mu.RUnlock()
	if !online || cli == nil {
		return nil, nil, false
	}
	return cli, peer.proxyTransport.Get(cli, 8, 32), true
}

// SubscribePeerSessionEvents registers an internal observer for session events
// received from a direct peer over its live PeerHub connection.
func (h *peerHub) SubscribePeerSessionEvents(nodeID string, handler func(agentproto.SessionEvent)) func() {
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
		h.sessionObs = make(map[string]map[uint64]func(agentproto.SessionEvent))
	}
	if h.sessionObs[key] == nil {
		h.sessionObs[key] = make(map[uint64]func(agentproto.SessionEvent))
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

func (h *peerHub) notifySessionObservers(nodeID string, sev agentproto.SessionEvent) {
	h.mu.RLock()
	m := h.sessionObs[nodeID]
	if len(m) == 0 {
		h.mu.RUnlock()
		return
	}
	cbs := make([]func(agentproto.SessionEvent), 0, len(m))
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
func (h *peerHub) FindTranslationBorrowPeer() (nodeID string, cli *kongrpc.Client, ok bool) {
	if h == nil {
		return "", nil, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, p := range h.peers {
		p.mu.RLock()
		ready := p.online && p.client != nil && p.caps.translateReady && p.caps.allowBorrow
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
func (h *peerHub) MeshNodes(includeSelfLocalFlag bool) []kongrpc.MeshNodeSummary {
	return h.meshNodesSnapshot(includeSelfLocalFlag, true, true, nil, false)
}

// MeshNodesForBootstrap returns the mesh summary for server.bootstrap without
// duplicating the ingress server's own heavy AgentIndex/Terminals/Drafts/Extensions
// (which BootstrapOutput already carries at top level) and honoring KnownPeerRevisions
// so unchanged or slightly-behind peers send 0 bytes or compact deltas.
func (h *peerHub) MeshNodesForBootstrap(includeSelfLocalFlag bool, knownPeers map[string]kongproto.PeerIndexCursor, omitArchived bool) []kongrpc.MeshNodeSummary {
	return h.meshNodesSnapshot(includeSelfLocalFlag, true, false, knownPeers, omitArchived)
}

func (h *peerHub) meshNodesSnapshot(includeSelfLocalFlag, includeHeavyData, includeSelfHeavy bool, knownPeers map[string]kongproto.PeerIndexCursor, omitArchived bool) []kongrpc.MeshNodeSummary {
	if h == nil || h.server == nil {
		return nil
	}
	s := h.server
	nc := s.RedactedNodeConfig()
	var idx agentproto.IndexSnapshot
	var drafts map[string]agentproto.ComposerDraft
	var terms []kongproto.SessionInfo
	var exts []kongrpc.ExtensionStatusInfo
	var selfLimits []kongproto.ProviderAccountLimits
	if includeHeavyData && includeSelfHeavy {
		if s.agent != nil {
			idx = agentproto.ProjectIndexForWire(s.agent.Index())
			drafts = s.agent.ListDrafts()
			if drafts == nil {
				drafts = make(map[string]agentproto.ComposerDraft)
			}
		}
		if s.terms != nil {
			terms = s.terms.List()
		}
		if s.extMgr != nil {
			exts = s.extMgr.CatalogSnapshot(context.Background()).Extensions
		}
		selfLimits = s.cachedAccountLimits()
	}
	s.mu.Lock()
	selfLabel := s.currentHostLabelLocked()
	selfCaps := s.nodeCapabilitiesLocked()
	selfCard := s.currentNodeCardLocked()
	s.mu.Unlock()
	if selfLabel == "" {
		selfLabel, _ = os.Hostname()
	}
	selfLabel = pathfmt.DisplayHostLabel(selfLabel)

	selfSummary := kongrpc.MeshNodeSummary{
		ID:              "self",
		HostID:          s.hostID,
		InstanceID:      s.instanceID,
		Label:           selfLabel,
		IsIngress:       true,
		IsLocalMachine:  includeSelfLocalFlag,
		Online:          true,
		Direct:          true,
		ActiveRoute:     "ingress",
		PresenceState:   selfCard.Presence.State,
		PresenceReason:  selfCard.Presence.Reason,
		LastSeenAtMs:    max(selfCard.Presence.HeartbeatAtMs, selfCard.UpdatedAtMs),
		Capabilities:    selfCaps,
		NodeCard:        &selfCard,
		TranslateReady:  kongproto.ResolveTranslationBackend(nc).Enabled,
		AllowMeshBorrow: kongproto.ResolveTranslationBackend(nc).AllowMeshBorrow,
		AgentIndex:      idx,
		Terminals:       terms,
		Drafts:          drafts,
		NodeConfig:      &nc,
		Extensions:      exts,
		AccountLimits:   selfLimits,
	}

	seenHostIDs := map[string]bool{}
	if hid := strings.ToLower(strings.TrimSpace(s.hostID)); hid != "" {
		seenHostIDs[hid] = true
	}
	out := []kongrpc.MeshNodeSummary{selfSummary}

	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()

	sort.Slice(peers, func(i, j int) bool { return peers[i].record.ID < peers[j].record.ID })

	for _, p := range peers {
		p.mu.RLock()
		if p.caps.selfLoop {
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
		var cardPtr *kongproto.NodeCard
		if p.caps.card != nil {
			cp := *p.caps.card
			cardPtr = &cp
		}
		summary := kongrpc.MeshNodeSummary{
			ID:                   p.record.ID,
			HostID:               p.hostID,
			InstanceID:           p.idx.lastInstanceID,
			Label:                label,
			Online:               p.online,
			Connecting:           p.connecting,
			Direct:               true,
			ActiveRoute:          p.activeRoute,
			ActiveEndpoint:       p.activeEndpoint,
			IrohPathKind:         p.irohPathKind,
			TailscaleRelay:       p.tailscaleRelay,
			TailscaleDirectAddr:  p.tailscaleDirectAddr,
			RTTMs:                p.rttMs,
			DisconnectCount:      p.disconnectCount,
			LastDisconnectReason: p.lastDisconnectReason,
			PresenceState:        p.presence.state,
			PresenceReason:       p.presence.reason,
			LastSeenAtMs:         p.presence.lastSeenMs,
			Dormant:              p.presence.dormant,
			AuthFailed:           p.authFailed,
			AuthError:            p.authError,
			LastError:            p.lastError,
			ChannelStatuses:      slices.Clone(p.channelStatuses),
			Endpoints:            slices.Clone(p.record.Endpoints),
			TLSFingerprint:       p.record.TLSFingerprint,
			IrohRelayURL:         p.record.IrohRelayURL,
			IrohDirectAddrs:      slices.Clone(p.record.IrohDirectAddrs),
			Capabilities:         p.caps.capabilities,
			NodeCard:             cardPtr,
			TranslateReady:       p.caps.translateReady,
			AllowMeshBorrow:      p.caps.allowBorrow,
			NodeConfig:           p.nodeConfig,
		}
		if includeHeavyData {
			p.populateSummaryAgentIndexLocked(&summary, knownPeers, omitArchived)
			summary.Terminals = slices.Clone(p.terminals)
			summary.Drafts = p.drafts
			summary.Extensions = slices.Clone(p.extensions)
			summary.AccountLimits = kongproto.CloneProviderAccountLimits(p.accountLimits)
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
	if h == nil || h.server == nil || h.server.transports.hosts == nil || len(ids) == 0 {
		return
	}
	var lastList kongproto.HostsListOutput
	anyChanged := false
	for _, id := range ids {
		removed, listOut, changed, err := h.server.transports.hosts.remove(id, "", true)
		if err == nil && removed && changed {
			lastList = listOut
			anyChanged = true
		}
	}
	if anyChanged {
		h.server.broadcastHostsChanged(lastList)
	}
}

func nodeCardEqualIgnoringHeartbeat(a, b *kongproto.NodeCard) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	na := a.Normalized()
	nb := b.Normalized()
	na.Presence.HeartbeatAtMs = 0
	nb.Presence.HeartbeatAtMs = 0
	ra, errA := json.Marshal(na)
	rb, errB := json.Marshal(nb)
	if errA != nil || errB != nil {
		return false
	}
	return string(ra) == string(rb)
}

func cardHeartbeatAtMs(c *kongproto.NodeCard) int64 {
	if c == nil {
		return 0
	}
	return c.Presence.HeartbeatAtMs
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
	if s == nil || s.transports.tailnet == nil {
		return nil
	}
	if provider, ok := s.transports.tailnet.(interface {
		EmbeddedDialFunc() func(ctx context.Context, network, addr string) (net.Conn, error)
	}); ok {
		return provider.EmbeddedDialFunc()
	}
	return nil
}
