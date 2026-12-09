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

func (stubDevicesGatewayClient) CallNode(context.Context, string, string, any, any) error {
	return nil
}
func (stubDevicesGatewayClient) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, nil
}
func (stubDevicesGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (stubDevicesGatewayClient) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (stubDevicesGatewayClient) PrepareNodeHTTPRequest(*http.Request)      {}
func (stubDevicesGatewayClient) RawClient() *kongrpc.Client                { return nil }
func (stubDevicesGatewayClient) HostID() string                            { return "hostid:self" }
func (stubDevicesGatewayClient) Endpoint() string                          { return "" }
func (stubDevicesGatewayClient) Connected() bool                           { return true }
func (stubDevicesGatewayClient) SupportsFeature(string) bool               { return true }
func (stubDevicesGatewayClient) Close(context.Context) error               { return nil }

func TestSyncPersonalIrohRelaysToServerPushesOnlyChangedLists(t *testing.T) {
	relayList := []kongproto.CustomIrohRelay{
		{ID: "r1", Name: "Relay A", URL: "https://relay-a.example:7842/", Enabled: true},
		{ID: "r2", Name: "Relay B", URL: "https://relay-b.example:7842/", Enabled: true},
	}
	settings := kongproto.ServerSettings{
		IrohRelays:   relayList,
		IrohRelayURL: meshconn.EffectiveIrohRelayCSV(relayList, ""),
	}

	host := newFakeHost()
	host.gw = stubDevicesGatewayClient{}
	host.prefs.Network.IrohRelays = relayList
	host.prefs.Network.IrohRelaysUpdatedAtUnix = 1760000000
	host.localSnap = LocalServerSnapshot{
		Ops:        LocalServerOpsFlags{Connected: true},
		DraftReady: true,
		Status:     kongproto.ServerStatus{Settings: settings},
		Draft:      settings,
	}

	ctrl := New(host)
	ctrl.SyncPersonalIrohRelaysToServer()
	if host.applySettingsCount != 0 {
		t.Fatalf("expected 0 ApplyServerSettings calls when relay lists match, got %d", host.applySettingsCount)
	}

	host.localSnap.Status.Settings.IrohRelays = nil
	host.localSnap.Status.Settings.IrohRelayURL = ""
	ctrl.SyncPersonalIrohRelaysToServer()
	if host.applySettingsCount != 1 {
		t.Fatalf("expected 1 ApplyServerSettings call when relay list changed, got %d", host.applySettingsCount)
	}
}
