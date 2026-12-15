//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const meshNodesBroadcastCoalesceWindow = 60 * time.Millisecond

type meshBroadcastState struct {
	mu            sync.Mutex
	timer         *time.Timer
	stopped       bool
	lastLocalRaw  []byte
	lastRemoteRaw []byte
}

func (b *meshBroadcastState) stop() {
	b.mu.Lock()
	b.stopped = true
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.mu.Unlock()
}

func (b *meshBroadcastState) reset() {
	b.mu.Lock()
	b.stopped = false
	b.lastLocalRaw = nil
	b.lastRemoteRaw = nil
	b.mu.Unlock()
}

// scheduleMeshNodesChanged coalesces bursts of rapid peer state transitions
// (e.g. multiple peers dialing/reconnecting on network change) into a single
// dirty-checked status-only mesh_nodes_changed broadcast.
func (h *peerHub) scheduleMeshNodesChanged() {
	if h == nil || h.server == nil {
		return
	}
	h.broadcast.mu.Lock()
	if h.broadcast.stopped {
		h.broadcast.mu.Unlock()
		return
	}
	if h.broadcast.timer != nil {
		h.broadcast.mu.Unlock()
		return
	}
	h.broadcast.timer = time.AfterFunc(meshNodesBroadcastCoalesceWindow, func() {
		h.broadcast.mu.Lock()
		h.broadcast.timer = nil
		stopped := h.broadcast.stopped
		h.broadcast.mu.Unlock()
		if !stopped {
			h.broadcastMeshNodesChanged()
		}
	})
	h.broadcast.mu.Unlock()
}

// stripRedundantIndexForDeltaConn removes the redundant full "index" snapshot from
// mutation RPC responses when the caller explicitly opted into FeatureOmitMutationIndex
// (or forwarded the opt-in across a mesh hop) alongside FeatureAgentIndexDelta.
func stripRedundantIndexForDeltaConn(caller *clientState, req rpcRequest, raw json.RawMessage) json.RawMessage {
	if caller == nil || !caller.supportsFeature(kongproto.FeatureAgentIndexDelta) || len(raw) < 64 {
		return raw
	}
	if req.Forwarded {
		if !req.OmitIndex {
			return raw
		}
	} else if !caller.supportsFeature(kongproto.FeatureOmitMutationIndex) {
		return raw
	}
	if req.Method == "agent.index.list" || req.Method == "server.bootstrap" {
		return raw
	}
	if !bytes.Contains(raw, []byte(`"index":`)) {
		return raw
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	idxRaw, ok := obj["index"]
	if !ok || (!bytes.Contains(idxRaw, []byte(`"revision":`)) && !bytes.Contains(idxRaw, []byte(`"sessions":`)) && !bytes.Contains(idxRaw, []byte(`"projects":`))) {
		return raw
	}
	delete(obj, "index")
	slim, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return json.RawMessage(slim)
}

func stripMeshNodeHeavyData(nodes []kongrpc.MeshNodeSummary) []kongrpc.MeshNodeSummary {
	out := make([]kongrpc.MeshNodeSummary, len(nodes))
	for i, n := range nodes {
		n.AgentIndex = agentproto.IndexSnapshot{}
		n.Terminals = nil
		n.Drafts = nil
		n.AccountLimits = nil
		out[i] = n
	}
	return out
}

// broadcastMeshNodesChanged pushes a lightweight status-only mesh topology snapshot
// (route, RTT, channel health, capabilities, NodeCard, NodeConfig) to connected UI/CLI
// clients while skipping mesh_peer connections and omitting megabyte-scale AgentIndex
// copies (which already sync via server.bootstrap, targeted OnConnected snapshots, and
// incremental agent_index_delta events).
func (h *peerHub) broadcastMeshNodesChanged() {
	if h == nil || h.server == nil {
		return
	}
	hasLocal := false
	hasRemote := false
	h.server.mu.Lock()
	for _, cl := range h.server.clients {
		if cl == nil || !cl.connected() || isMeshPeerClient(cl) {
			continue
		}
		if sameUserManagement(cl.Principal) {
			hasLocal = true
		} else {
			hasRemote = true
		}
	}
	h.server.mu.Unlock()
	if !hasLocal && !hasRemote {
		return
	}

	remoteNodes := stripMeshNodeHeavyData(h.meshNodesSnapshot(false, false, false, nil, false))
	var remoteRaw, localRaw json.RawMessage
	if hasRemote {
		remoteRaw, _ = json.Marshal(kongrpc.MeshNodesListOutput{
			IngressHostID: h.server.hostID,
			Nodes:         remoteNodes,
		})
	}
	if hasLocal {
		localNodes := slices.Clone(remoteNodes)
		if len(localNodes) > 0 && localNodes[0].IsIngress {
			localNodes[0].IsLocalMachine = true
		}
		localRaw, _ = json.Marshal(kongrpc.MeshNodesListOutput{
			IngressHostID: h.server.hostID,
			Nodes:         localNodes,
		})
	}

	var sendLocal, sendRemote bool
	h.broadcast.mu.Lock()
	if hasLocal && len(localRaw) > 0 && !bytes.Equal(localRaw, h.broadcast.lastLocalRaw) {
		h.broadcast.lastLocalRaw = slices.Clone(localRaw)
		sendLocal = true
	}
	if hasRemote && len(remoteRaw) > 0 && !bytes.Equal(remoteRaw, h.broadcast.lastRemoteRaw) {
		h.broadcast.lastRemoteRaw = slices.Clone(remoteRaw)
		sendRemote = true
	}
	h.broadcast.mu.Unlock()
	if !sendLocal && !sendRemote {
		return
	}

	h.server.mu.Lock()
	for _, cl := range h.server.clients {
		if cl == nil || !cl.connected() || isMeshPeerClient(cl) {
			continue
		}
		if sameUserManagement(cl.Principal) {
			if sendLocal {
				cl.enqueueEvent("mesh_nodes_changed", localRaw)
			}
		} else if sendRemote {
			cl.enqueueEvent("mesh_nodes_changed", remoteRaw)
		}
	}
	h.server.mu.Unlock()
}

// broadcastPeerConnectedSnapshot emits targeted index/terminal updates for a single
// peer that just came online so connected UI clients refresh that peer's sidebar data
// without re-sending every other peer's AgentIndex in mesh_nodes_changed.
func (h *peerHub) broadcastPeerConnectedSnapshot(nodeID string, boot kongrpc.BootstrapOutput) {
	if h == nil || h.server == nil || nodeID == "" {
		return
	}
	hasUI := false
	h.server.mu.Lock()
	for _, cl := range h.server.clients {
		if cl != nil && cl.connected() && !isMeshPeerClient(cl) {
			hasUI = true
			break
		}
	}
	h.server.mu.Unlock()
	if !hasUI {
		return
	}
	switch {
	case boot.AgentIndexUnchanged:
		// Peer index unchanged on reconnect; UI clients keep their cached index.
	case len(boot.AgentIndexDeltas) > 0:
		h.server.mu.Lock()
		for _, d := range boot.AgentIndexDeltas {
			if rawDelta, err := json.Marshal(d); err == nil {
				h.server.broadcastNodeEventRawLocked(nodeID, "agent_index_delta", rawDelta)
			}
		}
		h.server.mu.Unlock()
	case len(boot.AgentIndex.Projects) > 0 || len(boot.AgentIndex.Sessions) > 0 || len(boot.AgentIndex.ArchivedSessions) > 0 || boot.AgentIndex.Revision > 0:
		if rawIdx, err := json.Marshal(boot.AgentIndex); err == nil {
			h.server.mu.Lock()
			h.server.broadcastNodeEventRawLocked(nodeID, "agent_index_changed", rawIdx)
			h.server.mu.Unlock()
		}
	}
	if len(boot.Terminals) > 0 {
		if rawTerms, err := json.Marshal(struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}{Terminals: boot.Terminals}); err == nil {
			h.server.mu.Lock()
			h.server.broadcastNodeEventRawLocked(nodeID, "terminal_index_changed", rawTerms)
			h.server.mu.Unlock()
		}
	}
	h.broadcastPeerAccountLimits(nodeID, boot.AccountLimits)
}

func (h *peerHub) broadcastPeerAccountLimits(nodeID string, limits []kongproto.ProviderAccountLimits) {
	if h == nil || h.server == nil || nodeID == "" || len(limits) == 0 {
		return
	}
	h.server.mu.Lock()
	hasUI := false
	for _, cl := range h.server.clients {
		if cl != nil && cl.connected() && !isMeshPeerClient(cl) {
			hasUI = true
			break
		}
	}
	if !hasUI {
		h.server.mu.Unlock()
		return
	}
	for _, lim := range limits {
		if rawLim, err := json.Marshal(lim); err == nil {
			h.server.broadcastNodeEventRawLocked(nodeID, "account_rate_limits_updated", rawLim)
		}
	}
	h.server.mu.Unlock()
}

func (h *peerHub) broadcastPeerDraftsSnapshot(nodeID string, drafts map[string]agentproto.ComposerDraft) {
	if h == nil || h.server == nil || nodeID == "" {
		return
	}
	hasUI := false
	h.server.mu.Lock()
	for _, cl := range h.server.clients {
		if cl != nil && cl.connected() && !isMeshPeerClient(cl) {
			hasUI = true
			break
		}
	}
	h.server.mu.Unlock()
	if !hasUI {
		return
	}
	if drafts == nil {
		drafts = make(map[string]agentproto.ComposerDraft)
	}
	if rawDrafts, err := json.Marshal(struct {
		Drafts map[string]agentproto.ComposerDraft `json:"drafts"`
	}{Drafts: drafts}); err == nil {
		h.server.mu.Lock()
		h.server.broadcastNodeEventRawLocked(nodeID, "drafts_snapshot", rawDrafts)
		h.server.mu.Unlock()
	}
}

func (h *peerHub) recordRemoteSubSeq(nodeID, sessionID string, seq uint64) {
	if h == nil || nodeID == "" || sessionID == "" || seq == 0 {
		return
	}
	key := peerRemoteAttachKey{nodeID: nodeID, sessionID: sessionID}
	h.mu.Lock()
	if h.remoteSubLastSeq != nil && seq > h.remoteSubLastSeq[key] {
		h.remoteSubLastSeq[key] = seq
	}
	h.mu.Unlock()
}

// reattachPeerSubscriptions re-subscribes active remote sessions on a newly connected
// or route-upgraded peer client. Calls execute concurrently so multiple active
// sessions do not stall OnConnected serially; on route upgrades where UI clients do
// not observe an offline transition, passing after_seq + batch_replay recovers any
// events emitted during the socket swap window.
func (h *peerHub) reattachPeerSubscriptions(ctx context.Context, p *peerEntry, cli *kongrpc.Client, upgraded bool) {
	p.mu.RLock()
	recID := p.record.ID
	p.mu.RUnlock()

	type subTarget struct {
		sid     string
		lastSeq uint64
	}
	h.mu.RLock()
	var targets []subTarget
	for key := range h.remoteSubs {
		if key.nodeID == recID {
			var seq uint64
			if upgraded && h.remoteSubLastSeq != nil {
				seq = h.remoteSubLastSeq[key]
			}
			targets = append(targets, subTarget{sid: key.sessionID, lastSeq: seq})
		}
	}
	h.mu.RUnlock()
	for _, f := range h.sessionFollowers(recID, "") {
		var seq uint64
		if upgraded {
			h.mu.RLock()
			seq = h.remoteSubLastSeq[peerRemoteAttachKey{nodeID: recID, sessionID: f.sessionID}]
			h.mu.RUnlock()
		}
		go h.reattachFollowedSession(ctx, cli, f, seq)
	}
	if len(targets) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, tgt := range targets {
		wg.Add(1)
		go func(t subTarget) {
			defer wg.Done()
			params := map[string]any{
				"session_id": t.sid,
				"hydrate":    false,
			}
			if t.lastSeq > 0 {
				params["after_seq"] = t.lastSeq
				params["batch_replay"] = true
			}
			_ = cli.CallForwarded(ctx, "agent.session.attach", params, nil)
		}(tgt)
	}
	wg.Wait()
}
