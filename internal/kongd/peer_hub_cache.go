//go:build !ios && !android

package kongd

import (
	"kong/internal/agentproto"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const (
	peerIndexCacheConfigPrefix = "peer_index_cache:"
	peerIndexCacheSaveDebounce = 2 * time.Second
)

// peerIndexSyncState groups a peerEntry's cached AgentIndex, delta history ring,
// epoch identity, resync guard, and debounced kong.db persistence timer.
type peerIndexSyncState struct {
	agentIndex     agentproto.IndexSnapshot
	hasIndex       bool
	resyncingIndex bool
	deltaRing      indexDeltaRing
	cacheSaveTimer *time.Timer
	lastInstanceID string
}

type persistedPeerIndexCache struct {
	HostID     string                   `json:"host_id,omitempty"`
	Label      string                   `json:"label,omitempty"`
	InstanceID string                   `json:"instance_id,omitempty"`
	AgentIndex agentproto.IndexSnapshot `json:"agent_index"`
	SavedAtMs  int64                    `json:"saved_at_ms"`
}

func peerIndexCacheKey(recordID string) string {
	id := strings.TrimSpace(recordID)
	if id == "" {
		return ""
	}
	return peerIndexCacheConfigPrefix + id
}

// applyBootstrapIndexLocked reconciles a peer's cached AgentIndex with a freshly
// received server.bootstrap response (unchanged skip, delta catch-up, or full
// snapshot). Caller must hold p.mu.
func (p *peerEntry) applyBootstrapIndexLocked(boot kongrpc.BootstrapOutput) (needsResync bool) {
	if inst := strings.TrimSpace(boot.ServerStatus.InstanceID); inst != "" {
		if p.idx.lastInstanceID != "" && p.idx.lastInstanceID != inst {
			p.idx.deltaRing.reset(0)
		}
		p.idx.lastInstanceID = inst
	}
	switch {
	case boot.AgentIndexUnchanged:
		return false
	case len(boot.AgentIndexDeltas) > 0 && p.idx.hasIndex:
		cur := p.idx.agentIndex
		for _, d := range boot.AgentIndexDeltas {
			next, ok := agentproto.ApplyIndexDelta(cur, d)
			if !ok {
				if !p.idx.resyncingIndex {
					p.idx.resyncingIndex = true
					return true
				}
				return false
			}
			cur = next
		}
		p.idx.agentIndex = cur
		for _, d := range boot.AgentIndexDeltas {
			p.idx.deltaRing.record(d)
		}
		return false
	default:
		p.idx.agentIndex = boot.AgentIndex
		p.idx.hasIndex = true
		p.idx.deltaRing.reset(boot.AgentIndex.Revision)
		return false
	}
}

// populateSummaryAgentIndexLocked fills summary's AgentIndex (or compact deltas /
// AgentIndexUnchanged) according to the requesting client's KnownPeerRevisions.
// Caller must hold p.mu.
func (p *peerEntry) populateSummaryAgentIndexLocked(summary *kongrpc.MeshNodeSummary, knownPeers map[string]kongproto.PeerIndexCursor, omitArchived bool) {
	var cursor kongproto.PeerIndexCursor
	if len(knownPeers) > 0 {
		if c, ok := knownPeers[p.record.ID]; ok {
			cursor = c
		} else if p.hostID != "" {
			if c, ok := knownPeers[p.hostID]; ok {
				cursor = c
			}
		}
	}
	if cursor.Revision > 0 &&
		strings.TrimSpace(cursor.InstanceID) != "" &&
		strings.TrimSpace(cursor.InstanceID) == strings.TrimSpace(p.idx.lastInstanceID) &&
		p.idx.hasIndex {
		deltas, unchanged, ok := p.idx.deltaRing.catchUp(cursor.Revision, p.idx.agentIndex.Revision, omitArchived)
		if unchanged {
			summary.AgentIndexUnchanged = true
			return
		}
		if ok {
			summary.AgentIndexDeltas = deltas
			return
		}
	}
	idxCopy := p.idx.agentIndex
	if omitArchived {
		idxCopy.ArchivedSessions = nil
	}
	summary.AgentIndex = idxCopy
}

// loadPeerIndexCache hydrates a peerEntry's offline/reconnect cache from kong.db
// when peerHub starts after a kongd restart, so offline peers display their last
// sidebar snapshot immediately and online peers dial with KnownInstanceID +
// KnownIndexRevision right away.
func (h *peerHub) loadPeerIndexCache(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	key := peerIndexCacheKey(p.record.ID)
	if key == "" {
		return
	}
	var cached persistedPeerIndexCache
	if _, found, err := h.server.db.GetConfigJSON(key, &cached); err != nil || !found {
		return
	}
	if cached.AgentIndex.Revision == 0 && len(cached.AgentIndex.Projects) == 0 && len(cached.AgentIndex.Sessions) == 0 {
		return
	}
	p.mu.Lock()
	if !p.idx.hasIndex {
		p.idx.agentIndex = cached.AgentIndex
		p.idx.hasIndex = true
		p.idx.deltaRing.reset(cached.AgentIndex.Revision)
		if p.idx.lastInstanceID == "" && strings.TrimSpace(cached.InstanceID) != "" {
			p.idx.lastInstanceID = strings.TrimSpace(cached.InstanceID)
		}
		if p.hostID == "" && strings.TrimSpace(cached.HostID) != "" {
			p.hostID = strings.TrimSpace(cached.HostID)
		}
		if p.label == "" && strings.TrimSpace(cached.Label) != "" {
			p.label = strings.TrimSpace(cached.Label)
		}
	}
	p.mu.Unlock()
}

// schedulePeerIndexCacheSave coalesces frequent peer index delta updates into a
// single debounced write into kong.db.
func (h *peerHub) schedulePeerIndexCacheSave(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	p.mu.Lock()
	if p.closed || !p.idx.hasIndex {
		p.mu.Unlock()
		return
	}
	if p.idx.cacheSaveTimer != nil {
		p.idx.cacheSaveTimer.Reset(peerIndexCacheSaveDebounce)
		p.mu.Unlock()
		return
	}
	p.idx.cacheSaveTimer = time.AfterFunc(peerIndexCacheSaveDebounce, func() {
		h.flushPeerIndexCache(p)
	})
	p.mu.Unlock()
}

func (h *peerHub) flushPeerIndexCache(p *peerEntry) {
	if h == nil || h.server == nil || h.server.db == nil || p == nil {
		return
	}
	p.mu.Lock()
	p.idx.cacheSaveTimer = nil
	if p.closed || !p.idx.hasIndex {
		p.mu.Unlock()
		return
	}
	key := peerIndexCacheKey(p.record.ID)
	snap := agentproto.ProjectIndexForWire(p.idx.agentIndex)
	snap.ArchivedSessions = nil
	doc := persistedPeerIndexCache{
		HostID:     p.hostID,
		Label:      p.label,
		InstanceID: p.idx.lastInstanceID,
		AgentIndex: snap,
		SavedAtMs:  time.Now().UnixMilli(),
	}
	p.mu.Unlock()
	if key == "" {
		return
	}
	_ = h.server.db.PutConfigJSON(key, int64(doc.AgentIndex.Revision), doc.HostID, doc.SavedAtMs, doc)
}

func (h *peerHub) deletePeerIndexCache(recordID string) {
	if h == nil || h.server == nil || h.server.db == nil {
		return
	}
	if key := peerIndexCacheKey(recordID); key != "" {
		_ = h.server.db.DeleteConfig(key)
	}
}
