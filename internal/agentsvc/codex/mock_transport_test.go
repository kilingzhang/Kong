package codex

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type mockTransport struct {
	mu       sync.Mutex
	closed   bool
	notifyFn protocol.NotificationHandler
	reqFn    protocol.RequestHandler
	onSend   func(ctx context.Context, req protocol.Request) (protocol.Response, error)
}

func (m *mockTransport) Send(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	m.mu.Lock()
	handler := m.onSend
	m.mu.Unlock()
	if handler == nil {
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	}
	return handler(ctx, req)
}

func (m *mockTransport) Notify(context.Context, protocol.Notification) error { return nil }

func (m *mockTransport) OnRequest(handler protocol.RequestHandler) {
	m.mu.Lock()
	m.reqFn = handler
	m.mu.Unlock()
}

func (m *mockTransport) OnNotify(handler protocol.NotificationHandler) {
	m.mu.Lock()
	m.notifyFn = handler
	m.mu.Unlock()
}

func (m *mockTransport) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

func (m *mockTransport) emitNotify(ctx context.Context, method string, params any) {
	m.mu.Lock()
	fn := m.notifyFn
	m.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, protocol.Notification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  raw,
	})
}

func (m *mockTransport) sendServerRequest(ctx context.Context, id any, method string, params any) (protocol.Response, error) {
	m.mu.Lock()
	fn := m.reqFn
	m.mu.Unlock()
	raw, _ := json.Marshal(params)
	return fn(ctx, protocol.Request{
		JSONRPC: "2.0",
		ID:      protocol.RequestID{Value: id},
		Method:  method,
		Params:  raw,
	})
}

// protocolMockBridge adapts a local protocol-typed mockTransport to agentsvc.MockJSONRPCTransport.
type protocolMockBridge struct {
	inner *mockTransport
}

func (b *protocolMockBridge) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	resp, err := b.inner.Send(ctx, protocol.Request{
		JSONRPC: req.JSONRPC,
		ID:      protocol.RequestID{Value: req.ID.Value},
		Method:  req.Method,
		Params:  req.Params,
	})
	if err != nil {
		return agentsvc.MockJSONRPCResponse{}, err
	}
	out := agentsvc.MockJSONRPCResponse{
		JSONRPC: resp.JSONRPC,
		ID:      agentsvc.MockJSONRPCID{Value: resp.ID.Value},
		Result:  resp.Result,
	}
	if resp.Error != nil {
		var rawData json.RawMessage
		if resp.Error.Data != nil {
			if encoded, mErr := json.Marshal(resp.Error.Data); mErr == nil {
				rawData = encoded
			}
		}
		out.Error = &agentsvc.MockJSONRPCError{
			Code:    int64(resp.Error.Code),
			Message: resp.Error.Message,
			Data:    rawData,
		}
	}
	return out, nil
}

func (b *protocolMockBridge) Notify(ctx context.Context, notif agentsvc.MockJSONRPCNotification) error {
	return b.inner.Notify(ctx, protocol.Notification{
		JSONRPC: notif.JSONRPC,
		Method:  notif.Method,
		Params:  notif.Params,
	})
}

func (b *protocolMockBridge) OnRequest(handler agentsvc.MockJSONRPCRequestHandler) {
	if handler == nil {
		b.inner.OnRequest(nil)
		return
	}
	b.inner.OnRequest(func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		resp, err := handler(ctx, agentsvc.MockJSONRPCRequest{
			JSONRPC: req.JSONRPC,
			ID:      agentsvc.MockJSONRPCID{Value: req.ID.Value},
			Method:  req.Method,
			Params:  req.Params,
		})
		if err != nil {
			return protocol.Response{}, err
		}
		out := protocol.Response{
			JSONRPC: resp.JSONRPC,
			ID:      protocol.RequestID{Value: resp.ID.Value},
			Result:  resp.Result,
		}
		if resp.Error != nil {
			out.Error = &protocol.Error{
				Code:    resp.Error.Code,
				Message: resp.Error.Message,
			}
		}
		return out, nil
	})
}

func (b *protocolMockBridge) OnNotify(handler agentsvc.MockJSONRPCNotificationHandler) {
	if handler == nil {
		b.inner.OnNotify(nil)
		return
	}
	b.inner.OnNotify(func(ctx context.Context, notif protocol.Notification) {
		handler(ctx, agentsvc.MockJSONRPCNotification{
			JSONRPC: notif.JSONRPC,
			Method:  notif.Method,
			Params:  notif.Params,
		})
	})
}

func (b *protocolMockBridge) Close() error {
	return b.inner.Close()
}

func newCodexDriverService(t *testing.T, opts agentsvc.Options, tr *mockTransport, binPath string) (*agentsvc.Service, *Driver) {
	t.Helper()
	if tr != nil {
		opts.CodexTransportFactory = func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return &protocolMockBridge{inner: tr}, binPath, nil
		}
	}
	svc, err := agentsvc.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	t.Cleanup(func() { _ = svc.Close() })
	return svc, drv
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

func m2BaseTransportHandlers(repoDir string, tr *mockTransport, onCustom func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error)) {
	tr.onSend = func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
		if onCustom != nil {
			if resp, handled, err := onCustom(ctx, req); handled {
				return resp, err
			}
		}
		switch req.Method {
		case "account/read":
			b, _ := json.Marshal(map[string]any{"requiresOpenaiAuth": false})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "model/list":
			b, _ := json.Marshal(map[string]any{"data": []any{}})
			return protocol.Response{ID: req.ID, Result: b}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-m2-1", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}
}

func lookupEnvNonEmpty(key string) string {
	return os.Getenv(key)
}

var _ = (*appserver.Process)(nil)
