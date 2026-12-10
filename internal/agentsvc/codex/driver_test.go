//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"sync"
	"syscall"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type mockCodexTransport struct {
	mu      sync.Mutex
	methods []string
	params  map[string]json.RawMessage
	onSend  func(ctx context.Context, req protocol.Request) (protocol.Response, error)
}

func (m *mockCodexTransport) Send(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	m.mu.Lock()
	m.methods = append(m.methods, req.Method)
	if m.params == nil {
		m.params = make(map[string]json.RawMessage)
	}
	m.params[req.Method] = append(json.RawMessage(nil), req.Params...)
	fn := m.onSend
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (m *mockCodexTransport) Notify(_ context.Context, _ protocol.Notification) error {
	return nil
}

func (m *mockCodexTransport) OnNotify(_ protocol.NotificationHandler) {}
func (m *mockCodexTransport) OnRequest(_ protocol.RequestHandler)     {}
func (m *mockCodexTransport) Close() error                            { return nil }

func TestCodexDriverResumeOverridesHotSwitchAndDescendantCleanup(t *testing.T) {
	ctx := context.Background()
	tr := &mockCodexTransport{
		onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Method {
			case "thread/resume":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "never",
					"approvalsReviewer": "user",
					"cwd":               "/tmp/repo",
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "dangerFullAccess"},
					"thread": map[string]any{
						"id": "thr-resumed", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0", "createdAt": 1700000000,
						"cwd": "/tmp/repo", "modelProvider": "openai", "preview": "",
						"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
						"updatedAt": 1700000000, "ephemeral": false,
					},
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "turn/start":
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-codex-1", "status": "inProgress", "items": []any{}},
				})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "turn/steer":
				b, _ := json.Marshal(map[string]any{"turnId": "turn-codex-1"})
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "turn/interrupt":
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			default:
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		},
	}
	proc := appserver.NewProcessFromClient(protocol.NewClient(tr))

	var (
		psMu    sync.Mutex
		psTable []agentsvc.ProcessEntry
		killed  []int
	)
	psTable = []agentsvc.ProcessEntry{
		{PID: 72844, PPID: 1, Comm: "/Applications/Kong.app/Contents/MacOS/Kong"},
		{PID: 5000, PPID: 1, Comm: "codex app-server"},
		{PID: 5001, PPID: 5000, Comm: "codex-helper-preexisting"},
	}

	drv := NewDriver(Options{
		ProcessProvider: func(context.Context) (*appserver.Process, int, error) {
			return proc, 5000, nil
		},
		ProcessTableFunc: func(context.Context) ([]agentsvc.ProcessEntry, error) {
			psMu.Lock()
			defer psMu.Unlock()
			return slices.Clone(psTable), nil
		},
		KillFunc: func(pid int, _ syscall.Signal) error {
			psMu.Lock()
			killed = append(killed, pid)
			psMu.Unlock()
			return nil
		},
	})

	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            "sess-1",
		ProviderInstanceID:   "codex:default",
		Cwd:                  "/tmp/repo",
		RuntimeMode:          "", // defaults to full-access -> danger-full-access + never
		ResumeNativeThreadID: "thr-resumed",
		Profile: agentproto.ExecutionProfile{
			ID:     agentproto.ProfileSlotExecutor,
			Driver: agentproto.DriverCodex,
			Model:  "gpt-5.4",
			Effort: "high",
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	// 1. Verify thread/resume explicitly passed model, effort override in config, danger-full-access, and never.
	var resumeWire map[string]any
	if err := json.Unmarshal(tr.params["thread/resume"], &resumeWire); err != nil {
		t.Fatal(err)
	}
	if resumeWire["model"] != "gpt-5.4" || resumeWire["sandbox"] != "danger-full-access" || resumeWire["approvalPolicy"] != "never" {
		t.Fatalf("unexpected thread/resume wire params: %+v", resumeWire)
	}
	cfgMap, _ := resumeWire["config"].(map[string]any)
	if cfgMap["model_reasoning_effort"] != "high" {
		t.Fatalf("expected explicit model_reasoning_effort=high on thread/resume, got %+v", resumeWire["config"])
	}

	// 2. In-session hot switch updates model/effort without restarting app-server.
	if err := sess.SwitchModelInSession(ctx, "gpt-5.3-codex-spark", "low", "fast"); err != nil {
		t.Fatalf("SwitchModelInSession: %v", err)
	}
	turnID, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{
		SessionID: "sess-1",
		Prompt:    "Implement driver",
	})
	if err != nil || turnID != "turn-codex-1" {
		t.Fatalf("StartTurn: turnID=%q err=%v", turnID, err)
	}

	var startWire map[string]any
	if err := json.Unmarshal(tr.params["turn/start"], &startWire); err != nil {
		t.Fatal(err)
	}
	if startWire["model"] != "gpt-5.3-codex-spark" || startWire["effort"] != "low" || startWire["approvalPolicy"] != "never" {
		t.Fatalf("unexpected turn/start wire params after hot switch: %+v", startWire)
	}

	// Simulate child test runner spawned under codex app-server PID 5000 during the turn.
	psMu.Lock()
	psTable = append(psTable,
		agentsvc.ProcessEntry{PID: 5050, PPID: 5000, Comm: "zsh -c go test ./..."},
		agentsvc.ProcessEntry{PID: 5051, PPID: 5050, Comm: "/tmp/go-build/agentsvc.test"},
	)
	psMu.Unlock()

	// 3. SteerTurn uses turn/steer (never thread/queue/add).
	if _, steered, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "Focus on unit tests"}); err != nil || !steered {
		t.Fatalf("SteerTurn: steered=%v err=%v", steered, err)
	}
	if slices.Contains(tr.methods, "thread/queue/add") {
		t.Fatalf("codex driver must never call thread/queue/add, got methods %v", tr.methods)
	}

	// 4. InterruptTurn reaps ONLY new descendants (5050, 5051), leaving preexisting 5001, root 5000, and unrelated 72844 untouched.
	if err := sess.InterruptTurn(ctx, turnID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	slices.Sort(killed)
	if !slices.Equal(killed, []int{5050, 5051}) {
		t.Fatalf("expected only new descendants [5050 5051] reaped, got %v", killed)
	}
}
