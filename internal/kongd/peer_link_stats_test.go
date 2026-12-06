//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type fakeTailnetLinkBackend struct {
	info map[string]tailnetPeerLinkInfo
}

func (f *fakeTailnetLinkBackend) Apply(context.Context, kongproto.ServerSettings) error { return nil }
func (f *fakeTailnetLinkBackend) Login(context.Context) (string, error)                 { return "", nil }
func (f *fakeTailnetLinkBackend) Logout(context.Context) error                          { return nil }
func (f *fakeTailnetLinkBackend) Rename(context.Context, string) error                  { return nil }
func (f *fakeTailnetLinkBackend) Close()                                                {}
func (f *fakeTailnetLinkBackend) Authorize(context.Context, string) (kongproto.Principal, error) {
	return kongproto.Principal{}, nil
}
func (f *fakeTailnetLinkBackend) DiscoverPeers(context.Context) ([]kongproto.DiscoveredHost, error) {
	return nil, nil
}
func (f *fakeTailnetLinkBackend) RefreshAddresses() error           { return nil }
func (f *fakeTailnetLinkBackend) RefreshStatusOnce(context.Context) {}
func (f *fakeTailnetLinkBackend) PeerLinkInfo(cands []string) tailnetPeerLinkInfo {
	for _, c := range cands {
		key := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c), "."))
		if key == "" {
			continue
		}
		if info, ok := f.info[key]; ok {
			return info
		}
	}
	return tailnetPeerLinkInfo{}
}

func TestCollectMeshLinksStatsRealDualLineAndRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)

	dialLocal := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if err != nil {
			t.Fatalf("connect local %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := dialLocal(dirA)
	cliB := dialLocal(dirB)

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Node A")
	if err != nil {
		t.Fatalf("mint B token: %v", err)
	}
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Node B")
	if err != nil {
		t.Fatalf("mint A token: %v", err)
	}
	tokApp, _, err := cliA.MintPairedClient(ctx, "iPhone Tester")
	if err != nil {
		t.Fatalf("mint app token: %v", err)
	}

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-a", Label: "Mac A", Endpoints: []string{tcpA}, Token: tokAforB},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}

	appCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:    tcpA,
		BearerToken: tokApp,
		ClientLabel: "iPhone 17",
		ClientKind:  "app",
	})
	if err != nil {
		t.Fatalf("connect remote app client: %v", err)
	}
	t.Cleanup(func() { appCli.Close(context.Background()) })

	var stats kongrpc.MeshLinksStatsOutput
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var out kongrpc.MeshLinksStatsOutput
		if _, err := cliA.Call(ctx, "mesh.links.stats", struct{}{}, &out); err == nil {
			var foundPeer, foundApp bool
			for _, p := range out.Peers {
				if p.ID == "host:node-b" && p.Outbound.Connected && p.Inbound.Connected &&
					p.Outbound.TxBytes > 0 && p.Outbound.RxBytes > 0 &&
					p.Inbound.TxBytes > 0 && p.Inbound.RxBytes > 0 {
					foundPeer = true
				}
				if strings.HasPrefix(p.ID, "client:") && p.Inbound.Connected && p.Inbound.RxBytes > 0 {
					foundApp = true
				}
			}
			if foundPeer && foundApp {
				stats = out
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(stats.Peers) < 2 {
		t.Fatalf("expected dual-line peer and remote app client in mesh.links.stats, got %+v", stats)
	}
}

func TestCollectMeshLinksStatsTailscaleAndClientDedup(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{})
	srv.transports.tailnet = &fakeTailnetLinkBackend{
		info: map[string]tailnetPeerLinkInfo{
			"tailnet://studio.ts.net:7633": {
				Found:  true,
				Direct: false,
				Relay:  "tok",
			},
			"100.64.0.12": {
				Found:      true,
				Direct:     true,
				DirectAddr: "198.51.100.42:41641",
			},
		},
	}

	c1A, c1B := net.Pipe()
	c2A, c2B := net.Pipe()
	t.Cleanup(func() {
		_ = c1A.Close()
		_ = c1B.Close()
		_ = c2A.Close()
		_ = c2B.Close()
	})
	ws1 := kongrpc.NewWSConn(c1A, bufio.NewReader(c1A), false, "", false, 1<<20, kongproto.Principal{Transport: "tsnet", TailnetNode: "studio.ts.net"})
	ws2 := kongrpc.NewWSConn(c2A, bufio.NewReader(c2A), false, "", false, 1<<20, kongproto.Principal{Transport: "tsnet", RemoteAddr: "100.64.0.12:5555"})

	// Send a small message to ensure WSConn counters are distinct.
	peerReaderDone := make(chan struct{})
	go func() {
		defer close(peerReaderDone)
		tmp := make([]byte, 128)
		_, _ = c1B.Read(tmp)
	}()
	_ = ws1.WriteText([]byte("hi"))
	<-peerReaderDone

	srv.mu.Lock()
	cl1 := &clientState{
		ID:   "c1",
		Info: &kongproto.ClientSelfInfo{Kind: "app", Label: "My iPhone", Platform: "ios", AppInstanceID: "inst-phone-1"},
	}
	cl1.ActiveConn = newControlConn(ws1, 1, kongproto.Principal{Transport: "tsnet", TailnetNode: "studio.ts.net", TailnetLogin: "u@example.com"}, cl1)
	cl2 := &clientState{
		ID:   "c2",
		Info: &kongproto.ClientSelfInfo{Kind: "app", Label: "My iPhone", Platform: "ios", AppInstanceID: "inst-phone-1"},
	}
	cl2.ActiveConn = newControlConn(ws2, 1, kongproto.Principal{Transport: "tsnet", RemoteAddr: "100.64.0.12:5555"}, cl2)
	srv.clients["c1"] = cl1
	srv.clients["c2"] = cl2
	srv.mu.Unlock()

	tsOut := srv.buildOutboundPeerLinkStats(&peerEntry{}, outboundPeerSnapshot{
		rec:         kongproto.HostRecord{ID: "rec-ts", Endpoints: []string{"tailnet://studio.ts.net:7633"}},
		online:      true,
		cli:         &kongrpc.Client{},
		activeRoute: meshconn.ChannelTailscale,
		activeEP:    "tailnet://studio.ts.net:7633",
	})
	if tsOut.PathKind != "relay" || tsOut.RelayNode != "tok" {
		t.Fatalf("expected Tailscale DERP relay classification, got %+v", tsOut)
	}

	out := srv.collectMeshLinksStats(context.Background())
	if len(out.Peers) != 1 {
		t.Fatalf("expected duplicate app_instance_id clients merged into 1 entry, got %d (%+v)", len(out.Peers), out.Peers)
	}
	if out.Peers[0].ID != "client:inst-phone-1" || out.Peers[0].Inbound.TxBytes == 0 {
		t.Fatalf("unexpected merged client entry: %+v", out.Peers[0])
	}
}

func TestApplyIrohAddrAndRelay(t *testing.T) {
	directDir := kongrpc.LinkDirectionStats{
		Connected:  true,
		Transport:  meshconn.ChannelP2P,
		PathKind:   "direct",
		RemoteAddr: "p2p://ac4095fd2b0c",
	}
	applyIrohAddrAndRelay(
		&directDir,
		"203.0.113.67:50425",
		"https://aps1-1.relay.n0.iroh.link./",
		"",
		"https://198.51.100.20:7842/",
	)
	if directDir.RemoteAddr != "203.0.113.67:50425" || directDir.RelayNode != "aps1-1.relay.n0.iroh.link" {
		t.Fatalf("unexpected direct Iroh metadata: %+v", directDir)
	}

	relayDir := kongrpc.LinkDirectionStats{
		Connected:  true,
		Transport:  meshconn.ChannelP2P,
		PathKind:   "relay",
		RemoteAddr: "p2p://ac4095fd2b0c",
	}
	applyIrohAddrAndRelay(
		&relayDir,
		"https://fra1-1.relay.n0.iroh.link./",
		"",
		"",
		"https://198.51.100.20:7842/",
	)
	if relayDir.RelayNode != "fra1-1.relay.n0.iroh.link" || relayDir.RemoteAddr != "p2p://ac4095fd2b0c" {
		t.Fatalf("unexpected relay Iroh metadata: %+v", relayDir)
	}
}
