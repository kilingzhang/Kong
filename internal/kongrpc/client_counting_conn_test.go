package kongrpc

import (
	"io"
	"net"
	"testing"
)

// TestCountingNetConnPreservesCloseWrite guards the streaming half-close
// contract: wrapping a transport conn for byte counters must not turn a
// CloseWrite into a full Close, or tunnels (port forwarding, terminals,
// remote host streams) lose the peer's reply after the local side finishes
// sending.
func TestCountingNetConnPreservesCloseWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	type acceptResult struct {
		conn net.Conn
		err  error
	}
	accepted := make(chan acceptResult, 1)
	go func() {
		conn, aErr := ln.Accept()
		accepted <- acceptResult{conn: conn, err: aErr}
	}()

	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer dialed.Close()

	res := <-accepted
	if res.err != nil {
		t.Fatalf("accept: %v", res.err)
	}
	peer := res.conn
	defer peer.Close()

	wrapped := (&Client{}).wrapCountingConn(peer)
	if _, err := wrapped.Write([]byte("request")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	cw, ok := wrapped.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("countingNetConn does not expose CloseWrite")
	}
	if err := cw.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}

	// The peer must see the request followed by EOF while its own send
	// direction remains open for the reply.
	got, err := io.ReadAll(dialed)
	if err != nil {
		t.Fatalf("read after half-close: %v", err)
	}
	if string(got) != "request" {
		t.Fatalf("peer read %q, want %q", got, "request")
	}
	if _, err := dialed.Write([]byte("reply")); err != nil {
		t.Fatalf("write reply: %v", err)
	}

	buf := make([]byte, len("reply"))
	if _, err := io.ReadFull(wrapped, buf); err != nil {
		t.Fatalf("read reply through wrapped conn: %v", err)
	}
	if string(buf) != "reply" {
		t.Fatalf("wrapped read %q, want %q", buf, "reply")
	}
}
