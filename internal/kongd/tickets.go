//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
	"strings"
	"sync"
	"time"
)

const (
	dataTicketTTL    = 15 * time.Second
	maxActiveTickets = 512
)

type dataTicketEntry struct {
	terminalID string
	principal  kongproto.Principal
	expiresAt  time.Time
}

type dataTicketStore struct {
	mu      sync.Mutex
	tickets map[string]dataTicketEntry
}

func newDataTicketStore() *dataTicketStore {
	return &dataTicketStore{
		tickets: make(map[string]dataTicketEntry),
	}
}

func (ts *dataTicketStore) issue(terminalID string, p kongproto.Principal) string {
	terminalID = strings.TrimSpace(terminalID)
	if terminalID == "" {
		return ""
	}
	now := time.Now()
	tok := randomHex(20)

	ts.mu.Lock()
	defer ts.mu.Unlock()
	if len(ts.tickets) >= 64 {
		ts.pruneLocked(now)
	}
	if len(ts.tickets) >= maxActiveTickets {
		// Evict oldest expired/soonest entry if saturated.
		var oldestKey string
		var oldestExp time.Time
		for k, v := range ts.tickets {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(ts.tickets, oldestKey)
		}
	}
	ts.tickets[tok] = dataTicketEntry{
		terminalID: terminalID,
		principal:  p,
		expiresAt:  now.Add(dataTicketTTL),
	}
	return tok
}

func (ts *dataTicketStore) consume(tok, terminalID string) (kongproto.Principal, bool) {
	tok = strings.TrimSpace(tok)
	terminalID = strings.TrimSpace(terminalID)
	if tok == "" || terminalID == "" {
		return kongproto.Principal{}, false
	}
	now := time.Now()
	ts.mu.Lock()
	entry, ok := ts.tickets[tok]
	if ok {
		delete(ts.tickets, tok)
	}
	ts.mu.Unlock()
	if !ok || entry.terminalID != terminalID || !now.Before(entry.expiresAt) {
		return kongproto.Principal{}, false
	}
	return entry.principal, true
}

func (ts *dataTicketStore) prune() {
	if ts == nil {
		return
	}
	now := time.Now()
	ts.mu.Lock()
	ts.pruneLocked(now)
	ts.mu.Unlock()
}

func (ts *dataTicketStore) pruneLocked(now time.Time) {
	for k, v := range ts.tickets {
		if !now.Before(v.expiresAt) {
			delete(ts.tickets, k)
		}
	}
}

// hostStreamTicket is a one-use media ticket bound to one viewer session, the
// subject that created it and that device's current authorization version.
type hostStreamTicket struct {
	sessionID    string
	ownerKey     string
	deviceID     string
	authzVersion int
	expiresAt    time.Time
}

// hostStreamTicketStore issues remoteHost media tickets. Terminal tickets keep
// their own store and compatibility rules.
type hostStreamTicketStore struct {
	mu      sync.Mutex
	tickets map[string]hostStreamTicket
}

func newHostStreamTicketStore() *hostStreamTicketStore {
	return &hostStreamTicketStore{tickets: make(map[string]hostStreamTicket)}
}

// issue creates a fresh ticket and invalidates unspent tickets for the same
// session, so reissuing cannot extend an old window.
func (ts *hostStreamTicketStore) issue(sessionID, ownerKey, deviceID string, authzVersion int, now time.Time, ttl time.Duration) string {
	if sessionID == "" || ownerKey == "" {
		return ""
	}
	tok := randomHex(20)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.invalidateSessionLocked(sessionID)
	ts.pruneLocked(now)
	ts.tickets[tok] = hostStreamTicket{
		sessionID:    sessionID,
		ownerKey:     ownerKey,
		deviceID:     deviceID,
		authzVersion: authzVersion,
		expiresAt:    now.Add(ttl),
	}
	return tok
}

// consume atomically validates the ticket against the current subject and
// returns false without consuming when the binding does not match.
func (ts *hostStreamTicketStore) consume(tok, sessionID, ownerKey, deviceID string, authzVersion int, now time.Time) bool {
	if tok == "" || sessionID == "" {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	entry, ok := ts.tickets[tok]
	if !ok {
		return false
	}
	if entry.sessionID != sessionID || entry.ownerKey != ownerKey ||
		entry.deviceID != deviceID || entry.authzVersion != authzVersion ||
		!now.Before(entry.expiresAt) {
		return false
	}
	delete(ts.tickets, tok)
	return true
}

func (ts *hostStreamTicketStore) invalidateSession(sessionID string) {
	ts.mu.Lock()
	ts.invalidateSessionLocked(sessionID)
	ts.mu.Unlock()
}

func (ts *hostStreamTicketStore) invalidateSessionLocked(sessionID string) {
	for k, v := range ts.tickets {
		if v.sessionID == sessionID {
			delete(ts.tickets, k)
		}
	}
}

func (ts *hostStreamTicketStore) invalidateDevice(deviceID string) {
	if deviceID == "" {
		return
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for k, v := range ts.tickets {
		if v.deviceID == deviceID {
			delete(ts.tickets, k)
		}
	}
}

func (ts *hostStreamTicketStore) invalidateAll() {
	ts.mu.Lock()
	ts.tickets = make(map[string]hostStreamTicket)
	ts.mu.Unlock()
}

func (ts *hostStreamTicketStore) pruneLocked(now time.Time) {
	for k, v := range ts.tickets {
		if !now.Before(v.expiresAt) {
			delete(ts.tickets, k)
		}
	}
}
