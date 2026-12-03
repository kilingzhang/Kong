package simdevices

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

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

func newFloatingMiniPlayerTester(t *testing.T) (*Controller, *fakeHost, *ui.Tester) {
	t.Helper()
	fh := newFakeHost()
	ctrl := New(fh)
	ctrl.openFloating(TargetRef{
		ServerID: kit.LocalServerID,
		HostID:   "h1",
		DeviceID: "dev1",
		Platform: kongproto.PlatformIOS,
		Name:     "iPhone 18 Pro",
	}, "th-1", "blk-1")
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			ctrl.RenderFloatingMiniPlayer(c, c.Theme(), kit.Colors(c.Theme().Dark))
		})
	}, 1280, 820)
	return ctrl, fh, tt
}

func TestFloatingMiniPlayerDragTracksPointerWithoutOscillation(t *testing.T) {
	ctrl, fh, tt := newFloatingMiniPlayerTester(t)
	tt.Frame()

	startX, startY := ctrl.Floating.x, ctrl.Floating.y
	wantStartX := 1280 - floatingDeviceDefaultW - 24
	wantStartY := 820 - floatingDeviceDefaultH - 24
	if startX != wantStartX || startY != wantStartY {
		t.Fatalf("initial floating pos = (%v, %v), want (%v, %v)", startX, startY, wantStartX, wantStartY)
	}

	// Press inside the title text region of dragArea.
	curX, curY := startX+40, startY+17
	tt.Press(curX, curY)
	if tt.Cursor() != ui.CursorGrabbing {
		t.Fatalf("cursor while dragging = %v, want CursorGrabbing", tt.Cursor())
	}

	for step := 1; step <= 5; step++ {
		curX -= 20
		curY -= 15
		tt.Move(curX, curY)
		wantX := startX - float32(20*step)
		wantY := startY - float32(15*step)
		if ctrl.Floating.x != wantX || ctrl.Floating.y != wantY {
			t.Fatalf("step %d pos = (%v, %v), want (%v, %v)", step, ctrl.Floating.x, ctrl.Floating.y, wantX, wantY)
		}
		if tt.Cursor() != ui.CursorGrabbing {
			t.Fatalf("step %d cursor = %v, want CursorGrabbing", step, tt.Cursor())
		}
	}

	// Drag past top-left clamp bounds and return toward initial press point without jumping.
	tt.Move(curX-2000, curY-2000)
	if ctrl.Floating.x != floatingDeviceMargin || ctrl.Floating.y != 40 {
		t.Fatalf("clamped pos = (%v, %v), want (%v, 40)", ctrl.Floating.x, ctrl.Floating.y, floatingDeviceMargin)
	}
	tt.Move(curX-1800, curY-1800)
	if ctrl.Floating.x != floatingDeviceMargin || ctrl.Floating.y != 40 {
		t.Fatalf("pos while still past clamp = (%v, %v), want (%v, 40)", ctrl.Floating.x, ctrl.Floating.y, floatingDeviceMargin)
	}
	tt.Move(startX+40, startY+17)
	if ctrl.Floating.x != startX || ctrl.Floating.y != startY {
		t.Fatalf("restored pos = (%v, %v), want (%v, %v)", ctrl.Floating.x, ctrl.Floating.y, startX, startY)
	}

	tt.Release(startX+40, startY+17)
	if ctrl.Floating.dragMode != floatingDragNone {
		t.Fatalf("dragMode after release = %v, want floatingDragNone", ctrl.Floating.dragMode)
	}

	if err := tt.Click(fh.Msg().RpTabClose()); err != nil {
		t.Fatalf("click close button: %v", err)
	}
	if ctrl.Floating.Open {
		t.Fatal("expected floating mini-player to close when clicking close button")
	}
}

func TestFloatingMiniPlayerResizeTracksPointerWithoutOscillation(t *testing.T) {
	ctrl, _, tt := newFloatingMiniPlayerTester(t)
	ctrl.Floating.x = 300
	ctrl.Floating.y = 120
	ctrl.Floating.positioned = true
	tt.Frame()

	startW, startH := ctrl.Floating.w, ctrl.Floating.h
	curX := ctrl.Floating.x + startW - 6
	curY := ctrl.Floating.y + startH - 6
	tt.Press(curX, curY)

	for step := 1; step <= 3; step++ {
		curX += 18
		curY += 24
		tt.Move(curX, curY)
		wantW := startW + float32(18*step)
		wantH := startH + float32(24*step)
		if ctrl.Floating.w != wantW || ctrl.Floating.h != wantH {
			t.Fatalf("grow step %d size = (%v, %v), want (%v, %v)", step, ctrl.Floating.w, ctrl.Floating.h, wantW, wantH)
		}
	}

	baseGrowW := ctrl.Floating.w
	baseGrowH := ctrl.Floating.h
	for step := 1; step <= 3; step++ {
		curX -= 12
		curY -= 16
		tt.Move(curX, curY)
		wantW := baseGrowW - float32(12*step)
		wantH := baseGrowH - float32(16*step)
		if ctrl.Floating.w != wantW || ctrl.Floating.h != wantH {
			t.Fatalf("shrink step %d size = (%v, %v), want (%v, %v)", step, ctrl.Floating.w, ctrl.Floating.h, wantW, wantH)
		}
	}

	tt.Move(curX-1000, curY-1000)
	if ctrl.Floating.w != floatingDeviceMinW || ctrl.Floating.h != floatingDeviceMinH {
		t.Fatalf("min clamped size = (%v, %v), want (%v, %v)", ctrl.Floating.w, ctrl.Floating.h, floatingDeviceMinW, floatingDeviceMinH)
	}

	tt.Move(curX+2000, curY+2000)
	wantMaxH := min(floatingDeviceMaxH, 820-ctrl.Floating.y-floatingDeviceMargin)
	if ctrl.Floating.w != floatingDeviceMaxW || ctrl.Floating.h != wantMaxH {
		t.Fatalf("max clamped size = (%v, %v), want (%v, %v)", ctrl.Floating.w, ctrl.Floating.h, floatingDeviceMaxW, wantMaxH)
	}

	tt.Release(curX+2000, curY+2000)
	if ctrl.Floating.dragMode != floatingDragNone {
		t.Fatalf("dragMode after resize release = %v, want floatingDragNone", ctrl.Floating.dragMode)
	}
}
