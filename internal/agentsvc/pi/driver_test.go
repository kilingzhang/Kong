//go:build !ios && !android

package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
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
	for _, ev := range events {
		if ev.Type == "item_started" && ev.Item != nil {
			itemOrder = append(itemOrder, ev.Item.Kind)
		}
	}
	stepCount := len(steps)
	evMu.Unlock()

	wantOrder := []string{"thought", "command", "thought", "assistant"}
	if !slices.Equal(itemOrder, wantOrder) {
		t.Fatalf("chronological item order = %v, want %v", itemOrder, wantOrder)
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
