//go:build !ios && !android

package antigravity

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravityForkRewindAndLegacyDigestBudgetAlignment(t *testing.T) {
	ctx := context.Background()

	// 1. Default agy (no sessionCapabilities.fork): 107-turn fork falls back to <=16KB budgeted handoff,
	//    keeps user prompt intact, and rescues pre-persisted 241KB legacy ContextDigest at delivery time.
	t.Run("unsupported_fork_budgeted_and_legacy_rescue", func(t *testing.T) {
		projDir := t.TempDir()
		peer := newMockACPPeer(t)
		var (
			promptMu   sync.Mutex
			seenPrompt []string
		)
		peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
			var sb strings.Builder
			for _, blk := range prompt {
				if txt, ok := blk["text"].(string); ok {
					sb.WriteString(txt)
				}
			}
			promptMu.Lock()
			seenPrompt = append(seenPrompt, sb.String())
			promptMu.Unlock()
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled cleanly."},
			})
			return "end_turn", nil
		}

		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyTestForkKey",
		}); err != nil {
			t.Fatalf("ConfigureAntigravityAuth: %v", err)
		}

		proj, _, err := svc.AddProject("test", projDir)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Long Agy Session",
			Engine:    agentproto.EngineAntigravity,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		// Seed 107 turns (>250 KB) matching the real-world a719e727 incident.
		exitZero := int32(0)
		var bigTurns []agentproto.HydrateTurn
		for i := 1; i <= 107; i++ {
			uText := fmt.Sprintf("Turn %d prompt", i)
			if i == 1 {
				uText = "AGY_INITIAL_GOAL: 深度排查下现在 p2p 的实现"
			}
			if i == 107 {
				uText = "AGY_LATEST_USER: 全设备同步安装完成没"
			}
			aText := fmt.Sprintf("Turn %d response %s", i, strings.Repeat("info ", 35))
			if i == 107 {
				aText = "AGY_LATEST_ASSISTANT: 全设备已构建并更新完成"
			}
			bigTurns = append(bigTurns, agentproto.HydrateTurn{
				TurnID: fmt.Sprintf("turn-%03d", i),
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: fmt.Sprintf("u-%03d", i), Kind: "user", Text: uText, Status: "completed"},
					{ID: fmt.Sprintf("c-%03d", i), Kind: "command", Command: fmt.Sprintf("git grep -n sym_%d internal/ %s", i, strings.Repeat("z", 180)), Output: strings.Repeat("hit\n", 80), ExitCode: &exitZero, Status: "completed"},
					{ID: fmt.Sprintf("a-%03d", i), Kind: "assistant", Text: aText, Status: "completed"},
				},
			})
		}
		svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
			SessionID: sess.ID,
			ThreadID:  "agy-src-thread-1",
			Turns:     bigTurns,
		})
		_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-src-thread-1", time.Now().UnixMilli())
		})
		if err != nil {
			t.Fatalf("UpdateSession: %v", err)
		}

		// Fork without sessionCapabilities.fork.
		forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
			SessionID: sess.ID,
			Title:     "Forked Agy Long",
		})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
		if peer.forkCalls != 0 {
			t.Fatalf("expected 0 session/fork calls when unadvertised, got %d", peer.forkCalls)
		}
		if forked.SideChat == nil || forked.SideChat.ContextDigest == "" {
			t.Fatal("expected portable ContextDigest on forked Antigravity session")
		}
		if len(forked.SideChat.ContextDigest) > agentsvc.DefaultHandoffTokenCap {
			t.Fatalf("fork ContextDigest len=%d exceeds DefaultHandoffTokenCap=%d", len(forked.SideChat.ContextDigest), agentsvc.DefaultHandoffTokenCap)
		}
		for _, want := range []string{
			"Context handoff (full_thread_summary):",
			"AGY_INITIAL_GOAL: 深度排查下现在 p2p 的实现",
			"AGY_LATEST_USER: 全设备同步安装完成没",
			"AGY_LATEST_ASSISTANT: 全设备已构建并更新完成",
		} {
			if !strings.Contains(forked.SideChat.ContextDigest, want) {
				t.Fatalf("fork ContextDigest missing %q", want)
			}
		}

		// Verify Antigravity rewind on 107 turns also obeys the strict budget.
		rewound, err := svc.RollbackSession(ctx, sess.ID, 1)
		if err != nil {
			t.Fatalf("RollbackSession: %v", err)
		}
		if len(rewound.Turns) != 106 {
			t.Fatalf("expected 106 turns after rollback, got %d", len(rewound.Turns))
		}
		rewoundSess, _, _ := svc.FindSession(sess.ID)
		if rewoundSess.SideChat == nil || len(rewoundSess.SideChat.ContextDigest) == 0 || len(rewoundSess.SideChat.ContextDigest) > agentsvc.DefaultHandoffTokenCap {
			t.Fatalf("expected budgeted rewind ContextDigest <= %d, got len=%d", agentsvc.DefaultHandoffTokenCap, len(rewoundSess.SideChat.ContextDigest))
		}

		// Simulate a legacy pre-upgrade 241 KB ContextDigest already stored on forked session
		// and verify startAntigravityTurn rescues it at delivery time so the user's new prompt is NEVER truncated.
		var legacy strings.Builder
		legacy.WriteString("This session was forked from an earlier conversation. Prior conversation history:\n")
		for i := 0; i < 1600; i++ {
			fmt.Fprintf(&legacy, "- Command: read internal/kongd/file_%04d.go %s\n", i, strings.Repeat("x", 120))
		}
		_, _, err = svc.Store().UpdateSession(forked.ID, func(st *agentproto.Session) {
			sc := st.EnsureSideChatState()
			sc.ContextDigest = legacy.String()
			sc.ContextDelivered = false
		})
		if err != nil {
			t.Fatalf("inject legacy digest: %v", err)
		}

		const userQuestion = "深度调研下 https://www.v2ex.com/t/1258592 这个方案"
		if _, _, err := svc.StartTurnWithOptions(ctx, forked.ID, userQuestion, agentproto.TurnOptions{
			Engine: agentproto.EngineAntigravity,
		}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur, _, ok := svc.FindSession(forked.ID); ok && cur.Status == "idle" {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		promptMu.Lock()
		gotPrompts := append([]string(nil), seenPrompt...)
		promptMu.Unlock()
		if len(gotPrompts) == 0 {
			t.Fatal("expected Antigravity prompt to be delivered")
		}
		delivered := gotPrompts[len(gotPrompts)-1]
		if len(delivered) > agentsvc.DefaultHandoffTokenCap+4096 {
			t.Fatalf("delivered prompt len=%d exceeded budgeted ceiling (legacy 241KB digest was not re-budgeted!)", len(delivered))
		}
		if !strings.Contains(delivered, userQuestion) {
			t.Fatalf("delivered prompt missing user question %q", userQuestion)
		}
		if !strings.Contains(delivered, "AGY_LATEST_ASSISTANT: 全设备已构建并更新完成") {
			t.Fatalf("delivered prompt missing re-selected latest assistant turn")
		}
	})

	// 2. Future agy with sessionCapabilities.fork advertised -> native session/fork is invoked!
	t.Run("advertised_session_fork_uses_native_rpc", func(t *testing.T) {
		projDir := t.TempDir()
		peer := newMockACPPeer(t)
		peer.initCapabilities = map[string]any{
			"sessionCapabilities": map[string]any{
				"resume": map[string]any{},
				"fork":   map[string]any{},
				"list":   map[string]any{},
			},
		}

		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyTestForkKey2",
		}); err != nil {
			t.Fatalf("ConfigureAntigravityAuth: %v", err)
		}

		proj, _, err := svc.AddProject("test", projDir)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Native Fork Agy",
			Engine:    agentproto.EngineAntigravity,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}
		svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
			SessionID: sess.ID,
			ThreadID:  "agy-thread-native-1",
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-1",
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "u-1", Kind: "user", Text: "hello", Status: "completed"},
						{ID: "a-1", Kind: "assistant", Text: "world", Status: "completed"},
					},
				},
			},
		})
		_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
			st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thread-native-1", time.Now().UnixMilli())
		})
		if err != nil {
			t.Fatalf("UpdateSession: %v", err)
		}

		forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
			SessionID: sess.ID,
			Title:     "Native Forked Agy",
		})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
		if peer.forkCalls != 1 {
			t.Fatalf("expected 1 native session/fork call when advertised, got %d", peer.forkCalls)
		}
		if !strings.HasPrefix(forked.ActiveNativeThreadID(), "agy-fork-") {
			t.Fatalf("expected native forked thread id, got %q", forked.ActiveNativeThreadID())
		}
		if forked.SideChat != nil && forked.SideChat.ContextDigest != "" {
			t.Fatalf("expected no inline ContextDigest after native session/fork, got len=%d", len(forked.SideChat.ContextDigest))
		}
	})
}


func TestResourceProtectionAntigravityRetainsNativeSessionAndDrainsFIFO(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "resource-test-key"}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("resource", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newSession := func(title string) agentproto.Session {
		t.Helper()
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID, Title: title, Engine: agentproto.EngineAntigravity, RuntimeMode: agentproto.RuntimeModeReadOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	a, b := newSession("A"), newSession("B")
	var mu sync.Mutex
	var started []string
	var originalA, originalB *mockACPPeerConn
	firstA := make(chan struct{})
	firstB := make(chan struct{})
	finishB := make(chan struct{})
	defer close(finishB)
	peer.promptHandler = func(conn *mockACPPeerConn, sid string, blocks []map[string]any) (string, error) {
		var texts []string
		for _, block := range blocks {
			if txt, ok := block["text"].(string); ok {
				texts = append(texts, txt)
			}
		}
		text := strings.Join(texts, "\n")
		switch {
		case strings.Contains(text, "resource workload A"):
			mu.Lock()
			originalA = conn
			started = append(started, sid+": workload")
			mu.Unlock()
			close(firstA)
			for {
				peer.mu.Lock()
				cancelled := slices.Contains(peer.cancelledSessions, sid)
				peer.mu.Unlock()
				if cancelled {
					return "cancelled", nil
				}
				if !waitResourceCheck(ctx, 10*time.Millisecond) {
					return "", ctx.Err()
				}
			}
		case strings.Contains(text, "resource workload B"):
			mu.Lock()
			originalB = conn
			mu.Unlock()
			close(firstB)
			select {
			case <-finishB:
				return "end_turn", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case strings.Contains(text, "KONG_RESOURCE_DIAGNOSIS "):
			mu.Lock()
			started = append(started, sid+": diagnosis")
			mu.Unlock()
			_, after, _ := strings.Cut(text, "\nKONG_RESOURCE_DIAGNOSIS ")
			id, _, _ := strings.Cut(after, " ")
			conn.sendUpdate(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "The resource workload stopped before any changes were made.\nKONG_RESOURCE_DIAGNOSIS " + id + " safe_to_continue"},
			})
		case strings.Contains(text, "first queued message"):
			mu.Lock()
			started = append(started, sid+": first")
			mu.Unlock()
		case strings.Contains(text, "second queued message"):
			mu.Lock()
			started = append(started, sid+": second")
			mu.Unlock()
		}
		return "end_turn", nil
	}
	startedA, turnA, err := svc.StartTurn(ctx, a.ID, "resource workload A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	startedB, turnB, err := svc.StartTurn(ctx, b.ID, "resource workload B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, ready := range []chan struct{}{firstA, firstB} {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("shared ACP test turns did not start")
		}
	}
	for _, msg := range []string{"first queued message", "second queued message"} {
		if result, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: a.ID, Prompt: msg}); err != nil || result.Dispatched {
			t.Fatalf("enqueue: %+v %v", result, err)
		}
	}
	var checks int
	actions := agentsvc.ResourceProtectionActions{
		Cleanup: func(context.Context, resourcediag.Exceedance) error { return nil },
		Recheck: func(_ context.Context, e resourcediag.Exceedance) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			checks++
			return e.SessionID == a.ID && e.TurnID == turnA, nil
		},
	}
	event := resourcediag.Exceedance{
		SessionID: a.ID, TurnID: turnA, At: time.Now(), CPUExceeded: true,
		CPUPercent: 121, Limits: resourcediag.Limits{CPUPercent: 40},
	}
	if err := svc.ProtectSessionResources(ctx, event, actions); err != nil {
		t.Fatal(err)
	}
	for {
		mu.Lock()
		complete := len(started) >= 4
		mu.Unlock()
		if complete {
			break
		}
		if !waitResourceCheck(ctx, 10*time.Millisecond) {
			st, _, _ := svc.Store().FindSession(a.ID)
			t.Fatalf("diagnosis and queue did not finish: %+v", st.ResourceProtection)
		}
	}
	idA, idB := startedA.ActiveNativeThreadID(), startedB.ActiveNativeThreadID()
	mu.Lock()
	got := slices.Clone(started)
	sameConnection := originalA == originalB
	gotChecks := checks
	mu.Unlock()
	if !sameConnection || gotChecks != 2 || !slices.Equal(got, []string{idA + ": workload", idA + ": diagnosis", idA + ": first", idA + ": second"}) {
		t.Fatalf("connection=%v rechecks=%d prompts=%v", sameConnection, gotChecks, got)
	}
	peer.mu.Lock()
	cancelled, closed, created := slices.Clone(peer.cancelledSessions), slices.Clone(peer.closedSessions), slices.Clone(peer.createdSessions)
	peer.mu.Unlock()
	if !slices.Equal(cancelled, []string{idA}) || !slices.Equal(closed, []string{idA}) || !slices.Equal(created, []string{idA, idB}) {
		t.Fatalf("scoped ACP operations canceled=%v closed=%v created=%v", cancelled, closed, created)
	}
	if current := svc.ActiveTurnForSession(b.ID); current != turnB {
		t.Fatalf("B's original turn changed to %q", current)
	}
}

func TestAntigravityProbeActiveTurnActivityDetectsTaskLogGrowthAndFreeze(t *testing.T) {
	prevLogsFn := inspectAntigravityBackgroundTaskLogsFn
	t.Cleanup(func() { inspectAntigravityBackgroundTaskLogsFn = prevLogsFn })

	logPath := filepath.Join(t.TempDir(), "task-4097.log")
	if err := os.WriteFile(logPath, []byte("started\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inspectAntigravityBackgroundTaskLogsFn = func(string, int64) (map[string]string, error) {
		return map[string]string{"call_in_turn_4097": logPath}, nil
	}

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	drv := mustAgyDriver(t, svc)

	inTurn := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_in_turn_4097",
			"title":         "python3 migrate_agentsvc.py",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "python3 migrate_agentsvc.py"},
		})
		close(inTurn)
		<-release
		return "cancelled", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("AgyBlindSpot", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "run migration", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	<-inTurn

	var (
		ts     *agyActiveTurnState
		probe1 agentsvc.TurnStallProbeResult
	)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ts = drv.antigravityActiveTurnForSession(sess.ID)
		if ts != nil {
			ts.mu.Lock()
			if ts.dbPath == "" {
				ts.dbPath = filepath.Join(t.TempDir(), "conv.db")
			}
			ts.mu.Unlock()
			probe1 = drv.ProbeActiveTurnActivity(sess.ID, nil, nil, nil, time.Now())
			if probe1.IsAntigravity && probe1.HasOpenNonDaemonTools {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ts == nil {
		t.Fatal("expected active antigravity turn state")
	}
	if !probe1.IsAntigravity || !probe1.HasOpenNonDaemonTools || probe1.ActiveCommand == "" || probe1.LogPaths["call_in_turn_4097"] != logPath {
		t.Fatalf("unexpected initial probe: %+v", probe1)
	}
	if err := os.WriteFile(logPath, []byte("started\nmore bytes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	probe2 := drv.ProbeActiveTurnActivity(sess.ID, probe1.LogPaths, probe1.LogStats, probe1.ChildSteps, time.Now())
	if !probe2.Grew {
		t.Fatalf("expected Grew=true after task log growth, got %+v", probe2)
	}
	probe3 := drv.ProbeActiveTurnActivity(sess.ID, probe2.LogPaths, probe2.LogStats, probe2.ChildSteps, time.Now())
	if probe3.Grew {
		t.Fatalf("expected Grew=false when task log freezes, got %+v", probe3)
	}
}

func TestAntigravitySourceBusySkipsForkAndPromptErrorRestoresContext(t *testing.T) {
	ctx := context.Background()
	projDir := t.TempDir()
	peer := newMockACPPeer(t)
	peer.initCapabilities = map[string]any{
		"sessionCapabilities": map[string]any{
			"resume": map[string]any{},
			"fork":   map[string]any{},
			"list":   map[string]any{},
		},
	}
	var (
		promptMu    sync.Mutex
		promptCount int
		gotPrompts  []string
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		var sb strings.Builder
		for _, blk := range prompt {
			if txt, ok := blk["text"].(string); ok {
				sb.WriteString(txt)
			}
		}
		promptMu.Lock()
		promptCount++
		n := promptCount
		gotPrompts = append(gotPrompts, sb.String())
		promptMu.Unlock()
		if n == 1 {
			return "", fmt.Errorf("transient network refusal before prompt acceptance")
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Retry succeeded with handoff."},
		})
		return "end_turn", nil
	}

	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestDeepAuditKey",
	}); err != nil {
		t.Fatalf("configureAuth: %v", err)
	}
	proj, _, err := svc.AddProject("audit", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Busy Source Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-busy-src-1",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: "BUSY_SRC_GOAL", Status: "completed"},
					{ID: "a-1", Kind: "assistant", Text: "BUSY_SRC_REPLY", Status: "completed"},
				},
			},
		},
	})
	_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-busy-src-1", time.Now().UnixMilli())
		st.Status = "running"
	})
	if err != nil {
		t.Fatalf("mark running: %v", err)
	}

	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
		SessionID: sess.ID,
		Title:     "Fork While Source Busy",
	})
	if err != nil {
		t.Fatalf("ForkSession while busy: %v", err)
	}
	if peer.forkCalls != 0 {
		t.Fatalf("expected 0 native session/fork calls while source is busy, got %d", peer.forkCalls)
	}
	if forked.SideChat == nil || !strings.Contains(forked.SideChat.ContextDigest, "BUSY_SRC_REPLY") {
		t.Fatalf("expected portable handoff fallback while source is busy, got %+v", forked.SideChat)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, forked.ID, "First attempt fails", agentproto.TurnOptions{Engine: agentproto.EngineAntigravity}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cur, _, ok := svc.FindSession(forked.ID); ok && cur.Status == "error" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	afterFail, _, _ := svc.FindSession(forked.ID)
	if afterFail.SideChat == nil || afterFail.SideChat.ContextDelivered {
		t.Fatalf("expected ContextDelivered=false after pre-output prompt failure, got %+v", afterFail.SideChat)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, forked.ID, "Second attempt succeeds", agentproto.TurnOptions{Engine: agentproto.EngineAntigravity}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cur, _, ok := svc.FindSession(forked.ID); ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	afterOK, _, _ := svc.FindSession(forked.ID)
	if afterOK.SideChat == nil || !afterOK.SideChat.ContextDelivered {
		t.Fatalf("expected ContextDelivered=true after retry succeeded, got %+v", afterOK.SideChat)
	}
	promptMu.Lock()
	defer promptMu.Unlock()
	if len(gotPrompts) < 2 || !strings.Contains(gotPrompts[1], "BUSY_SRC_REPLY") {
		t.Fatalf("expected retry prompt to still include portable handoff context; prompts=%d", len(gotPrompts))
	}
}

