package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// blockUntilDone registers a handler for method that reports each call on
// started and returns only when its request ends, reporting that on ended.
func blockUntilDone(srv *Server, method string) (started chan struct{}, ended chan error) {
	started = make(chan struct{}, 4)
	ended = make(chan error, 4)
	srv.RegisterMethod(method, func(ctx context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		started <- struct{}{}
		<-ctx.Done()
		ended <- ctx.Err()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "handler stopped")
	})
	return started, ended
}

func waitHandlerEnded(t *testing.T, ended <-chan error, within time.Duration) error {
	t.Helper()
	select {
	case err := <-ended:
		return err
	case <-time.After(within):
		t.Fatalf("handler never saw its request end within %s", within)
		return nil
	}
}

// No request outlives its deadline on the caller, and the server ends the
// handler at the budget the caller sent.
func TestSessionRequestEndsAtCallerDeadline(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	_, ended := blockUntilDone(srv, "remotehost.status")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "deadline"})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	callCtx, callCancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer callCancel()
	began := time.Now()
	err = cli.Call(callCtx, "remotehost.status", nil, nil)
	if elapsed := time.Since(began); elapsed > time.Second {
		t.Fatalf("call returned %s after a 300ms deadline", elapsed)
	}
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
		t.Fatalf("expected deadline_exceeded, got %v", err)
	}
	waitHandlerEnded(t, ended, 2*time.Second)

	// A caller that sends only a budget gets the server's own answer when it
	// runs out, not a reply that waits on the handler.
	began = time.Now()
	status, body := postTestRPC(t, unixHTTPClient(cfg.SocketPath), "http://localhost", "", "", "remotehost.status", nil, http.Header{
		kongproto.HeaderBudgetMs: {"200"},
	})
	if elapsed := time.Since(began); elapsed > time.Second {
		t.Fatalf("server answered %s after a 200ms budget", elapsed)
	}
	var apiErr kongproto.APIError
	if status != http.StatusGatewayTimeout || json.Unmarshal(body, &apiErr) != nil || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
		t.Fatalf("expected 504 deadline_exceeded, got %d %s", status, body)
	}
	if err := waitHandlerEnded(t, ended, 2*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("handler saw %v, want its budget to run out", err)
	}
}

// Every answered request says how long its handler ran, so the caller can
// tell the other device's time from the network's.
func TestSessionReplyCarriesHandlerTime(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	srv.RegisterMethod("remotehost.status", func(ctx context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		time.Sleep(150 * time.Millisecond)
		return map[string]any{}, nil
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost"+kongproto.RPCPathPrefix+"remotehost.status", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := unixHTTPClient(cfg.SocketPath).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	ms, err := strconv.ParseInt(resp.Header.Get(kongproto.HeaderHandlerMs), 10, 64)
	if resp.StatusCode != http.StatusOK || err != nil || ms < 150 || ms > 2000 {
		t.Fatalf("reply %d with %s %q, want the handler's 150 ms", resp.StatusCode, kongproto.HeaderHandlerMs, resp.Header.Get(kongproto.HeaderHandlerMs))
	}
}

// A request the caller cancels ends its handler too.
func TestSessionCancelReachesHandler(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	started, ended := blockUntilDone(srv, "remotehost.status")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "cancel"})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	callCtx, callCancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- cli.Call(callCtx, "remotehost.status", nil, nil) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never started")
	}
	callCancel()
	select {
	case err := <-result:
		if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeCancelled {
			t.Fatalf("expected cancelled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("a cancelled call did not return")
	}
	if err := waitHandlerEnded(t, ended, 2*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("handler saw %v, want the caller's cancel", err)
	}
}

// Closing a client ends its requests in flight, and it sends no more.
func TestSessionClosedClientEndsItsRequests(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	started, ended := blockUntilDone(srv, "remotehost.status")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "closing"})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- cli.Call(ctx, "remotehost.status", nil, nil) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never started")
	}
	cli.Abandon()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("a request in flight succeeded after its client closed")
		}
	case <-time.After(time.Second):
		t.Fatal("a request in flight outlived its closed client")
	}
	waitHandlerEnded(t, ended, 2*time.Second)
	if err := cli.Call(ctx, "remotehost.status", nil, nil); err == nil {
		t.Fatal("a closed client sent a request")
	}
	select {
	case <-started:
		t.Fatal("a closed client's request reached the server")
	default:
	}
}

// A client that stops reading its events delays no other client's requests
// or events.
func TestSessionStalledReaderDelaysNoOne(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	srv.RegisterMethod("remotehost.status", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return map[string]bool{"ok": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// The stalled client opens its stream and never reads past the welcome.
	stalled, status := openTestEvents(t, unixHTTPClient(cfg.SocketPath), "http://localhost", "", kongproto.EventsOpen{ClientID: "stalled-reader"})
	if status != http.StatusOK {
		t.Fatalf("open stalled stream: %d", status)
	}
	_ = stalled

	const floodEvents = 200
	var got atomic.Int64
	allArrived := make(chan struct{})
	var once sync.Once
	live, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "live-reader",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "test_flood" && got.Add(1) == floodEvents {
				once.Do(func() { close(allArrived) })
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close(ctx)

	pad := strings.Repeat("x", 16<<10)
	floodStart := time.Now()
	for i := range floodEvents {
		srv.mu.Lock()
		srv.broadcastAllLocked("test_flood", map[string]any{"n": i, "pad": pad})
		srv.mu.Unlock()
	}
	began := time.Now()
	if err := live.Call(ctx, "remotehost.status", nil, nil); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(began); elapsed > time.Second {
		t.Fatalf("a request took %s while another client stalled", elapsed)
	}
	select {
	case <-allArrived:
	case <-time.After(5 * time.Second):
		t.Fatalf("live client got %d of %d events while another client stalled", got.Load(), floodEvents)
	}
	if elapsed := time.Since(floodStart); elapsed > 5*time.Second {
		t.Fatalf("events took %s to reach the live client", elapsed)
	}

	// The stall was real: the server could not write the stalled stream out.
	srv.mu.Lock()
	cl := srv.clients["stalled-reader"]
	srv.mu.Unlock()
	if cl == nil {
		t.Fatal("stalled client is gone")
	}
	cl.out.mu.Lock()
	written, seq := cl.out.written, cl.out.seq
	cl.out.mu.Unlock()
	if written >= seq {
		t.Fatalf("stalled stream wrote everything (written %d, seq %d); the test did not stall it", written, seq)
	}
}

// Events sent while a client's stream is down arrive in order once it
// reopens, with no reset.
func TestSessionResumeLosesNoEvent(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	hc := unixHTTPClient(cfg.SocketPath)
	open := kongproto.EventsOpen{ClientID: "resume-reader"}

	first, status := openTestEvents(t, hc, "http://localhost", "", open)
	if status != http.StatusOK {
		t.Fatalf("open: %d", status)
	}
	first.drop()
	waitCond(t, 5*time.Second, "server to see the stream end", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		cl := srv.clients["resume-reader"]
		return cl != nil && cl.stream == nil
	})

	const sent = 5
	for i := range sent {
		srv.mu.Lock()
		srv.broadcastAllLocked("test_marker", map[string]int{"n": i})
		srv.mu.Unlock()
	}

	open.Epoch = first.welcome.Epoch
	open.Cursor = first.welcome.Seq
	again, status := openTestEvents(t, hc, "http://localhost", "", open)
	if status != http.StatusOK {
		t.Fatalf("reopen: %d", status)
	}
	if !again.welcome.Resumed {
		t.Fatalf("reopen did not resume: %+v", again.welcome)
	}
	var lastSeq uint64
	for want := 0; want < sent; {
		line, err := again.lines.ReadBytes('\n')
		if err != nil {
			t.Fatalf("stream ended after %d of %d events: %v", want, sent, err)
		}
		var frame kongproto.EventMessage
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatalf("bad frame %q: %v", line, err)
		}
		if frame.Type == kongproto.EventsFrameReset {
			t.Fatal("resume sent a reset")
		}
		if frame.Seq <= lastSeq {
			t.Fatalf("seq went from %d to %d", lastSeq, frame.Seq)
		}
		lastSeq = frame.Seq
		if frame.Payload.Type != "test_marker" {
			continue
		}
		var data struct {
			N int `json:"n"`
		}
		if err := json.Unmarshal(frame.Payload.Payload, &data); err != nil || data.N != want {
			t.Fatalf("event %d arrived as %s", want, frame.Payload.Payload)
		}
		want++
	}
}
