//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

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
