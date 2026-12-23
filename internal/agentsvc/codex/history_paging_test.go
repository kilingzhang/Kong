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
		turns, _, _, prefix, _ := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, agentproto.Session{ID: "s-late"}, "thr-late", known, turnPageLimit{})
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

	turns, truncated, _, _, err := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, agentproto.Session{}, "thr-page", nil, openingLimit())
	if err != nil {
		t.Fatal(err)
	}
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
	// What is read follows what is sent: the page and at most the wave that
	// found its end.
	if got := int(tr.itemCalls.Load()); got < len(turns) || got > len(turns)+turnItemWaveMax {
		t.Fatalf("read %d turns for a page of %d", got, len(turns))
	}
}

func openingLimit() turnPageLimit {
	return turnPageLimit{bytes: agentsvc.HydratePageBytes(), size: openedTurnBytes}
}

// faultyItemsTransport serves turns turn-0 (newest) onwards. Listing the items
// of a turn in stall hangs until the caller gives up, and of one in broken
// fails. Every turn has steps items, served in pages of the asked size.
type faultyItemsTransport struct {
	mockTransport
	turns, steps   int
	stall, broken  map[string]bool
	noTurnListings bool
}

func (f *faultyItemsTransport) handle(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	var in struct {
		TurnID string `json:"turnId"`
		Cursor string `json:"cursor"`
		Limit  int    `json:"limit"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return protocol.Response{}, err
		}
	}
	reply := func(v any) (protocol.Response, error) {
		b, err := json.Marshal(v)
		return protocol.Response{ID: req.ID, Result: b}, err
	}
	fail := protocol.Response{ID: req.ID, Error: &protocol.Error{Code: -32000, Message: "unreadable"}}
	switch req.Method {
	case "thread/turns/list":
		if f.noTurnListings {
			return fail, nil
		}
		data := []any{}
		for i := range f.turns {
			data = append(data, map[string]any{"id": fmt.Sprintf("turn-%d", i), "status": "completed", "itemsView": "notLoaded", "items": []any{}})
		}
		return reply(map[string]any{"data": data})
	case "thread/items/list":
		if f.stall[in.TurnID] {
			<-ctx.Done()
			return protocol.Response{}, ctx.Err()
		}
		if f.broken[in.TurnID] {
			return fail, nil
		}
		from := 0
		if in.Cursor != "" {
			from, _ = strconv.Atoi(in.Cursor)
		}
		to := min(from+in.Limit, f.steps)
		data := []any{}
		for i := from; i < to; i++ {
			data = append(data, map[string]any{"turnId": in.TurnID, "item": map[string]any{
				"type": "agentMessage", "id": fmt.Sprintf("%s-%d", in.TurnID, i), "text": "step",
			}})
		}
		page := map[string]any{"data": data}
		if to < f.steps {
			page["nextCursor"] = strconv.Itoa(to)
		}
		return reply(page)
	}
	return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func loadFaultyPage(t *testing.T, tr *faultyItemsTransport, limit turnPageLimit) ([]protocol.Turn, bool, string, error) {
	t.Helper()
	tr.mockTransport.onSend = tr.handle
	svc, drv := newCodexDriverService(t, agentsvc.Options{StateDir: t.TempDir()}, &tr.mockTransport, "/opt/homebrew/bin/codex")
	t.Cleanup(func() { _ = svc.Close() })
	proc, _, _, err := drv.ensureProcess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	turns, truncated, previous, _, err := drv.hydratePaginatedTurnsWithKnown(ctx, proc, agentproto.Session{}, "thr-faulty", nil, limit)
	return turns, truncated, previous, err
}

func TestSlowOlderTurnsEndThePageInTime(t *testing.T) {
	tr := &faultyItemsTransport{turns: 8, steps: 1, stall: map[string]bool{"turn-3": true}}
	limit := openingLimit()
	limit.until = time.Now().Add(300 * time.Millisecond)
	turns, truncated, previous, err := loadFaultyPage(t, tr, limit)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 3 || turns[0].ID != "turn-2" || !truncated || previous != "turn-3" {
		t.Fatalf("page=%d truncated=%v previous=%q, want turn-2..turn-0 and more from turn-3", len(turns), truncated, previous)
	}
}

func TestATurnCodexCannotListDoesNotKeepASessionFromOpening(t *testing.T) {
	tr := &faultyItemsTransport{turns: 4, steps: 2, broken: map[string]bool{"turn-0": true, "turn-2": true}}
	turns, truncated, _, err := loadFaultyPage(t, tr, openingLimit())
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 4 || truncated {
		t.Fatalf("page=%d truncated=%v, want all 4 turns", len(turns), truncated)
	}
}

func TestALoadWithNoPageLimitKeepsEveryTurn(t *testing.T) {
	tr := &faultyItemsTransport{turns: 8, steps: 1, stall: map[string]bool{"turn-0": true, "turn-3": true}}
	turns, truncated, _, err := loadFaultyPage(t, tr, turnPageLimit{})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 8 || truncated {
		t.Fatalf("turns=%d truncated=%v, want all 8", len(turns), truncated)
	}
}

// An empty page would clear what the person has on screen.
func TestUnreadableHistoryIsAnErrorNotAnEmptyPage(t *testing.T) {
	for name, tr := range map[string]*faultyItemsTransport{
		"newest turn never arrives": {turns: 4, steps: 1, stall: map[string]bool{"turn-0": true}},
		"turn list fails":           {turns: 4, steps: 1, noTurnListings: true},
	} {
		t.Run(name, func(t *testing.T) {
			if turns, _, _, err := loadFaultyPage(t, tr, openingLimit()); err == nil {
				t.Fatalf("got %d turns and no error", len(turns))
			}
		})
	}
}

func TestAHugeTurnKeepsItsNewestSteps(t *testing.T) {
	tr := &faultyItemsTransport{turns: 1, steps: 5300}
	turns, _, _, err := loadFaultyPage(t, tr, openingLimit())
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || len(turns[0].Items) != 5300 {
		t.Fatalf("loaded %d items, want all 5300", len(turns[0].Items))
	}
}
