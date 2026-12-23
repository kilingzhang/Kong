package agentsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type historyPageTransport struct {
	codexMockTransport
	turnIDs []string
	// answerBytes is the length of each turn's answer.
	answerBytes int
	listings    atomic.Int32 // thread/turns/list calls
}

func newHistoryPageTransport(turnIDs []string, answerBytes int) *historyPageTransport {
	tr := &historyPageTransport{turnIDs: turnIDs, answerBytes: answerBytes}
	tr.codexMockTransport.onSend = tr.handle
	return tr
}

func (h *historyPageTransport) handle(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	switch req.Method {
	case "thread/read":
		b, _ := json.Marshal(map[string]any{
			"thread": map[string]any{
				"id": "thr-page", "projectId": nil, "sessionId": "sess-page", "cliVersion": "1.0.0",
				"createdAt": 1700000000, "cwd": "/tmp", "modelProvider": "openai", "preview": "",
				"source": "exec", "status": map[string]any{"type": "idle"},
				"updatedAt": 1700000000, "ephemeral": false, "turns": []any{},
			},
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
	case "thread/turns/list":
		h.listings.Add(1)
		var in struct {
			Cursor        string `json:"cursor"`
			Limit         uint32 `json:"limit"`
			ItemsView     string `json:"itemsView"`
			SortDirection string `json:"sortDirection"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		start := 0
		if in.Cursor != "" {
			v, err := strconv.Atoi(in.Cursor)
			if err != nil {
				return agentsvc.MockJSONRPCResponse{}, err
			}
			start = v
		}
		limit := int(in.Limit)
		if limit <= 0 {
			limit = 50
		}
		end := min(start+limit, len(h.turnIDs))
		full := in.ItemsView != "notLoaded"
		data := make([]any, 0, end-start)
		ordered := slices.Clone(h.turnIDs)
		if in.SortDirection == "desc" {
			slices.Reverse(ordered)
		}
		for _, id := range ordered[start:end] {
			items := []any{}
			if full {
				items = []any{
					map[string]any{
						"type": "userMessage", "id": "u-" + id,
						"content": []any{map[string]any{"type": "text", "text": "prompt " + id}},
					},
					map[string]any{
						"type": "agentMessage", "id": "a-" + id,
						"text": "answer " + id + " " + strings.Repeat("z", h.answerBytes),
					},
				}
			}
			turn := map[string]any{"id": id, "status": "completed", "items": items}
			if !full {
				turn["itemsView"] = "notLoaded"
			}
			data = append(data, turn)
		}
		resp := map[string]any{"data": data}
		if end < len(h.turnIDs) {
			resp["nextCursor"] = fmt.Sprintf("%d", end)
		}
		b, _ := json.Marshal(resp)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
	case "thread/items/list":
		var in struct {
			TurnID string `json:"turnId"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		if in.TurnID == "" {
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("expected a turnId filter")
		}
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
						"text": "answer " + in.TurnID + " " + strings.Repeat("z", h.answerBytes),
					},
				},
			},
		})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
	}
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func newHistoryPagingService(t *testing.T, turnIDs []string) (*agentsvc.Service, string) {
	t.Helper()
	return newSizedHistoryPagingService(t, turnIDs, 2048)
}

func newSizedHistoryPagingService(t *testing.T, turnIDs []string, answerBytes int) (*agentsvc.Service, string) {
	t.Helper()
	svc, sessionID, _ := newCountedHistoryPagingService(t, turnIDs, answerBytes)
	return svc, sessionID
}

func newCountedHistoryPagingService(t *testing.T, turnIDs []string, answerBytes int) (*agentsvc.Service, string, *historyPageTransport) {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := newHistoryPageTransport(turnIDs, answerBytes)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("PagingRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Paging Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-page")
	}); err != nil {
		t.Fatal(err)
	}
	return svc, sess.ID, tr
}

func TestLoadOlderTurnsReturnsNewestOlderPage(t *testing.T) {
	ids := []string{"turn-00", "turn-01", "turn-02", "turn-03", "turn-04", "turn-05", "turn-06", "turn-07"}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-06")
	if err != nil {
		t.Fatal(err)
	}
	if res.HasMore {
		t.Fatalf("expected no more history before turn-06, got %+v", res)
	}
	if len(res.Turns) != 6 || res.Turns[0].TurnID != "turn-00" || res.Turns[5].TurnID != "turn-05" {
		t.Fatalf("unexpected older page: %+v", turnIDs(res.Turns))
	}
	for _, turn := range res.Turns {
		if len(turn.Items) != 2 {
			t.Fatalf("turn %s lost items: %+v", turn.TurnID, turn.Items)
		}
	}
}

// Finding a page costs how far back it is, not how long the session is.
func TestScrollingUpListsTurnsFromTheNewest(t *testing.T) {
	ids := make([]string, 400)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%03d", i)
	}
	svc, sessionID, tr := newCountedHistoryPagingService(t, ids, 16)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-390")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Turns) != 24 || res.Turns[0].TurnID != "turn-366" || res.Turns[23].TurnID != "turn-389" || !res.HasMore {
		t.Fatalf("unexpected older page: %+v", turnIDs(res.Turns))
	}
	if got := tr.listings.Load(); got != 1 {
		t.Fatalf("turn listings = %d, want 1", got)
	}
}

// A page of older turns is the 24 right before the boundary, whole, and
// says when more remain.
func TestLoadOlderTurnsPagesFromTheOldestEnd(t *testing.T) {
	ids := make([]string, 30)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%02d", i)
	}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-29")
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasMore {
		t.Fatal("expected the page to report older history remains")
	}
	if len(res.Turns) != 24 || res.Turns[0].TurnID != "turn-05" || res.Turns[23].TurnID != "turn-28" {
		t.Fatalf("expected turns 05 to 28 adjacent to turn-29, got %+v", turnIDs(res.Turns))
	}
	for _, turn := range res.Turns {
		if len(turn.Items) != 2 {
			t.Fatalf("turn %s lost items: %+v", turn.TurnID, turn.Items)
		}
	}
}

// A page of older turns also ends at its size: heavy turns come fewer to a
// page, the page still ends right before the boundary, and the turns
// before it stay older.
func TestLoadOlderTurnsPageEndsAtItsSize(t *testing.T) {
	ids := make([]string, 30)
	for i := range ids {
		ids[i] = fmt.Sprintf("turn-%02d", i)
	}
	svc, sessionID := newSizedHistoryPagingService(t, ids, 200<<10)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-29")
	if err != nil {
		t.Fatal(err)
	}
	n := len(res.Turns)
	if n < 8 || n > 12 {
		t.Fatalf("page of 200 KiB turns holds %d turns, want about 10 (2 MiB)", n)
	}
	if !res.HasMore || res.Turns[n-1].TurnID != "turn-28" || res.Turns[0].TurnID != fmt.Sprintf("turn-%02d", 29-n) {
		t.Fatalf("expected the %d turns right before turn-29 with more remaining, got %v hasMore=%v", n, turnIDs(res.Turns), res.HasMore)
	}
	for _, turn := range res.Turns {
		if len(turn.Items) != 2 {
			t.Fatalf("turn %s lost items: %+v", turn.TurnID, turn.Items)
		}
	}
}

func TestLoadOlderTurnsUnknownBoundaryReturnsNothing(t *testing.T) {
	ids := []string{"turn-00", "turn-01", "turn-02"}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-missing")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Turns) != 0 || res.HasMore {
		t.Fatalf("expected empty result for an unknown boundary, got %+v", res)
	}
}

func turnIDs(turns []agentproto.HydrateTurn) []string {
	out := make([]string, len(turns))
	for i, t := range turns {
		out[i] = t.TurnID
	}
	return out
}

// An item the session opens with in short, past its size cap, comes back
// whole from one item detail request.
func TestItemDetailPullRecoversWholeItems(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fullAnswer := "# Full verification report\n\n" + strings.Repeat("This is a complete, untruncated analysis paragraph covering `.git/config` and repository status.\n", 9000) // > 600 KiB
	fullCmdOutput := strings.Repeat("PASS: verified package line output\n", 3000)

	rawItems := make([]map[string]any, 0, 42)
	rawItems = append(rawItems, map[string]any{
		"type": "userMessage", "id": "u-1",
		"content": []any{map[string]any{"type": "text", "text": "Check all modules"}},
	})
	for i := range 40 {
		rawItems = append(rawItems, map[string]any{
			"type":             "commandExecution",
			"id":               fmt.Sprintf("cmd-%02d", i),
			"command":          fmt.Sprintf("echo step-%02d", i),
			"cwd":              repoDir,
			"commandActions":   []any{},
			"aggregatedOutput": fullCmdOutput,
			"status":           "completed",
		})
	}
	rawItems = append(rawItems, map[string]any{
		"type": "agentMessage", "id": "a-1", "text": fullAnswer,
	})

	tr := &codexMockTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/read":
			var in struct {
				IncludeTurns bool `json:"includeTurns"`
			}
			_ = json.Unmarshal(req.Params, &in)
			turns := []any{}
			if in.IncludeTurns {
				turns = []any{map[string]any{"id": "turn-pull", "status": "completed", "items": rawItems}}
			}
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "thr-pull", "projectId": nil, "sessionId": "sess-pull", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "historyMode": "paginated",
					"updatedAt": 1700000000, "ephemeral": false, "turns": turns,
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"id": "turn-pull", "status": "completed", "itemsView": "notLoaded", "items": []any{}},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			entries := make([]any, 0, len(rawItems))
			for _, it := range rawItems {
				entries = append(entries, map[string]any{"turnId": "turn-pull", "item": it})
			}
			b, _ := json.Marshal(map[string]any{"data": entries})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("PullRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Pull Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-pull")
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Opening the session shows the >600 KiB answer in short: it passes
	// the per-item text cap.
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	ans := hyd.Turns[0].Items[len(hyd.Turns[0].Items)-1]
	if !ans.DetailTruncated || len(ans.Text) >= len(fullAnswer) {
		t.Fatalf("expected the >600 KiB answer in short on opening, got truncated=%v len=%d", ans.DetailTruncated, len(ans.Text))
	}
	// Long command outputs wait for their step to be opened, so the turn
	// fits one page with every step.
	if n := len(hyd.Turns[0].Items); n != len(rawItems) {
		t.Fatalf("opened with %d of %d items", n, len(rawItems))
	}
	for _, it := range hyd.Turns[0].Items {
		if it.Kind == "command" && (it.Output != "" || !it.HasDetail || !it.DetailTruncated) {
			t.Fatalf("expected %s to open without its output, got %d bytes, truncated=%v", it.ID, len(it.Output), it.DetailTruncated)
		}
	}

	// 2. One item detail request returns every byte of the answer.
	pulled, err := svc.LoadItemDetail(context.Background(), sess.ID, "turn-pull", "a-1")
	if err != nil {
		t.Fatalf("LoadItemDetail(a-1): %v", err)
	}
	if pulled.Item.DetailTruncated || pulled.Item.Text != fullAnswer {
		t.Fatalf("pulled answer mismatch: truncated=%v len=%d want=%d", pulled.Item.DetailTruncated, len(pulled.Item.Text), len(fullAnswer))
	}

	// 3. It also returns command output past the per-item output cap.
	pulledCmd, err := svc.LoadItemDetail(context.Background(), sess.ID, "turn-pull", "cmd-00")
	if err != nil {
		t.Fatalf("LoadItemDetail(cmd-00): %v", err)
	}
	if pulledCmd.Item.Output != fullCmdOutput {
		t.Fatalf("command output = %d bytes, want the full %d", len(pulledCmd.Item.Output), len(fullCmdOutput))
	}
}

func TestLoadOlderTurnsAcrossInFlightLiveTurnBoundary(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("LiveBoundaryRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Live Boundary", "gemini-4-carbon", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.UserSelection = agentproto.NewUserSelectionProfile(agentproto.EngineAntigravity, "gemini-4-carbon", "", "")
		s.SetActiveNativeThreadID("agy-thread-live-boundary")
	}); err != nil {
		t.Fatal(err)
	}

	// 51 persisted turns and a running one: opening the session pages
	// past the persisted turns while the live turn is not persisted yet.
	persisted := make([]agentproto.HydrateTurn, 51)
	for i := range persisted {
		n := i + 1
		persisted[i] = agentproto.HydrateTurn{
			TurnID: fmt.Sprintf("turn-%02d", n),
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: fmt.Sprintf("u-%02d", n), Kind: "user", Text: fmt.Sprintf("question %d", n)},
				{ID: fmt.Sprintf("a-%02d", n), Kind: "assistant", Text: fmt.Sprintf("answer %d", n)},
			},
		}
	}
	svc.TestSaveLocalHistory(agentsvc.TestLocalHistoryNamespaceAntigravity, sess.ID, agentsvc.TestPersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thread-live-boundary",
		Turns:     persisted,
	})

	liveTurnID := "turn-live-3"
	svc.TestInjectStreamState(sess.ID, liveTurnID, "cmd-live", agentproto.TurnItem{
		ID:      "cmd-live",
		Kind:    "command",
		Command: "go test ./...",
		Output:  strings.Repeat("output line\n", 50000),
		Status:  "running",
	})
	svc.TestSetActiveTurn(sess.ID, liveTurnID)

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	last := len(hyd.Turns) - 1
	if len(hyd.Turns) != agentsvc.TestHydrateTurnsPage || hyd.Turns[last].TurnID != liveTurnID || hyd.Turns[0].TurnID != "turn-03" || !hyd.Truncated || hyd.PreviousTurnID != "turn-02" {
		t.Fatalf("expected the latest 50 turns ending at running turn %s, got %d turns %s..%s truncated=%v previous=%q", liveTurnID, len(hyd.Turns), hyd.Turns[0].TurnID, hyd.Turns[last].TurnID, hyd.Truncated, hyd.PreviousTurnID)
	}

	older, err := svc.LoadOlderTurns(context.Background(), sess.ID, liveTurnID)
	if err != nil {
		t.Fatalf("LoadOlderTurns: %v", err)
	}
	if len(older.Turns) != 24 || older.Turns[0].TurnID != "turn-28" || older.Turns[23].TurnID != "turn-51" || !older.HasMore {
		t.Fatalf("expected persisted turns 28 to 51 before the live turn, got %v hasMore=%v", turnIDs(older.Turns), older.HasMore)
	}
}

func TestLoadOlderTurnsCompactsHistoricalTraceInOnePass(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(tmp, "rollout.jsonl")
	rolloutLines := []string{
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":300000,"input_tokens":280000,"output_tokens":20000},"last_token_usage":{"total_tokens":180000,"input_tokens":179000,"output_tokens":1000},"model_context_window":258400}}}`,
		`{"type":"compacted","payload":{"message":"compacted"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","thread_id":"thr-eff","turn_id":"turn-08","started_at_ms":1700000000000,"completed_at_ms":1700000015000,"item":{"type":"ContextCompaction","id":"cmp-08"}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":335000,"input_tokens":280000,"output_tokens":20000},"last_token_usage":{"total_tokens":35000,"input_tokens":0,"output_tokens":0},"model_context_window":258400}}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(rolloutLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	turnIDsList := make([]string, 12)
	for i := range turnIDsList {
		turnIDsList[i] = fmt.Sprintf("turn-%02d", i)
	}
	var turnsListCalls atomic.Int32
	var itemCalls atomic.Int32
	tr := &codexMockTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "thr-eff", "path": rolloutPath, "projectId": nil, "sessionId": "sess-eff",
					"cliVersion": "1.0.0", "createdAt": 1700000000, "cwd": repoDir,
					"modelProvider": "openai", "preview": "", "source": "exec",
					"status": map[string]any{"type": "idle"}, "updatedAt": 1700000000, "ephemeral": false, "turns": []any{},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/turns/list":
			turnsListCalls.Add(1)
			data := make([]any, 0, len(turnIDsList))
			for _, id := range turnIDsList {
				data = append(data, map[string]any{"id": id, "status": "completed", "itemsView": "notLoaded", "items": []any{}})
			}
			b, _ := json.Marshal(map[string]any{"data": listedTurns(req.Params, data)})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			var in struct {
				TurnID string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			itemCalls.Add(1)
			entries := []any{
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
						"type": "commandExecution", "id": "cmd-" + in.TurnID,
						"command": "go test ./...", "cwd": repoDir,
						"commandActions":   []any{},
						"aggregatedOutput": strings.Repeat("build output line\n", 1500),
						"status":           "completed",
					},
				},
			}
			if in.TurnID == "turn-08" {
				entries = append(entries, map[string]any{
					"turnId": in.TurnID,
					"item":   map[string]any{"type": "contextCompaction", "id": "cmp-08"},
				})
			}
			entries = append(entries, map[string]any{
				"turnId": in.TurnID,
				"item": map[string]any{
					"type": "agentMessage", "id": "a-" + in.TurnID,
					"text": "answer " + in.TurnID + " " + strings.Repeat("p", 3072),
				},
			})
			b, _ := json.Marshal(map[string]any{"data": entries})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("EffRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Eff Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-eff")
	}); err != nil {
		t.Fatal(err)
	}

	// The 10 older turns fit one page: one TurnsList pass, every turn's
	// items, command outputs compacted, rollout compaction tokens hydrated.
	res, err := svc.LoadOlderTurns(context.Background(), sess.ID, "turn-10")
	if err != nil {
		t.Fatalf("LoadOlderTurns: %v", err)
	}
	if turnsListCalls.Load() != 1 {
		t.Fatalf("expected single-pass TurnsList (calls=1), got %d", turnsListCalls.Load())
	}
	if gotCalls := itemCalls.Load(); gotCalls != 10 {
		t.Fatalf("expected the items of all 10 older turns, got itemCalls=%d", gotCalls)
	}
	if len(res.Turns) != 10 || res.HasMore {
		t.Fatalf("expected the 10 older turns and no more, got turns=%d hasMore=%v", len(res.Turns), res.HasMore)
	}
	var sawCompaction bool
	for _, turn := range res.Turns {
		for _, it := range turn.Items {
			if it.Kind == "command" {
				if !it.HasDetail || !it.DetailTruncated || it.Output != "" {
					t.Fatalf("expected historical command output compacted with HasDetail: %+v", it)
				}
			}
			if it.Kind == "compaction" && it.ID == "cmp-08" {
				sawCompaction = true
				if it.CompactedFromTokens != 180000 || it.CompactedToTokens != 35000 || it.DurationMs != 15000 {
					t.Fatalf("expected rollout compaction stats hydrated on older turn, got %+v", it)
				}
			}
		}
	}
	if !sawCompaction {
		t.Fatalf("expected turn-08 compaction item in returned slice: %+v", turnIDs(res.Turns))
	}
}

// Opening a session sends its latest 50 turns whole and marks where the
// earlier ones continue; a shorter session goes whole with nothing marked.
func TestPageHydrateResultKeepsTheLatestTurnsWhole(t *testing.T) {
	turns := make([]agentproto.HydrateTurn, 60)
	for i := range turns {
		turns[i] = agentproto.HydrateTurn{TurnID: fmt.Sprintf("turn-%02d", i), Status: "completed", Items: []agentproto.TurnItem{
			{ID: fmt.Sprintf("cmd-%02d", i), Kind: "command", Output: strings.Repeat("build output line\n", 300)},
		}}
	}
	res := agentproto.HydrateResult{Turns: turns}
	agentsvc.TestPageHydrateResult(&res)
	if len(res.Turns) != agentsvc.TestHydrateTurnsPage || res.Turns[0].TurnID != "turn-10" || !res.Truncated || res.PreviousTurnID != "turn-09" {
		t.Fatalf("got %d turns from %s, truncated=%v previous=%q; want the latest 50 from turn-10", len(res.Turns), res.Turns[0].TurnID, res.Truncated, res.PreviousTurnID)
	}
	if res.HasEarlierTurns == nil || !*res.HasEarlierTurns {
		t.Fatal("expected earlier turns marked")
	}
	for _, turn := range res.Turns {
		if it := turn.Items[0]; it.Output != "" || !it.HasDetail || !it.DetailTruncated {
			t.Fatalf("turn %s kept a long output: truncated=%v output %d bytes", turn.TurnID, it.DetailTruncated, len(it.Output))
		}
	}
	if turns[10].Items[0].Output == "" {
		t.Fatal("the turns given must be left as they are")
	}

	short := agentproto.HydrateResult{Turns: turns[:3]}
	agentsvc.TestPageHydrateResult(&short)
	if len(short.Turns) != 3 || short.Truncated || short.HasEarlierTurns != nil {
		t.Fatalf("short session changed: %d turns, truncated=%v", len(short.Turns), short.Truncated)
	}
}

// Outputs a step shows without opening it, or is still writing, travel with
// it, as short ones do.
func TestDeferLargeOutputsKeepsWhatShows(t *testing.T) {
	long := strings.Repeat("x", 8<<10)
	turns := []agentproto.HydrateTurn{{TurnID: "t", Items: []agentproto.TurnItem{
		{ID: "short", Kind: "command", Status: "completed", Output: "ok"},
		{ID: "running", Kind: "command", Status: "running", Output: long},
		{ID: "typed", Kind: "command", Status: "completed", Source: "user_shell", Output: long},
		{ID: "tool", Kind: "mcp_tool", Status: "completed", Output: long},
		{ID: "long", Kind: "command", Status: "completed", Output: long},
	}}}
	got := agentsvc.DeferLargeOutputs(turns)[0].Items
	for _, it := range got[:4] {
		if it.Output == "" || it.DetailTruncated {
			t.Fatalf("%s lost its output", it.ID)
		}
	}
	if got[4].Output != "" || !got[4].DetailTruncated {
		t.Fatalf("long output travelled: %d bytes", len(got[4].Output))
	}
}

// sizedTurns makes n turns whose reply is size bytes long.
func sizedTurns(n, size int) []agentproto.HydrateTurn {
	turns := make([]agentproto.HydrateTurn, n)
	for i := range turns {
		turns[i] = agentproto.HydrateTurn{TurnID: fmt.Sprintf("turn-%02d", i), Status: "completed", Items: []agentproto.TurnItem{
			{ID: fmt.Sprintf("a-%02d", i), Kind: "assistant", Text: strings.Repeat("x", size)},
		}}
	}
	return turns
}

// A page ends at its size: a session of heavy turns opens with the newest
// few, whole, and the rest comes as older pages. Opening it never sends the
// many megabytes that a slow road cannot carry in one piece.
func TestPageHydrateResultEndsAPageAtItsSize(t *testing.T) {
	turns := sizedTurns(40, 100<<10)
	res := agentproto.HydrateResult{Turns: turns}
	agentsvc.TestPageHydrateResult(&res)

	n := len(res.Turns)
	if n < 15 || n >= 25 {
		t.Fatalf("page of 100 KiB turns holds %d turns, want about 20 (2 MiB)", n)
	}
	if last := res.Turns[n-1].TurnID; last != "turn-39" {
		t.Fatalf("page ends at %s, want the newest turn-39", last)
	}
	first := fmt.Sprintf("turn-%02d", 40-n)
	if res.Turns[0].TurnID != first || res.PreviousTurnID != fmt.Sprintf("turn-%02d", 40-n-1) {
		t.Fatalf("page starts at %s with previous %q, want to start at %s", res.Turns[0].TurnID, res.PreviousTurnID, first)
	}
	if !res.Truncated || res.HasEarlierTurns == nil || !*res.HasEarlierTurns {
		t.Fatal("earlier turns not marked")
	}
	raw, err := json.Marshal(res.Turns)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > agentsvc.TestPageBytes+(100<<10) {
		t.Fatalf("page is %d bytes, over the %d byte size", len(raw), agentsvc.TestPageBytes)
	}
	for _, turn := range res.Turns {
		if len(turn.Items[0].Text) != 100<<10 {
			t.Fatalf("turn %s cut to %d bytes", turn.TurnID, len(turn.Items[0].Text))
		}
	}
}

// A turn larger than a page is never cut and never left out: it is the
// page, alone, and the turns before it follow as older pages.
func TestPageHydrateResultSendsAnOversizedNewestTurnWhole(t *testing.T) {
	turns := sizedTurns(5, 1<<10)
	turns[4] = sizedTurns(1, 3*agentsvc.TestPageBytes)[0]
	turns[4].TurnID = "turn-04"
	res := agentproto.HydrateResult{Turns: turns}
	agentsvc.TestPageHydrateResult(&res)
	if len(res.Turns) != 1 || res.Turns[0].TurnID != "turn-04" || len(res.Turns[0].Items[0].Text) != 3*agentsvc.TestPageBytes {
		t.Fatalf("page holds %d turns, want the oversized newest turn alone and whole", len(res.Turns))
	}
	if res.PreviousTurnID != "turn-03" || !res.Truncated {
		t.Fatalf("previous %q truncated=%v, want turn-03 and truncated", res.PreviousTurnID, res.Truncated)
	}
}

// The turn before a page is the one the page's previous_turn_id names, so
// paging backwards from the end reaches every turn once, in order.
func TestPageStartWalksEverySessionTurnOnce(t *testing.T) {
	turns := sizedTurns(130, 90<<10)
	turns[40] = sizedTurns(1, 3*agentsvc.TestPageBytes)[0]
	turns[40].TurnID = "turn-40"
	end, pages, seen := len(turns), 0, 0
	for end > 0 {
		start := agentsvc.TestPageStart(turns[:end], 24)
		if start >= end {
			t.Fatalf("page %d from %d does not move back", pages, end)
		}
		if end-start > 24 {
			t.Fatalf("page %d holds %d turns, over 24", pages, end-start)
		}
		seen += end - start
		end = start
		pages++
	}
	if seen != len(turns) {
		t.Fatalf("pages held %d turns, want %d", seen, len(turns))
	}
}
