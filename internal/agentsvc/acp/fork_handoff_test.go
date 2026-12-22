//go:build !ios && !android

package acp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
	"kong/internal/kongdb"
)

type mockGenericACPPeer struct {
	mu           sync.Mutex
	supportsFork bool
	forkCalls    int
	prompts      []string
	nextSessSeq  int
}

func (m *mockGenericACPPeer) factory(_ context.Context, _ acp.SpawnSpec) (acp.StdioPipes, error) {
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()

	go func() {
		defer serverIn.Close()
		defer serverOut.Close()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}

		scanner := bufio.NewScanner(serverIn)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var msg struct {
				ID     json.RawMessage `json:"id,omitempty"`
				Method string          `json:"method,omitempty"`
				Params map[string]any  `json:"params,omitempty"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) != nil || msg.Method == "" {
				continue
			}
			switch msg.Method {
			case "initialize":
				m.mu.Lock()
				canFork := m.supportsFork
				m.mu.Unlock()
				sessCaps := map[string]any{"resume": map[string]any{}}
				if canFork {
					sessCaps["fork"] = map[string]any{}
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"protocolVersion": 1,
						"agentInfo":       map[string]any{"name": "mock-opencode-acp", "version": "1.0.0"},
						"agentCapabilities": map[string]any{
							"loadSession":         true,
							"sessionCapabilities": sessCaps,
						},
					},
				})
			case "session/new", "session/resume", "session/load":
				m.mu.Lock()
				m.nextSessSeq++
				sid := fmt.Sprintf("acp-native-%d", m.nextSessSeq)
				m.mu.Unlock()
				if reqSID, ok := msg.Params["sessionId"].(string); ok && strings.TrimSpace(reqSID) != "" {
					sid = strings.TrimSpace(reqSID)
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"sessionId": sid},
				})
			case "session/fork":
				m.mu.Lock()
				m.forkCalls++
				canFork := m.supportsFork
				m.nextSessSeq++
				forkedSID := fmt.Sprintf("acp-forked-%d", m.nextSessSeq)
				m.mu.Unlock()
				if !canFork {
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32601, "message": "Method not found"},
					})
					continue
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"sessionId": forkedSID},
				})
			case "session/prompt":
				sid, _ := msg.Params["sessionId"].(string)
				var promptText strings.Builder
				if blocks, ok := msg.Params["prompt"].([]any); ok {
					for _, rawBlock := range blocks {
						if blk, ok := rawBlock.(map[string]any); ok {
							if txt, ok := blk["text"].(string); ok {
								promptText.WriteString(txt)
							}
						}
					}
				}
				m.mu.Lock()
				m.prompts = append(m.prompts, promptText.String())
				m.mu.Unlock()
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Ack from ACP."},
						},
					},
				})
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			case "session/close", "session/set_model", "session/set_config_option", "session/set_mcp_servers":
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			}
		}
	}()

	return acp.StdioPipes{
		Stdin:  clientOut,
		Stdout: clientIn,
		Stderr: io.NopCloser(strings.NewReader("")),
		Wait:   func() error { return nil },
		Kill: func() error {
			_ = clientOut.Close()
			_ = serverOut.Close()
			return nil
		},
	}, nil
}

func waitForSessionIdle(t *testing.T, svc *agentsvc.Service, sessionID string) agentproto.Session {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cur, _, ok := svc.FindSession(sessionID); ok && cur.Status == "idle" {
			return cur
		}
		time.Sleep(15 * time.Millisecond)
	}
	cur, _, _ := svc.FindSession(sessionID)
	t.Fatalf("timed out waiting for session %s idle; status=%q err=%q", sessionID, cur.Status, cur.LastError)
	return agentproto.Session{}
}

func TestGenericACPForkNegotiationAndBudgetedFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("unsupported_session_fork_falls_back_to_budgeted_handoff", func(t *testing.T) {
		stateDir := t.TempDir()
		projDir := t.TempDir()
		peer := &mockGenericACPPeer{supportsFork: false}
		svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer svc.Close()

		drv := acp.NewDriver(acp.Options{TransportFactory: peer.factory})
		defer drv.Close()
		svc.RegisterDriver(drv)

		proj, _, err := svc.AddProject("test", projDir)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "OpenCode Long Session",
			Engine:    agentproto.EngineOpenCode,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}

		// Run one turn to bind a native ACP thread.
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Turn 1 initial goal", agentproto.TurnOptions{
			Engine: agentproto.EngineOpenCode,
		}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		sess = waitForSessionIdle(t, svc, sess.ID)

		// Seed a massive 107-turn persisted ACP history (>250 KB) in SQLite to test strict T3 budget enforcement.
		exitZero := int32(0)
		var bigTurns []agentproto.HydrateTurn
		for i := 1; i <= 107; i++ {
			uText := fmt.Sprintf("User prompt %d", i)
			if i == 1 {
				uText = "FIRST_GOAL_OPENCODE: investigate transport framing"
			}
			if i == 107 {
				uText = "LAST_USER_OPENCODE: verify fix deployed"
			}
			aText := fmt.Sprintf("Assistant reply %d %s", i, strings.Repeat("detail ", 30))
			if i == 107 {
				aText = "LAST_ASSISTANT_OPENCODE: deployed everywhere"
			}
			bigTurns = append(bigTurns, agentproto.HydrateTurn{
				TurnID: fmt.Sprintf("t-%03d", i),
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: fmt.Sprintf("u-%03d", i), Kind: "user", Text: uText, Status: "completed"},
					{ID: fmt.Sprintf("c-%03d", i), Kind: "command", Command: fmt.Sprintf("read file_%d.go %s", i, strings.Repeat("x", 180)), Output: strings.Repeat("line\n", 80), ExitCode: &exitZero, Status: "completed"},
					{ID: fmt.Sprintf("a-%03d", i), Kind: "assistant", Text: aText, Status: "completed"},
				},
			})
		}
		rawDoc, err := json.Marshal(map[string]any{
			"session_id": sess.ID,
			"thread_id":  sess.ActiveNativeThreadID(),
			"turns":      bigTurns,
		})
		if err != nil {
			t.Fatalf("marshal bigTurns: %v", err)
		}
		db, err := kongdb.OpenStateDir(stateDir)
		if err != nil {
			t.Fatalf("open kongdb: %v", err)
		}
		if err := db.PutEngineSessionState("acp", sess.ID, string(rawDoc), time.Now().UnixMilli()); err != nil {
			_ = db.Close()
			t.Fatalf("write acp session state: %v", err)
		}
		_ = db.Close()

		// Fork the OpenCode ACP session (backend does NOT advertise sessionCapabilities.fork).
		forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
			SessionID: sess.ID,
			Title:     "Forked OpenCode",
		})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
		if peer.forkCalls != 0 {
			t.Fatalf("expected 0 session/fork RPC calls when capability is not negotiated, got %d", peer.forkCalls)
		}
		if forked.ActiveNativeThreadID() != "" {
			t.Fatalf("expected empty native thread ID on portable fork fallback, got %q", forked.ActiveNativeThreadID())
		}
		if forked.SideChat == nil || forked.SideChat.ContextDigest == "" {
			t.Fatal("expected portable budgeted ContextDigest on forked ACP session")
		}
		if len(forked.SideChat.ContextDigest) > agentsvc.DefaultHandoffTokenCap {
			t.Fatalf("ContextDigest len=%d exceeds DefaultHandoffTokenCap=%d", len(forked.SideChat.ContextDigest), agentsvc.DefaultHandoffTokenCap)
		}
		for _, want := range []string{
			"Context handoff (full_thread_summary):",
			"FIRST_GOAL_OPENCODE: investigate transport framing",
			"LAST_USER_OPENCODE: verify fix deployed",
			"LAST_ASSISTANT_OPENCODE: deployed everywhere",
		} {
			if !strings.Contains(forked.SideChat.ContextDigest, want) {
				t.Fatalf("ContextDigest missing %q", want)
			}
		}

		// Send first turn on forked session and verify the user's new prompt is delivered intact after the bounded handoff.
		const newUserPrompt = "深度调研下 https://www.v2ex.com/t/1258592 这个方案"
		if _, _, err := svc.StartTurnWithOptions(ctx, forked.ID, newUserPrompt, agentproto.TurnOptions{
			Engine: agentproto.EngineOpenCode,
		}); err != nil {
			t.Fatalf("StartTurnWithOptions on fork: %v", err)
		}
		forked = waitForSessionIdle(t, svc, forked.ID)
		if forked.SideChat == nil || !forked.SideChat.ContextDelivered {
			t.Fatal("expected ContextDelivered=true after first turn on forked ACP session")
		}

		peer.mu.Lock()
		lastPrompt := peer.prompts[len(peer.prompts)-1]
		peer.mu.Unlock()
		if !strings.Contains(lastPrompt, newUserPrompt) {
			t.Fatalf("forked turn prompt missing user request %q", newUserPrompt)
		}
		if !strings.Contains(lastPrompt, "LAST_ASSISTANT_OPENCODE: deployed everywhere") {
			t.Fatalf("forked turn prompt missing portable handoff context")
		}
		// Kong's instructions come ahead of the handoff and are not part of its
		// budget.
		_, carried, found := strings.Cut(lastPrompt, "</kong_instructions>")
		if !found {
			carried = lastPrompt
		}
		if len(carried) > agentsvc.DefaultHandoffTokenCap+2048 {
			t.Fatalf("forked turn prompt len=%d unexpectedly large", len(carried))
		}

		// Hydrate forked session and verify conversation context is stripped cleanly from the visible user turn.
		hyd, err := svc.HydrateSession(ctx, forked.ID)
		if err != nil {
			t.Fatalf("HydrateSession: %v", err)
		}
		// It opens with the latest 50 turns; the older pages hold the rest
		// of the 107 copied turns and the new one.
		if len(hyd.Turns) != agentsvc.HydrateTurnsPage() || hyd.HasEarlierTurns == nil || !*hyd.HasEarlierTurns {
			t.Fatalf("expected the latest %d turns with earlier ones marked, got %d", agentsvc.HydrateTurnsPage(), len(hyd.Turns))
		}
		total, before := len(hyd.Turns), hyd.Turns[0].TurnID
		for range 10 {
			older, err := svc.LoadOlderTurns(ctx, forked.ID, before)
			if err != nil {
				t.Fatalf("LoadOlderTurns(%s): %v", before, err)
			}
			if len(older.Turns) == 0 {
				break
			}
			total += len(older.Turns)
			before = older.Turns[0].TurnID
			if !older.HasMore {
				break
			}
		}
		if total != 108 {
			t.Fatalf("expected 108 turns (107 copied + 1 new) across the pages, got %d", total)
		}
		lastTurn := hyd.Turns[len(hyd.Turns)-1]
		for _, it := range lastTurn.Items {
			if it.Kind == "user" && it.Text != newUserPrompt {
				t.Fatalf("hydrated user text = %q, want stripped %q", it.Text, newUserPrompt)
			}
		}
	})

	t.Run("supported_session_fork_uses_native_rpc", func(t *testing.T) {
		stateDir := t.TempDir()
		projDir := t.TempDir()
		peer := &mockGenericACPPeer{supportsFork: true}
		svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer svc.Close()

		drv := acp.NewDriver(acp.Options{TransportFactory: peer.factory})
		defer drv.Close()
		svc.RegisterDriver(drv)

		proj, _, err := svc.AddProject("test", projDir)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     "Kimi Native Fork",
			Engine:    agentproto.EngineKimi,
		})
		if err != nil {
			t.Fatalf("CreateSessionWithOptions: %v", err)
		}
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Initial kimi message", agentproto.TurnOptions{
			Engine: agentproto.EngineKimi,
		}); err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}
		sess = waitForSessionIdle(t, svc, sess.ID)

		forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
			SessionID: sess.ID,
			Title:     "Kimi Fork",
		})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
		if peer.forkCalls != 1 {
			t.Fatalf("expected 1 native session/fork RPC call, got %d", peer.forkCalls)
		}
		if !strings.HasPrefix(forked.ActiveNativeThreadID(), "acp-forked-") {
			t.Fatalf("expected native forked thread ID, got %q", forked.ActiveNativeThreadID())
		}
		if forked.SideChat != nil && forked.SideChat.ContextDigest != "" {
			t.Fatalf("expected no inline ContextDigest after native session/fork, got len=%d", len(forked.SideChat.ContextDigest))
		}
	})
}
