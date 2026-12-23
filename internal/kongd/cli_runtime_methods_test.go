package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestCLIRuntimeAndKongCLIManagementRPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}

	homeDir := t.TempDir()
	binDir := filepath.Join(homeDir, ".local", "bin")
	claudeVerDir := filepath.Join(homeDir, ".local", "share", "claude", "versions")
	claudeVersionDir := filepath.Join(claudeVerDir, "2.0.70")
	helperDir := filepath.Join(t.TempDir(), "Contents", "Helpers")
	for _, d := range []string{binDir, claudeVersionDir, helperDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	helperBin := filepath.Join(helperDir, "kong")
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\necho kong-cli\n"), 0755); err != nil {
		t.Fatal(err)
	}

	claudeReal := filepath.Join(claudeVersionDir, "claude")
	claudeScript := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"2.0.70 (Claude Code)\"; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(claudeReal, []byte(claudeScript), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(claudeReal, filepath.Join(binDir, "claude")); err != nil {
		t.Fatal(err)
	}

	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/claude/latest":
			_, _ = w.Write([]byte("2.0.81\n"))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.0.0"})
		}
	}))
	defer feed.Close()

	t.Setenv("HOME", homeDir)
	t.Setenv("KONG_CLI_INSTALL_HOME", homeDir)
	t.Setenv("KONG_CLI_TARGET_BIN", helperBin)
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "1") // the test asks for the check itself
	t.Setenv("KONG_CLAUDE_RELEASES_URL", feed.URL+"/claude")
	t.Setenv("KONG_NPM_REGISTRY_URL", feed.URL+"/npm")
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	stateDir := filepath.Join("/tmp", "kong-extcli-rpc-"+time.Now().Format("150405.000000"))
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	sockPath := filepath.Join(stateDir, "s.sock")

	srv, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var evMu sync.Mutex
	var kongEvents int
	var extEvents int
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   stateDir,
			SocketPath: sockPath,
			Endpoint:   "unix://" + sockPath,
		},
		Endpoint:   "unix://" + sockPath,
		ClientKind: "ui",
		AutoStart:  false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			evMu.Lock()
			switch ev.Type {
			case "kong_cli_changed":
				kongEvents++
			case "provider_binary_changed":
				extEvents++
			}
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var kSt agentproto.KongCLICommandState
	if err := cl.Call(ctx, "kong.cli.install", nil, &kSt); err != nil {
		t.Fatalf("kong.cli.install: %v", err)
	}
	if !kSt.Supported || kSt.InstalledPath == "" || !kSt.OnPath {
		t.Fatalf("expected installed & OnPath Kong CLI over RPC, got %+v", kSt)
	}
	if err := cl.Call(ctx, "kong.cli.uninstall", nil, &kSt); err != nil {
		t.Fatalf("kong.cli.uninstall: %v", err)
	}
	if kSt.InstalledPath != "" {
		t.Fatalf("expected uninstalled Kong CLI over RPC, got %+v", kSt)
	}

	var listMap map[string]agentproto.ProviderBinaryState
	if err := cl.Call(ctx, "provider.binary.list", nil, &listMap); err != nil {
		t.Fatalf("provider.binary.list: %v", err)
	}
	if !listMap[agentproto.EngineClaude].Installed || listMap[agentproto.EngineClaude].InstalledVersion != "2.0.70" {
		t.Fatalf("unexpected claude state in list: %+v", listMap[agentproto.EngineClaude])
	}

	var cSt agentproto.ProviderBinaryState
	if err := cl.Call(ctx, "provider.binary.check_updates", map[string]any{"driver": "claude"}, &cSt); err != nil {
		t.Fatalf("provider.binary.check_updates(claude): %v", err)
	}
	if !cSt.UpdateAvailable || cSt.LatestVersion != "2.0.81" {
		t.Fatalf("expected claude update 2.0.81 available, got %+v", cSt)
	}

	var uninstallSt agentproto.ProviderBinaryState
	if err := cl.Call(ctx, "provider.binary.uninstall", map[string]any{"driver": "claude"}, &uninstallSt); err != nil {
		t.Fatalf("provider.binary.uninstall(claude): %v", err)
	}
	if uninstallSt.Installed || uninstallSt.CanRemove {
		t.Fatalf("expected Claude to be uninstalled over RPC, got %+v", uninstallSt)
	}
	if _, err := os.Stat(claudeReal); !os.IsNotExist(err) {
		t.Fatalf("expected Claude version directory to be removed, err=%v", err)
	}

	time.Sleep(50 * time.Millisecond)
	evMu.Lock()
	ke, ee := kongEvents, extEvents
	evMu.Unlock()
	if ke < 2 || ee < 1 {
		t.Fatalf("expected kong_cli_changed (>=2) and provider_binary_changed (>=1) events, got %d and %d", ke, ee)
	}
}
