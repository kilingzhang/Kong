//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"strings"
	"sync"
)

const (
	LocalHistoryNamespaceAntigravity = "antigravity"
	LocalHistoryNamespaceClaude      = "claude"
	LocalHistoryNamespaceACP         = "acp"
	LocalHistoryNamespaceFake        = "fake"
)

// PersistedSessionHistory is the unified SQLite-backed history record shared by every
// locally persisted provider engine (Antigravity, Claude, and generic ACP / Pi), stored
// in engine_session_state under (namespace, sessionID).
type PersistedSessionHistory struct {
	SessionID          string                         `json:"session_id"`
	ThreadID           string                         `json:"thread_id,omitempty"`
	ExternalAppDataDir string                         `json:"external_app_data_dir,omitempty"`
	ResumeSessionAt    string                         `json:"resume_session_at,omitempty"`
	PendingNativeFork  *PendingNativeFork             `json:"pending_native_fork,omitempty"`
	Turns              []agentproto.HydrateTurn       `json:"turns,omitempty"`
	TokenUsage         *agentproto.TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff           string                         `json:"turn_diff,omitempty"`
}

// PendingNativeFork records the native thread a session branches from when its next turn opens, and
// the message the branch ends at. Claude Code only writes a branch once it receives a message, so it
// cannot be made earlier.
type PendingNativeFork struct {
	ParentThreadID string `json:"parent_thread_id"`
	ResumeAt       string `json:"resume_at"`
	// ParentTurns is how many turns the parent chat had when the branch was recorded.
	ParentTurns int `json:"parent_turns,omitempty"`
}

type localHistoryCacheKey struct {
	namespace string
	sessionID string
}

// maxCachedHistoryBytes bounds the histories kept in memory, by the length of
// their stored text. Chats differ in length a thousandfold, so a number of
// chats alone says little about the memory they take.
const maxCachedHistoryBytes = 48 << 20

type localHistoryStore struct {
	mu      sync.Mutex
	cache   map[localHistoryCacheKey]PersistedSessionHistory
	stamps  map[localHistoryCacheKey]sessionDiskFileStamp
	saveGen uint64
	// used orders the cached histories by their last use.
	used  map[localHistoryCacheKey]uint64
	clock uint64
}

// keepLocked caches doc as the one used last, and lets go of those used longest
// ago while there are too many or they are too long together. stamp is what the
// database holds, nil when it does not hold doc: such a history is the only
// copy, and stays.
func (h *localHistoryStore) keepLocked(key localHistoryCacheKey, doc PersistedSessionHistory, stamp *sessionDiskFileStamp) {
	if h.cache == nil {
		h.cache = make(map[localHistoryCacheKey]PersistedSessionHistory)
		h.stamps = make(map[localHistoryCacheKey]sessionDiskFileStamp)
	}
	h.cache[key] = doc
	if stamp == nil {
		delete(h.stamps, key)
	} else {
		h.stamps[key] = *stamp
	}
	h.touchLocked(key)
	h.shrinkLocked(maxCachedSessionDiskHistories, maxCachedHistoryBytes, key)
}

func (h *localHistoryStore) touchLocked(key localHistoryCacheKey) {
	if h.used == nil {
		h.used = make(map[localHistoryCacheKey]uint64)
	}
	h.clock++
	h.used[key] = h.clock
}

func (h *localHistoryStore) dropLocked(key localHistoryCacheKey) {
	delete(h.cache, key)
	delete(h.stamps, key)
	delete(h.used, key)
}

// shrinkLocked keeps at most count histories of size bytes together. It never
// lets go of keep.
func (h *localHistoryStore) shrinkLocked(count int, size int64, keep localHistoryCacheKey) {
	var held int64
	for _, stamp := range h.stamps {
		held += stamp.size
	}
	for len(h.stamps) > count || held > size {
		var oldest localHistoryCacheKey
		found := false
		for key := range h.stamps {
			if key != keep && (!found || h.used[key] < h.used[oldest]) {
				oldest, found = key, true
			}
		}
		if !found {
			return
		}
		held -= h.stamps[oldest].size
		h.dropLocked(oldest)
	}
}

// ReleaseMemory lets go of what can be read from the database again.
func (s *Service) ReleaseMemory() {
	s.localHist.mu.Lock()
	defer s.localHist.mu.Unlock()
	s.localHist.shrinkLocked(0, 0, localHistoryCacheKey{})
}

// HistoryMemory is how many chats are kept in memory, and their stored size.
func (s *Service) HistoryMemory() (count int, bytes int64) {
	s.localHist.mu.Lock()
	defer s.localHist.mu.Unlock()
	for _, stamp := range s.localHist.stamps {
		bytes += stamp.size
	}
	return len(s.localHist.cache), bytes
}

func clonePersistedSessionHistory(in PersistedSessionHistory) PersistedSessionHistory {
	out := PersistedSessionHistory{
		SessionID:          in.SessionID,
		ThreadID:           in.ThreadID,
		ExternalAppDataDir: in.ExternalAppDataDir,
		ResumeSessionAt:    in.ResumeSessionAt,
		PendingNativeFork:  clonePendingNativeFork(in.PendingNativeFork),
		TokenUsage:         cloneTokenUsage(in.TokenUsage),
		TurnDiff:           in.TurnDiff,
	}
	if len(in.Turns) > 0 {
		out.Turns = make([]agentproto.HydrateTurn, len(in.Turns))
		for i, t := range in.Turns {
			out.Turns[i] = cloneHydrateTurn(t)
		}
	}
	return out
}

func clonePendingNativeFork(in *PendingNativeFork) *PendingNativeFork {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

func isNonAntigravityACPEngine(engine string) bool {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EnginePi, agentproto.EngineKimi, agentproto.EngineCursor:
		return true
	default:
		return false
	}
}

func (s *Service) usesSharedAntigravityRuntime(sess agentproto.Session) bool {
	if sess.EffectiveEngine() != agentproto.EngineAntigravity {
		return false
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(drv.Name()), DriverAntigravity)
}

func (s *Service) isGenericACPSession(sess agentproto.Session) bool {
	if s.usesSharedAntigravityRuntime(sess) {
		return false
	}
	drv := strings.ToLower(strings.TrimSpace(sess.UserSelection.Driver))
	inst := strings.ToLower(strings.TrimSpace(sess.UserSelection.ProviderInstanceID))
	if drv == agentproto.DriverACP || strings.HasPrefix(inst, "acp:") || drv == agentproto.DriverPi || strings.HasPrefix(inst, "pi:") {
		return true
	}
	return isNonAntigravityACPEngine(sess.EffectiveEngine())
}

func localHistoryNamespaceForEngine(engine string) (string, bool) {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineAntigravity:
		return LocalHistoryNamespaceAntigravity, true
	case agentproto.EngineClaude:
		return LocalHistoryNamespaceClaude, true
	case agentproto.EngineFake:
		return LocalHistoryNamespaceFake, true
	default:
		if isNonAntigravityACPEngine(engine) {
			return LocalHistoryNamespaceACP, true
		}
		return "", false
	}
}

func (s *Service) localHistoryNamespaceForSession(sess agentproto.Session) (string, bool) {
	switch {
	case s.usesSharedAntigravityRuntime(sess):
		return LocalHistoryNamespaceAntigravity, true
	case sess.EffectiveEngine() == agentproto.EngineClaude:
		return LocalHistoryNamespaceClaude, true
	case sess.EffectiveEngine() == agentproto.EngineFake:
		return LocalHistoryNamespaceFake, true
	case s.isGenericACPSession(sess):
		return LocalHistoryNamespaceACP, true
	default:
		return "", false
	}
}

// sessionHasDeferredNativeFork reports whether the session's provider history still has to be
// branched natively from its parent on its next turn. The provider then carries the conversation
// context itself (natively, or through its own summary fallback), so no cross-engine handoff may
// inject the same context a second time.
func (s *Service) sessionHasDeferredNativeFork(sess agentproto.Session) bool {
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok {
		return false
	}
	pending := s.loadLocalHistory(ns, sess.ID).PendingNativeFork
	return pending != nil && pending.ResumeAt != ""
}

// loadLocalHistory returns a private deep copy the caller may mutate freely.
func (s *Service) loadLocalHistory(namespace, sessionID string) PersistedSessionHistory {
	return clonePersistedSessionHistory(s.loadSharedLocalHistory(namespace, sessionID))
}

// loadSharedLocalHistory returns the cached history without copying it. Cached
// documents are immutable: a caller may reassign the returned struct's fields,
// but must never write through its slices or pointers.
func (s *Service) loadSharedLocalHistory(namespace, sessionID string) PersistedSessionHistory {
	ns := strings.TrimSpace(namespace)
	key := localHistoryCacheKey{namespace: ns, sessionID: sessionID}
	cleanKey := validSessionHistoryKey(sessionID)
	if s.db == nil || cleanKey == "" || ns == "" {
		s.localHist.mu.Lock()
		mem, ok := s.localHist.cache[key]
		s.localHist.mu.Unlock()
		if ok {
			return mem
		}
		return PersistedSessionHistory{SessionID: sessionID}
	}
	metaUpdatedAtMs, metaSizeBytes, metaExists, metaErr := s.db.GetEngineSessionStateMeta(ns, cleanKey)
	s.localHist.mu.Lock()
	genBefore := s.localHist.saveGen
	if metaErr == nil {
		if !metaExists {
			s.localHist.mu.Unlock()
			return PersistedSessionHistory{SessionID: sessionID}
		}
		stamp := sessionDiskFileStamp{modTimeUnixNano: metaUpdatedAtMs, size: metaSizeBytes}
		if cur, ok := s.localHist.stamps[key]; ok && cur == stamp {
			if mem, hasMem := s.localHist.cache[key]; hasMem {
				s.localHist.touchLocked(key)
				s.localHist.mu.Unlock()
				return mem
			}
		}
	} else if !errors.Is(metaErr, kongdb.ErrUnsupported) {
		if mem, hasMem := s.localHist.cache[key]; hasMem {
			s.localHist.mu.Unlock()
			return mem
		}
	}
	s.localHist.mu.Unlock()
	if metaErr != nil && !errors.Is(metaErr, kongdb.ErrUnsupported) {
		return PersistedSessionHistory{SessionID: sessionID}
	}

	raw, updatedAtMs, exists, getErr := s.db.GetEngineSessionState(ns, cleanKey)
	s.localHist.mu.Lock()
	if getErr == nil && exists {
		stamp := sessionDiskFileStamp{modTimeUnixNano: updatedAtMs, size: int64(len(raw))}
		if cur, ok := s.localHist.stamps[key]; ok && cur == stamp {
			if mem, hasMem := s.localHist.cache[key]; hasMem {
				s.localHist.touchLocked(key)
				s.localHist.mu.Unlock()
				return mem
			}
		}
	} else if getErr != nil {
		if mem, hasMem := s.localHist.cache[key]; hasMem {
			s.localHist.mu.Unlock()
			return mem
		}
	}
	s.localHist.mu.Unlock()
	if getErr != nil || !exists {
		return PersistedSessionHistory{SessionID: sessionID}
	}
	var doc PersistedSessionHistory
	if json.Unmarshal([]byte(raw), &doc) != nil {
		s.localHist.mu.Lock()
		mem, ok := s.localHist.cache[key]
		s.localHist.mu.Unlock()
		if ok {
			return mem
		}
		return PersistedSessionHistory{SessionID: sessionID}
	}
	if doc.SessionID == "" {
		doc.SessionID = sessionID
	}
	stamp := sessionDiskFileStamp{modTimeUnixNano: updatedAtMs, size: int64(len(raw))}
	s.localHist.mu.Lock()
	if s.localHist.saveGen == genBefore {
		s.localHist.keepLocked(key, doc, &stamp)
	}
	s.localHist.mu.Unlock()
	return doc
}

// saveLocalHistory persists a copy of doc; the caller keeps ownership of doc.
func (s *Service) saveLocalHistory(namespace, sessionID string, doc PersistedSessionHistory) {
	s.storeLocalHistory(namespace, sessionID, clonePersistedSessionHistory(doc))
}

// storeLocalHistory persists doc and caches it as is, taking ownership: neither
// the caller nor anyone else may write through doc's slices or pointers again.
func (s *Service) storeLocalHistory(namespace, sessionID string, doc PersistedSessionHistory) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		return
	}
	doc.SessionID = sessionID
	doc.Turns = s.shownTurns(sessionID, doc.Turns)
	key := localHistoryCacheKey{namespace: ns, sessionID: sessionID}
	s.localHist.mu.Lock()
	defer s.localHist.mu.Unlock()
	s.localHist.saveGen++
	cleanKey := validSessionHistoryKey(sessionID)
	if s.db == nil || cleanKey == "" {
		s.localHist.keepLocked(key, doc, nil)
		return
	}
	raw, err := json.Marshal(doc)
	nowMs := s.currentTime().UnixMilli()
	if err != nil || s.db.PutEngineSessionState(ns, cleanKey, string(raw), nowMs) != nil {
		s.localHist.keepLocked(key, doc, nil)
		return
	}
	s.localHist.keepLocked(key, doc, &sessionDiskFileStamp{modTimeUnixNano: nowMs, size: int64(len(raw))})
}

func validSessionHistoryKey(sessionID string) string {
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return cleanKey
}

func (s *Service) deleteLocalHistory(namespace, sessionID string) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		return
	}
	key := localHistoryCacheKey{namespace: ns, sessionID: sessionID}
	s.localHist.mu.Lock()
	s.localHist.saveGen++
	s.localHist.dropLocked(key)
	if s.db != nil {
		if cleanKey := validSessionHistoryKey(sessionID); cleanKey != "" {
			_ = s.db.DeleteEngineSessionState(ns, cleanKey)
		}
	}
	s.localHist.mu.Unlock()
}
