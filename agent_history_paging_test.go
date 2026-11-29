package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"os"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestAgentOlderTurnsPrependAndControlState(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("paging-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Paging Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-new"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "u-new", TurnID: "turn-new", Kind: "user", Text: "newest prompt",
	}}
	sv.RebuildItemIndexes()
	tt.Frame()

	if !tt.HasText("Load earlier turns") {
		t.Fatal("expected the load-earlier control for a truncated timeline")
	}

	sv.OlderPull.OlderBusy = true
	tt.Frame()
	if !tt.HasText("Loading earlier turns…") {
		t.Fatal("expected the busy label while older turns load")
	}
	sv.OlderPull.OlderBusy = false

	a.chatCtrl().ApplyAgentOlderTurns(sess.ID, agentproto.OlderTurnsResult{
		Turns: []agentproto.HydrateTurn{{
			TurnID:        "turn-old",
			Status:        "completed",
			DurationMs:    61000,
			CompletedAtMs: 1700000061000,
			Items: []agentproto.TurnItem{
				{ID: "u-old", Kind: "user", Text: "oldest prompt"},
				{ID: "a-old", Kind: "assistant", Text: "oldest answer"},
			},
		}},
		HasMore: false,
	})
	tt.Frame()

	if !tt.HasText("oldest prompt") || !tt.HasText("oldest answer") || !tt.HasText("newest prompt") {
		t.Fatal("expected older turns prepended above the newest prompt")
	}
	if len(sv.Items) != 3 || sv.Items[0].ID != "u-old" || sv.Items[2].ID != "u-new" {
		t.Fatalf("unexpected item order after prepend: %+v", agentItemIDsForTest(sv.Items))
	}
	if sv.OlderPull.OldestLoadedTurnID != "turn-old" {
		t.Fatalf("expected oldest loaded turn to advance, got %q", sv.OlderPull.OldestLoadedTurnID)
	}
	if sv.Truncated {
		t.Fatal("expected the control to disappear once the oldest page is loaded")
	}
	if sv.Disclosures.TurnDurationMs["turn-old"] != 61000 {
		t.Fatalf("expected older turn duration preserved, got %d", sv.Disclosures.TurnDurationMs["turn-old"])
	}
	if tt.HasText("Load earlier turns") {
		t.Fatal("load-earlier control should be gone when no older history remains")
	}
}

func TestAgentErrIsMethodNotFound(t *testing.T) {
	if !chat.AgentErrIsMethodNotFound(&kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Status: 404, Message: "unknown method"}) {
		t.Fatal("expected the structured method_not_found error to be detected")
	}
	if chat.AgentErrIsMethodNotFound(&kongproto.APIError{Code: kongproto.ErrCodeTimeout, Status: 504}) {
		t.Fatal("a timeout must stay a normal error")
	}
	if chat.AgentErrIsMethodNotFound(errors.New("unknown method")) {
		t.Fatal("an unstructured error must not be mistaken for method_not_found")
	}
}

func TestAgentOlderTurnsUnsupportedServerShowsHintAndRecovers(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("paging-unsupported", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Paging Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-new"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "u-new", TurnID: "turn-new", Kind: "user", Text: "newest prompt",
	}}
	sv.RebuildItemIndexes()
	// Simulate a server build that predates codex.session.older_turns.
	a.server.Gen = 3
	sv.OlderPull.OlderUnsupportedGen = 3
	tt.Frame()

	a.shell().Toasts.Pending = nil
	r, ok := tt.Find("Load earlier turns")
	if !ok {
		t.Fatalf("missing the load-earlier control, texts=%v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Frame()
	if sv.OlderPull.OlderBusy {
		t.Fatal("clicking the control against an old server must not start a request")
	}
	if !tt.HasText("The Kong server needs to update before earlier turns can load.") {
		t.Fatalf("expected a server-update hint instead of a raw 404, texts=%v toasts=%v", tt.Texts(), pendingToastTexts(a))
	}
	if !a.chatCtrl().AgentOlderUnsupported(sess.ID, sv) {
		t.Fatal("expected the current server generation to be marked unsupported")
	}

	// A server restart bumps the generation, which clears the stale state so
	// the control and the scroll trigger work again without a new session.
	a.server.Gen = 4
	if a.chatCtrl().AgentOlderUnsupported(sess.ID, sv) {
		t.Fatal("older-turn support should recover after the server reconnects")
	}
}

func agentItemIDsForTest(items []*chat.AgentRenderItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != nil {
			out = append(out, item.ID)
		}
	}
	return out
}

func TestAgentPullFallbackAutoRecoversProseToolStepsAndOmittedSteps(t *testing.T) {
	fullAnswer := "Repository status: no commit or branch was created. Personal submodule entries were cleared, and all checks passed."
	fullCmdOutput := "PASS: TestCodexPullFallback Verified Output Line 1\nPASS: Line 2"

	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/list":
			thr := mockThreadPayload("thr-ui-pull", h.repoDir)
			thr["name"] = "Repository status review"
			b, _ := json.Marshal(map[string]any{"data": []any{thr}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			thr := mockThreadPayload("thr-ui-pull", h.repoDir)
			thr["historyMode"] = "paginated"
			thr["turns"] = []any{}
			b, _ := json.Marshal(map[string]any{"thread": thr})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"turnId": "turn-pull",
						"item": map[string]any{
							"type": "userMessage", "id": "u-pull",
							"content": []any{map[string]any{"type": "text", "text": "Clean up the workspace and translate anything that can be translated."}},
						},
					},
					map[string]any{
						"turnId": "turn-pull",
						"item": map[string]any{
							"type": "commandExecution", "id": "cmd-01",
							"command": "git status --short", "cwd": h.repoDir,
							"commandActions": []any{}, "aggregatedOutput": "M codex_client.go", "status": "completed",
						},
					},
					map[string]any{
						"turnId": "turn-pull",
						"item": map[string]any{
							"type": "commandExecution", "id": "cmd-02",
							"command": "go test ./internal/codexsvc", "cwd": h.repoDir,
							"commandActions": []any{}, "aggregatedOutput": fullCmdOutput, "status": "completed",
						},
					},
					map[string]any{
						"turnId": "turn-pull",
						"item": map[string]any{
							"type": "agentMessage", "id": "a-pull", "text": fullAnswer,
						},
					},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.SyncExternalThreads(context.Background(), proj.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Sessions) == 0 {
		t.Fatal("expected synced thr-ui-pull session")
	}
	sess := snap.Sessions[0]
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// Seed an already-loaded full older turn to verify contiguous preservation across re-hydrate.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Truncated = false
	sv.OlderPull.OldestLoadedTurnID = "turn-prev"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-prev", TurnID: "turn-prev", Kind: "user", Text: "Check the repository status first.", Completed: true, Status: "completed"},
		{ID: "a-prev", TurnID: "turn-prev", Kind: "assistant", Text: "Remove the root instruction file, then move signing configuration to environment variables.", Completed: true, Status: "completed"},
	}
	sv.RebuildItemIndexes()

	hasEarlier := true
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session:         sess,
		Truncated:       true,
		HasEarlierTurns: &hasEarlier,
		PreviousTurnID:  "turn-prev",
		Turns: []agentproto.HydrateTurn{{
			TurnID:         "turn-pull",
			Status:         "completed",
			DurationMs:     45000,
			ItemsTruncated: true,
			OmittedItems:   1,
			OmittedBefore:  "cmd-02",
			Items: []agentproto.TurnItem{
				{ID: "u-pull", Kind: "user", Text: "Clean up the workspace and translate anything that can be translated.", Status: "completed"},
				{ID: "cmd-02", Kind: "command", Command: "go test ./internal/codexsvc", Output: "", Status: "completed", DurationMs: 2000, DetailTruncated: true, HasDetail: true},
				{ID: "a-pull", Kind: "assistant", Text: "Repository status: no commit or branch was created. Pe\n…", Status: "completed", DetailTruncated: true},
			},
		}},
	})
	tt.Frame()

	// 1. Contiguous earlier turn must stay preserved in memory.
	if len(sv.Items) < 5 || sv.Items[0].ID != "u-prev" || sv.Items[1].ID != "a-prev" {
		t.Fatalf("expected contiguous older turn preserved across re-hydrate, got %v", agentItemIDsForTest(sv.Items))
	}

	// 2. Truncated assistant answer auto-pulls full text in background.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		ans := sv.LookupRenderItem("turn-pull", "a-pull")
		if ans != nil && !ans.DetailMeta.DetailTruncated && strings.Contains(ans.Text, "all checks passed") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	ans := sv.LookupRenderItem("turn-pull", "a-pull")
	if ans == nil || ans.DetailMeta.DetailTruncated || ans.Text != fullAnswer {
		t.Fatalf("expected assistant answer auto-pulled to full text, got %+v", ans)
	}
	if !tt.HasText("Remove the root instruction file, then move signing configuration to environment variables.") {
		t.Fatalf("expected preserved earlier answer visible, texts=%v", tt.Texts())
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "pull-fallback-before-steps.png", tt)
	}

	// 3. Omitted step divider renders in zh-Hans and pulls cmd-01 in chronological order on click.
	omittedBtn, ok := tt.Find("加载更早的 1 个步骤")
	if !ok {
		t.Fatalf("expected omitted steps divider in zh-Hans, texts=%v", tt.Texts())
	}
	tt.ClickAt(omittedBtn.X+omittedBtn.W/2, omittedBtn.Y+omittedBtn.H/2)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if sv.LookupRenderItem("turn-pull", "cmd-01") != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if gotIDs := agentItemIDsForTest(sv.Items); strings.Join(gotIDs, ",") != "u-prev,a-prev,u-pull,cmd-01,cmd-02,a-pull" {
		t.Fatalf("expected cmd-01 spliced chronologically before cmd-02, got %v", gotIDs)
	}
	if tt.HasText("加载更早的 1 个步骤") {
		t.Fatal("expected omitted steps divider cleared after loading all omitted steps")
	}

	// 4. Expanding Worked-for and clicking stripped cmd-02 pulls its full output; also verify Animation Style: Off.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	workedRect, ok := tt.Find("工作了 2s")
	if !ok {
		t.Fatalf("missing Worked-for disclosure row, texts=%v", tt.Texts())
	}
	tt.ClickAt(workedRect.X+workedRect.W/2, workedRect.Y+workedRect.H/2)
	tt.Frame()
	tt.Frame()

	cmdRect, ok := tt.Find("已执行 go test ./internal/codexsvc")
	if !ok {
		t.Fatalf("missing cmd-02 row inside expanded trace, texts=%v", tt.Texts())
	}
	tt.ClickAt(cmdRect.X+cmdRect.W/2, cmdRect.Y+cmdRect.H/2)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		cmd2 := sv.LookupRenderItem("turn-pull", "cmd-02")
		if cmd2 != nil && !cmd2.DetailMeta.DetailTruncated && strings.Contains(cmd2.Output, "Verified Output Line 1") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cmd2 := sv.LookupRenderItem("turn-pull", "cmd-02")
	if cmd2 == nil || cmd2.DetailMeta.DetailTruncated || cmd2.Output != fullCmdOutput {
		t.Fatalf("expected cmd-02 output pulled on expand, got %+v", cmd2)
	}

	// 5. Manual retry button recovers when an item previously failed auto-pull (tested in English too).
	a.prefs.Interface.Language = "en"
	ans.Text = "Truncated fallback\n…"
	ans.DetailMeta.DetailTruncated = true
	ans.DetailMeta.DetailError = true
	sv.ContentSeq++
	tt.Frame()

	retryRect, ok := tt.Find("Load full content")
	if !ok {
		t.Fatalf("expected manual Load full content retry button, texts=%v", tt.Texts())
	}
	tt.ClickAt(retryRect.X+retryRect.W/2, retryRect.Y+retryRect.H/2)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !ans.DetailMeta.DetailTruncated && ans.Text == fullAnswer {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if ans.DetailMeta.DetailTruncated || ans.Text != fullAnswer {
		t.Fatalf("expected manual retry click to pull full answer, got truncated=%v text=%q", ans.DetailMeta.DetailTruncated, ans.Text)
	}
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		writeRender(t, renderDir, "pull-fallback-recovered.png", tt)
	}
}

func TestAgentOlderTurnsPreservesTruncatedWhenActiveBoundaryNotPersistedYet(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("paging-live-boundary", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Live Boundary Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Truncated = true
	sv.ActiveTurnID = "turn-live"
	sv.OlderPull.OldestLoadedTurnID = "turn-live"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "cmd-live", TurnID: "turn-live", Kind: "command", Command: "echo running", Status: "running",
	}}
	sv.RebuildItemIndexes()
	tt.Frame()

	// Simulate an older server returning empty turns before turn-live is flushed to disk.
	a.chatCtrl().ApplyAgentOlderTurns(sess.ID, agentproto.OlderTurnsResult{Turns: nil, HasMore: false})
	tt.Frame()

	if !sv.Truncated {
		t.Fatal("expected sv.Truncated preserved while oldestLoadedTurnID is still the active turn")
	}
	if !sv.OlderAutoDeferred() {
		t.Fatal("expected automatic scroll-top retry deferred while the same turn remains active")
	}
	if !tt.HasText("Load earlier turns") {
		t.Fatal("expected Load earlier turns button to remain visible")
	}

	// Once the active turn completes, olderAutoDeferred clears automatically.
	sv.ActiveTurnID = ""
	if sv.OlderAutoDeferred() {
		t.Fatal("expected olderAutoDeferred to clear once activeTurnID ends")
	}
}
