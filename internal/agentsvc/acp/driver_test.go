//go:build !ios && !android

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type fakeACPServer struct {
	mu          sync.Mutex
	spawns      []SpawnSpec
	requests    []recordedACPReq
	failFork    bool
	allowModels bool
}

type recordedACPReq struct {
	Method string
	Params map[string]any
}

func (f *fakeACPServer) factory(ctx context.Context, spec SpawnSpec) (StdioPipes, error) {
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

func (f *fakeACPServer) serve(in io.ReadCloser, out io.WriteCloser) {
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
		var msg struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method,omitempty"`
			Params map[string]any  `json:"params,omitempty"`
		}
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		if msg.Method == "" {
			continue
		}
		f.mu.Lock()
		f.requests = append(f.requests, recordedACPReq{Method: msg.Method, Params: msg.Params})
		failFork := f.failFork
		allowModels := f.allowModels
		f.mu.Unlock()

		switch msg.Method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "fake-acp", "version": "1.0.0"},
					"agentCapabilities": map[string]any{
						"loadSession": true,
						"sessionCapabilities": map[string]any{
							"resume": map[string]any{},
							"fork":   map[string]any{},
						},
					},
				},
			})

		case "session/new", "session/resume", "session/load":
			cfgOpts := []map[string]any{
				{
					"id":           "thought_level",
					"name":         "Reasoning Effort",
					"category":     "thought_level",
					"type":         "select",
					"currentValue": "medium",
					"options": []map[string]any{
						{"value": "low", "name": "Low"},
						{"value": "medium", "name": "Medium"},
						{"value": "high", "name": "High"},
					},
				},
			}
			res := map[string]any{
				"sessionId":     "acp-sess-100",
				"configOptions": cfgOpts,
			}
			if allowModels {
				res["models"] = map[string]any{
					"currentModelId": "kimi-k2",
					"availableModels": []map[string]any{
						{"modelId": "kimi-k2", "name": "Kimi K2"},
						{"modelId": "kimi-k2-thinking", "name": "Kimi K2 Thinking"},
					},
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})

		case "session/set_model":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/set_config_option":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/prompt":
			sid, _ := msg.Params["sessionId"].(string)
			send(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "Inspecting code"},
					},
				},
			})
			send(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "All checks passed."},
					},
				},
			})
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})

		case "session/fork":
			if failFork {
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
				"result":  map[string]any{"sessionId": "acp-sess-fork-200"},
			})

		case "session/close", "session/set_mcp_servers":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		}
	}
}

func TestACPAllFiveBackendsAndMCPBridgeAttachment(t *testing.T) {
	cases := []struct {
		instanceID string
		wantBin    string
		wantArg0   string
	}{
		{"acp:agy", "agy", "acp"},
		{"acp:antigravity", "agy", "acp"},
		{"acp:kimi", "kimi", "acp"},
		{"acp:grok", "grok", "acp"},
		{"acp:opencode", "opencode", "acp"},
		{"acp:pi", "pi", "acp"},
	}

	for _, tc := range cases {
		t.Run(tc.instanceID, func(t *testing.T) {
			fake := &fakeACPServer{}
			drv := NewDriver(Options{
				KongExecutable:   "/usr/local/bin/kong",
				TransportFactory: fake.factory,
			})
			defer drv.Close()

			sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
				SessionID:          "sess-1",
				ProviderInstanceID: tc.instanceID,
				Cwd:                "/tmp/work",
				RuntimeMode:        agentsvc.RuntimeModeFullAccess,
				MCPEndpointURL:     "http://127.0.0.1:45123/mcp",
				MCPBearerToken:     "tok-secret-xyz",
			})
			if err != nil {
				t.Fatalf("OpenSession(%s): %v", tc.instanceID, err)
			}
			defer sess.Close()

			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.spawns) != 1 {
				t.Fatalf("spawns = %d, want 1", len(fake.spawns))
			}
			if fake.spawns[0].ExecutablePath != tc.wantBin || len(fake.spawns[0].Args) == 0 || fake.spawns[0].Args[0] != tc.wantArg0 {
				t.Fatalf("spawn = %+v, want %s %s", fake.spawns[0], tc.wantBin, tc.wantArg0)
			}
			// Verify MCP bridge args and token passed strictly in env, never argv.
			var foundNew bool
			for _, req := range fake.requests {
				if req.Method == "session/new" {
					foundNew = true
					raw, _ := json.Marshal(req.Params["mcpServers"])
					s := string(raw)
					if !strings.Contains(s, "__internal") || !strings.Contains(s, "mcp-bridge") || !strings.Contains(s, "--token-env") || !strings.Contains(s, "KONG_MCP_TOKEN") {
						t.Fatalf("unexpected mcpServers payload: %s", s)
					}
					if strings.Contains(strings.Join(fake.spawns[0].Args, " "), "tok-secret-xyz") {
						t.Fatal("bearer token must never appear in ACP process argv")
					}
				}
			}
			if !foundNew {
				t.Fatal("missing session/new RPC")
			}
		})
	}
}

func TestACPHotSwitchStreamingAndUnsupportedCatalog(t *testing.T) {
	fake := &fakeACPServer{}
	drv := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: fake.factory,
	})
	defer drv.Close()

	// Before any backend exposes models, ListModels & ListSkills must return ErrUnsupportedCapability.
	if _, err := drv.ListModels(context.Background(), "acp:kimi"); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ListModels unimplemented = %v, want ErrUnsupportedCapability", err)
	}
	if _, err := drv.ListSkills(context.Background(), "/tmp"); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ListSkills unimplemented = %v, want ErrUnsupportedCapability", err)
	}

	var evMu sync.Mutex
	var events []agentsvc.SessionEvent
	turnDone := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-kimi",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentsvc.RuntimeModeFullAccess,
		OnEvent: func(ev agentsvc.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
			if ev.Type == "turn_completed" {
				select {
				case <-turnDone:
				default:
					close(turnDone)
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Hot-switch model and reasoning effort without restarting process.
	if err := sess.SwitchModelInSession(context.Background(), "kimi-k2-thinking", "high", ""); err != nil {
		t.Fatalf("SwitchModelInSession: %v", err)
	}
	if sess.CurrentModel() != "kimi-k2-thinking" || sess.CurrentEffort() != "high" {
		t.Fatalf("after hot-switch model=%q effort=%q", sess.CurrentModel(), sess.CurrentEffort())
	}

	// Verify session/set_model and session/set_config_option were sent and spawn count stayed 1.
	fake.mu.Lock()
	var sawSetModel, sawSetConfig bool
	for _, r := range fake.requests {
		if r.Method == "session/set_model" && r.Params["modelId"] == "kimi-k2-thinking" {
			sawSetModel = true
		}
		if r.Method == "session/set_config_option" && r.Params["configId"] == "thought_level" && r.Params["value"] == "high" {
			sawSetConfig = true
		}
	}
	spawnCount := len(fake.spawns)
	fake.mu.Unlock()
	if !sawSetModel || !sawSetConfig || spawnCount != 1 {
		t.Fatalf("hot-switch verification failed: set_model=%v set_config=%v spawns=%d", sawSetModel, sawSetConfig, spawnCount)
	}

	// Stream a turn and verify thought + assistant deltas + turn_completed.
	turnID, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-kimi",
		Prompt:    "Verify tests",
	})
	if err != nil || turnID == "" {
		t.Fatalf("StartTurn = (%q, %v)", turnID, err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ACP turn_completed")
	}

	evMu.Lock()
	defer evMu.Unlock()
	var gotThought, gotAssistant bool
	for _, ev := range events {
		if ev.Type == "reasoning_text_delta" && ev.Delta == "Inspecting code" {
			gotThought = true
		}
		if ev.Type == "agent_delta" && ev.Delta == "All checks passed." {
			gotAssistant = true
		}
	}
	if !gotThought || !gotAssistant {
		t.Fatalf("missing streamed deltas: thought=%v assistant=%v events=%+v", gotThought, gotAssistant, events)
	}

	// Verify ForkSession returns ErrUnsupportedCapability when backend returns -32601.
	fake.mu.Lock()
	fake.failFork = true
	fake.mu.Unlock()
	if _, err := sess.ForkSession(context.Background(), agentsvc.ProviderForkOptions{}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ForkSession unsupported = %v, want ErrUnsupportedCapability", err)
	}
}

func TestACPPermissionRoutingAndAdvertisedModels(t *testing.T) {
	var approvalSeen agentsvc.ApprovalRequest
	var approvalCalled bool
	var permOutcomeCh = make(chan string, 1)

	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()

		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			var sendMu sync.Mutex
			send := func(v any) {
				b, _ := json.Marshal(v)
				sendMu.Lock()
				_, _ = serverOut.Write(append(b, '\n'))
				sendMu.Unlock()
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id,omitempty"`
					Method string          `json:"method,omitempty"`
					Result map[string]any  `json:"result,omitempty"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				if msg.Method == "" && len(msg.Result) > 0 {
					if oc, ok := msg.Result["outcome"].(map[string]any); ok {
						if optID, ok := oc["optionId"].(string); ok {
							permOutcomeCh <- optID
						}
					}
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"sessionId": "acp-perm-1",
							"models": map[string]any{
								"currentModelId": "grok-code",
								"availableModels": []map[string]any{
									{"modelId": "grok-code", "name": "Grok Code"},
								},
							},
						},
					})
				case "session/prompt":
					// Issue inbound permission request and wait asynchronously so stdin scanning continues.
					promptID := append(json.RawMessage(nil), msg.ID...)
					go func() {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      99,
							"method":  "session/request_permission",
							"params": map[string]any{
								"sessionId": "acp-perm-1",
								"toolCall": map[string]any{
									"toolCallId": "tc-ask-1",
									"title":      "AskUserQuestion",
									"kind":       "user_input",
								},
								"options": []map[string]any{
									{"optionId": "opt-allow", "name": "Allow", "kind": "allow_once"},
									{"optionId": "opt-deny", "name": "Deny", "kind": "reject_once"},
								},
							},
						})
						<-permOutcomeCh
						send(map[string]any{"jsonrpc": "2.0", "id": promptID, "result": map[string]any{"stopReason": "end_turn"}})
					}()
				case "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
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

	done := make(chan struct{})
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-grok",
		ProviderInstanceID: "acp:grok",
		Cwd:                "/tmp",
		RuntimeMode:        agentsvc.RuntimeModeFullAccess,
		OnEvent: func(ev agentsvc.SessionEvent) {
			if ev.Type == "turn_completed" {
				close(done)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error) {
			approvalCalled = true
			approvalSeen = req
			return agentsvc.RequestDecision{Action: "allow"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Once advertised on session/new, ListModels returns the discovered model list.
	models, err := drv.ListModels(context.Background(), "acp:grok")
	if err != nil || len(models) != 1 || models[0].Model != "grok-code" {
		t.Fatalf("ListModels = (%+v, %v), want [grok-code]", models, err)
	}

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Ask user"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for permission turn completion")
	}
	if !approvalCalled || !approvalSeen.IsUserInput || approvalSeen.Kind != agentsvc.PendingRequestUserInput {
		t.Fatalf("expected OnApproval for AskUserQuestion: called=%v req=%+v", approvalCalled, approvalSeen)
	}
}
