//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"path/filepath"
	"testing"
	"time"
)

func TestTokenSpeedTrackerAndDriverRouting(t *testing.T) {
	t.Run("WeightedAverageAndSmallStepFiltering", func(t *testing.T) {
		var tr sessionSpeedTracker

		// Fast step (<500ms) is ignored on an empty tracker.
		if rate, ok := tr.recordStep("claude-sonnet-4-6", 80, 499*time.Millisecond, false); ok || rate != 0 {
			t.Fatalf("expected <500ms step rejected, got rate=%.1f ok=%v", rate, ok)
		}

		// Step with <50 output tokens works as latest-step fallback without entering average.
		rate, ok := tr.recordStep("claude-sonnet-4-6", 20, time.Second, false)
		if !ok || rate != 20.0 {
			t.Fatalf("expected <50 token fallback rate=20.0, got %.1f ok=%v", rate, ok)
		}

		// Two >=50 token steps produce a time-weighted session average: (100+200)/(1s+4s) = 60.0.
		if rate, ok = tr.recordStep("claude-sonnet-4-6", 100, time.Second, false); !ok || rate != 100.0 {
			t.Fatalf("expected first >=50 step rate=100.0, got %.1f ok=%v", rate, ok)
		}
		if rate, ok = tr.recordStep("claude-sonnet-4-6", 200, 4*time.Second, false); !ok || rate != 60.0 {
			t.Fatalf("expected weighted average 60.0, got %.1f ok=%v", rate, ok)
		}

		// Compaction/image-gen steps are excluded without breaking the average.
		if rate, ok = tr.recordStep("claude-sonnet-4-6", 500, time.Second, true); ok || rate != 0 {
			t.Fatalf("expected excluded step not measured, got %.1f ok=%v", rate, ok)
		}
		if got := tr.displayRate(); got != 60.0 {
			t.Fatalf("expected average 60.0 preserved after excluded step, got %.1f", got)
		}

		// Sub-50 step does not dilute existing >=50 weighted average.
		if rate, ok = tr.recordStep("claude-sonnet-4-6", 10, 2*time.Second, false); !ok || rate != 60.0 {
			t.Fatalf("expected weighted average 60.0 untouched by <50 token step, got %.1f ok=%v", rate, ok)
		}

		// No arbitrary speed ceiling (e.g. >10,000 tok/s is preserved).
		var fast sessionSpeedTracker
		if rate, ok = fast.recordStep("fast-model", 20000, time.Second, false); !ok || rate != 20000.0 {
			t.Fatalf("expected uncapped 20000.0 tok/s, got %.1f ok=%v", rate, ok)
		}

		// Model switch clears stale rate.
		if !tr.resetIfModelChanged("gemini-2.5-pro") || tr.displayRate() != 0 {
			t.Fatalf("expected model switch to reset rate, got %.1f", tr.displayRate())
		}
	})

	t.Run("DriverEventRoutingAndToolIsolation", func(t *testing.T) {
		tmp := t.TempDir()
		svc, err := New(Options{StateDir: filepath.Join(tmp, "state")})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer svc.Close()

		proj, _, _, err := svc.store.AddProject("pi-acp-proj", tmp)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.store.CreateSession(proj.ID, "pi-acp", "claude-sonnet-4-6", "")
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		// Pi/ACP style (Status == ""): time isolated across parallel tools + pendingClosedDur.
		base := time.Now().Add(-10 * time.Second)
		svc.turnRT.runtimeMu.Lock()
		svc.beginTurnStepTimerLocked(sess.ID, base)
		svc.turnRT.runtimeMu.Unlock()

		// Step 1 model work: 1s, then parallel tools t1 & t2.
		svc.onStepToolStarted(sess.ID, "t1", base.Add(time.Second))
		svc.onStepToolStarted(sess.ID, "t2", base.Add(1500*time.Millisecond))
		svc.onStepToolCompleted(sess.ID, "t1", base.Add(3*time.Second))
		// t2 still running until +5s, then 1.5s elapsed? Let's consume pendingClosedDur immediately vs next step!
		svc.onStepToolCompleted(sess.ID, "t2", base.Add(5*time.Second))

		// Verify consumeStepDuration returns the pre-tool step duration (1s) via pendingClosedDur.
		if dur := svc.consumeStepDuration(sess.ID, base.Add(5*time.Second)); dur != time.Second {
			t.Fatalf("expected pendingClosedDur=1s before tool wait, got %v", dur)
		}

		// Turn 2: real Sleep-free elapsed >=500ms from beginTurnStepTimerLocked for applyDriverTokenUsageUpdate.
		svc.turnRT.runtimeMu.Lock()
		svc.beginTurnStepTimerLocked(sess.ID, time.Now().Add(-2*time.Second))
		svc.turnRT.runtimeMu.Unlock()

		evPi := svc.applyDriverTokenUsageUpdate(sess.ID, agentproto.SessionEvent{
			Type: "token_usage_updated",
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1100,
				LastTurnTotalTokens: 1100,
				LastInputTokens:     1000,
				LastOutputTokens:    200,
			},
		})
		if evPi.TokenUsage == nil || evPi.TokenUsage.TokensPerSecond < 80 || evPi.TokenUsage.TokensPerSecond > 120 {
			t.Fatalf("expected Pi ~100 tok/s, got %+v", evPi.TokenUsage)
		}
		if evPi.TokenUsage.SpeedModel != "claude-sonnet-4-6" {
			t.Fatalf("expected SpeedModel=claude-sonnet-4-6, got %q", evPi.TokenUsage.SpeedModel)
		}

		// Duplicate counter event must not consume step timer or blank rate.
		svc.turnRT.runtimeMu.Lock()
		svc.beginTurnStepTimerLocked(sess.ID, time.Now().Add(-time.Second))
		svc.turnRT.runtimeMu.Unlock()
		evDupZero := svc.applyDriverTokenUsageUpdate(sess.ID, agentproto.SessionEvent{
			Type: "token_usage_updated",
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1100,
				LastTurnTotalTokens: 1100,
				LastInputTokens:     1000,
				LastOutputTokens:    200,
			},
		})
		if evDupZero.TokenUsage.TokensPerSecond != evPi.TokenUsage.TokensPerSecond {
			t.Fatalf("expected duplicate to keep %v, got %v", evPi.TokenUsage.TokensPerSecond, evDupZero.TokenUsage.TokensPerSecond)
		}
		// Step timer was NOT consumed on duplicate; consuming now should see >=900ms.
		if rem := svc.consumeStepDuration(sess.ID, time.Now()); rem < 800*time.Millisecond {
			t.Fatalf("expected unconsumed step timer >=800ms after duplicate event, got %v", rem)
		}

		// Claude explicit step statuses: step_start -> step_final -> step_sync -> turn_summary.
		clSess := "sess-claude-routing"
		evStart := svc.applyDriverTokenUsageUpdate(clSess, agentproto.SessionEvent{
			Type:   "token_usage_updated",
			Status: TokenUsageStatusStepStart,
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1000,
				LastTurnTotalTokens: 1000,
				LastInputTokens:     1000,
				LastOutputTokens:    1,
				SpeedModel:          "claude-sonnet-4-6",
			},
		})
		if evStart.TokenUsage.TokensPerSecond != 0 {
			t.Fatalf("expected step_start not to measure speed, got %v", evStart.TokenUsage.TokensPerSecond)
		}
		evFinal := svc.applyDriverTokenUsageUpdate(clSess, agentproto.SessionEvent{
			Type:       "token_usage_updated",
			Status:     TokenUsageStatusStepFinal,
			DurationMs: 2000,
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1200,
				LastTurnTotalTokens: 1200,
				LastInputTokens:     1000,
				LastOutputTokens:    200,
				SpeedModel:          "claude-sonnet-4-6",
			},
		})
		if evFinal.TokenUsage.TokensPerSecond != 100.0 {
			t.Fatalf("expected Claude step_final rate=100.0, got %+v", evFinal.TokenUsage)
		}
		evSummary := svc.applyDriverTokenUsageUpdate(clSess, agentproto.SessionEvent{
			Type:   "token_usage_updated",
			Status: TokenUsageStatusTurnSummary,
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1200,
				LastTurnTotalTokens: 1200,
				LastInputTokens:     1000,
				LastOutputTokens:    200,
				SpeedModel:          "claude-sonnet-4-6",
			},
		})
		if evSummary.TokenUsage.TokensPerSecond != 100.0 {
			t.Fatalf("expected turn_summary to preserve 100.0, got %v", evSummary.TokenUsage.TokensPerSecond)
		}

		// Model change on next step_start clears stale rate.
		evSwitch := svc.applyDriverTokenUsageUpdate(clSess, agentproto.SessionEvent{
			Type:   "token_usage_updated",
			Status: TokenUsageStatusStepStart,
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:         1500,
				LastTurnTotalTokens: 1500,
				LastInputTokens:     1500,
				SpeedModel:          "claude-haiku-4-5",
			},
		})
		if evSwitch.TokenUsage.TokensPerSecond != 0 || evSwitch.TokenUsage.SpeedModel != "claude-haiku-4-5" {
			t.Fatalf("expected model switch to reset speed to 0 and update SpeedModel, got %+v", evSwitch.TokenUsage)
		}

		// Remote passthrough: positive incoming rate wins verbatim.
		evRemote := svc.applyDriverTokenUsageUpdate(clSess, agentproto.SessionEvent{
			Type: "token_usage_updated",
			TokenUsage: &agentproto.TokenUsageSnapshot{
				TotalTokens:      2000,
				LastOutputTokens: 100,
				TokensPerSecond:  188.8,
				SpeedModel:       "remote-model",
			},
		})
		if evRemote.TokenUsage.TokensPerSecond != 188.8 || evRemote.TokenUsage.SpeedModel != "remote-model" {
			t.Fatalf("expected remote passthrough 188.8/remote-model, got %+v", evRemote.TokenUsage)
		}
	})
}
