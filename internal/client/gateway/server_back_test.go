package gateway_test

import (
	"encoding/json"
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// windowHost is the window of a computer that counts how often what waits for
// its server went out.
type windowHost struct {
	stubGatewayHost
	flushed int
}

func (h *windowHost) OnGatewayConnectedFlush() { h.flushed++ }

// PostHubUIUpdate drops what a connection attempt reports: there is no server.
func (h *windowHost) PostHubUIUpdate(func()) {}

func connectedWindow(t *testing.T) (*gateway.Manager, *gateway.ServerRuntime, *windowHost, *kongrpc.Client, kongrpc.BootstrapOutput) {
	t.Helper()
	rt := gateway.NewRuntime()
	p := prefs.Default()
	host := &windowHost{stubGatewayHost: stubGatewayHost{desktop: true}}
	// An endpoint that is no Unix socket, so nothing starts a server.
	srv := &gateway.ServerRuntime{Cfg: daemonctl.Config{StateDir: t.TempDir(), Endpoint: "http://127.0.0.1:1"}}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: srv, Prefs: &p, Host: host})
	t.Cleanup(mgr.StopLocalServerSupervisor)
	cli := &kongrpc.Client{}
	boot := kongrpc.BootstrapOutput{ServerStatus: kongproto.ServerStatus{InstanceID: "one"}}
	srv.Client, srv.Connected = cli, true
	return mgr, srv, host, cli, boot
}

// TestWhatWaitsGoesOutWhenTheStreamIsBack sends what was written while the
// events stream was away.
func TestWhatWaitsGoesOutWhenTheStreamIsBack(t *testing.T) {
	mgr, srv, host, _, _ := connectedWindow(t)
	srv.Connected = false
	mgr.ServerStreamBack()
	if !srv.Connected || host.flushed != 1 {
		t.Fatalf("connected %v, sent %d times", srv.Connected, host.flushed)
	}
}

// TestTheWindowTakesAStoppedServerBack connects anew when a server that
// somebody else stopped runs again, also long after.
func TestTheWindowTakesAStoppedServerBack(t *testing.T) {
	for name, back := range map[string]func(*gateway.Manager, *kongrpc.Client, kongrpc.BootstrapOutput){
		"with its events": func(m *gateway.Manager, _ *kongrpc.Client, _ kongrpc.BootstrapOutput) { m.ServerStreamBack() },
		"without its events": func(m *gateway.Manager, cli *kongrpc.Client, boot kongrpc.BootstrapOutput) {
			m.OnServerBootstrap(cli, boot)
		},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, srv, _, cli, boot := connectedWindow(t)
			mgr.HandleGatewayStoppingEvent(srv.Gen, json.RawMessage(`{"reason":"stopping"}`))
			if srv.Connected || srv.Connecting || !srv.ConnLife.StopRequested {
				t.Fatal("the window holds on to a stopped server")
			}
			back(mgr, cli, boot)
			if !srv.Connecting || srv.ConnLife.StopRequested {
				t.Fatalf("connecting %v, stopped %v", srv.Connecting, srv.ConnLife.StopRequested)
			}
		})
	}
}
