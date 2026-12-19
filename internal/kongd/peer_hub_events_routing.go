//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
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
	if h.server != nil && h.server.agent != nil && settlesSession(delta) {
		h.server.agent.NotePeerSessionsChanged()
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
			h.notifySessionFollowers(nodeID, sev)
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
				h.notifySessionFollowers(nodeID, sev)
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
		"device_state_changed",
		"usage_settings_changed", "account_rate_limits_updated",
		"agent_scheduled_tasks_changed", "agent_bots_changed", "agent_bot_notice", "agent_bot_device_call", "agent_bot_screen",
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
		changedMs = stopEv.ChangedAtMs
		shouldApply = true
	case "server_presence_changed":
		var presEv kongproto.ServerPresenceEvent
		if json.Unmarshal(ev.Data, &presEv) == nil {
			state = kongproto.NormalizeNodePresenceState(presEv.State)
			reason = presEv.Reason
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
	p.notice = peerPresenceState{}
	if state == kongproto.NodePresenceStopped || state == kongproto.NodePresenceSleeping {
		p.notice = p.presence
		p.lastError = ""
	}
	p.mu.Unlock()
	h.scheduleMeshNodesChanged()
}

func (h *peerHub) handlePeerNodeCardEvent(p *peerEntry, raw json.RawMessage) {
	var card kongproto.NodeCard
	if json.Unmarshal(raw, &card) != nil || card.HostID == "" {
		return
	}
	card = card.Normalized()
	caps := card.Capabilities
	p.mu.Lock()
	p.caps.capabilities = &caps
	cardCopy := card
	p.caps.card = &cardCopy
	if card.Label != "" {
		p.label = card.Label
	}
	p.record.Card = &cardCopy
	p.mu.Unlock()
	// The stored record takes the new card; its roads reach the link
	// registry on the next reconcile.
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
	ctx := context.Background()
	var snap agentproto.IndexSnapshot
	if err := cli.Call(ctx, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &snap); err != nil {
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
	var conns []*clientState
	for caller := range subs {
		conns = append(conns, caller)
	}
	h.mu.RUnlock()
	for _, caller := range conns {
		caller.enqueueNodeEvent(nodeID, evType, raw)
	}
}

func (h *peerHub) trackRemoteAttach(caller *clientState, nodeID, sessionID string) {
	if h == nil || caller == nil || nodeID == "" || sessionID == "" {
		return
	}
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.Lock()
	if h.remoteSubs[key] == nil {
		h.remoteSubs[key] = make(map[*clientState]struct{})
	}
	h.remoteSubs[key][caller] = struct{}{}
	if h.clientRemoteSub[caller] == nil {
		h.clientRemoteSub[caller] = make(map[peerRemoteAttachKey]struct{})
	}
	h.clientRemoteSub[caller][key] = struct{}{}
	h.mu.Unlock()
}

// handOverRemoteSubs lists, for a planned restart, the remote sessions each
// client follows and the last event of each passed on.
func (h *peerHub) handOverRemoteSubs() map[*clientState][]handedRemoteSession {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[*clientState][]handedRemoteSession, len(h.clientRemoteSub))
	for caller, keys := range h.clientRemoteSub {
		for key := range keys {
			out[caller] = append(out[caller], handedRemoteSession{
				Node: key.nodeID, Session: key.sessionID, LastSeq: h.remoteSubLastSeq[key],
			})
		}
	}
	return out
}

// restoreRemoteSubs takes back a handed-over client's remote sessions; the
// hub attaches them again on each peer, after their last event when the
// peer is still the same process.
func (h *peerHub) restoreRemoteSubs(caller *clientState, subs []handedRemoteSession) {
	for _, sub := range subs {
		h.trackRemoteAttach(caller, sub.Node, sub.Session)
		h.recordRemoteSubSeq(sub.Node, sub.Session, sub.LastSeq)
	}
}

func (h *peerHub) trackRemoteDetach(caller *clientState, nodeID, sessionID string) bool {
	if h == nil || caller == nil || nodeID == "" || sessionID == "" {
		return false
	}
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.Lock()
	defer h.mu.Unlock()
	if set := h.remoteSubs[key]; set != nil {
		delete(set, caller)
		if len(set) == 0 {
			delete(h.remoteSubs, key)
		}
	}
	if set := h.clientRemoteSub[caller]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(h.clientRemoteSub, caller)
		}
	}
	return len(h.remoteSubs[key]) == 0
}

func (h *peerHub) DetachAllForClient(caller *clientState) {
	if h == nil || caller == nil {
		return
	}
	h.mu.Lock()
	keys := h.clientRemoteSub[caller]
	delete(h.clientRemoteSub, caller)
	var orphaned []peerRemoteAttachKey
	for key := range keys {
		if set := h.remoteSubs[key]; set != nil {
			delete(set, caller)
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
			ctx := context.Background()
			_ = c.CallForwarded(ctx, "agent.session.detach", map[string]string{"session_id": sid}, nil)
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
	if m == "server.stop" {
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

// ForwardRequest passes one request of this server's client to a direct
// peer and the peer's reply straight back. The caller's remaining budget and
// cancel travel with it, flow control passes through, and nothing is queued
// here. A forwarded request is never forwarded again, and methods that need
// a local caller never leave this server.
func (h *peerHub) ForwardRequest(ctx context.Context, w http.ResponseWriter, caller *clientState, req rpcRequest) {
	if h == nil || h.server == nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "peer hub unavailable"))
		return
	}
	if req.Forwarded {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "forwarded mesh request cannot be forwarded again"))
		return
	}
	if isPrincipalLocalOnlyMethod(req.Method) {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, fmt.Sprintf("method %q requires a direct local unix connection", req.Method)))
		return
	}
	peer := h.resolveDirectPeer(req.NodeID)
	if peer == nil {
		writeAPIError(w, h.server.unknownPeerError(req.NodeID))
		return
	}
	peer.mu.RLock()
	cli := peer.client
	online := peer.online
	targetCanonicalID := peer.record.ID
	refused := peer.refused
	name := firstNonEmptyTrimmed(peer.record.Label, peer.label, req.NodeID)
	targetRemoved := h.server.removedFromDevices(peer.record)
	peer.mu.RUnlock()
	if !online || cli == nil {
		writeAPIError(w, peerUnreachableError(h.server.devicesList().selfRemoved(), targetRemoved, refused, name))
		return
	}

	switch req.Method {
	case "agent.session.attach", "agent.session.refresh":
		if sid := payloadSessionID(req.Payload); sid != "" {
			h.trackRemoteAttach(caller, targetCanonicalID, sid)
		}
	case "agent.session.detach":
		if sid := payloadSessionID(req.Payload); sid != "" {
			if !h.trackRemoteDetach(caller, targetCanonicalID, sid) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"detached":true}`))
				return
			}
		}
	}

	omitIndex := caller.supportsFeature(kongproto.FeatureAgentIndexDelta) && caller.supportsFeature(kongproto.FeatureOmitMutationIndex)
	reply, err := cli.Forward(ctx, req.Method, req.Payload, omitIndex, req.IdempotencyKey, req.AcceptZstd)
	if err != nil {
		apiErr, ok := kongproto.AsAPIError(err)
		if !ok {
			apiErr = kongproto.ErrLinkLost(err.Error())
		}
		writeAPIError(w, apiErr)
		return
	}
	defer reply.Body.Close()
	for k, v := range reply.Header {
		w.Header()[k] = v
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	if req.Method == "agent.session.create" && caller != nil && reply.Status == http.StatusOK {
		raw, rErr := io.ReadAll(io.LimitReader(reply.Body, kongproto.MaxRequestBytes))
		if rErr != nil {
			writeAPIError(w, kongproto.ErrLinkLost(rErr.Error()))
			return
		}
		var created struct {
			Session struct {
				ID string `json:"id"`
			} `json:"session"`
		}
		// The reply passes on as the peer sent it; only the session ID is
		// read here.
		plain, _ := kongrpc.DecodeReply(reply.Header, raw)
		if json.Unmarshal(plain, &created) == nil && strings.TrimSpace(created.Session.ID) != "" {
			h.trackRemoteAttach(caller, targetCanonicalID, strings.TrimSpace(created.Session.ID))
		}
		w.WriteHeader(reply.Status)
		_, _ = w.Write(raw)
		return
	}
	w.WriteHeader(reply.Status)
	if _, err := io.Copy(flushWriter{w}, reply.Body); err != nil {
		// A reply cut short, by a stall or a lost link on either side, must
		// not end as if it were complete.
		panic(http.ErrAbortHandler)
	}
}

// flushWriter passes each chunk of a joined reply on at once.
type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}

func payloadSessionID(payload json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(payload, &in) != nil {
		return ""
	}
	return strings.TrimSpace(in.SessionID)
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

// PeerLink returns the link to the direct peer nodeID names, or nil.
func (h *peerHub) PeerLink(nodeID string) meshconn.Link {
	if h == nil {
		return nil
	}
	peer := h.resolveDirectPeer(nodeID)
	if peer == nil {
		return nil
	}
	peer.mu.RLock()
	defer peer.mu.RUnlock()
	return peer.link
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

// peerSessionFollower is this server's own interest in one session of a peer:
// the session an agent runs in there for a session here.
type peerSessionFollower struct {
	sessionID string
	onEvent   func(agentproto.SessionEvent)
	onBack    func(turnID string, caughtUp bool)
}

// FollowPeerSession passes the events of one session on nodeID to onEvent until
// the returned func is called. The hub attaches the session again whenever the
// peer is back, and then calls onBack with the turn that runs there, empty for
// none, and whether every event sent in between follows.
func (h *peerHub) FollowPeerSession(nodeID, sessionID string, onEvent func(agentproto.SessionEvent), onBack func(turnID string, caughtUp bool)) func() {
	key := strings.TrimSpace(nodeID)
	if peer := h.resolveDirectPeer(nodeID); peer != nil {
		key = peer.record.ID
	}
	f := &peerSessionFollower{sessionID: strings.TrimSpace(sessionID), onEvent: onEvent, onBack: onBack}
	h.mu.Lock()
	h.nextObserverID++
	id := h.nextObserverID
	if h.followers[key] == nil {
		h.followers[key] = make(map[uint64]*peerSessionFollower)
	}
	h.followers[key][id] = f
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.followers[key], id)
		if len(h.followers[key]) == 0 {
			delete(h.followers, key)
		}
		h.mu.Unlock()
	}
}

// sessionFollowers returns the followers of one session, or of every session
// on nodeID when sessionID is empty.
func (h *peerHub) sessionFollowers(nodeID, sessionID string) []*peerSessionFollower {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []*peerSessionFollower
	for _, f := range h.followers[nodeID] {
		if sessionID == "" || f.sessionID == sessionID {
			out = append(out, f)
		}
	}
	return out
}

func (h *peerHub) notifySessionFollowers(nodeID string, sev agentproto.SessionEvent) {
	for _, f := range h.sessionFollowers(nodeID, sev.SessionID) {
		f.onEvent(sev)
	}
}

// reattachFollowedSession picks one followed session up on a new connection.
func (h *peerHub) reattachFollowedSession(ctx context.Context, cli *kongrpc.Client, f *peerSessionFollower, afterSeq uint64) {
	params := map[string]any{"session_id": f.sessionID, "hydrate": false}
	if afterSeq > 0 {
		params["after_seq"] = afterSeq
		params["batch_replay"] = true
	}
	var res agentproto.HydrateResult
	if err := cli.CallForwarded(ctx, "agent.session.attach", params, &res); err != nil {
		if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeNotFound {
			// The connection went away again; the next one asks anew.
			return
		}
		res = agentproto.HydrateResult{}
	}
	f.onBack(res.ActiveTurnID, res.Replayed)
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
// duplicating the ingress server's own heavy AgentIndex/Terminals/Drafts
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
		selfLimits = s.cachedAccountLimits()
	}
	selfCaps := s.nodeCapabilities()
	s.mu.Lock()
	selfLabel := s.currentHostLabelLocked()
	selfCard := s.nodeCardLocked(*selfCaps)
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
		linkState, linkPath, rtt, linkLoss := p.linkSnapshotLocked()
		summary := kongrpc.MeshNodeSummary{
			ID:                   p.record.ID,
			HostID:               p.hostID,
			InstanceID:           p.idx.lastInstanceID,
			Label:                label,
			Online:               p.online,
			Connecting:           p.connecting,
			Direct:               true,
			LinkState:            linkState,
			LinkPath:             linkPath,
			LinkLossPermille:     linkLoss,
			RTTMs:                rtt,
			DisconnectCount:      p.disconnectCount,
			LastDisconnectReason: p.lastDisconnectReason,
			PresenceState:        p.presence.state,
			PresenceReason:       p.presence.reason,
			LastSeenAtMs:         p.presence.lastSeenMs,
			Dormant:              p.presence.dormant,
			Refused:              p.refused,
			LastError:            p.lastError,
			Endpoints:            slices.Clone(p.record.Endpoints),
			IrohRelayURLs:        slices.Clone(p.record.IrohRelayURLs),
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
		removed, listOut, changed, err := h.server.transports.hosts.remove(id, "")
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

// peerUnreachableError says why a device cannot be reached: this device was
// removed, that device was removed, it turned this device away, or it is
// offline.
func peerUnreachableError(selfRemoved, targetRemoved, refused bool, name string) *kongproto.APIError {
	switch {
	case selfRemoved:
		return kongproto.NewAPIError(kongproto.ErrCodeNotInDevices, 403,
			"This device was removed from your devices. Add it again on one of them, or join one: kong devices join <device or link>.")
	case targetRemoved:
		return removedDeviceError(name)
	case refused:
		return kongproto.NewAPIError(kongproto.ErrCodeNotInDevices, 403, fmt.Sprintf("%s doesn't let this device in: it isn't one of its devices.", name))
	}
	return kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("%s is offline.", name))
}

// removedDeviceError says a device this one still keeps a record for was
// removed from the user's devices, so nothing is sent to it.
func removedDeviceError(name string) *kongproto.APIError {
	return kongproto.NewAPIError(kongproto.ErrCodeNotInDevices, 403, fmt.Sprintf("%s was removed from your devices. Add it again with Add Device.", name))
}

// unknownPeerError says why a request names no device this one reaches:
// the device was removed from the user's devices, or none goes by id.
func (s *Server) unknownPeerError(id string) *kongproto.APIError {
	if s.transports.hosts != nil {
		if listed, err := s.transports.hosts.list(); err == nil {
			for _, rec := range listed.Hosts {
				if (rec.ID == id || strings.EqualFold(rec.HostID, id)) && s.removedFromDevices(rec) {
					return removedDeviceError(firstNonEmptyTrimmed(pathfmt.DisplayHostLabel(rec.Label), id))
				}
			}
		}
	}
	return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("No device %q among your devices.", id))
}

// removedFromDevices reports whether the device a host record reaches was
// removed from the user's devices.
func (s *Server) removedFromDevices(rec kongproto.HostRecord) bool {
	key := kongproto.NodeCardFromHostRecord(rec).DeviceKey()
	if key == "" {
		return false
	}
	list := s.devicesList()
	return list.known(key) && !list.listed(key)
}
