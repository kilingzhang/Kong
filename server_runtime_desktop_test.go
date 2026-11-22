//go:build !ios && !android

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/kongd"
)

func TestEnsureLocalServerConfigKeepsLegacyEndpoint(t *testing.T) {
	stateDir := t.TempDir()
	legacyEndpoint := "unix:///Users/oldhome/Library/Application%20Support/Kong/server.sock"
	cfg, err := kongd.ResolveConfig(kongd.Config{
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
	runtimeData, err := json.Marshal(kongd.RuntimeRecord{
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

	t.Setenv("KONG_STATE_DIR", stateDir)
	t.Setenv("KONG_SERVER", "unix:///tmp/foreign-kong.sock")
	t.Setenv("KONG_SERVER_SOCK", "/tmp/foreign-kong.sock")

	a := newApp()
	a.ensureLocalServerConfig()
	if a.server.cfg.StateDir != stateDir {
		t.Fatalf("state dir = %q, want %q", a.server.cfg.StateDir, stateDir)
	}
	if a.server.cfg.Endpoint != legacyEndpoint {
		t.Fatalf("endpoint = %q, want legacy %q", a.server.cfg.Endpoint, legacyEndpoint)
	}
	if !a.server.cfg.KeepAlive {
		t.Fatal("app-owned local server must keep launchd KeepAlive enabled")
	}
}
