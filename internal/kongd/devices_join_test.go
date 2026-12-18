//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// A device joins with the 6-digit code another one shows: a wrong code fails,
// the right one puts each device in the other's list and lets either run
// commands on the other at once, and the code works only once.
func TestJoinWithACodeMakesBothYourDevices(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: "123456"}); err == nil {
		t.Fatal("joined a device that shows no code")
	}
	code, err := cliA.DevicesCode(ctx)
	if err != nil || !kongproto.ValidJoinCode(code.Code) {
		t.Fatalf("DevicesCode = %+v, %v", code, err)
	}
	wrong := "000000"
	if code.Code == wrong {
		wrong = "111111"
	}
	for i := 0; i < 4; i++ {
		if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: wrong}); err == nil {
			t.Fatalf("miss %d joined", i+1)
		}
	}
	if _, member := srvA.devicesList().member(cardB.DeviceKey()); member {
		t.Fatal("a wrong code added the device")
	}

	out, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: code.Code})
	if err != nil {
		t.Fatalf("join with the right code after four misses: %v", err)
	}
	if len(out.Devices) != 2 {
		t.Fatalf("B's list after joining = %+v, want A and B", out.Devices)
	}
	entry, member := srvA.devicesList().member(cardB.DeviceKey())
	if !member || entry.AddedVia != kongproto.DeviceAddedCode {
		t.Fatalf("A's entry for B = %+v member=%v, want added with a code", entry, member)
	}
	if _, member := srvB.devicesList().member(cardA.DeviceKey()); !member {
		t.Fatal("B's list does not hold A")
	}
	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: code.Code}); err == nil {
		t.Fatal("a code worked twice")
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

	// Five misses close a code, and a link of a cancelled code is dead.
	code2, err := cliA.DevicesCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrong = "000000"
	if code2.Code == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: wrong}); err == nil {
			t.Fatalf("miss %d joined", i+1)
		}
	}
	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Card: &cardA, Code: code2.Code}); err == nil {
		t.Fatal("the right code still worked after five misses")
	}
	code3, err := cliA.DevicesCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := cliA.DevicesCodeCancel(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: code3.Link}); err == nil {
		t.Fatal("the link of a cancelled code worked")
	}
}

// Removing a device reaches the device itself: it learns it was removed and
// refuses every device, and joining again with a new code brings it back.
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
		code, err := cliA.DevicesCode(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cliB.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: code.Link}); err != nil {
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

// The 6-digit code works only on the same network: six digits could be
// guessed across the internet. The link secret works on any road.
func TestJoinCodeOnlyOnTheSameNetwork(t *testing.T) {
	s := managementServer(t)
	stranger := testDeviceKey(0x77)
	for _, tc := range []struct {
		path string
		want int
	}{
		{"relay", http.StatusForbidden},
		{"direct", http.StatusForbidden},
		{"lan", http.StatusForbidden}, // allowed road, but no open code
		{"tailnet", http.StatusForbidden},
	} {
		h := s.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
			return s.linkPrincipal(kongproto.Principal{Transport: "link", Path: tc.path, RemoteAddr: "p2p://" + stranger}, stranger), nil
		})
		body, _ := json.Marshal(kongproto.DevicesJoinRequest{Code: "123456"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, kongproto.DevicesJoinPath, bytes.NewReader(body)))
		if w.Code != tc.want {
			t.Fatalf("code over %s: %d, want %d", tc.path, w.Code, tc.want)
		}
		var apiErr kongproto.APIError
		_ = json.Unmarshal(w.Body.Bytes(), &apiErr)
		sameNetworkOnly := apiErr.Message == "The 6-digit code works only on the same network. Scan the QR code or use the link instead."
		if sameNetworkOnly != (tc.path == "relay" || tc.path == "direct") {
			t.Fatalf("code over %s answered %q", tc.path, apiErr.Message)
		}
	}
}
