//go:build !ios && !android

package agentinspect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestInspectRemoteHostOfflineFallbackAndRedaction(t *testing.T) {
	stateDir := t.TempDir()

	// Empty state dir with stopped daemon must succeed with backend="offline".
	out, err := captureStdout(t, func() error {
		return Run(context.Background(), []string{"remotehost", "--state-dir", stateDir, "--json"})
	})
	if err != nil {
		t.Fatalf("inspect remotehost offline empty: %v", err)
	}
	var rep kongproto.RemoteHostDoctorReport
	if uErr := json.Unmarshal([]byte(out), &rep); uErr != nil {
		t.Fatalf("unmarshal offline JSON: %v\nraw=%s", uErr, out)
	}
	if rep.Backend != "offline" || !rep.GuardHealthy || rep.PortForwardReady || rep.ActiveSessions != 0 || rep.ActiveLeases != 0 {
		t.Fatalf("unexpected empty offline report: %+v", rep)
	}

	// Persisted remotehost.json with sensitive fields/identities must stay redacted;
	// privacy-recovery.json left on disk must mark guard_healthy=false.
	settingsPayload := `{
  "allow_local_screen_view": true,
  "privacy_auto_mode": "curtain",
  "prompted_identities": {
    "app.kong.server@TEAMID": {"screen_recording": true}
  },
  "secret_token": "Bearer super-secret-token-value",
  "password": "hunter2-password",
  "local_ip": "192.168.1.44"
}`
	if err := os.WriteFile(filepath.Join(stateDir, "remotehost.json"), []byte(settingsPayload), 0o600); err != nil {
		t.Fatal(err)
	}
	recoveryPayload := `{
  "pid": 43210,
  "state_dir": "/Users/sensitive/Library/Application Support/Kong",
  "mode": "curtain",
  "host_muted": true
}`
	if err := os.WriteFile(filepath.Join(stateDir, "privacy-recovery.json"), []byte(recoveryPayload), 0o600); err != nil {
		t.Fatal(err)
	}

	out2, err := captureStdout(t, func() error {
		return Run(context.Background(), []string{"remotehost", "--state-dir", stateDir, "--json"})
	})
	if err != nil {
		t.Fatalf("inspect remotehost offline with files: %v", err)
	}
	var rep2 kongproto.RemoteHostDoctorReport
	if uErr := json.Unmarshal([]byte(out2), &rep2); uErr != nil {
		t.Fatalf("unmarshal offline JSON 2: %v", uErr)
	}
	if rep2.Backend != "offline" || rep2.GuardHealthy {
		t.Fatalf("expected backend=offline and guard_healthy=false with leftover privacy-recovery.json, got %+v", rep2)
	}
	for _, forbidden := range []string{"super-secret-token-value", "hunter2-password", "192.168.1.44", "/Users/sensitive", "TEAMID", "43210"} {
		if strings.Contains(out2, forbidden) {
			t.Fatalf("offline inspect leaked %q: %s", forbidden, out2)
		}
	}
}

func TestInspectRemoteHostLiveUnixDaemonRPC(t *testing.T) {
	// Keep temp path short for macOS sun_path limit.
	stateDir, err := os.MkdirTemp("/tmp", "kong-insp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", func(w http.ResponseWriter, r *http.Request) {
		ws, uErr := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if uErr != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, rErr := ws.ReadMessage(); rErr != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			APIRevision: kongproto.CurrentAPIRevision,
			Client:      &kongproto.WelcomeClient{ID: "cli-inspect", ReconnectToken: "rt-inspect"},
		})
		_ = ws.WriteText(welcome)
		for {
			_, raw, rErr := ws.ReadMessage()
			if rErr != nil {
				return
			}
			var req kongproto.RequestMessage
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			if req.Method == "remotehost.doctor" {
				payload, _ := json.Marshal(kongproto.RemoteHostDoctorReport{
					Platform:        "darwin",
					Backend:         "darwin",
					Permissions:     map[string]string{"screen_recording": "granted", "accessibility": "granted"},
					HardwareEncoder: "videotoolbox",
					Capabilities: kongproto.RemoteHostCapabilities{
						HEVC: true, Chroma444: true, HDR: true, ZeroCopy: true, VirtualDisplay: true,
					},
					PrivacyModes:     []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff, kongproto.RemoteHostPrivacyCurtain},
					PortForwardReady: true,
					GuardHealthy:     true,
					ActiveSessions:   2,
					ActiveLeases:     1,
				})
				resp, _ := json.Marshal(kongproto.ResponseMessage{
					Type: "response", ID: req.ID, Seq: 1, Payload: payload,
				})
				_ = ws.WriteText(resp)
			}
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	out, err := captureStdout(t, func() error {
		return Run(context.Background(), []string{"remotehost", "--state-dir", stateDir, "--json"})
	})
	if err != nil {
		t.Fatalf("inspect remotehost live: %v", err)
	}
	var rep kongproto.RemoteHostDoctorReport
	if uErr := json.Unmarshal([]byte(out), &rep); uErr != nil {
		t.Fatalf("unmarshal live JSON: %v", uErr)
	}
	if rep.Backend != "darwin" || rep.HardwareEncoder != "videotoolbox" || !rep.Capabilities.VirtualDisplay || rep.ActiveSessions != 2 || rep.ActiveLeases != 1 {
		t.Fatalf("unexpected live doctor report: %+v", rep)
	}
}

func TestInspectRemoteHostUsageValidation(t *testing.T) {
	err := Run(context.Background(), []string{"remotehost", "unexpected-arg"})
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("expected ErrUsage for extra positional arg, got %v", err)
	}
}
