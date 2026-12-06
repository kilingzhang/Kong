//go:build !ios && !android

package termsvc

import (
	"bytes"
	"fmt"
	"testing"
)

func TestClosedHistoryTailCapAndLRU(t *testing.T) {
	svc := NewService(nil, nil)
	defer func() { _ = svc.Close() }()

	// Verify 64 KiB output tail cap per session.
	s0 := &session{svc: svc, id: "term-cap"}
	s0.recordOutputTail(bytes.Repeat([]byte("A"), 1024))
	s0.recordOutputTail(bytes.Repeat([]byte("Z"), 64<<10))
	svc.mu.Lock()
	svc.sessions[s0.id] = s0
	svc.mu.Unlock()
	if !svc.CloseSession(s0.id) {
		t.Fatal("CloseSession(term-cap) = false")
	}
	gotCap, ok := svc.ClosedHistory(s0.id)
	if !ok || len(gotCap) != 64<<10 || bytes.Contains(gotCap, []byte("A")) {
		t.Fatalf("expected 64 KiB trailing snapshot without overwritten head bytes, len=%d ok=%v", len(gotCap), ok)
	}

	// Verify LRU eviction beyond maxClosedTermHistories (16).
	for i := 1; i <= maxClosedTermHistories; i++ {
		id := fmt.Sprintf("term-%d", i)
		st := &session{svc: svc, id: id}
		st.recordOutputTail([]byte("output-" + id))
		svc.mu.Lock()
		svc.sessions[id] = st
		svc.mu.Unlock()
		if !svc.CloseSession(id) {
			t.Fatalf("CloseSession(%s) = false", id)
		}
	}

	// term-cap was inserted first, so 16 more closes must evict term-cap while retaining term-1..term-16.
	if _, ok := svc.ClosedHistory(s0.id); ok {
		t.Fatalf("expected oldest closed history %q evicted after %d closes", s0.id, maxClosedTermHistories)
	}
	if hist, ok := svc.ClosedHistory("term-16"); !ok || string(hist) != "output-term-16" {
		t.Fatalf("expected newest closed history retained, got ok=%v hist=%q", ok, string(hist))
	}
}
