//go:build !ios && !android

package ctrlmcp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"
)

// DefaultTokenTTL matches t3code's 24-hour liveness window for loopback MCP session tokens.
const DefaultTokenTTL = 24 * time.Hour

type aliveMark struct {
	wallMs      int64
	monotonicMs int64
}

// tokenRecord stores ONLY the SHA-256 hash of a Bearer token (never the raw secret),
// paired with dual-clock wall/monotonic liveness marks matching t3code's McpSessionRegistry.
type tokenRecord struct {
	tokenHash [32]byte
	sessionID string
	lastAlive aliveMark
	expired   bool
}

// TokenRegistry issues 256-bit crypto-random Bearer tokens, stores ONLY SHA-256 hashes
// in memory, and enforces dual-clock expiration using max(wallElapsedMs, monotonicElapsedMs).
type TokenRegistry struct {
	mu              sync.Mutex
	byHash          map[[32]byte]*tokenRecord
	hashesBySession map[string][][32]byte
	ttlMs           int64
	wallNowMs       func() int64
	monotonicNowMs  func() int64
}

// NewTokenRegistry constructs a TokenRegistry with optional clock overrides and liveness TTL.
func NewTokenRegistry(ttl time.Duration, wallNowMs, monotonicNowMs func() int64) *TokenRegistry {
	if ttl <= 0 {
		ttl = DefaultTokenTTL
	}
	boot := time.Now()
	if wallNowMs == nil {
		wallNowMs = func() int64 {
			return time.Now().UnixMilli()
		}
	}
	if monotonicNowMs == nil {
		monotonicNowMs = func() int64 {
			return time.Since(boot).Milliseconds()
		}
	}
	return &TokenRegistry{
		byHash:          make(map[[32]byte]*tokenRecord),
		hashesBySession: make(map[string][][32]byte),
		ttlMs:           ttl.Milliseconds(),
		wallNowMs:       wallNowMs,
		monotonicNowMs:  monotonicNowMs,
	}
}

func (r *TokenRegistry) nowMark() aliveMark {
	return aliveMark{
		wallMs:      r.wallNowMs(),
		monotonicMs: r.monotonicNowMs(),
	}
}

// idleElapsedMs computes max(wallElapsedMs, monotonicElapsedMs) so stepping the wall clock
// backward cannot extend a token and wall time elapsed during OS sleep still expires it.
func idleElapsedMs(since, now aliveMark) int64 {
	wallDelta := now.wallMs - since.wallMs
	monoDelta := now.monotonicMs - since.monotonicMs
	if wallDelta >= monoDelta {
		return wallDelta
	}
	return monoDelta
}

// HashToken returns the SHA-256 digest of rawToken.
func HashToken(rawToken string) [32]byte {
	return sha256.Sum256([]byte(rawToken))
}

// Issue mints a fresh 256-bit crypto-random Bearer token for sessionID, revokes any
// previous tokens for that session, and stores only the SHA-256 digest in memory.
func (r *TokenRegistry) Issue(sessionID string) (rawToken string, tokenHash [32]byte, err error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", [32]byte{}, errors.New("session ID is required to issue MCP token")
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", [32]byte{}, err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(secret[:])
	tokenHash = HashToken(rawToken)
	now := r.nowMark()

	r.mu.Lock()
	defer r.mu.Unlock()

	// Revoke prior token hashes for this session to guarantee clean rotation.
	for _, oldHash := range r.hashesBySession[sid] {
		delete(r.byHash, oldHash)
	}
	r.byHash[tokenHash] = &tokenRecord{
		tokenHash: tokenHash,
		sessionID: sid,
		lastAlive: now,
		expired:   false,
	}
	r.hashesBySession[sid] = [][32]byte{tokenHash}
	return rawToken, tokenHash, nil
}

// Resolve validates rawToken via its SHA-256 hash and dual-clock deadline.
// Once a token is found idle beyond TTL, it is permanently flagged expired so
// subsequent wall-clock rollbacks cannot revive it without an explicit TouchSession.
func (r *TokenRegistry) Resolve(rawToken string) (sessionID string, tokenHash [32]byte, ok bool) {
	if rawToken == "" {
		return "", [32]byte{}, false
	}
	hash := HashToken(rawToken)
	now := r.nowMark()

	r.mu.Lock()
	defer r.mu.Unlock()

	rec := r.byHash[hash]
	if rec == nil || rec.expired {
		return "", [32]byte{}, false
	}
	if idleElapsedMs(rec.lastAlive, now) > r.ttlMs {
		rec.expired = true
		return "", [32]byte{}, false
	}
	rec.lastAlive = now
	return rec.sessionID, hash, true
}

// IsHashActive re-checks under lock whether a previously authenticated tokenHash is still valid.
func (r *TokenRegistry) IsHashActive(tokenHash [32]byte) (sessionID string, ok bool) {
	now := r.nowMark()

	r.mu.Lock()
	defer r.mu.Unlock()

	rec := r.byHash[tokenHash]
	if rec == nil || rec.expired {
		return "", false
	}
	if idleElapsedMs(rec.lastAlive, now) > r.ttlMs {
		rec.expired = true
		return "", false
	}
	return rec.sessionID, true
}

// TouchSession refreshes the dual-clock liveness mark and clears expiry for a trusted active session turn.
func (r *TokenRegistry) TouchSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	now := r.nowMark()

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, hash := range r.hashesBySession[sid] {
		if rec := r.byHash[hash]; rec != nil {
			rec.lastAlive = now
			rec.expired = false
		}
	}
}

// RevokeSession removes all token hashes issued to sessionID.
func (r *TokenRegistry) RevokeSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, hash := range r.hashesBySession[sid] {
		delete(r.byHash, hash)
	}
	delete(r.hashesBySession, sid)
}

// RevokeAll clears every stored token hash.
func (r *TokenRegistry) RevokeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byHash = make(map[[32]byte]*tokenRecord)
	r.hashesBySession = make(map[string][][32]byte)
}

// ActiveHashCount returns the number of non-expired token hashes currently tracked.
func (r *TokenRegistry) ActiveHashCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, rec := range r.byHash {
		if !rec.expired {
			count++
		}
	}
	return count
}
