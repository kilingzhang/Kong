//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

type fakeClaudeCLI struct {
	mu                 sync.Mutex
	spawns             []transport.LaunchSpec
	controlRequests    []map[string]any
	userMessages       []map[string]any
	controlResponses   []protocol.ControlResponsePayload
	currentModel       string
	currentEffort      string
	mismatchEffort     string
	rejectMCPSetName   bool // rejects "mcp_set_servers" so fallback to "set_mcp_servers" is exercised
	emitAskUserOnTurn  bool
	emitBashToolOnTurn bool
	forkReturnID       string
	nextSessionSeq     int
	liveCount          atomic.Int32
}

func (f *fakeClaudeCLI) factory(_ context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
	f.mu.Lock()
	f.spawns = append(f.spawns, spec)
	f.nextSessionSeq++
	seq := f.nextSessionSeq
	isFork := slices.Contains(spec.Args, "--fork-session")
	resumeID := flagValue(spec.Args, "--resume")
	sessionID := fmt.Sprintf("claude-native-%d", seq)
	if resumeID != "" && !isFork {
		sessionID = resumeID
	}
	if isFork && f.forkReturnID != "" {
		sessionID = f.forkReturnID
	}
	f.mu.Unlock()

	f.liveCount.Add(1)
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()

	var waitWG sync.WaitGroup
	waitWG.Add(1)
	go func() {
		defer waitWG.Done()
		defer f.liveCount.Add(-1)
		f.serve(serverIn, serverOut, sessionID)
	}()

	return transport.ProcessPipes{
		Stdin:  clientOut,
		Stdout: clientIn,
		Stderr: io.NopCloser(strings.NewReader("")),
		Wait: func() error {
			waitWG.Wait()
			return nil
		},
		Kill: func() error {
			_ = clientOut.Close()
			_ = serverOut.Close()
			return nil
		},
	}, nil
}

func (f *fakeClaudeCLI) serve(in io.ReadCloser, out io.WriteCloser, sessionID string) {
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

	canUseToolReplyCh := make(chan protocol.ControlResponsePayload, 4)

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var raw map[string]any
		if json.Unmarshal(sc.Bytes(), &raw) != nil {
			continue
		}
		frameType, _ := raw["type"].(string)
		switch frameType {
		case "control_response":
			var env protocol.ControlResponseEnvelope
			if json.Unmarshal(sc.Bytes(), &env) == nil {
				f.mu.Lock()
				f.controlResponses = append(f.controlResponses, env.Response)
				f.mu.Unlock()
				select {
				case canUseToolReplyCh <- env.Response:
				default:
				}
			}

		case "control_request":
			reqID, _ := raw["request_id"].(string)
			reqObj, _ := raw["request"].(map[string]any)
			subtype, _ := reqObj["subtype"].(string)

			f.mu.Lock()
			f.controlRequests = append(f.controlRequests, reqObj)
			rejectMCP := f.rejectMCPSetName
			mismatchEff := f.mismatchEffort
			f.mu.Unlock()

			switch subtype {
			case protocol.ControlSubtypeInitialize:
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response": map[string]any{
							"session_id": sessionID,
							"models": []map[string]any{
								{"value": "claude-opus-4-6", "displayName": "Claude Opus 4.6"},
								{"value": "claude-sonnet-4-6", "displayName": "Claude Sonnet 4.6"},
							},
						},
					},
				})
				send(map[string]any{
					"type":       "system",
					"subtype":    "init",
					"session_id": sessionID,
				})

			case protocol.ControlSubtypeMCPSetServers:
				if rejectMCP {
					send(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "error",
							"request_id": reqID,
							"error":      "Unsupported control request subtype: mcp_set_servers",
						},
					})
					continue
				}
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response":   map[string]any{"added": []string{"kong"}, "removed": []string{}, "errors": map[string]any{}},
					},
				})

			case protocol.ControlSubtypeSetMCPServers:
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response":   map[string]any{"added": []string{"kong"}, "errors": map[string]any{}},
					},
				})

			case protocol.ControlSubtypeSetModel:
				m, _ := reqObj["model"].(string)
				f.mu.Lock()
				f.currentModel = m
				f.mu.Unlock()
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response":   map[string]any{},
					},
				})

			case protocol.ControlSubtypeApplyFlagSettings:
				if settings, ok := reqObj["settings"].(map[string]any); ok {
					if eff, ok := settings["effortLevel"].(string); ok {
						f.mu.Lock()
						f.currentEffort = eff
						f.mu.Unlock()
					}
				}
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response":   map[string]any{},
					},
				})

			case protocol.ControlSubtypeGetSettings:
				f.mu.Lock()
				eff := f.currentEffort
				if mismatchEff != "" {
					eff = mismatchEff
				}
				mod := f.currentModel
				f.mu.Unlock()
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response": map[string]any{
							"effective": map[string]any{
								"model":                 mod,
								"effortLevel":           eff,
								"showThinkingSummaries": true,
							},
						},
					},
				})

			case protocol.ControlSubtypeInterrupt:
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response":   map[string]any{},
					},
				})
				send(map[string]any{
					"type":       "result",
					"subtype":    "interrupted",
					"session_id": sessionID,
				})
			}

		case "user":
			f.mu.Lock()
			f.userMessages = append(f.userMessages, raw)
			askUser := f.emitAskUserOnTurn
			bashTool := f.emitBashToolOnTurn
			f.mu.Unlock()

			go func() {
				if askUser {
					send(map[string]any{
						"type":       "control_request",
						"request_id": "cli-ask-1",
						"request": map[string]any{
							"subtype":     "can_use_tool",
							"tool_name":   "AskUserQuestion",
							"tool_use_id": "toolu_ask_1",
							"input": map[string]any{
								"questions": []map[string]any{
									{"id": "q1", "question": "Proceed with deploy?"},
								},
							},
						},
					})
					<-canUseToolReplyCh
				}
				if bashTool {
					send(map[string]any{
						"type":       "control_request",
						"request_id": "cli-bash-1",
						"request": map[string]any{
							"subtype":     "can_use_tool",
							"tool_name":   "Bash",
							"tool_use_id": "toolu_bash_1",
							"input":       map[string]any{"command": "go test ./..."},
						},
					})
					<-canUseToolReplyCh
				}

				send(map[string]any{
					"type": "stream_event",
					"event": map[string]any{
						"type":  "content_block_delta",
						"delta": map[string]any{"type": "thinking_delta", "thinking": "Checking tests"},
					},
				})
				send(map[string]any{
					"type": "stream_event",
					"event": map[string]any{
						"type":  "content_block_delta",
						"delta": map[string]any{"type": "text_delta", "text": "Done."},
					},
				})
				send(map[string]any{
					"type":       "result",
					"subtype":    "success",
					"session_id": sessionID,
					"usage": map[string]any{
						"input_tokens":  120,
						"output_tokens": 30,
					},
				})
			}()
		}
	}
}

func flagValue(args []string, flagName string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flagName {
			return args[i+1]
		}
	}
	return ""
}

func TestBuildCleanEnvironmentScrubbingAndConfigDirIsolation(t *testing.T) {
	base := []string{
		"HOME=/Users/alice",
		"PATH=/usr/bin:/bin",
		"KEEP_ME=yes",
		"ELECTRON_RUN_AS_NODE=1",
		"CLAUDE_CODE_MODEL_CATALOG=/tmp/catalog.json",
		"ANTHROPIC_AUTH_TOKEN=leaked-host-token",
		"ANTHROPIC_BASE_URL=https://leaked.example",
		"ANTHROPIC_API_KEY=sk-ant-leaked",
		"ANTHROPIC_CUSTOM_FOO=bar",
	}
	for _, v := range settings.InheritedHostSessionVars {
		base = append(base, v+"=host-value")
	}

	env := settings.BuildCleanEnvironment(settings.EnvOptions{
		Entrypoint: ClaudeEntrypointValue,
		ConfigDir:  "/var/lib/kong/claude-work",
		ConfiguredEnv: map[string]string{
			"ANTHROPIC_BASE_URL": "https://configured.internal",
			"HOME":               "/should-never-override-home",
		},
		BaseEnv: base,
	})

	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		envMap[k] = v
	}

	if envMap["HOME"] != "/Users/alice" {
		t.Fatalf("HOME was mutated: got %q, want /Users/alice", envMap["HOME"])
	}
	if envMap["CLAUDE_CONFIG_DIR"] != "/var/lib/kong/claude-work" {
		t.Fatalf("CLAUDE_CONFIG_DIR = %q, want /var/lib/kong/claude-work", envMap["CLAUDE_CONFIG_DIR"])
	}
	if envMap["CLAUDE_CODE_ENTRYPOINT"] != "kong" {
		t.Fatalf("CLAUDE_CODE_ENTRYPOINT = %q, want kong", envMap["CLAUDE_CODE_ENTRYPOINT"])
	}
	if envMap["KEEP_ME"] != "yes" {
		t.Fatalf("KEEP_ME missing: %v", envMap)
	}
	for _, stripped := range settings.InheritedHostSessionVars {
		if val, exists := envMap[stripped]; exists {
			t.Fatalf("inherited host var %s was not stripped (value=%q)", stripped, val)
		}
	}
	for _, forbidden := range []string{"CLAUDE_CODE_MODEL_CATALOG", "ELECTRON_RUN_AS_NODE", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_CUSTOM_FOO"} {
		if val, exists := envMap[forbidden]; exists {
			t.Fatalf("unconfigured var %s was not stripped (value=%q)", forbidden, val)
		}
	}
	if envMap["ANTHROPIC_BASE_URL"] != "https://configured.internal" {
		t.Fatalf("configured ANTHROPIC_BASE_URL lost: got %q", envMap["ANTHROPIC_BASE_URL"])
	}
}

func TestClaudeLaunchFlagsMCPHandshakeAndHotSwitchReadback(t *testing.T) {
	fake := &fakeClaudeCLI{rejectMCPSetName: true}
	drv := NewDriver(Options{
		DefaultConfigDir: "/tmp/claude-acct-a",
		ProcessFactory:   fake.factory,
		BaseEnv:          []string{"HOME=/Users/test", "PATH=/usr/bin", "CLAUDECODE=1", "ANTHROPIC_AUTH_TOKEN=bad"},
	})
	defer drv.Close()

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-claude-1",
		ProviderInstanceID: "claude:work",
		Cwd:                "/tmp/repo",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		Profile: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude,
			Model:  "claude-opus-4-6",
			Effort: "high",
		},
		MCPEndpointURL: "http://127.0.0.1:41234/mcp",
		MCPBearerToken: "secret-bearer-token-99",
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Verify exact bidirectional stream-json flags, showThinkingSummaries, bypassPermissions,
	// and bearer token NEVER in argv or env.
	fake.mu.Lock()
	if len(fake.spawns) != 1 {
		t.Fatalf("spawns = %d, want 1", len(fake.spawns))
	}
	spec := fake.spawns[0]
	joinedArgs := strings.Join(spec.Args, " ")
	joinedEnv := strings.Join(spec.Env, "\n")
	fake.mu.Unlock()

	for _, wantFlag := range []string{
		"--input-format stream-json",
		"--output-format stream-json",
		"--verbose",
		"--permission-prompt-tool stdio",
		"--include-partial-messages",
		"--permission-mode bypassPermissions",
		"--dangerously-skip-permissions",
		`"showThinkingSummaries":true`,
		`"allowDangerouslySkipPermissions":true`,
	} {
		if !strings.Contains(joinedArgs, wantFlag) {
			t.Fatalf("missing required flag %q in args: %s", wantFlag, joinedArgs)
		}
	}
	if strings.Contains(joinedArgs, "secret-bearer-token-99") || strings.Contains(joinedEnv, "secret-bearer-token-99") {
		t.Fatal("MCP bearer token must never appear in argv or env")
	}

	// Verify set_mcp_servers control frame carried Bearer Authorization and 65m timeout (3900000 ms).
	fake.mu.Lock()
	var sawMCPFallback bool
	for _, ctl := range fake.controlRequests {
		if ctl["subtype"] == protocol.ControlSubtypeSetMCPServers {
			servers, _ := ctl["servers"].(map[string]any)
			kongSrv, _ := servers["kong"].(map[string]any)
			headers, _ := kongSrv["headers"].(map[string]any)
			if headers["Authorization"] == "Bearer secret-bearer-token-99" && kongSrv["timeout"] == float64(protocol.DefaultMCPToolTimeoutMs) {
				sawMCPFallback = true
			}
		}
	}
	fake.mu.Unlock()
	if !sawMCPFallback {
		t.Fatal("expected set_mcp_servers control frame with Bearer header and 65m timeout")
	}

	// Hot-switch model and effort with ZERO process restarts and get_settings readback!
	if err := sess.SwitchModelInSession(context.Background(), "claude-sonnet-4-6", "medium", ""); err != nil {
		t.Fatalf("SwitchModelInSession: %v", err)
	}
	if sess.CurrentModel() != "claude-sonnet-4-6" || sess.CurrentEffort() != "medium" {
		t.Fatalf("after hot-switch model=%q effort=%q", sess.CurrentModel(), sess.CurrentEffort())
	}

	fake.mu.Lock()
	spawnCount := len(fake.spawns)
	var sawSetModel, sawApplyFlag, sawGetSettings bool
	for _, ctl := range fake.controlRequests {
		switch ctl["subtype"] {
		case protocol.ControlSubtypeSetModel:
			if ctl["model"] == "claude-sonnet-4-6" {
				sawSetModel = true
			}
		case protocol.ControlSubtypeApplyFlagSettings:
			if settings, ok := ctl["settings"].(map[string]any); ok && settings["effortLevel"] == "medium" {
				sawApplyFlag = true
			}
		case protocol.ControlSubtypeGetSettings:
			sawGetSettings = true
		}
	}
	fake.mu.Unlock()
	if spawnCount != 1 || !sawSetModel || !sawApplyFlag || !sawGetSettings {
		t.Fatalf("hot-switch failed: spawns=%d set_model=%v apply_flag=%v get_settings=%v",
			spawnCount, sawSetModel, sawApplyFlag, sawGetSettings)
	}

	// Verify get_settings readback mismatch returns SettingsReadbackMismatchError.
	fake.mu.Lock()
	fake.mismatchEffort = "low"
	fake.mu.Unlock()
	err = sess.SwitchModelInSession(context.Background(), "", "max", "")
	var mismatchErr *protocol.SettingsReadbackMismatchError
	if !errors.As(err, &mismatchErr) {
		t.Fatalf("expected SettingsReadbackMismatchError, got %v", err)
	}
}

func TestClaudeIdleExitGuardedByDelegatedTaskWillWakeAndTransparentResume(t *testing.T) {
	fake := &fakeClaudeCLI{}
	drv := NewDriver(Options{
		IdleTimeout:    60 * time.Millisecond,
		ProcessFactory: fake.factory,
	})
	defer drv.Close()

	var delegatedPending atomic.Bool
	delegatedPending.Store(true)

	turnDoneCh := make(chan string, 4)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:             "sess-idle",
		Cwd:                   "/tmp/repo",
		RuntimeMode:           agentproto.RuntimeModeFullAccess,
		MCPEndpointURL:        "http://127.0.0.1:41234/mcp",
		MCPBearerToken:        "tok-resume",
		DelegatedTaskWillWake: delegatedPending.Load,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDoneCh <- ev.TurnID
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	claudeSess := sess.(*Session)
	nativeID := sess.NativeThreadID()
	if nativeID == "" {
		t.Fatal("expected non-empty native session ID")
	}

	// While DelegatedTaskWillWake returns true, process must stay alive past idle timeout.
	time.Sleep(150 * time.Millisecond)
	if !sess.Alive() || fake.liveCount.Load() != 1 {
		t.Fatalf("process should stay warm while DelegatedTaskWillWake=true: alive=%v liveCount=%d",
			sess.Alive(), fake.liveCount.Load())
	}

	// Once DelegatedTaskWillWake clears, idle exit closes the process so liveCount drops to 0.
	delegatedPending.Store(false)
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if !sess.Alive() && fake.liveCount.Load() == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sess.Alive() || fake.liveCount.Load() != 0 {
		t.Fatalf("expected idle exit to drop live processes to 0: alive=%v liveCount=%d",
			sess.Alive(), fake.liveCount.Load())
	}

	// Set a rewind/resume anchor and issue a new turn -> must transparently relaunch with `--resume <id> --resume-session-at <uuid>`.
	claudeSess.SetResumeSessionAt("msg-uuid-rewind-7")
	turnID, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-idle",
		Prompt:    "Resume after swarm wake",
	})
	if err != nil || turnID == "" {
		t.Fatalf("StartTurn after idle exit: (%q, %v)", turnID, err)
	}
	select {
	case got := <-turnDoneCh:
		if got != turnID {
			t.Fatalf("completed turnID = %q, want %q", got, turnID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for resumed turn completion")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.spawns) != 2 {
		t.Fatalf("expected 2 spawns (initial + transparent resume), got %d", len(fake.spawns))
	}
	resumedSpec := fake.spawns[1]
	if got := flagValue(resumedSpec.Args, "--resume"); got != nativeID {
		t.Fatalf("relaunch --resume = %q, want %q", got, nativeID)
	}
	if got := flagValue(resumedSpec.Args, "--resume-session-at"); got != "msg-uuid-rewind-7" {
		t.Fatalf("relaunch --resume-session-at = %q, want msg-uuid-rewind-7", got)
	}
}

func TestClaudeCanUseToolAskUserQuestionAndSoftGateDenyInFullAccess(t *testing.T) {
	fake := &fakeClaudeCLI{
		emitAskUserOnTurn:  true,
		emitBashToolOnTurn: true,
	}
	drv := NewDriver(Options{ProcessFactory: fake.factory})
	defer drv.Close()

	var approvalMu sync.Mutex
	var seenReqs []agentsvc.ApprovalRequest
	turnDone := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-tools",
		Cwd:         "/tmp/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess, // full-access / bypassPermissions
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				close(turnDone)
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			approvalMu.Lock()
			seenReqs = append(seenReqs, req)
			approvalMu.Unlock()
			if req.IsUserInput {
				return agentproto.RequestDecision{
					Action:  "allow",
					Answers: map[string][]string{"q1": {"Yes, deploy"}},
				}, nil
			}
			// Simulate HookChain soft-gate denying Bash during GateToolsUntil window.
			return agentproto.RequestDecision{Action: "deny"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-tools",
		Prompt:    "Ask then run bash",
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	approvalMu.Lock()
	if len(seenReqs) != 2 {
		approvalMu.Unlock()
		t.Fatalf("expected 2 OnApproval calls in full-access mode, got %d", len(seenReqs))
	}
	if !seenReqs[0].IsUserInput || seenReqs[0].ToolName != "AskUserQuestion" || seenReqs[0].Kind != agentproto.PendingRequestUserInput {
		approvalMu.Unlock()
		t.Fatalf("unexpected AskUserQuestion request: %+v", seenReqs[0])
	}
	if seenReqs[1].ToolName != "Bash" || seenReqs[1].Command != "go test ./..." {
		approvalMu.Unlock()
		t.Fatalf("unexpected Bash request: %+v", seenReqs[1])
	}
	approvalMu.Unlock()

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.controlResponses) != 2 {
		t.Fatalf("expected 2 control_response frames, got %d", len(fake.controlResponses))
	}
	var askResp, bashResp map[string]any
	_ = json.Unmarshal(fake.controlResponses[0].Response, &askResp)
	_ = json.Unmarshal(fake.controlResponses[1].Response, &bashResp)
	if askResp["behavior"] != "allow" {
		t.Fatalf("AskUserQuestion behavior = %v, want allow", askResp)
	}
	if upd, ok := askResp["updatedInput"].(map[string]any); !ok || upd["answers"] == nil {
		t.Fatalf("AskUserQuestion updatedInput missing answers: %v", askResp)
	}
	if bashResp["behavior"] != "deny" {
		t.Fatalf("Bash behavior = %v, want deny", bashResp)
	}
}

func TestClaudeNativeForkSession(t *testing.T) {
	fake := &fakeClaudeCLI{forkReturnID: "claude-forked-999"}
	drv := NewDriver(Options{ProcessFactory: fake.factory})
	defer drv.Close()

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-parent",
		Cwd:         "/tmp/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	forkedID, err := sess.ForkSession(context.Background(), agentsvc.ProviderForkOptions{
		LastTurnID: "msg-turn-5",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkedID != "claude-forked-999" {
		t.Fatalf("ForkSession = %q, want claude-forked-999", forkedID)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.spawns) != 2 {
		t.Fatalf("expected 2 spawns (parent + fork), got %d", len(fake.spawns))
	}
	forkArgs := fake.spawns[1].Args
	if !slices.Contains(forkArgs, "--fork-session") || flagValue(forkArgs, "--resume") != sess.NativeThreadID() || flagValue(forkArgs, "--resume-session-at") != "msg-turn-5" {
		t.Fatalf("unexpected fork args: %v", forkArgs)
	}
}

func TestClaudeProcessGroupTreeTeardownOnClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix /bin/sh process group teardown test")
	}
	// Spawn a real shell process group that creates a child `sleep 30`, prints the child's PID,
	// and verify KillProcessGroupTree / Close tears down the entire group with zero survivors.
	pipes, err := transport.SpawnProcessGroup(context.Background(), transport.LaunchSpec{
		ExecutablePath: "/bin/sh",
		Args:           []string{"-c", "sleep 30 & echo $!; wait"},
	})
	if err != nil {
		t.Fatalf("SpawnProcessGroup: %v", err)
	}
	defer func() {
		_ = pipes.Kill()
		_ = pipes.Wait()
	}()

	reader := bufio.NewReader(pipes.Stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read child PID: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || childPID <= 1 {
		t.Fatalf("invalid child PID %q: %v", line, err)
	}

	// Confirm child is alive before teardown.
	if !transport.IsProcessAlive(childPID) {
		t.Fatalf("expected grandchild sleep PID %d to be alive before teardown", childPID)
	}

	// Tear down the dedicated process group.
	_ = pipes.Kill()
	_ = pipes.Wait()

	// Grandchild must be dead.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !transport.IsProcessAlive(childPID) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild PID %d survived process group teardown", childPID)
}

func TestClaudeStreamingHandoffAndInterrupt(t *testing.T) {
	fake := &fakeClaudeCLI{}
	drv := NewDriver(Options{ProcessFactory: fake.factory})
	defer drv.Close()

	var evMu sync.Mutex
	var events []agentproto.SessionEvent
	var steps []agentsvc.StepEvent
	turnDone := make(chan string, 2)

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-stream",
		ProviderInstanceID: "claude:default",
		Cwd:                "/tmp/repo",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
			if ev.Type == "turn_completed" {
				turnDone <- ev.Status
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

	// Initialize metadata populated ListModels.
	models, err := drv.ListModels(context.Background(), "claude:default")
	if err != nil || len(models) != 2 {
		t.Fatalf("ListModels = (%+v, %v), want 2 models", models, err)
	}

	handoff := agentsvc.BuildHandoffBundle("user_switch", "Continue fixing tests", "--- a/x.go\n+++ b/x.go\n", nil, []string{"x.go"}, nil)
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-stream",
		Prompt:    "Finish patch",
		Handoff:   &handoff,
	}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	select {
	case st := <-turnDone:
		if st != "completed" {
			t.Fatalf("turn status = %q, want completed", st)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for streamed turn")
	}

	evMu.Lock()
	var gotThought, gotText, gotTokens bool
	for _, ev := range events {
		if ev.Type == "reasoning_text_delta" && ev.Delta == "Checking tests" {
			gotThought = true
		}
		if ev.Type == "agent_delta" && ev.Delta == "Done." {
			gotText = true
		}
		if ev.Type == "token_usage_updated" && ev.TokenUsage != nil && ev.TokenUsage.TotalTokens == 150 {
			gotTokens = true
		}
	}
	stepCount := len(steps)
	evMu.Unlock()
	if !gotThought || !gotText || !gotTokens || stepCount == 0 {
		t.Fatalf("missing streamed artifacts: thought=%v text=%v tokens=%v steps=%d", gotThought, gotText, gotTokens, stepCount)
	}

	// Verify handoff block was delivered in user frame.
	fake.mu.Lock()
	var content string
	if len(fake.userMessages) > 0 {
		if msgObj, ok := fake.userMessages[0]["message"].(map[string]any); ok {
			content, _ = msgObj["content"].(string)
		}
	}
	fake.mu.Unlock()
	if !strings.Contains(content, "<kong_handoff_bundle>") || !strings.Contains(content, "Continue fixing tests") {
		t.Fatalf("handoff bundle missing from Claude user frame content: %q", content)
	}

	// Verify ParseAskUserQuestions helper.
	qs := protocol.ParseAskUserQuestions(json.RawMessage(`{"questions":[{"id":"q1","header":"Deploy","question":"Ship?","multiSelect":false,"options":[{"label":"Yes","description":"Ship now"}]}]}`))
	if len(qs) != 1 || qs[0].ID != "q1" || len(qs[0].Options) != 1 || qs[0].Options[0].Label != "Yes" {
		t.Fatalf("ParseAskUserQuestions = %+v", qs)
	}
}

func TestClaudeToolResultCompletionAndMultiStepNonStreamedBlocks(t *testing.T) {
	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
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
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					send(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"session_id": "claude-multi-1"},
						},
					})
				case "user":
					// Step 1: streamed thinking + streamed text + assistant frame with Bash tool_use.
					send(map[string]any{
						"type": "stream_event",
						"event": map[string]any{
							"type":  "content_block_delta",
							"delta": map[string]any{"type": "thinking_delta", "thinking": "Step 1 thought"},
						},
					})
					send(map[string]any{
						"type": "stream_event",
						"event": map[string]any{
							"type":  "content_block_delta",
							"delta": map[string]any{"type": "text_delta", "text": "Running tests"},
						},
					})
					send(map[string]any{
						"type": "assistant",
						"message": map[string]any{
							"content": []map[string]any{
								{"type": "thinking", "thinking": "Step 1 thought"},
								{"type": "text", "text": "Running tests"},
								{
									"type":  "tool_use",
									"id":    "toolu_cmd_fail",
									"name":  "Bash",
									"input": map[string]any{"command": "go test ./pkg/a"},
								},
							},
						},
					})
					// User tool_result with is_error=true and explicit exitCode + stderr in tool_use_result.
					send(map[string]any{
						"type": "user",
						"message": map[string]any{
							"content": []map[string]any{
								{
									"type":        "tool_result",
									"tool_use_id": "toolu_cmd_fail",
									"is_error":    true,
									"content":     []map[string]any{{"type": "text", "text": "FAIL pkg/a"}},
								},
							},
						},
						"tool_use_result": map[string]any{
							"exitCode": 2,
							"stderr":   "assertion failed in a_test.go:42",
						},
					})
					// Second Bash tool_use + default exit code 0 on success.
					send(map[string]any{
						"type": "assistant",
						"message": map[string]any{
							"content": []map[string]any{
								{
									"type":  "tool_use",
									"id":    "toolu_cmd_ok",
									"name":  "Bash",
									"input": map[string]any{"command": "go vet ./pkg/a"},
								},
							},
						},
					})
					send(map[string]any{
						"type": "user",
						"message": map[string]any{
							"content": []map[string]any{
								{
									"type":        "tool_result",
									"tool_use_id": "toolu_cmd_ok",
									"is_error":    false,
									"content":     "ok",
								},
							},
						},
					})
					// Step 2: NON-streamed assistant frame with BOTH thinking and text after tool_result!
					send(map[string]any{
						"type": "assistant",
						"message": map[string]any{
							"content": []map[string]any{
								{"type": "thinking", "thinking": "Step 2 non-streamed thought"},
								{"type": "text", "text": "Step 2 non-streamed reply"},
							},
						},
					})
					send(map[string]any{
						"type":       "result",
						"subtype":    "success",
						"session_id": "claude-multi-1",
					})
				}
			}
		}()

		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{ProcessFactory: factory})
	defer drv.Close()

	var mu sync.Mutex
	var events []agentproto.SessionEvent
	var steps []agentsvc.StepEvent
	done := make(chan struct{})

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:   "sess-multi",
		Cwd:         "/tmp/repo",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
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

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Run multi-step"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for multi-step turn_completed")
	}

	mu.Lock()
	defer mu.Unlock()

	// Verify Defect #1: both commands completed with accurate ExitCode, Command, and StderrTail on SessionEvent & StepEvent.
	var sawFailItemDone, sawOkItemDone bool
	var sawStep2Thought, sawStep2Text bool
	var step1TextCount int
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil {
			if ev.ItemID == "toolu_cmd_fail" && ev.Item.Status == "failed" && ev.Item.ExitCode != nil && *ev.Item.ExitCode == 2 && ev.Item.Command == "go test ./pkg/a" {
				sawFailItemDone = true
			}
			if ev.ItemID == "toolu_cmd_ok" && ev.Item.Status == "completed" && ev.Item.ExitCode != nil && *ev.Item.ExitCode == 0 && ev.Item.Command == "go vet ./pkg/a" {
				sawOkItemDone = true
			}
		}
		if ev.Type == "agent_delta" && ev.Delta == "Running tests" {
			step1TextCount++
		}
		if ev.Type == "reasoning_text_delta" && ev.Delta == "Step 2 non-streamed thought" {
			sawStep2Thought = true
		}
		if ev.Type == "agent_delta" && ev.Delta == "Step 2 non-streamed reply" {
			sawStep2Text = true
		}
	}
	if !sawFailItemDone || !sawOkItemDone {
		t.Fatalf("missing tool_result item_completed events: fail=%v ok=%v", sawFailItemDone, sawOkItemDone)
	}
	if step1TextCount != 1 {
		t.Fatalf("step 1 streamed text duplicated: count=%d, want 1", step1TextCount)
	}
	if !sawStep2Thought || !sawStep2Text {
		t.Fatalf("missing step 2 non-streamed blocks: thought=%v text=%v", sawStep2Thought, sawStep2Text)
	}

	var sawFailStep, sawOkStep bool
	for _, st := range steps {
		if st.ItemID == "toolu_cmd_fail" && st.Kind == agentsvc.StepKindCommand && st.ExitCode != nil && *st.ExitCode == 2 && st.Command == "go test ./pkg/a" && strings.Contains(st.StderrTail, "a_test.go:42") {
			sawFailStep = true
		}
		if st.ItemID == "toolu_cmd_ok" && st.Kind == agentsvc.StepKindCommand && st.ExitCode != nil && *st.ExitCode == 0 && st.Command == "go vet ./pkg/a" {
			sawOkStep = true
		}
	}
	if !sawFailStep || !sawOkStep {
		t.Fatalf("missing completed command StepEvents with ExitCode: fail=%v ok=%v steps=%+v", sawFailStep, sawOkStep, steps)
	}
}

func TestClaudeMultiStepTokenUsagePreservesContextWindowAndAccumulatesTurns(t *testing.T) {
	turnNum := 0
	var mu sync.Mutex
	var usages []*agentproto.TokenUsageSnapshot
	turnDone := make(chan string, 4)

	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		send := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = serverOut.Write(append(b, '\n'))
		}
		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var msg map[string]any
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				switch msg["type"] {
				case "control_request":
					reqID, _ := msg["request_id"].(string)
					send(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"models": []any{}},
						},
					})
				case "user":
					turnNum++
					if turnNum == 1 {
						// Step 1: 40K context, message_delta reports 120 output tokens.
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type": "message_start",
								"message": map[string]any{
									"model": "claude-sonnet-4-6",
									"usage": map[string]any{
										"input_tokens":                5000,
										"cache_read_input_tokens":     35000,
										"cache_creation_input_tokens": 0,
										"output_tokens":               1,
									},
								},
							},
						})
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type":  "message_delta",
								"usage": map[string]any{"output_tokens": 120},
							},
						})
						// Step 2 (after tool): 55K context (50K cached), message_delta reports 250 output tokens.
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type": "message_start",
								"message": map[string]any{
									"model": "claude-sonnet-4-6",
									"usage": map[string]any{
										"input_tokens":                5000,
										"cache_read_input_tokens":     50000,
										"cache_creation_input_tokens": 0,
										"output_tokens":               2,
									},
								},
							},
						})
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type":  "message_delta",
								"usage": map[string]any{"output_tokens": 250},
							},
						})
						// Result frame carries turn-summed usage (95K input, 370 output across both steps).
						send(map[string]any{
							"type":       "result",
							"subtype":    "success",
							"session_id": "cl-sess-usage",
							"usage": map[string]any{
								"input_tokens":                10000,
								"cache_read_input_tokens":     85000,
								"cache_creation_input_tokens": 0,
								"output_tokens":               370,
							},
							"modelUsage": map[string]any{
								"claude-sonnet-4-6": map[string]any{
									"inputTokens":          10000,
									"cacheReadInputTokens": 85000,
									"outputTokens":         370,
									"contextWindow":        200000,
								},
							},
						})
					} else {
						// Turn 2: single step 60K context (58K cached), 300 output tokens.
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type": "message_start",
								"message": map[string]any{
									"model": "claude-sonnet-4-6",
									"usage": map[string]any{
										"input_tokens":            2000,
										"cache_read_input_tokens": 58000,
										"output_tokens":           1,
									},
								},
							},
						})
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type":  "message_delta",
								"usage": map[string]any{"output_tokens": 300},
							},
						})
						send(map[string]any{
							"type":       "result",
							"subtype":    "success",
							"session_id": "cl-sess-usage",
							"usage": map[string]any{
								"input_tokens":            2000,
								"cache_read_input_tokens": 58000,
								"output_tokens":           300,
							},
							"modelUsage": map[string]any{
								"claude-sonnet-4-6": map[string]any{
									"inputTokens":          12000,
									"cacheReadInputTokens": 143000,
									"outputTokens":         670,
									"contextWindow":        200000,
								},
							},
						})
					}
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{ProcessFactory: factory, ExecutablePath: "claude"})
	defer drv.Close()

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-cl-usage",
		ProviderInstanceID: "claude:default",
		Cwd:                t.TempDir(),
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				cp := *ev.TokenUsage
				mu.Lock()
				usages = append(usages, &cp)
				mu.Unlock()
			}
			if ev.Type == "turn_completed" {
				turnDone <- ev.Status
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-cl-usage", Prompt: "Turn 1"}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1")
	}

	mu.Lock()
	afterTurn1 := usages[len(usages)-1]
	mu.Unlock()
	// Last* must reflect Step 2's single-step context (55K in, 50K cached, 250 out), NOT Turn 1's 95K multi-step sum!
	if afterTurn1.LastInputTokens != 55000 || afterTurn1.LastCachedInputTokens != 50000 || afterTurn1.LastOutputTokens != 250 || afterTurn1.LastTurnTotalTokens != 55250 {
		t.Fatalf("afterTurn1 Last* = %+v, want in=55000 cached=50000 out=250 total=55250", afterTurn1)
	}
	if afterTurn1.TotalTokens != 95370 || afterTurn1.InputTokens != 95000 || afterTurn1.CachedInputTokens != 85000 || afterTurn1.OutputTokens != 370 {
		t.Fatalf("afterTurn1 cumulative = %+v, want total=95370 in=95000 cached=85000 out=370", afterTurn1)
	}
	if afterTurn1.ModelContextWindow == nil || *afterTurn1.ModelContextWindow != 200000 {
		t.Fatalf("afterTurn1 ModelContextWindow = %v, want 200000", afterTurn1.ModelContextWindow)
	}

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-cl-usage", Prompt: "Turn 2"}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 2")
	}

	mu.Lock()
	afterTurn2 := usages[len(usages)-1]
	mu.Unlock()
	if afterTurn2.LastInputTokens != 60000 || afterTurn2.LastCachedInputTokens != 58000 || afterTurn2.LastOutputTokens != 300 || afterTurn2.LastTurnTotalTokens != 60300 {
		t.Fatalf("afterTurn2 Last* = %+v, want in=60000 cached=58000 out=300 total=60300", afterTurn2)
	}
	if afterTurn2.TotalTokens != 155670 || afterTurn2.InputTokens != 155000 || afterTurn2.CachedInputTokens != 143000 || afterTurn2.OutputTokens != 670 {
		t.Fatalf("afterTurn2 cumulative = %+v, want accumulated total=155670 in=155000 cached=143000 out=670", afterTurn2)
	}
}

func TestClaudeRecycleOnExtensionWorkflowModeSwitch(t *testing.T) {
	fake := &fakeClaudeCLI{}
	var pluginDir atomic.Value
	pluginDir.Store("/tmp/claude-plugin-view/artideck-full_workflow")
	drv := NewDriver(Options{
		IdleTimeout:    30 * time.Minute,
		ProcessFactory: fake.factory,
		PluginDirsProvider: func(string) []string {
			return []string{pluginDir.Load().(string)}
		},
	})
	defer drv.Close()

	var delegatedPending atomic.Bool
	delegatedPending.Store(true)
	turnDoneCh := make(chan string, 4)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:             "sess-ext-switch",
		Cwd:                   "/tmp/repo",
		RuntimeMode:           agentproto.RuntimeModeFullAccess,
		DelegatedTaskWillWake: delegatedPending.Load,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				turnDoneCh <- ev.TurnID
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	claudeSess := sess.(*Session)

	if got := flagValue(fake.spawns[0].Args, "--plugin-dir"); got != "/tmp/claude-plugin-view/artideck-full_workflow" {
		t.Fatalf("initial --plugin-dir = %q, want artideck-full_workflow", got)
	}

	// 1. Idle recycle must still recycle immediately even when DelegatedTaskWillWake is true.
	pluginDir.Store("/tmp/claude-plugin-view/artideck-artifacts_only")
	drv.RecycleIdleSessions()
	if sess.Alive() || fake.liveCount.Load() != 0 {
		t.Fatalf("expected idle Claude process to recycle immediately on extension change: alive=%v liveCount=%d",
			sess.Alive(), fake.liveCount.Load())
	}

	turn1, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-ext-switch",
		Prompt:    "Use artifacts only",
	})
	if err != nil || turn1 == "" {
		t.Fatalf("StartTurn 1: (%q, %v)", turn1, err)
	}
	select {
	case <-turnDoneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1")
	}
	if len(fake.spawns) != 2 {
		t.Fatalf("expected 2 spawns after idle recycle, got %d", len(fake.spawns))
	}
	if got := flagValue(fake.spawns[1].Args, "--plugin-dir"); got != "/tmp/claude-plugin-view/artideck-artifacts_only" {
		t.Fatalf("restarted --plugin-dir = %q, want artideck-artifacts_only", got)
	}

	// 2. Switching while a turn is active must NOT kill the in-flight turn, and must
	// automatically relaunch with the updated --plugin-dir on the next turn.
	claudeSess.mu.Lock()
	claudeSess.turn.activeTurnID = "simulated-active-turn"
	claudeSess.mu.Unlock()
	pluginDir.Store("/tmp/claude-plugin-view/artideck-full_workflow")
	drv.RecycleIdleSessions()
	if !sess.Alive() || fake.liveCount.Load() != 1 {
		t.Fatalf("busy Claude session must not be killed mid-turn: alive=%v liveCount=%d",
			sess.Alive(), fake.liveCount.Load())
	}
	claudeSess.mu.Lock()
	claudeSess.turn.activeTurnID = ""
	claudeSess.mu.Unlock()

	turn2, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID: "sess-ext-switch",
		Prompt:    "Back to full workflow",
	})
	if err != nil || turn2 == "" {
		t.Fatalf("StartTurn 2: (%q, %v)", turn2, err)
	}
	select {
	case <-turnDoneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 2")
	}
	if len(fake.spawns) != 3 {
		t.Fatalf("expected 3 spawns after deferred busy-turn recycle, got %d", len(fake.spawns))
	}
	if got := flagValue(fake.spawns[2].Args, "--plugin-dir"); got != "/tmp/claude-plugin-view/artideck-full_workflow" {
		t.Fatalf("next-turn --plugin-dir = %q, want artideck-full_workflow", got)
	}
}

func TestClaudeStepSpeedTimingEventsAndFallback(t *testing.T) {
	var turnNum int
	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			send := func(v map[string]any) {
				_ = enc.Encode(v)
			}
			send(map[string]any{"type": "system", "subtype": "init", "session_id": "cl-sess-speed"})

			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg map[string]any
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				switch msg["type"] {
				case "control_request":
					reqID, _ := msg["request_id"].(string)
					send(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"models": []any{}},
						},
					})
				case "user":
					turnNum++
					if turnNum == 1 {
						// Step 1: real CLI order: message_start (out=1) -> assistant snapshot (out=1) BEFORE message_delta (out=120).
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type": "message_start",
								"message": map[string]any{
									"id":    "msg-1",
									"model": "claude-sonnet-4-6",
									"usage": map[string]any{"input_tokens": 1000, "output_tokens": 1},
								},
							},
						})
						send(map[string]any{
							"type": "assistant",
							"message": map[string]any{
								"id":    "msg-1",
								"model": "claude-sonnet-4-6",
								"usage": map[string]any{"input_tokens": 1000, "output_tokens": 1},
								"content": []any{
									map[string]any{"type": "tool_use", "id": "tu-1", "name": "Bash", "input": map[string]any{"command": "echo 1"}},
									map[string]any{"type": "tool_use", "id": "tu-2", "name": "Bash", "input": map[string]any{"command": "echo 2"}},
								},
							},
						})
						time.Sleep(60 * time.Millisecond)
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type":  "message_delta",
								"usage": map[string]any{"output_tokens": 120},
							},
						})
						// Parallel tools: gap between tu-1 completion and tu-2 completion must NOT count in Step 2!
						send(map[string]any{
							"type": "user",
							"message": map[string]any{
								"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tu-1", "content": "1"}},
							},
						})
						time.Sleep(120 * time.Millisecond)
						send(map[string]any{
							"type": "user",
							"message": map[string]any{
								"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tu-2", "content": "2"}},
							},
						})
						time.Sleep(60 * time.Millisecond)
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type": "message_start",
								"message": map[string]any{
									"id":    "msg-2",
									"model": "claude-sonnet-4-6",
									"usage": map[string]any{"input_tokens": 2000, "output_tokens": 1},
								},
							},
						})
						send(map[string]any{
							"type": "assistant",
							"message": map[string]any{
								"id":      "msg-2",
								"model":   "claude-sonnet-4-6",
								"usage":   map[string]any{"input_tokens": 2000, "output_tokens": 1},
								"content": []any{map[string]any{"type": "text", "text": "done"}},
							},
						})
						send(map[string]any{
							"type": "stream_event",
							"event": map[string]any{
								"type":  "message_delta",
								"usage": map[string]any{"output_tokens": 180},
							},
						})
						send(map[string]any{
							"type":            "result",
							"subtype":         "success",
							"session_id":      "cl-sess-speed",
							"duration_api_ms": 9999,
							"usage":           map[string]any{"input_tokens": 3000, "output_tokens": 300},
						})
					} else {
						// Turn 2: non-streamed assistant (no message_start/message_delta) -> falls back to duration_api_ms.
						send(map[string]any{
							"type": "assistant",
							"message": map[string]any{
								"id":      "msg-3",
								"model":   "claude-sonnet-4-6",
								"usage":   map[string]any{"input_tokens": 1500, "output_tokens": 250},
								"content": []any{map[string]any{"type": "text", "text": "non-streamed"}},
							},
						})
						send(map[string]any{
							"type":            "result",
							"subtype":         "success",
							"session_id":      "cl-sess-speed",
							"duration_api_ms": 2500,
							"usage":           map[string]any{"input_tokens": 1500, "output_tokens": 250},
						})
					}
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{ProcessFactory: factory, ExecutablePath: "claude"})
	defer drv.Close()

	var mu sync.Mutex
	var events []agentproto.SessionEvent
	turnDone := make(chan string, 4)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-cl-speed",
		ProviderInstanceID: "claude:default",
		Cwd:                t.TempDir(),
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "token_usage_updated" && ev.TokenUsage != nil {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
			if ev.Type == "turn_completed" {
				turnDone <- ev.TurnID
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-cl-speed", Prompt: "Turn 1"}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1")
	}

	mu.Lock()
	t1Events := append([]agentproto.SessionEvent(nil), events...)
	events = nil
	mu.Unlock()

	if len(t1Events) != 5 {
		t.Fatalf("expected 5 token_usage_updated events in Turn 1 (assistant snapshots deduped), got %d (%+v)", len(t1Events), t1Events)
	}
	wantStatuses := []string{
		agentsvc.TokenUsageStatusStepStart,
		agentsvc.TokenUsageStatusStepFinal,
		agentsvc.TokenUsageStatusStepStart,
		agentsvc.TokenUsageStatusStepFinal,
		agentsvc.TokenUsageStatusTurnSummary,
	}
	for i, want := range wantStatuses {
		if t1Events[i].Status != want {
			t.Fatalf("event %d Status = %q, want %q", i, t1Events[i].Status, want)
		}
	}
	if t1Events[1].DurationMs < 40 || t1Events[1].TokenUsage.LastOutputTokens != 120 {
		t.Fatalf("expected Step 1 DurationMs >= 40ms and LastOutputTokens=120, got dur=%d usage=%+v", t1Events[1].DurationMs, t1Events[1].TokenUsage)
	}
	if t1Events[3].DurationMs < 40 || t1Events[3].DurationMs >= 130 || t1Events[3].TokenUsage.TotalTokens != 3300 {
		t.Fatalf("expected Step 2 DurationMs in [40ms, 130ms) and monotonic TotalTokens=3300, got dur=%d usage=%+v", t1Events[3].DurationMs, t1Events[3].TokenUsage)
	}
	if t1Events[4].DurationMs != 0 {
		t.Fatalf("expected turn_summary DurationMs=0 (not duration_api_ms), got %d", t1Events[4].DurationMs)
	}

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-cl-speed", Prompt: "Turn 2"}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 2")
	}

	mu.Lock()
	t2Events := append([]agentproto.SessionEvent(nil), events...)
	mu.Unlock()
	if len(t2Events) != 2 {
		t.Fatalf("expected 2 token_usage_updated events in Turn 2 (assistant + result), got %d", len(t2Events))
	}
	if t2Events[0].Status != agentsvc.TokenUsageStatusStepFinal || t2Events[0].DurationMs != 0 {
		t.Fatalf("expected non-streamed step 1 assistant Status=step_final DurationMs=0, got %+v", t2Events[0])
	}
	if t2Events[1].Status != agentsvc.TokenUsageStatusStepFinal || t2Events[1].DurationMs != 2500 {
		t.Fatalf("expected non-streamed result fallback Status=step_final DurationMs=2500, got %+v", t2Events[1])
	}
	if t2Events[1].TokenUsage.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected SpeedModel=claude-sonnet-4-6, got %q", t2Events[1].TokenUsage.SpeedModel)
	}
}

func TestClaudeCompactPreservesPostTokensAndContextWindowSwitch(t *testing.T) {
	factory := func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			defer serverIn.Close()
			enc := json.NewEncoder(serverOut)
			send := func(v map[string]any) {
				_ = enc.Encode(v)
			}
			send(map[string]any{"type": "system", "subtype": "init", "session_id": "cl-sess-compact"})

			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg map[string]any
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				switch msg["type"] {
				case "control_request":
					reqID, _ := msg["request_id"].(string)
					sub, _ := msg["request"].(map[string]any)["subtype"].(string)
					switch sub {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"models": []any{}},
							},
						})
					case protocol.ControlSubtypeGetSettings:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"effective": map[string]any{}},
							},
						})
					default:
						send(map[string]any{
							"type":     "control_response",
							"response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}},
						})
					}
				case "user":
					send(map[string]any{"type": "system", "subtype": "status", "status": "compacting", "session_id": "cl-sess-compact"})
					send(map[string]any{"type": "system", "subtype": "status", "status": nil, "session_id": "cl-sess-compact"})
					send(map[string]any{
						"type":       "system",
						"subtype":    "compact_boundary",
						"session_id": "cl-sess-compact",
						"compact_metadata": map[string]any{
							"trigger":     "manual",
							"pre_tokens":  27445,
							"post_tokens": 1192,
						},
					})
					send(map[string]any{
						"type":       "result",
						"subtype":    "success",
						"session_id": "cl-sess-compact",
						"usage":      map[string]any{"input_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "output_tokens": 0},
					})
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{ProcessFactory: factory, ExecutablePath: "claude"})
	defer drv.Close()

	var mu sync.Mutex
	var snaps []*agentproto.TokenUsageSnapshot
	turnDone := make(chan struct{}, 2)
	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-cl-compact",
		ProviderInstanceID: "claude:default",
		Cwd:                t.TempDir(),
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		Profile:            agentproto.ExecutionProfile{Model: "claude-opus-4-6", ContextWindow: "1m"},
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

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{SessionID: "sess-cl-compact", Prompt: "/compact"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for /compact turn")
	}

	mu.Lock()
	if len(snaps) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 token_usage_updated events (compact_boundary + result), got %d", len(snaps))
	}
	for i, s := range snaps {
		if s.LastTurnTotalTokens != 1192 || s.LastInputTokens != 0 || s.LastCachedInputTokens != 0 || s.LastOutputTokens != 0 {
			mu.Unlock()
			t.Fatalf("event %d expected bare PostTokens=1192 with no fabricated breakdown, got %+v", i, s)
		}
	}
	mu.Unlock()

	clSess := sess.(*Session)
	clSess.mu.Lock()
	clSess.usage.contextWindows = map[string]int64{"claude-opus-4-6": 1_000_000}
	w1 := clSess.resolveContextWindowLocked(nil)
	clSess.mu.Unlock()
	if w1 == nil || *w1 != 1_000_000 {
		t.Fatalf("expected initial 1m context window, got %v", w1)
	}
	if err := clSess.SwitchSelectionInSession(context.Background(), "claude-opus-4-6", "", "", "200k", nil, false); err != nil {
		t.Fatalf("SwitchSelectionInSession(200k): %v", err)
	}
	clSess.mu.Lock()
	w2 := clSess.resolveContextWindowLocked(nil)
	clSess.mu.Unlock()
	if w2 == nil || *w2 != 200_000 {
		t.Fatalf("expected 200k after SwitchSelectionInSession, got %v", w2)
	}
}

func TestClaudeReopenedSessionProducesUniqueTurnIDs(t *testing.T) {
	fake := &fakeClaudeCLI{}
	drv := NewDriver(Options{ProcessFactory: fake.factory, ExecutablePath: "claude"})
	defer drv.Close()

	runTurn := func(resumeNativeID string) (turnID, nativeID string) {
		done := make(chan struct{}, 1)
		sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
			SessionID:            "sess-reopen-unique-turn",
			ProviderInstanceID:   "claude:default",
			Cwd:                  t.TempDir(),
			RuntimeMode:          agentproto.RuntimeModeFullAccess,
			ResumeNativeThreadID: resumeNativeID,
			Profile:              agentproto.ExecutionProfile{Model: "claude-opus-4-6"},
			OnEvent: func(ev agentproto.SessionEvent) {
				if ev.Type == "turn_completed" {
					select {
					case done <- struct{}{}:
					default:
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("OpenSession(resume=%q): %v", resumeNativeID, err)
		}
		defer sess.Close()

		tid, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
			SessionID: "sess-reopen-unique-turn",
			Prompt:    "Check status",
		})
		if err != nil {
			t.Fatalf("StartTurn: %v", err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for turn_completed")
		}
		return tid, sess.NativeThreadID()
	}

	turn1, native1 := runTurn("")
	turn2, native2 := runTurn(native1)
	if native1 == "" || native2 != native1 {
		t.Fatalf("expected resumed native thread ID %q, got %q", native1, native2)
	}
	if !strings.HasPrefix(turn1, "claude-turn-") || !strings.HasPrefix(turn2, "claude-turn-") {
		t.Fatalf("expected claude-turn- prefix, got turn1=%q turn2=%q", turn1, turn2)
	}
	if turn1 == turn2 {
		t.Fatalf("reopened Claude session reused turn ID %q; prior persisted turn would be overwritten", turn1)
	}
}
