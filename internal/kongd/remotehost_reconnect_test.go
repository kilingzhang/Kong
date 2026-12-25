//go:build !ios && !android

package kongd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A viewer whose stream breaks with the link asks for it again at once, while the
// link is still being made anew. The pictures of the new stream go as datagrams
// all the same: on the stream itself nothing would keep them from piling up.
func TestScreenComesBackWithDatagramsWhileTheLinkIsMade(t *testing.T) {
	faults, err := irohp2p.NewFaults()
	if err != nil {
		t.Fatal(err)
	}
	// Long enough a road that a new link takes a while.
	if err := faults.Set([]irohp2p.FaultRule{{Road: "direct", DelayMs: 40}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = faults.Set(nil) })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	makeTestDevices(t, srvA, srvB)
	srvB.remoteHost = newRemoteHostTestEnv(t, true).mgr

	sock := filepath.Join(dirA, "s.sock")
	cfgA := daemonctl.Config{StateDir: dirA, SocketPath: sock, Endpoint: "unix://" + sock}
	app, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfgA, Endpoint: cfgA.Endpoint})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	if _, err := app.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: "host:screen", Label: "Screen", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB,
	}}); err != nil {
		t.Fatal(err)
	}
	link := srvA.transports.links.Link(cardB.DeviceKey())
	for what, opts := range map[string]kongrpc.ClientOptions{
		"an app, through its own server": {Config: cfgA, Node: "host:screen", ClientLabel: "viewer"},
		"a phone, by itself":             {Endpoint: deviceEndpoint(cardB), Link: link, ClientLabel: "phone"},
	} {
		waitForMeshNodeOnline(t, ctx, app, "host:screen")
		viewer, err := kongrpc.ConnectControl(ctx, opts)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		defer viewer.Close(context.Background())
		shown := kongproto.RemoteHostCaptureOptions{
			Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}, Mode: kongproto.RemoteHostCaptureLive,
			Codec: kongproto.RemoteHostCodecHEVC, FPS: 60, Preset: "high",
		}
		for i := range 4 {
			if i > 0 {
				_ = link.Close()
			}
			stream, err := viewer.StartHostStream(ctx, shown)
			for err != nil && ctx.Err() == nil {
				// The server had already noticed that the computer is away.
				time.Sleep(20 * time.Millisecond)
				stream, err = viewer.StartHostStream(ctx, shown)
			}
			if err != nil {
				t.Fatalf("%s, try %d: %v", what, i, err)
			}
			if got := stream.Config().Transport; got != "iroh_rtp" {
				t.Fatalf("%s, try %d: the pictures go as %q", what, i, got)
			}
			shown.Replaces = stream.Config().SessionID
			_ = stream.Close()
		}
	}
}
