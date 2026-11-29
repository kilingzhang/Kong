//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

type codexMockTransport struct {
	mu       sync.Mutex
	closed   bool
	notifyFn agentsvc.MockJSONRPCNotificationHandler
	reqFn    agentsvc.MockJSONRPCRequestHandler
	onSend   func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)
}

func (m *codexMockTransport) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	handler := m.onSend
	m.mu.Unlock()
	if handler == nil {
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	return handler(ctx, req)
}

func (m *codexMockTransport) Notify(context.Context, agentsvc.MockJSONRPCNotification) error {
	return nil
}

func (m *codexMockTransport) OnRequest(handler agentsvc.MockJSONRPCRequestHandler) {
	m.mu.Lock()
	m.reqFn = handler
	m.mu.Unlock()
}

func (m *codexMockTransport) OnNotify(handler agentsvc.MockJSONRPCNotificationHandler) {
	m.mu.Lock()
	m.notifyFn = handler
	m.mu.Unlock()
}

func (m *codexMockTransport) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func (m *codexMockTransport) emitNotify(ctx context.Context, method string, params any) {
	m.mu.Lock()
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, agentsvc.MockJSONRPCNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
}

func (m *codexMockTransport) sendServerRequest(ctx context.Context, id any, method string, params any) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	fn := m.reqFn
	m.mu.Unlock()
	raw, _ := json.Marshal(params)
	return fn(ctx, agentsvc.MockJSONRPCRequest{
		JSONRPC: "2.0",
		ID:      agentsvc.MockJSONRPCID{Value: id},
		Method:  method,
		Params:  raw,
	})
}

func m2ThreadWire(id, cwd string, turns []any) map[string]any {
	if turns == nil {
		turns = []any{}
	}
	return map[string]any{
		"id":            id,
		"projectId":     nil,
		"sessionId":     "m2-sess",
		"cliVersion":    "1.0.0",
		"createdAt":     1700000000,
		"cwd":           cwd,
		"modelProvider": "openai",
		"preview":       "",
		"source":        "exec",
		"status":        map[string]any{"type": "idle"},
		"turns":         turns,
		"updatedAt":     1700000000,
		"ephemeral":     false,
	}
}

func m2BaseTransportHandlers(
	repoDir string,
	tr *codexMockTransport,
	onCustom func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error),
) {
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if onCustom != nil {
			if resp, handled, err := onCustom(ctx, req); handled {
				return resp, err
			}
		}
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-m2", repoDir, []any{}),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-m2-1", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, []any{})})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}
}

func batch1SessionEventWait(t *testing.T, ch <-chan agentproto.SessionEvent, pred func(agentproto.SessionEvent) bool) agentproto.SessionEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for expected session event")
			return agentproto.SessionEvent{}
		}
	}
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func writeSkillMD(t *testing.T, root, folder, name, desc string) string {
	t.Helper()
	dir := filepath.Join(root, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

var _ = (*codex.Driver)(nil)
