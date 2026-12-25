package gateway_test

import (
	"context"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A file that only the second computer has stays there while the first one is
// asked again, and the first "not there" draws the windows again, since only
// then the second one is asked.
func TestPathOnEitherKeepsItsAnswerWhileAskingAgain(t *testing.T) {
	const second, path = "host:mac", "/tmp/trial/picture.png"
	for name, first := range map[string]error{
		"not there":     nil,
		"no such paths": kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~"),
	} {
		t.Run(name, func(t *testing.T) {
			rt := gateway.NewRuntime()
			p := prefs.Default()
			host := &stubGatewayHost{}
			cache := &gateway.FSCacheState{}
			mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: host, FSCache: cache})
			var during func()
			cli := &stubGatewayClient{hostID: "hostid:gw", connected: true, callFn: func(_ context.Context, nodeID, method string, _ any, out any) error {
				if method != "fs.stat" {
					return nil
				}
				if nodeID == second {
					*out.(*kongrpc.FSStatOutput) = kongrpc.FSStatOutput{Exists: true, Kind: "image", Path: path}
					return nil
				}
				if during != nil {
					during()
				}
				return first
			}}
			mgr.ApplyConnectedGateway(cli, kongrpc.BootstrapOutput{
				ServerStatus: kongproto.ServerStatus{HostID: "hostid:gw", InstanceID: "inst-gw"},
				MeshNodes:    []kongrpc.MeshNodeSummary{{ID: second, HostID: "hostid:mac", Label: "Mac", Online: true, LinkState: "up"}},
			}, "gw", "WinPC", "relay", 40)

			drawn := host.invalidateCt
			mgr.AgentCachedPathForServer(gateway.LocalServerID, path)
			if host.invalidateCt == drawn {
				t.Error("the first answer does not draw the windows again")
			}
			if got, _, pending := mgr.PathOnEither(gateway.LocalServerID, second, path); got != second || pending {
				t.Fatalf("the file is looked for on %q, pending=%v", got, pending)
			}

			cache.RemoteCodeLinkStatCache[path].NextCheckAt = time.Now().Add(-time.Second)
			asked := false
			during = func() {
				during, asked = nil, true
				if got, _, pending := mgr.PathOnEither(gateway.LocalServerID, second, path); got != second || pending {
					t.Errorf("while asking again it is looked for on %q, pending=%v", got, pending)
				}
			}
			mgr.PathOnEither(gateway.LocalServerID, second, path)
			if !asked {
				t.Error("the first computer was not asked again")
			}
		})
	}
}
