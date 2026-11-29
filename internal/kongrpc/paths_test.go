package kongrpc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An explicit StateDir must never be overridden by discovery env vars inherited
// from a running kong; otherwise isolated tests and embedded instances
// silently attach to the user's production daemon.
func TestResolveConfigExplicitStateDirIgnoresDiscoveryEnv(t *testing.T) {
	t.Setenv(EnvSocketPath, filepath.Join(t.TempDir(), "prod.sock"))
	t.Setenv(EnvServer, "unix:///tmp/kong-prod-env.sock")

	stateDir := t.TempDir()
	cfg, err := ResolveConfig(Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(stateDir, "server.sock")
	if len(want) > 96 {
		want = filepath.Join(os.TempDir(), "kong-"+Sha256Hex(stateDir)[:16]+".sock")
	}
	if cfg.SocketPath != want {
		t.Fatalf("socket path: got %q, want isolated %q", cfg.SocketPath, want)
	}
	if strings.Contains(cfg.SocketPath, "prod") {
		t.Fatalf("socket path leaked discovery env: %q", cfg.SocketPath)
	}
	if cfg.Endpoint != UnixEndpoint(want) {
		t.Fatalf("endpoint: got %q, want %q", cfg.Endpoint, UnixEndpoint(want))
	}
}

// CLI processes spawned by kong rely on the discovery env when they do
// not pass their own state dir.
func TestResolveConfigUsesDiscoveryEnvWithoutExplicitStateDir(t *testing.T) {
	prodSock := filepath.Join(t.TempDir(), "prod.sock")
	t.Setenv(EnvStateDir, "")
	t.Setenv(EnvSocketPath, prodSock)

	cfg, err := ResolveConfig(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SocketPath != prodSock {
		t.Fatalf("socket path: got %q, want discovery %q", cfg.SocketPath, prodSock)
	}
}

func TestResolveConfigEnvStateDirIgnoresForeignDiscoverySocket(t *testing.T) {
	prodDir := filepath.Join(t.TempDir(), "Kong")
	prodSock := filepath.Join(prodDir, "server.sock")
	isolatedDir := filepath.Join(t.TempDir(), "kirst-isolated")

	t.Setenv(EnvStateDir, isolatedDir)
	t.Setenv(EnvSocketPath, prodSock)
	t.Setenv(EnvServer, UnixEndpoint(prodSock))

	cfg, err := ResolveConfig(Config{})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(isolatedDir, "server.sock")
	if len(want) > 96 {
		want = filepath.Join(os.TempDir(), "kong-"+Sha256Hex(isolatedDir)[:16]+".sock")
	}
	if cfg.StateDir != filepath.Clean(isolatedDir) {
		t.Fatalf("state dir: got %q, want %q", cfg.StateDir, isolatedDir)
	}
	if cfg.SocketPath != want {
		t.Fatalf("socket path leaked production discovery env: got %q, want %q", cfg.SocketPath, want)
	}
	if ShouldUseEnvServerSelector(os.Getenv(EnvServer)) {
		t.Fatalf("expected ShouldUseEnvServerSelector to reject foreign unix endpoint %q", os.Getenv(EnvServer))
	}

	// Matching KONG_STATE_DIR + KONG_SERVER_SOCK continues to use discovery env.
	t.Setenv(EnvStateDir, prodDir)
	cfgMatch, err := ResolveConfig(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if cfgMatch.SocketPath != prodSock {
		t.Fatalf("matching state dir socket path: got %q, want %q", cfgMatch.SocketPath, prodSock)
	}
	if !ShouldUseEnvServerSelector(os.Getenv(EnvServer)) {
		t.Fatalf("expected ShouldUseEnvServerSelector to accept matching unix endpoint %q", os.Getenv(EnvServer))
	}
}

func TestIsIsolatedStateDir(t *testing.T) {
	t.Setenv(EnvStateDir, "")
	if IsIsolatedStateDir("") {
		t.Fatal("unset KONG_STATE_DIR with empty arg must not be isolated")
	}
	prod, err := ProductionStateDir()
	if err != nil {
		t.Fatal(err)
	}
	if IsIsolatedStateDir(prod) {
		t.Fatalf("ProductionStateDir %q must not be isolated", prod)
	}
	isolated := t.TempDir()
	if !IsIsolatedStateDir(isolated) {
		t.Fatalf("temp state dir %q must be isolated", isolated)
	}
	t.Setenv(EnvStateDir, isolated)
	if !IsIsolatedStateDir("") {
		t.Fatalf("env KONG_STATE_DIR=%q with empty arg must be isolated", isolated)
	}
	t.Setenv(EnvStateDir, prod)
	if IsIsolatedStateDir("") {
		t.Fatalf("env KONG_STATE_DIR=%q matching production must not be isolated", prod)
	}
}
