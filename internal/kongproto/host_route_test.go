package kongproto

import "testing"

func TestNormalizeHostRoutePolicy(t *testing.T) {
	cases := []struct {
		name string
		in   HostRoutePolicy
		want HostRoutePolicy
	}{
		{name: "empty_is_auto", in: HostRoutePolicy{}, want: HostRoutePolicy{Mode: HostRouteModeAuto}},
		{name: "auto_drops_channel", in: HostRoutePolicy{Mode: HostRouteModeAuto, Channel: "p2p"}, want: HostRoutePolicy{Mode: HostRouteModeAuto}},
		{name: "fixed_lowercases", in: HostRoutePolicy{Mode: " Fixed ", Channel: " P2P "}, want: HostRoutePolicy{Mode: HostRouteModeFixed, Channel: HostRouteChannelP2P}},
		{name: "fixed_invalid_channel_is_auto", in: HostRoutePolicy{Mode: HostRouteModeFixed, Channel: "carrier-pigeon"}, want: HostRoutePolicy{Mode: HostRouteModeAuto}},
		{name: "unknown_mode_is_auto", in: HostRoutePolicy{Mode: "prefer", Channel: "lan"}, want: HostRoutePolicy{Mode: HostRouteModeAuto}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeHostRoutePolicy(tc.in); got != tc.want {
				t.Fatalf("NormalizeHostRoutePolicy(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestHostRoutePolicyFixedChannel(t *testing.T) {
	if got := (HostRoutePolicy{Mode: HostRouteModeAuto, Channel: "relay"}).FixedChannel(); got != "" {
		t.Fatalf("auto policy must not pin a channel, got %q", got)
	}
	if got := (HostRoutePolicy{Mode: HostRouteModeFixed, Channel: HostRouteChannelTailscale}).FixedChannel(); got != HostRouteChannelTailscale {
		t.Fatalf("fixed policy channel = %q, want tailscale", got)
	}
}

func TestNormalizeHostP2PPolicy(t *testing.T) {
	if got := NormalizeHostP2PPolicy(HostP2PPolicy{Mode: "weird"}); got.Mode != HostP2PRouteModeAuto {
		t.Fatalf("unknown P2P mode must normalize to auto, got %+v", got)
	}
	got := NormalizeHostP2PPolicy(HostP2PPolicy{Mode: HostP2PRouteModeRelayOnly, RelayURL: "  https://relay.example:7842/  "})
	if got.Mode != HostP2PRouteModeRelayOnly || got.RelayURL != "https://relay.example:7842/" {
		t.Fatalf("relay_only policy = %+v", got)
	}
	if !got.RelayOnly() {
		t.Fatalf("relay_only policy must report RelayOnly")
	}
	if (HostP2PPolicy{Mode: HostP2PRouteModeAuto}).RelayOnly() {
		t.Fatalf("auto policy must not report RelayOnly")
	}
}
