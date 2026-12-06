package devices

import (
	"slices"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/locales"
)

func TestMergeRemoteHostRouteListMapsSubnetRouteToLANChannel(t *testing.T) {
	d := New(&fakeHost{})
	rec := kongproto.HostRecord{Endpoints: []string{"https://192.168.50.20:8421"}}
	conn := RemoteConnInfo{
		Routes: []RouteEndpointState{{
			Endpoint:     "https://192.168.50.20:8421",
			Transport:    "tailscale",
			SubnetRouted: true,
		}},
		ChannelStatuses: []meshconn.ChannelStatus{{
			Channel: meshconn.ChannelLAN,
			Active:  true,
			RTTMs:   12,
		}},
	}

	routes, extra := d.mergeRemoteHostRouteList(rec, conn)
	if len(routes) != 1 || len(extra) != 0 {
		t.Fatalf("routes = %d extra = %d, want 1 and 0", len(routes), len(extra))
	}
	if !routes[0].Active || routes[0].RTTMs != 12 {
		t.Fatalf("route = %+v, want active LAN channel with 12ms", routes[0])
	}
	if !routes[0].SubnetRouted {
		t.Fatal("subnet flag was lost")
	}
}

func TestMergeRemoteHostRouteListClearsStaleActiveRoute(t *testing.T) {
	d := New(&fakeHost{})
	rec := kongproto.HostRecord{Endpoints: []string{"https://mac.tailnet.ts.net:8421"}}
	conn := RemoteConnInfo{
		Routes: []RouteEndpointState{{
			Endpoint:  "https://mac.tailnet.ts.net:8421",
			Transport: "tailscale",
			Active:    true,
		}},
		ChannelStatuses: []meshconn.ChannelStatus{{
			Channel: meshconn.ChannelP2P,
			Active:  true,
			RTTMs:   18,
		}},
	}

	routes, extra := d.mergeRemoteHostRouteList(rec, conn)
	if len(routes) != 1 || routes[0].Active {
		t.Fatalf("stale tailscale route stayed active: %+v", routes)
	}
	if len(extra) != 1 || !extra[0].Active || extra[0].Channel != meshconn.ChannelP2P {
		t.Fatalf("active P2P channel missing: %+v", extra)
	}
}

func TestRemoteRoutePolicyChannelsMapsSubnetRouteToLAN(t *testing.T) {
	rec := kongproto.HostRecord{Endpoints: []string{"https://192.168.50.20:8421"}}
	conn := RemoteConnInfo{
		Routes: []RouteEndpointState{{
			Endpoint:     "https://192.168.50.20:8421",
			Transport:    "tailscale",
			SubnetRouted: true,
		}},
	}
	got := remoteRoutePolicyChannels(rec, conn)
	want := []string{kongproto.HostRouteChannelLAN}
	if !slices.Equal(got, want) {
		t.Fatalf("remoteRoutePolicyChannels() = %v, want %v", got, want)
	}
}

func TestConnDirBadgeMarksSubnetRoutedLAN(t *testing.T) {
	tx := locales.In("en")
	routes := []string{"192.168.50.0/24", "fd00:1::/64"}
	tests := []struct {
		name      string
		addr      string
		wantLabel string
	}{
		{"url", "https://192.168.50.20:8421", tx.RemoteTransportTailscaleSubnet()},
		{"host port", "192.168.50.20:8421", tx.RemoteTransportTailscaleSubnet()},
		{"ipv6 host port", "[fd00:1::5]:8421", tx.RemoteTransportTailscaleSubnet()},
		{"local lan", "https://192.168.60.20:8421", tx.RemoteTransportLANDirect()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := kongrpc.LinkDirectionStats{
				Connected:  true,
				Transport:  "lan",
				RemoteAddr: tt.addr,
			}
			got, isRelay := connDirBadge(tx, dir, routes)
			if got != tt.wantLabel || isRelay {
				t.Fatalf("connDirBadge(%q) = (%q, %v), want (%q, false)", tt.addr, got, isRelay, tt.wantLabel)
			}
		})
	}
}
