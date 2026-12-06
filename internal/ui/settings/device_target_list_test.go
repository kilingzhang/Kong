package settings

import (
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/locales"
)

func TestNodeTargetLabelUsesHostRecordCardHostname(t *testing.T) {
	tx := locales.In("en")
	node := kongrpc.MeshNodeSummary{
		ID:     "host:studio",
		HostID: "hostid:studio",
		Label:  "Kong",
	}
	rec := kongproto.HostRecord{
		ID:     "host:studio-record",
		HostID: "hostid:studio",
		Label:  "",
		Card: &kongproto.NodeCard{
			Label:        "",
			Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
		},
	}
	list := &settingsTargetList{
		tx:    tx,
		hosts: []kongproto.HostRecord{rec},
	}
	if got := list.nodeTargetLabel(node, rec, true); got != "studio-pc" {
		t.Fatalf("nodeTargetLabel = %q, want studio-pc", got)
	}
	if got := list.hostTargetLabel(rec); got != "studio-pc" {
		t.Fatalf("hostTargetLabel = %q, want studio-pc", got)
	}
}

func TestHostRecordForNodeMatchesHostIDWhenNodeIDDiffers(t *testing.T) {
	rec := kongproto.HostRecord{
		ID:     "host:studio-record",
		HostID: "hostid:studio",
		Card:   &kongproto.NodeCard{Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"}},
	}
	list := &settingsTargetList{hosts: []kongproto.HostRecord{rec}}
	got, ok := list.hostRecordForNode(kongrpc.MeshNodeSummary{ID: "host:other", HostID: "hostid:studio"})
	if !ok {
		t.Fatal("hostRecordForNode did not match HostID")
	}
	if got.ID != rec.ID {
		t.Fatalf("hostRecordForNode ID = %q, want %q", got.ID, rec.ID)
	}
}

func TestNodeTargetLabelFallsBackOnlyWhenAllNamesMissing(t *testing.T) {
	tx := locales.In("en")
	list := &settingsTargetList{tx: tx}

	devRemoteNode := kongrpc.MeshNodeSummary{ID: "host:remote", HostID: "hostid:remote", Label: "dev-remote"}
	devRemoteRec := kongproto.HostRecord{ID: "host:remote", HostID: "hostid:remote", Label: "dev-remote"}
	if got := list.nodeTargetLabel(devRemoteNode, devRemoteRec, true); got != "dev-remote" {
		t.Fatalf("nodeTargetLabel(dev-remote) = %q, want dev-remote", got)
	}
	if got := list.hostTargetLabel(devRemoteRec); got != "dev-remote" {
		t.Fatalf("hostTargetLabel(dev-remote) = %q, want dev-remote", got)
	}

	kongRemoteNode := kongrpc.MeshNodeSummary{ID: "host:kong-remote", HostID: "hostid:kong-remote", Label: "Kong-dev-remote"}
	kongRemoteRec := kongproto.HostRecord{
		ID:     "host:kong-remote",
		HostID: "hostid:kong-remote",
		Label:  "Kong-dev-remote",
		Card: &kongproto.NodeCard{
			Label:        "Kong-dev-remote",
			Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
		},
	}
	if got := list.nodeTargetLabel(kongRemoteNode, kongRemoteRec, true); got != "dev-remote" {
		t.Fatalf("nodeTargetLabel(Kong-dev-remote) = %q, want dev-remote", got)
	}
	if got := list.hostTargetLabel(kongRemoteRec); got != "dev-remote" {
		t.Fatalf("hostTargetLabel(Kong-dev-remote) = %q, want dev-remote", got)
	}

	missingNode := kongrpc.MeshNodeSummary{ID: "host:missing", HostID: "hostid:missing", Label: "Kong"}
	missingRec := kongproto.HostRecord{ID: "host:missing", HostID: "hostid:missing", Label: ""}
	if got := list.nodeTargetLabel(missingNode, missingRec, true); got != tx.DevicesPairedUnnamed() {
		t.Fatalf("nodeTargetLabel(missing) = %q, want %q", got, tx.DevicesPairedUnnamed())
	}
	if got := list.hostTargetLabel(missingRec); got != tx.DevicesPairedUnnamed() {
		t.Fatalf("hostTargetLabel(missing) = %q, want %q", got, tx.DevicesPairedUnnamed())
	}
}
