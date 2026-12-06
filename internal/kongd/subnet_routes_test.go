//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"net/netip"
	"reflect"
	"testing"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

func TestAdvertisedSubnetRoutesFiltersLocalDefaultAndOffline(t *testing.T) {
	local := []netip.Prefix{netip.MustParsePrefix("10.0.0.5/24")}
	online := views.SliceOf([]netip.Prefix{
		netip.MustParsePrefix("192.168.50.0/24"),
		netip.MustParsePrefix("10.0.0.0/24"),
		netip.MustParsePrefix("0.0.0.0/0"),
		netip.MustParsePrefix("192.168.60.0/24"),
	})
	duplicate := views.SliceOf([]netip.Prefix{
		netip.MustParsePrefix("192.168.50.0/24"),
	})
	offline := views.SliceOf([]netip.Prefix{
		netip.MustParsePrefix("172.16.0.0/12"),
	})
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {Online: true, PrimaryRoutes: &online},
		key.NewNode().Public(): {Online: true, PrimaryRoutes: &duplicate},
		key.NewNode().Public(): {Online: false, PrimaryRoutes: &offline},
		key.NewNode().Public(): {Online: true},
	}}

	got := advertisedSubnetRoutes(st, local)
	want := []string{"192.168.50.0/24", "192.168.60.0/24"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("advertisedSubnetRoutes = %v, want %v", got, want)
	}
}

func TestAdvertisedSubnetRoutesEmpty(t *testing.T) {
	if got := advertisedSubnetRoutes(nil, nil); got != nil {
		t.Fatalf("nil status routes = %v, want nil", got)
	}
	empty := views.SliceOf([]netip.Prefix{})
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {Online: true, PrimaryRoutes: &empty},
	}}
	if got := advertisedSubnetRoutes(st, nil); got != nil {
		t.Fatalf("empty routes = %v, want nil", got)
	}
}
