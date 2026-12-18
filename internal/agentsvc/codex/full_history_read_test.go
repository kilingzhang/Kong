//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// fullHistoryReads records the thread/read calls that ask for the whole history.
type fullHistoryReads struct {
	mu    sync.Mutex
	count int
}

func (f *fullHistoryReads) add() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count++
}

func (f *fullHistoryReads) get() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

// newFullHistoryDriver serves one thread in the given history mode. Its turn
// list always fails and its item list is always empty, so every lookup reaches
// its fallback. The thread/read calls with includeTurns are counted.
func newFullHistoryDriver(t *testing.T, historyMode string) (*Driver, agentproto.Session, agentproto.Project, *fullHistoryReads) {
	t.Helper()
	repoDir := t.TempDir()
	reads := &fullHistoryReads{}
	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/read":
			var p struct {
				ThreadID     string `json:"threadId"`
				IncludeTurns *bool  `json:"includeTurns"`
			}
			_ = json.Unmarshal(req.Params, &p)
			turns := []any{}
			if p.IncludeTurns != nil && *p.IncludeTurns {
				reads.add()
				turns = append(turns, map[string]any{
					"id": "turn-1", "status": "completed", "itemsView": "full",
					"items": []any{map[string]any{
						"type": "userMessage", "id": "u-1",
						"content": []any{map[string]any{"type": "text", "text": "hello"}},
					}},
				})
			}
			th := m2ThreadWire(p.ThreadID, repoDir, turns)
			th["historyMode"] = historyMode
			b, _ := json.Marshal(map[string]any{"thread": th})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/turns/list":
			return protocol.Response{ID: req.ID, Error: &protocol.Error{Code: -32000, Message: "turns unavailable"}}, true, nil
		case "thread/items/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, tr, "/opt/homebrew/bin/codex")
	proj, _, err := svc.AddProject("History", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "History", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.SetActiveNativeThreadID("thr-history")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	sess, proj, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatal("session missing")
	}
	return drv, sess, proj, reads
}

func TestLatestCompletedTurnIDDoesNotReadAPaginatedThreadWhole(t *testing.T) {
	drv, sess, proj, reads := newFullHistoryDriver(t, "paginated")
	id, err := drv.LatestCompletedTurnID(context.Background(), sess, proj)
	if err == nil {
		t.Fatalf("expected the paging error, got turn %q", id)
	}
	if n := reads.get(); n != 0 {
		t.Fatalf("a paginated thread was read whole %d times", n)
	}
}

func TestLatestCompletedTurnIDReadsALegacyThreadWhole(t *testing.T) {
	drv, sess, proj, reads := newFullHistoryDriver(t, "legacy")
	id, err := drv.LatestCompletedTurnID(context.Background(), sess, proj)
	if err != nil {
		t.Fatal(err)
	}
	if id != "turn-1" || reads.get() != 1 {
		t.Fatalf("turn=%q whole reads=%d, want turn-1 and 1", id, reads.get())
	}
}

func TestSingleTurnLookupDoesNotReadAPaginatedThreadWhole(t *testing.T) {
	drv, sess, proj, reads := newFullHistoryDriver(t, "paginated")
	_, found, err := drv.LoadSingleHydratedTurn(context.Background(), sess, proj, "turn-elsewhere", "", 4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("a turn that is not in the thread was found")
	}
	if n := reads.get(); n != 0 {
		t.Fatalf("a paginated thread was read whole %d times", n)
	}
}

func TestSingleTurnLookupReadsALegacyThreadWhole(t *testing.T) {
	drv, sess, proj, reads := newFullHistoryDriver(t, "legacy")
	turn, found, err := drv.LoadSingleHydratedTurn(context.Background(), sess, proj, "turn-1", "", 4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !found || turn.TurnID != "turn-1" || reads.get() != 1 {
		t.Fatalf("found=%v turn=%q whole reads=%d, want turn-1 and 1", found, turn.TurnID, reads.get())
	}
}

func TestSingleTurnLookupByItemAloneStillReadsWhole(t *testing.T) {
	drv, sess, proj, reads := newFullHistoryDriver(t, "paginated")
	_, found, err := drv.LoadSingleHydratedTurn(context.Background(), sess, proj, "", "u-1", 4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !found || reads.get() != 1 {
		t.Fatalf("found=%v whole reads=%d, want the item found by one whole read", found, reads.get())
	}
}

func TestFullHistoryDeprecationNoticeIsNotShownToTheUser(t *testing.T) {
	repoDir := t.TempDir()
	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)
	var mu sync.Mutex
	var warnings []string
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "warning" {
				mu.Lock()
				warnings = append(warnings, ev.Text)
				mu.Unlock()
			}
		},
	}, tr, "/opt/homebrew/bin/codex")
	proj, _, err := svc.AddProject("Notice", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Notice", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.SetActiveNativeThreadID("thr-notice")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := drv.ensureProcess(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	tr.emitNotify(ctx, "warning", map[string]any{
		"threadId": "thr-notice",
		"message":  "Full-history hydration is deprecated for paginated threads; use `excludeTurns: true`.",
	})
	// Notices arrive in order, so once this one shows, the deprecation notice
	// before it has been handled.
	tr.emitNotify(ctx, "warning", map[string]any{"threadId": "thr-notice", "message": "approaching quota"})

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := append([]string(nil), warnings...)
		mu.Unlock()
		if slices.Contains(got, "approaching quota") {
			if len(got) != 1 {
				t.Fatalf("the deprecation notice reached the user: %q", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the ordinary warning never arrived: %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
