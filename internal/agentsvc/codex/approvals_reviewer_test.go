//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"syscall"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestApprovalsReviewerForRuntimeMode(t *testing.T) {
	cases := map[string]protocol.ApprovalsReviewer{
		"":                protocol.ApprovalsReviewerUser,
		"full-access":     protocol.ApprovalsReviewerUser,
		"read-only":       protocol.ApprovalsReviewerUser,
		"workspace-write": protocol.ApprovalsReviewerUser,
		" Auto ":          protocol.ApprovalsReviewerAutoReview,
	}
	for mode, want := range cases {
		if got := ApprovalsReviewerForRuntimeMode(mode); got != want {
			t.Errorf("ApprovalsReviewerForRuntimeMode(%q) = %q, want %q", mode, got, want)
		}
	}
}

// TestTurnStartSendsApprovalsReviewerPerRuntimeMode pins the wire contract T3
// relies on: each turn names its reviewer, and thread/resume stays silent so
// the server keeps the reviewer the thread already has.
func TestTurnStartSendsApprovalsReviewerPerRuntimeMode(t *testing.T) {
	cases := []struct {
		mode         string
		reviewer     protocol.ApprovalsReviewer
		approval     string
		sandboxType  string
		sandboxShort string
	}{
		{"", protocol.ApprovalsReviewerUser, "never", "dangerFullAccess", "danger-full-access"},
		{"read-only", protocol.ApprovalsReviewerUser, "on-request", "readOnly", "read-only"},
		{"workspace-write", protocol.ApprovalsReviewerUser, "on-request", "workspaceWrite", "workspace-write"},
		{"auto", protocol.ApprovalsReviewerAutoReview, "on-request", "workspaceWrite", "workspace-write"},
	}
	for _, testCase := range cases {
		t.Run("mode="+testCase.mode, func(t *testing.T) {
			ctx := context.Background()
			tr := &mockCodexTransport{
				onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
					switch req.Method {
					case "thread/resume":
						result, _ := json.Marshal(map[string]any{
							"approvalPolicy": "never", "approvalsReviewer": "user",
							"cwd": "/tmp/repo", "model": "gpt-5.4", "modelProvider": "openai",
							"sandbox": map[string]any{"type": "dangerFullAccess"},
							"thread": map[string]any{
								"id": "thr-resumed", "projectId": nil, "sessionId": "sess-wire",
								"cliVersion": "1.0.0", "createdAt": 1700000000, "cwd": "/tmp/repo",
								"modelProvider": "openai", "preview": "", "source": "exec",
								"status": map[string]any{"type": "idle"}, "turns": []any{},
								"updatedAt": 1700000000, "ephemeral": false,
							},
						})
						return protocol.Response{ID: req.ID, Result: result}, nil
					case "turn/start":
						result, _ := json.Marshal(map[string]any{
							"turn": map[string]any{"id": "turn-codex-1", "status": "inProgress", "items": []any{}},
						})
						return protocol.Response{ID: req.ID, Result: result}, nil
					default:
						return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
					}
				},
			}
			proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
			driver := NewDriver(Options{
				ProcessProvider: func(context.Context) (*appserver.Process, int, error) {
					return proc, 5000, nil
				},
				ProcessTableFunc: func(context.Context) ([]agentsvc.ProcessEntry, error) { return nil, nil },
				KillFunc:         func(int, syscall.Signal) error { return nil },
			})

			sess, err := driver.OpenSession(ctx, agentsvc.ProviderSessionConfig{
				SessionID:            "sess-1",
				ProviderInstanceID:   "codex:default",
				Cwd:                  "/tmp/repo",
				RuntimeMode:          testCase.mode,
				ResumeNativeThreadID: "thr-resumed",
				Profile: agentproto.ExecutionProfile{
					ID:     agentproto.ProfileSlotExecutor,
					Driver: agentproto.DriverCodex,
					Model:  "gpt-5.4",
				},
			})
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "sess-1", Prompt: "Implement driver"}); err != nil {
				t.Fatalf("StartTurn: %v", err)
			}

			var startWire struct {
				ApprovalsReviewer string `json:"approvalsReviewer"`
				ApprovalPolicy    string `json:"approvalPolicy"`
				SandboxPolicy     struct {
					Type string `json:"type"`
				} `json:"sandboxPolicy"`
			}
			if err := json.Unmarshal(tr.params["turn/start"], &startWire); err != nil {
				t.Fatal(err)
			}
			if startWire.ApprovalsReviewer != string(testCase.reviewer) {
				t.Errorf("turn/start approvalsReviewer = %q, want %q", startWire.ApprovalsReviewer, testCase.reviewer)
			}
			if startWire.ApprovalPolicy != testCase.approval || startWire.SandboxPolicy.Type != testCase.sandboxType {
				t.Errorf("turn/start policies = %+v, want approval %q and sandbox %q", startWire, testCase.approval, testCase.sandboxType)
			}

			var resumeWire map[string]any
			if err := json.Unmarshal(tr.params["thread/resume"], &resumeWire); err != nil {
				t.Fatal(err)
			}
			if _, present := resumeWire["approvalsReviewer"]; present {
				t.Errorf("thread/resume must omit approvalsReviewer, got %+v", resumeWire)
			}
			if resumeWire["approvalPolicy"] != testCase.approval || resumeWire["sandbox"] != testCase.sandboxShort {
				t.Errorf("thread/resume policies = %+v, want approval %q and sandbox %q", resumeWire, testCase.approval, testCase.sandboxShort)
			}
		})
	}
}

type codexCLIShapeTransport struct {
	notify protocol.NotificationHandler
}

func (t *codexCLIShapeTransport) Send(context.Context, protocol.Request) (protocol.Response, error) {
	return protocol.Response{}, errors.New("unexpected request")
}
func (t *codexCLIShapeTransport) Notify(context.Context, protocol.Notification) error { return nil }
func (t *codexCLIShapeTransport) OnRequest(protocol.RequestHandler)                   {}
func (t *codexCLIShapeTransport) OnNotify(handler protocol.NotificationHandler)       { t.notify = handler }
func (t *codexCLIShapeTransport) Close() error                                        { return nil }

// TestCodexCLI175ShapesDecodeWithoutHandlerErrors pins the additive wire shapes
// Codex CLI 0.175.0 introduced. None of them needs a Kong feature, but the
// vendored SDK must keep decoding them instead of dropping turn completion.
func TestCodexCLI175ShapesDecodeWithoutHandlerErrors(t *testing.T) {
	transport := &codexCLIShapeTransport{}
	var (
		mu         sync.Mutex
		decoded    []string
		handlerErr string
	)
	client := protocol.NewClient(transport, protocol.WithHandlerErrorCallback(func(method string, err error) {
		mu.Lock()
		defer mu.Unlock()
		handlerErr = method + ": " + err.Error()
	}))
	client.OnThreadSettingsUpdated(func(n protocol.ThreadSettingsUpdatedNotification) {
		mu.Lock()
		defer mu.Unlock()
		decoded = append(decoded, "settings:"+string(n.ThreadSettings.ApprovalsReviewer))
	})
	client.OnItemCompleted(func(n protocol.ItemCompletedNotification) {
		mu.Lock()
		defer mu.Unlock()
		item, ok := n.Item.Value.(*protocol.AgentMessageThreadItem)
		if !ok {
			handlerErr = "item/completed: unexpected item type"
			return
		}
		if item.Moderation == nil || item.Moderation.Display == nil {
			handlerErr = "item/completed: moderation display was dropped"
			return
		}
		decoded = append(decoded, "item:"+item.ID+":"+string(item.Moderation.Display.Mode))
	})
	client.OnTurnCompleted(func(n protocol.TurnCompletedNotification) {
		mu.Lock()
		defer mu.Unlock()
		decoded = append(decoded, "turn:"+string(n.Turn.Status))
	})
	client.OnAccountRateLimitsUpdated(func(n protocol.AccountRateLimitsUpdatedNotification) {
		mu.Lock()
		defer mu.Unlock()
		decoded = append(decoded, "limits:"+n.RateLimits.IndividualLimit.Limit+"/"+n.RateLimits.IndividualLimit.Used)
	})

	deliver := func(method, params string) {
		transport.notify(context.Background(), protocol.Notification{
			JSONRPC: "2.0", Method: method, Params: json.RawMessage(params),
		})
	}
	deliver("thread/settings/updated", `{"threadId":"thr_1","threadSettings":{"disabledPluginIds":[],"cwd":"/tmp/repo","approvalPolicy":"on-request","approvalsReviewer":"auto_review","sandboxPolicy":{"type":"workspaceWrite"},"activePermissionProfile":null,"model":"gpt-5","modelProvider":"openai","serviceTier":null,"effort":null,"summary":"detailed","collaborationMode":{"mode":"default","settings":{"model":"gpt-5","reasoning_effort":null,"developer_instructions":null}},"futureSetting":{"enabled":true}}}`)
	deliver("item/completed", `{"threadId":"thr_1","turnId":"turn_1","item":{"type":"agentMessage","id":"msg_1","text":"ok","phase":"final_answer","memoryCitation":null,"delivery":null,"questions":null,"moderation":{"moderated":true,"display":{"mode":"show","version":1,"trustedContacts":"skip"},"promptWellbeingResults":[{"inputItemId":"input_1","labels":["wellbeing"],"scores":{"risk":0.25}}]}},"completedAtMs":1}`)
	deliver("turn/completed", `{"threadId":"thr_1","turn":{"id":"turn_1","items":[],"itemsView":"summary","status":"failed","error":{"message":"api key spend limit exceeded","codexErrorInfo":"apiKeySpendLimitExceeded","additionalDetails":null,"misalignment":null},"startedAt":1,"completedAt":2,"durationMs":1}}`)
	deliver("account/rateLimits/updated", `{"rateLimits":{"primary":null,"secondary":null,"planType":null,"limitId":null,"limitName":null,"credits":null,"rateLimitReachedType":null,"spendControlReached":false,"individualLimit":{"limit":"unlimited","remainingPercent":100,"resetsAt":1893456000,"used":"12.50","unit":"usd"}}}`)
	deliver("thread/sample/textDelta", `{"delta":"provisional","requestId":7}`)

	mu.Lock()
	defer mu.Unlock()
	if handlerErr != "" {
		t.Fatalf("handler error: %s", handlerErr)
	}
	want := []string{
		"settings:auto_review",
		"item:msg_1:show",
		"turn:failed",
		"limits:unlimited/12.50",
	}
	if len(decoded) != len(want) {
		t.Fatalf("decoded %v, want %v", decoded, want)
	}
	for index := range want {
		if decoded[index] != want[index] {
			t.Fatalf("decoded %v, want %v", decoded, want)
		}
	}
}
