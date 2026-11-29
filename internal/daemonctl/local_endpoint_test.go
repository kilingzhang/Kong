//go:build !ios && !android

package daemonctl

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveLocalServerConfigKeepsRecordedEndpoint(t *testing.T) {
	stateDir := t.TempDir()
	legacyEndpoint := "unix:///Users/oldhome/Library/Application%20Support/Kong/server.sock"
	serverDir := writeLocalEndpointFixture(t, stateDir, legacyEndpoint, "legacy-tag", 4242, true)

	canonical := canonicalLocalSocket(t, stateDir)
	cfg, err := resolveLocalServerConfig(stateDir, func(context.Context, string) (kongproto.ServerStatus, error) {
		return kongproto.ServerStatus{Running: true, PID: 4242, SocketPath: canonical}, nil
	}, func(pid int) bool { return pid == 4242 })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != legacyEndpoint {
		t.Fatalf("endpoint = %q, want recorded %q", cfg.Endpoint, legacyEndpoint)
	}
	if cfg.SocketPath != canonical {
		t.Fatalf("socket = %q, want canonical %q", cfg.SocketPath, canonical)
	}
	if cfg.ServerDir() != serverDir {
		t.Fatalf("server dir = %q, want %q", cfg.ServerDir(), serverDir)
	}
}

func TestResolveLocalServerConfigKeepsActivatedEndpointWhenStopped(t *testing.T) {
	stateDir := t.TempDir()
	legacyEndpoint := "unix:///Users/oldhome/Library/Application%20Support/Kong/server.sock"
	serverDir := writeLocalEndpointFixture(t, stateDir, legacyEndpoint, "legacy-tag", 4242, true)
	// Start removes a dead runtime record before activation. The endpoint
	// stored beside the activation must keep the identity stable.
	if err := os.Remove(filepath.Join(serverDir, "runtime.json")); err != nil {
		t.Fatal(err)
	}

	cfg, err := resolveLocalServerConfig(stateDir, func(context.Context, string) (kongproto.ServerStatus, error) {
		return kongproto.ServerStatus{}, errors.New("not running")
	}, func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != legacyEndpoint {
		t.Fatalf("endpoint = %q, want activated %q", cfg.Endpoint, legacyEndpoint)
	}
}

func TestResolveLocalServerConfigFallsBackToCanonicalEndpoint(t *testing.T) {
	stateDir := t.TempDir()
	cfg, err := resolveLocalServerConfig(stateDir, func(context.Context, string) (kongproto.ServerStatus, error) {
		return kongproto.ServerStatus{}, errors.New("not running")
	}, func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	canonical := canonicalLocalSocket(t, stateDir)
	if cfg.SocketPath != canonical {
		t.Fatalf("socket = %q, want %q", cfg.SocketPath, canonical)
	}
	if cfg.Endpoint != kongproto.UnixEndpoint(canonical) {
		t.Fatalf("endpoint = %q, want %q", cfg.Endpoint, kongproto.UnixEndpoint(canonical))
	}
}

func TestResolveLocalServerConfigRejectsMismatchedRuntimeDir(t *testing.T) {
	stateDir := t.TempDir()
	serverDir := filepath.Join(stateDir, "servers", "not-the-endpoint-hash")
	if err := os.MkdirAll(serverDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeRuntimeFixture(t, serverDir, "unix:///Users/oldhome/Library/Application%20Support/Kong/server.sock", 4242)

	cfg, err := resolveLocalServerConfig(stateDir, func(context.Context, string) (kongproto.ServerStatus, error) {
		return kongproto.ServerStatus{}, errors.New("not running")
	}, func(int) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	canonical := canonicalLocalSocket(t, stateDir)
	if cfg.Endpoint != kongproto.UnixEndpoint(canonical) {
		t.Fatalf("endpoint = %q, want canonical %q", cfg.Endpoint, kongproto.UnixEndpoint(canonical))
	}
}

func TestPrepareHelperActivationRecoversStableTagWithoutHistory(t *testing.T) {
	stateDir := t.TempDir()
	cfg, err := ResolveConfig(Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "server.sock")})
	if err != nil {
		t.Fatal(err)
	}
	tag := "stable-tag"
	app := cfg.helperAppForTag(tag)
	exe := filepath.Join(app, "Contents", "MacOS", "kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("binary"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.ServerDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(app, cfg.StableHelperAppPath()); err != nil {
		t.Fatal(err)
	}
	if err := WriteHelperActivation(cfg.HelperActivationPath(), HelperActivationState{Previous: "old-tag"}); err != nil {
		t.Fatal(err)
	}

	plan, err := PrepareHelperActivation(context.Background(), cfg, tag)
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil || plan.StableExe != filepath.Join(cfg.StableHelperAppPath(), "Contents", "MacOS", "kong") {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if err := plan.Commit(); err != nil {
		t.Fatal(err)
	}
	state, err := ReadHelperActivation(cfg.HelperActivationPath())
	if err != nil {
		t.Fatal(err)
	}
	if state.Active != tag {
		t.Fatalf("active = %q, want %q", state.Active, tag)
	}
}

func canonicalLocalSocket(t *testing.T, stateDir string) string {
	t.Helper()
	cfg, err := ResolveConfig(Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "server.sock")})
	if err != nil {
		t.Fatal(err)
	}
	return cfg.SocketPath
}

func writeLocalEndpointFixture(t *testing.T, stateDir, endpoint, tag string, pid int, active bool) string {
	t.Helper()
	serverDir := filepath.Join(stateDir, "servers", kongproto.EndpointHash(endpoint))
	if err := os.MkdirAll(serverDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeRuntimeFixture(t, serverDir, endpoint, pid)
	if !active {
		return serverDir
	}
	cfg, err := ResolveConfig(Config{StateDir: stateDir, Endpoint: endpoint, SocketPath: filepath.Join(stateDir, "server.sock")})
	if err != nil {
		t.Fatal(err)
	}
	app := cfg.helperAppForTag(tag)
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
	if err := WriteHelperActivation(cfg.HelperActivationPath(), HelperActivationState{Active: tag, Endpoint: endpoint}); err != nil {
		t.Fatal(err)
	}
	return serverDir
}

func writeRuntimeFixture(t *testing.T, serverDir, endpoint string, pid int) {
	t.Helper()
	data, err := json.Marshal(kongproto.RuntimeRecord{
		Endpoint:  endpoint,
		PID:       pid,
		StartedAt: "2026-11-20T06:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(serverDir, "runtime.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}
