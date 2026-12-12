package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kilingzhang/acp-sdk-go/protocol"
	"github.com/kilingzhang/acp-sdk-go/transport"
)

func TestClientHandshakeMethodsSubscribeAndDrain(t *testing.T) {
	var seenMethods []string
	var mu sync.Mutex

	factory := func(_ context.Context, _ transport.SpawnSpec) (transport.StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		go func() {
			defer serverIn.Close()
			defer serverOut.Close()
			var wMu sync.Mutex
			send := func(v any) {
				b, _ := json.Marshal(v)
				b = append(b, '\n')
				wMu.Lock()
				_, _ = serverOut.Write(b)
				wMu.Unlock()
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params map[string]any  `json:"params"`
					Result map[string]any  `json:"result"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				if msg.Method == "" {
					continue
				}
				mu.Lock()
				seenMethods = append(seenMethods, msg.Method)
				mu.Unlock()
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentCapabilities": map[string]any{
								"loadSession":         true,
								"mcpCapabilities":     map[string]any{"http": true},
								"sessionCapabilities": map[string]any{"fork": map[string]any{}},
							},
						},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"sessionId": "s-client-1",
						},
					})
				case "session/set_model":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32601, "message": "method not found"},
					})
				case "session/set_config_option", "session/set_mode", "session/set_mcp_servers", "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				case "session/prompt":
					sid, _ := msg.Params["sessionId"].(string)
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "hello client"},
							},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}
			}
		}()
		return transport.StdioPipes{
			PID:    42,
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	var updateMu sync.Mutex
	var gotUpdates []protocol.SessionUpdateEvent
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := StartClient(ctx, ClientOptions{
		Spec:    transport.SpawnSpec{Backend: "kimi"},
		Factory: factory,
		OnUpdate: func(ev protocol.SessionUpdateEvent) {
			updateMu.Lock()
			gotUpdates = append(gotUpdates, ev)
			updateMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer c.Close()

	if !c.SupportsFork() || !c.SupportsHTTPMCP() || c.PID() != 42 {
		t.Fatalf("unexpected client state: fork=%v http=%v pid=%d", c.SupportsFork(), c.SupportsHTTPMCP(), c.PID())
	}
	subCh, unsub := c.Subscribe()
	defer unsub()

	res, err := c.NewSession(ctx, "/tmp", nil)
	if err != nil || res.SessionID != "s-client-1" {
		t.Fatalf("NewSession = (%+v, %v)", res, err)
	}
	if err := c.SetMode(ctx, res.SessionID, "yolo"); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if _, err := c.SetModel(ctx, res.SessionID, "k2", "model"); err != nil {
		t.Fatalf("SetModel fallback: %v", err)
	}
	if err := c.SetMCPServers(ctx, res.SessionID, nil); err != nil {
		t.Fatalf("SetMCPServers: %v", err)
	}

	promptRes, err := c.Prompt(ctx, res.SessionID, []map[string]any{{"type": "text", "text": "hi"}}, nil)
	if err != nil || promptRes.StopReason != "end_turn" {
		t.Fatalf("Prompt = (%+v, %v)", promptRes, err)
	}

	updateMu.Lock()
	nUpdates := len(gotUpdates)
	updateMu.Unlock()
	if nUpdates != 1 {
		t.Fatalf("expected 1 drained update immediately after Prompt return, got %d", nUpdates)
	}
	select {
	case subEv := <-subCh:
		if subEv.UpdateKind() != "agent_message_chunk" {
			t.Fatalf("unexpected subscriber event: %+v", subEv)
		}
	case <-time.After(time.Second):
		t.Fatal("missing subscriber event")
	}

	_ = c.Cancel(res.SessionID)
	_ = c.CloseSession(ctx, res.SessionID)

	mu.Lock()
	defer mu.Unlock()
	if len(seenMethods) < 7 {
		t.Fatalf("expected recorded RPC calls, got %v", seenMethods)
	}
}

func TestClientPrefersProcessExitStderrOverBrokenPipe(t *testing.T) {
	factory := func(_ context.Context, _ transport.SpawnSpec) (transport.StdioPipes, error) {
		serverIn, clientOut := io.Pipe()
		clientIn, serverOut := io.Pipe()
		_ = serverIn.Close()
		_ = serverOut.Close()
		return transport.StdioPipes{
			PID:    99,
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("fatal: auth token expired")),
			Wait:   func() error { return errors.New("exit status 1") },
			Kill:   func() error { return nil },
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := StartClient(ctx, ClientOptions{
		Spec:    transport.SpawnSpec{Backend: "kimi"},
		Factory: factory,
	})
	if err == nil {
		t.Fatal("expected StartClient to fail when child exits immediately")
	}
	if !strings.Contains(err.Error(), "auth token expired") {
		t.Fatalf("expected stderr diagnostic in error, got: %v", err)
	}

	buf := newStderrBuffer(10)
	_, _ = buf.Write([]byte("prefix你好世界"))
	if got := buf.String(); !utf8.ValidString(got) {
		t.Fatalf("stderrBuffer truncated mid-rune: %q", got)
	}
}

type discardWriteCloser struct{}

func (discardWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (discardWriteCloser) Close() error                { return nil }

type gatedWriteCloser struct {
	pipe      *io.PipeWriter
	writes    atomic.Int32
	blocked   chan struct{}
	release   chan struct{}
	blockOnce sync.Once
}

func (w *gatedWriteCloser) Write(p []byte) (int, error) {
	if w.writes.Add(1) == 1 {
		return w.pipe.Write(p)
	}
	w.blockOnce.Do(func() { close(w.blocked) })
	<-w.release
	return 0, errors.New("write released")
}

func (w *gatedWriteCloser) Close() error { return w.pipe.Close() }

func TestPendingCallsFailBeforeProcessWait(t *testing.T) {
	waitRelease := make(chan struct{})
	var killOnce sync.Once
	factory := func(_ context.Context, _ transport.SpawnSpec) (transport.StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		_ = serverOut.Close()
		return transport.StdioPipes{
			PID:    77,
			Stdin:  discardWriteCloser{},
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error {
				<-waitRelease
				return nil
			},
			Kill: func() error {
				killOnce.Do(func() { close(waitRelease) })
				return nil
			},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := StartClient(ctx, ClientOptions{
		Spec:    transport.SpawnSpec{Backend: "kimi"},
		Factory: factory,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected StartClient to fail after stdout EOF")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("teardown blocked on process Wait for %s: %v", elapsed, err)
	}
	if strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("pending initialize call was not failed before Wait: %v", err)
	}
}

func TestCloseDoesNotBlockOnStuckWrite(t *testing.T) {
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	stdin := &gatedWriteCloser{
		pipe:    clientOut,
		blocked: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseWrite := func() { releaseOnce.Do(func() { close(stdin.release) }) }

	initDone := make(chan struct{})
	go func() {
		defer close(initDone)
		sc := bufio.NewScanner(serverIn)
		if sc.Scan() {
			_, _ = io.WriteString(serverOut, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`+"\n")
		}
	}()

	factory := func(_ context.Context, _ transport.SpawnSpec) (transport.StdioPipes, error) {
		return transport.StdioPipes{
			PID:    78,
			Stdin:  stdin,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				releaseWrite()
				_ = serverOut.Close()
				return nil
			},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := StartClient(ctx, ClientOptions{
		Spec:    transport.SpawnSpec{Backend: "kimi"},
		Factory: factory,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer c.Close()
	<-initDone

	callDone := make(chan error, 1)
	go func() {
		callDone <- c.Call(context.Background(), "session/new", nil, nil)
	}()
	select {
	case <-stdin.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("expected the second stdin write to block")
	}

	// The child closes stdout while the write is still stuck in Stdin.Write.
	_ = serverOut.Close()

	closeDone := make(chan error, 1)
	go func() { closeDone <- c.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close blocked behind a stuck stdin write")
	}
	select {
	case <-callDone:
	case <-time.After(time.Second):
		t.Fatal("stuck call did not resolve after Close")
	}
}
