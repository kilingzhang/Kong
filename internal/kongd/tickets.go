//go:build !ios && !android

package kongd

import (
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
	principal  Principal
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

func (ts *dataTicketStore) issue(terminalID string, p Principal) string {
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

func (ts *dataTicketStore) consume(tok, terminalID string) (Principal, bool) {
	tok = strings.TrimSpace(tok)
	terminalID = strings.TrimSpace(terminalID)
	if tok == "" || terminalID == "" {
		return Principal{}, false
	}
	now := time.Now()
	ts.mu.Lock()
	entry, ok := ts.tickets[tok]
	if ok {
		delete(ts.tickets, tok)
	}
	ts.mu.Unlock()
	if !ok || entry.terminalID != terminalID || !now.Before(entry.expiresAt) {
		return Principal{}, false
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
