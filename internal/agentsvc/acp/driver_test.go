//go:build !ios && !android

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"github.com/kilingzhang/acp-sdk-go/protocol"
	"io"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type fakeACPServer struct {
	mu             sync.Mutex
	spawns         []SpawnSpec
	requests       []recordedACPReq
	failFork       bool
	disableForkCap bool
	allowModels    bool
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
		disableForkCap := f.disableForkCap
		allowModels := f.allowModels
		f.mu.Unlock()

		switch msg.Method {
		case "initialize":
			sessCaps := map[string]any{
				"resume": map[string]any{},
			}
			if !disableForkCap {
				sessCaps["fork"] = map[string]any{}
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "fake-acp", "version": "1.0.0"},
					"agentCapabilities": map[string]any{
						"loadSession":         true,
						"sessionCapabilities": sessCaps,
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
		wantArgs   []string
	}{
		{"acp:agy", "agy", []string{"acp"}},
		{"acp:antigravity", "agy", []string{"acp"}},
		{"acp:cursor", "cursor-agent", []string{"acp"}},
		{"acp:kimi", "kimi", []string{"acp"}},
		{"acp:grok", "grok", []string{"agent", "--no-leader", "--always-approve", "stdio"}},
		{"acp:opencode", "opencode", []string{"acp"}},
		{"acp:pi", "pi", []string{"acp"}},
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
				RuntimeMode:        agentproto.RuntimeModeFullAccess,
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
			if fake.spawns[0].ExecutablePath != tc.wantBin || !slices.Equal(fake.spawns[0].Args, tc.wantArgs) {
				t.Fatalf("spawn = %+v, want %s %v", fake.spawns[0], tc.wantBin, tc.wantArgs)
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
	var events []agentproto.SessionEvent
	turnDone := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-kimi",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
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
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				close(done)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			approvalCalled = true
			approvalSeen = req
			return agentproto.RequestDecision{Action: "allow"}, nil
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
	if !approvalCalled || !approvalSeen.IsUserInput || approvalSeen.Kind != agentproto.PendingRequestUserInput {
		t.Fatalf("expected OnApproval for AskUserQuestion: called=%v req=%+v", approvalCalled, approvalSeen)
	}
}

func TestACPToolCallUpdatePreservesMetadataExitCodeAndStartTurnHotSwitch(t *testing.T) {
	var reqMu sync.Mutex
	var methods []string
	var setModelID, setEffortVal string

	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()

		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			send := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = serverOut.Write(append(b, '\n'))
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id,omitempty"`
					Method string          `json:"method,omitempty"`
					Params map[string]any  `json:"params,omitempty"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Method == "" {
					continue
				}
				reqMu.Lock()
				methods = append(methods, msg.Method)
				if msg.Method == "session/set_model" {
					setModelID, _ = msg.Params["modelId"].(string)
				}
				if msg.Method == "session/set_config_option" {
					setEffortVal, _ = msg.Params["value"].(string)
				}
				reqMu.Unlock()

				switch msg.Method {
				case "initialize":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"sessionId": "acp-tool-1",
							"configOptions": []map[string]any{
								{"id": "thought_level", "category": "thought_level", "type": "select", "currentValue": "low"},
							},
						},
					})
				case "session/set_model", "session/set_config_option", "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				case "session/prompt":
					sid, _ := msg.Params["sessionId"].(string)
					// Tool 1: execute with rawInput.command, then sparse tool_call_update failing with exitCode 2 & stderr.
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc-cmd-fail",
								"title":         "Run go test",
								"kind":          "execute",
								"status":        "in_progress",
								"rawInput":      map[string]any{"command": "go test ./internal/..."},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-cmd-fail",
								"status":        "failed",
								"rawOutput":     map[string]any{"exitCode": 2, "stderr": "FAIL internal/foo"},
							},
						},
					})
					// Tool 2: command with no rawInput (falls back to title) and sparse completed update (default exitCode 0).
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "tc-cmd-ok",
								"title":         "go vet ./...",
								"kind":          "command",
								"status":        "in_progress",
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-cmd-ok",
								"status":        "completed",
								"rawOutput":     "clean",
							},
						},
					})
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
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
	var events []agentproto.SessionEvent
	var steps []agentsvc.StepEvent
	done := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-tools",
		ProviderInstanceID: "acp:opencode",
		Cwd:                "/tmp/repo",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				close(done)
			}
		},
		OnStep: func(st agentsvc.StepEvent) {
			mu.Lock()
			steps = append(steps, st)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Defect #4: per-turn req.Model & req.Effort trigger SwitchModelInSession before session/prompt.
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-acp-tools",
		Prompt:    "Verify tests",
		Model:     "opencode-pro",
		Effort:    "high",
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ACP tool turn completion")
	}

	// Verify Defect #4 ordering: set_model and set_config_option ran before session/prompt.
	reqMu.Lock()
	gotSetModel, gotSetEffort := setModelID, setEffortVal
	var idxSetModel, idxSetCfg, idxPrompt = -1, -1, -1
	for i, m := range methods {
		switch m {
		case "session/set_model":
			idxSetModel = i
		case "session/set_config_option":
			idxSetCfg = i
		case "session/prompt":
			idxPrompt = i
		}
	}
	reqMu.Unlock()
	if gotSetModel != "opencode-pro" || gotSetEffort != "high" || idxSetModel < 0 || idxSetCfg < 0 || idxPrompt < idxSetModel || idxPrompt < idxSetCfg {
		t.Fatalf("StartTurn per-turn hot-switch failed: model=%q effort=%q methods=%v", gotSetModel, gotSetEffort, methods)
	}

	// Verify Defect #3: start & terminal StepEvents + item_completed preserve Kind, ToolName, Command, ExitCode, StderrTail.
	mu.Lock()
	defer mu.Unlock()
	var sawFailStart, sawFailDone, sawOkDone bool
	for _, st := range steps {
		if st.ItemID == "tc-cmd-fail" && st.Kind == agentsvc.StepKindCommand && st.Command == "go test ./internal/..." && st.ExitCode == nil {
			sawFailStart = true
		}
		if st.ItemID == "tc-cmd-fail" && st.Kind == agentsvc.StepKindCommand && st.ToolName == "Run go test" && st.Command == "go test ./internal/..." && st.ExitCode != nil && *st.ExitCode == 2 && strings.Contains(st.StderrTail, "FAIL internal/foo") {
			sawFailDone = true
		}
		if st.ItemID == "tc-cmd-ok" && st.Kind == agentsvc.StepKindCommand && st.Command == "go vet ./..." && st.ExitCode != nil && *st.ExitCode == 0 {
			sawOkDone = true
		}
	}
	if !sawFailStart || !sawFailDone || !sawOkDone {
		t.Fatalf("missing expected ACP command StepEvents: start=%v failDone=%v okDone=%v steps=%+v", sawFailStart, sawFailDone, sawOkDone, steps)
	}

	var sawFailItem, sawOkItem bool
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil {
			if ev.ItemID == "tc-cmd-fail" && ev.Item.Kind == "command" && ev.Item.Command == "go test ./internal/..." && ev.Item.ExitCode != nil && *ev.Item.ExitCode == 2 {
				sawFailItem = true
			}
			if ev.ItemID == "tc-cmd-ok" && ev.Item.Kind == "command" && ev.Item.Command == "go vet ./..." && ev.Item.ExitCode != nil && *ev.Item.ExitCode == 0 {
				sawOkItem = true
			}
		}
	}
	if !sawFailItem || !sawOkItem {
		t.Fatalf("missing expected ACP item_completed events: fail=%v ok=%v", sawFailItem, sawOkItem)
	}
}

func TestACPForkCapabilityNegotiationAndHeadOnlyGuard(t *testing.T) {
	// 1. When backend omits sessionCapabilities.fork, both OpenSession(ForkFromNativeThreadID)
	// and Session.ForkSession must immediately return ErrUnsupportedCapability without sending session/fork.
	fakeNoFork := &fakeACPServer{disableForkCap: true}
	drvNoFork := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: fakeNoFork.factory,
	})
	defer drvNoFork.Close()

	if _, err := drvNoFork.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:              "sess-open-fork",
		ProviderInstanceID:     "acp:opencode",
		Cwd:                    "/tmp/work",
		RuntimeMode:            agentproto.RuntimeModeFullAccess,
		ForkFromNativeThreadID: "acp-sess-100",
	}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("OpenSession fork without capability = %v, want ErrUnsupportedCapability", err)
	}

	sessNoFork, err := drvNoFork.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-no-fork",
		ProviderInstanceID: "acp:opencode",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sessNoFork.Close()
	if _, err := sessNoFork.ForkSession(context.Background(), agentsvc.ProviderForkOptions{}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ForkSession without capability = %v, want ErrUnsupportedCapability", err)
	}
	fakeNoFork.mu.Lock()
	for _, r := range fakeNoFork.requests {
		if r.Method == "session/fork" {
			fakeNoFork.mu.Unlock()
			t.Fatal("unexpected session/fork RPC sent when backend did not negotiate sessionCapabilities.fork")
		}
	}
	fakeNoFork.mu.Unlock()

	// 2. When backend advertises sessionCapabilities.fork, head fork succeeds while mid-history LastTurnID
	// returns ErrUnsupportedCapability (matching T3 Code AcpAdapterV2.forkThread head-only rule).
	fakeWithFork := &fakeACPServer{}
	drvWithFork := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: fakeWithFork.factory,
	})
	defer drvWithFork.Close()

	sessWithFork, err := drvWithFork.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-with-fork",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession with fork: %v", err)
	}
	defer sessWithFork.Close()

	if _, err := sessWithFork.ForkSession(context.Background(), agentsvc.ProviderForkOptions{LastTurnID: "turn-earlier"}); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("ForkSession mid-history = %v, want ErrUnsupportedCapability", err)
	}
	forkedID, err := sessWithFork.ForkSession(context.Background(), agentsvc.ProviderForkOptions{})
	if err != nil || forkedID != "acp-sess-fork-200" {
		t.Fatalf("ForkSession head = (%q, %v), want (acp-sess-fork-200, nil)", forkedID, err)
	}
}

func TestACPUsageUpdateAndPromptUsageNormalization(t *testing.T) {
	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			send := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = serverOut.Write(append(b, '\n'))
			}
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Method == "" {
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": "acp-usage-1"},
					})
				case "session/prompt":
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": "acp-usage-1",
							"update": map[string]any{
								"sessionUpdate": "usage_update",
								"used":          318757,
								"size":          1048576,
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"stopReason": "end_turn",
							"usage": map[string]any{
								"inputTokens":      52354,
								"cachedReadTokens": 956247,
								"outputTokens":     5119,
								"thoughtTokens":    2276,
								"totalTokens":      1013720,
							},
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
	done := make(chan struct{})
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-usage",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				mu.Lock()
				snaps = append(snaps, &cp)
				mu.Unlock()
			}
			if ev.Type == "turn_completed" {
				close(done)
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Check usage"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ACP turn completion")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(snaps) < 2 {
		t.Fatalf("expected >=2 token_usage_updated events (usage_update + prompt usage), got %d", len(snaps))
	}
	uUpdate := snaps[0]
	if uUpdate.LastTurnTotalTokens != 318757 || uUpdate.LastInputTokens != 0 || uUpdate.ModelContextWindow == nil || *uUpdate.ModelContextWindow != 1048576 {
		t.Fatalf("usage_update snapshot = %+v, want LastTurnTotalTokens=318757 LastInputTokens=0 ctx=1048576", uUpdate)
	}
	uPrompt := snaps[len(snaps)-1]
	if uPrompt.LastTurnTotalTokens != 318757 || uPrompt.TotalTokens != 1013720 || uPrompt.InputTokens != 1008601 || uPrompt.CachedInputTokens != 956247 || uPrompt.OutputTokens != 5119 || uPrompt.ReasoningOutputTokens != 2276 {
		t.Fatalf("promptResult usage snapshot = %+v, want LastTurnTotalTokens=318757 and cumulative 1013720/1008601/956247/5119/2276", uPrompt)
	}
}

func TestACPDynamicResolveExecutablePath(t *testing.T) {
	fake := &fakeACPServer{}
	drv := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: fake.factory,
		ResolveExecutablePath: func(_ context.Context, backend string) string {
			if backend == BackendCursor {
				return "/opt/cursor/cursor-agent"
			}
			if backend == BackendGrok {
				return "/opt/grok/bin/grok"
			}
			return ""
		},
	})
	defer drv.Close()

	for _, tc := range []struct {
		inst     string
		wantBin  string
		wantArgs []string
	}{
		{"acp:cursor", "/opt/cursor/cursor-agent", []string{"acp"}},
		{"acp:grok", "/opt/grok/bin/grok", []string{"agent", "--no-leader", "--always-approve", "stdio"}},
		{"acp:kimi", "kimi", []string{"acp"}},
	} {
		sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
			SessionID:          "sess-" + tc.inst,
			ProviderInstanceID: tc.inst,
			Cwd:                "/tmp/work",
			RuntimeMode:        agentproto.RuntimeModeFullAccess,
		})
		if err != nil {
			t.Fatalf("OpenSession(%s): %v", tc.inst, err)
		}
		_ = sess.Close()
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.spawns) != 3 {
		t.Fatalf("spawns = %d, want 3", len(fake.spawns))
	}
	if fake.spawns[0].ExecutablePath != "/opt/cursor/cursor-agent" || !slices.Equal(fake.spawns[0].Args, []string{"acp"}) {
		t.Fatalf("cursor spawn = %+v", fake.spawns[0])
	}
	if fake.spawns[1].ExecutablePath != "/opt/grok/bin/grok" || !slices.Equal(fake.spawns[1].Args, []string{"agent", "--no-leader", "--always-approve", "stdio"}) {
		t.Fatalf("grok spawn = %+v", fake.spawns[1])
	}
	if fake.spawns[2].ExecutablePath != "kimi" || !slices.Equal(fake.spawns[2].Args, []string{"acp"}) {
		t.Fatalf("kimi spawn = %+v", fake.spawns[2])
	}
}

func TestACPHTTPMCPSetModeElicitationPlanAndIdleTimeout(t *testing.T) {
	var mu sync.Mutex
	var gotMCPRaw string
	var gotSetMode string
	var gotElicitationResp map[string]any
	var elicitationDone = make(chan struct{})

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
				var msg struct {
					ID     json.RawMessage `json:"id,omitempty"`
					Method string          `json:"method,omitempty"`
					Params map[string]any  `json:"params,omitempty"`
					Result map[string]any  `json:"result,omitempty"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				if msg.Method == "" && len(msg.Result) > 0 {
					mu.Lock()
					gotElicitationResp = msg.Result
					mu.Unlock()
					close(elicitationDone)
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentCapabilities": map[string]any{
								"mcpCapabilities": map[string]any{"http": true},
							},
						},
					})
				case "session/new":
					raw, _ := json.Marshal(msg.Params["mcpServers"])
					mu.Lock()
					gotMCPRaw = string(raw)
					mu.Unlock()
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"sessionId": "acp-http-1",
							"modes": map[string]any{
								"currentModeId": "default",
								"availableModes": []map[string]any{
									{"id": "default", "name": "Default"},
									{"id": "plan", "name": "Plan"},
									{"id": "yolo", "name": "Full Access"},
								},
							},
						},
					})
				case "session/set_mode":
					modeID, _ := msg.Params["modeId"].(string)
					mu.Lock()
					gotSetMode = modeID
					mu.Unlock()
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				case "session/prompt":
					sid, _ := msg.Params["sessionId"].(string)
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "available_commands_update",
								"availableCommands": []map[string]any{
									{"name": "review"},
									{"name": "/compact"},
								},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "plan",
								"entries": []map[string]any{
									{"content": "Inspect files", "status": "completed"},
									{"content": "Apply fix", "status": "in_progress"},
								},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      999,
						"method":  "elicitation/create",
						"params": map[string]any{
							"sessionId":     sid,
							"elicitationId": "el-1",
							"message":       "Pick target environment",
							"requestedSchema": map[string]any{
								"properties": map[string]any{
									"env": map[string]any{"title": "Environment", "enum": []string{"staging", "prod"}},
								},
							},
						},
					})
					promptID := msg.ID
					go func() {
						<-elicitationDone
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
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: factory,
		IdleTimeout:      80 * time.Millisecond,
	})
	defer drv.Close()

	var planSeen bool
	turnDone := make(chan struct{})
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-http",
		ProviderInstanceID: "acp:cursor",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		MCPEndpointURL:     "http://127.0.0.1:45555/mcp",
		MCPBearerToken:     "tok-http-123",
		DelegatedTaskWillWake: func() bool {
			guardMu.Lock()
			defer guardMu.Unlock()
			return keepWarm
		},
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Item != nil && ev.Item.Kind == "plan" && strings.Contains(ev.Item.Text, "[x] Inspect files") {
				planSeen = true
			}
			if ev.Type == "turn_completed" {
				close(turnDone)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			if req.ToolName != "Elicitation" || !req.IsUserInput {
				t.Errorf("unexpected approval req: %+v", req)
			}
			return agentproto.RequestDecision{
				Action:  "accept",
				Answers: map[string][]string{"env": {"staging"}},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	mu.Lock()
	mcpRaw := gotMCPRaw
	setMode := gotSetMode
	mu.Unlock()
	if !strings.Contains(mcpRaw, `"type":"http"`) || !strings.Contains(mcpRaw, "http://127.0.0.1:45555/mcp") || strings.Contains(mcpRaw, "mcp-bridge") {
		t.Fatalf("expected native HTTP MCP server when advertised, got %s", mcpRaw)
	}
	if setMode != "yolo" {
		t.Fatalf("expected session/set_mode yolo for full-access, got %q", setMode)
	}

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-http",
		Prompt:    "Deploy",
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	mu.Lock()
	elResp := gotElicitationResp
	mu.Unlock()
	if elResp["action"] != "accept" {
		t.Fatalf("expected accepted elicitation response, got %+v", elResp)
	}
	if !planSeen {
		t.Fatal("expected ACP plan item emitted")
	}
	if cmds := drv.ListSlashCommands("acp:cursor"); len(cmds) != 2 || cmds[0].Name != "/review" || cmds[1].Name != "/compact" {
		t.Fatalf("ListSlashCommands = %v, want /review and /compact", cmds)
	}

	// While DelegatedTaskWillWake returns true, session must remain alive past IdleTimeout.
	time.Sleep(140 * time.Millisecond)
	if !sess.Alive() {
		t.Fatal("expected delegatedTaskWillWake guard to keep idle ACP session alive")
	}
	guardMu.Lock()
	keepWarm = false
	guardMu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for sess.Alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sess.Alive() {
		t.Fatal("expected idle ACP session to be reaped after IdleTimeout once guard cleared")
	}
}

func TestACPUsageUpdateAccumulationAcrossTurnsAndCompaction(t *testing.T) {
	var promptSeq int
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
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				id := req["id"]
				method, _ := req["method"].(string)
				switch method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0", "id": id,
						"result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0", "id": id,
						"result": map[string]any{"sessionId": "native-acp-acc"},
					})
				case "session/prompt":
					promptSeq++
					switch promptSeq {
					case 1:
						send(map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{
								"sessionId": "native-acp-acc",
								"update":    map[string]any{"sessionUpdate": "usage_update", "used": 1000, "size": 100000},
							},
						})
					case 2:
						send(map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{
								"sessionId": "native-acp-acc",
								"update":    map[string]any{"sessionUpdate": "usage_update", "used": 1500, "size": 100000},
							},
						})
					case 3:
						send(map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{
								"sessionId": "native-acp-acc",
								"update": map[string]any{
									"sessionUpdate": "tool_call",
									"toolCallId":    "acp-compaction:1",
									"kind":          "compaction",
									"status":        "completed",
								},
							},
						})
					}
					send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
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
	done := make(chan struct{}, 4)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-acc",
		ProviderInstanceID: "acp:kimi",
		Cwd:                t.TempDir(),
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				mu.Lock()
				snaps = append(snaps, &cp)
				mu.Unlock()
			}
			if ev.Type == "turn_completed" {
				done <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	for _, prompt := range []string{"Turn 1", "Turn 2", "/compact"} {
		if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: prompt}); err != nil {
			t.Fatalf("StartTurn %q: %v", prompt, err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %q", prompt)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(snaps) != 2 {
		t.Fatalf("expected 2 usage_update snapshots across turns 1..2, got %d", len(snaps))
	}
	if snaps[0].TotalTokens != 1000 || snaps[1].TotalTokens != 2500 || snaps[1].LastTurnTotalTokens != 1500 {
		t.Fatalf("expected Turn 2 TotalTokens=2500 LastTurnTotalTokens=1500, got %+v and %+v", snaps[0], snaps[1])
	}
	acpSess := sess.(*Session)
	acpSess.mu.Lock()
	leftUsed := acpSess.lastUsedTokens
	acpSess.mu.Unlock()
	if leftUsed != 0 {
		t.Fatalf("expected compaction to reset lastUsedTokens=0, got %d", leftUsed)
	}
}

func TestACPMarkdownCodeFenceNotSplitByToolCallAndContentFallback(t *testing.T) {
	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				id := req["id"]
				switch req["method"] {
				case "initialize":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "native-md"}})
				case "session/prompt":
					for _, u := range []map[string]any{
						{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Here is code:\n```go\nfmt.Println("}},
						{"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Read file", "kind": "read", "status": "in_progress"},
						{"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "status": "completed", "content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "file body"}}}},
						{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "\"ok\")\n```"}},
					} {
						_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "native-md", "update": u}})
					}
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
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
	var mu sync.Mutex
	var completedMsgs []string
	var toolOutput string
	done := make(chan struct{}, 1)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-md", ProviderInstanceID: "acp:kimi", Cwd: t.TempDir(), RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			if ev.Type == "item_completed" && ev.Item != nil {
				switch {
				case ev.Item.Kind == "assistant":
					completedMsgs = append(completedMsgs, ev.Item.Text)
				case ev.Item.ID == "tc-1":
					toolOutput = ev.Item.Output
				}
			}
			mu.Unlock()
			if ev.Type == "turn_completed" {
				done <- struct{}{}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "show code"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(completedMsgs) != 1 || !strings.Contains(completedMsgs[0], "fmt.Println(\"ok\")\n```") {
		t.Fatalf("expected single unbroken assistant message across open code fence, got %#v", completedMsgs)
	}
	if toolOutput != "file body" {
		t.Fatalf("expected tool content fallback output %q, got %q", "file body", toolOutput)
	}
}

func TestACPCancelledTurnClosesInFlightToolsAndPostTurnFiltering(t *testing.T) {
	sendPostTurn := make(chan struct{}, 1)
	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				id := req["id"]
				switch req["method"] {
				case "initialize":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "native-cancel"}})
				case "session/prompt":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": "native-cancel", "update": map[string]any{
							"sessionUpdate": "tool_call", "toolCallId": "tc-open", "title": "Long cmd", "kind": "execute", "status": "in_progress",
						}},
					})
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "cancelled"}})
					<-sendPostTurn
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": "native-cancel", "update": map[string]any{
							"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "stale replay"},
						}},
					})
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": "native-cancel", "update": map[string]any{
							"sessionUpdate": "usage_update", "used": 4200, "size": 64000,
						}},
					})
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
	var mu sync.Mutex
	var closedToolStatus string
	var staleDeltaSeen bool
	usageDone := make(chan *agentproto.TokenUsageSnapshot, 1)
	turnDone := make(chan struct{}, 1)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-cancel", ProviderInstanceID: "acp:kimi", Cwd: t.TempDir(), RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			if ev.Type == "item_completed" && ev.Item != nil && ev.Item.ID == "tc-open" {
				closedToolStatus = ev.Item.Status
			}
			if ev.Type == "item_delta" && strings.Contains(ev.Delta, "stale replay") {
				staleDeltaSeen = true
			}
			mu.Unlock()
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				usageDone <- &cp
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
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "run"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancelled turn")
	}
	sendPostTurn <- struct{}{}
	select {
	case snap := <-usageDone:
		if snap.LastTurnTotalTokens != 4200 || snap.ModelContextWindow == nil || *snap.ModelContextWindow != 64000 {
			t.Fatalf("unexpected post-turn usage snapshot: %+v", snap)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-turn usage_update")
	}
	mu.Lock()
	defer mu.Unlock()
	if closedToolStatus != "interrupted" {
		t.Fatalf("unfinished tool status = %q, want interrupted", closedToolStatus)
	}
	if staleDeltaSeen {
		t.Fatal("stale post-turn agent_message_chunk should be ignored when no turn is active")
	}
}

func TestACPResumeCrashRecoveryAndModelSwitchWarning(t *testing.T) {
	var spawns int
	factory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		spawns++
		attempt := spawns
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				id := req["id"]
				switch req["method"] {
				case "initialize":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "id": id,
						"result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}},
					})
				case "session/load":
					if attempt == 1 {
						return // Simulate child crash during session/load.
					}
				case "session/new":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "id": id,
						"result": map[string]any{"sessionId": "fresh-native", "models": map[string]any{"currentModelId": "default-m"}},
					})
				case "session/set_model":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0", "id": id,
						"error": map[string]any{"code": -32000, "message": "model unavailable"},
					})
				}
			}
		}()
		return StdioPipes{
			Stdin: clientOut, Stdout: clientIn, Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error {
				if attempt == 1 {
					return io.ErrUnexpectedEOF
				}
				return nil
			},
			Kill: func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{TransportFactory: factory})
	defer drv.Close()
	var mu sync.Mutex
	var warningMsg string
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-recover", ProviderInstanceID: "acp:kimi", Cwd: t.TempDir(),
		ResumeNativeThreadID: "stale-native-id", Profile: agentproto.ExecutionProfile{Model: "bad-model"}, RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "warning" {
				mu.Lock()
				warningMsg = ev.Text
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession should recover after resume crash and model switch refusal: %v", err)
	}
	defer sess.Close()
	if spawns != 2 {
		t.Fatalf("expected 2 spawns (crash + fresh recovery), got %d", spawns)
	}
	if sess.NativeThreadID() != "fresh-native" {
		t.Fatalf("NativeThreadID = %q, want fresh-native", sess.NativeThreadID())
	}
	mu.Lock()
	gotWarn := warningMsg
	mu.Unlock()
	if !strings.Contains(gotWarn, "model unavailable") {
		t.Fatalf("expected warning about refused model switch, got %q", gotWarn)
	}
}

func TestACPElicitationAndUserInputAllowTypedAnswers(t *testing.T) {
	// 1. Elicitation without companion `_other` must NOT mark choicesOnly=true, and accepts typed text.
	var mu sync.Mutex
	var elicResp map[string]any
	elicDone := make(chan struct{})
	var elicSeen agentsvc.ApprovalRequest
	elicFactory := func(_ context.Context, _ SpawnSpec) (StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			enc := json.NewEncoder(serverOut)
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
					mu.Lock()
					elicResp = msg.Result
					mu.Unlock()
					close(elicDone)
					continue
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}})
				case "session/new":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "acp-el-1"}})
				case "session/prompt":
					pid := append(json.RawMessage(nil), msg.ID...)
					go func() {
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      77,
							"method":  "elicitation/create",
							"params": map[string]any{
								"sessionId":     "acp-el-1",
								"elicitationId": "el-choice-1",
								"message":       "Pick target",
								"requestedSchema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"env": map[string]any{"type": "string", "title": "Env", "enum": []string{"dev", "prod"}},
									},
								},
							},
						})
						<-elicDone
						_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": pid, "result": map[string]any{"stopReason": "end_turn"}})
					}()
				case "session/close":
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return StdioPipes{
			Stdin: clientOut, Stdout: clientIn, Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error { return nil },
			Kill: func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}
	drv := NewDriver(Options{TransportFactory: elicFactory})
	defer drv.Close()
	done := make(chan struct{})
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID: "sess-acp-el", ProviderInstanceID: "acp:grok", Cwd: t.TempDir(), RuntimeMode: agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				close(done)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			mu.Lock()
			elicSeen = req
			mu.Unlock()
			return agentproto.RequestDecision{
				Action:  "accept",
				Answers: map[string][]string{"env": {"canary-typed"}},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Deploy"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	<-done
	mu.Lock()
	rawArgs := elicSeen.Arguments
	gotResp := elicResp
	mu.Unlock()
	var decoded struct {
		Questions []struct {
			ChoicesOnly bool `json:"choicesOnly"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(rawArgs, &decoded); err != nil || len(decoded.Questions) != 1 || decoded.Questions[0].ChoicesOnly {
		t.Fatalf("expected ChoicesOnly=false on ACP choice elicitation, raw=%s", string(rawArgs))
	}
	content, _ := gotResp["content"].(map[string]any)
	if content["env"] != "canary-typed" {
		t.Fatalf("expected custom answer in elicitation content, got %+v", gotResp)
	}

	// 2. Permission user_input without rawInput synthesizes question args instead of leaving Questions empty.
	synth := synthesizeACPUserInputArgs(protocol.PermissionRequest{
		ToolCall: protocol.PermissionToolCall{ToolCallID: "tc-ask", Title: "Choose branch?", Kind: "user_input"},
		Options: []protocol.PermissionOption{
			{OptionID: "o1", Name: "main", Kind: "allow_once"},
			{OptionID: "o2", Name: "dev", Kind: "allow_once"},
		},
	}, "Choose branch?")
	if !strings.Contains(string(synth), `"Choose branch?"`) || !strings.Contains(string(synth), `"main"`) || !strings.Contains(string(synth), `"dev"`) {
		t.Fatalf("unexpected synthesized ACP user_input args: %s", string(synth))
	}
}
