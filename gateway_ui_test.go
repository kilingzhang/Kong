package main

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestFakeGatewayPureInMemoryRPCAndMeshNodesZeroProcesses(t *testing.T) {
	a := newApp()
	gw := newFakeGateway("host:mac-a")

	mp := kongproto.DefaultMeshProfile()
	mp.Interface.Language = "zh-Hans"
	mp.Themes.DarkID = "nord-pure-ui"
	gw.SetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{Running: true, HostID: "host:mac-a"},
		MeshProfile:  &mp,
		MeshNodes: []kongrpc.MeshNodeSummary{
			{ID: "host:mac-a", Label: "Mac A", Online: true, IsIngress: true},
			{ID: "host:linux-c", Label: "Linux C", Online: true, Direct: true},
		},
	})

	gw.HandleNode("host:linux-c", "workspace.ports.list", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		return kongrpc.WorkspacePortsListOutput{
			Ports: []kongrpc.WorkspacePortEntry{{PID: 4242, Port: 5173, Command: "vite"}},
		}, nil
	})

	a.setTestGateway(gw)

	// 1. Verify unified mesh node table has both self and 2-hop Linux C with zero processes or disk.
	nodes := a.gwMgr().MeshNodesSnapshot()
	if len(nodes) != 2 || nodes[0].ID != "host:mac-a" || nodes[1].ID != "host:linux-c" {
		t.Fatalf("unexpected mesh nodes snapshot: %+v", nodes)
	}
	if !a.profileSync().Loaded() || a.profileSync().Current().Themes.DarkID != "nord-pure-ui" {
		t.Fatalf("expected MeshProfile hydrated from FakeGateway, got %+v", a.profileSync().Current())
	}

	// 2. Verify cross-node RPC routing through FakeGateway and recorded call assertions.
	var ports kongrpc.WorkspacePortsListOutput
	if _, err := a.gwMgr().CallNode(context.Background(), "host:linux-c", "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: "/srv/app"}, &ports); err != nil {
		t.Fatalf("callNode workspace.ports.list: %v", err)
	}
	if len(ports.Ports) != 1 || ports.Ports[0].Port != 5173 {
		t.Fatalf("unexpected ports output: %+v", ports)
	}
	if gw.CallCount("workspace.ports.list") != 1 {
		t.Fatalf("expected exactly 1 recorded workspace.ports.list call, got %d", gw.CallCount("workspace.ports.list"))
	}
}
