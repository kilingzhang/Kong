package main

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"kong/internal/kongd"
)

func TestExtensionActionWindowLifecycle(t *testing.T) {
	srv, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()
	requests := make(chan kongd.PluginIssueViewTicketInput, 4)
	action := kongd.ExtensionSidebarAction{ID: "dashboard", Label: "Project tools", RouteKind: "hub", Subpath: "overview"}
	const plugin = "project-tools"
	want := kongd.PluginIssueViewTicketInput{PluginID: plugin, SidebarActionID: action.ID}
	srv.RegisterMethod("plugin.view_ticket", "Issue test action ticket", false, func(_ context.Context, _ kongd.Principal, raw json.RawMessage) (any, *kongd.APIError) {
		var request kongd.PluginIssueViewTicketInput
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
		}
		requests <- request
		return kongd.PluginIssueViewTicketOutput{
			Ticket: "test-ticket", TargetPath: "/ext/project-tools/hub/overview", ExpiresAtMs: time.Now().UnixMilli(),
		}, nil
	})
	a := newApp()
	a.server.client = cli
	a.server.connected = true
	updates := make(chan func(), 4)
	a.extUI.dispatchMain = func(f func()) { updates <- f }
	t.Cleanup(func() { a.extUI.bridge.ClosePlugin("") })
	apply := func(enabled bool) {
		a.applyExtensionsSnapshot([]kongd.ExtensionStatusInfo{{
			Record: kongd.ExtensionRecord{ID: plugin, Enabled: enabled},
			Manifest: &kongd.ExtensionManifest{UI: &kongd.ExtensionUISpec{
				SidebarActions: []kongd.ExtensionSidebarAction{action},
			}},
		}}, nil)
	}
	nextUpdate := func() func() {
		t.Helper()
		select {
		case f := <-updates:
			return f
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for ticket response")
			return nil
		}
	}
	apply(true)
	a.openExtensionActionWindow(plugin, action)
	key := extensionActionWindowKey{plugin, action.ID}
	first := a.extUI.actionWindows[key]
	a.openExtensionActionWindow(plugin, action)
	if first == nil || a.extUI.actionWindows[key] != first || len(a.rightPanels) != 0 {
		t.Fatal("expected one standalone surface and no workspace panel")
	}
	nextUpdate()()
	if got := <-requests; got != want {
		t.Fatalf("initial ticket request = %+v, want %+v", got, want)
	}
	u, err := url.Parse(first.BrowserURL)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/overview" || a.extUI.bridge.InstanceCount() != 1 {
		t.Fatalf("registered route did not open on an isolated origin: %q, %v", first.BrowserURL, err)
	}
	actionBridgeKey := [3]string{localServerID, plugin, "action:" + action.ID}
	if _, err := a.extUI.bridge.RenewTicketForTest(actionBridgeKey, context.Background(), cli); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got != want {
		t.Fatalf("renewal changed action scope: %+v", got)
	}
	apply(false)
	if len(a.extUI.actionWindows) != 0 || first.ExtensionPreview != nil || a.extUI.bridge.InstanceCount() != 0 {
		t.Fatal("disabling a third-party action left its window or bridge open")
	}
	apply(true)
	a.openExtensionActionWindow(plugin, action)
	second := a.extUI.actionWindows[key]
	if second == nil || second == first {
		t.Fatal("could not reopen the action")
	}
	late := nextUpdate()
	a.removeExtensionActionWindow(key, second)
	late()
	if len(a.extUI.actionWindows) != 0 || a.extUI.bridge.InstanceCount() != 0 {
		t.Fatal("a ticket arriving after the window closed recreated its surface")
	}
}
