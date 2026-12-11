//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"testing"
	"time"
)

func TestPutDraftRejectsStaleTimestampAndPreservesWhitespace(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	svc := &Service{
		drafts: newDraftStoreWithDB(nil, func() time.Time { return now }),
	}
	var events []agentproto.DraftEvent
	svc.callbacks.onDraftChanged = func(ev agentproto.DraftEvent) {
		events = append(events, ev)
	}

	// Newer write succeeds and broadcasts.
	saved, changed, err := svc.PutDraft(agentproto.ComposerDraft{
		Key:         "sess:s1",
		SessionID:   "s1",
		Draft:       "hello world",
		UpdatedAtMs: 2000,
	})
	if err != nil || !changed || saved.Draft != "hello world" {
		t.Fatalf("initial PutDraft failed: saved=%+v changed=%v err=%v", saved, changed, err)
	}

	// Out-of-order stale write with smaller UpdatedAtMs must be ignored without broadcasting.
	staleRes, staleChanged, err := svc.PutDraft(agentproto.ComposerDraft{
		Key:         "sess:s1",
		SessionID:   "s1",
		Draft:       "hello",
		UpdatedAtMs: 1500,
	})
	if err != nil || staleChanged || staleRes.Draft != "hello world" {
		t.Fatalf("stale PutDraft should be ignored: res=%+v changed=%v err=%v", staleRes, staleChanged, err)
	}
	if len(events) != 1 {
		t.Fatalf("stale PutDraft must not emit draft_changed, got %d events", len(events))
	}

	// Whitespace-only draft is preserved rather than deleted so typing a space does not clear the composer.
	wsRes, wsChanged, err := svc.PutDraft(agentproto.ComposerDraft{
		Key:         "sess:s2",
		SessionID:   "s2",
		Draft:       " ",
		UpdatedAtMs: 2100,
	})
	if err != nil || !wsChanged || wsRes.Draft != " " {
		t.Fatalf("whitespace PutDraft should be kept: res=%+v changed=%v err=%v", wsRes, wsChanged, err)
	}
	if got, ok := svc.GetDraft("sess:s2"); !ok || got.Draft != " " {
		t.Fatalf("expected stored whitespace draft, got ok=%v draft=%q", ok, got.Draft)
	}

	// Truly empty draft still deletes the entry.
	_, delChanged, err := svc.PutDraft(agentproto.ComposerDraft{
		Key:         "sess:s2",
		SessionID:   "s2",
		Draft:       "",
		UpdatedAtMs: 2200,
	})
	if err != nil || !delChanged {
		t.Fatalf("empty PutDraft should delete entry: changed=%v err=%v", delChanged, err)
	}
	if _, ok := svc.GetDraft("sess:s2"); ok {
		t.Fatal("expected empty PutDraft to delete stored draft")
	}
}

func TestPutDraftAtCapacityKeepsWrittenDraft(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	svc := &Service{
		drafts: newDraftStoreWithDB(nil, func() time.Time { return now }),
	}
	// Fill the store with drafts newer than the one written below.
	for i := 0; i < draftsMaxEntries; i++ {
		if _, _, err := svc.PutDraft(agentproto.ComposerDraft{
			Key:         fmt.Sprintf("sess:fill-%d", i),
			SessionID:   fmt.Sprintf("fill-%d", i),
			Draft:       "fill",
			UpdatedAtMs: int64(10_000 + i),
		}); err != nil {
			t.Fatalf("fill PutDraft %d: %v", i, err)
		}
	}
	// A write older than every stored draft must not be trimmed in the same
	// call: the caller has already been told changed=true.
	saved, changed, err := svc.PutDraft(agentproto.ComposerDraft{
		Key:         "sess:late",
		SessionID:   "late",
		Draft:       "late",
		UpdatedAtMs: 1,
	})
	if err != nil || !changed {
		t.Fatalf("late PutDraft: changed=%v err=%v", changed, err)
	}
	got, ok := svc.GetDraft("sess:late")
	if !ok || got.Draft != saved.Draft {
		t.Fatalf("written draft must stay readable: saved=%+v ok=%v got=%+v", saved, ok, got)
	}
	if n := len(svc.ListDrafts()); n != draftsMaxEntries {
		t.Fatalf("store size = %d, want %d", n, draftsMaxEntries)
	}
	// The oldest other entry is the one that makes room.
	if _, ok := svc.GetDraft("sess:fill-0"); ok {
		t.Fatal("oldest fill draft should have been evicted")
	}
	if _, ok := svc.GetDraft("sess:fill-1"); !ok {
		t.Fatal("newer fill draft should have survived")
	}
}
