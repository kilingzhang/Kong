//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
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

func TestStderrTailUTF8AndFormatExcerpt(t *testing.T) {
	tail := NewStderrTail(10)
	// Prefix + multi-byte emoji ("🚀" = 4 bytes) overflowing the 10-byte circular buffer
	// must never leave leading UTF-8 continuation bytes.
	_, _ = tail.Write([]byte("abcdef🚀ghij"))
	got := tail.Tail()
	for i := 0; i < len(got); i++ {
		if got[i] >= 0x80 && got[i] < 0xC0 {
			t.Fatalf("leading/orphan UTF-8 continuation byte in %q", got)
		}
		break
	}

	rustPanic := strings.Join([]string{
		"thread 'main' panicked at codex-rs/core/src/lib.rs:42:9:",
		"assertion failed: token_limit > 0",
		"note: run with `RUST_BACKTRACE=1` environment variable to display a backtrace",
	}, "\n")
	excerpt := FormatStderrExcerpt(rustPanic, 512)
	if !strings.Contains(excerpt, "panicked at codex-rs/core/src/lib.rs:42:9:") || !strings.Contains(excerpt, "assertion failed: token_limit > 0") {
		t.Fatalf("expected Rust panic location + cause in excerpt, got %q", excerpt)
	}
	if strings.Contains(excerpt, "RUST_BACKTRACE") {
		t.Fatalf("expected trailing RUST_BACKTRACE note skipped, got %q", excerpt)
	}

	// Truncation must preserve UTF-8 rune boundaries around multi-byte emoji.
	longEmoji := strings.Repeat("🔥", 20)
	trunc := FormatStderrExcerpt(longEmoji, 8)
	if !strings.HasSuffix(trunc, "…") || len([]rune(trunc)) != 8 {
		t.Fatalf("expected 8-rune UTF-8 excerpt ending with ellipsis, got %q (%d runes)", trunc, len([]rune(trunc)))
	}
}

func TestCodexDailyRateLimitWindowAndEmptyAddDiff(t *testing.T) {
	wins := limitsDataToWindows(CodexRateLimitsData{
		HasSnapshot: true,
		Primary:     &CodexRateLimitWindowData{UsedPercent: 35, WindowDurationMins: 24 * 60},
		Secondary:   &CodexRateLimitWindowData{UsedPercent: 10, WindowDurationMins: 7 * 24 * 60},
	})
	if len(wins) != 2 || wins[0].Kind != "daily" || wins[0].Label != "Daily" {
		t.Fatalf("expected 24h Codex window labeled Daily, got %+v", wins)
	}

	diff, add, del, _ := NormalizeFileChangeDiffWithLimit("add", "--- /dev/null\n+++ b/empty.txt\n", false, 4096)
	if add != 0 || del != 0 || strings.Contains(diff, "@@ -0,0 +1,1 @@") {
		t.Fatalf("expected empty added file header-only diff without phantom hunk, got add=%d del=%d diff=%q", add, del, diff)
	}
}

func TestCodexDaemonExitSettlesOpenLiveItemsBeforeTurnCompleted(t *testing.T) {
	svc, _, project := newLifecycleService(t)
	codexSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Codex crash items", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), codexSess.ID, "run tools", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	turnID := svc.activeTurn(codexSess.ID)
	if turnID == "" {
		turnID = "turn-crash-1"
		svc.setActiveTurn(codexSess.ID, turnID)
	}

	var mu sync.Mutex
	var events []agentproto.SessionEvent
	prevOnEv := svc.callbacks.onSessionEvent
	svc.callbacks.onSessionEvent = func(ev agentproto.SessionEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
		if prevOnEv != nil {
			prevOnEv(ev)
		}
	}

	for _, ev := range []agentproto.SessionEvent{
		{Type: "item_started", SessionID: codexSess.ID, TurnID: turnID, ItemID: "th-1", Item: &agentproto.TurnItem{ID: "th-1", Kind: "thought", Status: "running"}},
		{Type: "reasoning_text_delta", SessionID: codexSess.ID, TurnID: turnID, ItemID: "th-1", Delta: "analyzing"},
		{Type: "item_started", SessionID: codexSess.ID, TurnID: turnID, ItemID: "cmd-1", Item: &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Command: "go test ./...", Status: "inProgress"}},
		{Type: "command_output_delta", SessionID: codexSess.ID, TurnID: turnID, ItemID: "cmd-1", Delta: "running...\n"},
		{Type: "item_started", SessionID: codexSess.ID, TurnID: turnID, ItemID: "mcp-1", Item: &agentproto.TurnItem{ID: "mcp-1", Kind: "mcp_tool", ToolName: "search", Status: "running"}},
		{Type: "item_started", SessionID: codexSess.ID, TurnID: turnID, ItemID: "asst-1", Item: &agentproto.TurnItem{ID: "asst-1", Kind: "assistant", Status: "running"}},
		{Type: "agent_delta", SessionID: codexSess.ID, TurnID: turnID, ItemID: "asst-1", Delta: "halfway"},
		{Type: "item_started", SessionID: codexSess.ID, TurnID: turnID, ItemID: "sub-1", Item: &agentproto.TurnItem{
			ID: "sub-1", Kind: "subagent", Status: "running",
			Subagents: []agentproto.SubagentStateMeta{{SubagentID: "child-1", Status: "running"}},
		}},
	} {
		svc.deliverSessionEvent(ev)
	}

	mu.Lock()
	events = nil
	mu.Unlock()

	svc.OnCodexDaemonExited("app-server crashed", "", false)

	mu.Lock()
	captured := append([]agentproto.SessionEvent(nil), events...)
	mu.Unlock()

	turnCompletedIdx := -1
	settled := make(map[string]agentproto.TurnItem)
	for i, ev := range captured {
		if ev.SessionID != codexSess.ID {
			continue
		}
		if ev.Type == "turn_completed" {
			turnCompletedIdx = i
			continue
		}
		if (ev.Type == "item_completed" || ev.Type == "subagent_updated") && ev.Item != nil {
			if turnCompletedIdx != -1 {
				t.Fatalf("item %q settled AFTER turn_completed (idx=%d > %d)", ev.Item.ID, i, turnCompletedIdx)
			}
			settled[ev.Item.ID] = *ev.Item
		}
	}
	if turnCompletedIdx < 0 {
		t.Fatalf("missing turn_completed event: %+v", captured)
	}
	for _, id := range []string{"th-1", "cmd-1", "mcp-1", "asst-1", "sub-1"} {
		it, ok := settled[id]
		if !ok || it.Status != "failed" {
			t.Fatalf("item %q = (%+v, ok=%v), want terminal failed before turn_completed", id, it, ok)
		}
	}
	if settled["asst-1"].Text != "halfway" || settled["cmd-1"].Output != "running...\n" {
		t.Fatalf("expected accumulated streamed content preserved on crash settlement: asst=%+v cmd=%+v", settled["asst-1"], settled["cmd-1"])
	}
	if len(settled["sub-1"].Subagents) != 1 || settled["sub-1"].Subagents[0].Status != "failed" {
		t.Fatalf("expected nested subagent settled failed: %+v", settled["sub-1"])
	}
}
