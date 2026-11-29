package simdevices

import (
	"encoding/json"
	"fmt"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
)

func TestTargetRefKeyAndViewerIdentity(t *testing.T) {
	var nilRef *TargetRef
	if nilRef.Key() != "" {
		t.Fatalf("expected empty key for nil TargetRef")
	}
	ref := TargetRef{ServerID: "", HostID: "local", DeviceID: "IOS-1"}
	if got := ref.Key(); got != kit.LocalServerID+"\x00local\x00IOS-1" {
		t.Fatalf("unexpected TargetRef.Key: %q", got)
	}
	a := "http://127.0.0.1:9999/view?viewId=v1&hostId=h1&deviceId=d1&platform=ios&dark=0"
	b := "http://127.0.0.1:9999/view?viewId=v1&hostId=h1&deviceId=d1&platform=ios&dark=1"
	c := "http://127.0.0.1:9999/view?viewId=v2&hostId=h1&deviceId=d1&platform=ios&dark=1"
	if !sameViewerIdentity(a, b) {
		t.Fatalf("expected sameViewerIdentity true when only theme differs")
	}
	if sameViewerIdentity(a, c) {
		t.Fatalf("expected sameViewerIdentity false when viewId differs")
	}
	if sameViewerIdentity("http://127.0.0.1/noquery", b) {
		t.Fatalf("expected sameViewerIdentity false when URL has no query")
	}
}

func TestHubReadinessAndIncompletePlatforms(t *testing.T) {
	ready, busy := hubReadiness(kongproto.ServiceState{HostStatus: kongproto.HostStatusInstalling})
	if ready || !busy {
		t.Fatalf("expected installing hub busy=true ready=false, got ready=%v busy=%v", ready, busy)
	}
	ready, busy = hubReadiness(kongproto.ServiceState{
		HostStatus: kongproto.HostStatusFailed,
		HostStatuses: map[string]kongproto.HostStatusEntry{
			"remote": {Status: kongproto.HostStatusReady},
		},
	})
	if !ready || busy {
		t.Fatalf("expected remote ready host to make hub ready, got ready=%v busy=%v", ready, busy)
	}

	inc := incompletePlatforms(kongproto.HostStatusEntry{
		Status:                     kongproto.HostStatusReady,
		IncompletePlatforms:        []kongproto.Platform{kongproto.PlatformIOS},
		AndroidDiscoveryIncomplete: true,
	})
	if len(inc) != 2 || inc[0] != kongproto.PlatformIOS || inc[1] != kongproto.PlatformAndroid {
		t.Fatalf("unexpected incomplete platforms: %+v", inc)
	}
}

func TestHandleStateChangedRevisionAndReconciliation(t *testing.T) {
	fh := newFakeHost()
	fh.chatBlockBySess[kit.LocalServerID+"\x00th-1"] = "blk-1"
	ctrl := New(fh)

	// Invalid JSON must be ignored cleanly.
	ctrl.HandleStateChangedEvent(kit.LocalServerID, json.RawMessage("{invalid"))
	if len(ctrl.Servers) != 0 {
		t.Fatalf("expected invalid JSON not to populate server state")
	}

	// Agent-opened session auto-shows desktop floating mini-player.
	snap1, _ := json.Marshal(kongproto.ServiceState{
		HostStatus: kongproto.HostStatusReady,
		Revision:   5,
		Devices:    []kongproto.DeviceSummary{{HostID: "h1", ID: "dev1", Platform: kongproto.PlatformIOS, Name: "iPhone 18"}},
		Sessions:   []kongproto.DeviceSession{{ThreadID: "th-1", HostID: "h1", DeviceID: "dev1", Platform: kongproto.PlatformIOS, OpenedByAgent: true}},
	})
	ctrl.HandleStateChangedEvent(kit.LocalServerID, snap1)
	if !ctrl.Floating.Open || ctrl.Floating.target.Name != "iPhone 18" {
		t.Fatalf("expected floating preview open for iPhone 18, got %+v", ctrl.Floating)
	}

	// Stale revision must be dropped.
	stale, _ := json.Marshal(kongproto.ServiceState{Revision: 3})
	ctrl.HandleStateChangedEvent(kit.LocalServerID, stale)
	if !ctrl.Floating.Open || ctrl.Servers[kit.LocalServerID].state.Revision != 5 {
		t.Fatalf("expected stale revision 3 to be ignored")
	}

	// Ending the session externally closes floating mini-player and triggers right-panel reconciliation.
	snap2, _ := json.Marshal(kongproto.ServiceState{HostStatus: kongproto.HostStatusReady, Revision: 6})
	ctrl.HandleStateChangedEvent(kit.LocalServerID, snap2)
	if ctrl.Floating.Open {
		t.Fatalf("expected floating preview to close when session ends")
	}
	if len(fh.reconciled) != 1 || fh.reconciled[0].deviceID != "dev1" || fh.reconciled[0].deviceRemaining {
		t.Fatalf("unexpected reconciliation call: %+v", fh.reconciled)
	}
}

func TestHandleViewerEventCapsEventLogs(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	ctrl.viewerTargetByID["v1"] = TargetRef{ServerID: kit.LocalServerID, HostID: "h1", DeviceID: "d1"}

	items := make([]nodebridge.DeviceEventLogEntry, 120)
	for i := range items {
		items[i] = nodebridge.DeviceEventLogEntry{Kind: fmt.Sprintf("evt-%d", i)}
	}
	ctrl.handleViewerEvent(kit.LocalServerID, nodebridge.DeviceViewerEvent{
		Type:          "eventLog",
		ViewID:        "v1",
		EventLogItems: items,
	})
	logs := ctrl.Servers[kit.LocalServerID].eventLogs["h1\x00d1"]
	if len(logs) != 100 || logs[0].Kind != "evt-20" || logs[99].Kind != "evt-119" {
		t.Fatalf("expected capped 100 trailing logs, got len=%d first=%q", len(logs), logs[0].Kind)
	}
}
