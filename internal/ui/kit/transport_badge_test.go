package kit

import (
	"testing"

	"kong/locales"
)

func TestTransportPathBadgeMarksTailnetSubnetRoutes(t *testing.T) {
	tx := locales.In("en")
	tests := []struct {
		name         string
		tsRelay      string
		tsDirect     string
		connected    bool
		subnetRouted bool
		want         string
		wantRelay    bool
	}{
		{"subnet direct", "", "192.168.50.20", true, true, tx.RemoteTransportTailscaleSubnet(), false},
		{"subnet derp", "sfo", "", true, true, tx.RemoteTransportTailscaleSubnetDERPFmt("sfo"), true},
		{"direct tailnet", "", "100.64.0.3", true, false, tx.RemoteTransportTailscaleDirect(), false},
		{"direct tailnet with standby relay", "ap-east", "100.64.0.3", true, false, tx.RemoteTransportTailscaleDirect(), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, relay := TransportPathBadgeWithSubnet(tx, "tailscale", "direct", tt.tsRelay, tt.tsDirect, tt.connected, tt.subnetRouted)
			if got != tt.want || relay != tt.wantRelay {
				t.Fatalf("badge = (%q, %v), want (%q, %v)", got, relay, tt.want, tt.wantRelay)
			}
		})
	}
}
