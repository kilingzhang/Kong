//go:build !ios && !android

package kongd

import (
	"context"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}

// hostRecordFor returns the ID of srv's host record for the device with
// hostID, or "".
func hostRecordFor(srv *Server, hostID string) string {
	listed, err := srv.transports.hosts.list()
	if err != nil {
		return ""
	}
	for _, rec := range listed.Hosts {
		if rec.HostID == hostID {
			return rec.ID
		}
	}
	return ""
}

// A device joins with the link another one made: it puts each device in the
// other's list and lets either run commands on the other at once. A link
// works once, and a cancelled link is dead.
func TestJoinWithALinkMakesBothYourDevices(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	link, err := cliA.DevicesLink(ctx)
	if err != nil {
		t.Fatalf("DevicesLink = %+v, %v", link, err)
	}
	out, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: link.Link})
	if err != nil {
		t.Fatalf("join with the link: %v", err)
	}
	if len(out.Devices) != 2 {
		t.Fatalf("B's list after joining = %+v, want A and B", out.Devices)
	}
	entry, member := srvA.devicesList().member(cardB.DeviceKey())
	if !member || entry.AddedVia != kongproto.DeviceAddedLink {
		t.Fatalf("A's entry for B = %+v member=%v, want added with a link", entry, member)
	}
	// Each records the other as the person chose it, everywhere.
	if e, member := srvB.devicesList().member(cardA.DeviceKey()); !member || e.AddedVia != kongproto.DeviceAddedLink {
		t.Fatalf("B's entry for A = %+v member=%v, want added with a link", e, member)
	}
	waitFor(t, 10*time.Second, "A learns how B recorded it", func() bool {
		e, _ := srvA.devicesList().member(cardA.DeviceKey())
		return e.AddedVia == kongproto.DeviceAddedLink
	})
	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: link.Link}); err == nil {
		t.Fatal("a link worked twice")
	}

	// The case the whole change is for: one of your devices runs a command
	// on another with nothing else to switch on.
	recA := hostRecordFor(srvB, cardA.HostID)
	if recA == "" {
		t.Fatal("B has no record to reach A by")
	}
	var peer *kongrpc.Client
	waitFor(t, 15*time.Second, "B reaches A", func() bool {
		var ok bool
		peer, ok = srvB.transports.peerHub.PeerClient(recA)
		return ok
	})
	var run kongproto.RemoteExecOutput
	if err := peer.Call(ctx, remoteExecMethod, remoteExecCommandArgs("echo joined"), &run); err != nil || run.Stdout != "joined\n" {
		t.Fatalf("B runs a command on A: %+v, %v", run, err)
	}

	link2, err := cliA.DevicesLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := cliA.DevicesLinkCancel(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: link2.Link}); err == nil {
		t.Fatal("a cancelled link worked")
	}
}

// Removing a device reaches the device itself: it learns it was removed and
// refuses every device, and joining again with a new link brings it back.
func TestRemovedDeviceLearnsItAndCanJoinAgain(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	join := func() {
		t.Helper()
		link, err := cliA.DevicesLink(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: link.Link}); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	join()
	recA := hostRecordFor(srvB, cardA.HostID)
	waitFor(t, 15*time.Second, "B reaches A", func() bool {
		_, ok := srvB.transports.peerHub.PeerClient(recA)
		return ok
	})

	if _, err := cliA.DevicesRemove(ctx, cardB.DeviceKey()); err != nil {
		t.Fatalf("remove B: %v", err)
	}
	waitFor(t, 15*time.Second, "B learns it was removed", func() bool {
		_, self := srvB.devicesList().member(cardB.DeviceKey())
		return !self
	})
	if _, member := srvB.devicesList().member(cardA.DeviceKey()); member {
		t.Fatal("a removed device still takes A as one of its devices")
	}
	if _, member := srvA.devicesList().member(cardB.DeviceKey()); member {
		t.Fatal("A still holds the device it removed")
	}

	// A closes B's link once B has had time to hear of its removal
	// (removedNoticeWait). A join sent before then can lose its connection
	// when that link closes; a person sends it again.
	time.Sleep(removedNoticeWait + time.Second)
	join()
	waitFor(t, 15*time.Second, "B is back in the devices", func() bool {
		_, self := srvB.devicesList().member(cardB.DeviceKey())
		_, onA := srvA.devicesList().member(cardB.DeviceKey())
		return self && onA
	})
	waitFor(t, 15*time.Second, "B reaches A again", func() bool {
		_, ok := srvB.transports.peerHub.PeerClient(recA)
		return ok
	})
}

// A link made for a computer reached over SSH works once, for that
// computer's key alone, and leaves the link the user shows open.
func TestSSHLinkWorksOnlyForItsComputer(t *testing.T) {
	m := newDevicesModule(nil)
	keyA, keyB := testDeviceKey(1), testDeviceKey(2)
	userSecret, _, err := m.openLink()
	if err != nil {
		t.Fatal(err)
	}
	sshSecret, err := m.openSSHLink(keyA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.redeem(sshSecret, keyB); err == nil {
		t.Fatal("another device used the SSH link")
	}
	if via, err := m.redeem(sshSecret, keyA); err != nil || via != kongproto.DeviceAddedSSH {
		t.Fatalf("SSH link: %q, %v", via, err)
	}
	if _, err := m.redeem(sshSecret, keyA); err == nil {
		t.Fatal("the SSH link worked twice")
	}
	if via, err := m.redeem(userSecret, keyB); err != nil || via != kongproto.DeviceAddedLink {
		t.Fatalf("user link after the SSH join: %q, %v", via, err)
	}
	clock := time.Now()
	m.now = func() time.Time { return clock }
	late, _ := m.openSSHLink(keyA)
	clock = clock.Add(sshJoinTTL + time.Second)
	if _, err := m.redeem(late, keyA); err == nil {
		t.Fatal("an SSH link worked after it ran out")
	}
}

// A computer reached over SSH joins the user's devices when it first
// connects: the cards travel both ways, it is added "over SSH", and one
// that cannot dial back is added all the same. A removed one stays removed.
func TestSSHComputerJoinsWhenItFirstConnects(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	srvC, dirC, cardC := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// A reaches B and C over SSH as their local user, which is what a
	// session over the SSH road is on their side.
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)
	cliC, _ := waitConnectLocal(t, ctx, dirC, srvC.cfg.Endpoint)
	defer cliC.Close(ctx)
	_ = dirA

	srvA.joinOverSSH(ctx, cliB, cardB, "B")
	if e, ok := srvA.devicesList().member(cardB.DeviceKey()); !ok || e.AddedVia != kongproto.DeviceAddedSSH {
		t.Fatalf("A's entry for B: %+v %v", e, ok)
	}
	if e, ok := srvB.devicesList().member(cardA.DeviceKey()); !ok || e.AddedVia != kongproto.DeviceAddedSSH {
		t.Fatalf("B's entry for A: %+v %v", e, ok)
	}
	if hostRecordFor(srvB, cardA.HostID) == "" {
		t.Fatal("B kept no card of A")
	}

	// C cannot dial A back (the call fails at once); A adds it anyway.
	gone, stop := context.WithCancel(ctx)
	stop()
	srvA.joinOverSSH(gone, cliC, cardC, "C")
	if e, ok := srvA.devicesList().member(cardC.DeviceKey()); !ok || e.AddedVia != kongproto.DeviceAddedSSH {
		t.Fatalf("A's entry for C after a failed join: %+v %v", e, ok)
	}

	// Removing B on A is not undone when B connects over SSH again.
	if _, err := srvA.devicesList().remove(cardB.DeviceKey()); err != nil {
		t.Fatal(err)
	}
	srvA.joinOverSSH(ctx, cliB, cardB, "B")
	if srvA.devicesList().listed(cardB.DeviceKey()) {
		t.Fatal("B came back after it was removed")
	}
}

// A device that joined one of your devices is reachable from the others
// too: the list sync carries the cards of the computers in the list, so B,
// which never talked to C, keeps a record for it and runs a command on it
// (docs/specs/devices.md 2.2 and section 8).
func TestDeviceThatJoinedElsewhereIsReachableFromEveryDevice(t *testing.T) {
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvC, dirC, cardC := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)
	cliC, _ := waitConnectLocal(t, ctx, dirC, srvC.cfg.Endpoint)
	defer cliC.Close(ctx)

	joinA := func(cli *kongrpc.Client) {
		t.Helper()
		link, err := cliA.DevicesLink(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cli.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: link.Link}); err != nil {
			t.Fatalf("join A: %v", err)
		}
	}
	joinA(cliB)
	joinA(cliC)

	var recC string
	waitFor(t, 5*time.Second, "B keeps a record for C", func() bool {
		if _, member := srvB.devicesList().member(cardC.DeviceKey()); !member {
			return false
		}
		recC = hostRecordFor(srvB, cardC.HostID)
		return recC != ""
	})
	var peer *kongrpc.Client
	waitFor(t, 15*time.Second, "B reaches C", func() bool {
		var ok bool
		peer, ok = srvB.transports.peerHub.PeerClient(recC)
		return ok
	})
	var run kongproto.RemoteExecOutput
	if err := peer.Call(ctx, remoteExecMethod, remoteExecCommandArgs("echo reached"), &run); err != nil || run.Stdout != "reached\n" {
		t.Fatalf("B runs a command on C: %+v, %v", run, err)
	}
}
