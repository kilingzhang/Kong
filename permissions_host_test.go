//go:build !ios && !android

package main

import (
	"context"
	"strings"
	"testing"

	"kong/internal/kongproto"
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
	reason := h.runRemotePermissionAction(context.Background(), target, "fskit", settingsui.SystemPermActionGuide)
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
