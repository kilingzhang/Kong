package gateway_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

// The phone moves only to another of the user's computers: those last seen
// online first, then the ones it used most recently. The computer it has,
// phones, and computers that said they stopped, sleep, or went offline are
// never tried (docs/specs/devices.md 3.10).
func TestIngressAlternativesOrderAndSkips(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	card := func(seed, platform string, state kongproto.NodePresenceState) *kongproto.NodeCard {
		c := kongproto.NodeCard{HostID: "host-" + seed, Platform: platform, UpdatedAtMs: now.UnixMilli()}
		c.Channels.P2P.EndpointID = strings.Repeat(seed, 32)
		c.Presence = kongproto.NodePresence{State: state, HeartbeatAtMs: now.UnixMilli()}
		return &c
	}
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	for _, gw := range []gateway.BootstrapGateway{
		{ID: "cur", Endpoints: []string{testDeviceEP("a1")}, LastConnected: 999},
		{ID: "old", Endpoints: []string{testDeviceEP("b2")}, LastConnected: 500},
		{ID: "recent", Endpoints: []string{testDeviceEP("c3")}, LastConnected: 900},
		{ID: "online", HostID: "host-d4", Card: card("d4", "darwin", kongproto.NodePresenceOnline), LastConnected: 1},
		{ID: "asleep", HostID: "host-e5", Card: card("e5", "darwin", kongproto.NodePresenceSleeping), LastConnected: 2000},
		{ID: "stopped", HostID: "host-f6", Card: card("f6", "windows", kongproto.NodePresenceStopped)},
		{ID: "phone", HostID: "host-a7", Card: card("a7", "ios", kongproto.NodePresenceOnline)},
		{ID: "same-key", Endpoints: []string{testDeviceEP("c3")}, LastConnected: 10},
		{ID: "no-key", Label: "Old pairing"},
	} {
		if err := store.Put(gw); err != nil {
			t.Fatal(err)
		}
	}
	rt := gateway.Runtime{BootstrapStore: store}
	preferences := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &preferences, Host: &stubGatewayHost{}})

	var got []string
	for _, gw := range mgr.IngressAlternatives("cur", now) {
		got = append(got, gw.ID)
	}
	if want := []string{"online", "recent", "old"}; !slices.Equal(got, want) {
		t.Fatalf("alternatives = %v, want %v", got, want)
	}

	// A heartbeat that went stale is no longer "online", but the
	// computer is still worth dialing after the fresh ones.
	got = got[:0]
	for _, gw := range mgr.IngressAlternatives("cur", now.Add(time.Hour)) {
		got = append(got, gw.ID)
	}
	if want := []string{"recent", "old", "online"}; !slices.Equal(got, want) {
		t.Fatalf("alternatives an hour later = %v, want %v", got, want)
	}
}
