package protocol

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

type testProtocolTransport struct {
	mu       sync.Mutex
	onNotify NotificationHandler
	onSend   func(ctx context.Context, req Request) (Response, error)
}

func (m *testProtocolTransport) Send(ctx context.Context, req Request) (Response, error) {
	if m.onSend != nil {
		return m.onSend(ctx, req)
	}
	return Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (m *testProtocolTransport) Notify(context.Context, Notification) error { return nil }
func (m *testProtocolTransport) OnRequest(RequestHandler)                 {}
func (m *testProtocolTransport) OnNotify(h NotificationHandler) {
	m.mu.Lock()
	m.onNotify = h
	m.mu.Unlock()
}
func (m *testProtocolTransport) Close() error { return nil }

func (m *testProtocolTransport) emit(notif Notification) {
	m.mu.Lock()
	h := m.onNotify
	m.mu.Unlock()
	if h != nil {
		h(context.Background(), notif)
	}
}

func TestListBackgroundTerminalsAndConfigMcpServers(t *testing.T) {
	useDataField := false
	tr := &testProtocolTransport{
		onSend: func(_ context.Context, req Request) (Response, error) {
			switch req.Method {
			case methodThreadBackgroundTerminalsList:
				if useDataField {
					return Response{ID: req.ID, Result: json.RawMessage(`{"data":[{"processId":"proc-data"}]}`)}, nil
				}
				return Response{ID: req.ID, Result: json.RawMessage(`{"terminals":[{"processId":"proc-1","command":"npm run dev"}]}`)}, nil
			case methodConfigRead:
				return Response{ID: req.ID, Result: json.RawMessage(`{"config":{"mcp_servers":{"local":{"command":"npx"}}},"origins":{}}`)}, nil
			default:
				return Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		},
	}
	c := NewClient(tr)
	terms, err := c.Thread.ListBackgroundTerminals(context.Background(), ThreadBackgroundTerminalsListParams{ThreadID: "thr-1"})
	if err != nil || len(terms) != 1 || terms[0].ProcessID != "proc-1" || terms[0].Command != "npm run dev" {
		t.Fatalf("ListBackgroundTerminals(terminals) = %+v, err=%v", terms, err)
	}

	useDataField = true
	termsData, err := c.Thread.ListBackgroundTerminals(context.Background(), ThreadBackgroundTerminalsListParams{ThreadID: "thr-1"})
	if err != nil || len(termsData) != 1 || termsData[0].ProcessID != "proc-data" {
		t.Fatalf("ListBackgroundTerminals(data) = %+v, err=%v", termsData, err)
	}

	cfgResp, err := c.Config.Read(context.Background(), ConfigReadParams{})
	if err != nil || cfgResp.Config == nil || len(cfgResp.Config.McpServers) != 1 {
		t.Fatalf("Config.Read McpServers = %+v, err=%v", cfgResp.Config, err)
	}
}

func TestMcpServerStatusUpdatedListener(t *testing.T) {
	tr := &testProtocolTransport{}
	c := NewClient(tr)

	var got []McpServerStartupState
	var names []string
	unsub := c.AddMcpServerStatusUpdatedListener(func(n McpServerStatusUpdatedNotification) {
		got = append(got, n.Status)
		names = append(names, n.Name)
	})
	defer unsub()

	tr.emit(Notification{
		Method: notifyMcpServerStatusUpdated,
		Params: json.RawMessage(`{"threadId":"thr-1","name":"stdio-srv","status":"starting"}`),
	})
	tr.emit(Notification{
		Method: notifyMcpServerStatusUpdated,
		Params: json.RawMessage(`{"threadId":"thr-1","name":"stdio-srv","status":"failed","error":"boom"}`),
	})
	if len(got) != 2 || got[0] != McpServerStartupStateStarting || got[1] != McpServerStartupStateFailed || names[1] != "stdio-srv" {
		t.Fatalf("got statuses=%v names=%v", got, names)
	}
}
