package gateway_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func twoDevices() kongproto.DevicesListOutput {
	self, other := strings.Repeat("1a", 32), strings.Repeat("2b", 32)
	return kongproto.DevicesListOutput{Self: self, Devices: []kongproto.DeviceEntry{
		{Key: self, Name: "Studio", Kind: "darwin"},
		{Key: other, Name: "Laptop", Kind: "darwin"},
	}}
}

func waitForDevices(t *testing.T, mgr *gateway.Manager, how string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(mgr.DevicesSnapshot().Devices) != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("%s: the window knows %+v, want both devices", how, mgr.DevicesSnapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A window that opens on a computer knows the user's devices without
// waiting for one of them to change: no event brings the list by itself.
func TestOpeningTheWindowLoadsTheDevices(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if method, isCall := strings.CutPrefix(r.URL.Path, kongproto.RPCPathPrefix); isCall {
			if method == kongproto.DevicesListMethod {
				_ = json.NewEncoder(w).Encode(twoDevices())
				return
			}
			_, _ = w.Write([]byte("{}"))
			return
		}
		var open kongproto.EventsOpen
		_ = json.NewDecoder(r.Body).Decode(&open)
		send := func(frame any) {
			line, _ := json.Marshal(frame)
			_, _ = w.Write(append(line, '\n'))
		}
		send(kongproto.EventsWelcome{Type: kongproto.EventsFrameWelcome, ClientID: open.ClientID, Epoch: "one", Seq: 1, Bootstrap: true})
		reply, _ := json.Marshal(kongrpc.BootstrapOutput{
			ClientID:     open.ClientID,
			ServerStatus: kongproto.ServerStatus{HostID: "studio", InstanceID: "one"},
			Hosts:        []kongproto.HostRecord{{ID: "laptop", HostID: "laptop", Label: "Laptop"}},
		})
		send(kongproto.EventsBootstrap{Type: kongproto.EventsFrameBootstrap, Reply: reply})
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	// Not t.TempDir: the window writes there in the background, and the path
	// of a Unix socket must stay short.
	dir, err := os.MkdirTemp("/tmp", "kong-devices-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	if server.Listener, err = net.Listen("unix", sock); err != nil {
		t.Fatal(err)
	}
	server.Start()
	t.Cleanup(server.Close)

	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT: &rt, Srv: &gateway.ServerRuntime{Cfg: daemonctl.Config{StateDir: dir}}, Prefs: &p, Host: &stubGatewayHost{desktop: true},
	})
	cli, err := kongrpc.ConnectControl(t.Context(), kongrpc.ClientOptions{
		Endpoint:    "unix://" + sock,
		Link:        meshconn.LocalLink(sock),
		ClientKind:  "app",
		Bootstrap:   func() kongrpc.BootstrapInput { return kongrpc.BootstrapInput{} },
		OnBootstrap: mgr.OnServerBootstrap,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cli.Abandon)
	waitForDevices(t, mgr, "after opening")
}

// A phone's session, and any session whose computer restarted, load the
// list too.
func TestEveryConnectLoadsTheDevices(t *testing.T) {
	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: &stubGatewayHost{}})
	forget := func() {
		rt.Mu.Lock()
		rt.Devices = kongproto.DevicesListOutput{}
		rt.Mu.Unlock()
	}
	gw := &stubGatewayClient{hostID: "hostid:gw", connected: true, callFn: func(_ context.Context, _, method string, _, out any) error {
		if list, ok := out.(*kongproto.DevicesListOutput); ok && method == kongproto.DevicesListMethod {
			*list = twoDevices()
		}
		return nil
	}}
	mgr.ApplyConnectedGateway(gw, kongrpc.BootstrapOutput{ServerStatus: kongproto.ServerStatus{InstanceID: "one"}}, "gw-1", "Studio", "lan", 4)
	waitForDevices(t, mgr, "after connecting")

	forget()
	mgr.ApplyResetBootstrap(kongrpc.BootstrapOutput{ServerStatus: kongproto.ServerStatus{InstanceID: "two"}})
	waitForDevices(t, mgr, "after a restart")
}
