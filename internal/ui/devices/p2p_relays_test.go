package devices

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type stubDevicesGatewayClient struct{}

func (stubDevicesGatewayClient) CallNode(context.Context, string, string, any, any) (uint64, error) {
	return 0, nil
}
func (stubDevicesGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, uint64, error) {
	return nil, 0, nil
}
func (stubDevicesGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (stubDevicesGatewayClient) DialRaw(context.Context) (net.Conn, error)     { return nil, nil }
func (stubDevicesGatewayClient) PrepareNodeHTTPRequest(*http.Request)          {}
func (stubDevicesGatewayClient) RawClient() *kongrpc.Client                    { return nil }
func (stubDevicesGatewayClient) HostID() string                                { return "hostid:self" }
func (stubDevicesGatewayClient) Endpoint() string                              { return "" }
func (stubDevicesGatewayClient) Connected() bool                               { return true }
func (stubDevicesGatewayClient) SupportsFeature(string) bool                   { return true }
func (stubDevicesGatewayClient) Close(context.Context) error                   { return nil }

func TestSyncPersonalIrohRelaysToServerPreservesServerFixedRelay(t *testing.T) {
	t.Cleanup(func() {
		meshconn.SetSharedIrohClientOptions("", false, false)
	})

	const fixedRelay = "https://relay-a.example:7842/"
	relayList := []kongproto.CustomIrohRelay{
		{ID: "r1", Name: "Relay A", URL: fixedRelay, Enabled: true},
		{ID: "r2", Name: "Relay B", URL: "https://relay-b.example:7842/", Enabled: true},
	}

	host := newFakeHost()
	host.gw = stubDevicesGatewayClient{}
	host.prefs.Network.IrohRelays = relayList
	host.prefs.Network.IrohRelaysUpdatedAtUnix = 1760000000
	// Simulate cold client start before IrohFixedRelayURL is mirrored into prefs.
	host.prefs.Network.IrohFixedRelayURL = ""

	host.localSnap = LocalServerSnapshot{
		Ops:        LocalServerOpsFlags{Connected: true},
		DraftReady: true,
		Status: kongproto.ServerStatus{
			Settings: kongproto.ServerSettings{
				IrohRelays:        relayList,
				IrohRelayURL:      meshconn.EffectiveIrohRelayCSV(relayList, ""),
				IrohFixedRelayURL: fixedRelay,
			},
		},
		Draft: kongproto.ServerSettings{
			IrohRelays:        relayList,
			IrohRelayURL:      meshconn.EffectiveIrohRelayCSV(relayList, ""),
			IrohFixedRelayURL: fixedRelay,
		},
	}

	ctrl := New(host)
	ctrl.SyncPersonalIrohRelaysToServer()

	if host.localSnap.Draft.IrohFixedRelayURL != fixedRelay {
		t.Fatalf("SyncPersonalIrohRelaysToServer wiped Draft.IrohFixedRelayURL: got %q, want %q",
			host.localSnap.Draft.IrohFixedRelayURL, fixedRelay)
	}
	if host.applySettingsCount != 0 {
		t.Fatalf("expected 0 ApplyServerSettings calls when relay lists match, got %d", host.applySettingsCount)
	}

	// When the synced relay list differs, SyncPersonalIrohRelaysToServer updates the list
	// while still keeping the server's IrohFixedRelayURL intact.
	host.localSnap.Status.Settings.IrohRelays = nil
	host.localSnap.Status.Settings.IrohRelayURL = ""
	ctrl.SyncPersonalIrohRelaysToServer()
	if host.applySettingsCount != 1 {
		t.Fatalf("expected 1 ApplyServerSettings call when relay list changed, got %d", host.applySettingsCount)
	}
	if host.localSnap.Draft.IrohFixedRelayURL != fixedRelay {
		t.Fatalf("SyncPersonalIrohRelaysToServer dropped Draft.IrohFixedRelayURL when pushing list update: got %q",
			host.localSnap.Draft.IrohFixedRelayURL)
	}
}

func TestSetPersonalIrohFixedRelayAppliesAndClears(t *testing.T) {
	t.Cleanup(func() {
		meshconn.SetSharedIrohClientOptions("", false, false)
	})

	const (
		relayA = "https://relay-a.example:7842/"
		relayB = "https://relay-b.example:7842/"
	)
	relayList := []kongproto.CustomIrohRelay{
		{ID: "r1", Name: "Relay A", URL: relayA, Enabled: true},
		{ID: "r2", Name: "Relay B", URL: relayB, Enabled: true},
	}

	host := newFakeHost()
	host.gw = stubDevicesGatewayClient{}
	host.prefs.Network.IrohRelays = relayList
	host.prefs.Network.IrohRelaysUpdatedAtUnix = 1760000000
	host.localSnap = LocalServerSnapshot{
		Ops:        LocalServerOpsFlags{Connected: true},
		DraftReady: true,
		Status: kongproto.ServerStatus{
			Settings: kongproto.ServerSettings{
				IrohRelays:   relayList,
				IrohRelayURL: meshconn.EffectiveIrohRelayCSV(relayList, ""),
			},
		},
		Draft: kongproto.ServerSettings{
			IrohRelays:   relayList,
			IrohRelayURL: meshconn.EffectiveIrohRelayCSV(relayList, ""),
		},
	}

	ctrl := New(host)
	if err := ctrl.SetPersonalIrohFixedRelay(relayA); err != nil {
		t.Fatalf("SetPersonalIrohFixedRelay(relayA): %v", err)
	}
	if got := ctrl.PersonalIrohFixedRelaySnapshot(); got != relayA {
		t.Fatalf("PersonalIrohFixedRelaySnapshot = %q, want %q", got, relayA)
	}
	if host.localSnap.Draft.IrohFixedRelayURL != relayA || host.applySettingsCount != 1 {
		t.Fatalf("expected fixed relay %q applied to draft and server, draft=%q count=%d",
			relayA, host.localSnap.Draft.IrohFixedRelayURL, host.applySettingsCount)
	}
	if host.preferencesSaved != 0 {
		t.Fatalf("expected server-owned IrohFixedRelayURL not to trigger client device-prefs save, got %d", host.preferencesSaved)
	}

	// Simulate server confirmation then clear back to auto.
	host.localSnap.Status.Settings.IrohFixedRelayURL = relayA
	if err := ctrl.SetPersonalIrohFixedRelay(""); err != nil {
		t.Fatalf("SetPersonalIrohFixedRelay(\"\"): %v", err)
	}
	if got := ctrl.PersonalIrohFixedRelaySnapshot(); got != "" {
		t.Fatalf("expected empty fixed relay after clearing, got %q", got)
	}
	if host.localSnap.Draft.IrohFixedRelayURL != "" || host.applySettingsCount != 2 {
		t.Fatalf("expected cleared draft fixed relay and 2nd ApplyServerSettings call, draft=%q count=%d",
			host.localSnap.Draft.IrohFixedRelayURL, host.applySettingsCount)
	}

	// Re-pin relayA, confirm, then disable r1 via TogglePersonalIrohRelay -> clears pinned relay.
	host.localSnap.Status.Settings.IrohFixedRelayURL = ""
	if err := ctrl.SetPersonalIrohFixedRelay(relayA); err != nil {
		t.Fatalf("SetPersonalIrohFixedRelay(relayA) 2nd time: %v", err)
	}
	host.localSnap.Status.Settings.IrohFixedRelayURL = relayA
	ctrl.TogglePersonalIrohRelay("r1", false)
	if host.localSnap.Draft.IrohFixedRelayURL != "" {
		t.Fatalf("expected disabling pinned relay to clear Draft.IrohFixedRelayURL, got %q", host.localSnap.Draft.IrohFixedRelayURL)
	}
}
