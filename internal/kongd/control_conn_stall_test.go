package kongd

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Events are broadcast while holding the server lock, so dropping a client that
// has fallen behind must not wait for that client to accept the goodbye.
func TestDroppingAStalledClientDoesNotHoldUpTheBroadcast(t *testing.T) {
	// Nothing reads the other end of the pipe, so every write blocks.
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()
	ws := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, "", false, 1<<20, kongproto.Principal{})
	cc := newControlConn(ws, 0, kongproto.Principal{}, nil)
	cc.backlogBytes = kongproto.MaxEventBacklog

	start := time.Now()
	cc.enqueueEvent("hosts_changed", json.RawMessage(`{}`))
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("broadcast waited %s on a client that is not reading", took)
	}
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if !cc.closed {
		t.Fatal("the stalled client was not dropped")
	}
}
