//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// defaultFirstWindow is how long the first text of an item waits for more,
	// and defaultBatchWindow how long text that keeps coming does. Each batch
	// is encoded, sent to every device that shows the chat, and drawn there
	// with the whole window, so its rate is most of what a streaming reply
	// costs in energy. The devices type the text in at an even pace of their
	// own (streamreveal), which hides how it was cut.
	defaultFirstWindow    = 16 * time.Millisecond
	defaultBatchWindow    = 100 * time.Millisecond
	defaultDeltaChunkSize = 64 * 1024
)

type batchKey struct {
	sessionID    string
	turnID       string
	itemID       string
	eventType    string
	summaryIndex int64
}

type batchEntry struct {
	key      batchKey
	threadID string
	phase    string
	status   string
	buf      strings.Builder
}

// DeltaBatcher coalesces high-frequency text deltas while supporting synchronous
// ordered flushes and 64 KiB UTF-8 safe chunk splitting. The first text of an
// item goes out almost at once, and what follows about ten times a second.
type DeltaBatcher struct {
	first     time.Duration
	window    time.Duration
	chunkSize int
	emit      func(agentproto.SessionEvent)

	emitMu sync.Mutex
	mu     sync.Mutex
	closed bool
	timer  *time.Timer
	due    time.Time // when timer fires
	order  []batchKey
	items  map[batchKey]*batchEntry
	// sent is when each item that streams last had text sent.
	sent map[batchKey]time.Time
}

// NewDeltaBatcher constructs a batcher with the default windows and 64 KiB chunking.
func NewDeltaBatcher(emit func(agentproto.SessionEvent)) *DeltaBatcher {
	return newDeltaBatcherWithConfig(defaultFirstWindow, defaultBatchWindow, defaultDeltaChunkSize, emit)
}

func newDeltaBatcherWithConfig(first, window time.Duration, chunkSize int, emit func(agentproto.SessionEvent)) *DeltaBatcher {
	if window <= 0 {
		window = defaultBatchWindow
	}
	if first <= 0 || first > window {
		first = min(defaultFirstWindow, window)
	}
	if chunkSize <= 0 {
		chunkSize = defaultDeltaChunkSize
	}
	return &DeltaBatcher{
		first:     first,
		window:    window,
		chunkSize: chunkSize,
		emit:      emit,
		items:     make(map[batchKey]*batchEntry),
		sent:      make(map[batchKey]time.Time),
	}
}

// Add enqueues a delta event and schedules a coalesced flush if not already armed.
func (b *DeltaBatcher) Add(ev agentproto.SessionEvent) {
	if ev.Delta == "" || b.emit == nil {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}

	k := batchKey{
		sessionID:    ev.SessionID,
		turnID:       ev.TurnID,
		itemID:       ev.ItemID,
		eventType:    ev.Type,
		summaryIndex: ev.SummaryIndex,
	}
	entry, ok := b.items[k]
	if !ok {
		entry = &batchEntry{key: k, threadID: ev.ThreadID, phase: ev.Phase, status: ev.Status}
		b.items[k] = entry
		b.order = append(b.order, k)
	}
	if entry.threadID == "" && ev.ThreadID != "" {
		entry.threadID = ev.ThreadID
	}
	if entry.phase == "" && ev.Phase != "" {
		entry.phase = ev.Phase
	}
	if entry.status == "" && ev.Status != "" {
		entry.status = ev.Status
	}
	entry.buf.WriteString(ev.Delta)

	now, wait := time.Now(), b.window
	if last, ok := b.sent[k]; !ok || now.Sub(last) > 2*b.window {
		wait = b.first // it starts, or starts again after a pause
	}
	b.armLocked(now.Add(wait))
}

// armLocked has the buffered text sent at due, or earlier when that is set.
func (b *DeltaBatcher) armLocked(due time.Time) {
	if b.timer != nil {
		if !due.Before(b.due) {
			return
		}
		b.timer.Stop()
	}
	b.due = due
	b.timer = time.AfterFunc(time.Until(due), b.flushAll)
}

// FlushItem synchronously drains and emits buffered deltas for a session/turn up to itemID,
// draining any earlier buffered deltas in the same turn first so cross-item order never inverts.
func (b *DeltaBatcher) FlushItem(sessionID, turnID, itemID string) {
	b.flushWhere(func(k batchKey) bool {
		if k.sessionID != sessionID {
			return false
		}
		if turnID != "" && k.turnID != "" && k.turnID != turnID {
			return false
		}
		return true
	})
}

// FlushTurn synchronously drains and emits all buffered deltas for a turn.
func (b *DeltaBatcher) FlushTurn(sessionID, turnID string) {
	b.flushWhere(func(k batchKey) bool {
		return k.sessionID == sessionID && (turnID == "" || k.turnID == "" || k.turnID == turnID)
	})
}

// FlushSession synchronously drains and emits all buffered deltas for a session in arrival order.
func (b *DeltaBatcher) FlushSession(sessionID string) {
	b.flushWhere(func(k batchKey) bool {
		return sessionID == "" || k.sessionID == sessionID
	})
}

// DiscardItem drops buffered unflushed deltas matching sessionID, turnID, and itemID without emitting.
func (b *DeltaBatcher) DiscardItem(sessionID, turnID, itemID string) {
	if b == nil || sessionID == "" || itemID == "" {
		return
	}
	b.mu.Lock()
	if b.closed || len(b.order) == 0 {
		b.mu.Unlock()
		return
	}
	kept := b.order[:0]
	for _, k := range b.order {
		if k.sessionID == sessionID && k.itemID == itemID && (turnID == "" || k.turnID == "" || k.turnID == turnID) {
			delete(b.items, k)
			continue
		}
		kept = append(kept, k)
	}
	b.order = kept
	if len(b.order) == 0 && b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.mu.Unlock()
}

// EmitOrdered flushes any pending buffered deltas for ev.SessionID and then emits ev
// while holding emitMu, guaranteeing strict causal ordering between deltas and lifecycle events.
func (b *DeltaBatcher) EmitOrdered(ev agentproto.SessionEvent) {
	if b == nil {
		return
	}
	b.emitMu.Lock()
	defer b.emitMu.Unlock()

	var drained []agentproto.SessionEvent
	b.mu.Lock()
	if !b.closed && len(b.order) > 0 {
		drained = b.drainLocked(func(k batchKey) bool {
			return ev.SessionID == "" || k.sessionID == ev.SessionID
		})
		if len(b.order) == 0 && b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		} else if len(b.order) > 0 && b.timer == nil {
			b.armLocked(time.Now().Add(b.window))
		}
	}
	b.mu.Unlock()

	b.emitDrained(drained)
	if b.emit != nil {
		b.emit(ev)
	}
}

// Close stops timers and flushes any remaining buffered deltas before returning.
func (b *DeltaBatcher) Close() {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()

	b.mu.Lock()
	b.closed = true
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	drained := b.drainLocked(func(batchKey) bool { return true })
	b.mu.Unlock()

	b.emitDrained(drained)
}

func (b *DeltaBatcher) flushAll() {
	b.flushWhere(func(batchKey) bool { return true })
}

func (b *DeltaBatcher) flushWhere(match func(batchKey) bool) {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	drained := b.drainLocked(match)
	if len(b.order) == 0 && b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	} else if len(b.order) > 0 && b.timer == nil {
		b.armLocked(time.Now().Add(b.window))
	}
	b.mu.Unlock()

	b.emitDrained(drained)
}

func (b *DeltaBatcher) drainLocked(match func(batchKey) bool) []agentproto.SessionEvent {
	if len(b.order) == 0 {
		return nil
	}
	now := time.Now()
	for k, last := range b.sent {
		if now.Sub(last) > 2*b.window {
			delete(b.sent, k)
		}
	}
	var out []agentproto.SessionEvent
	kept := b.order[:0]
	for _, k := range b.order {
		entry := b.items[k]
		if entry == nil {
			continue
		}
		if match(k) {
			delete(b.items, k)
			b.sent[k] = now
			if entry.buf.Len() > 0 {
				out = append(out, agentproto.SessionEvent{
					SessionID:    k.sessionID,
					ThreadID:     entry.threadID,
					TurnID:       k.turnID,
					ItemID:       k.itemID,
					Type:         k.eventType,
					Phase:        entry.phase,
					Status:       entry.status,
					SummaryIndex: k.summaryIndex,
					Delta:        entry.buf.String(),
				})
			}
		} else {
			kept = append(kept, k)
		}
	}
	if len(kept) == 0 {
		b.order = nil
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
	} else {
		b.order = kept
	}
	return out
}

func (b *DeltaBatcher) emitDrained(events []agentproto.SessionEvent) {
	if b.emit == nil || len(events) == 0 {
		return
	}
	for _, ev := range events {
		chunks := splitUTF8Chunks(ev.Delta, b.chunkSize)
		if len(chunks) <= 1 {
			b.emit(ev)
			continue
		}
		total := len(chunks)
		for idx, ch := range chunks {
			chunkEv := ev
			chunkEv.Delta = ch
			chunkEv.ChunkIndex = idx
			chunkEv.ChunkTotal = total
			b.emit(chunkEv)
		}
	}
}

func splitUTF8Chunks(s string, maxBytes int) []string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return []string{s}
	}
	var chunks []string
	start := 0
	for start < len(s) {
		end := start + maxBytes
		if end >= len(s) {
			chunks = append(chunks, s[start:])
			break
		}
		for end > start && !utf8.RuneStart(s[end]) {
			end--
		}
		if end == start {
			// Single rune exceeds maxBytes (cannot happen with maxBytes >= 4, guard anyway).
			_, size := utf8.DecodeRuneInString(s[start:])
			end = start + size
		}
		chunks = append(chunks, s[start:end])
		start = end
	}
	return chunks
}
