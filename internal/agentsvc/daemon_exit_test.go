//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A codex app-server exit must fail and clean up codex sessions only. Sessions on
// other engines keep their running status, active turn tracking, and runtime state.
func TestCodexDaemonExitScopesFailureToCodexSessions(t *testing.T) {
	svc, codexDriver, project := newLifecycleService(t)
	svc.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverClaude})

	codexSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Codex background", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), codexSess.ID, "codex work", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	// Settled turn with driver-owned background work still in flight.
	codexDriver.setBackground(codexSess.ID, SessionBackgroundSnapshot{Count: 1})
	if _, _, err := svc.store.UpdateSession(codexSess.ID, func(st *agentproto.Session) {
		st.Status = "idle"
	}); err != nil {
		t.Fatal(err)
	}

	idleCodex, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Codex idle", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}

	claudeSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Claude turn", Engine: agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.setActiveTurn(claudeSess.ID, "claude-turn")
	if _, _, err := svc.store.UpdateSession(claudeSess.ID, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		t.Fatal(err)
	}
	svc.turnRT.runtimeMu.Lock()
	svc.turnRT.turnDiffBySession[claudeSess.ID] = "claude-diff"
	svc.turnRT.turnDiffBySession[codexSess.ID] = "codex-diff"
	svc.turnRT.runtimeMu.Unlock()

	svc.OnCodexDaemonExited("app-server crashed", "", false)

	failed, _, ok := svc.store.FindSessionAny(codexSess.ID)
	if !ok || failed.Status != "error" || !strings.Contains(failed.LastError, "app-server crashed") {
		t.Fatalf("codex session with background work = %+v, want failed with daemon error", failed)
	}
	if svc.activeTurn(codexSess.ID) != "" {
		t.Fatal("codex failure did not clear its active turn")
	}
	svc.turnRT.runtimeMu.Lock()
	_, codexDiffKept := svc.turnRT.turnDiffBySession[codexSess.ID]
	claudeDiffKept := svc.turnRT.turnDiffBySession[claudeSess.ID]
	svc.turnRT.runtimeMu.Unlock()
	if codexDiffKept {
		t.Fatal("codex runtime state was not reset")
	}

	untouched, _, ok := svc.store.FindSessionAny(idleCodex.ID)
	if !ok || untouched.Status != "idle" || untouched.LastError != "" {
		t.Fatalf("idle codex session = %+v, want untouched", untouched)
	}

	live, _, ok := svc.store.FindSessionAny(claudeSess.ID)
	if !ok || live.Status != "running" || live.LastError != "" {
		t.Fatalf("claude session = %+v, want still running without error", live)
	}
	if svc.activeTurn(claudeSess.ID) != "claude-turn" {
		t.Fatalf("claude active turn = %q, want preserved", svc.activeTurn(claudeSess.ID))
	}
	if claudeDiffKept != "claude-diff" {
		t.Fatal("codex daemon exit cleared another engine's runtime state")
	}
}
