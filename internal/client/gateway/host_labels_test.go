package gateway_test

import (
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

func TestRemoteHostsSnapshotPrefersHostnameOverSyntheticRemoteLabel(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Hosts = []kongproto.HostRecord{{
		ID:     "host:studio",
		HostID: "hostid:studio",
		Label:  "Kong-Studio-remote",
		Card: &kongproto.NodeCard{
			Label:        "Kong-Studio-remote",
			Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
		},
	}}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: true},
	})
	hosts := mgr.RemoteHostsSnapshot()
	if len(hosts) != 1 {
		t.Fatalf("remote hosts = %d, want 1", len(hosts))
	}
	if got := hosts[0].Label; got != "studio-pc" {
		t.Fatalf("synthetic remote label resolved to %q, want hostname studio-pc", got)
	}
}
