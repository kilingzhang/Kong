//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func permissionRow(snap settingsui.SystemPermissionsSnapshot, id string) settingsui.SystemPermissionItem {
	for _, item := range snap.Items {
		if item.ID == id {
			return item
		}
	}
	return settingsui.SystemPermissionItem{}
}

func TestRemotePermissionRowShowsWhyAnActionDidNothing(t *testing.T) {
	a := newApp()
	a.server.Cfg.StateDir = t.TempDir()
	a.prefs.Interface.Language = "en"
	const target = "host:mac-mini"
	publish := func(status string) {
		a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{{
			ID: "mac-mini", HostID: target, Label: "Mac mini",
			Card: &kongproto.NodeCard{HostID: target, Label: "Mac mini", Capabilities: kongproto.NodeCapabilities{
				OS: "darwin", Hostname: "Mac mini", AttachedWorkspaceStatus: status,
			}},
		}}})
	}
	publish(kongproto.AttachedWorkspaceStatusFSKitDisabled)
	h := &settingsHost{a: a}

	row := permissionRow(h.SystemPermissionsForTarget(target), "fskit")
	if row.ID != "fskit" || row.State != settingsui.SystemPermStateDenied {
		t.Fatalf("the mount row of the device is missing: %+v", row)
	}
	if row.Err != "" || row.Busy {
		t.Fatalf("a row nothing was tried on must be clear: %+v", row)
	}
	// The device is paired but not connected, so its settings cannot open.
	reason := h.openRemoteMountSettings(context.Background(), target)
	if !strings.Contains(reason, "Mac mini") || !strings.Contains(reason, "not connected") {
		t.Fatalf("the reason must name the device and the failure: %q", reason)
	}
	h.remotePerms.start(target, "fskit")
	if row := permissionRow(h.SystemPermissionsForTarget(target), "fskit"); !row.Busy {
		t.Fatalf("a running action must disable its button: %+v", row)
	}
	h.remotePerms.finish(target, "fskit", reason)
	if row := permissionRow(h.SystemPermissionsForTarget(target), "fskit"); row.Err != reason || row.Busy {
		t.Fatalf("the failure must show on its row: %+v", row)
	}
	if row := permissionRow(h.SystemPermissionsForTarget(target), "accessibility"); row.Err != "" {
		t.Fatalf("the failure must stay on the row it came from: %+v", row)
	}
	// A row that became ready has nothing left to explain.
	publish(kongproto.AttachedWorkspaceStatusReady)
	if row := permissionRow(h.SystemPermissionsForTarget(target), "fskit"); row.Err != "" {
		t.Fatalf("a ready row must drop the old failure: %+v", row)
	}
}

// macOS grants Screen Recording and Accessibility to the program that uses
// them, which is Kong Server. The page once read and guided the grants of this
// app, so it asked for two that did nothing while the server had both.
func TestLocalPermissionRowsAreThoseOfKongServer(t *testing.T) {
	gw := newFakeGateway("hostid:d578e8aac6faba342630ced4719f92d8")
	status := kongproto.RemoteHostStatus{
		Available: true, Platform: "darwin",
		ScreenRecording: kongproto.RemoteHostPermissionGranted,
		Accessibility:   kongproto.RemoteHostPermissionDenied,
	}
	gw.Handle("remotehost.status", func(context.Context, string, json.RawMessage) (any, error) { return status, nil })
	asked := make(chan string, 4)
	answer := func(method string, err error) {
		gw.Handle(method, func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
			var in struct {
				Permission string `json:"permission"`
			}
			_ = json.Unmarshal(raw, &in)
			asked <- method + " " + in.Permission
			return nil, err
		})
	}
	answer("remotehost.guide", errors.New("the card did not open"))
	answer("remotehost.open_settings", nil)

	a := newApp()
	a.prefs.Interface.Language = "en"
	boot, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	boot.ServerStatus.NodeCard = &kongproto.NodeCard{Platform: "darwin", Capabilities: kongproto.NodeCapabilities{OS: "darwin", SupportsRemoteDesktop: true}}
	a.gwMgr().ApplyConnectedGateway(gw, boot, localServerID, "MacBook", "local", 0)
	h := &settingsHost{a: a}
	row := func(id string) settingsui.SystemPermissionItem {
		return permissionRow(h.SystemPermissionsForTarget(kit.LocalServerID), id)
	}
	waitRow := func(id, what string, ok func(settingsui.SystemPermissionItem) bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !ok(row(id)) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, row(id))
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitRow("accessibility", "the server's missing grant must show", func(r settingsui.SystemPermissionItem) bool {
		return r.State == settingsui.SystemPermStateDenied && r.Action == settingsui.SystemPermActionGuide
	})
	if r := row("screen_recording"); r.State != settingsui.SystemPermStateGranted {
		t.Fatalf("the server may record the screen, but the row says %+v", r)
	}

	trigger := func(id, action, want string) {
		t.Helper()
		h.TriggerSystemPermission(kit.LocalServerID, id, action)
		select {
		case got := <-asked:
			if got != want {
				t.Fatalf("asked for %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("Kong Server was not asked for %q", want)
		}
	}
	trigger("accessibility", settingsui.SystemPermActionGuide, "remotehost.guide accessibility")
	waitRow("accessibility", "the row must say why nothing opened", func(r settingsui.SystemPermissionItem) bool {
		return !r.Busy && strings.Contains(r.Err, "the card did not open")
	})
	if r := row("screen_recording"); r.Err != "" {
		t.Fatalf("the failure must stay on the row it came from: %+v", r)
	}
	trigger("screen_recording", settingsui.SystemPermActionOpenSettings, "remotehost.open_settings screen_recording")
}

// Only a Mac has Screen Recording and Accessibility, and only the person at it
// can allow them.
func TestPairedDeviceShowsTheGrantsItsSystemHas(t *testing.T) {
	a := newApp()
	a.server.Cfg.StateDir = t.TempDir()
	const target = "host:other"
	snapshot := func(caps kongproto.NodeCapabilities) settingsui.SystemPermissionsSnapshot {
		caps.SupportsRemoteDesktop = true
		caps.AttachedWorkspaceStatus = kongproto.AttachedWorkspaceStatusReady
		a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{{
			ID: "other", HostID: target, Label: "Other",
			Card: &kongproto.NodeCard{HostID: target, Label: "Other", Capabilities: caps},
		}}})
		return (&settingsHost{a: a}).SystemPermissionsForTarget(target)
	}
	mac := snapshot(kongproto.NodeCapabilities{OS: "darwin", ScreenCaptureReady: true})
	if row := permissionRow(mac, "screen_recording"); row.State != settingsui.SystemPermStateGranted || row.Action != settingsui.SystemPermActionNone {
		t.Fatalf("a granted permission has nothing to press from here: %+v", row)
	}
	if row := permissionRow(mac, "accessibility"); row.State != settingsui.SystemPermStateDenied || row.Action != settingsui.SystemPermActionOnDevice {
		t.Fatalf("a missing permission is allowed at that Mac: %+v", row)
	}
	if mac.PendingCount != 1 {
		t.Fatalf("pending = %d, want the missing permission only", mac.PendingCount)
	}
	pc := snapshot(kongproto.NodeCapabilities{OS: "windows"})
	if len(pc.Items) != 1 || pc.Items[0].ID != "fskit" || pc.PendingCount != 0 {
		t.Fatalf("Windows has no such permissions: %+v", pc)
	}
}

// A client that works through another computer calls that computer "local".
// Its grants must not show as the ones of this device.
func TestGrantsOfAnotherComputerAreNotThisDevices(t *testing.T) {
	gw := newFakeGateway("hostid:d578e8aac6faba342630ced4719f92d8")
	gw.Handle("remotehost.status", func(context.Context, string, json.RawMessage) (any, error) {
		t.Error("asked another computer for this device's permissions")
		return kongproto.RemoteHostStatus{Available: true, Platform: "darwin"}, nil
	})
	a := newApp()
	boot, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	boot.ServerStatus.NodeCard = &kongproto.NodeCard{Platform: "darwin", Capabilities: kongproto.NodeCapabilities{OS: "darwin", SupportsRemoteDesktop: true}}
	a.gwMgr().ApplyConnectedGateway(gw, boot, "host:mac-mini", "Mac mini", "tailnet", 0)
	a.subsystems.devices.RemoteHost.Loaded = true
	a.subsystems.devices.RemoteHost.Status = kongproto.RemoteHostStatus{
		Platform: "darwin", ScreenRecording: kongproto.RemoteHostPermissionGranted, Accessibility: kongproto.RemoteHostPermissionGranted,
	}
	snap := (&settingsHost{a: a}).SystemPermissionsForTarget(kit.LocalServerID)
	for _, id := range []string{"screen_recording", "accessibility"} {
		if row := permissionRow(snap, id); row.ID != "" {
			t.Errorf("%s of the other computer shows here: %+v", id, row)
		}
	}
}
