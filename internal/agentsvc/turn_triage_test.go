//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestTurnTriageStructuredRuntimeAndStandaloneSystemOne(t *testing.T) {
	t.Parallel()

	t.Run("structured_runtime_without_reply_heuristics", func(t *testing.T) {
		var sysOneCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sysOneCalls.Add(1)
			w.WriteHeader(http.StatusOK)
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

		proj, _, _ := svc.AddProject("TriageBase", t.TempDir())
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})

		// Plain lookup answer records digest without heuristic tier or SystemOne auto-call.
		svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
			TurnID:        "t1",
			Status:        "completed",
			AssistantText: "Yes, this repository contains only Go code.",
		})
		got1, _, _ := svc.store.FindSession(sess.ID)
		if got1.Triage == nil || got1.Triage.Tier != "" || got1.Triage.Source != "" || got1.Triage.PlanReady {
			t.Fatalf("expected structured-only triage without Tier/Source, got %+v", got1.Triage)
		}

		// Code diff + passing tests records diff stats and testStatus without heuristic tier.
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
		if got2.Triage == nil || got2.Triage.Tier != "" || got2.Triage.Source != "" ||
			got2.Triage.ChangedFiles != 1 || got2.Triage.AddedLines != 2 || got2.Triage.DeletedLines != 1 ||
			got2.Triage.TestStatus != "passed" {
			t.Fatalf("unexpected structured review evidence: %+v", got2.Triage)
		}

		// Reply text ending with a question does not classify as decision.
		svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
			TurnID:        "t3",
			Status:        "completed",
			AssistantText: "I found two options. Which approach do you prefer?",
		})
		time.Sleep(80 * time.Millisecond)
		got3, _, _ := svc.store.FindSession(sess.ID)
		if got3.Triage == nil || got3.Triage.Tier != "" || got3.Triage.Source != "" {
			t.Fatalf("expected no reply-text decision tier, got %+v", got3.Triage)
		}
		if sysOneCalls.Load() != 0 {
			t.Fatalf("updateTurnTriageOnSettled must not query SystemOne automatically, got %d calls", sysOneCalls.Load())
		}
	})

	t.Run("systemone_client_retained_standalone", func(t *testing.T) {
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

		const reply = "Please let me know whether to keep the legacy endpoint."
		svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
			TurnID:        "t-sys-1",
			Status:        "completed",
			AssistantText: reply,
		})
		settled, _, _ := svc.store.FindSession(sess.ID)
		svc.sched.triage.refineWithSystemOne(settled, svc.sessionTurnEpoch(sess.ID), *settled.Triage, reply)
		got, _, _ := svc.store.FindSession(sess.ID)
		if got.Triage == nil || got.Triage.Tier != agentproto.TriageTierDecision || got.Triage.Source != "systemone" {
			t.Fatalf("expected retained standalone systemone tier=decision, got %+v", got.Triage)
		}

		// HTTP 500 keeps settled state without setting systemone source.
		mode.Store(1)
		svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
			TurnID:        "t-sys-2",
			Status:        "completed",
			AssistantText: "Only 3 files match.",
		})
		settled2, _, _ := svc.store.FindSession(sess.ID)
		svc.sched.triage.refineWithSystemOne(settled2, svc.sessionTurnEpoch(sess.ID), *settled2.Triage, "Only 3 files match.")
		got2, _, _ := svc.store.FindSession(sess.ID)
		if got2.Triage == nil || got2.Triage.Tier != "" || got2.Triage.Source != "" {
			t.Fatalf("expected clean state on 500, got %+v", got2.Triage)
		}
	})
}

func TestTurnTriageSetsPlanReadyFromProposedPlanOnly(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, _ := svc.AddProject("PlanReady", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})

	// Completed turn with applied proposed plan -> PlanReady=true.
	svc.sched.triage.updateTurnTriageOnSettled(sess, 0, TurnOutcome{
		TurnID:        "t-plan",
		Status:        "completed",
		AssistantText: "Proposed a migration plan.",
		TurnItems: []agentproto.TurnItem{
			{ID: "p1", Kind: "plan", Source: "proposed", Status: "completed", Text: "# Migration\n\n1. Update store"},
		},
	})
	got, _, _ := svc.store.FindSession(sess.ID)
	if got.Triage == nil || !got.Triage.PlanReady || got.Triage.Tier != "" {
		t.Fatalf("expected PlanReady=true and empty Tier for completed proposed plan, got %+v", got.Triage)
	}

	// Subsequent normal completed turn clears PlanReady.
	svc.sched.triage.updateTurnTriageOnSettled(got, 0, TurnOutcome{
		TurnID:        "t-exec",
		Status:        "completed",
		AssistantText: "Applied the migration.",
	})
	got2, _, _ := svc.store.FindSession(sess.ID)
	if got2.Triage == nil || got2.Triage.PlanReady {
		t.Fatalf("expected PlanReady cleared on next settled turn, got %+v", got2.Triage)
	}

	// Checklist plan does not mark PlanReady.
	svc.sched.triage.updateTurnTriageOnSettled(got2, 0, TurnOutcome{
		TurnID:        "t-check",
		Status:        "completed",
		AssistantText: "Working through checklist.",
		TurnItems: []agentproto.TurnItem{
			{ID: "p2", Kind: "plan", Source: "checklist", Status: "completed", Text: "- [x] Step 1"},
		},
	})
	got3, _, _ := svc.store.FindSession(sess.ID)
	if got3.Triage == nil || got3.Triage.PlanReady {
		t.Fatalf("checklist plan must not set PlanReady, got %+v", got3.Triage)
	}

	// Failed turn does not mark PlanReady even if a proposed plan item exists.
	svc.sched.triage.updateTurnTriageOnSettled(got3, 0, TurnOutcome{
		TurnID:    "t-fail",
		Status:    "failed",
		ErrorText: "stopped",
		TurnItems: []agentproto.TurnItem{
			{ID: "p3", Kind: "plan", Source: "proposed", Status: "completed", Text: "# Draft"},
		},
	})
	got4, _, _ := svc.store.FindSession(sess.ID)
	if got4.Triage == nil || got4.Triage.PlanReady {
		t.Fatalf("failed turn must not set PlanReady, got %+v", got4.Triage)
	}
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
	if got.Triage == nil || got.Triage.Tier != "" ||
		got.Triage.TestStatus != "failed" || got.Triage.ChangedFiles != 1 {
		t.Fatalf("the implementation turn must carry its own failing test and edit, got %+v", got.Triage)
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
	if got.Triage == nil || got.Triage.Tier != "" || got.Triage.TestStatus != "" ||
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

	const reply = "Yes, relays are picked automatically."
	svc.sched.triage.updateTurnTriageOnSettled(updated, svc.sessionTurnEpoch(sess.ID), TurnOutcome{
		TurnID:        "t-scope",
		Status:        "completed",
		AssistantText: reply,
		UnifiedDiff:   "diff --git a/a.go b/a.go\n@@ -1,2 +1,3 @@\n-old\n+new1\n+new2\n",
		RecentCommands: []agentproto.CommandSummary{
			{Command: "go test ./...", ExitCode: 1},
		},
		TurnItems: []agentproto.TurnItem{
			{ID: "g1", Kind: "command", Command: "grep -rn Relay internal/", Status: "completed"},
		},
	})
	settled, _, _ := svc.store.FindSession(sess.ID)
	svc.sched.triage.refineWithSystemOne(settled, svc.sessionTurnEpoch(sess.ID), *settled.Triage, reply)
	got, _, _ := svc.store.FindSession(sess.ID)
	state := sent.Load()
	if state == nil || state.ChangedFiles != 0 || state.TestStatus != "" {
		t.Fatalf("systemone must describe only the settled turn, got %+v", state)
	}
	if got.Triage == nil || got.Triage.Source != "systemone" || got.Triage.Tier != agentproto.TriageTierFYI {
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
		{
			name: "standalone failure cleared by passing compound command",
			commands: []agentproto.CommandSummary{
				{Command: "CI=true ./script/test.sh . -run 'TestSidebar'", ExitCode: 1},
				{Command: "go tool mygo vet . && CI=true ./script/test.sh ./internal/ui/chat/sidebar && CI=true ./script/test.sh . -run 'TestSidebar'", ExitCode: 1},
				{Command: "echo '== vet' && go tool mygo vet . && CI=true KONG_RENDER_DIR=/tmp/shots ./script/test.sh ./internal/ui/chat/sidebar && CI=true ./script/test.sh . -run 'TestSidebar'", ExitCode: 0},
			},
			want: "passed",
		},
		{
			name: "failing compound resolved when all parts pass individually afterwards",
			commands: []agentproto.CommandSummary{
				{Command: "go vet ./... && go test ./a", ExitCode: 1},
				{Command: "go vet ./...", ExitCode: 0},
				{Command: "go test ./a", ExitCode: 0},
			},
			want: "passed",
		},
		{
			name: "failing compound stays failed when only one part passes afterwards",
			commands: []agentproto.CommandSummary{
				{Command: "go vet ./... && go test ./a", ExitCode: 1},
				{Command: "go vet ./...", ExitCode: 0},
			},
			want: "failed",
		},
		{
			name: "failing compound stays failed when a part only passed before the failure",
			commands: []agentproto.CommandSummary{
				{Command: "go vet ./...", ExitCode: 0},
				{Command: "go vet ./... && go test ./a", ExitCode: 1},
				{Command: "go test ./a", ExitCode: 0},
			},
			want: "failed",
		},
		{
			name: "fallback || true does not clear prior test failure",
			commands: []agentproto.CommandSummary{
				{Command: "go test ./a", ExitCode: 1},
				{Command: "go test ./a || true", ExitCode: 0},
			},
			want: "failed",
		},
		{
			name:     "read-only grep exiting 1 for go test string is ignored",
			commands: []agentproto.CommandSummary{{Command: "rg -n 'go test' internal/", ExitCode: 1}},
			want:     "",
		},
	}
	for _, tc := range cases {
		if got := detectTurnTestStatus(tc.commands); got != tc.want {
			t.Errorf("%s: detectTurnTestStatus = %q, want %q", tc.name, got, tc.want)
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
	if first.Triage.Tier != "" || first.Triage.TestStatus != "failed" || first.Triage.ChangedFiles != 1 {
		t.Fatalf("the implementation turn must carry its own failing test and edit, got %+v", first.Triage)
	}

	second := runTurn("are relays automatic?", "Yes, relays are picked automatically.",
		agentproto.TurnItem{ID: "cmd-grep", Kind: "command", Command: "grep -rn Relay internal/", Status: "completed", ExitCode: &exitOK},
	)
	if second.Triage.Tier != "" || second.Triage.TestStatus != "" || second.Triage.ChangedFiles != 0 {
		t.Fatalf("a later answer must not inherit the earlier turn's failed test and edit, got %+v", second.Triage)
	}
}

func TestApplySystemOneTriageTruthTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                string
		scores              systemOneNoulScores
		changedFiles        int
		testStatus          string
		fallbackTier        string
		nonDecisionFallback string
		want                string
	}{
		{
			name:                "low decision/blocker with mid deliverable demotes false decision to fyi",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.12, HasDeliverableToReview: 0.45, ReportsBlockerOrRisk: 0.08},
			fallbackTier:        agentproto.TriageTierDecision,
			nonDecisionFallback: agentproto.TriageTierFYI,
			want:                agentproto.TriageTierFYI,
		},
		{
			name:                "low decision/blocker with mid deliverable demotes false decision to review",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.10, HasDeliverableToReview: 0.50, ReportsBlockerOrRisk: 0.05},
			fallbackTier:        agentproto.TriageTierDecision,
			nonDecisionFallback: agentproto.TriageTierReview,
			want:                agentproto.TriageTierReview,
		},
		{
			name:                "low decision/blocker keeps existing review baseline",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.10, HasDeliverableToReview: 0.50, ReportsBlockerOrRisk: 0.05},
			fallbackTier:        agentproto.TriageTierReview,
			nonDecisionFallback: agentproto.TriageTierFYI,
			want:                agentproto.TriageTierReview,
		},
		{
			name:                "low decision/blocker keeps existing fyi baseline",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.10, HasDeliverableToReview: 0.50, ReportsBlockerOrRisk: 0.05},
			fallbackTier:        agentproto.TriageTierFYI,
			nonDecisionFallback: agentproto.TriageTierReview,
			want:                agentproto.TriageTierFYI,
		},
		{
			name:                "uncertain decision score preserves heuristic decision",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.55, HasDeliverableToReview: 0.20, ReportsBlockerOrRisk: 0.10},
			fallbackTier:        agentproto.TriageTierDecision,
			nonDecisionFallback: agentproto.TriageTierFYI,
			want:                agentproto.TriageTierDecision,
		},
		{
			name:                "failed test always stays decision even with low systemone scores",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.05, HasDeliverableToReview: 0.05, ReportsBlockerOrRisk: 0.05},
			testStatus:          "failed",
			fallbackTier:        agentproto.TriageTierDecision,
			nonDecisionFallback: agentproto.TriageTierFYI,
			want:                agentproto.TriageTierDecision,
		},
		{
			name:                "passed test returns review when decision and blocker are below threshold",
			scores:              systemOneNoulScores{NeedsHumanDecision: 0.10, HasDeliverableToReview: 0.20, ReportsBlockerOrRisk: 0.10},
			testStatus:          "passed",
			fallbackTier:        agentproto.TriageTierReview,
			nonDecisionFallback: agentproto.TriageTierReview,
			want:                agentproto.TriageTierReview,
		},
	}

	for _, tc := range cases {
		if got := applySystemOneTriageTruthTable(tc.scores, tc.changedFiles, tc.testStatus, tc.fallbackTier, tc.nonDecisionFallback); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRefineWithSystemOneDemotesFalseClosingQuestionByDeliverable(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "typesafe/jev-latest",
			"answers": map[string]any{
				"needs_human_decision":      map[string]any{"type": "noul", "noul": 0.10},
				"has_deliverable_to_review": map[string]any{"type": "noul", "noul": 0.45},
				"reports_blocker_or_risk":   map[string]any{"type": "noul", "noul": 0.05},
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

	proj, _, _ := svc.AddProject("SysOneDemote", t.TempDir())
	makeUnreadSession := func(title string) agentproto.Session {
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineClaude,
			Title:     title,
		})
		updated, _, _ := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.HasUnread = true
		})
		return updated
	}

	sessBrief := makeUnreadSession("Brief Closing Question")
	const briefReply = "当前路由已改为直连。先这样收尾可以吗？"
	svc.sched.triage.updateTurnTriageOnSettled(sessBrief, svc.sessionTurnEpoch(sessBrief.ID), TurnOutcome{
		TurnID:        "t-brief",
		Status:        "completed",
		AssistantText: briefReply,
	})
	settledBrief, _, _ := svc.store.FindSession(sessBrief.ID)
	baselineBrief := *settledBrief.Triage
	baselineBrief.Tier = agentproto.TriageTierDecision
	svc.sched.triage.refineWithSystemOne(settledBrief, svc.sessionTurnEpoch(sessBrief.ID), baselineBrief, briefReply)
	gotBrief, _, _ := svc.store.FindSession(sessBrief.ID)
	if gotBrief.Triage == nil || gotBrief.Triage.Source != "systemone" || gotBrief.Triage.Tier != agentproto.TriageTierFYI {
		t.Fatalf("brief closing question must be demoted to fyi, got %+v", gotBrief.Triage)
	}

	sessReport := makeUnreadSession("Report Closing Question")
	report := "排查结果如下：\n\n## 现状说明\n" +
		strings.Repeat("目前全部节点均通过直连通道传输，没有触发备用中继转发。\n", 6) +
		"\n这样排查结果足够清楚了吗？"
	svc.sched.triage.updateTurnTriageOnSettled(sessReport, svc.sessionTurnEpoch(sessReport.ID), TurnOutcome{
		TurnID:        "t-report",
		Status:        "completed",
		AssistantText: report,
	})
	settledReport, _, _ := svc.store.FindSession(sessReport.ID)
	baselineReport := *settledReport.Triage
	baselineReport.Tier = agentproto.TriageTierDecision
	svc.sched.triage.refineWithSystemOne(settledReport, svc.sessionTurnEpoch(sessReport.ID), baselineReport, report)
	gotReport, _, _ := svc.store.FindSession(sessReport.ID)
	if gotReport.Triage == nil || gotReport.Triage.Source != "systemone" || gotReport.Triage.Tier != agentproto.TriageTierReview {
		t.Fatalf("deliverable report with unmatched closing question must be demoted to review, got %+v", gotReport.Triage)
	}
}

func TestTurnTriageClearsResolvedLoopAlertOnCompletedTurn(t *testing.T) {
	t.Parallel()

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, _ := svc.AddProject("TriageLoopResolve", t.TempDir())
	codeOK := int32(0)
	codeFail := int32(1)

	makeWithAlert := func(title string, alert agentproto.SessionLoopAlert) agentproto.Session {
		sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineAntigravity,
			Title:     title,
		})
		updated, _, _ := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.HasUnread = true
			al := alert
			st.Triage = &agentproto.SessionTriageState{
				Tier:      agentproto.TriageTierDecision,
				Summary:   alert.Reason,
				LoopAlert: &al,
			}
		})
		return updated
	}

	// 1. RepeatFileEdit + completed + no failed tests -> clears LoopAlert and classifies normally.
	sEdit := makeWithAlert("Repeat File Resolved", agentproto.SessionLoopAlert{
		Kind:   agentproto.LoopAlertRepeatFileEdit,
		Count:  4,
		Target: "header.go",
		Reason: "已反复修改 header.go 4 次且无进展",
	})
	svc.sched.triage.updateTurnTriageOnSettled(sEdit, 0, TurnOutcome{
		TurnID:        "t-edit-ok",
		Status:        "completed",
		AssistantText: "已调整图标布局并恢复按钮尺寸，所有测试通过。",
		TurnItems: []agentproto.TurnItem{
			{ID: "f1", Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{{Path: "header.go", Additions: 4, Deletions: 2}}},
			{ID: "c1", Kind: "command", Command: "go test ./internal/ui/chat/sidebar", ExitCode: &codeOK, Status: "completed"},
		},
	})
	gotEdit, _, _ := svc.store.FindSession(sEdit.ID)
	if gotEdit.Triage == nil || gotEdit.Triage.LoopAlert != nil || gotEdit.Triage.Tier != "" ||
		gotEdit.Triage.Summary != "已调整图标布局并恢复按钮尺寸，所有测试通过。" {
		t.Fatalf("expected RepeatFileEdit cleared, got %+v", gotEdit.Triage)
	}

	// 2. RepeatCommandFail + completed + testStatus=="passed" -> clears LoopAlert.
	sCmdPass := makeWithAlert("Repeat Cmd Resolved", agentproto.SessionLoopAlert{
		Kind:   agentproto.LoopAlertRepeatCommandFail,
		Count:  4,
		Target: "go test ./pkg",
		Reason: "同一检查命令连续 4 次未通过",
	})
	svc.sched.triage.updateTurnTriageOnSettled(sCmdPass, 0, TurnOutcome{
		TurnID:        "t-cmd-ok",
		Status:        "completed",
		AssistantText: "已修复失败用例，校验通过。",
		TurnItems: []agentproto.TurnItem{
			{ID: "c1", Kind: "command", Command: "go test ./pkg", ExitCode: &codeOK, Status: "completed"},
		},
	})
	gotCmdPass, _, _ := svc.store.FindSession(sCmdPass.ID)
	if gotCmdPass.Triage == nil || gotCmdPass.Triage.LoopAlert != nil || gotCmdPass.Triage.TestStatus != "passed" {
		t.Fatalf("expected RepeatCommandFail cleared when tests passed, got %+v", gotCmdPass.Triage)
	}

	// 3. RepeatCommandFail + completed + testStatus=="failed" -> keeps LoopAlert.
	sCmdFail := makeWithAlert("Repeat Cmd Unresolved", agentproto.SessionLoopAlert{
		Kind:   agentproto.LoopAlertRepeatCommandFail,
		Count:  4,
		Target: "go test ./pkg",
		Reason: "同一检查命令连续 4 次未通过",
	})
	svc.sched.triage.updateTurnTriageOnSettled(sCmdFail, 0, TurnOutcome{
		TurnID:        "t-cmd-fail",
		Status:        "completed",
		AssistantText: "测试仍然失败。",
		TurnItems: []agentproto.TurnItem{
			{ID: "c1", Kind: "command", Command: "go test ./pkg", ExitCode: &codeFail, Status: "completed"},
		},
	})
	gotCmdFail, _, _ := svc.store.FindSession(sCmdFail.ID)
	if gotCmdFail.Triage == nil || gotCmdFail.Triage.LoopAlert == nil || gotCmdFail.Triage.TestStatus != "failed" {
		t.Fatalf("expected RepeatCommandFail kept when test failed, got %+v", gotCmdFail.Triage)
	}

	// 4. RepeatFileEdit + interrupted (PausedTurn: true) -> keeps LoopAlert.
	sPaused := makeWithAlert("Repeat File Interrupted", agentproto.SessionLoopAlert{
		Kind:       agentproto.LoopAlertRepeatFileEdit,
		Count:      4,
		Target:     "header.go",
		Reason:     "已反复修改 header.go 4 次且无进展",
		PausedTurn: true,
	})
	svc.sched.triage.updateTurnTriageOnSettled(sPaused, 0, TurnOutcome{
		TurnID: "t-paused",
		Status: "interrupted",
	})
	gotPaused, _, _ := svc.store.FindSession(sPaused.ID)
	if gotPaused.Triage == nil || gotPaused.Triage.LoopAlert == nil || !gotPaused.Triage.LoopAlert.PausedTurn {
		t.Fatalf("expected interrupted RepeatFileEdit LoopAlert kept, got %+v", gotPaused.Triage)
	}

	// 5. ScopeDrift + completed -> keeps LoopAlert.
	sScope := makeWithAlert("Scope Drift Kept", agentproto.SessionLoopAlert{
		Kind:   agentproto.LoopAlertScopeDrift,
		Count:  2,
		Target: "/outside/file.go",
		Reason: "连续修改工作区外文件",
	})
	svc.sched.triage.updateTurnTriageOnSettled(sScope, 0, TurnOutcome{
		TurnID:        "t-scope",
		Status:        "completed",
		AssistantText: "已完成修改。",
	})
	gotScope, _, _ := svc.store.FindSession(sScope.ID)
	if gotScope.Triage == nil || gotScope.Triage.LoopAlert == nil {
		t.Fatalf("expected ScopeDrift LoopAlert kept on completed turn, got %+v", gotScope.Triage)
	}
}
