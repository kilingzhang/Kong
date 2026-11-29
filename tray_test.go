package main

import (
	"bytes"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
)

func TestTrayMenuEntries(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	m := a.shell().TrayMenu()
	for _, id := range []string{"tray-open", "tray-settings", "tray-quit"} {
		item := m.ItemByID(id)
		if item == nil || item.Click == nil {
			t.Fatalf("missing tray menu item %q or click handler", id)
		}
	}
	// Open Kong belongs in the root menu zone (like the reference app), not nested inside the Server submenu.
	rootHasOpen := false
	for _, it := range m.Items() {
		if it != nil && it.ID == "tray-open" {
			rootHasOpen = true
			break
		}
	}
	if !rootHasOpen {
		t.Fatal("expected tray-open on root menu, not inside Kong Server submenu")
	}
	serverRoot := m.ItemByID("tray-server-status")
	if serverRoot == nil {
		t.Fatal("missing tray-server-status")
	}
	for _, sub := range serverRoot.Submenu {
		if sub != nil && sub.ID == "tray-open" {
			t.Fatal("tray-open must not be nested inside Kong Server submenu")
		}
	}
	for _, subID := range []string{"tray-local-endpoint", "tray-remote-address", "tray-pair", "tray-server-start", "tray-server-restart", "tray-server-reconnect", "tray-devices-settings"} {
		if m.ItemByID(subID) == nil {
			t.Fatalf("missing expected server submenu item %q", subID)
		}
	}
	restart := m.ItemByID("tray-server-restart")
	if restart == nil || restart.Label != "Restart Server…" || strings.Contains(restart.Label, "?") {
		t.Fatalf("unexpected en restart label: %#v", restart)
	}
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, APIRevision: 2}
	m = a.shell().TrayMenu()
	stop := m.ItemByID("tray-server-stop")
	if stop == nil || stop.Label != "Stop Server…" || strings.Contains(stop.Label, "……") {
		t.Fatalf("unexpected en stop label: %#v", stop)
	}

	a.prefs.Interface.Language = "zh-Hans"
	m = a.shell().TrayMenu()
	restart = m.ItemByID("tray-server-restart")
	if restart == nil || restart.Label != "重启服务器…" || strings.Contains(restart.Label, "？") {
		t.Fatalf("unexpected zh-Hans restart label: %#v", restart)
	}
	stop = m.ItemByID("tray-server-stop")
	if stop == nil || stop.Label != "停止服务器…" || strings.Contains(stop.Label, "……") {
		t.Fatalf("unexpected zh-Hans stop label: %#v", stop)
	}
	a.server.status = kongproto.ServerStatus{APIRevision: 2}
	if got := a.shell().VersionClipboardText("Not started"); !strings.Contains(got, "Kong Server Not started") {
		t.Fatalf("missing Not started fallback in clipboard text: %q", got)
	}
}

func TestTrayIconPNG(t *testing.T) {
	a := newApp()
	img, err := png.Decode(bytes.NewReader(a.currentAppIcon().tray))
	if err != nil {
		t.Fatalf("invalid tray icon png: %v", err)
	}
	if width, height := img.Bounds().Dx(), img.Bounds().Dy(); width != 36 || height != 36 {
		t.Fatalf("unexpected tray icon size: %v", img.Bounds())
	}
	_, _, _, corner := img.At(0, 0).RGBA()
	_, _, _, center := img.At(18, 18).RGBA()
	if corner != 0 || center != 65535 {
		t.Fatalf("unexpected tray plate alpha: corner=%d center=%d", corner, center)
	}
}

func TestShouldAllowQuitGate(t *testing.T) {
	a := newApp()
	if a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("unexpected quit allowed before tray quit")
	}
	if !a.shouldAllowQuit(&mygo.QuitEvent{SessionEnding: true}) {
		t.Fatal("session-ending quit must be allowed")
	}
	a = newApp()
	a.allowQuit = true
	if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("tray quit should be allowed")
	}

	// Automated or isolated test instances must exit cleanly instead of hiding to tray.
	a = newApp()
	a.subsystems.tray = &mygo.Tray{}
	a.server.cfg.StateDir = t.TempDir()
	if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("isolated state dir test instance must allow quit without hiding to tray")
	}

	a = newApp()
	a.subsystems.tray = &mygo.Tray{}
	t.Setenv("MYGO_AUTOMATION", filepath.Join(t.TempDir(), "auto.sock"))
	if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("MYGO_AUTOMATION test instance must allow quit without hiding to tray")
	}
}

func TestTrayQuitAndDockRecoveryFollowConfiguredLocation(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true
	a.prefs.Interface.IconLocation = "Dock only"
	if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("Dock-only app cannot quit without a tray")
	}
	if !a.dockVisible() {
		t.Fatal("last-window-close without tray lost its Dock recovery surface")
	}
	a.prefs.Interface.IconLocation = "Menu bar only"
	if !a.dockVisible() || !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("failed tray creation leaves no recovery or quit surface")
	}
	a.subsystems.tray = &mygo.Tray{}
	if a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("Cmd+Q with a tray must keep the process alive")
	}
	if a.dockVisible() {
		t.Fatal("menu-bar-only mode exposed a Dock icon")
	}
	a.prefs.Interface.IconLocation = "Dock and menu bar"
	if !a.dockVisible() {
		t.Fatal("opening a normal window did not restore its Dock icon")
	}
	a.backgrounded = true
	if a.dockVisible() {
		t.Fatal("background tray app restored Dock before reopening a window")
	}
	a.allowQuit = true
	if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
		t.Fatal("explicit tray Quit was blocked")
	}
}

func TestParseLaunchOptionsAndVersionClipboardText(t *testing.T) {
	t.Setenv("KONG_ACTIVE_SLOT", "slot-a")
	t.Setenv("KONG_BOOT_FALLBACK_REASON", "official_upgrade:0.1.0->0.2.0")
	t.Setenv("KONG_UPGRADED_FROM_SLOT", "slot-b")
	opts := parseLaunchOptions([]string{"/Applications/Kong.app/Contents/MacOS/Kong", "-psn_0_12345", "--canary", "--canary-out=/tmp/canary.json", "--canary-user-data", "/tmp/ud"}, LaunchOptions{})
	if opts.Slot != "slot-a" || !opts.Canary || opts.CanaryOutPath != "/tmp/canary.json" || opts.CanaryUserDataDir != "/tmp/ud" {
		t.Fatalf("unexpected parsed launch options: %+v", opts)
	}
	if opts.BootFallbackReason != "official_upgrade:0.1.0->0.2.0" || opts.UpgradedFromSlot != "slot-b" {
		t.Fatalf("unexpected fallback env options: %+v", opts)
	}

	a := newApp()
	prev := CoreBuildID
	t.Cleanup(func() { CoreBuildID = prev })
	CoreBuildID = "factory"
	if got := a.shell().VersionClipboardText("Not started"); strings.Contains(got, "Core Build") {
		t.Fatalf("factory build unexpectedly included Core Build suffix: %q", got)
	}
	CoreBuildID = "creation-abc123"
	if got := a.shell().VersionClipboardText("Not started"); !strings.Contains(got, "Core Build creation-abc123") {
		t.Fatalf("custom core build missing Core Build suffix: %q", got)
	}
}

func stubNativeTrayHooks(t *testing.T, ready bool) (
	policy *mygo.ActivationPolicy,
	dockIconCalls, trayCreateCalls, traySetIconCalls, trayDestroyCalls, dockShowCalls, dockHideCalls, reinstallMenuCalls *int,
) {
	t.Helper()
	prevReady := nativeRuntimeReady
	prevSetDock := setDockIconFn
	prevCreate := createTrayFn
	prevSetTray := setTrayIconFn
	prevDestroy := destroyTrayFn
	prevPolicy := dockPolicyFn
	prevSetVisible := setDockVisibleFn
	prevReinstall := reinstallAppMenuFn
	t.Cleanup(func() {
		nativeRuntimeReady = prevReady
		setDockIconFn = prevSetDock
		createTrayFn = prevCreate
		setTrayIconFn = prevSetTray
		destroyTrayFn = prevDestroy
		dockPolicyFn = prevPolicy
		setDockVisibleFn = prevSetVisible
		reinstallAppMenuFn = prevReinstall
	})

	curPolicy := mygo.ActivationPolicyRegular
	var dockIconN, createN, setTrayN, destroyN, showN, hideN, menuN int
	nativeRuntimeReady = func() bool { return ready }
	setDockIconFn = func([]byte) error {
		dockIconN++
		return nil
	}
	createTrayFn = func(a *app, _ *appIconArtwork) (*mygo.Tray, error) {
		createN++
		tr := &mygo.Tray{}
		a.subsystems.tray = tr
		return tr, nil
	}
	setTrayIconFn = func(*mygo.Tray, []byte) error {
		setTrayN++
		return nil
	}
	destroyTrayFn = func(a *app) {
		destroyN++
		a.subsystems.tray = nil
		a.winLifecycle.appliedTrayIcon = nil
	}
	dockPolicyFn = func() mygo.ActivationPolicy { return curPolicy }
	setDockVisibleFn = func(show bool) {
		if show {
			showN++
			curPolicy = mygo.ActivationPolicyRegular
		} else {
			hideN++
			curPolicy = mygo.ActivationPolicyAccessory
		}
	}
	reinstallAppMenuFn = func(*app) { menuN++ }
	return &curPolicy, &dockIconN, &createN, &setTrayN, &destroyN, &showN, &hideN, &menuN
}

func TestSetupTrayCreatesTrayBeforeMainWindowOpens(t *testing.T) {
	for _, tc := range []struct {
		name           string
		iconLocation   string
		showOnLaunch   bool
		wantTray       bool
		wantBackground bool
		wantPolicy     mygo.ActivationPolicy
	}{
		{name: "dock-and-menu-bar", iconLocation: "Dock and menu bar", showOnLaunch: true, wantTray: true, wantPolicy: mygo.ActivationPolicyRegular},
		{name: "menu-bar-only", iconLocation: "Menu bar only", showOnLaunch: true, wantTray: true, wantPolicy: mygo.ActivationPolicyAccessory},
		{name: "dock-only", iconLocation: "Dock only", showOnLaunch: true, wantTray: false, wantPolicy: mygo.ActivationPolicyRegular},
		{name: "background-launch", iconLocation: "Dock and menu bar", showOnLaunch: false, wantTray: true, wantBackground: true, wantPolicy: mygo.ActivationPolicyAccessory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, dockIconCalls, createCalls, _, _, _, _, _ := stubNativeTrayHooks(t, true)
			a := newApp()
			a.winLifecycle.runtimeReady = true
			a.prefs.Interface.IconLocation = tc.iconLocation
			a.prefs.Interface.ShowOnLaunch = tc.showOnLaunch
			// Mirrors main.go WhenReady: setupTray runs before openMainWindow while a.win == nil.
			a.setupTray()
			if !tc.showOnLaunch {
				a.backgrounded = a.subsystems.tray != nil
				a.updateDockVisibility()
			}
			if (a.subsystems.tray != nil) != tc.wantTray {
				t.Fatalf("tray created=%t want %t (win=%v)", a.subsystems.tray != nil, tc.wantTray, a.win)
			}
			if tc.wantTray && *createCalls != 1 {
				t.Fatalf("createTrayFn calls=%d want 1", *createCalls)
			}
			if !tc.wantTray && *createCalls != 0 {
				t.Fatalf("createTrayFn calls=%d want 0", *createCalls)
			}
			if *dockIconCalls != 1 {
				t.Fatalf("setDockIconFn calls=%d want 1", *dockIconCalls)
			}
			if a.backgrounded != tc.wantBackground {
				t.Fatalf("backgrounded=%t want %t", a.backgrounded, tc.wantBackground)
			}
			if *policy != tc.wantPolicy {
				t.Fatalf("activation policy=%q want %q", *policy, tc.wantPolicy)
			}
		})
	}
}

func TestUpdateAppIconWorksWhileMainWindowClosedAndRestoresAppMenu(t *testing.T) {
	policy, dockIconCalls, createCalls, setTrayCalls, destroyCalls, showCalls, hideCalls, menuCalls := stubNativeTrayHooks(t, true)
	a := newApp()
	a.winLifecycle.runtimeReady = true
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.IconLocation = "Menu bar only"

	// Startup with no main window yet: creates tray and enters Accessory mode.
	a.setupTray()
	if a.subsystems.tray == nil || *createCalls != 1 || *policy != mygo.ActivationPolicyAccessory || *hideCalls != 1 {
		t.Fatalf("startup menu-bar-only state wrong: tray=%v create=%d policy=%q hide=%d", a.subsystems.tray != nil, *createCalls, *policy, *hideCalls)
	}

	// Scheme change while main window stays closed updates both Dock and tray icons without redundant policy flips.
	a.prefs.Interface.Scheme = 2
	a.preferencesChanged()
	if *dockIconCalls != 2 || *setTrayCalls != 1 || *hideCalls != 1 || *showCalls != 0 {
		t.Fatalf("closed-window theme sync wrong: dockIcon=%d setTray=%d hide=%d show=%d", *dockIconCalls, *setTrayCalls, *hideCalls, *showCalls)
	}

	// Switching Menu bar only -> Dock and menu bar restores Regular policy and re-installs the macOS app menu.
	a.prefs.Interface.IconLocation = "Dock and menu bar"
	a.preferencesChanged()
	a.updateAppIcon()
	if *policy != mygo.ActivationPolicyRegular || *showCalls != 1 || *menuCalls != 1 {
		t.Fatalf("menu-bar-only -> dock-and-menu-bar failed: policy=%q show=%d menu=%d", *policy, *showCalls, *menuCalls)
	}

	// Repeated updateAppIcon while already Regular must not call Dock.Show() again (avoids stealing focus).
	a.updateAppIcon()
	if *showCalls != 1 || *menuCalls != 1 {
		t.Fatalf("redundant updateAppIcon re-applied Regular policy: show=%d menu=%d", *showCalls, *menuCalls)
	}

	// Switching to Dock only while main window is closed destroys tray; switching back via preferencesChanged recreates it.
	a.prefs.Interface.IconLocation = "Dock only"
	a.preferencesChanged()
	if a.subsystems.tray != nil || *destroyCalls != 1 {
		t.Fatalf("Dock only did not destroy tray: tray=%v destroy=%d", a.subsystems.tray != nil, *destroyCalls)
	}
	a.prefs.Interface.IconLocation = "Dock and menu bar"
	a.preferencesChanged()
	if a.subsystems.tray == nil || *createCalls != 2 {
		t.Fatalf("Dock only -> Dock and menu bar did not recreate tray: tray=%v create=%d", a.subsystems.tray != nil, *createCalls)
	}
}

func TestUpdateAppIconSkipsNativeCallsInHeadlessTests(t *testing.T) {
	_, dockIconCalls, createCalls, setTrayCalls, destroyCalls, showCalls, hideCalls, menuCalls := stubNativeTrayHooks(t, false)
	// Restore the real default nativeRuntimeReady (mygo.App.IsReady(), false in headless unit tests).
	nativeRuntimeReady = func() bool { return mygo.App.IsReady() }

	a := newApp()
	a.winLifecycle.runtimeReady = true
	a.prefs.Interface.Scheme = 2
	a.updateAppIcon()
	if a.winLifecycle.appIcon == nil || !a.winLifecycle.appIcon.palette.dark {
		t.Fatalf("headless updateAppIcon did not refresh themed app icon: %+v", a.winLifecycle.appIcon)
	}
	if *dockIconCalls != 0 || *createCalls != 0 || *setTrayCalls != 0 || *destroyCalls != 0 || *showCalls != 0 || *hideCalls != 0 || *menuCalls != 0 {
		t.Fatalf("headless updateAppIcon invoked native hooks: dock=%d create=%d setTray=%d destroy=%d show=%d hide=%d menu=%d",
			*dockIconCalls, *createCalls, *setTrayCalls, *destroyCalls, *showCalls, *hideCalls, *menuCalls)
	}
}
