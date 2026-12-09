package kongd

import (
	"bufio"
	"net"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Sessions are closed while holding the manager lock, which the status check also
// takes under the server lock. A viewer whose connection has stopped accepting
// data must not hold either of them up.
func TestRemoteHostViewerCloseDoesNotWaitForADeadConnection(t *testing.T) {
	// Nothing reads the other end of the pipe, so every write blocks.
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()
	ws := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	env := newRemoteHostTestEnv(t, true)
	v := newRemoteHostViewer(env.mgr, "sess-stall", env.desktop(env.mgr, "dd_stall"), ws)

	start := time.Now()
	v.Close("expired")
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Close waited %s on a connection that is not reading", took)
	}
	select {
	case <-v.closed:
	default:
		t.Fatal("viewer was not marked closed")
	}
}
