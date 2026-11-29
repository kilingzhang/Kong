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
	"strconv"
	"strings"
	"testing"
)

type historyPageTransport struct {
	codexMockTransport
	turnIDs []string
}

func newHistoryPageTransport(turnIDs []string) *historyPageTransport {
	tr := &historyPageTransport{turnIDs: turnIDs}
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
		var in struct {
			Cursor        string `json:"cursor"`
			Limit         uint32 `json:"limit"`
			ItemsView     string `json:"itemsView"`
			SortDirection string `json:"sortDirection"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		if in.SortDirection == "desc" {
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("unexpected desc request")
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
		for _, id := range h.turnIDs[start:end] {
			items := []any{}
			if full {
				items = []any{
					map[string]any{
						"type": "userMessage", "id": "u-" + id,
						"content": []any{map[string]any{"type": "text", "text": "prompt " + id}},
					},
					map[string]any{
						"type": "agentMessage", "id": "a-" + id,
						"text": "answer " + id + " " + strings.Repeat("z", 2048),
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
						"text": "answer " + in.TurnID + " " + strings.Repeat("z", 2048),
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
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := newHistoryPageTransport(turnIDs)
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
	return svc, sess.ID
}

func TestLoadOlderTurnsReturnsNewestOlderPage(t *testing.T) {
	ids := []string{"turn-00", "turn-01", "turn-02", "turn-03", "turn-04", "turn-05", "turn-06", "turn-07"}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-06", 0)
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

func TestLoadOlderTurnsTrimsFromOldestEnd(t *testing.T) {
	ids := []string{"turn-00", "turn-01", "turn-02", "turn-03", "turn-04", "turn-05", "turn-06", "turn-07"}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-06", 4*1024)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasMore {
		t.Fatal("expected the trimmed page to report older history remains")
	}
	if len(res.Turns) == 0 || res.Turns[len(res.Turns)-1].TurnID != "turn-05" {
		t.Fatalf("expected the page to stay adjacent to turn-06, got %+v", turnIDs(res.Turns))
	}
}

func TestLoadOlderTurnsUnknownBoundaryReturnsNothing(t *testing.T) {
	ids := []string{"turn-00", "turn-01", "turn-02"}
	svc, sessionID := newHistoryPagingService(t, ids)

	res, err := svc.LoadOlderTurns(context.Background(), sessionID, "turn-missing", 0)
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

func TestTrimSingleLargeTurnPreservesFullProseAndCompactions(t *testing.T) {
	wantUser := "Clean up the workspace and translate anything that can be translated."
	wantAnswer := "**Repository status**\n- `main` has no commits yet: 0 commits.\n- No commit or branch was created. Personal submodule entries were cleared, and `.git/modules/example` no longer exists.\n\n" +
		strings.Repeat("- Completed module cleanup and regression verification.\n", 60)

	items := make([]agentproto.TurnItem, 0, 740)
	items = append(items, agentproto.TurnItem{ID: "u-3", Kind: "user", Text: wantUser, Status: "completed"})
	for i := range 730 {
		switch {
		case i == 120 || i == 380 || i == 610:
			items = append(items, agentproto.TurnItem{
				ID:                  fmt.Sprintf("cmp-%d", i),
				Kind:                "compaction",
				Status:              "completed",
				CompactedFromTokens: 272000,
				CompactedToTokens:   32500,
				DurationMs:          53000,
			})
		case i%3 == 0:
			items = append(items, agentproto.TurnItem{
				ID:             fmt.Sprintf("th-%03d", i),
				Kind:           "thought",
				ThoughtSummary: "Checking repository references and test fixtures.",
				ThoughtText:    strings.Repeat("Detailed reasoning trace line for step.\n", 180),
				DurationMs:     4000,
				Status:         "completed",
			})
		case i%7 == 0:
			items = append(items, agentproto.TurnItem{
				ID:   fmt.Sprintf("fc-%03d", i),
				Kind: "file_change",
				Changes: []agentproto.FileChangeMeta{{
					Path:      fmt.Sprintf("internal/pkg/file_%03d.go", i),
					Kind:      "update",
					Additions: 14,
					Deletions: 5,
					Diff:      "@@ -1,5 +1,14 @@\n" + strings.Repeat("+added line content\n", 120),
				}},
				Status: "completed",
			})
		default:
			items = append(items, agentproto.TurnItem{
				ID:         fmt.Sprintf("cmd-%03d", i),
				Kind:       "command",
				Command:    fmt.Sprintf("go test ./internal/pkg_%03d", i),
				Output:     strings.Repeat("ok  \tkong/internal/pkg\t0.123s\n", 300),
				DurationMs: 1200,
				Status:     "completed",
			})
		}
	}
	items = append(items, agentproto.TurnItem{ID: "a-3", Kind: "assistant", Text: wantAnswer, Status: "completed"})

	res := agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-heavy", Status: "idle"},
		Turns: []agentproto.HydrateTurn{{
			TurnID:     "turn-heavy",
			Status:     "completed",
			DurationMs: 4072330,
			Items:      items,
		}},
	}
	agentsvc.TestTrimHydrateResultToBudget(&res, agentsvc.TestOlderTurnsBudgetBytes)

	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > agentsvc.TestOlderTurnsBudgetBytes {
		t.Fatalf("trimmed turn = %d bytes, want <= %d", len(encoded), agentsvc.TestOlderTurnsBudgetBytes)
	}
	gotTurn := res.Turns[0]
	if gotTurn.ItemsTruncated || gotTurn.OmittedItems != 0 {
		t.Fatalf("expected all 732 items kept without dropping trace steps, got truncated=%v omitted=%d", gotTurn.ItemsTruncated, gotTurn.OmittedItems)
	}
	if len(gotTurn.Items) != len(items) {
		t.Fatalf("item count = %d, want %d", len(gotTurn.Items), len(items))
	}
	if gotTurn.Items[0].Text != wantUser || gotTurn.Items[0].DetailTruncated {
		t.Fatalf("user prompt mutated: truncated=%v text=%q", gotTurn.Items[0].DetailTruncated, gotTurn.Items[0].Text)
	}
	last := gotTurn.Items[len(gotTurn.Items)-1]
	if last.Text != wantAnswer || last.DetailTruncated {
		t.Fatalf("assistant answer truncated: detailTruncated=%v gotLen=%d wantLen=%d", last.DetailTruncated, len(last.Text), len(wantAnswer))
	}
	compactions := 0
	truncatedTools := 0
	for _, it := range gotTurn.Items {
		if it.Kind == "compaction" {
			compactions++
		}
		if (it.Kind == "command" || it.Kind == "file_change") && it.DetailTruncated {
			truncatedTools++
			if !it.HasDetail {
				t.Fatalf("expected HasDetail preserved on stripped %s item %s", it.Kind, it.ID)
			}
		}
	}
	if compactions != 3 {
		t.Fatalf("compaction count = %d, want 3", compactions)
	}
	if truncatedTools == 0 {
		t.Fatal("expected folded tool items to be marked DetailTruncated for on-demand pull")
	}
	if res.HasEarlierTurns == nil || *res.HasEarlierTurns {
		t.Fatalf("single trimmed turn must not claim earlier turns exist: %+v", res.HasEarlierTurns)
	}
}

func TestLoadTurnItemsAndItemDetailPullRecovery(t *testing.T) {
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

	// 1. Initial hydrate caps >600 KiB answer below hydrateBudgetBytes and marks DetailTruncated=true.
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	ans := hyd.Turns[0].Items[len(hyd.Turns[0].Items)-1]
	if !ans.DetailTruncated || len(ans.Text) >= len(fullAnswer) {
		t.Fatalf("expected oversized >600 KiB answer marked DetailTruncated on initial hydrate, got truncated=%v len=%d", ans.DetailTruncated, len(ans.Text))
	}

	// 2. Chunked LoadItemDetail pulls every byte of the >600 KiB answer across small chunks.
	var assembled []byte
	for offset := 0; ; {
		chunk, cErr := svc.LoadItemDetail(context.Background(), sess.ID, "turn-pull", "a-1", offset, 64*1024)
		if cErr != nil {
			t.Fatalf("LoadItemDetail(offset=%d): %v", offset, cErr)
		}
		assembled = append(assembled, chunk.Chunk...)
		if !chunk.HasMore {
			break
		}
		offset = chunk.NextOffset
	}
	var pulledAns agentproto.TurnItem
	if err := json.Unmarshal(assembled, &pulledAns); err != nil {
		t.Fatalf("unmarshal pulled answer: %v", err)
	}
	if pulledAns.DetailTruncated || pulledAns.Text != fullAnswer {
		t.Fatalf("pulled answer mismatch: truncated=%v len=%d want=%d", pulledAns.DetailTruncated, len(pulledAns.Text), len(fullAnswer))
	}

	// 3. LoadItemDetail also recovers stripped command output.
	cmdChunk, err := svc.LoadItemDetail(context.Background(), sess.ID, "turn-pull", "cmd-00", 0, 512*1024)
	if err != nil || cmdChunk.HasMore {
		t.Fatalf("LoadItemDetail(cmd-00): err=%v hasMore=%v", err, cmdChunk.HasMore)
	}
	var pulledCmd agentproto.TurnItem
	if err := json.Unmarshal(cmdChunk.Chunk, &pulledCmd); err != nil {
		t.Fatal(err)
	}
	if pulledCmd.Output == "" {
		t.Fatal("expected full command output recovered via LoadItemDetail")
	}

	// 4. LoadTurnItems pages omitted middle steps in exact chronological order under a tight budget.
	tight := agentproto.HydrateResult{
		Session: sess,
		Turns:   []agentproto.HydrateTurn{agentsvc.TestCloneTurnForBudget(hyd.Turns[0])},
	}
	// Replace oversized answer with normal prose so tight budget exercises Phase 2 middle-step omission.
	tight.Turns[0].Items[len(tight.Turns[0].Items)-1].Text = "Final short summary."
	tight.Turns[0].Items[len(tight.Turns[0].Items)-1].DetailTruncated = false
	agentsvc.TestTrimHydrateResultToBudget(&tight, 3*1024)
	if !tight.Turns[0].ItemsTruncated || tight.Turns[0].OmittedItems <= 0 || tight.Turns[0].OmittedBefore == "" {
		t.Fatalf("expected middle steps omitted under 3 KiB budget, got %+v", tight.Turns[0])
	}

	var tailIDs []string
	for _, it := range tight.Turns[0].Items {
		if it.Kind == "command" {
			tailIDs = append(tailIDs, it.ID)
		}
	}
	beforeID := tight.Turns[0].OmittedBefore
	var recovered []string
	for guard := 0; guard < 50; guard++ {
		page, pErr := svc.LoadTurnItems(context.Background(), sess.ID, "turn-pull", beforeID, 2*1024)
		if pErr != nil {
			t.Fatalf("LoadTurnItems: %v", pErr)
		}
		pageIDs := make([]string, 0, len(page.Items))
		for _, it := range page.Items {
			pageIDs = append(pageIDs, it.ID)
		}
		recovered = append(pageIDs, recovered...)
		if !page.HasMore {
			break
		}
		beforeID = page.OmittedBefore
	}
	allCommands := append(recovered, tailIDs...)
	if len(allCommands) != 40 {
		t.Fatalf("recovered %d commands, want 40: %v", len(allCommands), allCommands)
	}
	for i := range 40 {
		wantID := fmt.Sprintf("cmd-%02d", i)
		if allCommands[i] != wantID {
			t.Fatalf("chronological order mismatch at %d: got %s, want %s", i, allCommands[i], wantID)
		}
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

	svc.TestSaveLocalHistory(agentsvc.TestLocalHistoryNamespaceAntigravity, sess.ID, agentsvc.TestPersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thread-live-boundary",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: "first question"},
					{ID: "a-1", Kind: "assistant", Text: "first answer"},
				},
			},
			{
				TurnID: "turn-2",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-2", Kind: "user", Text: "second question"},
					{ID: "a-2", Kind: "assistant", Text: "second answer"},
				},
			},
		},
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
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != liveTurnID || !hyd.Truncated {
		t.Fatalf("expected initial hydrate trimmed to running turn %s, got turns=%d truncated=%v", liveTurnID, len(hyd.Turns), hyd.Truncated)
	}

	older, err := svc.LoadOlderTurns(context.Background(), sess.ID, liveTurnID, 0)
	if err != nil {
		t.Fatalf("LoadOlderTurns: %v", err)
	}
	if len(older.Turns) != 2 || older.Turns[0].TurnID != "turn-1" || older.Turns[1].TurnID != "turn-2" || older.HasMore {
		t.Fatalf("expected persisted turns [turn-1, turn-2] before live turn, got %+v", older)
	}
}
