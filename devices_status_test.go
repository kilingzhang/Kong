package main

import (
	"context"
	"errors"
	"image/color"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/testpreview"
)

// startPingTestServer runs an isolated kongd server and returns a live client.
func startPingTestServer(t *testing.T) *kongd.Client {
	t.Helper()
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")
	dir, err := os.MkdirTemp("/tmp", "kong-ping-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := kongd.Config{
		StateDir:   dir,
		SocketPath: filepath.Join(dir, "s.sock"),
		Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := kongd.Status(context.Background(), cfg); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	client, _, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:      kongd.Config{StateDir: dir},
		Endpoint:    cfg.Endpoint,
		ClientLabel: "kong-ping-test",
		ClientKind:  "test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect test server: %v", err)
	}
	t.Cleanup(func() { client.Close(context.Background()) })
	return client
}

func TestMeasureRemotePingRoundTrip(t *testing.T) {
	client := startPingTestServer(t)

	rttMs, err := measureRemotePing(context.Background(), client)
	if err != nil {
		t.Fatalf("measure ping: %v", err)
	}
	if rttMs < 0 || rttMs > 5000 {
		t.Fatalf("implausible local round trip: %d ms", rttMs)
	}
}

func TestPingRemoteHostRefreshesLatency(t *testing.T) {
	client := startPingTestServer(t)
	a := newApp()
	a.hub.conns["remote-mac"] = &serverConnState{
		record:    kongd.HostRecord{ID: "remote-mac", Label: "remote-mac"},
		client:    client,
		connected: true,
		gen:       7,
		rttMs:     567,
	}

	a.pingRemoteHost("remote-mac")
	conn, _ := a.remoteConnSnapshot("remote-mac")
	if !conn.pinging {
		t.Fatal("ping did not mark the host as probing")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, _ = a.remoteConnSnapshot("remote-mac")
		if !conn.pinging {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conn.pinging {
		t.Fatal("ping never completed")
	}
	if conn.pingErr != "" {
		t.Fatalf("ping failed: %s", conn.pingErr)
	}
	if conn.rttMs <= 0 || conn.rttMs == 567 {
		t.Fatalf("latency not refreshed from the live round trip: %d ms", conn.rttMs)
	}
}

func TestApplyRemoteHostPingUpdatesLatency(t *testing.T) {
	a := newApp()
	a.hub.conns["remote-mac"] = &serverConnState{
		connected:      true,
		gen:            3,
		pinging:        true,
		rttMs:          567,
		irohPathKind:   "relay",
		activeRouteIdx: 0,
		routes:         []endpointRouteState{{Endpoint: "p2p://test", Transport: "p2p", Active: true, IrohPathKind: "relay"}},
	}

	a.applyRemoteHostPing("remote-mac", 3, 42, "direct", nil)
	conn, _ := a.remoteConnSnapshot("remote-mac")
	if conn.rttMs != 42 || conn.pinging || conn.pingErr != "" || conn.irohPathKind != "direct" {
		t.Fatalf("ping result not applied: %+v", conn)
	}
	if len(conn.routes) != 1 || conn.routes[0].IrohPathKind != "direct" || conn.routes[0].RTTMs != 42 {
		t.Fatalf("active route ping/iroh metadata not updated: %+v", conn.routes)
	}

	a.hub.conns["remote-mac"].pinging = true
	a.applyRemoteHostPing("remote-mac", 3, 1, "", errors.New("i/o timeout"))
	conn, _ = a.remoteConnSnapshot("remote-mac")
	if conn.pingErr != "i/o timeout" || conn.rttMs != 42 || conn.pinging {
		t.Fatalf("ping failure not recorded: %+v", conn)
	}

	a.hub.conns["remote-mac"].pinging = true
	a.applyRemoteHostPing("remote-mac", 4, 5, "relay", nil)
	conn, _ = a.remoteConnSnapshot("remote-mac")
	if conn.rttMs != 42 || !conn.pinging || conn.irohPathKind != "direct" {
		t.Fatalf("stale generation must not apply: %+v", conn)
	}
}

func TestRemoteHostStatusDotShowsLatencyAndPings(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	a := newApp()
	a.prefs.Interface.Language = "en"
	host := kongd.HostRecord{ID: "remote-mac", Label: "remote-mac", Endpoints: []string{"https://remote-mac.ts.test"}}
	a.hub.hosts = []kongd.HostRecord{host}
	a.hub.conns["remote-mac"] = &serverConnState{
		record:         host,
		connected:      true,
		gen:            1,
		rttMs:          567,
		activeEndpoint: "https://remote-mac.ts.test",
		transportKind:  "tailscale",
	}

	view := func(c *ui.Context) {
		p := uiColors(c.Theme().Dark)
		_, _, card, _, _, _, _, _ := settingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Padding(20, 16).Children(func() {
			a.remoteHostsSettings(c, p, card)
		})
	}
	tt := testpreview.NewTester(t, view, 900, 480)
	tt.Frame()

	if !tt.HasText("567 ms") {
		t.Fatalf("expected latency text next to the status dot, got %v", tt.Texts())
	}
	if tt.HasText("Connected") {
		t.Fatalf("status dot should replace the Connected label, got %v", tt.Texts())
	}
	dot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · Ping and refresh latency")
	if !ok {
		t.Fatalf("missing ping dot button, got %v", tt.Texts())
	}
	if dot.Bounds.W < 16 || dot.Bounds.H < 16 {
		t.Fatalf("ping dot hit target too small: %+v", dot.Bounds)
	}
	if err := tt.Click("remote-mac · Ping and refresh latency"); err != nil {
		t.Fatalf("click ping dot: %v", err)
	}
	assertDotColor(t, tt, dot.Bounds, uiColors(false).Success)

	saveSnapshot(t, tt, "remote-hosts-status-dot")

	tt.SetDark(true)
	tt.Frame()
	darkDot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · Ping and refresh latency")
	if !ok {
		t.Fatalf("missing ping dot button in dark theme, got %v", tt.Texts())
	}
	assertDotColor(t, tt, darkDot.Bounds, uiColors(true).Success)
	saveSnapshot(t, tt, "remote-hosts-status-dot-dark")
	tt.SetDark(false)

	// A host that drops offline turns the dot red and names the state again.
	a.hub.conns["remote-mac"].connected = false
	a.hub.conns["remote-mac"].lastErr = "connection refused"
	tt.Frame()
	if !tt.HasText("Offline") {
		t.Fatalf("expected Offline label for a disconnected host, got %v", tt.Texts())
	}
	offlineDot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · "+a.msg().RemoteRetry())
	if !ok {
		t.Fatalf("missing reconnect dot button, got %v", tt.Texts())
	}
	assertDotColor(t, tt, offlineDot.Bounds, uiColors(false).Danger)
	saveSnapshot(t, tt, "remote-hosts-status-dot-offline")
}

func assertDotColor(t *testing.T, tt *testpreview.Tester, bounds ui.Rect, want ui.Color) {
	t.Helper()
	got := tt.Image().RGBAAt(int(bounds.X+bounds.W/2), int(bounds.Y+bounds.H/2))
	if got != (color.RGBA{R: want.R, G: want.G, B: want.B, A: 255}) {
		t.Fatalf("status dot color = %+v, want %+v", got, want)
	}
}

func saveSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
