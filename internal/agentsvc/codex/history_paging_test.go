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

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type hydratePageTransport struct {
	mockTransport
	turnIDs    []string
	turnsCalls []protocol.ThreadTurnsListParams
	itemCalls  atomic.Int64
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
				"id": id, "status": "completed", "itemsView": "notLoaded", "items": []any{},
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

func TestHydratePaginatedTurnsPagesNewestFirstWithoutFullView(t *testing.T) {
	ids := make([]string, 60)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%02d", i)
	}
	tr := &hydratePageTransport{turnIDs: ids}
	_, drv, proc := newHydratePageService(t, tr)

	turns, truncated, _, _ := drv.hydratePaginatedTurnsWithKnown(context.Background(), proc, "thr-page", nil)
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

