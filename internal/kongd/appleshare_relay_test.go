//go:build !ios && !android

package kongd

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/appleshare"
)

// An app reaches another Mac's Screen Sharing relay through its own server:
// the relay stream crosses the device link and that Mac's Kong connects to
// its Screen Sharing.
func TestAppleShareRelayReachesTheOtherMacThroughTheServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})

	// Stands in for Screen Sharing on Mac B.
	screen, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	reached := make(chan struct{}, 1)
	go func() {
		conn, err := screen.Accept()
		if err != nil {
			return
		}
		reached <- struct{}{}
		_ = conn.Close()
	}()
	srvB.appleShareRelayPorts = appleshare.RelayPorts{Target: screen.Addr().String(), AudioPort: freeUDPPort(t), VideoPort: freeUDPPort(t)}

	unixClient := func(dir string, node string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
			Node:     node,
		})
		if err != nil {
			t.Fatalf("connect %s (node %q): %v", dir, node, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	tokBforA, _, err := unixClient(dirB, "").MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unixClient(dirA, "").CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Node B",
			Endpoints: []string{deviceEndpoint(cardB)},
			Card:      &cardB,
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server A did not link to Mac B in time")
		}
		time.Sleep(40 * time.Millisecond)
	}

	relay, err := unixClient(dirA, "host:node-b").OpenAppleShareRelay(ctx)
	if err != nil {
		t.Fatalf("open relay to Mac B through server A: %v", err)
	}
	defer relay.Close()
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("Mac B's Kong never connected to its Screen Sharing")
	}
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	return pc.LocalAddr().(*net.UDPAddr).Port
}
