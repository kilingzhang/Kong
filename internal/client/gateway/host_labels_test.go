package gateway_test

import (
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

func TestRemoteHostsSnapshotStripsKongPrefixAndFallsBackWhenGeneric(t *testing.T) {
	rt := gateway.NewRuntime()
	rt.Hosts = []kongproto.HostRecord{
		{
			ID:     "host:remote",
			HostID: "hostid:remote",
			Label:  "Kong-dev-remote",
			Card: &kongproto.NodeCard{
				Label:        "Kong-dev-remote",
				Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
			},
		},
		{
			ID:     "host:studio",
			HostID: "hostid:studio",
			Label:  "Kong",
			Card: &kongproto.NodeCard{
				Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
			},
		},
	}
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Srv:   &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "hostid:self"}},
		Prefs: &p,
		Host:  &stubGatewayHost{desktop: true},
	})
	hosts := mgr.RemoteHostsSnapshot()
	if len(hosts) != 2 {
		t.Fatalf("remote hosts = %d, want 2", len(hosts))
	}
	if got := hosts[0].Label; got != "dev-remote" {
		t.Fatalf("hosts[0].Label = %q, want dev-remote", got)
	}
	if got := hosts[1].Label; got != "studio-pc" {
		t.Fatalf("hosts[1].Label = %q, want studio-pc", got)
	}
}
