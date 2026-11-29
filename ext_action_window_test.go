package main

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	extensionsui "kong/internal/ui/extensions"
)

func TestExtensionActionWindowStaysWindowed(t *testing.T) {
	opts := extensionsui.ActionWindowOptions("artideck", kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck"})
	if !opts.DisableFullScreen {
		t.Fatal("extension action window must disable fullscreen and remain windowed like Settings")
	}
	if opts.FullScreen || opts.Maximized {
		t.Fatal("extension action window must open as a normal window")
	}
	if opts.Parent != nil {
		t.Fatal("extension action window must stay independent of the main window")
	}
	if opts.StateKey != "extension/artideck/home" {
		t.Fatalf("state key = %q, want extension/artideck/home", opts.StateKey)
	}
	if opts.Title != "Artideck" || opts.Width <= 0 || opts.Height <= 0 {
		t.Fatalf("unexpected window options: %+v", opts)
	}
}

func TestExtensionActionWindowLifecycle(t *testing.T) {
	srv, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()
	requests := make(chan kongrpc.PluginIssueViewTicketInput, 4)
	action := kongrpc.ExtensionSidebarAction{ID: "dashboard", Label: "Project tools", RouteKind: "hub", Subpath: "overview"}
	const plugin = "project-tools"
	want := kongrpc.PluginIssueViewTicketInput{PluginID: plugin, SidebarActionID: action.ID}
	srv.RegisterMethod("plugin.view_ticket", "Issue test action ticket", false, func(_ context.Context, _ kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
		var request kongrpc.PluginIssueViewTicketInput
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
		}
		requests <- request
		return kongrpc.PluginIssueViewTicketOutput{
			Ticket: "test-ticket", TargetPath: "/ext/project-tools/hub/overview", ExpiresAtMs: time.Now().UnixMilli(),
		}, nil
	})
	a := newApp()
	a.server.Client = cli
	a.server.Connected = true
	updates := make(chan func(), 4)
	a.subsystems.extDispatchMain = func(f func()) { updates <- f }
	t.Cleanup(func() { a.nodeBridge.CloseExtPlugin("") })
	apply := func(enabled bool) {
		a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{{
			Record: kongrpc.ExtensionRecord{ID: plugin, Enabled: enabled},
			Manifest: &kongrpc.ExtensionManifest{UI: &kongrpc.ExtensionUISpec{
				SidebarActions: []kongrpc.ExtensionSidebarAction{action},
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
	a.subsystems.extUI.OpenActionWindow(plugin, action)
	key := extensionsui.ActionWindowKey{PluginID: plugin, ActionID: action.ID}
	first := a.subsystems.extUI.ActionWindows[key]
	a.subsystems.extUI.OpenActionWindow(plugin, action)
	if first == nil || a.subsystems.extUI.ActionWindows[key] != first || len(a.paneMaps.rightPanels) != 0 {
		t.Fatal("expected one standalone surface and no workspace panel")
	}
	nextUpdate()()
	if got := <-requests; got != want {
		t.Fatalf("initial ticket request = %+v, want %+v", got, want)
	}
	u, err := url.Parse(first.BrowserURL)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/overview" || a.nodeBridge.ExtInstanceCount() != 1 {
		t.Fatalf("registered route did not open on an isolated origin: %q, %v", first.BrowserURL, err)
	}
	actionBridgeKey := [3]string{localServerID, plugin, "action:" + action.ID}
	if _, err := a.nodeBridge.RenewExtTicketForTest(actionBridgeKey, context.Background(), cli); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got != want {
		t.Fatalf("renewal changed action scope: %+v", got)
	}
	apply(false)
	if len(a.subsystems.extUI.ActionWindows) != 0 || first.ExtensionPreview != nil || a.nodeBridge.ExtInstanceCount() != 0 {
		t.Fatal("disabling a third-party action left its window or bridge open")
	}
	apply(true)
	a.subsystems.extUI.OpenActionWindow(plugin, action)
	second := a.subsystems.extUI.ActionWindows[key]
	if second == nil || second == first {
		t.Fatal("could not reopen the action")
	}
	late := nextUpdate()
	a.subsystems.extUI.RemoveActionWindow(key, second)
	late()
	if len(a.subsystems.extUI.ActionWindows) != 0 || a.nodeBridge.ExtInstanceCount() != 0 {
		t.Fatal("a ticket arriving after the window closed recreated its surface")
	}
}
