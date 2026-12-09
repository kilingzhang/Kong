package kit

import (
	"testing"

	"kong/locales"
)

func TestTransportBadgeTextNamesLinkPaths(t *testing.T) {
	tx := locales.In("en")
	for kind, want := range map[string]string{
		"lan":     tx.RemoteTransportLANDirect(),
		"direct":  tx.RemoteTransportInternetDirect(),
		"tailnet": "Tailscale",
		"relay":   tx.RemoteTransportRelay(),
		"ssh":     "SSH",
		"local":   tx.HostLocalLabel(),
		"":        "",
	} {
		if got := TransportBadgeText(tx, kind); got != want {
			t.Errorf("TransportBadgeText(%q) = %q, want %q", kind, got, want)
		}
	}
	if !IsRelayPath("relay") || IsRelayPath("direct") {
		t.Fatal("IsRelayPath must match only the relay path")
	}
}

func TestLinkSummaryText(t *testing.T) {
	tx := locales.In("en")
	cases := []struct {
		path      string
		rtt, loss int64
		want      string
	}{
		{"tailnet", 45, 0, "Tailscale · 45 ms"},
		{"relay", 180, 13, tx.RemoteTransportRelay() + " · 180 ms · " + tx.ConnMonitorLossFmt("1.3")},
		{"direct", 0, 0, tx.RemoteTransportInternetDirect()},
		{"lan", 3, 0, tx.RemoteTransportLANDirect() + " · 3 ms"},
		{"", 12, 0, "12 ms"},
	}
	for _, c := range cases {
		if got := LinkSummaryText(tx, c.path, c.rtt, c.loss); got != c.want {
			t.Errorf("LinkSummaryText(%q, %d, %d) = %q, want %q", c.path, c.rtt, c.loss, got, c.want)
		}
	}
	if LinkStateText(tx, "update_required") != tx.RemoteStatusNeedsUpdate() || LinkStateText(tx, "restarting") != tx.RemoteStatusRestarting() || LinkStateText(tx, "up") != "" {
		t.Fatal("LinkStateText must name only restarting and update_required")
	}
}
