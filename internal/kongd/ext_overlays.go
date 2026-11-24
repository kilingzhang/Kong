//go:build !ios && !android

package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
)

const (
	defaultOverlayMaxEntries = 2000
	defaultOverlayMaxBytes   = 16 << 20 // 16 MiB soft cap per plugin file
)

// PluginOverlayPutInput is the RPC payload for `plugin.overlay.put`.
type PluginOverlayPutInput struct {
	PluginID    string                   `json:"plugin_id"`
	SessionID   string                   `json:"session_id"`
	ItemID      string                   `json:"item_id"`
	ContentHash string                   `json:"content_hash,omitempty"`
	Overlay     agentsvc.TurnItemOverlay `json:"overlay"`
}

// PluginOverlayPutOutput acknowledges persistence of one item overlay.
type PluginOverlayPutOutput struct {
	Stored    bool                     `json:"stored"`
	PluginID  string                   `json:"plugin_id"`
	SessionID string                   `json:"session_id"`
	ItemID    string                   `json:"item_id"`
	Overlay   agentsvc.TurnItemOverlay `json:"overlay"`
}

// PluginOverlayGetInput is the RPC payload for `plugin.overlay.get`.
type PluginOverlayGetInput struct {
	PluginID    string `json:"plugin_id"`
	ContentHash string `json:"content_hash"`
}

// PluginOverlayGetOutput returns a cached content-hash overlay if present.
type PluginOverlayGetOutput struct {
	Found   bool                      `json:"found"`
	Overlay *agentsvc.TurnItemOverlay `json:"overlay,omitempty"`
}

type overlayContentEntry struct {
	Overlay    agentsvc.TurnItemOverlay `json:"overlay"`
	LastUsedMs int64                    `json:"last_used_ms"`
}

type pluginOverlayDiskState struct {
	SchemaVersion int                                   `json:"schema_version"`
	Contents      map[string]overlayContentEntry        `json:"contents"`
	Sessions      map[string]map[string]string          `json:"sessions"`                 // sessionID -> itemID -> contentHash
	UserTexts     map[string]map[string]string          `json:"user_texts,omitempty"`     // sessionID -> sentTextHash -> contentHash
	UpdatedAtMs   int64                                 `json:"updated_at_ms,omitempty"`
}

// OverlayStore persists plugin-agnostic TurnItem display overlays in <StateDir>/extensions-data/overlays/<plugin>.json
// with bounded LRU eviction and 0600 atomic writes. It never mutates native provider history.
type OverlayStore struct {
	dir        string
	maxEntries int
	mu         sync.RWMutex
	ioMu       sync.Mutex
	byPlugin   map[string]*pluginOverlayDiskState
}

// Close ensures any in-flight atomic disk write has completed.
func (s *OverlayStore) Close() error {
	if s == nil {
		return nil
	}
	s.ioMu.Lock()
	s.ioMu.Unlock()
	return nil
}

// NewOverlayStore initializes an OverlayStore rooted at dir and loads any existing plugin files.
func NewOverlayStore(dir string, maxEntries int) (*OverlayStore, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil, errors.New("overlay store dir is required")
	}
	if maxEntries <= 0 {
		maxEntries = defaultOverlayMaxEntries
	}
	if err := os.MkdirAll(clean, 0700); err != nil {
		return nil, err
	}
	st := &OverlayStore{
		dir:        clean,
		maxEntries: maxEntries,
		byPlugin:   make(map[string]*pluginOverlayDiskState),
	}
	entries, err := os.ReadDir(clean)
	if err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			pid := strings.TrimSuffix(ent.Name(), ".json")
			if !extIDPattern.MatchString(pid) {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(clean, ent.Name()))
			if rErr != nil {
				continue
			}
			var parsed pluginOverlayDiskState
			if json.Unmarshal(raw, &parsed) == nil {
				if parsed.Contents == nil {
					parsed.Contents = make(map[string]overlayContentEntry)
				}
				if parsed.Sessions == nil {
					parsed.Sessions = make(map[string]map[string]string)
				}
				if parsed.UserTexts == nil {
					parsed.UserTexts = make(map[string]map[string]string)
				}
				st.byPlugin[pid] = &parsed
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
func (s *OverlayStore) Put(pluginID, sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay) error {
	if s == nil {
		return nil
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(sessionID)
	iid := strings.TrimSpace(itemID)
	if !extIDPattern.MatchString(pid) {
		return fmt.Errorf("invalid plugin_id %q", pluginID)
	}
	if sid == "" {
		return errors.New("session_id is required")
	}
	if iid == "" && strings.TrimSpace(contentHash) == "" {
		return errors.New("item_id or content_hash is required")
	}
	nowMs := time.Now().UnixMilli()
	ov.PluginID = pid
	if ov.UpdatedAtMs <= 0 {
		ov.UpdatedAtMs = nowMs
	}
	hashKey := strings.TrimSpace(contentHash)
	if hashKey == "" {
		hashKey = overlayTextHash(sid + "\x00" + iid + "\x00" + ov.Translated + "\x00" + ov.OriginalText)
	}

	s.mu.Lock()

	ps := s.byPlugin[pid]
	if ps == nil {
		ps = &pluginOverlayDiskState{
			SchemaVersion: 1,
			Contents:      make(map[string]overlayContentEntry),
			Sessions:      make(map[string]map[string]string),
			UserTexts:     make(map[string]map[string]string),
		}
		s.byPlugin[pid] = ps
	}
	ps.Contents[hashKey] = overlayContentEntry{
		Overlay:    *ov.Clone(),
		LastUsedMs: nowMs,
	}
	if iid != "" {
		if ps.Sessions[sid] == nil {
			ps.Sessions[sid] = make(map[string]string)
		}
		ps.Sessions[sid][iid] = hashKey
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
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.writePluginFile(pid, raw)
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

func (s *OverlayStore) writePluginFile(pid string, raw []byte) error {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	path := filepath.Join(s.dir, pid+".json")
	return atomicWriteFile(path, raw, 0600)
}

// LookupByContentHash looks up a cached overlay across sessions by (pluginID, contentHash)
// and updates its LRU LastUsedMs timestamp on hit.
func (s *OverlayStore) LookupByContentHash(pluginID, contentHash string) (agentsvc.TurnItemOverlay, bool) {
	if s == nil {
		return agentsvc.TurnItemOverlay{}, false
	}
	pid := strings.TrimSpace(pluginID)
	hk := strings.TrimSpace(contentHash)
	if pid == "" || hk == "" {
		return agentsvc.TurnItemOverlay{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ps := s.byPlugin[pid]
	if ps == nil {
		return agentsvc.TurnItemOverlay{}, false
	}
	ent, ok := ps.Contents[hk]
	if !ok {
		return agentsvc.TurnItemOverlay{}, false
	}
	ent.LastUsedMs = time.Now().UnixMilli()
	ps.Contents[hk] = ent
	return *ent.Overlay.Clone(), true
}

// HydrateTurnItems attaches stored display overlays onto TurnItems in place without
// mutating item text or native provider history, updating LRU timestamps on hits.
func (s *OverlayStore) HydrateTurnItems(sessionID string, items []agentsvc.TurnItem) {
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
			if it.ID != "" && len(sessMap) > 0 {
				hashKey = sessMap[it.ID]
			}
			if hashKey == "" && it.Kind == "user" && len(userTextMap) > 0 && strings.TrimSpace(it.Text) != "" {
				hashKey = userTextMap[overlayTextHash(it.Text)]
			}
			if hashKey == "" {
				continue
			}
			ent, ok := ps.Contents[hashKey]
			if !ok {
				continue
			}
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[pid] = ent.Overlay.Clone()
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
func (s *OverlayStore) HydrateTurns(sessionID string, turns []agentsvc.HydrateTurn) {
	if s == nil || len(turns) == 0 {
		return
	}
	for i := range turns {
		s.HydrateTurnItems(sessionID, turns[i].Items)
	}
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
			if raw, err := s.marshalTrimmedLocked(ps); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				writes = append(writes, pendingWrite{pid: pid, raw: raw})
			}
		}
	}
	s.mu.Unlock()
	for _, w := range writes {
		if err := s.writePluginFile(w.pid, w.raw); err != nil && firstErr == nil {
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
			if raw, err := s.marshalTrimmedLocked(ps); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				writes = append(writes, pendingWrite{pid: pid, raw: raw})
			}
		}
	}
	s.mu.Unlock()
	for _, w := range writes {
		if err := s.writePluginFile(w.pid, w.raw); err != nil && firstErr == nil {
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
