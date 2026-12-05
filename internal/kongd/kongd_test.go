package kongd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "server" && os.Args[2] == "run" {
		fs := flag.NewFlagSet("server run", flag.ContinueOnError)
		listen := fs.String("listen", "", "")
		stateDir := fs.String("state-dir", "", "")
		exitEmpty := fs.Bool("exit-empty", false, "")
		allowAnon := fs.Bool("allow-anonymous", false, "")
		var extra multiFlag
		fs.Var(&extra, "extra-listen", "")
		_ = fs.Parse(os.Args[3:])

		sockPath, _ := kongproto.ParseUnixEndpoint(*listen)
		srv, err := NewServer(daemonctl.Config{
			StateDir:       *stateDir,
			SocketPath:     sockPath,
			Endpoint:       *listen,
			ExtraListeners: extra,
			AllowAnonymous: *allowAnon,
			ExitEmpty:      *exitEmpty,
		}, log.New(io.Discard, "", 0))
		if err != nil {
			os.Exit(2)
		}
		if err := srv.Run(context.Background()); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// Every endpoint on one desktop shares the graphical-session control
	// lock. Tests run many isolated StateDirs, so give the whole test process
	// its own lock directory instead of contending with the daily Kong.
	for _, key := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		_ = os.Unsetenv(key)
	}
	if os.Getenv("KONG_TEST_SPAWN_HELPER") != "1" {
		_ = os.Unsetenv("KONG_STATE_DIR")
	}
	if strings.TrimSpace(os.Getenv(EnvRemoteHostLockDir)) == "" {
		lockDir, err := os.MkdirTemp("", "kong-remotehost-lock-test-")
		if err == nil {
			_ = os.Setenv(EnvRemoteHostLockDir, lockDir)
			code := m.Run()
			_ = os.RemoveAll(lockDir)
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

func startTestDaemon(t *testing.T, stateDir string) daemonctl.Config {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		Executable: exe,
		DetachMode: "setsid",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = daemonctl.Stop(ctx, resolved, daemonctl.StopOptions{})
	})
	return resolved
}

func TestDaemonAdoptionAndSharedStateSync(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Client 1 starts daemon via kong.control.v1 WebSocket + server.bootstrap.
	c1, boot1, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "client-1",
		AutoStart:   true,
	})
	if err != nil {
		t.Fatalf("connect 1: %v", err)
	}
	if boot1.ServerStatus.PID == os.Getpid() {
		t.Fatalf("expected detached PID, got test PID %d", os.Getpid())
	}
	if boot1.ServerStatus.You == nil || boot1.ServerStatus.You.Kind != "peer" {
		t.Fatalf("expected kernel peer Principal on unix socket, got %+v", boot1.ServerStatus.You)
	}

	// 2. Client 1 closes cleanly (1000). Daemon stays alive; Start() adopts it.
	c1.Close(ctx)
	startRes, err := daemonctl.Start(ctx, resolved)
	if err != nil || !startRes.Adopted || startRes.Started {
		t.Fatalf("expected idempotent adoption, got %+v err=%v", startRes, err)
	}

	// 3. Client 2 connects to the adopted daemon and sees the same instance_id.
	c2, boot2, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "client-2",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect 2: %v", err)
	}
	defer c2.Close(ctx)

	if boot2.ServerStatus.InstanceID != boot1.ServerStatus.InstanceID {
		t.Fatal("expected adopted instance_id to match")
	}
}

func TestReconnectTokenCausalSeqAndReverseRPC(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var events []kongrpc.SequencedEvent
	c1, boot1, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "ui-app",
		ClientKind:  "app",
		Actions:     []string{"toggle_sidebar"},
		AutoStart:   true,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			events = append(events, ev)
		},
		OnPerform: func(_ context.Context, action string, args json.RawMessage) (any, error) {
			if action == "toggle_sidebar" {
				return map[string]any{"collapsed": true, "echo": string(args)}, nil
			}
			return nil, fmt.Errorf("unsupported action %s", action)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close(ctx)

	// Simulate abnormal transport drop (no 1000 close frame) and resume with reconnect_token.
	c1.SimulateAbnormalDrop()
	time.Sleep(40 * time.Millisecond)

	bootResumed, err := c1.Reconnect(ctx)
	if err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}
	cid, _, resumed, _ := c1.Info()
	if !resumed || cid != boot1.ClientID || bootResumed.ClientID != boot1.ClientID {
		t.Fatalf("expected resumed client %s, got cid=%s resumed=%v", boot1.ClientID, cid, resumed)
	}

	// Second CLI client invokes Reverse RPC `client.perform` on c1!
	c2, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "cli-caller",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close(ctx)

	var perfRes struct {
		Collapsed bool `json:"collapsed"`
	}
	seq, err := c2.Call(ctx, "client.perform", kongproto.ClientPerformInput{
		ClientID: boot1.ClientID,
		Action:   "toggle_sidebar",
		Args:     json.RawMessage(`{"source":"cli"}`),
	}, &perfRes)
	if err != nil {
		t.Fatalf("reverse RPC client.perform failed: %v", err)
	}
	if !perfRes.Collapsed {
		t.Fatalf("unexpected reverse RPC result: %+v (seq=%d)", perfRes, seq)
	}

	if err := daemonctl.Stop(ctx, resolved, daemonctl.StopOptions{IfIdle: true}); err == nil {
		t.Fatal("expected Stop(if_idle=true) to refuse while clients are connected")
	}
}

func TestGoMethodRegistry(t *testing.T) {
	stateDir := t.TempDir()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srv.RegisterMethod("go.echo", "Native Go demo RPC method", false, func(_ context.Context, _ kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
		var in map[string]any
		_ = json.Unmarshal(raw, &in)
		return map[string]any{"echo": in, "runtime": "go"}, nil
	})

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(srvCtx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "go-method-tester",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)

	foundGo := false
	for _, pl := range boot.Plugins {
		if pl.Name == "go.host" && pl.Runtime == "go" {
			foundGo = true
		}
	}
	if !foundGo {
		t.Fatalf("expected go.host plugin, got %+v", boot.Plugins)
	}

	var echoOut struct {
		Runtime string `json:"runtime"`
	}
	if _, err := c.Call(ctx, "go.echo", map[string]any{"hello": "kong"}, &echoOut); err != nil || echoOut.Runtime != "go" {
		t.Fatalf("go.echo failed: %+v err=%v", echoOut, err)
	}

	srvCancel()
	<-srvDone
}

func TestDetachedChildSurvivesSpawningClientProcessExit(t *testing.T) {
	if os.Getenv("KONG_TEST_SPAWN_HELPER") == "1" {
		cfg := daemonctl.Config{
			StateDir:   os.Getenv("KONG_STATE_DIR"),
			Executable: os.Args[0],
			DetachMode: "setsid",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "spawner", AutoStart: true})
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper connect failed: %v\n", err)
			os.Exit(2)
		}
		_ = os.WriteFile(filepath.Join(cfg.StateDir, "spawner_instance_id"), []byte(boot.ServerStatus.InstanceID), 0600)
		c.Close(ctx)
		os.Exit(0)
	}

	stateDir := t.TempDir()
	resolved := startTestDaemon(t, stateDir)
	exe, _ := os.Executable()

	cmd := exec.Command(exe, "-test.run=^TestDetachedChildSurvivesSpawningClientProcessExit$")
	cmd.Env = append(os.Environ(), "KONG_TEST_SPAWN_HELPER=1", "KONG_STATE_DIR="+stateDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper failed: %v\n%s", err, string(out))
	}

	wantInstance, err := os.ReadFile(filepath.Join(stateDir, "spawner_instance_id"))
	if err != nil || strings.TrimSpace(string(wantInstance)) == "" {
		t.Fatalf("missing spawner instance id: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "next-client",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("next client connect failed: %v", err)
	}
	defer c.Close(ctx)
	if boot.ServerStatus.InstanceID != strings.TrimSpace(string(wantInstance)) {
		t.Fatalf("expected daemon instance %q to survive spawner exit, got %q", string(wantInstance), boot.ServerStatus.InstanceID)
	}
}

func TestBidirectionalCompatTranslator(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. A current rev-2 client auto-starts the daemon, negotiates CurrentAPIRevision, and sees mesh routing.
	cNew, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "modern-rev2-client",
		AutoStart:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cNew.Close(ctx)
	if cNew.NegotiatedRevision() != kongproto.CurrentAPIRevision {
		t.Fatalf("expected negotiated revision %d, got %d", kongproto.CurrentAPIRevision, cNew.NegotiatedRevision())
	}
	if !cNew.SupportsFeature(kongproto.FeatureMeshRouting) {
		t.Fatalf("expected server welcome to advertise %q", kongproto.FeatureMeshRouting)
	}
	rawStatus, err := cNew.CallRaw(ctx, "server.status", nil)
	if err != nil || !strings.Contains(string(rawStatus), `"listeners"`) {
		t.Fatalf("expected listeners on server.status, got %s err=%v", string(rawStatus), err)
	}
	if _, err := cNew.CallRaw(ctx, "help.all", nil); err != nil {
		t.Fatalf("help.all failed: %v", err)
	}

	// 2. Legacy revision-0/1 clients are rejected cleanly on handshake (MinAPIRevision == CurrentAPIRevision == 2).
	rev0 := 0
	if _, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "legacy-rev0-client",
		APIRevision: &rev0,
	}); err == nil {
		t.Fatal("expected handshake failure for legacy rev0 client")
	}

	// 3. A future client requiring api_min_revision: 99 must be rejected on handshake (1008).
	min99 := 99
	rev99 := 99
	if _, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:         resolved,
		APIRevision:    &rev99,
		APIMinRevision: &min99,
	}); err == nil {
		t.Fatal("expected handshake failure when client api_min_revision exceeds server")
	}
}

func TestControlConnEventStreamDoesNotLeakBacklogBytes(t *testing.T) {
	stateDir, err := os.MkdirTemp("", "kong-backlog-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.ProbeStatus(context.Background(), resolved.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evCh := make(chan kongrpc.SequencedEvent, 256)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "backlog-stream-reader",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			evCh <- ev
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(ctx)

	// Stream 128 events x 96 KiB (> 12 MiB > MaxEventBacklog 8 MiB) in 4 bursts.
	// A healthy reader must never trigger 1008 backlog disconnect once writes decrement backlogBytes.
	chunk := strings.Repeat("x", 96*1024)
	received := 0
	for batch := range 4 {
		srv.mu.Lock()
		for i := range 32 {
			srv.broadcastAllLocked("bulk_chunk", map[string]any{
				"seq":  batch*32 + i,
				"data": chunk,
			})
		}
		srv.mu.Unlock()
		for range 32 {
			select {
			case <-evCh:
				received++
			case <-time.After(4 * time.Second):
				t.Fatalf("timed out draining bulk event %d", received)
			}
		}
	}

	if received != 128 {
		t.Fatalf("expected 128 events, got %d", received)
	}

	var status kongproto.ServerStatus
	if _, err := c.Call(ctx, "server.status", nil, &status); err != nil {
		t.Fatalf("expected connection healthy after >12 MiB stream, got %v", err)
	}

	srv.mu.Lock()
	var activeCC *controlConn
	for _, cl := range srv.clients {
		if cl.ActiveConn != nil {
			activeCC = cl.ActiveConn
			break
		}
	}
	srv.mu.Unlock()
	if activeCC == nil {
		t.Fatal("expected active controlConn")
	}

	activeCC.mu.Lock()
	rem := activeCC.backlogBytes
	activeCC.mu.Unlock()
	if rem != 0 {
		t.Fatalf("expected drained backlogBytes=0, got %d", rem)
	}

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer flushCancel()
	startFlush := time.Now()
	activeCC.flushOutgoing(flushCtx)
	if elapsed := time.Since(startFlush); elapsed > 100*time.Millisecond {
		t.Fatalf("expected flushOutgoing to return immediately on drained conn, took %v", elapsed)
	}
}

func startInProcessExitEmptyServer(t *testing.T, overrides exitEmptyTiming) (daemonctl.Config, <-chan error) {
	t.Helper()
	t.Setenv(EnvRemoteHostLockDir, t.TempDir())
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:  t.TempDir(),
		ExitEmpty: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srv.lifecycle.exitEmptyOverrides = overrides
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			return cfg, done
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for in-process ExitEmpty server")
	return daemonctl.Config{}, nil
}

func TestServerExitEmptyLifecycle(t *testing.T) {
	fast := exitEmptyTiming{
		reapInterval:      25 * time.Millisecond,
		cleanEmptyGrace:   80 * time.Millisecond,
		abnormalDropGrace: 140 * time.Millisecond,
		startupGrace:      120 * time.Millisecond,
	}

	t.Run("exits when no client ever connects", func(t *testing.T) {
		_, done := startInProcessExitEmptyServer(t, fast)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after startup grace with no clients")
		}
	})

	t.Run("exits after last client cleanly disconnects", func(t *testing.T) {
		cfg, done := startInProcessExitEmptyServer(t, fast)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c1, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "e2e-1", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c2, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "e2e-2", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c1.Close(ctx)
		select {
		case err := <-done:
			t.Fatalf("server exited while second client was still connected: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		c2.Close(ctx)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after last client cleanly disconnected")
		}
	})

	t.Run("exits after abnormal client drop", func(t *testing.T) {
		cfg, done := startInProcessExitEmptyServer(t, fast)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "e2e-kill", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c.SimulateAbnormalDrop()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after abnormal client drop")
		}
	})
}
