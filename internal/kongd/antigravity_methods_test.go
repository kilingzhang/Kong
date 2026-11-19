package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func buildRPCMockAntigravityArchive(t *testing.T, version string) ([]byte, string) {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then echo "%s"; exit 0; fi
if [ "$1" = "acp" ]; then
  read -r _line || true
  printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}},"auth":{"logout":{}}},"agentInfo":{"name":"Antigravity ACP Server","version":"%s"},"authMethods":[{"id":"oauth-personal","name":"Log in with Google"}]}}\n'
  exit 0
fi
exit 0
`, version, version)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: "antigravity", Mode: 0755, Size: int64(len(script)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	raw := buf.Bytes()
	sum := sha512.Sum512(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestAntigravityBinaryManagementRPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}

	arc1, sha1 := buildRPCMockAntigravityArchive(t, "1.5.11")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       "1.5.11",
				"url":           srv.URL + "/cli.tar.gz",
				"sha512":        sha1,
				"archive_bytes": len(arc1),
			})
		case "/cli.tar.gz":
			_, _ = w.Write(arc1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("KONG_ANTIGRAVITY_RELEASE_FEED_URL", srv.URL+"/manifest.json")
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", t.TempDir())

	stateDir := t.TempDir()
	sockPath := filepath.Join(stateDir, "srv.sock")
	resolved, err := ResolveConfig(Config{StateDir: stateDir, SocketPath: sockPath})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu   sync.Mutex
		events []agentsvc.CodexBinaryState
	)
	cl, _, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "agy-bin-rpc-test",
		AutoStart:   false,
		OnEvent: func(ev SequencedEvent) {
			if ev.Type == "antigravity_binary_changed" {
				var st agentsvc.CodexBinaryState
				if json.Unmarshal(ev.Data, &st) == nil {
					evMu.Lock()
					events = append(events, st)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var st agentsvc.CodexBinaryState
	if _, err := cl.Call(ctx, "antigravity.binary.status", nil, &st); err != nil {
		t.Fatalf("antigravity.binary.status: %v", err)
	}
	if st.Driver != agentsvc.EngineAntigravity || st.Installed || !st.CanInstallManaged {
		t.Fatalf("unexpected initial antigravity status: %+v", st)
	}

	if _, err := cl.Call(ctx, "antigravity.binary.check_updates", nil, &st); err != nil {
		t.Fatalf("antigravity.binary.check_updates: %v", err)
	}
	if st.LatestVersion != "1.5.11" {
		t.Fatalf("expected LatestVersion 1.5.11, got %+v", st)
	}

	if _, err := cl.Call(ctx, "antigravity.binary.install", map[string]any{}, &st); err != nil {
		t.Fatalf("antigravity.binary.install: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := cl.Call(ctx, "antigravity.binary.status", nil, &st); err != nil {
			t.Fatal(err)
		}
		if st.Phase == agentsvc.BinaryPhaseSucceeded && st.InstalledVersion == "1.5.11" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.Phase != agentsvc.BinaryPhaseSucceeded || !st.ManagedInstalled || st.InstalledVersion != "1.5.11" {
		t.Fatalf("expected installed 1.5.11 over RPC, got %+v", st)
	}

	if _, err := cl.Call(ctx, "antigravity.binary.uninstall", nil, &st); err != nil {
		t.Fatalf("antigravity.binary.uninstall: %v", err)
	}
	if st.Installed || st.ManagedInstalled || st.CanRemoveManaged {
		t.Fatalf("expected uninstalled state over RPC, got %+v", st)
	}

	evMu.Lock()
	gotEvents := len(events)
	evMu.Unlock()
	if gotEvents == 0 {
		t.Fatalf("expected antigravity_binary_changed WebSocket events")
	}
}

func TestAntigravityRuntimeAuthModelsAndSessionRPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	agyBin := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.11\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	stateDir := t.TempDir()
	sockPath := filepath.Join(stateDir, "srv-runtime.sock")

	connFactory := func(ctx context.Context, _ agentsvc.AntigravitySpawnSpec) (agentsvc.AntigravityStdioPipes, error) {
		stdinR, stdinW := io.Pipe()
		stdoutR, stdoutW := io.Pipe()
		stderrR, stderrW := io.Pipe()
		done := make(chan struct{})
		var once sync.Once
		closeAll := func() error {
			once.Do(func() {
				_ = stdinR.Close()
				_ = stdoutW.Close()
				_ = stderrW.Close()
				close(done)
			})
			return nil
		}
		go func() {
			defer closeAll()
			buf := make([]byte, 64*1024)
			var rem string
			for {
				n, rErr := stdinR.Read(buf)
				if n > 0 {
					rem += string(buf[:n])
					for {
						idx := bytes.IndexByte([]byte(rem), '\n')
						if idx < 0 {
							break
						}
						line := rem[:idx]
						rem = rem[idx+1:]
						var req struct {
							ID     int64  `json:"id"`
							Method string `json:"method"`
						}
						if json.Unmarshal([]byte(line), &req) != nil {
							continue
						}
						var res any
						switch req.Method {
						case "initialize":
							res = map[string]any{
								"protocolVersion": 1,
								"agentCapabilities": map[string]any{
									"loadSession":         true,
									"sessionCapabilities": map[string]any{"resume": map[string]any{}},
									"auth":                map[string]any{"logout": map[string]any{}},
								},
								"agentInfo":   map[string]any{"name": "Antigravity ACP Server", "version": "1.5.11"},
								"authMethods": []map[string]any{{"id": "gemini-api-key", "name": "Gemini API Key"}},
							}
						case "authenticate", "logout", "session/close":
							res = map[string]any{}
						case "session/new", "session/set_model", "session/set_config_option":
							res = map[string]any{
								"sessionId": "rpc-agy-sess-1",
								"configOptions": []map[string]any{
									{
										"id":           "model",
										"category":     "model",
										"type":         "select",
										"currentValue": "gemini-4-carbon",
										"options": []map[string]any{
											{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"},
										},
									},
									{
										"id":           "thought_level",
										"category":     "thought_level",
										"type":         "select",
										"currentValue": "high",
										"options": []map[string]any{
											{"value": "low", "name": "Low"},
											{"value": "high", "name": "High"},
										},
									},
								},
							}
						default:
							res = map[string]any{}
						}
						raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
						_, _ = stdoutW.Write(append(raw, '\n'))
					}
				}
				if rErr != nil {
					return
				}
			}
		}()
		return agentsvc.AntigravityStdioPipes{
			Stdin:         stdinW,
			Stdout:        stdoutR,
			Stderr:        stderrR,
			ServerVersion: "1.5.11",
			Wait:          func() error { <-done; return nil },
			Kill:          closeAll,
		}, nil
	}

	resolved, err := ResolveConfig(Config{
		StateDir:               stateDir,
		SocketPath:             sockPath,
		AntigravityConnFactory: connFactory,
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-errCh
	})

	sockDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(sockDeadline) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu         sync.Mutex
		statusEvents []agentsvc.AntigravityStatus
	)
	cl, _, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "agy-runtime-rpc-test",
		AutoStart:   false,
		OnEvent: func(ev SequencedEvent) {
			if ev.Type == "antigravity_status_changed" {
				var st agentsvc.AntigravityStatus
				if json.Unmarshal(ev.Data, &st) == nil {
					evMu.Lock()
					statusEvents = append(statusEvents, st)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var st agentsvc.AntigravityStatus
	if _, err := cl.Call(ctx, "antigravity.status", nil, &st); err != nil {
		t.Fatalf("antigravity.status: %v", err)
	}
	if !st.Installed || st.Account.SignedIn {
		t.Fatalf("unexpected initial antigravity.status: %+v", st)
	}

	if _, err := cl.Call(ctx, "antigravity.auth.configure", map[string]any{
		"method":  agentsvc.AntigravityAuthGeminiAPIKey,
		"api_key": "AIzaSyRPCTestKey",
	}, &st); err != nil {
		t.Fatalf("antigravity.auth.configure: %v", err)
	}
	if !st.Account.SignedIn || !st.AuthConfig.HasAPIKey || st.AuthConfig.APIKey != "" {
		t.Fatalf("expected signed-in redacted status, got %+v", st)
	}

	if _, err := cl.Call(ctx, "antigravity.models.refresh", nil, &st); err != nil {
		t.Fatalf("antigravity.models.refresh: %v", err)
	}
	if len(st.Models) != 1 || st.Models[0].Model != "gemini-4-carbon" {
		t.Fatalf("unexpected refreshed models over RPC: %+v", st.Models)
	}

	repoDir := t.TempDir()
	var projOut struct {
		Project agentsvc.Project `json:"project"`
	}
	if _, err := cl.Call(ctx, "agent.project.add", map[string]any{
		"name":      "RPC Agy Proj",
		"root_path": repoDir,
	}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	var sessOut struct {
		Session agentsvc.Session `json:"session"`
	}
	if _, err := cl.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projOut.Project.ID,
		"title":      "RPC Agy Session",
		"engine":     agentsvc.EngineAntigravity,
		"model":      "gemini-4-carbon",
		"effort":     "high",
	}, &sessOut); err != nil {
		t.Fatalf("agent.session.create(antigravity): %v", err)
	}
	if sessOut.Session.EffectiveEngine() != agentsvc.EngineAntigravity {
		t.Fatalf("session engine = %q, want antigravity", sessOut.Session.EffectiveEngine())
	}
	if sessOut.Session.RuntimeMode != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("new Antigravity session runtime mode = %q, want full access", sessOut.Session.RuntimeMode)
	}

	var syncOut struct {
		Imported int `json:"imported"`
	}
	if _, err := cl.Call(ctx, "antigravity.session.sync_external", map[string]any{
		"project_id": projOut.Project.ID,
	}, &syncOut); err != nil {
		t.Fatalf("antigravity.session.sync_external: %v", err)
	}

	if _, err := cl.Call(ctx, "antigravity.auth.logout", nil, &st); err != nil {
		t.Fatalf("antigravity.auth.logout: %v", err)
	}
	if st.Account.SignedIn {
		t.Fatalf("expected signed out after antigravity.auth.logout, got %+v", st)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		n := len(statusEvents)
		evMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	evMu.Lock()
	gotStatusEvents := len(statusEvents)
	evMu.Unlock()
	if gotStatusEvents == 0 {
		t.Fatal("expected antigravity_status_changed WebSocket events")
	}
}
