//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type hydratePageTransport struct {
	mockTransport
	turnIDs     []string
	completedAt int64 // of every turn, in seconds
	turnsCalls  []protocol.ThreadTurnsListParams
	itemCalls   atomic.Int64
}

func (h *hydratePageTransport) handle(_ context.Context, req protocol.Request) (protocol.Response, error) {
	switch req.Method {
	case "thread/turns/list":
		var in struct {
			Cursor        string `json:"cursor"`
			ItemsView     string `json:"itemsView"`
			SortDirection string `json:"sortDirection"`
			Limit         uint32 `json:"limit"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return protocol.Response{}, err
		}
		h.turnsCalls = append(h.turnsCalls, protocol.ThreadTurnsListParams{
			ItemsView:     (*protocol.TurnItemsView)(&in.ItemsView),
			SortDirection: (*protocol.SortDirection)(&in.SortDirection),
			Limit:         &in.Limit,
		})
		if in.SortDirection != "desc" || in.ItemsView != "notLoaded" {
			return protocol.Response{}, fmt.Errorf("paginated hydrate requested direction=%q view=%q", in.SortDirection, in.ItemsView)
		}
		start := 0
		if in.Cursor != "" {
			v, err := strconv.Atoi(in.Cursor)
			if err != nil {
				return protocol.Response{}, err
			}
			start = v
		}
		limit := int(in.Limit)
		if limit <= 0 {
			limit = 50
		}
		end := min(start+limit, len(h.turnIDs))
		data := make([]any, 0, end-start)
		for _, id := range h.turnIDs[start:end] {
			data = append(data, map[string]any{
				"id": id, "status": "completed", "completedAt": h.completedAt, "itemsView": "notLoaded", "items": []any{},
			})
		}
		resp := map[string]any{"data": data}
		if end < len(h.turnIDs) {
			resp["nextCursor"] = fmt.Sprintf("%d", end)
		}
		b, _ := json.Marshal(resp)
		return protocol.Response{ID: req.ID, Result: b}, nil
	case "thread/items/list":
		var in struct {
			TurnID string `json:"turnId"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return protocol.Response{}, err
		}
		if in.TurnID == "" {
			return protocol.Response{}, fmt.Errorf("expected a turnId filter")
		}
		h.itemCalls.Add(1)
		b, _ := json.Marshal(map[string]any{
			"data": []any{
				map[string]any{
					"turnId": in.TurnID,
					"item": map[string]any{
						"type": "userMessage", "id": "u-" + in.TurnID,
						"content": []any{map[string]any{"type": "text", "text": "prompt " + in.TurnID}},
					},
				},
				map[string]any{
					"turnId": in.TurnID,
					"item": map[string]any{
						"type": "agentMessage", "id": "a-" + in.TurnID,
						"text": "answer " + in.TurnID + " " + strings.Repeat("z", 120*1024),
					},
				},
			},
		})
		return protocol.Response{ID: req.ID, Result: b}, nil
	}
	return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func newHydratePageService(t *testing.T, tr *hydratePageTransport) (*agentsvc.Service, *Driver, *appserver.Process) {
	t.Helper()
	tmp := t.TempDir()
	tr.mockTransport.onSend = tr.handle
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	}, &tr.mockTransport, "/opt/homebrew/bin/codex")
	t.Cleanup(func() { _ = svc.Close() })
	proc, _, _, _ := drv.ensureProcess(context.Background())
	return svc, drv, proc
}

// A card answered after the last turn changes nothing in the thread, so a
// client that knows every turn still gets the last one again.
func TestHydratePaginatedTurnsSendsTheTurnBeforeALateEventAgain(t *testing.T) {
	now := time.Now()
	tr := &hydratePageTransport{turnIDs: []string{"turn-2", "turn-1"}, completedAt: now.Add(-time.Minute).Unix()}
	svc, drv, proc := newHydratePageService(t, tr)
	known := []agentproto.KnownTurnFingerprint{{TurnID: "turn-1", Status: "completed", ItemCount: 2}, {TurnID: "turn-2", Status: "completed", ItemCount: 2}}
	load := func() (int, int) {
		turns, _, _, prefix := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, agentproto.Session{ID: "s-late"}, "thr-late", known)
		return len(turns), prefix
	}
	event := func(at time.Time) {
		svc.EmitSchedulerEvent("s-late", agentproto.SchedulerEventMeta{Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventHandover, Title: "Sign in", CreatedAtMs: at.UnixMilli()})
	}
	event(now.Add(-time.Hour))
	if turns, prefix := load(); turns != 0 || prefix != 2 {
		t.Fatalf("with nothing new: %d turns, prefix %d", turns, prefix)
	}
	event(now)
	if turns, prefix := load(); turns != 1 || prefix != 1 {
		t.Fatalf("with a late event: %d turns, prefix %d", turns, prefix)
	}
}

func TestHydratePaginatedTurnsPagesNewestFirstWithoutFullView(t *testing.T) {
	ids := make([]string, 60)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%02d", i)
	}
	tr := &hydratePageTransport{turnIDs: ids}
	_, drv, proc := newHydratePageService(t, tr)

	turns, truncated, _, _ := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, agentproto.Session{}, "thr-page", nil)
	if !truncated {
		t.Fatal("expected older history to remain after a bounded initial hydrate")
	}
	if len(turns) == 0 || len(turns) >= len(ids) {
		t.Fatalf("expected a bounded newest page, got %d turns", len(turns))
	}
	if turns[len(turns)-1].ID != "turn-00" {
		t.Fatalf("expected the newest turn at the end of the chronological slice, got %s", turns[len(turns)-1].ID)
	}
	for _, turn := range turns {
		if len(turn.Items) != 2 {
			t.Fatalf("turn %s lost items: %+v", turn.ID, turn.Items)
		}
	}
	if len(tr.turnsCalls) != 1 {
		t.Fatalf("expected one bounded turns page, got %d", len(tr.turnsCalls))
	}
	call := tr.turnsCalls[0]
	if call.SortDirection == nil || *call.SortDirection != protocol.SortDirectionDesc {
		t.Fatalf("expected descending turns page, got %+v", call.SortDirection)
	}
	if call.ItemsView == nil || *call.ItemsView != protocol.TurnItemsViewNotLoaded {
		t.Fatalf("expected notLoaded turns view, got %+v", call.ItemsView)
	}
	if got := int(tr.itemCalls.Load()); got != len(turns) {
		t.Fatalf("expected one items page per hydrated turn, got %d for %d turns", got, len(turns))
	}
}

type heavyTracePageTransport struct {
	mockTransport
	turnIDs []string
}

func (h *heavyTracePageTransport) handle(_ context.Context, req protocol.Request) (protocol.Response, error) {
	switch req.Method {
	case "thread/turns/list":
		data := make([]any, 0, len(h.turnIDs))
		for _, id := range h.turnIDs {
			data = append(data, map[string]any{
				"id": id, "status": "completed", "itemsView": "notLoaded", "items": []any{},
			})
		}
		b, _ := json.Marshal(map[string]any{"data": data})
		return protocol.Response{ID: req.ID, Result: b}, nil
	case "thread/items/list":
		var in struct {
			TurnID string `json:"turnId"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return protocol.Response{}, err
		}
		heavyOut := strings.Repeat("build ok\n", 10*1024) // ~90 KiB raw command output per item x 3 = ~270 KiB raw/turn
		items := []any{
			map[string]any{
				"turnId": in.TurnID,
				"item": map[string]any{
					"type": "userMessage", "id": "u-" + in.TurnID,
					"content": []any{map[string]any{"type": "text", "text": "prompt " + in.TurnID}},
				},
			},
		}
		for c := 0; c < 3; c++ {
			items = append(items, map[string]any{
				"turnId": in.TurnID,
				"item": map[string]any{
					"type":             "commandExecution",
					"id":               fmt.Sprintf("cmd-%s-%d", in.TurnID, c),
					"command":          "go test ./...",
					"cwd":              "/tmp",
					"status":           "completed",
					"aggregatedOutput": heavyOut,
				},
			})
		}
		items = append(items, map[string]any{
			"turnId": in.TurnID,
			"item": map[string]any{
				"type": "agentMessage", "id": "a-" + in.TurnID,
				"text": "done " + in.TurnID,
			},
		})
		b, _ := json.Marshal(map[string]any{"data": items})
		return protocol.Response{ID: req.ID, Result: b}, nil
	}
	return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func TestHydratePaginatedTurnsCompactsCompletedTracesBeforeBudgetCutoff(t *testing.T) {
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%02d", i)
	}
	tr := &heavyTracePageTransport{turnIDs: ids}
	tmp := t.TempDir()
	tr.mockTransport.onSend = tr.handle
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	}, &tr.mockTransport, "/opt/homebrew/bin/codex")
	t.Cleanup(func() { _ = svc.Close() })
	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatalf("ensureProcess: %v", err)
	}

	turns, truncated, _, _ := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, agentproto.Session{}, "thr-heavy-trace", nil)
	if truncated {
		t.Fatalf("expected compacted completed traces across 20 turns not to truncate prematurely, got %d turns (truncated=%v)", len(turns), truncated)
	}
	if len(turns) != len(ids) {
		t.Fatalf("hydrated %d turns, want all %d once completed traces are measured compacted", len(turns), len(ids))
	}
}
