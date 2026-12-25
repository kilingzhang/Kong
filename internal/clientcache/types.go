// Package clientcache implements a disposable, one-way local mirror cache
// (<clientDataDir>/client-cache.db) shared by Kong desktop and mobile clients.
//
// Business state (preferences, drafts, credentials, history truth) stays on
// kongd. This cache stores only server-delivered snapshots (node AgentIndexes
// and settled session HydrateResults) so cold starts render immediately and
// subsequent bootstrap/attach RPCs request only incremental deltas.
package clientcache

import (
	"encoding/json"
	"sync"

	"kong/internal/agentproto"

	"github.com/klauspost/compress/zstd"
)

const (
	FileName = "client-cache.db"
	// MaxCachedSessions and MaxCachedBytes are how many chats keep a copy on
	// this device, and how large all copies are together, compressed. The ones
	// opened longest ago go first.
	MaxCachedSessions  = 1000
	MaxCachedBytes     = 128 << 20
	MaxSingleEntryByte = 4 << 20
)

// CachedNodeIndex holds one node's cached wire-projected AgentIndex and its
// server identity/revision watermark for conditional bootstrap catch-up.
type CachedNodeIndex struct {
	NodeID      string                   `json:"node_id"`
	InstanceID  string                   `json:"instance_id,omitempty"`
	Revision    uint64                   `json:"revision"`
	AgentIndex  agentproto.IndexSnapshot `json:"agent_index"`
	UpdatedAtMs int64                    `json:"updated_at_ms"`
}

// CachedSessionHydrate holds one session's cached settled HydrateResult and
// stream sequence cursor so reopening after restart renders immediately and
// re-attaches incrementally via after_seq / known_turns.
type CachedSessionHydrate struct {
	SessionID   string                   `json:"session_id"`
	ServerID    string                   `json:"server_id"`
	InstanceID  string                   `json:"instance_id,omitempty"`
	LastSeq     uint64                   `json:"last_seq"`
	UpdatedAtMs int64                    `json:"updated_at_ms"`
	Hydrate     agentproto.HydrateResult `json:"hydrate"`
}

// Store persists disposable client mirror cache entries in a single SQLite file.
type Store interface {
	LoadNodeIndexes() ([]CachedNodeIndex, error)
	SaveNodeIndex(entry CachedNodeIndex) error
	DeleteNodeIndex(nodeID string) error
	// SaveNodeIssues replaces the copy of a computer's tasks, which
	// LoadNodeIssues reads for every computer by its ID. The copy goes along
	// with the computer's index.
	LoadNodeIssues() (map[string][]agentproto.IssueSummary, error)
	SaveNodeIssues(nodeID string, all []agentproto.IssueSummary) error
	LoadSession(sessionID string) (CachedSessionHydrate, bool, error)
	SaveSession(entry CachedSessionHydrate) error
	DeleteSession(sessionID string) error
	// KeepSessions removes the copies of a computer's chats that keep does
	// not name, such as chats that were deleted from another device.
	KeepSessions(serverID string, keep map[string]bool) error
	Close() error
}

var (
	zstdOnce sync.Once
	zstdEnc  *zstd.Encoder
	zstdDec  *zstd.Decoder
)

func initZstd() {
	zstdOnce.Do(func() {
		// Snapshot saves are already debounced. Reuse one encoder with a
		// smaller history instead of retaining a large buffer per writer.
		// Keep the decoder unchanged so it can still read older frames.
		zstdEnc, _ = zstd.NewWriter(nil,
			zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(4<<20),
			zstd.WithLowerEncoderMem(true),
		)
		zstdDec, _ = zstd.NewReader(nil)
	})
}

func marshalZstd(v any) ([]byte, error) {
	initZstd()
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return zstdEnc.EncodeAll(raw, make([]byte, 0, len(raw)/3)), nil
}

func unmarshalZstd(blob []byte, out any) error {
	initZstd()
	raw, err := zstdDec.DecodeAll(blob, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
