package kongrpc

import (
	"bytes"
	"context"
	"errors"
	"kong/internal/kongproto"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func upgradeWebSocket(w http.ResponseWriter, r *http.Request, allowedSubprotocols []string, principal kongproto.Principal) (*WSConn, error) {
	return UpgradeWebSocketWithOptions(w, r, WsUpgradeOptions{
		AllowedSubprotocols: allowedSubprotocols,
		Principal:           principal,
	})
}

func dialWebSocket(ctx context.Context, dialFn func(ctx context.Context) (net.Conn, error), reqPath string, subprotocol string) (*WSConn, error) {
	return DialWebSocketWithOptions(ctx, dialFn, reqPath, WsDialOptions{Subprotocol: subprotocol})
}

func TestWSPooledInflateDeflateRoundTripAndMaxBytes(t *testing.T) {
	srvConnCh := make(chan *WSConn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgradeWebSocket(w, r, nil, kongproto.Principal{Kind: "internal"})
		if err != nil {
			t.Errorf("upgradeWebSocket: %v", err)
			return
		}
		srvConnCh <- ws
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	cliWS, err := dialWebSocket(context.Background(), func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}, "/", "")
	if err != nil {
		t.Fatalf("dialWebSocket: %v", err)
	}
	defer cliWS.ForceClose()
	srvWS := <-srvConnCh
	defer srvWS.ForceClose()

	for i := 0; i < 6; i++ {
		msg := bytes.Repeat([]byte("frame-"+string(rune('A'+i))+"-"), 128)
		if err := cliWS.WriteText(msg); err != nil {
			t.Fatalf("WriteText %d: %v", i, err)
		}
		op, got, err := srvWS.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage %d: %v", i, err)
		}
		if op != WsOpText || !bytes.Equal(got, msg) {
			t.Fatalf("roundtrip mismatch at %d: len=%d want=%d", i, len(got), len(msg))
		}
	}

	// Oversized inflated frame must trigger errWSFrameTooLarge cleanly.
	srvWS.maxBytes = 64
	if _, err := srvWS.inflatePayload(func() []byte {
		comp, ok := deflatePayload(bytes.Repeat([]byte("abcdef123456"), 32))
		if !ok {
			t.Fatal("expected compressible payload")
		}
		return comp
	}()); !errors.Is(err, ErrWSFrameTooLarge) {
		t.Fatalf("expected errWSFrameTooLarge, got %v", err)
	}
}
