package kongd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientKeepAliveDefaultsRemoteVsUnix(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		opts     ClientOptions
		wantInt  time.Duration
		wantTO   time.Duration
	}{
		{
			name:     "unix socket off by default",
			endpoint: "unix:///tmp/kong.sock",
			wantInt:  0,
			wantTO:   0,
		},
		{
			name:     "custom dial off by default",
			endpoint: "wss://example.com",
			opts: ClientOptions{
				CustomDial: func(context.Context) (net.Conn, error) { return nil, io.EOF },
			},
			wantInt: 0,
			wantTO:  0,
		},
		{
			name:     "remote wss auto-enabled",
			endpoint: "wss://mac.local:7777",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "remote p2p auto-enabled",
			endpoint: "p2p://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "remote relay auto-enabled",
			endpoint: "relay://host-1",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "explicitly disabled",
			endpoint: "wss://mac.local:7777",
			opts:     ClientOptions{KeepAliveInterval: -1},
			wantInt:  0,
			wantTO:   0,
		},
		{
			name:     "explicit custom interval and timeout",
			endpoint: "unix:///tmp/kong.sock",
			opts: ClientOptions{
				KeepAliveInterval: 5 * time.Second,
				KeepAliveTimeout:  3 * time.Second,
			},
			wantInt: 5 * time.Second,
			wantTO:  3 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{endpoint: tc.endpoint, opts: tc.opts}
			gotInt, gotTO := c.effectiveKeepAlive()
			if gotInt != tc.wantInt || gotTO != tc.wantTO {
				t.Fatalf("effectiveKeepAlive() = (%v, %v), want (%v, %v)", gotInt, gotTO, tc.wantInt, tc.wantTO)
			}
		})
	}
}

func TestMobileClientReconnectGracePeriod(t *testing.T) {
	srv, err := NewServer(Config{
		StateDir:       t.TempDir(),
		SocketPath:     t.TempDir() + "/kong.sock",
		Endpoint:       "unix://" + t.TempDir() + "/kong.sock",
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	now := time.Now()
	srv.mu.Lock()
	srv.clients["ios-1"] = &clientState{
		ID:             "ios-1",
		ReconnectToken: "tok-ios",
		Info:           &ClientSelfInfo{Platform: "ios"},
		DisconnectedAt: now.Add(-2 * time.Minute),
	}
	srv.tokens["tok-ios"] = "ios-1"

	srv.clients["mac-1"] = &clientState{
		ID:             "mac-1",
		ReconnectToken: "tok-mac",
		Info:           &ClientSelfInfo{Platform: "macos"},
		DisconnectedAt: now.Add(-2 * time.Minute),
	}
	srv.tokens["tok-mac"] = "mac-1"
	srv.mu.Unlock()

	srv.reapExpired()

	srv.mu.Lock()
	_, iosKept := srv.clients["ios-1"]
	_, macKept := srv.clients["mac-1"]
	srv.mu.Unlock()

	if !iosKept {
		t.Fatal("expected iOS client to remain within mobile 5-minute reconnect grace period")
	}
	if macKept {
		t.Fatal("expected macOS client disconnected for 2 minutes to be reaped past 60s grace period")
	}
}

// blackholeTCPProxy forwards TCP traffic between client and server until
// blackhole is toggled on, simulating a silent NAT drop / OS background freeze
// where the TCP socket stays half-open with no FIN or RST.
type blackholeTCPProxy struct {
	ln        net.Listener
	target    string
	blackhole atomic.Bool

	mu    sync.Mutex
	conns []net.Conn
}

func newBlackholeTCPProxy(t *testing.T, target string) *blackholeTCPProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	p := &blackholeTCPProxy{ln: ln, target: target}
	go p.acceptLoop()
	t.Cleanup(func() { p.Close() })
	return p
}

func (p *blackholeTCPProxy) Addr() string { return p.ln.Addr().String() }

func (p *blackholeTCPProxy) Close() {
	_ = p.ln.Close()
	p.mu.Lock()
	conns := append([]net.Conn(nil), p.conns...)
	p.conns = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (p *blackholeTCPProxy) acceptLoop() {
	for {
		in, err := p.ln.Accept()
		if err != nil {
			return
		}
		out, err := net.DialTimeout("tcp", p.target, 3*time.Second)
		if err != nil {
			_ = in.Close()
			continue
		}
		p.mu.Lock()
		p.conns = append(p.conns, in, out)
		p.mu.Unlock()
		go p.pipe(out, in)
		go p.pipe(in, out)
	}
}

func (p *blackholeTCPProxy) pipe(dst, src net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && !p.blackhole.Load() {
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return
			}
		}
		if err != nil {
			if !p.blackhole.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

func TestClientPingAndKeepAliveDetectsSilentDrop(t *testing.T) {
	stateDir := t.TempDir()
	sockPath := stateDir + "/kong.sock"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	tcpAddr := ln.Addr().String()
	_ = ln.Close()

	srv, err := NewServer(Config{
		StateDir:       stateDir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	// Wait until the TCP listener accepts connections.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server TCP listener did not come up on %s: %v", tcpAddr, dErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	proxy := newBlackholeTCPProxy(t, tcpAddr)

	disconnectedCh := make(chan error, 1)
	keepaliveFailed := make(chan ClientFailure, 4)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := Connect(ctx, ClientOptions{
		Endpoint:          "ws://" + proxy.Addr(),
		KeepAliveInterval: 100 * time.Millisecond,
		KeepAliveTimeout:  150 * time.Millisecond,
		OnDisconnect: func(dErr error) {
			select {
			case disconnectedCh <- dErr:
			default:
			}
		},
		OnFailure: func(f ClientFailure) {
			if f.Stage == "keepalive" {
				select {
				case keepaliveFailed <- f:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(context.Background())

	// 1. Live Ping succeeds and updates LastActivityAt.
	before := client.LastActivityAt()
	time.Sleep(15 * time.Millisecond)
	pCtx, pCancel := context.WithTimeout(context.Background(), time.Second)
	if err := client.Ping(pCtx); err != nil {
		pCancel()
		t.Fatalf("Ping on live connection: %v", err)
	}
	pCancel()
	if !client.LastActivityAt().After(before) {
		t.Fatalf("expected LastActivityAt to advance after Ping/Pong (before=%v after=%v)", before, client.LastActivityAt())
	}

	// 2. Simulate silent NAT drop (no FIN/RST): keepAliveLoop must detect timeout and fire OnDisconnect.
	proxy.blackhole.Store(true)

	select {
	case <-disconnectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected keepAliveLoop to detect silent half-open drop and trigger OnDisconnect")
	}

	select {
	case fail := <-keepaliveFailed:
		if fail.Err == nil {
			t.Fatal("expected non-nil keepalive failure error")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected OnFailure to record stage=keepalive")
	}
}

type pacingConn struct {
	net.Conn
	delay       time.Duration
	largeWrites atomic.Int32
	pingDuring  atomic.Bool
}

func (c *pacingConn) Write(p []byte) (int, error) {
	if c.delay > 0 && len(p) > 1024 {
		c.largeWrites.Add(1)
		time.Sleep(c.delay)
	}
	return c.Conn.Write(p)
}

func TestWSLargeFragmentedMessageAllowsInterleavedPingPong(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	// Pace large data frame writes on the sender to simulate a slow relay link,
	// while control frames (Ping/Pong) remain small and must interleave between
	// 64 KiB data fragments without waiting for the entire message to finish.
	paced := &pacingConn{Conn: a, delay: 60 * time.Millisecond}
	sender := newWSConn(paced, nil, false, "", true, MaxMessageBytes, Principal{})
	receiver := newWSConn(b, nil, true, "", true, MaxMessageBytes, Principal{})

	// Random base64 text is incompressible, forcing deflate output > 256 KiB (5+ 64 KiB fragments).
	raw := make([]byte, 240*1024)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	large := []byte(base64.StdEncoding.EncodeToString(raw))

	msgCh := make(chan []byte, 1)
	readErrCh := make(chan error, 1)
	go func() {
		for {
			_, payload, err := receiver.ReadMessage()
			if err != nil {
				select {
				case readErrCh <- err:
				default:
				}
				return
			}
			select {
			case msgCh <- payload:
			default:
			}
		}
	}()
	// Pump sender's ReadMessage so it receives Pong frames.
	go func() {
		for {
			if _, _, err := sender.ReadMessage(); err != nil {
				return
			}
		}
	}()

	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- sender.WriteText(large)
	}()

	// Wait until at least one 64 KiB fragment write has started, then verify
	// PingPong completes promptly mid-transfer (before all fragments finish).
	deadline := time.Now().Add(time.Second)
	for paced.largeWrites.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	pCtx, pCancel := context.WithTimeout(context.Background(), 2*time.Second)
	pingStart := time.Now()
	pErr := sender.PingPong(pCtx)
	pCancel()
	if pErr != nil {
		t.Fatalf("interleaved PingPong during large fragmented WriteText failed: %v", pErr)
	}
	if elapsed := time.Since(pingStart); elapsed > 200*time.Millisecond {
		t.Fatalf("interleaved PingPong stalled behind full large message: %v", elapsed)
	}

	if err := <-writeErrCh; err != nil {
		t.Fatalf("WriteText(large): %v", err)
	}
	if chunks := paced.largeWrites.Load(); chunks < 4 {
		t.Fatalf("expected large payload to fragment into >= 4 frames, got %d", chunks)
	}
	select {
	case gotPayload := <-msgCh:
		if len(gotPayload) != len(large) || string(gotPayload) != string(large) {
			t.Fatalf("large fragmented payload mismatch: got %d bytes, want %d bytes", len(gotPayload), len(large))
		}
	case err := <-readErrCh:
		t.Fatalf("ReadMessage(large): %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fragmented large message")
	}
}

type failWriteConn struct {
	net.Conn
	failWrites atomic.Bool
}

func (c *failWriteConn) Write(p []byte) (int, error) {
	if c.failWrites.Load() {
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(p)
}

func TestClientWriteErrorForceClosesZombieSocket(t *testing.T) {
	stateDir, err := os.MkdirTemp("/tmp", "kong-ka-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })
	sockPath := stateDir + "/kong.sock"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	tcpAddr := ln.Addr().String()
	_ = ln.Close()

	srv, err := NewServer(Config{
		StateDir:       stateDir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server TCP listener did not come up: %v", dErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	var wrapped *failWriteConn
	disconnectedCh := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := Connect(ctx, ClientOptions{
		Endpoint: "ws://" + tcpAddr,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			raw, dErr := (&net.Dialer{}).DialContext(dCtx, "tcp", tcpAddr)
			if dErr != nil {
				return nil, dErr
			}
			wrapped = &failWriteConn{Conn: raw}
			return wrapped, nil
		},
		OnDisconnect: func(dErr error) {
			select {
			case disconnectedCh <- dErr:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close(context.Background())

	// Simulate broken QUIC/TCP write half while the read half stays open.
	wrapped.failWrites.Store(true)

	callCtx, callCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, callErr := client.CallRaw(callCtx, "server.status", nil)
	callCancel()
	if callErr == nil {
		t.Fatal("expected CallRaw to fail when underlying write half fails")
	}

	// Transport write failure must force-close the socket immediately and fire
	// OnDisconnect rather than leaving a zombie connection alive.
	select {
	case <-disconnectedCh:
	case <-time.After(time.Second):
		t.Fatal("expected transport write error to force-close socket and fire OnDisconnect")
	}
}

func TestWSReadMessageFailsOnBrokenPongWrite(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	wrappedB := &failWriteConn{Conn: b}
	wrappedB.failWrites.Store(true)

	sender := newWSConn(a, nil, false, "", false, MaxMessageBytes, Principal{})
	receiver := newWSConn(wrappedB, nil, true, "", false, MaxMessageBytes, Principal{})

	readErrCh := make(chan error, 1)
	go func() {
		_, _, err := receiver.ReadMessage()
		readErrCh <- err
	}()

	if err := sender.Ping(); err != nil {
		t.Fatalf("sender.Ping: %v", err)
	}

	select {
	case err := <-readErrCh:
		if err == nil {
			t.Fatal("expected ReadMessage to fail when Pong write fails on a broken write half")
		}
	case <-time.After(time.Second):
		t.Fatal("ReadMessage swallowed Pong write error and remained stuck")
	}
}

func TestFSGitInfoBranchOnlyFastPath(t *testing.T) {
	repoDir := t.TempDir()
	gitDir := repoDir + "/.git"
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(gitDir+"/HEAD", []byte("ref: refs/heads/feat/fast-switch\n"), 0o644); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	subDir := repoDir + "/nested/pkg"
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	root, branch, isRepo := resolveGitBranchFast(subDir)
	if !isRepo || branch != "feat/fast-switch" || root != repoDir {
		t.Fatalf("resolveGitBranchFast = (root=%q, branch=%q, isRepo=%v), want (%q, %q, true)", root, branch, isRepo, repoDir, "feat/fast-switch")
	}
}

func TestExtensionManagerProbeNodeRuntimeCachesResult(t *testing.T) {
	dir := t.TempDir()
	var pathCalls atomic.Int32
	mgr, err := NewExtensionManager(ExtensionManagerOptions{
		Config: Config{StateDir: dir},
		MergedPathFunc: func() string {
			pathCalls.Add(1)
			return ""
		},
	})
	if err != nil {
		t.Fatalf("NewExtensionManager: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, _, _ = mgr.ProbeNodeRuntime(ctx)
	_, _, _ = mgr.ProbeNodeRuntime(ctx)
	_, _, _ = mgr.ProbeNodeRuntime(ctx)
	if got := pathCalls.Load(); got != 1 {
		t.Fatalf("expected ProbeNodeRuntime to cache within TTL (1 probe), got %d probes", got)
	}
}

func TestServerBootstrapLiteSkipsHeavyDesktopFields(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-lite-boot-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	tcpAddr := ln.Addr().String()
	_ = ln.Close()

	sockPath := dir + "/kong.sock"
	srv, err := NewServer(Config{
		StateDir:       dir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server TCP listener did not come up: %v", dErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Full bootstrap returns extension catalog & plugins.
	fullClient, fullBoot, err := Connect(ctx, ClientOptions{
		Endpoint: "ws://" + tcpAddr,
	})
	if err != nil {
		t.Fatalf("full Connect: %v", err)
	}
	defer fullClient.Close(context.Background())
	if len(fullBoot.ExtCatalog) == 0 || fullBoot.ClientID == "" || fullBoot.ServerStatus.InstanceID == "" {
		t.Fatalf("expected full bootstrap to populate ExtCatalog/ClientID/ServerStatus, got catalog=%d client=%q inst=%q",
			len(fullBoot.ExtCatalog), fullBoot.ClientID, fullBoot.ServerStatus.InstanceID)
	}

	// Lite bootstrap skips ExtCatalog/Extensions/Plugins/Hosts while preserving
	// ClientID, ServerStatus, and AgentIndex.
	liteClient, liteBoot, err := Connect(ctx, ClientOptions{
		Endpoint:      "ws://" + tcpAddr,
		LiteBootstrap: true,
	})
	if err != nil {
		t.Fatalf("lite Connect: %v", err)
	}
	defer liteClient.Close(context.Background())
	if liteBoot.ClientID == "" || liteBoot.ServerStatus.InstanceID != fullBoot.ServerStatus.InstanceID {
		t.Fatalf("expected lite bootstrap to preserve ClientID/ServerStatus, got client=%q inst=%q",
			liteBoot.ClientID, liteBoot.ServerStatus.InstanceID)
	}
	if len(liteBoot.ExtCatalog) != 0 || len(liteBoot.Extensions) != 0 || len(liteBoot.Plugins) != 0 || len(liteBoot.Hosts) != 0 {
		t.Fatalf("expected lite bootstrap to omit heavy desktop fields, got catalog=%d ext=%d plugins=%d hosts=%d",
			len(liteBoot.ExtCatalog), len(liteBoot.Extensions), len(liteBoot.Plugins), len(liteBoot.Hosts))
	}
}

func TestRemoteKeepalivePongWaitAndPingPongRTT(t *testing.T) {
	if got := (&controlConn{principal: Principal{Transport: "unix"}}).keepalivePongWait(); got != keepalivePongWait {
		t.Fatalf("unix keepalivePongWait = %v, want %v", got, keepalivePongWait)
	}
	for _, tr := range []string{"p2p", "tailnet", "tailnet-serve", "relay"} {
		if got := (&controlConn{principal: Principal{Transport: tr}}).keepalivePongWait(); got != keepalivePongWaitRemote {
			t.Fatalf("%s keepalivePongWait = %v, want %v", tr, got, keepalivePongWaitRemote)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	tcpAddr := ln.Addr().String()
	_ = ln.Close()

	dir := t.TempDir()
	sock := dir + "/kong.sock"
	srv, err := NewServer(Config{
		StateDir:       dir,
		SocketPath:     sock,
		Endpoint:       "unix://" + sock,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server TCP listener did not come up: %v", dErr)
		}
		time.Sleep(15 * time.Millisecond)
	}

	var rttSamples atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Endpoint:          "ws://" + tcpAddr,
		KeepAliveInterval: 30 * time.Millisecond,
		KeepAliveTimeout:  500 * time.Millisecond,
		OnRTT: func(rttMs int) {
			if rttMs >= 0 {
				rttSamples.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(context.Background())

	if hsRTT := cli.HandshakeRTTMs(); hsRTT < 0 || hsRTT > 1000 {
		t.Fatalf("unexpected HandshakeRTTMs = %d", hsRTT)
	}

	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) && rttSamples.Load() == 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if rttSamples.Load() == 0 {
		t.Fatal("expected live keepalive PingPong to invoke OnRTT callback")
	}
	if cli.LatestRTTMs() < 0 {
		t.Fatalf("unexpected LatestRTTMs = %d", cli.LatestRTTMs())
	}
}
