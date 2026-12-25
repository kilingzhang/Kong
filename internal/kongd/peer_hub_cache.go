//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const (
	peerIndexCacheConfigPrefix = "peer_index_cache:"
	// peerIndexCacheSaveDebounce is how old the stored copy of a peer's
	// index may get. A stop stores the newest one, so only a crash loses
	// changes, and the peer sends those again.
	peerIndexCacheSaveDebounce = 30 * time.Second
)

// peerIndexSyncState is this server's copy of a peer's agent index, as the
// clients that follow the peer through it know it.
type peerIndexSyncState struct {
	log indexLog
	// lastInstanceID is the server process the newest session is with.
	lastInstanceID string
	resyncing      bool
	// unsaved is set while the stored copy is older than the log, and
	// saveTimer until it is written.
	unsaved   bool
	saveTimer *time.Timer
	// order is held from a change of the log until the clients were told, so
	// they hear of changes in the order they happened.
	order sync.Mutex
}

type persistedPeerIndexCache struct {
	HostID string `json:"host_id,omitempty"`
	Label  string `json:"label,omitempty"`
	indexLog
	SavedAtMs int64 `json:"saved_at_ms"`
}

func peerIndexCacheKey(recordID string) string {
	id := strings.TrimSpace(recordID)
	if id == "" {
		return ""
	}
	return peerIndexCacheConfigPrefix + id
}

// takePeerIndex brings the copy of a peer's index up to date with what the
// peer said: its whole index, or what changed since the revision the copy
// has. It tells the clients what is new to them, and fetches what the copy
// misses.
func (h *peerHub) takePeerIndex(p *peerEntry, instance string, reply agentproto.IndexReply) {
	p.idx.order.Lock()
	defer p.idx.order.Unlock()
	p.mu.Lock()
	log := &p.idx.log
	var delta agentproto.IndexDelta
	var news indexNews
	complete := true
	switch {
	case reply.Unchanged:
		log.follow(instance)
	case reply.Delta != nil:
		// Archived sessions pass by the copy: a client asks the peer for
		// them when it shows them.
		delta = *reply.Delta
		kept := delta
		kept.UpsertedArchivedSessions, kept.RemovedArchivedSessionIDs = nil, nil
		news, complete = log.apply(kept, instance)
	default:
		reply.ArchivedSessions = nil
		delta, news = log.take(reply.IndexSnapshot, instance)
	}
	whole := log.whole(true)
	nodeID := p.record.ID
	var fetchFrom *kongrpc.Client
	if !complete && !p.idx.resyncing && p.client != nil {
		p.idx.resyncing = true
		fetchFrom = p.client
	}
	p.mu.Unlock()

	if fetchFrom != nil {
		go func() { _ = h.fetchPeerIndex(context.Background(), p, fetchFrom) }()
	}
	if news == indexStale {
		return
	}
	h.schedulePeerIndexCacheSave(p)
	if h.server.agent != nil && settlesSession(delta) {
		h.server.agent.NotePeerSessionsChanged()
	}
	if news == indexWhole {
		h.sendNodeEvent(nodeID, "agent_index_changed", whole)
	} else if agentproto.IndexDeltaHasChanges(delta) || delta.Revision > max(delta.BaseRevision, delta.BaseMaxRevision) {
		h.sendNodeEvent(nodeID, "agent_index_delta", delta)
	}
}

// sendNodeEvent passes an event of the peer nodeID on to every client.
func (h *peerHub) sendNodeEvent(nodeID, evType string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.server.mu.Lock()
	h.server.broadcastNodeEventRawLocked(nodeID, evType, raw)
	h.server.mu.Unlock()
}

// fetchPeerIndex asks a peer for what the copy of its index misses.
func (h *peerHub) fetchPeerIndex(ctx context.Context, p *peerEntry, cli *kongrpc.Client) error {
	p.mu.RLock()
	in := kongproto.AgentIndexListInput{OmitArchived: true, Known: p.idx.log.cursor()}
	instance := p.idx.lastInstanceID
	p.mu.RUnlock()
	var reply agentproto.IndexReply
	err := cli.Call(ctx, "agent.index.list", in, &reply)
	p.mu.Lock()
	p.idx.resyncing = false
	current := p.client == cli
	p.mu.Unlock()
	if err == nil && current {
		h.takePeerIndex(p, firstNonEmptyTrimmed(reply.InstanceID, instance), reply)
	}
	return err
}

// bootstrapIndexReplies is what a bootstrap says about the index of the server
// that answered it. A server up to 0.2.69-beta.6 sends one delta per change.
func bootstrapIndexReplies(boot kongrpc.BootstrapOutput) []agentproto.IndexReply {
	if len(boot.AgentIndexDeltas) == 0 {
		return []agentproto.IndexReply{{IndexSnapshot: boot.AgentIndex, Unchanged: boot.AgentIndexUnchanged}}
	}
	replies := make([]agentproto.IndexReply, len(boot.AgentIndexDeltas))
	for i := range boot.AgentIndexDeltas {
		replies[i].Delta = &boot.AgentIndexDeltas[i]
	}
	return replies
}

// populateSummaryAgentIndexLocked fills summary's AgentIndex (or compact deltas /
// AgentIndexUnchanged) according to the requesting client's KnownPeerRevisions.
// Caller must hold p.mu.
func (p *peerEntry) populateSummaryAgentIndexLocked(summary *kongrpc.MeshNodeSummary, knownPeers map[string]kongproto.PeerIndexCursor, omitArchived bool) {
	cursor, ok := knownPeers[p.record.ID]
	if !ok && p.hostID != "" {
		cursor = knownPeers[p.hostID]
	}
	delta, ok := p.idx.log.catchUp(cursor, omitArchived)
	switch {
	case !ok:
		summary.AgentIndex = p.idx.log.whole(omitArchived)
	case upToDate(delta):
		summary.AgentIndexUnchanged = true
	default:
		summary.AgentIndexDeltas = []agentproto.IndexDelta{delta}
	}
}

// loadPeerIndexCache restores the copy of a peer's index when the hub starts,
// so a peer that is away shows its last sessions, one that is there only
// sends what changed since, and so does this server to its clients.
func (h *peerHub) loadPeerIndexCache(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	key := peerIndexCacheKey(p.recordID())
	if key == "" {
		return
	}
	var cached persistedPeerIndexCache
	if _, found, err := h.server.db.GetConfigJSON(key, &cached); err != nil || !found || !cached.restored() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.idx.log.has {
		return
	}
	p.idx.log = cached.indexLog
	if p.idx.lastInstanceID == "" {
		p.idx.lastInstanceID = cached.Instance
	}
	if p.hostID == "" {
		p.hostID = strings.TrimSpace(cached.HostID)
	}
	if p.label == "" {
		p.label = strings.TrimSpace(cached.Label)
	}
}

// schedulePeerIndexCacheSave coalesces frequent changes of a peer's index into
// a single write.
func (h *peerHub) schedulePeerIndexCacheSave(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.idx.unsaved = true
	if p.closed || p.idx.saveTimer != nil {
		return
	}
	p.idx.saveTimer = time.AfterFunc(peerIndexCacheSaveDebounce, func() { h.savePeerIndexCache(p) })
}

// savePeerIndexCache stores the copy of a peer's index when it changed since
// it was stored last.
func (h *peerHub) savePeerIndexCache(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	p.mu.Lock()
	p.idx.saveTimer = nil
	key := peerIndexCacheKey(p.record.ID)
	if !p.idx.unsaved || !p.idx.log.has || key == "" {
		p.mu.Unlock()
		return
	}
	p.idx.unsaved = false
	doc := persistedPeerIndexCache{
		HostID:    p.hostID,
		Label:     p.label,
		indexLog:  p.idx.log.copied(),
		SavedAtMs: time.Now().UnixMilli(),
	}
	p.mu.Unlock()
	_ = h.server.db.PutConfigJSON(key, int64(doc.Latest), doc.HostID, doc.SavedAtMs, doc)
}

func (h *peerHub) deletePeerIndexCache(recordID string) {
	if h == nil || h.server == nil || h.server.db == nil {
		return
	}
	if key := peerIndexCacheKey(recordID); key != "" {
		_ = h.server.db.DeleteConfig(key)
	}
}
