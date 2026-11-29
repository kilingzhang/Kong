//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/agentproto"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"

	"github.com/egoist/mygo/native"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type poolTestIrohConn struct {
	remoteID   string
	closed     atomic.Bool
	closeCh    chan struct{}
	closeOnce  sync.Once
	openCalls  atomic.Int32
	lastPrio   atomic.Int32
	acceptCh   chan irohp2p.BiStream
	onOpenHook func()
}

func newPoolTestIrohConn(remoteID string) *poolTestIrohConn {
	return &poolTestIrohConn{
		remoteID: remoteID,
		closeCh:  make(chan struct{}),
		acceptCh: make(chan irohp2p.BiStream, 4),
	}
}

func (c *poolTestIrohConn) Info() (irohp2p.ConnInfo, error) {
	return irohp2p.ConnInfo{RemoteID: c.remoteID, PathKind: "direct", RTTMs: 2}, nil
}

func (c *poolTestIrohConn) Stats() (irohp2p.ConnStats, error) {
	return irohp2p.ConnStats{PathKind: "direct", RTTMs: 2}, nil
}

func (c *poolTestIrohConn) OpenStream(context.Context) (irohp2p.BiStream, error) {
	if c.closed.Load() {
		return nil, native.ErrClosed
	}
	c.openCalls.Add(1)
	if c.onOpenHook != nil {
		c.onOpenHook()
	}
	return &poolTestBiStream{parent: c}, nil
}

func (c *poolTestIrohConn) AcceptStream(ctx context.Context) (irohp2p.BiStream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closeCh:
		return nil, native.ErrClosed
	case st := <-c.acceptCh:
		return st, nil
	}
}

func (c *poolTestIrohConn) SendDatagram([]byte) error { return nil }
func (c *poolTestIrohConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closeCh:
		return nil, native.ErrClosed
	}
}
func (c *poolTestIrohConn) MaxDatagramSize() (int, error) { return 0, nil }
func (c *poolTestIrohConn) Close() error {
	c.closed.Store(true)
	c.closeOnce.Do(func() { close(c.closeCh) })
	return nil
}

type poolTestBiStream struct {
	fakeAcceptBiStream
	parent *poolTestIrohConn
}

func (s *poolTestBiStream) SetPriority(priority int) error {
	if s.parent != nil {
		s.parent.lastPrio.Store(int32(priority))
	}
	return nil
}

type poolTestEndpoint struct {
	connectCalls atomic.Int32
	connectFn    func(ctx context.Context, peer irohp2p.PeerAddr, alpn string) (irohp2p.Conn, error)
}

func (e *poolTestEndpoint) Start(context.Context, irohp2p.EndpointConfig) (irohp2p.EndpointInfo, error) {
	return irohp2p.EndpointInfo{}, nil
}
func (e *poolTestEndpoint) Info() (irohp2p.EndpointInfo, error) { return irohp2p.EndpointInfo{}, nil }
func (e *poolTestEndpoint) WaitOnline(context.Context) (irohp2p.EndpointInfo, error) {
	return irohp2p.EndpointInfo{}, nil
}
func (e *poolTestEndpoint) Accept(context.Context) (irohp2p.Conn, error) {
	return nil, native.ErrClosed
}
func (e *poolTestEndpoint) Connect(ctx context.Context, peer irohp2p.PeerAddr, alpn string) (irohp2p.Conn, error) {
	e.connectCalls.Add(1)
	if e.connectFn != nil {
		return e.connectFn(ctx, peer, alpn)
	}
	return newPoolTestIrohConn(peer.EndpointID), nil
}
func (e *poolTestEndpoint) AddPeerAddr(irohp2p.PeerAddr) error { return nil }
func (e *poolTestEndpoint) NetworkChanged() error              { return nil }
func (e *poolTestEndpoint) Close() error                       { return nil }

func TestIrohConnPoolReuseAndHandleLifecyclePreservesInboundStreams(t *testing.T) {
	localID := strings.Repeat("1", 64)
	remoteID := strings.Repeat("9", 64)
	pool := newIrohConnPool(localID)
	pool.idleGrace = 40 * time.Millisecond
	defer pool.CloseAll()

	streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
	defer streamLn.Close()

	raw := newPoolTestIrohConn(remoteID)
	entry := pool.TrackInbound(raw, remoteID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go pool.serveEntry(ctx, entry, streamLn, nil)

	// Push one inbound stream and promote the connection (simulating authenticated mesh_peer hello).
	raw.acceptCh <- &poolTestBiStream{parent: raw}
	inboundConn, err := streamLn.Accept()
	if err != nil {
		t.Fatalf("streamLn.Accept: %v", err)
	}
	if !pool.PromoteInbound(entry) {
		t.Fatalf("expected PromoteInbound to succeed")
	}

	// Outbound DialOrReuse MUST reuse the promoted inbound connection with 0 ep.Connect calls.
	ep := &poolTestEndpoint{}
	res, err := pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: remoteID})
	if err != nil {
		t.Fatalf("DialOrReuse: %v", err)
	}
	if !res.Bidirectional {
		t.Fatalf("expected Bidirectional=true on pooled dial result")
	}
	if got := ep.connectCalls.Load(); got != 0 {
		t.Fatalf("expected 0 ep.Connect calls when reusing promoted inbound conn, got %d", got)
	}

	// Closing the outbound Client handle must NOT tear down raw while the inbound stream is active.
	_ = res.IrohConn.Close()
	time.Sleep(80 * time.Millisecond)
	if raw.closed.Load() {
		t.Fatalf("closing outbound handle unexpectedly closed shared conn while inbound stream was active")
	}

	// Once the last inbound stream also closes, the idle grace timer must release raw cleanly.
	_ = inboundConn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !raw.closed.Load() {
		time.Sleep(15 * time.Millisecond)
	}
	if !raw.closed.Load() {
		t.Fatalf("expected shared conn to close after idle grace when both outbound refs and inbound streams hit 0")
	}
}

func TestIrohConnPoolGlareResolutionAndStaleReplacement(t *testing.T) {
	idLow := strings.Repeat("2", 64)
	idHigh := strings.Repeat("e", 64)

	t.Run("low-id keeps outbound and closes losing inbound", func(t *testing.T) {
		pool := newIrohConnPool(idLow)
		defer pool.CloseAll()
		streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
		defer streamLn.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		outRaw := newPoolTestIrohConn(idHigh)
		ep := &poolTestEndpoint{
			connectFn: func(context.Context, irohp2p.PeerAddr, string) (irohp2p.Conn, error) {
				return outRaw, nil
			},
		}
		if _, err := pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: idHigh}); err != nil {
			t.Fatalf("DialOrReuse: %v", err)
		}

		inRaw := newPoolTestIrohConn(idHigh)
		inEntry := pool.TrackInbound(inRaw, idHigh)
		if pool.PromoteInbound(inEntry) {
			t.Fatalf("expected low-id node to reject losing inbound during glare")
		}
		if !inRaw.closed.Load() {
			t.Fatalf("expected losing inbound conn to be closed")
		}
		if outRaw.closed.Load() {
			t.Fatalf("expected winning outbound conn to remain open")
		}
	})

	t.Run("high-id promotes winning inbound and closes losing outbound", func(t *testing.T) {
		pool := newIrohConnPool(idHigh)
		defer pool.CloseAll()
		streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
		defer streamLn.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		outRaw := newPoolTestIrohConn(idLow)
		ep := &poolTestEndpoint{
			connectFn: func(context.Context, irohp2p.PeerAddr, string) (irohp2p.Conn, error) {
				return outRaw, nil
			},
		}
		if _, err := pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: idLow}); err != nil {
			t.Fatalf("DialOrReuse: %v", err)
		}

		inRaw := newPoolTestIrohConn(idLow)
		inEntry := pool.TrackInbound(inRaw, idLow)
		if !pool.PromoteInbound(inEntry) {
			t.Fatalf("expected high-id node to promote winning inbound during glare")
		}
		if !outRaw.closed.Load() {
			t.Fatalf("expected losing outbound conn to be closed on high-id node")
		}
		if inRaw.closed.Load() {
			t.Fatalf("expected winning inbound conn to stay open")
		}
	})

	t.Run("fresh opposite-direction conn replaces stale entry beyond glare window", func(t *testing.T) {
		pool := newIrohConnPool(idLow)
		pool.glareWindow = 20 * time.Millisecond
		defer pool.CloseAll()
		streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
		defer streamLn.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		outRaw := newPoolTestIrohConn(idHigh)
		ep := &poolTestEndpoint{
			connectFn: func(context.Context, irohp2p.PeerAddr, string) (irohp2p.Conn, error) {
				return outRaw, nil
			},
		}
		if _, err := pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: idHigh}); err != nil {
			t.Fatalf("DialOrReuse: %v", err)
		}
		time.Sleep(35 * time.Millisecond)

		inRaw := newPoolTestIrohConn(idHigh)
		inEntry := pool.TrackInbound(inRaw, idHigh)
		if !pool.PromoteInbound(inEntry) {
			t.Fatalf("expected fresh inbound conn beyond glare window to replace stale outbound conn")
		}
		if !outRaw.closed.Load() {
			t.Fatalf("expected stale outbound conn to be closed after replacement")
		}
		if inRaw.closed.Load() {
			t.Fatalf("expected fresh inbound conn to stay open")
		}
	})
}

func TestIrohConnPoolSingleflightsConcurrentOutboundDials(t *testing.T) {
	localID := strings.Repeat("3", 64)
	remoteID := strings.Repeat("c", 64)
	pool := newIrohConnPool(localID)
	defer pool.CloseAll()

	streamLn := newStreamListener(&net.UDPAddr{IP: net.IPv4zero, Port: 0})
	defer streamLn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	release := make(chan struct{})
	ep := &poolTestEndpoint{
		connectFn: func(dCtx context.Context, peer irohp2p.PeerAddr, _ string) (irohp2p.Conn, error) {
			close(started)
			select {
			case <-release:
				return newPoolTestIrohConn(peer.EndpointID), nil
			case <-dCtx.Done():
				return nil, dCtx.Err()
			}
		},
	}

	var wg sync.WaitGroup
	results := make([]meshconn.P2PDialResult, 2)
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		results[0], errs[0] = pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: remoteID})
	}()
	<-started
	go func() {
		defer wg.Done()
		results[1], errs[1] = pool.DialOrReuse(ctx, ep, ctx, streamLn, meshconn.IrohDialOptions{EndpointID: remoteID})
	}()
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	for i := range results {
		if errs[i] != nil {
			t.Fatalf("dial %d error: %v", i, errs[i])
		}
		_ = results[i].IrohConn.Close()
	}
	if got := ep.connectCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight ep.Connect=1, got %d", got)
	}
}

func TestIrohP2PBidirectionalSingleConnectionBetweenPeerHubs(t *testing.T) {
	probeEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Skipf("irohp2p unavailable on this host: %v", err)
	}
	_ = probeEP.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	startP2PServer := func(label string) (*Server, *kongrpc.Client, string, []string) {
		dir := t.TempDir()
		srv, err := NewServer(daemonctl.Config{
			StateDir:                dir,
			IrohP2PEnabled:          true,
			IrohDisableDefaultRelay: true,
			IrohDisableDiscovery:    true,
		}, nil)
		if err != nil {
			t.Fatalf("NewServer(%s): %v", label, err)
		}
		runCtx, cancelRun := context.WithCancel(context.Background())
		doneCh := make(chan error, 1)
		go func() { doneCh <- srv.Run(runCtx) }()
		t.Cleanup(func() {
			cancelRun()
			<-doneCh
		})

		var cli *kongrpc.Client
		var boot kongrpc.BootstrapOutput
		for i := 0; i < 60; i++ {
			cli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{
				Config: daemonctl.Config{StateDir: dir},
			})
			if err == nil {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("local connect(%s): %v", label, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })

		irohID := boot.ServerStatus.Network.IrohEndpointID
		if !kongproto.IsIrohEndpointID(irohID) {
			t.Fatalf("server %s missing IrohEndpointID: %q", label, irohID)
		}
		addrs := localTestIrohDirectAddrs(srv.transports.p2p.IrohInfo().DirectAddrs)
		if len(addrs) == 0 {
			t.Fatalf("server %s has no local direct addrs", label)
		}
		return srv, cli, irohID, addrs
	}

	srvA, cliA, irohA, addrsA := startP2PServer("A")
	srvB, cliB, irohB, addrsB := startP2PServer("B")

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Server B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	tokAppForB, _, err := cliB.MintPairedClient(ctx, "Remote Desktop App A")
	if err != nil {
		t.Fatalf("mint app token on B: %v", err)
	}

	poolConnCounts := func(srv *Server) (allCount, byPeerCount int) {
		srv.transports.p2p.mu.Lock()
		pool := srv.transports.p2p.irohPool
		srv.transports.p2p.mu.Unlock()
		if pool == nil {
			return 0, 0
		}
		pool.mu.Lock()
		defer pool.mu.Unlock()
		return len(pool.all), len(pool.byPeer)
	}

	// 1. Add B on A -> A dials B over P2P.
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:              "host:node-b",
			HostID:          srvB.hostID,
			Label:           "Node B",
			Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(irohB)},
			IrohDirectAddrs: addrsB,
			Token:           tokBforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// Wait briefly for B to finish promoting A's inbound connection.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, byPeerB := poolConnCounts(srvB); byPeerB == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if allB, byPeerB := poolConnCounts(srvB); allB != 1 || byPeerB != 1 {
		t.Fatalf("expected B to promote A's inbound conn (all=1, byPeer=1), got all=%d byPeer=%d", allB, byPeerB)
	}

	// 2. Add A on B -> B MUST reuse A's existing QUIC connection (total 1 conn on both A and B!).
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:              "host:node-a",
			HostID:          srvA.hostID,
			Label:           "Node A",
			Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(irohA)},
			IrohDirectAddrs: addrsA,
			Token:           tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:node-a")

	allA, byPeerA := poolConnCounts(srvA)
	allB, byPeerB := poolConnCounts(srvB)
	if allA != 1 || byPeerA != 1 || allB != 1 || byPeerB != 1 {
		t.Fatalf("expected single bidirectional QUIC conn on both servers, got A(all=%d,byPeer=%d) B(all=%d,byPeer=%d)",
			allA, byPeerA, allB, byPeerB)
	}

	// 3. Verify bidirectional RPCs work over the single shared QUIC connection.
	var outB DraftPutOutput
	if _, err := cliA.CallNode(ctx, "host:node-b", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:ab", SessionID: "ab", Draft: "A to B over merged P2P"},
	}, &outB); err != nil {
		t.Fatalf("A -> B draft.put: %v", err)
	}
	if d, ok := srvB.agent.GetDraft("sess:ab"); !ok || d.Draft != "A to B over merged P2P" {
		t.Fatalf("B missing draft from A: ok=%v d=%+v", ok, d)
	}

	var outA DraftPutOutput
	if _, err := cliB.CallNode(ctx, "host:node-a", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:ba", SessionID: "ba", Draft: "B to A over merged P2P"},
	}, &outA); err != nil {
		t.Fatalf("B -> A draft.put: %v", err)
	}
	if d, ok := srvA.agent.GetDraft("sess:ba"); !ok || d.Draft != "B to A over merged P2P" {
		t.Fatalf("A missing draft from B: ok=%v d=%+v", ok, d)
	}

	// 4. Separate one-way app client sharing A's Ed25519 key (like Desktop UI Remote Desktop)
	// MUST coexist without displacing or killing the bidirectional mesh connection!
	secretA, err := loadOrCreateIrohSecretKey(srvA.cfg.ServerDir())
	if err != nil {
		t.Fatalf("loadOrCreateIrohSecretKey(A): %v", err)
	}
	appEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(app): %v", err)
	}
	defer appEP.Close()
	if _, err := appEP.Start(ctx, irohp2p.EndpointConfig{
		SecretKeyHex:         secretA,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("appEP.Start: %v", err)
	}
	appCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Endpoint:    kongproto.FormatIrohP2PEndpoint(irohB),
		BearerToken: tokAppForB,
		ClientKind:  "app",
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.DialIrohP2P(dCtx, appEP, meshconn.IrohDialOptions{
				EndpointID:  irohB,
				DirectAddrs: addrsB,
			})
		},
	})
	if err != nil {
		t.Fatalf("same-key app client connect to B: %v", err)
	}
	defer appCli.Close(context.Background())

	// Mesh RPCs in BOTH directions must still succeed while the same-key app client is connected.
	if _, err := cliB.CallNode(ctx, "host:node-a", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:ba2", SessionID: "ba2", Draft: "still alive with app conn"},
	}, &outA); err != nil {
		t.Fatalf("B -> A draft.put failed after same-key app connect: %v", err)
	}
	appCli.Close(context.Background())

	// 5. Removing B from A (closing A's outbound Client) MUST keep B -> A alive on the shared QUIC conn!
	if _, err := cliA.CallRaw(ctx, "hosts.remove", kongproto.HostsRemoveInput{ID: "host:node-b"}); err != nil {
		t.Fatalf("A hosts.remove B: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := cliB.CallNode(ctx, "host:node-a", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:ba3", SessionID: "ba3", Draft: "B to A survives A outbound close"},
	}, &outA); err != nil {
		t.Fatalf("B -> A draft.put failed after A closed its outbound client: %v", err)
	}
}

func TestIrohP2PSimultaneousMutualGlareConvergesToSingleConnection(t *testing.T) {
	probeEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Skipf("irohp2p unavailable on this host: %v", err)
	}
	_ = probeEP.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	startP2PServer := func(label string) (*Server, *kongrpc.Client, string, []string) {
		dir := t.TempDir()
		srv, err := NewServer(daemonctl.Config{
			StateDir:                dir,
			IrohP2PEnabled:          true,
			IrohDisableDefaultRelay: true,
			IrohDisableDiscovery:    true,
		}, nil)
		if err != nil {
			t.Fatalf("NewServer(%s): %v", label, err)
		}
		runCtx, cancelRun := context.WithCancel(context.Background())
		doneCh := make(chan error, 1)
		go func() { doneCh <- srv.Run(runCtx) }()
		t.Cleanup(func() {
			cancelRun()
			<-doneCh
		})

		var cli *kongrpc.Client
		var boot kongrpc.BootstrapOutput
		for i := 0; i < 60; i++ {
			cli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{
				Config: daemonctl.Config{StateDir: dir},
			})
			if err == nil {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("local connect(%s): %v", label, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return srv, cli, boot.ServerStatus.Network.IrohEndpointID, localTestIrohDirectAddrs(srv.transports.p2p.IrohInfo().DirectAddrs)
	}

	srvA, cliA, irohA, addrsA := startP2PServer("GlareA")
	srvB, cliB, irohB, addrsB := startP2PServer("GlareB")

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Glare A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Glare B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}

	// Trigger simultaneous mutual dial from both servers at the same instant.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
			Host: kongproto.HostRecord{
				ID:              "host:node-b",
				HostID:          srvB.hostID,
				Label:           "Glare B",
				Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(irohB)},
				IrohDirectAddrs: addrsB,
				Token:           tokBforA,
			},
		})
	}()
	go func() {
		defer wg.Done()
		_, _ = cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
			Host: kongproto.HostRecord{
				ID:              "host:node-a",
				HostID:          srvA.hostID,
				Label:           "Glare A",
				Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(irohA)},
				IrohDirectAddrs: addrsA,
				Token:           tokAforB,
			},
		})
	}()
	wg.Wait()

	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")
	waitForMeshNodeOnline(t, ctx, cliB, "host:node-a")

	countAll := func(srv *Server) int {
		srv.transports.p2p.mu.Lock()
		pool := srv.transports.p2p.irohPool
		srv.transports.p2p.mu.Unlock()
		if pool == nil {
			return 0
		}
		pool.mu.Lock()
		defer pool.mu.Unlock()
		return len(pool.all)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if countAll(srvA) == 1 && countAll(srvB) == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if a, b := countAll(srvA), countAll(srvB); a != 1 || b != 1 {
		t.Fatalf("expected glare to settle to 1 QUIC conn on each server, got A=%d B=%d", a, b)
	}

	// Confirm both directions stay online and functional after glare resolution.
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")
	waitForMeshNodeOnline(t, ctx, cliB, "host:node-a")
	if _, err := cliA.CallNode(ctx, "host:node-b", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:glare-ab", SessionID: "glare-ab", Draft: "ok-ab"},
	}, nil); err != nil {
		t.Fatalf("A -> B RPC after glare: %v", err)
	}
	if _, err := cliB.CallNode(ctx, "host:node-a", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:glare-ba", SessionID: "glare-ba", Draft: "ok-ba"},
	}, nil); err != nil {
		t.Fatalf("B -> A RPC after glare: %v", err)
	}
}
