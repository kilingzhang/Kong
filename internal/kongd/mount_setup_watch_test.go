//go:build darwin && !ios

package kongd

import (
	"context"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/wsfsmount"
)

// TestOthersLearnWhenFileAccessComesOn: the person switches file access on in
// the system's settings, and the other computers see it without asking again.
func TestOthersLearnWhenFileAccessComesOn(t *testing.T) {
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "off")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	cliA, cliB := dialLocalControl(t, ctx, dirA), dialLocalControl(t, ctx, dirB)
	linkTestServers(t, ctx, srvA, srvB, cliA, cliB, cardA, cardB)
	mount := func() string {
		p, ok := roomComputers{srvA}.peer(cardB.HostID)
		if !ok || !p.online {
			return ""
		}
		return p.mount
	}
	eventually(t, "A to see B's file access as it is", func() bool {
		m := mount()
		return m != "" && m != kongproto.AttachedWorkspaceStatusReady
	})

	ready := func() bool { ok, _ := wsfsmount.NewMounter(srvB.cfg.StateDir).CheckAvailable(); return ok }
	srvB.transports.mountSetup.start(srvB, ready, 20*time.Millisecond, 30*time.Second)
	time.Sleep(100 * time.Millisecond)
	if mount() == kongproto.AttachedWorkspaceStatusReady {
		t.Fatal("A sees file access before it is on")
	}
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "on")
	eventually(t, "A to learn that file access is on", func() bool { return mount() == kongproto.AttachedWorkspaceStatusReady })
}
