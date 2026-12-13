package main

import (
	"testing"

	"kong/internal/client/gateway"
)

// A host card shows one status: connected wins over a connect still marked
// in flight, and a host that is not connected yet shows as connecting.
func TestMobileHostCardConnectedIsNotConnecting(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		connected, connecting      bool
		wantOnline, wantConnecting bool
	}{
		{name: "connected and marked connecting", connected: true, connecting: true, wantOnline: true},
		{name: "connecting", connecting: true, wantConnecting: true},
		{name: "offline"},
	} {
		item := buildMobileHostCard(mobileHostCardInput{
			id:   "host-1",
			conn: gateway.ServerConnState{Connected: tc.connected, Connecting: tc.connecting},
		})
		if item.Online != tc.wantOnline || item.Connecting != tc.wantConnecting {
			t.Fatalf("%s: online=%v connecting=%v, want online=%v connecting=%v",
				tc.name, item.Online, item.Connecting, tc.wantOnline, tc.wantConnecting)
		}
	}
}
