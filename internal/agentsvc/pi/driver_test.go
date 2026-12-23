//go:build !ios && !android

package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type fakePiRPCServer struct {
	mu       sync.Mutex
	spawns   []SpawnSpec
	commands []map[string]any
}

func (f *fakePiRPCServer) factory(_ context.Context, spec SpawnSpec) (StdioPipes, error) {
	f.mu.Lock()
	f.spawns = append(f.spawns, spec)
	f.mu.Unlock()

	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()

	go f.serve(serverIn, serverOut)
	return StdioPipes{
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

func (f *fakePiRPCServer) serve(in io.ReadCloser, out io.WriteCloser) {
	defer func() {
		_ = in.Close()
		_ = out.Close()
	}()
	var writeMu sync.Mutex
	send := func(v any) {
		raw, _ := json.Marshal(v)
		raw = append(raw, '\n')
		writeMu.Lock()
		_, _ = out.Write(raw)
		writeMu.Unlock()
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for scanner.Scan() {
		var cmd map[string]any
		if json.Unmarshal(scanner.Bytes(), &cmd) != nil {
			continue
		}
		f.mu.Lock()
		f.commands = append(f.commands, cmd)
		f.mu.Unlock()

		id, _ := cmd["id"].(string)
		typ, _ := cmd["type"].(string)
		switch typ {
		case "get_entries":
			send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
		case "get_available_models":
			send(map[string]any{
				"id":      id,
				"type":    "response",
				"command": "get_available_models",
				"success": true,
				"data": map[string]any{
					"models": []map[string]any{
						{
							"provider":  "anthropic",
							"id":        "claude-sonnet-4-5",
							"name":      "Claude Sonnet 4.5",
							"reasoning": true,
							"input":     []string{"text", "image"},
						},
						{
							"provider":  "openai",
							"id":        "gpt-5.4",
							"name":      "GPT-5.4",
							"reasoning": true,
							"input":     []string{"text", "image"},
						},
					},
				},
			})

		case "get_state":
			send(map[string]any{
				"id":      id,
				"type":    "response",
				"command": "get_state",
				"success": true,
				"data": map[string]any{
					"sessionFile":   "/tmp/pi-session-42.jsonl",
					"thinkingLevel": "medium",
					"model": map[string]any{
						"provider": "anthropic",
						"id":       "claude-sonnet-4-5",
					},
				},
			})

		case "set_model", "set_thinking_level":
			send(map[string]any{
				"id":      id,
				"type":    "response",
				"command": typ,
				"success": true,
			})

		case "prompt":
			send(map[string]any{
				"id":      id,
				"type":    "response",
				"command": "prompt",
				"success": true,
			})
			if sb, _ := cmd["streamingBehavior"].(string); sb == "steer" {
				// Steer acknowledged mid-turn without starting a new turn.
				continue
			}
			// Emit chronologically interleaved thought -> tool -> thought -> assistant!
			send(map[string]any{
				"type": "message_update",
				"assistantMessageEvent": map[string]any{
					"type":  "thinking_delta",
					"delta": "Checking workspace...",
				},
			})
			send(map[string]any{
				"type":       "tool_execution_start",
				"toolCallId": "call-bash-1",
				"toolName":   "bash",
				"args":       map[string]any{"command": "go test ./..."},
			})
			send(map[string]any{
				"type":       "tool_execution_end",
				"toolCallId": "call-bash-1",
				"toolName":   "bash",
				"result":     map[string]any{"content": []map[string]any{{"type": "text", "text": "PASS"}}},
				"isError":    false,
			})
			send(map[string]any{
				"type": "message_update",
				"assistantMessageEvent": map[string]any{
					"type":  "thinking_delta",
					"delta": "Tests are green.",
				},
			})
			send(map[string]any{
				"type": "message_update",
				"assistantMessageEvent": map[string]any{
					"type":  "text_delta",
					"delta": "Done!",
				},
			})
			send(map[string]any{
				"type": "agent_end",
			})

		case "abort":
			send(map[string]any{
				"id":      id,
				"type":    "response",
				"command": "abort",
				"success": true,
			})
			send(map[string]any{
				"type": "agent_end",
			})
		}
	}
}

func TestPiRPCLifecycleChronologicalStreamingAndModels(t *testing.T) {
	fake := &fakePiRPCServer{}
	drv := NewDriver(Options{
		ResolveExecutablePath: func(context.Context) string { return "/opt/custom/pi" },
		TransportFactory:      fake.factory,
	})
	defer drv.Close()

	var evMu sync.Mutex
	var events []agentproto.SessionEvent
	var steps []agentsvc.StepEvent
	turnDone := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:            "sess-pi-1",
		ProviderInstanceID:   "pi:default",
		Cwd:                  "/tmp/repo",
		ResumeNativeThreadID: "/tmp/pi-prev.jsonl",
		Profile: agentproto.ExecutionProfile{
			Model:  "openai/gpt-5.4",
			Effort: "high",
		},
		OnEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
			if ev.Type == "turn_completed" {
				close(turnDone)
			}
		},
		OnStep: func(st agentsvc.StepEvent) {
			evMu.Lock()
			steps = append(steps, st)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Verify spawn used resolved executable path + `--mode rpc --session /tmp/pi-prev.jsonl`.
	fake.mu.Lock()
	if len(fake.spawns) != 1 || fake.spawns[0].ExecutablePath != "/opt/custom/pi" ||
		!slices.Equal(fake.spawns[0].Args, []string{"--mode", "rpc", "--session", "/tmp/pi-prev.jsonl"}) {
		t.Fatalf("unexpected spawn: %+v", fake.spawns)
	}
	fake.mu.Unlock()

	if sess.NativeThreadID() != "/tmp/pi-session-42.jsonl" {
		t.Fatalf("NativeThreadID = %q, want /tmp/pi-session-42.jsonl", sess.NativeThreadID())
	}
	if sess.CurrentModel() != "openai/gpt-5.4" || sess.CurrentEffort() != "high" {
		t.Fatalf("model/effort = (%q, %q), want (openai/gpt-5.4, high)", sess.CurrentModel(), sess.CurrentEffort())
	}

	// Verify ListModels returns cached models from handshake.
	models, err := drv.ListModels(context.Background(), "pi:default")
	if err != nil || len(models) != 2 || models[0].Model != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("ListModels = (%+v, %v)", models, err)
	}

	// Send multimodal prompt with an image file.
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	_ = os.WriteFile(imgPath, []byte{0x89, 0x50, 0x4e, 0x47}, 0o600)

	turnID, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-pi-1",
		Prompt:    "Run tests",
		Media:     []agentproto.MediaInput{{Kind: "image", Path: imgPath, MimeType: "image/png"}},
	})
	if err != nil || turnID == "" {
		t.Fatalf("StartTurn = (%q, %v)", turnID, err)
	}

	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	// Verify exact chronological item order: thought -> command -> thought -> assistant!
	evMu.Lock()
	var itemOrder []string
	completedThoughts := 0
	completedAssistants := 0
	for _, ev := range events {
		if ev.Type == "item_started" && ev.Item != nil {
			itemOrder = append(itemOrder, ev.Item.Kind)
		}
		if ev.Type == "item_completed" && ev.Item != nil {
			switch ev.Item.Kind {
			case "thought":
				completedThoughts++
				if strings.TrimSpace(ev.Item.ThoughtText) == "" || ev.Item.Text != "" {
					t.Fatalf("completed thought item must populate ThoughtText and leave Text empty: %+v", ev.Item)
				}
			case "assistant":
				completedAssistants++
				if strings.TrimSpace(ev.Item.Text) == "" || ev.Item.ThoughtText != "" {
					t.Fatalf("completed assistant item must populate Text and leave ThoughtText empty: %+v", ev.Item)
				}
			}
		}
	}
	stepCount := len(steps)
	evMu.Unlock()

	wantOrder := []string{"thought", "command", "thought", "assistant"}
	if !slices.Equal(itemOrder, wantOrder) {
		t.Fatalf("chronological item order = %v, want %v", itemOrder, wantOrder)
	}
	if completedThoughts != 2 || completedAssistants != 1 {
		t.Fatalf("completed items = (%d thoughts, %d assistants), want (2, 1)", completedThoughts, completedAssistants)
	}
	if stepCount != 1 {
		t.Fatalf("steps observed = %d, want 1", stepCount)
	}

	// Verify ForkSession returns ErrUnsupportedCapability (triggering portable handoff fallback).
	if _, err := sess.ForkSession(context.Background(), agentsvc.ProviderForkOptions{}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ForkSession err = %v, want ErrUnsupportedCapability", err)
	}
	if err := sess.AttachMCP(context.Background(), "http://127.0.0.1:1/mcp", "tok"); !errors.Is(err, agentsvc.ErrDynamicMCPNotSupported) {
		t.Fatalf("AttachMCP err = %v, want ErrDynamicMCPNotSupported", err)
	}
}

func TestPiRPCExtensionUICompactUsageAndIdleTimeout(t *testing.T) {
	var mu sync.Mutex
	var gotUIResp map[string]any
	var compactCalled bool
	uiRespDone := make(chan struct{})

	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = serverOut.Close()
			}()
			var wMu sync.Mutex
			send := func(v any) {
				b, _ := json.Marshal(v)
				b = append(b, '\n')
				wMu.Lock()
				_, _ = serverOut.Write(b)
				wMu.Unlock()
			}
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var msg map[string]any
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				typ, _ := msg["type"].(string)
				id, _ := msg["id"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"models": []map[string]any{{
								"provider": "anthropic", "id": "claude-sonnet-4-5",
								"name": "Claude Sonnet 4.5", "reasoning": true, "contextWindow": 200000,
							}},
						},
					})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"sessionFile": "/tmp/pi-ext.jsonl",
							"model":       map[string]any{"provider": "anthropic", "id": "claude-sonnet-4-5"},
						},
					})
				case "compact":
					mu.Lock()
					compactCalled = true
					mu.Unlock()
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
				case "extension_ui_response":
					mu.Lock()
					gotUIResp = msg
					mu.Unlock()
					close(uiRespDone)
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					// Emit an interactive extension_ui_request (e.g. ask-user-question) and wait for response!
					send(map[string]any{
						"type":    "extension_ui_request",
						"id":      "ui-req-1",
						"method":  "select",
						"title":   "",
						"message": "Choose database driver",
						"options": []string{"sqlite", "postgres"},
					})
					go func() {
						<-uiRespDone
						send(map[string]any{
							"type": "message_end",
							"message": map[string]any{
								"role": "assistant",
								"usage": map[string]any{
									"input": 1200, "cacheRead": 300, "output": 250, "totalTokens": 1750,
								},
							},
						})
						send(map[string]any{"type": "agent_end"})
					}()
				}
			}
		}()
		return StdioPipes{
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

	var keepWarm = true
	var guardMu sync.Mutex
	drv := NewDriver(Options{
		TransportFactory: factory,
		IdleTimeout:      80 * time.Millisecond,
	})
	defer drv.Close()

	var usageSnap *agentproto.TokenUsageSnapshot
	turnDone := make(chan struct{})
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-ext",
		Cwd:       "/tmp/work",
		DelegatedTaskWillWake: func() bool {
			guardMu.Lock()
			defer guardMu.Unlock()
			return keepWarm
		},
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				usageSnap = &cp
			}
			if ev.Type == "turn_completed" {
				close(turnDone)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			if req.ToolName != "PiExtensionUI" || !req.IsUserInput {
				t.Errorf("unexpected approval req: %+v", req)
			}
			return agentproto.RequestDecision{
				Action:  "answered",
				Answers: map[string][]string{"ui-req-1": {"sqlite"}},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-pi-ext",
		Prompt:    "Configure DB",
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	mu.Lock()
	uiResp := gotUIResp
	mu.Unlock()
	if uiResp["id"] != "ui-req-1" || uiResp["value"] != "sqlite" {
		t.Fatalf("unexpected extension_ui_response: %+v", uiResp)
	}
	if usageSnap == nil || usageSnap.TotalTokens != 1750 || usageSnap.ModelContextWindow == nil || *usageSnap.ModelContextWindow != 200000 {
		t.Fatalf("unexpected Pi usage snapshot: %+v", usageSnap)
	}

	// Verify Compact() invokes Pi RPC `compact`.
	piSess := sess.(*Session)
	if err := piSess.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	mu.Lock()
	compacted := compactCalled
	mu.Unlock()
	if !compacted {
		t.Fatal("expected Pi compact RPC to be called")
	}

	// Verify DelegatedTaskWillWake guard keeps session warm, then reaps once cleared.
	time.Sleep(140 * time.Millisecond)
	if !sess.Alive() {
		t.Fatal("expected delegatedTaskWillWake guard to keep idle Pi session alive")
	}
	guardMu.Lock()
	keepWarm = false
	guardMu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for sess.Alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sess.Alive() {
		t.Fatal("expected idle Pi session to be reaped after IdleTimeout once guard cleared")
	}
}

func TestPiUsageDedupReasoningAndCompactStats(t *testing.T) {
	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			send := func(v map[string]any) {
				_ = enc.Encode(v)
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg map[string]any
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				id, _ := msg["id"].(string)
				typ, _ := msg["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"sessionFile": "/tmp/pi-dedup.jsonl",
							"model":       map[string]any{"provider": "anthropic", "id": "claude-sonnet-4-5"},
						},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					// Non-assistant role must be ignored; matching message_end + turn_end must count ONCE.
					send(map[string]any{
						"type": "message_end",
						"message": map[string]any{
							"role":  "user",
							"usage": map[string]any{"input": 999, "output": 10, "totalTokens": 1009},
						},
					})
					usage := map[string]any{
						"input":       1000,
						"cacheRead":   200,
						"cacheWrite":  50,
						"output":      300,
						"reasoning":   120,
						"totalTokens": 1550,
					}
					send(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "usage": usage}})
					send(map[string]any{"type": "turn_end", "message": map[string]any{"role": "assistant", "usage": usage}})
					send(map[string]any{"type": "agent_end"})
				case "compact":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
				case "get_session_stats":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"contextUsage": map[string]any{"tokens": 420, "contextWindow": 200000},
						},
					})
				}
			}
		}()
		return StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{TransportFactory: factory})
	defer drv.Close()

	var mu sync.Mutex
	var snaps []*agentproto.TokenUsageSnapshot
	turnDone := make(chan struct{}, 2)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-dedup",
		Cwd:       t.TempDir(),
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				mu.Lock()
				snaps = append(snaps, &cp)
				mu.Unlock()
			}
			if ev.Type == "turn_completed" {
				turnDone <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-pi-dedup", Prompt: "Go"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Pi turn")
	}

	mu.Lock()
	if len(snaps) != 1 {
		mu.Unlock()
		t.Fatalf("expected exactly 1 token_usage_updated across message_end+turn_end, got %d", len(snaps))
	}
	first := snaps[0]
	mu.Unlock()
	if first.TotalTokens != 1550 || first.InputTokens != 1250 || first.CachedInputTokens != 200 ||
		first.OutputTokens != 300 || first.ReasoningOutputTokens != 120 || first.LastReasoningOutputTokens != 120 {
		t.Fatalf("unexpected dedup/reasoning snapshot = %+v", first)
	}

	if err := sess.(*Session).Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(snaps) != 2 {
		t.Fatalf("expected post-compact get_session_stats usage event, got %d", len(snaps))
	}
	comp := snaps[1]
	if comp.LastTurnTotalTokens != 420 || comp.LastInputTokens != 0 || comp.TotalTokens != 1550 ||
		comp.ModelContextWindow == nil || *comp.ModelContextWindow != 200000 {
		t.Fatalf("unexpected post-compact stats snapshot = %+v", comp)
	}
}

func TestPiLookupProviderForModelHandlesNestedIDs(t *testing.T) {
	d := NewDriver(Options{})
	models, provMap, idMap, ctxWinMap := parsePiModelsData(json.RawMessage(`{
		"models": [
			{"provider": "magpie", "id": "auto/deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash"},
			{"provider": "anthropic", "id": "claude-sonnet-4-5", "name": "Claude Sonnet 4.5"}
		]
	}`))
	if len(models) != 2 {
		t.Fatalf("models = %d, want 2", len(models))
	}
	d.cacheModels(models, provMap, idMap, ctxWinMap)

	cases := []struct {
		input    string
		provider string
		modelID  string
	}{
		{"auto/deepseek-v4.1-flash", "magpie", "auto/deepseek-v4.1-flash"},
		{"magpie/auto/deepseek-v4.1-flash", "magpie", "auto/deepseek-v4.1-flash"},
		{"anthropic/claude-sonnet-4-5", "anthropic", "claude-sonnet-4-5"},
		{"claude-sonnet-4-5", "anthropic", "claude-sonnet-4-5"},
		{"openai/gpt-5.4", "openai", "gpt-5.4"},
	}
	for _, tc := range cases {
		provider, modelID := d.lookupProviderForModel(tc.input)
		if provider != tc.provider || modelID != tc.modelID {
			t.Fatalf("lookupProviderForModel(%q) = %q/%q, want %q/%q", tc.input, provider, modelID, tc.provider, tc.modelID)
		}
	}
}

func TestPiAutoRetryKeepsTurnActiveUntilSettled(t *testing.T) {
	var (
		mu       sync.Mutex
		sendFn   func(any)
		steered  bool
		steerCh  = make(chan struct{})
		events   []agentproto.SessionEvent
		turnDone = make(chan agentproto.SessionEvent, 2)
	)

	factory := func(context.Context, SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}
		mu.Lock()
		sendFn = send
		mu.Unlock()

		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = clientOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var cmd map[string]any
				if json.Unmarshal(sc.Bytes(), &cmd) != nil {
					continue
				}
				id, _ := cmd["id"].(string)
				typ, _ := cmd["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"models": []map[string]any{}},
					})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"sessionFile": "/tmp/pi-retry.jsonl",
							"isStreaming": true,
							"model":       map[string]any{"provider": "google-ai-ultra", "id": "gemini-4-hydrogen"},
						},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					if sb, _ := cmd["streamingBehavior"].(string); sb == "steer" {
						mu.Lock()
						steered = true
						mu.Unlock()
						close(steerCh)
						continue
					}
					go func() {
						// Initial attempt hits 503 (assistantMessageEvent.error is an object in Pi).
						send(map[string]any{
							"type": "message_update",
							"assistantMessageEvent": map[string]any{
								"type": "error",
								"error": map[string]any{
									"role":         "assistant",
									"stopReason":   "error",
									"errorMessage": "503 gemini-4-hydrogen is currently experiencing high demand",
								},
							},
						})
						send(map[string]any{
							"type": "message_end",
							"message": map[string]any{
								"role":         "assistant",
								"stopReason":   "error",
								"errorMessage": "503 gemini-4-hydrogen is currently experiencing high demand",
							},
						})
						send(map[string]any{
							"type":      "agent_end",
							"willRetry": true,
							"messages": []map[string]any{{
								"role":         "assistant",
								"stopReason":   "error",
								"errorMessage": "503 gemini-4-hydrogen is currently experiencing high demand",
							}},
						})
						send(map[string]any{
							"type":         "auto_retry_start",
							"attempt":      1,
							"maxAttempts":  3,
							"delayMs":      100,
							"errorMessage": "503 gemini-4-hydrogen is currently experiencing high demand",
						})
						// Wait for caller to verify activeTurn + SteerTurn works during retry!
						<-steerCh
						send(map[string]any{
							"type":    "auto_retry_end",
							"success": true,
							"attempt": 1,
						})
						send(map[string]any{"type": "agent_start"})
						send(map[string]any{
							"type": "message_update",
							"assistantMessageEvent": map[string]any{
								"type":  "text_delta",
								"delta": "Recovered after retry.",
							},
						})
						send(map[string]any{
							"type": "message_end",
							"message": map[string]any{
								"role":       "assistant",
								"stopReason": "stop",
							},
						})
						send(map[string]any{
							"type":      "agent_end",
							"willRetry": false,
						})
						// Simulate post-agent_end compaction before final agent_settled.
						send(map[string]any{"type": "compaction_start", "reason": "overflow"})
						send(map[string]any{"type": "compaction_end", "reason": "overflow", "willRetry": true})
						send(map[string]any{"type": "agent_start"})
						send(map[string]any{"type": "agent_end", "willRetry": false})
						send(map[string]any{"type": "agent_settled", "aborted": false})
					}()
				}
			}
		}()

		return StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{TransportFactory: factory})
	drv.settleCheckInterval = 20 * time.Millisecond
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-retry",
		Cwd:       t.TempDir(),
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				turnDone <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sessClose(ps)

	turnID, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-pi-retry",
		Prompt:    "Keep working",
	})
	if err != nil || turnID == "" {
		t.Fatalf("StartTurn = (%q, %v)", turnID, err)
	}

	// Give RPC events time to emit agent_end(willRetry:true) + auto_retry_start.
	time.Sleep(60 * time.Millisecond)

	mu.Lock()
	completedEarly := false
	for _, ev := range events {
		if ev.Type == "turn_completed" {
			completedEarly = true
		}
	}
	mu.Unlock()
	if completedEarly {
		t.Fatal("turn_completed fired prematurely during auto_retry")
	}

	// Steer during auto_retry must still work with streamingBehavior=steer.
	steeredTurn, wasSteered, err := ps.SteerTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-pi-retry",
		Prompt:    "Steer while retrying",
	})
	if err != nil || !wasSteered || steeredTurn != turnID {
		t.Fatalf("SteerTurn during retry = (%q, %v, %v), want (%q, true, nil)", steeredTurn, wasSteered, err, turnID)
	}

	select {
	case doneEv := <-turnDone:
		if doneEv.Status != "completed" || doneEv.Error != "" {
			t.Fatalf("turn_completed = (%q, %q), want (completed, empty)", doneEv.Status, doneEv.Error)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agent_settled turn_completed")
	}

	mu.Lock()
	defer mu.Unlock()
	if !steered || sendFn == nil {
		t.Fatal("expected steer RPC to reach fake Pi server")
	}
	var gotDelta string
	for _, ev := range events {
		if ev.Type == "agent_delta" {
			gotDelta += ev.Delta
		}
	}
	if gotDelta != "Recovered after retry." {
		t.Fatalf("agent_delta after retry = %q, want %q", gotDelta, "Recovered after retry.")
	}
}

func TestPiAutoRetryExhaustedAndPromptAlreadyProcessingError(t *testing.T) {
	var (
		mu       sync.Mutex
		events   []agentproto.SessionEvent
		turnDone = make(chan agentproto.SessionEvent, 2)
		busyMode bool
	)

	factory := func(context.Context, SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}
		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = clientOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var cmd map[string]any
				if json.Unmarshal(sc.Bytes(), &cmd) != nil {
					continue
				}
				id, _ := cmd["id"].(string)
				typ, _ := cmd["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"models": []map[string]any{}},
					})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"sessionFile": "/tmp/pi-err.jsonl"},
					})
				case "prompt":
					mu.Lock()
					isBusy := busyMode
					mu.Unlock()
					if isBusy {
						send(map[string]any{
							"id":      id,
							"type":    "response",
							"command": "prompt",
							"success": false,
							"error":   "Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message.",
						})
						continue
					}
					send(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
					send(map[string]any{"type": "agent_end", "willRetry": true})
					send(map[string]any{"type": "auto_retry_start", "attempt": 1, "maxAttempts": 3, "delayMs": 50, "errorMessage": "503"})
					send(map[string]any{"type": "auto_retry_end", "success": false, "attempt": 3, "finalError": "503 retries exhausted"})
					send(map[string]any{"type": "agent_settled", "aborted": false})
				}
			}
		}()
		return StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{TransportFactory: factory})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-err",
		Cwd:       t.TempDir(),
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				turnDone <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sessClose(ps)

	if _, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-pi-err", Prompt: "Try"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case doneEv := <-turnDone:
		if doneEv.Status != "failed" || doneEv.Error != "503 retries exhausted" {
			t.Fatalf("turn_completed = (%q, %q), want (failed, 503 retries exhausted)", doneEv.Status, doneEv.Error)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for failed turn_completed")
	}

	mu.Lock()
	events = nil
	busyMode = true
	mu.Unlock()

	_, err = ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-pi-err", Prompt: "Too early"})
	if !agentsvc.IsTurnInProgressError(err) {
		t.Fatalf("StartTurn err = %v, want IsTurnInProgressError", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 0 {
		t.Fatalf("expected no turn_started/turn_completed on rejected prompt, got %+v", events)
	}
}

func TestPiGetStateFallbackSettlesWithoutAgentSettled(t *testing.T) {
	var (
		mu          sync.Mutex
		isStreaming = true
		turnDone    = make(chan agentproto.SessionEvent, 1)
	)

	factory := func(context.Context, SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}
		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = clientOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var cmd map[string]any
				if json.Unmarshal(sc.Bytes(), &cmd) != nil {
					continue
				}
				id, _ := cmd["id"].(string)
				typ, _ := cmd["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"models": []map[string]any{}},
					})
				case "get_state":
					mu.Lock()
					streaming := isStreaming
					mu.Unlock()
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"sessionFile": "/tmp/pi-legacy.jsonl", "isStreaming": streaming},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
					send(map[string]any{"type": "agent_end", "willRetry": false})
				}
			}
		}()
		return StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{TransportFactory: factory})
	drv.settleCheckInterval = 15 * time.Millisecond
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-fallback",
		Cwd:       t.TempDir(),
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDone <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sessClose(ps)

	if _, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-pi-fallback", Prompt: "Go"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// While get_state reports isStreaming=true, turn must not finish.
	select {
	case ev := <-turnDone:
		t.Fatalf("settled prematurely while isStreaming=true: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	mu.Lock()
	isStreaming = false
	mu.Unlock()

	select {
	case ev := <-turnDone:
		if ev.Status != "completed" {
			t.Fatalf("status = %q, want completed", ev.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for get_state fallback settle")
	}
}

func sessClose(ps agentsvc.ProviderSession) {
	if ps != nil {
		_ = ps.Close()
	}
}

func TestPiToolExecutionUpdateEmitsCommandOutputDelta(t *testing.T) {
	var events []agentproto.SessionEvent
	s := &Session{
		sessionID:      "sess-pi-cmd-delta",
		nativeThreadID: "pi-thread-delta",
		activeTurnID:   "turn-1",
		onEvent: func(ev agentproto.SessionEvent) {
			events = append(events, ev)
		},
	}

	s.handleRPCEvent(json.RawMessage(`{"type":"tool_execution_update","toolCallId":"call-42","partialResult":{"output":"chunk-1\n"}}`))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d (%+v)", len(events), events)
	}
	ev := events[0]
	if ev.Type != "command_output_delta" || ev.ItemID != "call-42" || ev.Delta != "chunk-1\n" {
		t.Fatalf("unexpected delta event: %+v", ev)
	}
}

func TestPiRecordMessageUsageNormalizesViaSharedHelper(t *testing.T) {
	var events []agentproto.SessionEvent
	s := &Session{
		sessionID: "sess-pi-usage-norm",
		onEvent: func(ev agentproto.SessionEvent) {
			events = append(events, ev)
		},
	}

	s.recordPiMessageUsage(json.RawMessage(`{
		"message": {
			"role": "assistant",
			"usage": {
				"input": 1000,
				"output": 300,
				"cacheRead": 200,
				"cacheWrite": 50,
				"reasoning": 120,
				"totalTokens": 1550
			}
		}
	}`), "pi-thread-usage", "turn-usage")

	if len(events) != 1 || events[0].TokenUsage == nil {
		t.Fatalf("expected 1 token_usage_updated event, got %+v", events)
	}
	got := events[0].TokenUsage
	if got.InputTokens != 1250 || got.CachedInputTokens != 200 || got.OutputTokens != 300 || got.ReasoningOutputTokens != 120 || got.TotalTokens != 1550 {
		t.Fatalf("unexpected normalized usage: %+v", *got)
	}
}

func TestPiComposePromptMessageFormatsHandoffAndSchedulerContext(t *testing.T) {
	s := &Session{defaultDevInstr: "base dev instr"}
	got := s.composePromptMessage(agentsvc.ProviderTurnRequest{
		Handoff: &agentproto.HandoffBundle{
			Kind:         "user_switch",
			Instruction:  "resume review",
			TouchedFiles: []string{"driver.go"},
		},
		AppendContext: []string{"periodic cron note"},
		Prompt:        "check status",
	})

	for _, want := range []string{
		"base dev instr",
		"<kong_handoff_bundle>",
		"kind: user_switch",
		"instruction: resume review",
		"touched_files: driver.go",
		"</kong_handoff_bundle>",
		"<kong_scheduler_context>\nperiodic cron note\n</kong_scheduler_context>",
		"check status",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("composed prompt missing %q:\n%s", want, got)
		}
	}
}

func TestPiUnexpectedDisconnectIncludesStderrExcerpt(t *testing.T) {
	turnDone := make(chan agentproto.SessionEvent, 1)
	factory := func(context.Context, string, []string, string, []string) (agentsvc.StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		stderrIn, stderrOut := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}
		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = clientOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var cmd map[string]any
				if json.Unmarshal(sc.Bytes(), &cmd) != nil {
					continue
				}
				id, _ := cmd["id"].(string)
				typ, _ := cmd["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"models": []map[string]any{}},
					})
				case "get_commands":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"commands": []map[string]any{}},
					})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"sessionFile": "/tmp/pi-disc.jsonl", "isStreaming": false},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					// Two synchronous io.Pipe writes ensure the first line has been stored in stderrTail before EOF.
					_, _ = stderrOut.Write([]byte("fatal: auth token missing\n"))
					_, _ = stderrOut.Write([]byte("aborting\n"))
					_ = stderrOut.Close()
					_ = serverOut.Close()
					return
				}
			}
		}()
		return agentsvc.StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: stderrIn,
			Wait:   func() error { return errors.New("exit status 1") },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); _ = stderrOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{StdioFactory: factory})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-pi-stderr-disc",
		Cwd:       t.TempDir(),
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDone <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sessClose(ps)

	if _, err := ps.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-pi-stderr-disc", Prompt: "Go"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	select {
	case ev := <-turnDone:
		if ev.Status != "failed" {
			t.Fatalf("status = %q, want failed", ev.Status)
		}
		if !strings.Contains(ev.Error, "fatal: auth token missing") {
			t.Fatalf("expected stderr excerpt in Error, got %q", ev.Error)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn_completed after disconnect")
	}
}

func TestPiComposePromptIncludesAttachedAndCreationBaseInstructionsOnce(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:            t.TempDir(),
		CreationModeEnabled: func() bool { return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("pi-inst", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Attached",
		Engine:    agentproto.EnginePi,
	})
	if err != nil {
		t.Fatal(err)
	}
	updatedSess, _, err := svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.AttachedWorkspace = &agentproto.AttachedWorkspaceState{
			Attachment: &kongproto.WorkspaceAttachment{HostOS: "darwin"},
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: svc})
	s := &Session{driver: drv, sessionID: sess.ID, defaultDevInstr: svc.ComposeSessionDeveloperInstructions(updatedSess, proj, "profile rule")}
	msg := s.composePromptMessage(agentsvc.ProviderTurnRequest{
		DeveloperInstr: "turn override rule",
		Prompt:         "hello",
	})
	if strings.Count(msg, "workspace_exec") != 1 || !strings.Contains(msg, "turn override rule") {
		t.Fatalf("expected single attached workspace block with turn rule, got:\n%s", msg)
	}
}

func TestPiSelectAllowsTypedAnswerWhileConfirmRemainsChoicesOnly(t *testing.T) {
	runCase := func(method string, options []string, wantChoicesOnly bool, typedAns string) (bool, map[string]any) {
		var mu sync.Mutex
		var seenChoicesOnly bool
		var gotResp map[string]any
		respDone := make(chan struct{})

		factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
			clientIn, serverOut := io.Pipe()
			serverIn, clientOut := io.Pipe()
			go func() {
				defer serverIn.Close()
				defer serverOut.Close()
				enc := json.NewEncoder(serverOut)
				sc := bufio.NewScanner(serverIn)
				for sc.Scan() {
					var msg map[string]any
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					typ, _ := msg["type"].(string)
					id, _ := msg["id"].(string)
					switch typ {
					case "get_entries":
						_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
					case "get_available_models", "get_state":
						_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
					case "extension_ui_response":
						mu.Lock()
						gotResp = msg
						mu.Unlock()
						close(respDone)
					case "prompt":
						_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
						_ = enc.Encode(map[string]any{
							"type":    "extension_ui_request",
							"id":      "ui-" + method,
							"method":  method,
							"title":   "Pick",
							"message": "Choose option",
							"options": options,
						})
						go func() {
							<-respDone
							_ = enc.Encode(map[string]any{"type": "agent_end"})
						}()
					}
				}
			}()
			return StdioPipes{
				Stdin: clientOut, Stdout: clientIn, Stderr: io.NopCloser(strings.NewReader("")),
				Wait: func() error { return nil },
				Kill: func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
			}, nil
		}

		drv := NewDriver(Options{TransportFactory: factory})
		defer drv.Close()
		done := make(chan struct{})
		sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
			SessionID: "sess-pi-" + method, Cwd: t.TempDir(),
			OnEvent: func(ev agentproto.SessionEvent) {
				if ev.Type == "turn_completed" {
					close(done)
				}
			},
			OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
				var parsed struct {
					Questions []struct {
						ChoicesOnly bool `json:"choicesOnly"`
					} `json:"questions"`
				}
				_ = json.Unmarshal(req.Arguments, &parsed)
				if len(parsed.Questions) > 0 {
					mu.Lock()
					seenChoicesOnly = parsed.Questions[0].ChoicesOnly
					mu.Unlock()
				}
				return agentproto.RequestDecision{
					Action:  "accept",
					Answers: map[string][]string{"ui-" + method: {typedAns}},
				}, nil
			},
		})
		if err != nil {
			t.Fatalf("OpenSession(%s): %v", method, err)
		}
		if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Go"}); err != nil {
			t.Fatalf("StartTurn(%s): %v", method, err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("timeout(%s)", method)
		}
		mu.Lock()
		defer mu.Unlock()
		if seenChoicesOnly != wantChoicesOnly {
			t.Fatalf("%s choicesOnly = %v, want %v", method, seenChoicesOnly, wantChoicesOnly)
		}
		return seenChoicesOnly, gotResp
	}

	_, selectResp := runCase("select", []string{"sqlite", "postgres"}, false, "duckdb custom")
	if selectResp["value"] != "duckdb custom" {
		t.Fatalf("expected Pi select to forward typed value, got %+v", selectResp)
	}
	_, confirmResp := runCase("confirm", nil, true, "Confirm")
	if confirmResp["confirmed"] != true {
		t.Fatalf("expected Pi confirm to keep boolean protocol, got %+v", confirmResp)
	}
}
