package gateway_test

import (
	"slices"
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestDeviceNodeCardsUseLatestMeshLabels(t *testing.T) {
	runtime := gateway.NewRuntime()
	preferences := prefs.Default()
	old := kongproto.NodeCard{HostID: "studio", Labels: []string{"old"}, UpdatedAtMs: 1}
	current := kongproto.NodeCard{HostID: "studio", Labels: []string{"current"}, UpdatedAtMs: 2}
	server := &gateway.ServerRuntime{Status: kongproto.ServerStatus{HostID: "studio", NodeCard: &old}}
	runtime.Nodes["studio"] = &gateway.MeshNodeState{InMesh: true, Summary: kongrpc.MeshNodeSummary{ID: "studio", IsIngress: true, NodeCard: &current}}
	manager := gateway.NewManager(gateway.ManagerConfig{RT: &runtime, Srv: server, Prefs: &preferences, Host: &stubGatewayHost{}})
	cards := manager.DeviceNodeCards()
	if len(cards) != 1 || !slices.Equal(cards[0].Labels, []string{"current"}) {
		t.Fatalf("old cached labels must not reappear after mesh events: %+v", cards)
	}
	updated := kongproto.NodeCard{HostID: "studio", Labels: []string{"saved"}, UpdatedAtMs: 3}
	manager.ApplyDeviceNodeCard(gateway.LocalServerID, updated)
	if !slices.Equal(server.Status.NodeCard.Labels, updated.Labels) || !slices.Equal(runtime.Nodes["studio"].Summary.NodeCard.Labels, updated.Labels) {
		t.Fatal("successful save did not update ingress and mesh UI snapshots")
	}
}
