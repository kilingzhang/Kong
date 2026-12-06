//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestTurnTriageStoresReplyMarkdownBesidePlainDigest(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, _ := svc.AddProject("TriageDigest", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})

	const reply = "**先说明计算方式**：示例机网卡上的收发都会统计\n\n- 入 26.2 GB\n- 出 26.3 GB"
	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
		TurnID:            "t1",
		Status:            "completed",
		AssistantText:     "先对账\n\n" + reply,
		AssistantItemText: reply,
	})
	got, _, _ := svc.store.FindSession(sess.ID)
	if got.Triage == nil || got.Triage.SummaryMarkdown != reply {
		t.Fatalf("the final reply item must be the Markdown digest, got %+v", got.Triage)
	}
	if want := "先对账 · 先说明计算方式：示例机网卡上的收发都会统计 · - 入 26.2 GB"; got.Triage.Summary != want {
		t.Fatalf("the plain digest must drop Markdown markers, got %q", got.Triage.Summary)
	}

	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{TurnID: "t2", Status: "completed", AssistantText: "only **streamed** text"})
	got, _, _ = svc.store.FindSession(sess.ID)
	if got.Triage.SummaryMarkdown != "only **streamed** text" {
		t.Fatalf("without a reply item the streamed text is the digest source, got %q", got.Triage.SummaryMarkdown)
	}

	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{TurnID: "t3", Status: "failed", ErrorText: "exit status 1", AssistantItemText: "**partial**"})
	got, _, _ = svc.store.FindSession(sess.ID)
	if got.Triage.Summary != "exit status 1" || got.Triage.SummaryMarkdown != "" {
		t.Fatalf("a failed turn digests its error as plain text, got %+v", got.Triage)
	}

	sess, _, err = svc.store.UpdateSession(sess.ID, func(current *agentproto.Session) {
		current.Triage = &agentproto.SessionTriageState{LoopAlert: &agentproto.SessionLoopAlert{Kind: "repeat", Reason: "repeating the same edit"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{TurnID: "t4", Status: "interrupted", AssistantItemText: "**stuck** reply"})
	got, _, _ = svc.store.FindSession(sess.ID)
	if got.Triage.Summary != "repeating the same edit" || got.Triage.SummaryMarkdown != "" {
		t.Fatalf("a loop alert digests its reason as plain text, got %+v", got.Triage)
	}
}

func TestActiveTurnTrackingSeparatesAssistantItems(t *testing.T) {
	t.Parallel()

	var tr activeTurnTracking
	tr.appendAssistantDelta("c1", "first **commentary**")
	tr.appendAssistantDelta("c1", " continues")
	tr.appendAssistantDelta("", "same item")
	tr.appendAssistantDelta("a1", "**reply** line\n- item")
	if want := "first **commentary** continuessame item\n\n**reply** line\n- item"; tr.assistantText.String() != want {
		t.Fatalf("assistant items must be separated by a blank line, got %q", tr.assistantText.String())
	}
}

func TestHydrateBackfillsTriageSummaryMarkdownWithoutTouchingIndexOrder(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, _ := svc.AddProject("DigestBackfill", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineFake})
	sess, _, err = svc.store.UpdateSession(sess.ID, func(current *agentproto.Session) {
		current.UserSelection = agentproto.ExecutionProfile{Driver: agentproto.EngineFake}
		current.BindProviderThread(agentproto.EngineFake, "", "", "thread-1", current.UpdatedAt)
		current.Triage = &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI, Summary: "legacy digest **with markers**", TurnID: "turn-1"}
	})
	if err != nil {
		t.Fatal(err)
	}
	const reply = "**final** reply\n\n- item"
	svc.SaveLocalHistory(LocalHistoryNamespaceFake, sess.ID, PersistedSessionHistory{
		SessionID: sess.ID, ThreadID: "thread-1",
		Turns: []agentproto.HydrateTurn{
			{TurnID: "turn-0", Items: []agentproto.TurnItem{{ID: "a0", Kind: "assistant", Text: "older reply"}}},
			{TurnID: "turn-1", Items: []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "q"}, {ID: "a1", Kind: "assistant", Text: reply}}},
		},
	})

	if _, err := svc.HydrateSession(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	got, _, _ := svc.store.FindSession(sess.ID)
	if got.Triage == nil || got.Triage.SummaryMarkdown != reply || got.Triage.Summary != "legacy digest **with markers**" {
		t.Fatalf("hydrate must add the reply Markdown for the digest's turn, got %+v", got.Triage)
	}
	if got.UpdatedAt != sess.UpdatedAt {
		t.Fatalf("a derived digest must not move the session in the index: before %d after %d", sess.UpdatedAt, got.UpdatedAt)
	}

	// A session that already has its Markdown digest is left alone.
	sess, _, _ = svc.store.UpdateSession(sess.ID, func(current *agentproto.Session) {
		current.Triage.SummaryMarkdown = "kept"
	})
	if _, err := svc.HydrateSession(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	got, _, _ = svc.store.FindSession(sess.ID)
	if got.Triage.SummaryMarkdown != "kept" {
		t.Fatalf("an existing Markdown digest must not be rewritten, got %q", got.Triage.SummaryMarkdown)
	}
}

func TestTurnTriageBaselineAndSystemOneTruthTable(t *testing.T) {
	t.Parallel()

	t.Run("deterministic_baseline", func(t *testing.T) {
		svc, err := New(Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()

		proj, _, _ := svc.AddProject("TriageBase", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})

		// Pure lookup answer -> FYI
		svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
			TurnID:        "t1",
			Status:        "completed",
			AssistantText: "Yes, this repository contains only Go code.",
		})
		got1, _, _ := svc.store.FindSession(sess.ID)
		if got1.Triage == nil || got1.Triage.Tier != agentproto.TriageTierFYI || got1.Triage.Source != "heuristic" {
			t.Fatalf("expected FYI triage, got %+v", got1.Triage)
		}

		// Code diff + passing tests -> Review with diff stats & testStatus
		svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
			TurnID:        "t2",
			Status:        "completed",
			AssistantText: "Updated auth middleware and ran tests.",
			UnifiedDiff:   "diff --git a/auth.go b/auth.go\n@@ -1,2 +1,3 @@\n-old\n+new1\n+new2\n",
			RecentCommands: []agentproto.CommandSummary{
				{Command: "go test ./...", ExitCode: 0},
			},
		})
		got2, _, _ := svc.store.FindSession(sess.ID)
		if got2.Triage == nil || got2.Triage.Tier != agentproto.TriageTierReview ||
			got2.Triage.ChangedFiles != 1 || got2.Triage.AddedLines != 2 || got2.Triage.DeletedLines != 1 ||
			got2.Triage.TestStatus != "passed" {
			t.Fatalf("unexpected review triage: %+v", got2.Triage)
		}

		// Question asking user -> Decision
		svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
			TurnID:        "t3",
			Status:        "completed",
			AssistantText: "I found two options. Which approach do you prefer?",
		})
		got3, _, _ := svc.store.FindSession(sess.ID)
		if got3.Triage == nil || got3.Triage.Tier != agentproto.TriageTierDecision {
			t.Fatalf("expected decision triage, got %+v", got3.Triage)
		}
	})

	t.Run("systemone_refinement_and_error_fallback", func(t *testing.T) {
		var mode atomic.Int32 // 0=ok decision, 1=http 500
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer test-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if mode.Load() == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "typesafe/jev-latest",
				"answers": map[string]any{
					"needs_human_decision":      map[string]any{"type": "noul", "noul": 0.91},
					"has_deliverable_to_review": map[string]any{"type": "noul", "noul": 0.2},
					"reports_blocker_or_risk":   map[string]any{"type": "noul", "noul": 0.1},
				},
			})
		}))
		defer srv.Close()

		svc, err := New(Options{
			StateDir:          t.TempDir(),
			SystemOneEndpoint: srv.URL,
			SystemOneToken:    "test-tok",
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()

		proj, _, _ := svc.AddProject("SysOneProj", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})
		updated, _, _ := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.HasUnread = true
		})

		svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
			TurnID:        "t-sys-1",
			Status:        "completed",
			AssistantText: "Please let me know whether to keep the legacy endpoint.",
		})
		got := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
			return s.Triage != nil && s.Triage.Source == "systemone"
		})
		if got.Triage.Tier != agentproto.TriageTierDecision {
			t.Fatalf("expected systemone tier=decision, got %+v", got.Triage)
		}

		// HTTP 500 keeps deterministic baseline cleanly.
		mode.Store(1)
		svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
			TurnID:        "t-sys-2",
			Status:        "completed",
			AssistantText: "Only 3 files match.",
		})
		time.Sleep(100 * time.Millisecond)
		got2, _, _ := svc.store.FindSession(sess.ID)
		if got2.Triage == nil || got2.Triage.Tier != agentproto.TriageTierFYI || got2.Triage.Source != "heuristic" {
			t.Fatalf("expected fallback to heuristic FYI on 500, got %+v", got2.Triage)
		}
	})
}

func TestTurnTriageJudgesOnlyTheSettledTurnsOwnWork(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, _ := svc.AddProject("TriageScope", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})
	exitCode := func(code int32) *int32 { return &code }

	// An implementation turn ends with a failing test.
	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
		TurnID: "t-impl",
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "c1", Kind: "command", Command: "go test ./...", ExitCode: exitCode(1), Status: "completed"},
			{ID: "f1", Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{
				{Path: "a.go", Kind: "update", Additions: 3, Deletions: 1},
			}},
		},
		AssistantText: "Added the metric.",
	})
	got, _, _ := svc.store.FindSession(sess.ID)
	if got.Triage == nil || got.Triage.Tier != agentproto.TriageTierDecision ||
		got.Triage.TestStatus != "failed" || got.Triage.ChangedFiles != 1 {
		t.Fatalf("a failing test in the turn must mark the turn as decision, got %+v", got.Triage)
	}

	// A later read-only answer in the same session. Handoff context still
	// carries the earlier edit and the earlier failed test.
	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
		TurnID:       "t-answer",
		Status:       "completed",
		UnifiedDiff:  "diff --git a/a.go b/a.go\n@@ -1,2 +1,3 @@\n-old\n+new1\n+new2\n",
		TouchedFiles: []string{"a.go"},
		RecentCommands: []agentproto.CommandSummary{
			{Command: "go test ./...", ExitCode: 1},
			{Command: "grep -rn Relay internal/", ExitCode: 0},
		},
		TurnItems: []agentproto.TurnItem{
			{ID: "g1", Kind: "command", Command: "grep -rn Relay internal/", ExitCode: exitCode(0), Status: "completed"},
			{ID: "r1", Kind: "command", Command: "read internal/relays.go", Status: "completed"},
			{ID: "a1", Kind: "assistant", Text: "Yes, relays are picked automatically.", Status: "completed"},
		},
		AssistantText: "Yes, relays are picked automatically.",
	})
	got, _, _ = svc.store.FindSession(sess.ID)
	if got.Triage == nil || got.Triage.Tier != agentproto.TriageTierFYI || got.Triage.TestStatus != "" ||
		got.Triage.ChangedFiles != 0 || got.Triage.AddedLines != 0 || got.Triage.DeletedLines != 0 {
		t.Fatalf("an earlier turn's edit and failed test must not decide this answer, got %+v", got.Triage)
	}
}

func TestTurnTriageSendsOnlyTheSettledTurnsEvidenceToSystemOne(t *testing.T) {
	t.Parallel()

	type capturedState struct {
		ChangedFiles int    `json:"changed_files"`
		TestStatus   string `json:"test_status"`
	}
	var sent atomic.Pointer[capturedState]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State capturedState `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent.Store(&body.State)
		low := map[string]any{"type": "noul", "noul": 0.05}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"needs_human_decision":      low,
				"has_deliverable_to_review": low,
				"reports_blocker_or_risk":   low,
			},
		})
	}))
	defer srv.Close()

	svc, err := New(Options{StateDir: t.TempDir(), SystemOneEndpoint: srv.URL, SystemOneToken: "test-tok"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	proj, _, _ := svc.AddProject("TriageWire", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})
	updated, _, _ := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.HasUnread = true
	})

	svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
		TurnID:        "t-scope",
		Status:        "completed",
		AssistantText: "Yes, relays are picked automatically.",
		UnifiedDiff:   "diff --git a/a.go b/a.go\n@@ -1,2 +1,3 @@\n-old\n+new1\n+new2\n",
		RecentCommands: []agentproto.CommandSummary{
			{Command: "go test ./...", ExitCode: 1},
		},
		TurnItems: []agentproto.TurnItem{
			{ID: "g1", Kind: "command", Command: "grep -rn Relay internal/", Status: "completed"},
		},
	})
	got := waitForSessionIndex(t, svc, sess.ID, 3*time.Second, func(s agentproto.Session) bool {
		return s.Triage != nil && s.Triage.Source == "systemone"
	})
	state := sent.Load()
	if state == nil || state.ChangedFiles != 0 || state.TestStatus != "" {
		t.Fatalf("systemone must describe only the settled turn, got %+v", state)
	}
	if got.Triage.Tier != agentproto.TriageTierFYI {
		t.Fatalf("expected systemone tier=fyi, got %+v", got.Triage)
	}
}

func TestTurnEvidenceCountsTheAppliedChangesOfTheTurn(t *testing.T) {
	t.Parallel()

	code := int32(0)
	outcome := TurnOutcome{TurnItems: []agentproto.TurnItem{
		{Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{
			{Path: "a.go", Kind: "update", Additions: 3, Deletions: 1},
			{Path: "b.go", Kind: "update", Diff: "diff --git a/b.go b/b.go\n@@ -1 +1,2 @@\n-old\n+new\n+new2\n"},
		}},
		{Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{
			{Path: "a.go", Kind: "update", Additions: 2},
		}},
		{Kind: "file_change", Status: "error", Changes: []agentproto.FileChangeMeta{
			{Path: "c.go", Kind: "add", Additions: 9},
		}},
		{Kind: "command", Command: "go vet ./...", ExitCode: &code, Status: "completed"},
	}}
	files, added, deleted, testStatus := turnEvidence(outcome)
	if files != 2 || added != 7 || deleted != 2 || testStatus != "passed" {
		t.Fatalf("turnEvidence = (%d files, +%d, -%d, %q), want 2 files, +7, -2, passed", files, added, deleted, testStatus)
	}
}

func TestDetectTurnTestStatusFollowsEachCommandsLastRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		commands []agentproto.CommandSummary
		want     string
	}{
		{name: "no verification ran", commands: []agentproto.CommandSummary{{Command: "ls -la"}}, want: ""},
		{name: "passed", commands: []agentproto.CommandSummary{{Command: "go test ./...", ExitCode: 0}}, want: "passed"},
		{
			name:     "a test fixed and rerun ends the turn as passed",
			commands: []agentproto.CommandSummary{{Command: "go test ./...", ExitCode: 1}, {Command: "go test ./...", ExitCode: 0}},
			want:     "passed",
		},
		{
			name:     "a command left failing stays failed whatever runs after it",
			commands: []agentproto.CommandSummary{{Command: "go test ./b", ExitCode: 1}, {Command: "go test ./a", ExitCode: 0}},
			want:     "failed",
		},
	}
	for _, tc := range cases {
		if got := detectTurnTestStatus(tc.commands); got != tc.want {
			t.Errorf("%s: detectTurnTestStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAssistantAsksForDecisionDistinguishesClosingOffers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		reply string
		want  bool
	}{
		{
			name:  "closing offer to start new work after a complete answer",
			reply: "对，你的判断基本全中：\n\n1. 中继选择：目前只有整机全局池\n\n需要我按这个方向直接设计实现吗？",
			want:  false,
		},
		{name: "english closing offer", reply: "I've added the tests and they pass. Want me to update the docs as well?", want: false},
		{name: "offer to go ahead", reply: "Should I go ahead and design this?", want: false},
		{name: "offer to keep going after finishing", reply: "功能已实现，测试全部通过。需要我继续补文档吗？", want: false},
		{name: "english offer to keep going after finishing", reply: "The fix is in and the tests pass. Want me to continue with the docs?", want: false},
		{name: "courtesy question", reply: "以上就是全部改动，还有需要调整的地方吗？", want: false},
		{name: "statement without a question", reply: "Relays are picked automatically.", want: false},
		{name: "choice between approaches", reply: "I found two options. Which approach do you prefer?", want: true},
		{name: "confirm a destructive choice", reply: "迁移做了一半，旧接口要不要保留？", want: true},
		{name: "approval to proceed", reply: "I stopped before dropping the old column. Do you want me to proceed with the migration?", want: true},
		{name: "stopped halfway and asks to continue", reply: "迁移做到一半，我先停在这里，还没有删旧表。\n\n需要我继续吗？", want: true},
		{name: "english stopped halfway", reply: "I've paused before deleting the old table. Should I continue?", want: true},
		{name: "waiting on the user without a question mark", reply: "改动已备好，等你确认。", want: true},
		{name: "blocked on a choice", reply: "修法有两种：改超时，或者改重试次数。你要哪种？", want: true},
		{name: "clarification", reply: "你说的“中继”是指 Iroh 自建中继，还是 Tailscale 的 DERP 节点？", want: true},
		{name: "blocked without a question mark", reply: "我没有 API key，无法继续。", want: true},
	}
	for _, tc := range cases {
		if got := assistantAsksForDecision(tc.reply); got != tc.want {
			t.Errorf("%s: assistantAsksForDecision = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCompletedTurnItemsReadsAttachedOrLiveTurnItems(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	attached := []agentproto.TurnItem{{ID: "a1", Kind: "assistant", Text: "Done."}}
	if got := svc.completedTurnItems("sess-items", "turn-attached", attached); len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("items attached to turn_completed must be used as is, got %+v", got)
	}

	const sessID, turnID = "sess-items", "turn-live"
	svc.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sessID, TurnID: turnID})
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type: "item_started", SessionID: sessID, TurnID: turnID, ItemID: "cmd-1", Status: "command",
		Item: &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Status: "running"},
	})
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sessID, TurnID: turnID, ItemID: "cmd-1", Status: "command",
		Item: &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Command: "go test ./...", Status: "completed"},
	})
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sessID, TurnID: "turn-other", ItemID: "other-1", Status: "assistant",
		Item: &agentproto.TurnItem{ID: "other-1", Kind: "assistant", Text: "other turn"},
	})

	got := svc.completedTurnItems(sessID, turnID, nil)
	if len(got) != 1 || got[0].ID != "cmd-1" || got[0].Command != "go test ./..." {
		t.Fatalf("the live stream must yield only this turn's items, got %+v", got)
	}

	svc.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessID, TurnID: turnID, Status: "completed"})
	if got := svc.completedTurnItems(sessID, turnID, nil); len(got) != 0 {
		t.Fatalf("a delivered turn_completed drops the turn's live items, got %+v", got)
	}
}

func TestSettledDriverTurnIsTriagedFromItsOwnItems(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Like a real driver's ordered event stream, turn_started is delivered
	// before the turn's items. The channel hands the turn's emitter to the
	// test only once turn_started has been handled.
	started := make(chan func(agentproto.SessionEvent), 1)
	drv := &stallTestDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnID string, emit func(agentproto.SessionEvent)) {
			emit(agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "inProgress"})
			started <- emit
		},
	}
	svc, err := New(Options{
		StateDir: t.TempDir(),
		Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, _ := svc.AddProject("TriageDriver", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Triage Driver Test",
	})

	runTurn := func(prompt, reply string, items ...agentproto.TurnItem) agentproto.Session {
		_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, prompt, agentproto.TurnOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var emit func(agentproto.SessionEvent)
		select {
		case emit = <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("driver turn did not start")
		}
		for i := range items {
			emit(agentproto.SessionEvent{Type: "item_completed", TurnID: turnID, ItemID: items[i].ID, Item: &items[i]})
		}
		emit(agentproto.SessionEvent{
			Type: "item_completed", TurnID: turnID, ItemID: "reply-" + turnID,
			Item: &agentproto.TurnItem{ID: "reply-" + turnID, Kind: "assistant", Text: reply, Status: "completed"},
		})
		emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: turnID, Status: "completed"})
		return waitForSessionIndex(t, svc, sess.ID, 5*time.Second, func(s agentproto.Session) bool {
			return s.Status == "idle" && s.Triage != nil && s.Triage.TurnID == turnID
		})
	}

	exitFail := int32(1)
	exitOK := int32(0)
	first := runTurn("add the metric", "Added the metric, but the test fails.",
		agentproto.TurnItem{ID: "cmd-test", Kind: "command", Command: "go test ./...", Status: "completed", ExitCode: &exitFail},
		agentproto.TurnItem{ID: "file-metric", Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{
			{Path: "metric.go", Kind: "update", Additions: 4, Deletions: 1},
		}},
	)
	if first.Triage.Tier != agentproto.TriageTierDecision || first.Triage.TestStatus != "failed" || first.Triage.ChangedFiles != 1 {
		t.Fatalf("the implementation turn must carry its own failing test and edit, got %+v", first.Triage)
	}

	second := runTurn("are relays automatic?", "Yes, relays are picked automatically.",
		agentproto.TurnItem{ID: "cmd-grep", Kind: "command", Command: "grep -rn Relay internal/", Status: "completed", ExitCode: &exitOK},
	)
	if second.Triage.Tier != agentproto.TriageTierFYI || second.Triage.TestStatus != "" || second.Triage.ChangedFiles != 0 {
		t.Fatalf("a later answer must not inherit the earlier turn's failed test and edit, got %+v", second.Triage)
	}
}
