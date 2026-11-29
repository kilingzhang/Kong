package main

import (
	shellui "kong/internal/ui/shell"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
)

func TestSidebarExtensionActions(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.sidebarWidth = 288
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop

	tt := newTester(t, a)
	tt.SetScale(2)
	getButton := func(label string) ui.AccessInfo {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing footer button %q", label)
		}
		return info
	}
	assertAbsent := func(label string) {
		t.Helper()
		if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
			t.Fatalf("unexpected footer button %q", label)
		}
	}
	assertAbsent("Artideck")

	artideck := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub"}
	other := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Release Notes", Icon: "unknown.fixture", RouteKind: "hub", Subpath: "releases"}
	extensions := []kongrpc.ExtensionStatusInfo{
		sidebarActionTestExtension("artideck", true, artideck),
		sidebarActionTestExtension("release-notes", true, other),
	}
	a.subsystems.extUI.ApplySnapshot(extensions, nil)
	tt.Frame()
	labels := []string{"Send Feedback", artideck.Label, other.Label, "Open Usage", "Open Settings"}
	img, all := tt.Image(), tt.AccessAll()
	metrics := make([]inkMetrics, 0, len(labels))
	for _, label := range labels {
		m := mustMeasureAction(t, all, img, label, 2, -1)
		if m.bounds.W != 32 || m.bounds.H != 32 || m.inkW == 0 || m.inkH == 0 {
			t.Fatalf("%q pill=%+v ink=%dx%d", label, m.bounds, m.inkW, m.inkH)
		}
		if i := len(metrics); i > 0 {
			prev := metrics[i-1].bounds
			if m.bounds.X != prev.X+36 || m.bounds.Y != prev.Y {
				t.Fatalf("%q bounds=%+v must follow %q bounds=%+v", label, m.bounds, labels[i-1], prev)
			}
		}
		metrics = append(metrics, m)
	}
	saveActionStripSnapshot(t, img, metrics, "sidebar-extension-actions", 2)
	saveFooterFullFrame(t, img, "sidebar-extension-actions-full.png")

	for _, entry := range []extensionsui.SidebarActionEntry{{PluginID: "artideck", Action: artideck}, {PluginID: "release-notes", Action: other}} {
		bounds := getButton(entry.Action.Label).Bounds
		tt.ClickAt(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
		key := extensionsui.ActionWindowKey{PluginID: entry.PluginID, ActionID: entry.Action.ID}
		surface := a.subsystems.extUI.ActionWindows[key]
		if surface == nil || surface.SidebarAction == nil || *surface.SidebarAction != entry.Action {
			t.Fatalf("clicking %q did not open its manifest action", entry.Action.Label)
		}
	}
	if len(a.subsystems.extUI.ActionWindows) != 2 {
		t.Fatal("actions with the same ID in different plugins must open separate windows")
	}

	extensions[0].Record.Enabled = false
	a.subsystems.extUI.ApplySnapshot(extensions, nil)
	tt.Frame()
	assertAbsent(artideck.Label)
	getButton(other.Label)
	if a.subsystems.extUI.ActionWindows[extensionsui.ActionWindowKey{PluginID: "artideck", ActionID: artideck.ID}] != nil {
		t.Fatal("Artideck window remained open after disabling the plugin")
	}

	desktop = false
	tt.Frame()
	assertAbsent(other.Label)

	// A full extension strip must leave the built-in controls in view even
	// at the minimum sidebar width while an app update is available.
	desktop = true
	a.sidebarWidth = 220
	a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
	a.shell().Updater.AvailableVersion = "0.2.3"
	moreActions := []kongrpc.ExtensionSidebarAction{other}
	for _, label := range []string{"Builds", "Requests", "Reports", "History"} {
		moreActions = append(moreActions, kongrpc.ExtensionSidebarAction{ID: label, Label: label, RouteKind: "hub"})
	}
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{sidebarActionTestExtension("release-notes", true, moreActions...)}, nil)
	tt.Frame()
	toggle := getButton("Toggle Appearance").Bounds
	update := getButton("Kong 0.2.3 available — Click to download").Bounds
	feedback := getButton("Send Feedback").Bounds
	usage := getButton("Open Usage").Bounds
	settings := getButton("Open Settings").Bounds
	if update.W != 32 || toggle.X+toggle.W > update.X || update.X+update.W > feedback.X ||
		usage.X+usage.W > settings.X || settings.X+settings.W > a.sidebarWidth-8 {
		t.Fatalf("extension overflow displaced built-in buttons: toggle=%+v update=%+v feedback=%+v usage=%+v settings=%+v",
			toggle, update, feedback, usage, settings)
	}
	tt.Scroll(feedback.X+feedback.W+12, feedback.Y+12, 500, 0)
	tt.Frame()
	history := getButton("History").Bounds
	if history.X < feedback.X+feedback.W || history.X+history.W > usage.X {
		t.Fatalf("scrolling did not reveal the last extension between feedback and usage: %+v", history)
	}
}

func sidebarActionTestExtension(id string, enabled bool, actions ...kongrpc.ExtensionSidebarAction) kongrpc.ExtensionStatusInfo {
	return kongrpc.ExtensionStatusInfo{
		Record: kongrpc.ExtensionRecord{ID: id, Enabled: enabled},
		Manifest: &kongrpc.ExtensionManifest{
			ID: id, UI: &kongrpc.ExtensionUISpec{SidebarActions: actions},
		},
	}
}
