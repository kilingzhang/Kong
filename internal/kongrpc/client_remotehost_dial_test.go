package kongrpc_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testrpc"
)

// Hosts up to 0.2.69-beta.6 want a ticket for every media stream and know
// nothing of a stream that starts its own capture.
func TestHostStreamOfAnOlderHost(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	note := func(call string) {
		mu.Lock()
		calls = append(calls, call)
		mu.Unlock()
	}
	srv := httptest.NewServer(&testrpc.Server{
		Features: []string{kongproto.FeatureRemoteHostV1},
		Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
			note(req.Method)
			return kongproto.RemoteHostStartResult{SessionID: "rhs_1", Ticket: "ticket"}, nil
		},
		Other: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("session_id") != "rhs_1" || q.Get("ticket") != "ticket" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(kongproto.NewAPIError(kongproto.ErrCodeInvalidTicket, http.StatusForbidden, "The media ticket is invalid or expired."))
				return
			}
			note("stream")
			ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{AllowedSubprotocols: []string{kongproto.RemoteHostProtocol}})
			if err != nil {
				return
			}
			defer ws.ForceClose()
			_ = ws.WriteText([]byte(`{"type":"stream.config","session_id":"rhs_1","codec":"hevc","fps":60}`))
			_, _, _ = ws.ReadMessage()
		}),
	})
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint: "ws://" + addr,
		CustomDial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	expect := func(what string, stream *kongrpc.RemoteHostStream, err error, want ...string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		defer stream.Close()
		if cfg := stream.Config(); cfg.SessionID != "rhs_1" || cfg.FPS != 60 {
			t.Fatalf("%s: the stream is not described: %+v", what, cfg)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(calls, want) {
			t.Fatalf("%s: calls %v, want %v", what, calls, want)
		}
		calls = nil
	}
	stream, err := cli.StartHostStream(ctx, kongproto.RemoteHostCaptureOptions{Replaces: "rhs_0"})
	expect("start", stream, err, "remotehost.capture.stop", "remotehost.capture.start", "stream")
}
