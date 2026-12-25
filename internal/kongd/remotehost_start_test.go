//go:build !ios && !android

package kongd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A media stream that describes its own capture begins with one request. It
// takes the place of the session before it, also when that one was cut off and
// the host has not noticed yet.
func TestMediaStreamStartsItsOwnCapture(t *testing.T) {
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	makeTestDevices(t, srvA, srvB)
	env := newRemoteHostTestEnv(t, true)
	srvB.remoteHost = env.mgr

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sock := filepath.Join(dirA, "s.sock")
	cfg := daemonctl.Config{StateDir: dirA, SocketPath: sock, Endpoint: "unix://" + sock}
	local, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Endpoint: cfg.Endpoint})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close(context.Background()) })
	if _, err := local.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: "host:screen", Label: "Screen", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB,
	}}); err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, local, "host:screen")
	viewer, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Node: "host:screen", ClientLabel: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { viewer.Close(context.Background()) })

	sessions := func() []string {
		env.mgr.mu.Lock()
		defer env.mgr.mu.Unlock()
		var ids []string
		for id := range env.mgr.sessions {
			ids = append(ids, id)
		}
		return ids
	}
	start := func(target kongproto.RemoteHostTarget, replaces string) (*kongrpc.RemoteHostStream, error) {
		return viewer.StartHostStream(ctx, kongproto.RemoteHostCaptureOptions{
			Target: target, Mode: kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264, Replaces: replaces,
		})
	}
	theMain := kongproto.RemoteHostTarget{Kind: "display"}

	first, err := start(theMain, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if _, err := first.ReadFrame(ctx); err != nil {
		t.Fatalf("no picture: %v", err)
	}
	shown := first.Config()
	if shown.DisplayID != 1 {
		t.Fatalf("the stream does not say which display it shows: %+v", shown)
	}

	second, err := start(kongproto.RemoteHostTarget{Kind: "display", DisplayID: shown.DisplayID}, shown.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if _, err := second.ReadFrame(ctx); err != nil {
		t.Fatalf("no picture after taking over: %v", err)
	}
	id := second.Config().SessionID
	waitCond(t, 5*time.Second, "the replaced session to end", func() bool {
		ids := sessions()
		return len(ids) == 1 && ids[0] == id
	})

	if _, err := start(kongproto.RemoteHostTarget{Kind: "window"}, ""); err == nil {
		t.Fatal("a capture of no window began")
	} else if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeBadRequest {
		t.Fatalf("the host's own error did not come through: %v", err)
	}
}
