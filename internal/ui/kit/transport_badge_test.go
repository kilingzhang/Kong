package kit

import (
	"testing"

	"kong/locales"
)

func TestTransportBadgeTextNamesLinkPaths(t *testing.T) {
	tx := locales.In("en")
	for kind, want := range map[string]string{
		"direct":  tx.RemoteTransportDirect(),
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
