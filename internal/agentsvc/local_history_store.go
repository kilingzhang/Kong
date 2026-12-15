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
	// LocalHistoryNamespaceRemoteCodex holds the Codex turns that ran on
	// another computer. The Codex here has no thread for them.
	LocalHistoryNamespaceRemoteCodex = "codex-remote"
)

// PersistedSessionHistory is the unified SQLite-backed history record shared by every
// locally persisted provider engine (Antigravity, Claude, and generic ACP / Pi), stored
// in engine_session_state under (namespace, sessionID).
type PersistedSessionHistory struct {
	SessionID          string                         `json:"session_id"`
	ThreadID           string                         `json:"thread_id,omitempty"`
	ExternalAppDataDir string                         `json:"external_app_data_dir,omitempty"`
	ResumeSessionAt    string                         `json:"resume_session_at,omitempty"`
	ForkHeadUUID       string                         `json:"fork_head_uuid,omitempty"`
	PendingNativeFork  *PendingNativeFork             `json:"pending_native_fork,omitempty"`
	Turns              []agentproto.HydrateTurn       `json:"turns,omitempty"`
	TokenUsage         *agentproto.TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff           string                         `json:"turn_diff,omitempty"`
}

// PendingNativeFork records the native parent thread a forked session must be branched from when
// its first turn opens, and how many leading local turns were inherited from that parent. Claude
// Code only writes a forked session's transcript once that session receives a message, so the fork
// cannot be materialized eagerly at fork time. The chain anchor is resolved from the parent
// transcript when the fork is applied, so rewinds that happen before the first turn stay aligned
// with the local history.
type PendingNativeFork struct {
	ParentThreadID string `json:"parent_thread_id"`
	InheritedTurns int    `json:"inherited_turns"`
}

type localHistoryCacheKey struct {
	namespace string
	sessionID string
}

type localHistoryStore struct {
	mu          sync.Mutex
	cache       map[localHistoryCacheKey]PersistedSessionHistory
	stamps      map[localHistoryCacheKey]sessionDiskFileStamp
	saveGen     uint64
}

func clonePersistedSessionHistory(in PersistedSessionHistory) PersistedSessionHistory {
	out := PersistedSessionHistory{
		SessionID:          in.SessionID,
		ThreadID:           in.ThreadID,
		ExternalAppDataDir: in.ExternalAppDataDir,
		ResumeSessionAt:    in.ResumeSessionAt,
		ForkHeadUUID:       in.ForkHeadUUID,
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
	case isRemoteTargetServerID(sess.UserSelection.ServerID):
		return LocalHistoryNamespaceRemoteCodex, true
	default:
		return "", false
	}
}

// remoteHistoryNamespace is where this computer keeps the turns engine ran on
// another computer.
func remoteHistoryNamespace(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineClaude:
		return LocalHistoryNamespaceClaude
	case agentproto.EngineFake:
		return LocalHistoryNamespaceFake
	case agentproto.EngineCodex:
		return LocalHistoryNamespaceRemoteCodex
	default:
		return LocalHistoryNamespaceACP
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
	return s.loadLocalHistory(ns, sess.ID).PendingNativeFork != nil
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
		if s.localHist.cache == nil {
			s.localHist.cache = make(map[localHistoryCacheKey]PersistedSessionHistory)
		}
		if s.localHist.stamps == nil {
			s.localHist.stamps = make(map[localHistoryCacheKey]sessionDiskFileStamp)
		}
		if len(s.localHist.cache) >= maxCachedSessionDiskHistories {
			if _, ok := s.localHist.cache[key]; !ok {
				for k := range s.localHist.cache {
					delete(s.localHist.cache, k)
					delete(s.localHist.stamps, k)
					break
				}
			}
		}
		s.localHist.cache[key] = doc
		s.localHist.stamps[key] = stamp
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
	key := localHistoryCacheKey{namespace: ns, sessionID: sessionID}
	s.localHist.mu.Lock()
	defer s.localHist.mu.Unlock()
	s.localHist.saveGen++
	if s.localHist.cache == nil {
		s.localHist.cache = make(map[localHistoryCacheKey]PersistedSessionHistory)
	}
	cleanKey := validSessionHistoryKey(sessionID)
	if s.db != nil && cleanKey != "" && len(s.localHist.cache) >= maxCachedSessionDiskHistories {
		if _, ok := s.localHist.cache[key]; !ok {
			for k := range s.localHist.cache {
				delete(s.localHist.cache, k)
				delete(s.localHist.stamps, k)
				break
			}
		}
	}
	s.localHist.cache[key] = doc
	if s.db == nil || cleanKey == "" {
		return
	}
	if raw, err := json.Marshal(doc); err == nil {
		nowMs := s.currentTime().UnixMilli()
		if s.db.PutEngineSessionState(ns, cleanKey, string(raw), nowMs) == nil {
			if s.localHist.stamps == nil {
				s.localHist.stamps = make(map[localHistoryCacheKey]sessionDiskFileStamp)
			}
			s.localHist.stamps[key] = sessionDiskFileStamp{
				modTimeUnixNano: nowMs,
				size:            int64(len(raw)),
			}
			return
		}
	}
	delete(s.localHist.stamps, key)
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
	delete(s.localHist.cache, key)
	delete(s.localHist.stamps, key)
	if s.db != nil {
		if cleanKey := validSessionHistoryKey(sessionID); cleanKey != "" {
			_ = s.db.DeleteEngineSessionState(ns, cleanKey)
		}
	}
	s.localHist.mu.Unlock()
}
