//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

func TestEnsureLocalServerConfigKeepsLegacyEndpoint(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, "Library", "Application Support"))
	t.Setenv("KONG_STATE_DIR", "")
	stateDir, err := pathfmt.ProductionStateDir()
	if err != nil {
		t.Fatal(err)
	}
	legacyEndpoint := "unix:///Users/oldhome/Library/Application%20Support/Kong/server.sock"
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		Endpoint:   legacyEndpoint,
		SocketPath: filepath.Join(stateDir, "server.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
		t.Fatal(err)
	}
	runtimeData, err := json.Marshal(kongproto.RuntimeRecord{
		Endpoint:  legacyEndpoint,
		PID:       4242,
		StartedAt: "2026-11-20T06:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.ServerDir(), "runtime.json"), runtimeData, 0600); err != nil {
		t.Fatal(err)
	}

	tag := "legacy-tag"
	app := filepath.Join(cfg.HelperVersionsDir(), tag, "Kong Server.app")
	exe := filepath.Join(app, "Contents", "MacOS", "kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("binary"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(app, cfg.StableHelperAppPath()); err != nil {
		t.Fatal(err)
	}
	activationData, err := json.Marshal(map[string]string{"active": tag})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.HelperActivationPath(), activationData, 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("KONG_SERVER", "unix:///tmp/foreign-kong.sock")
	t.Setenv("KONG_SERVER_SOCK", "/tmp/foreign-kong.sock")

	a := newApp()
	a.gwMgr().EnsureLocalServerConfig()
	if a.server.Cfg.StateDir != stateDir {
		t.Fatalf("state dir = %q, want %q", a.server.Cfg.StateDir, stateDir)
	}
	if a.server.Cfg.Endpoint != legacyEndpoint {
		t.Fatalf("endpoint = %q, want legacy %q", a.server.Cfg.Endpoint, legacyEndpoint)
	}
	if !a.server.Cfg.KeepAlive || a.server.Cfg.ExitEmpty {
		t.Fatalf("production app server config = %+v, want KeepAlive=true ExitEmpty=false", a.server.Cfg)
	}
}

func TestEnsureLocalServerConfigIsolatesTestStateDir(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("KONG_STATE_DIR", stateDir)
	t.Setenv("MYGO_AUTOMATION", "")

	a := newApp()
	a.gwMgr().EnsureLocalServerConfig()
	if a.server.Cfg.StateDir != stateDir {
		t.Fatalf("state dir = %q, want %q", a.server.Cfg.StateDir, stateDir)
	}
	if a.server.Cfg.KeepAlive {
		t.Fatal("isolated test state dir must disable KeepAlive")
	}
	if !a.server.Cfg.ExitEmpty {
		t.Fatal("isolated test state dir must enable ExitEmpty")
	}
}

func TestStopIsolatedServerIfIdleRespectsOtherClients(t *testing.T) {
	t.Setenv(kongd.EnvRemoteHostLockDir, t.TempDir())
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:  t.TempDir(),
		ExitEmpty: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	c1, boot1, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "app-1", AutoStart: false})
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "app-2", AutoStart: false})
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.server.Cfg = cfg
	a.server.Client = c1
	a.server.Connected = true
	a.server.Status = boot1.ServerStatus

	// With another client connected, stopIsolatedServerIfIdle leaves the server alive.
	a.gwMgr().StopIsolatedServerIfIdle()
	select {
	case err := <-done:
		t.Fatalf("server exited while another client was connected: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	c2.Close(ctx)
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		if st, err := daemonctl.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.ClientCount == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	a.gwMgr().StopIsolatedServerIfIdle()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("isolated server did not stop immediately when idle on app quit")
	}
}
