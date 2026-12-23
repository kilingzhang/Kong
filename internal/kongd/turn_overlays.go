//go:build !ios && !android

package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
)

const (
	defaultOverlayMaxEntries = 2000
	defaultOverlayMaxBytes   = 16 << 20 // 16 MiB soft cap per plugin file
)

type overlayContentEntry struct {
	Overlay    agentproto.TurnItemOverlay `json:"overlay"`
	LastUsedMs int64                      `json:"last_used_ms"`
}

type pluginOverlayDiskState struct {
	SchemaVersion int                            `json:"schema_version"`
	Contents      map[string]overlayContentEntry `json:"contents"`
	Sessions      map[string]map[string]string   `json:"sessions"`             // sessionID -> itemID -> contentHash
	UserTexts     map[string]map[string]string   `json:"user_texts,omitempty"` // sessionID -> sentTextHash -> contentHash
	UpdatedAtMs   int64                          `json:"updated_at_ms,omitempty"`
}

func newPluginOverlays() *pluginOverlayDiskState {
	return &pluginOverlayDiskState{
		SchemaVersion: 1,
		Contents:      make(map[string]overlayContentEntry),
		Sessions:      make(map[string]map[string]string),
		UserTexts:     make(map[string]map[string]string),
	}
}

const overlayPluginStateItemID = "__plugin_state__"

// overlayScopePattern limits the scope IDs that own overlay rows.
var overlayScopePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// OverlayStore persists plugin-agnostic TurnItem display overlays in <StateDir>/kong.db
// (turn_overlays table) with bounded LRU eviction. It never mutates native provider history.
type OverlayStore struct {
	db         *kongdb.DB
	maxEntries int
	mu         sync.RWMutex
	ioMu       sync.Mutex
	// rev orders state mutations; lastWritten (guarded by ioMu) drops a
	// delayed write whose snapshot is older than one already persisted.
	rev         uint64
	lastWritten map[string]uint64
	byPlugin    map[string]*pluginOverlayDiskState
}

// Close ensures any in-flight SQLite write has completed and releases the DB handle.
func (s *OverlayStore) Close() error {
	if s == nil {
		return nil
	}
	s.ioMu.Lock()
	db := s.db
	s.db = nil
	s.ioMu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

// NewOverlayStore initializes an OverlayStore backed by <StateDir>/kong.db resolved from dir.
func NewOverlayStore(dir string, maxEntries int) (*OverlayStore, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil, errors.New("overlay store dir is required")
	}
	if maxEntries <= 0 {
		maxEntries = defaultOverlayMaxEntries
	}
	db, err := kongdb.OpenStateDir(clean)
	if err != nil {
		return nil, err
	}
	st := &OverlayStore{
		db:         db,
		maxEntries: maxEntries,
		byPlugin:   make(map[string]*pluginOverlayDiskState),
	}
	if rows, lErr := db.ListAllTurnOverlays(); lErr == nil {
		for _, r := range rows {
			if r.ItemID != overlayPluginStateItemID || !overlayScopePattern.MatchString(r.ScopeID) {
				continue
			}
			var parsed pluginOverlayDiskState
			if json.Unmarshal([]byte(r.DataJSON), &parsed) == nil {
				if parsed.Contents == nil {
					parsed.Contents = make(map[string]overlayContentEntry)
				}
				if parsed.Sessions == nil {
					parsed.Sessions = make(map[string]map[string]string)
				}
				if parsed.UserTexts == nil {
					parsed.UserTexts = make(map[string]map[string]string)
				}
				st.byPlugin[r.ScopeID] = &parsed
			}
		}
	}
	return st, nil
}

func overlayTextHash(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:12])
}

// Put stores an overlay for (pluginID, sessionID, itemID) and flushes the plugin state atomically.
func (s *OverlayStore) Put(pluginID, sessionID, itemID, contentHash string, ov agentproto.TurnItemOverlay) error {
	var itemIDs []string
	if strings.TrimSpace(itemID) != "" {
		itemIDs = []string{itemID}
	}
	return s.PutForItems(pluginID, sessionID, itemIDs, contentHash, ov)
}

// PutForItems persists one overlay under contentHash and binds every non-empty itemID in
// sessionID to that same content entry in a single store write.
func (s *OverlayStore) PutForItems(pluginID, sessionID string, itemIDs []string, contentHash string, ov agentproto.TurnItemOverlay) error {
	if s == nil {
		return nil
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(sessionID)
	cleanedIDs := make([]string, 0, len(itemIDs))
	for _, raw := range itemIDs {
		if id := strings.TrimSpace(raw); id != "" {
			cleanedIDs = append(cleanedIDs, id)
		}
	}
	if !overlayScopePattern.MatchString(pid) {
		return fmt.Errorf("invalid plugin_id %q", pluginID)
	}
	if sid == "" {
		return errors.New("session_id is required")
	}
	if len(cleanedIDs) == 0 && strings.TrimSpace(contentHash) == "" {
		return errors.New("item_id or content_hash is required")
	}
	nowMs := time.Now().UnixMilli()
	ov.PluginID = pid
	if ov.UpdatedAtMs <= 0 {
		ov.UpdatedAtMs = nowMs
	}
	hashKey := strings.TrimSpace(contentHash)
	if hashKey == "" {
		firstID := ""
		if len(cleanedIDs) > 0 {
			firstID = cleanedIDs[0]
		}
		hashKey = overlayTextHash(sid + "\x00" + firstID + "\x00" + ov.Translated + "\x00" + ov.OriginalText + "\x00" + ov.Reason)
	}

	s.mu.Lock()

	ps := s.byPlugin[pid]
	if ps == nil {
		ps = newPluginOverlays()
		s.byPlugin[pid] = ps
	}
	ps.Contents[hashKey] = overlayContentEntry{
		Overlay:    *ov.Clone(),
		LastUsedMs: nowMs,
	}
	if len(cleanedIDs) > 0 {
		if ps.Sessions[sid] == nil {
			ps.Sessions[sid] = make(map[string]string)
		}
		for _, iid := range cleanedIDs {
			ps.Sessions[sid][iid] = hashKey
		}
	}
	if ov.Kind == "user_translation" && strings.TrimSpace(ov.Translated) != "" {
		if ps.UserTexts[sid] == nil {
			ps.UserTexts[sid] = make(map[string]string)
		}
		ps.UserTexts[sid][overlayTextHash(ov.Translated)] = hashKey
	}
	ps.UpdatedAtMs = nowMs
	s.evictLocked(ps)
	raw, err := s.marshalTrimmedLocked(ps)
	s.rev++
	rev := s.rev
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.writePluginFile(pid, raw, rev)
}

// LookupSessionItemOverlay looks up a session-bound overlay by ordered candidate item IDs.
func (s *OverlayStore) LookupSessionItemOverlay(pluginID, sessionID string, candidateIDs ...string) (agentproto.TurnItemOverlay, string, bool) {
	if s == nil {
		return agentproto.TurnItemOverlay{}, "", false
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(sessionID)
	if pid == "" || sid == "" || len(candidateIDs) == 0 {
		return agentproto.TurnItemOverlay{}, "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ps := s.byPlugin[pid]
	if ps == nil {
		return agentproto.TurnItemOverlay{}, "", false
	}
	sessMap := ps.Sessions[sid]
	if len(sessMap) == 0 {
		return agentproto.TurnItemOverlay{}, "", false
	}
	for _, cid := range candidateIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		if h := sessMap[cid]; h != "" {
			if ent, ok := ps.Contents[h]; ok {
				return *ent.Overlay.Clone(), h, true
			}
		}
	}
	return agentproto.TurnItemOverlay{}, "", false
}

func (s *OverlayStore) evictLocked(ps *pluginOverlayDiskState) {
	if len(ps.Contents) <= s.maxEntries {
		return
	}
	type pair struct {
		key string
		ts  int64
	}
	all := make([]pair, 0, len(ps.Contents))
	for k, v := range ps.Contents {
		all = append(all, pair{key: k, ts: v.LastUsedMs})
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].ts < all[j].ts
	})
	drop := len(ps.Contents) - s.maxEntries
	evicted := make(map[string]bool, drop)
	for i := 0; i < drop; i++ {
		delete(ps.Contents, all[i].key)
		evicted[all[i].key] = true
	}
	for sid, items := range ps.Sessions {
		for iid, h := range items {
			if evicted[h] {
				delete(items, iid)
			}
		}
		if len(items) == 0 {
			delete(ps.Sessions, sid)
		}
	}
	for sid, texts := range ps.UserTexts {
		for th, h := range texts {
			if evicted[h] {
				delete(texts, th)
			}
		}
		if len(texts) == 0 {
			delete(ps.UserTexts, sid)
		}
	}
}

func (s *OverlayStore) marshalTrimmedLocked(ps *pluginOverlayDiskState) ([]byte, error) {
	raw, err := json.Marshal(ps)
	if err != nil {
		return nil, err
	}
	// Soft-cap file size by trimming oldest content entries if needed.
	for len(raw) > defaultOverlayMaxBytes && len(ps.Contents) > 1 {
		oldMax := s.maxEntries
		s.maxEntries = max(1, len(ps.Contents)*3/4)
		s.evictLocked(ps)
		s.maxEntries = oldMax
		raw, err = json.Marshal(ps)
		if err != nil {
			return nil, err
		}
	}
	return append(raw, '\n'), nil
}

func (s *OverlayStore) writePluginFile(pid string, raw []byte, rev uint64) error {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	if s.db == nil {
		return nil
	}
	if rev > 0 {
		if s.lastWritten == nil {
			s.lastWritten = make(map[string]uint64)
		}
		if rev < s.lastWritten[pid] {
			return nil
		}
		s.lastWritten[pid] = rev
	}
	return s.db.PutTurnOverlay(pid, overlayPluginStateItemID, string(raw), time.Now().UnixMilli())
}

// LookupByContentHash looks up a cached overlay across sessions by (pluginID, contentHash)
// and updates its LRU LastUsedMs timestamp on hit.
func (s *OverlayStore) LookupByContentHash(pluginID, contentHash string) (agentproto.TurnItemOverlay, bool) {
	if s == nil {
		return agentproto.TurnItemOverlay{}, false
	}
	pid := strings.TrimSpace(pluginID)
	hk := strings.TrimSpace(contentHash)
	if pid == "" || hk == "" {
		return agentproto.TurnItemOverlay{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ps := s.byPlugin[pid]
	if ps == nil {
		return agentproto.TurnItemOverlay{}, false
	}
	ent, ok := ps.Contents[hk]
	if !ok {
		return agentproto.TurnItemOverlay{}, false
	}
	ent.LastUsedMs = time.Now().UnixMilli()
	ps.Contents[hk] = ent
	return *ent.Overlay.Clone(), true
}

func userOverlayMatchesItemText(ov agentproto.TurnItemOverlay, itemText string) bool {
	if ov.Kind != "user_translation" {
		return true
	}
	itemTrim := strings.TrimSpace(itemText)
	trTrim := strings.TrimSpace(ov.Translated)
	if itemTrim == "" || trTrim == "" {
		return true
	}
	if trTrim == itemTrim {
		return true
	}
	origTrim := strings.TrimSpace(ov.OriginalText)
	return origTrim != "" && origTrim == itemTrim
}

// HydrateTurnItems attaches stored display overlays onto TurnItems in place without
// mutating item text or native provider history, updating LRU timestamps on hits.
func (s *OverlayStore) HydrateTurnItems(sessionID string, items []agentproto.TurnItem) {
	if s == nil || len(items) == 0 {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	type touchedKey struct {
		pid  string
		hash string
	}
	var touched []touchedKey

	s.mu.RLock()
	if len(s.byPlugin) == 0 {
		s.mu.RUnlock()
		return
	}
	for pid, ps := range s.byPlugin {
		sessMap := ps.Sessions[sid]
		userTextMap := ps.UserTexts[sid]
		if len(sessMap) == 0 && len(userTextMap) == 0 {
			continue
		}
		for i := range items {
			it := &items[i]
			hashKey := ""
			var (
				ent overlayContentEntry
				ok  bool
			)
			if len(sessMap) > 0 {
				var candidateIDs []string
				if it.ID != "" {
					candidateIDs = append(candidateIDs, it.ID)
				}
				if it.Kind == agentproto.TurnItemKindAnsweredInput && it.AnsweredInput != nil && it.AnsweredInput.ID != "" {
					candidateIDs = append(candidateIDs,
						agentproto.AnsweredInputTurnItemID(it.AnsweredInput.ID),
						agentproto.PendingRequestOverlayItemID(it.AnsweredInput.ID),
					)
				}
				for _, cid := range candidateIDs {
					if idHash := sessMap[cid]; idHash != "" {
						if cand, found := ps.Contents[idHash]; found {
							if it.Kind != "user" || userOverlayMatchesItemText(cand.Overlay, it.Text) {
								hashKey = idHash
								ent = cand
								ok = true
								break
							}
						}
					}
				}
			}
			if !ok && it.Kind == "user" && len(userTextMap) > 0 && strings.TrimSpace(it.Text) != "" {
				if txtHash := userTextMap[overlayTextHash(it.Text)]; txtHash != "" {
					if cand, found := ps.Contents[txtHash]; found {
						hashKey = txtHash
						ent = cand
						ok = true
					}
				}
			}
			if !ok {
				continue
			}
			ovCopy := ent.Overlay.Clone()
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[pid] = ovCopy
			if it.Kind == agentproto.TurnItemKindAnsweredInput && it.AnsweredInput != nil {
				if it.AnsweredInput.ExtensionOverlays == nil {
					it.AnsweredInput.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
				}
				it.AnsweredInput.ExtensionOverlays[pid] = ovCopy.Clone()
			}
			touched = append(touched, touchedKey{pid: pid, hash: hashKey})
		}
	}
	s.mu.RUnlock()

	if len(touched) > 0 {
		nowMs := time.Now().UnixMilli()
		s.mu.Lock()
		for _, tk := range touched {
			if ps := s.byPlugin[tk.pid]; ps != nil {
				if ent, ok := ps.Contents[tk.hash]; ok && nowMs > ent.LastUsedMs {
					ent.LastUsedMs = nowMs
					ps.Contents[tk.hash] = ent
				}
			}
		}
		s.mu.Unlock()
	}
}

// HydrateTurns hydrates all items across a slice of HydrateTurn.
func (s *OverlayStore) HydrateTurns(sessionID string, turns []agentproto.HydrateTurn) {
	if s == nil || len(turns) == 0 {
		return
	}
	for i := range turns {
		s.HydrateTurnItems(sessionID, turns[i].Items)
	}
}

func (s *OverlayStore) hydrateByCandidateIDs(sessionID string, count int, candidates func(i int) []string, attach func(i int, pid string, ov *agentproto.TurnItemOverlay)) {
	if s == nil || count <= 0 {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	type touchedKey struct {
		pid  string
		hash string
	}
	var touched []touchedKey

	s.mu.RLock()
	if len(s.byPlugin) == 0 {
		s.mu.RUnlock()
		return
	}
	for pid, ps := range s.byPlugin {
		sessMap := ps.Sessions[sid]
		if len(sessMap) == 0 {
			continue
		}
		for i := 0; i < count; i++ {
			for _, cid := range candidates(i) {
				cid = strings.TrimSpace(cid)
				if cid == "" {
					continue
				}
				if h := sessMap[cid]; h != "" {
					if ent, ok := ps.Contents[h]; ok {
						attach(i, pid, ent.Overlay.Clone())
						touched = append(touched, touchedKey{pid: pid, hash: h})
						break
					}
				}
			}
		}
	}
	s.mu.RUnlock()

	if len(touched) > 0 {
		nowMs := time.Now().UnixMilli()
		s.mu.Lock()
		for _, tk := range touched {
			if ps := s.byPlugin[tk.pid]; ps != nil {
				if ent, ok := ps.Contents[tk.hash]; ok && nowMs > ent.LastUsedMs {
					ent.LastUsedMs = nowMs
					ps.Contents[tk.hash] = ent
				}
			}
		}
		s.mu.Unlock()
	}
}

// HydratePendingRequest attaches stored display overlays onto a single PendingRequest.
func (s *OverlayStore) HydratePendingRequest(sessionID string, req *agentproto.PendingRequest) {
	if s == nil || req == nil {
		return
	}
	s.hydrateByCandidateIDs(sessionID, 1,
		func(_ int) []string {
			return []string{agentproto.PendingRequestOverlayItemID(req.ID)}
		},
		func(_ int, pid string, ov *agentproto.TurnItemOverlay) {
			if req.ExtensionOverlays == nil {
				req.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			req.ExtensionOverlays[pid] = ov
		},
	)
}

// HydratePendingRequests attaches stored display overlays onto PendingRequests in place.
func (s *OverlayStore) HydratePendingRequests(sessionID string, reqs []agentproto.PendingRequest) {
	if s == nil || len(reqs) == 0 {
		return
	}
	s.hydrateByCandidateIDs(sessionID, len(reqs),
		func(i int) []string {
			return []string{agentproto.PendingRequestOverlayItemID(reqs[i].ID)}
		},
		func(i int, pid string, ov *agentproto.TurnItemOverlay) {
			if reqs[i].ExtensionOverlays == nil {
				reqs[i].ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			reqs[i].ExtensionOverlays[pid] = ov
		},
	)
}

// HydrateAnsweredInputs attaches stored display overlays onto AnsweredInputRecords in place.
func (s *OverlayStore) HydrateAnsweredInputs(sessionID string, recs []agentproto.AnsweredInputRecord) {
	if s == nil || len(recs) == 0 {
		return
	}
	s.hydrateByCandidateIDs(sessionID, len(recs),
		func(i int) []string {
			return []string{
				agentproto.AnsweredInputTurnItemID(recs[i].ID),
				recs[i].ItemID,
				agentproto.PendingRequestOverlayItemID(recs[i].ID),
			}
		},
		func(i int, pid string, ov *agentproto.TurnItemOverlay) {
			if recs[i].ExtensionOverlays == nil {
				recs[i].ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			recs[i].ExtensionOverlays[pid] = ov
		},
	)
}

// SessionMaxOverlayUpdatedAtMs returns the latest non-transient overlay
// timestamp stored for sessionID, or 0 when no overlays exist.
func (s *OverlayStore) SessionMaxOverlayUpdatedAtMs(sessionID string) int64 {
	if s == nil {
		return 0
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var maxMs int64
	observeHash := func(ps *pluginOverlayDiskState, hash string) {
		if hash == "" {
			return
		}
		ent, ok := ps.Contents[hash]
		if !ok || strings.EqualFold(strings.TrimSpace(ent.Overlay.Status), "translating") {
			return
		}
		v := ent.Overlay.UpdatedAtMs
		if v <= 0 {
			v = 1
		}
		if v > maxMs {
			maxMs = v
		}
	}
	for _, ps := range s.byPlugin {
		if ps == nil {
			continue
		}
		for _, hash := range ps.Sessions[sid] {
			observeHash(ps, hash)
		}
		for _, hash := range ps.UserTexts[sid] {
			observeHash(ps, hash)
		}
	}
	return maxMs
}

// CopySession clones session-to-overlay index mappings when a session is forked.
func (s *OverlayStore) CopySession(fromSessionID, toSessionID string) error {
	if s == nil {
		return nil
	}
	from := strings.TrimSpace(fromSessionID)
	to := strings.TrimSpace(toSessionID)
	if from == "" || to == "" || from == to {
		return nil
	}
	type pendingWrite struct {
		pid string
		raw []byte
		rev uint64
	}
	var writes []pendingWrite
	var firstErr error
	s.mu.Lock()
	for pid, ps := range s.byPlugin {
		changed := false
		if src := ps.Sessions[from]; len(src) > 0 {
			dst := make(map[string]string, len(src))
			for k, v := range src {
				dst[k] = v
			}
			ps.Sessions[to] = dst
			changed = true
		}
		if srcU := ps.UserTexts[from]; len(srcU) > 0 {
			dstU := make(map[string]string, len(srcU))
			for k, v := range srcU {
				dstU[k] = v
			}
			ps.UserTexts[to] = dstU
			changed = true
		}
		if changed {
			ps.UpdatedAtMs = time.Now().UnixMilli()
			s.rev++
			rev := s.rev
			if raw, err := s.marshalTrimmedLocked(ps); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				writes = append(writes, pendingWrite{pid: pid, raw: raw, rev: rev})
			}
		}
	}
	s.mu.Unlock()
	for _, w := range writes {
		if err := s.writePluginFile(w.pid, w.raw, w.rev); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DeleteSession removes session index mappings when a session is permanently deleted.
func (s *OverlayStore) DeleteSession(sessionID string) error {
	if s == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	type pendingWrite struct {
		pid string
		raw []byte
		rev uint64
	}
	var writes []pendingWrite
	var firstErr error
	s.mu.Lock()
	for pid, ps := range s.byPlugin {
		changed := false
		if _, ok := ps.Sessions[sid]; ok {
			delete(ps.Sessions, sid)
			changed = true
		}
		if _, ok := ps.UserTexts[sid]; ok {
			delete(ps.UserTexts, sid)
			changed = true
		}
		if changed {
			ps.UpdatedAtMs = time.Now().UnixMilli()
			s.rev++
			rev := s.rev
			if raw, err := s.marshalTrimmedLocked(ps); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				writes = append(writes, pendingWrite{pid: pid, raw: raw, rev: rev})
			}
		}
	}
	s.mu.Unlock()
	for _, w := range writes {
		if err := s.writePluginFile(w.pid, w.raw, w.rev); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ContentCount returns the number of cached content entries for pluginID.
func (s *OverlayStore) ContentCount(pluginID string) int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ps := s.byPlugin[strings.TrimSpace(pluginID)]; ps != nil {
		return len(ps.Contents)
	}
	return 0
}
