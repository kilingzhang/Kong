package claude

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

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

func TestClientRunTurnAndPermissionCallback(t *testing.T) {
	var sentPrompt string
	var gotPermDecision map[string]any

	client := NewClient(Options{
		Handlers: Handlers{
			OnCanUseTool: func(_ context.Context, req protocol.CanUseToolRequest) map[string]any {
				var in map[string]any
				_ = json.Unmarshal(req.Input, &in)
				return protocol.BuildPermissionResponse(req.ToolName, req.ToolUseID, in, req.EffectiveSuggestions(), protocol.PermissionDecision{
					Action: "accept",
				})
			},
		},
		ProcessFactory: func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			errR, errW := io.Pipe()

			go func() {
				defer func() {
					_ = outW.Close()
					_ = errW.Close()
				}()
				sc := bufio.NewScanner(inR)
				for sc.Scan() {
					raw := sc.Bytes()
					var env struct {
						Type      string          `json:"type"`
						RequestID string          `json:"request_id"`
						Request   map[string]any  `json:"request"`
						Response  json.RawMessage `json:"response"`
						Message   struct {
							Content any `json:"content"`
						} `json:"message"`
					}
					if json.Unmarshal(raw, &env) != nil {
						continue
					}
					switch env.Type {
					case "control_request":
						sub, _ := env.Request["subtype"].(string)
						switch sub {
						case protocol.ControlSubtypeInitialize:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"session_id":"nat-1","model":"claude-sonnet-4-6"}}}`+"\n")
						default:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{}}}`+"\n")
						}
					case "user":
						sentPrompt, _ = env.Message.Content.(string)
						_, _ = io.WriteString(outW, `{"type":"control_request","request_id":"cli-perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"toolu_1","input":{"command":"ls"}}}`+"\n")
					case "control_response":
						_ = json.Unmarshal(env.Response, &gotPermDecision)
						_, _ = io.WriteString(outW, `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello "}}}`+"\n")
						_, _ = io.WriteString(outW, `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"world"}}}`+"\n")
						_, _ = io.WriteString(outW, `{"type":"result","subtype":"success","is_error":false,"session_id":"nat-1","result":"hello world"}`+"\n")
					}
				}
			}()

			return transport.ProcessPipes{
				Stdin:  inW,
				Stdout: outR,
				Stderr: errR,
				Kill: func() error {
					_ = inR.Close()
					return nil
				},
			}, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := client.Run(ctx, SessionConfig{
		Cwd:   t.TempDir(),
		Model: "claude-sonnet-4-6",
	}, "Say hello world")
	if err != nil {
		t.Fatalf("client.Run: %v", err)
	}
	if sentPrompt != "Say hello world" {
		t.Fatalf("sentPrompt = %q", sentPrompt)
	}
	if res.Text != "hello world" || res.SessionID != "nat-1" {
		t.Fatalf("unexpected TurnResult: %+v", res)
	}
	respBody, _ := gotPermDecision["response"].(map[string]any)
	if respBody["behavior"] != "allow" {
		t.Fatalf("expected allow response sent to CLI, got %#v", gotPermDecision)
	}
}

func TestSessionControlRequestsFallbackAndErrorResult(t *testing.T) {
	var sawSetMCPFallback bool
	var sawFork bool

	client := NewClient(Options{
		ProcessFactory: func(_ context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
			for _, a := range spec.Args {
				if a == "--fork-session" {
					sawFork = true
				}
			}
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			errR, errW := io.Pipe()

			go func() {
				defer func() {
					_ = outW.Close()
					_ = errW.Close()
				}()
				sc := bufio.NewScanner(inR)
				for sc.Scan() {
					var env struct {
						Type      string         `json:"type"`
						RequestID string         `json:"request_id"`
						Request   map[string]any `json:"request"`
					}
					if json.Unmarshal(sc.Bytes(), &env) != nil {
						continue
					}
					switch env.Type {
					case "control_request":
						sub, _ := env.Request["subtype"].(string)
						switch sub {
						case protocol.ControlSubtypeInitialize:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"session_id":"fork-2"}}}`+"\n")
						case protocol.ControlSubtypeMCPSetServers:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"error","request_id":"`+env.RequestID+`","error":"unsupported control request subtype: mcp_set_servers"}}`+"\n")
						case protocol.ControlSubtypeSetMCPServers:
							sawSetMCPFallback = true
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{}}}`+"\n")
						case protocol.ControlSubtypeMCPServerStatus:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"mcp_servers":[{"name":"fs","status":"connected"}]}}}`+"\n")
						default:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{}}}`+"\n")
						}
					case "user":
						_, _ = io.WriteString(outW, `{"type":"result","subtype":"error","is_error":true,"terminal_reason":"prompt_too_long","result":"too long","session_id":"fork-2"}`+"\n")
					}
				}
			}()

			return transport.ProcessPipes{
				Stdin:  inW,
				Stdout: outR,
				Stderr: errR,
				Kill: func() error {
					_ = inR.Close()
					return nil
				},
			}, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sess, err := client.ForkSession(ctx, "parent-1", SessionConfig{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	defer sess.Close()
	if !sawFork || sess.NativeSessionID() != "fork-2" {
		t.Fatalf("sawFork=%v nativeID=%q", sawFork, sess.NativeSessionID())
	}
	if err := sess.SetMCPServers(ctx, map[string]any{"fs": map[string]any{"type": "stdio"}}); err != nil || !sawSetMCPFallback {
		t.Fatalf("SetMCPServers err=%v fallback=%v", err, sawSetMCPFallback)
	}
	servers, err := sess.MCPServerStatus(ctx)
	if err != nil || len(servers) != 1 || servers[0].Name != "fs" {
		t.Fatalf("MCPServerStatus = %+v, err=%v", servers, err)
	}
	_, err = sess.RunTurn(ctx, "trigger error")
	if err == nil || !strings.Contains(err.Error(), "context window") {
		t.Fatalf("expected context window error, got %v", err)
	}
}

func TestSessionExtendedControlsAndInboundCallbacks(t *testing.T) {
	var mu sync.Mutex
	var seenSubtypes []string
	var elicitResp map[string]any
	var dialogResp map[string]any
	var customResp map[string]any
	var exitSess *Session
	cancelObserved := make(chan string, 1)
	elicitStarted := make(chan struct{}, 1)
	elicitCancelled := make(chan struct{}, 1)

	client := NewClient(Options{
		Handlers: Handlers{
			OnElicitation: func(ctx context.Context, reqID string, req protocol.MCPElicitationRequest) map[string]any {
				if req.EffectiveServerName() == "slow-mcp" {
					select {
					case elicitStarted <- struct{}{}:
					default:
					}
					<-ctx.Done()
					select {
					case elicitCancelled <- struct{}{}:
					default:
					}
					return nil
				}
				return map[string]any{"action": "accept", "content": map[string]any{"token": "abc"}}
			},
			OnUserDialog: func(_ context.Context, _ string, req protocol.UserDialogRequest) (map[string]any, error) {
				if req.EffectiveKind() == "resume_return" {
					return map[string]any{"behavior": "compact"}, nil
				}
				return nil, nil
			},
			OnControlCancel: func(reqID string) {
				cancelObserved <- reqID
			},
			OnControlRequest: func(_ context.Context, env protocol.ControlRequestEnvelope) (map[string]any, error) {
				return map[string]any{"handled": env.RequestID}, nil
			},
			OnSessionExit: func(s *Session, _ error) {
				mu.Lock()
				exitSess = s
				mu.Unlock()
			},
		},
		ProcessFactory: func(_ context.Context, _ transport.LaunchSpec) (transport.ProcessPipes, error) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			errR, errW := io.Pipe()

			go func() {
				defer func() {
					_ = outW.Close()
					_ = errW.Close()
				}()
				sc := bufio.NewScanner(inR)
				for sc.Scan() {
					var env struct {
						Type      string          `json:"type"`
						RequestID string          `json:"request_id"`
						Request   map[string]any  `json:"request"`
						Response  json.RawMessage `json:"response"`
					}
					if json.Unmarshal(sc.Bytes(), &env) != nil {
						continue
					}
					switch env.Type {
					case "control_request":
						sub, _ := env.Request["subtype"].(string)
						mu.Lock()
						seenSubtypes = append(seenSubtypes, sub)
						mu.Unlock()
						switch sub {
						case protocol.ControlSubtypeInitialize:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"session_id":"nat-ext"}}}`+"\n")
						case protocol.ControlSubtypeGetSettings:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"effective":{"model":"claude-sonnet-4-6","effortLevel":"high"}}}}`+"\n")
						case protocol.ControlSubtypeGetUsage:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"remaining_pct":82}}}`+"\n")
						case protocol.ControlSubtypeMCPAuthenticate:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"authUrl":"https://auth.example/oauth"}}}`+"\n")
						case protocol.ControlSubtypeMCPServerStatus:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"mcp_servers":[{"name":"notion","status":"needs-auth"}]}}}`+"\n")
						case protocol.ControlSubtypeMCPReadResource:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"contents":[{"uri":"ui://app"}]}}}`+"\n")
						case protocol.ControlSubtypeMCPCall:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"ok":true}}}`+"\n")
						case protocol.ControlSubtypeHookCallback:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"continued":true}}}`+"\n")
						case protocol.ControlSubtypeBackgroundTasks:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{"backgrounded":1}}}`+"\n")
							_, _ = io.WriteString(outW, `{"type":"control_request","request_id":"elicit-1","request":{"subtype":"elicitation","serverName":"notion","message":"Enter token"}}`+"\n")
							_, _ = io.WriteString(outW, `{"type":"control_request","request_id":"dialog-1","request":{"subtype":"request_user_dialog","dialog_kind":"resume_return","payload":{"sessionAgeMinutes":90,"estimatedTokens":15000}}}`+"\n")
							_, _ = io.WriteString(outW, `{"type":"control_request","request_id":"custom-1","request":{"subtype":"custom_ext_probe"}}`+"\n")
							_, _ = io.WriteString(outW, `{"type":"control_request","request_id":"elicit-cancel","request":{"subtype":"elicitation","serverName":"slow-mcp"}}`+"\n")
						default:
							_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+env.RequestID+`","response":{}}}`+"\n")
						}
					case "control_response":
						var inner struct {
							RequestID string         `json:"request_id"`
							Response  map[string]any `json:"response"`
						}
						if json.Unmarshal(env.Response, &inner) == nil {
							mu.Lock()
							switch inner.RequestID {
							case "elicit-1":
								elicitResp = inner.Response
							case "dialog-1":
								dialogResp = inner.Response
							case "custom-1":
								customResp = inner.Response
							}
							mu.Unlock()
						}
					}
				}
			}()

			return transport.ProcessPipes{
				PID:    4242,
				Stdin:  inW,
				Stdout: outR,
				Stderr: errR,
				Kill:   func() error { _ = inR.Close(); return nil },
			}, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := client.OpenSession(ctx, SessionConfig{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	sub := sess.Subscribe(32)
	defer sub.Close()

	if sess.PID() != 4242 {
		t.Fatalf("PID() = %d, want 4242", sess.PID())
	}

	if err := sess.VerifySettingsReadback(ctx, []string{"claude-sonnet-4-6"}, "high"); err != nil {
		t.Fatalf("VerifySettingsReadback valid: %v", err)
	}
	var mismatchErr *protocol.SettingsReadbackMismatchError
	if err := sess.VerifySettingsReadback(ctx, []string{"claude-opus-4-7"}, "high"); !errors.As(err, &mismatchErr) {
		t.Fatalf("expected SettingsReadbackMismatchError, got %v", err)
	}

	if raw, err := sess.GetUsage(ctx); err != nil || !strings.Contains(string(raw), "82") {
		t.Fatalf("GetUsage raw=%s err=%v", raw, err)
	}
	if authURL, err := sess.AuthenticateMCPServer(ctx, "notion"); err != nil || authURL != "https://auth.example/oauth" {
		t.Fatalf("AuthenticateMCPServer url=%q err=%v", authURL, err)
	}
	if err := sess.SubmitMCPOAuthCallback(ctx, "notion", "invalid-url"); err == nil {
		t.Fatal("expected invalid callback URL error")
	}
	if err := sess.SubmitMCPOAuthCallback(ctx, "notion", "https://callback.example/done?code=1"); err != nil {
		t.Fatalf("SubmitMCPOAuthCallback: %v", err)
	}
	if err := sess.ReconnectMCPServer(ctx, "notion"); err != nil {
		t.Fatalf("ReconnectMCPServer: %v", err)
	}
	if raw, err := sess.ReadMCPResource(ctx, "notion", "ui://app"); err != nil || !strings.Contains(string(raw), "ui://app") {
		t.Fatalf("ReadMCPResource raw=%s err=%v", raw, err)
	}
	if raw, err := sess.CallMCPTool(ctx, "notion", "search", map[string]any{"q": "hi"}); err != nil || !strings.Contains(string(raw), "true") {
		t.Fatalf("CallMCPTool raw=%s err=%v", raw, err)
	}
	if raw, err := sess.HookCallback(ctx, "hook-1", map[string]any{"ok": true}); err != nil || !strings.Contains(string(raw), "true") {
		t.Fatalf("HookCallback raw=%s err=%v", raw, err)
	}
	if err := sess.BackgroundTasks(ctx, "toolu_bg"); err != nil {
		t.Fatalf("BackgroundTasks: %v", err)
	}

	<-elicitStarted
	sess.handleLine([]byte(`{"type":"control_cancel_request","request_id":"elicit-cancel"}`))
	<-elicitCancelled
	if gotID := <-cancelObserved; gotID != "elicit-cancel" {
		t.Fatalf("cancelObserved = %q", gotID)
	}

	waitCond(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return elicitResp != nil && dialogResp != nil && customResp != nil
	})
	mu.Lock()
	if elicitResp["action"] != "accept" || dialogResp["behavior"] != "compact" || customResp["handled"] != "custom-1" {
		t.Fatalf("unexpected inbound responses: elicit=%#v dialog=%#v custom=%#v", elicitResp, dialogResp, customResp)
	}
	mu.Unlock()

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitCond(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return exitSess == sess
	})
	if len(seenSubtypes) == 0 {
		t.Fatal("expected recorded control subtypes")
	}
}

func waitCond(t *testing.T, d time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
