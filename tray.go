package main

import (
	shellui "kong/internal/ui/shell"
	"fmt"
	"github.com/egoist/mygo/ui"
	"math"
	"runtime"
	"strings"

	"github.com/egoist/mygo"

	"kong/internal/client/hostsys"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) closeAllWindows() {
	for _, w := range mygo.Windows() {
		w.Close()
	}
}

func (a *app) quitFromTray() {
	a.allowQuit = true
	mygo.App.Quit()
}

func (a *app) shouldAllowQuit(e *mygo.QuitEvent) bool {
	if (e != nil && e.SessionEnding) || a.isTestAutoQuit() {
		a.allowQuit = true
		return true
	}
	// With no tray recovery/quit surface, retain normal Cmd+Q semantics.
	return a.allowQuit || a.winLifecycle.runtimeReady && a.subsystems.tray == nil
}

func (a *app) configureLifecycle() {
	mygo.App.OnWindowAllClosed(func() {
		a.flushComposerDraftsNow()
		if !a.allowQuit {
			a.backgrounded = a.subsystems.tray != nil
			a.updateDockVisibility()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows && !a.allowQuit && a.winLifecycle.runtimeReady {
			a.openMainWindow()
		}
	})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		a.flushComposerDraftsNow()
		if a.shouldAllowQuit(e) {
			return
		}
		e.PreventDefault()
		a.backgrounded = true
		a.closeAllWindows()
		a.updateDockVisibility()
	})
	mygo.App.OnQuitCanceled(func() {
		a.allowQuit = false
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		a.flushComposerDraftsNow()
		a.closeSpeechRuntime()
		a.shell().StopUpdaterRuntime()
		a.stopAppleCloudRuntime()
		a.shutdownRemoteHub()
		a.closeClientCache()
		a.stopIsolatedServerIfIdle()
		a.disconnectServerClient()
		if a.subsystems.tray != nil {
			a.closeTrayPanel()
			a.subsystems.tray.Destroy()
			a.subsystems.tray = nil
		}
	})
}

func (a *app) canPairServer() bool {
	if a == nil || !a.server.connected || !a.server.status.Running || a.server.connecting || a.server.ops.busy || a.server.ops.stopping {
		return false
	}
	n := a.server.status.Network
	return len(n.LANAddresses) > 0 || len(n.TailscaleAddresses) > 0 || len(n.P2PAddresses) > 0 || strings.TrimSpace(n.Address) != ""
}

func (a *app) showDevicesSettings() {
	a.settings.Navigate(0)
	a.server.scroll.ScrollTo(0, 0, ui.Animation{})
	a.backgrounded = false
	a.updateDockVisibility()
	a.openSettings()
	a.subsystems.devices.DiscoverRemoteHostsAsync()
}

func (a *app) versionClipboardText(notStarted string) string {
	version := a.server.status.Version
	if version == "" {
		version = notStarted
	}
	text := fmt.Sprintf("Kong %s\nKong Server %s\nAPI %d", a.shell().AppVersion(), version, a.server.status.APIRevision)
	if CoreBuildID != "" && CoreBuildID != "factory" {
		text += "\nCore Build " + CoreBuildID
	}
	return text
}

func (a *app) serverLocalEndpoint() string {
	if a.server.status.SocketPath != "" {
		return a.server.status.SocketPath
	}
	if strings.HasPrefix(a.server.status.Endpoint, "unix://") {
		return strings.TrimPrefix(a.server.status.Endpoint, "unix://")
	}
	return ""
}

func (a *app) trayMenu() *mygo.Menu {
	m := a.msg()
	busy := a.server.connecting || a.server.ops.busy || a.server.ops.stopping
	running := a.server.connected && a.server.status.Running
	subtitle := m.TrayServerDisconnected()
	if busy {
		subtitle = m.TrayServerConnecting()
	} else if running {
		subtitle = m.TrayServerRunning()
	}
	action := &mygo.MenuItem{ID: "tray-server-start", Label: m.ServerStart(), Disabled: busy,
		Click: func(*mygo.MenuItem, *mygo.Window) { a.connectServerAsync() }}
	if running {
		action = &mygo.MenuItem{ID: "tray-server-stop", Label: m.ServerStop(), Disabled: busy,
			Click: func(*mygo.MenuItem, *mygo.Window) { a.confirmStopServer() }}
	}
	localEndpoint := a.serverLocalEndpoint()
	localLabel := m.ServerLocalEndpoint()
	address := a.server.status.Network.Address
	remoteLabel := m.ServerRemoteAddress()
	if address != "" {
		remoteLabel = address
	}
	submenu := []*mygo.MenuItem{
		{ID: "tray-local-endpoint", Label: localLabel, Disabled: localEndpoint == "", ToolTip: pathfmt.ShortenHome(localEndpoint), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(localEndpoint) }},
		{ID: "tray-remote-address", Label: remoteLabel, Disabled: address == "", ToolTip: m.ServerRemoteAddress(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(address) }},
		{ID: "tray-pair", Label: m.ServerPair() + "…", Disabled: !a.canPairServer(), Click: func(*mygo.MenuItem, *mygo.Window) { a.showDevicesSettings(); a.subsystems.devices.CreateServerPairing() }},
		mygo.Separator(),
		action,
	}
	if a.server.domainUpd.updatePending {
		submenu = append(submenu, &mygo.MenuItem{
			ID: "tray-server-update", Label: m.ServerUpdatePending(), Disabled: busy || !running,
			Click: func(*mygo.MenuItem, *mygo.Window) { a.showServerUpdatePrompt() },
		})
	}
	submenu = append(submenu,
		&mygo.MenuItem{ID: "tray-server-restart", Label: m.ServerRestart(), Disabled: !running || busy, Click: func(*mygo.MenuItem, *mygo.Window) { a.confirmRestartServer() }},
		&mygo.MenuItem{ID: "tray-server-reconnect", Label: m.ServerReconnect(), Disabled: busy, Click: func(*mygo.MenuItem, *mygo.Window) { a.connectServerAsync() }},
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-devices-settings", Label: m.CatDevices() + "…", Click: func(*mygo.MenuItem, *mygo.Window) { a.showDevicesSettings() }},
	)
	version := a.server.status.Version
	if version == "" {
		version = m.ServerNotStarted()
	}
	versionInfo := a.versionClipboardText(m.ServerNotStarted())
	icon, _ := mygo.NewMenuIcon(a.currentAppIconDockData(), false)
	updateLabel := m.MenuCheckUpdates()
	if a.shell().Updater.Phase == shellui.UpdatePhaseReady {
		updateLabel = m.MenuRestartToUpdate()
	}
	screensaverLabel := m.MenuScreensaver()
	if a.shell().Screensaver.Open {
		screensaverLabel = m.TrayExitScreensaver()
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{ID: "tray-server-status", Label: m.ServerTitle(), Subtitle: subtitle, Icon: icon, Submenu: submenu},
		mygo.Separator(),
		{ID: "tray-version", Label: "Kong " + a.shell().AppVersion(), Subtitle: "Kong Server " + version, ToolTip: m.ServerCopyVersions(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(versionInfo) }},
		mygo.Separator(),
		{ID: "tray-open", Label: m.TrayOpenKong(), Click: func(*mygo.MenuItem, *mygo.Window) { a.openMainWindow() }},
		{ID: "tray-screensaver", Label: screensaverLabel, Checked: a.shell().Screensaver.Open, Accelerator: a.shortcutMenuAccelerator("client.screensaver"), Click: func(*mygo.MenuItem, *mygo.Window) { a.shell().ToggleScreensaver() }},
		{ID: "tray-usage", Label: m.MenuUsage(), Accelerator: a.shortcutMenuAccelerator("client.usage.open"), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.backgrounded = false
			a.updateDockVisibility()
			a.openMainWindow()
			a.usage.OpenModal()
		}},
		mygo.Separator(),
		{ID: "tray-check-updates", Label: updateLabel, Accelerator: a.shortcutMenuAccelerator("client.update.check"), Click: func(*mygo.MenuItem, *mygo.Window) { a.shell().TriggerTrayUpdateAction() }},
		{ID: "tray-send-feedback", Label: m.MenuSendFeedback(), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.backgrounded = false
			a.updateDockVisibility()
			a.openMainWindow()
			a.shell().OpenFeedbackDialogWithTrigger(a.shell().Feedback.Capture.PendingCrash != nil, false, "tray")
		}},
		{ID: "tray-settings", Label: m.SettingsEllipsis(), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { a.backgrounded = false; a.updateDockVisibility(); a.openSettings() }},
		mygo.Separator(),
		{ID: "tray-quit", Label: m.TrayQuitKong(), Accelerator: "CmdOrCtrl+Q", Click: func(*mygo.MenuItem, *mygo.Window) { a.quitFromTray() }},
	})
}

func (a *app) syncTrayMenu() {
	if a.subsystems.uiDispatch.deferTraySync() {
		return
	}
	if runtime.GOOS == "darwin" {
		a.refreshTrayPanel()
		return
	}
	if a.subsystems.tray != nil {
		a.subsystems.tray.SetMenu(a.trayMenu())
	}
}

// setupTray shares the preference-aware icon and tray configuration path.
func (a *app) setupTray() { a.updateAppIcon() }

var (
	dockPolicyFn     = func() mygo.ActivationPolicy { return mygo.App.ActivationPolicy() }
	setDockVisibleFn = func(show bool) {
		if show {
			mygo.App.Dock.Show()
		} else {
			mygo.App.Dock.Hide()
		}
	}
	reinstallAppMenuFn func(a *app)
)

// dockVisible retains a Dock recovery surface whenever no tray exists.
func (a *app) dockVisible() bool {
	if a.subsystems.tray == nil {
		return true
	}
	return a.prefs.Interface.IconLocation != "Menu bar only" && !a.backgrounded
}
func (a *app) updateDockVisibility() {
	if !kit.PlatformDesktop || !nativeRuntimeReady() {
		return
	}
	show := a.dockVisible()
	want := mygo.ActivationPolicyAccessory
	if show {
		want = mygo.ActivationPolicyRegular
	}
	if dockPolicyFn() == want {
		return
	}
	setDockVisibleFn(show)
	if show && runtime.GOOS == "darwin" {
		if reinstallAppMenuFn != nil {
			reinstallAppMenuFn(a)
		} else {
			mygo.App.SetMenu(a.applicationMenu())
		}
	}
}

func (a *app) toggleSidebar() {
	if a.usesPhoneSessionRoot() {
		a.compactNavA.phoneOnSessionList = !a.compactNavA.phoneOnSessionList
		a.compactNavB.phoneRootPopOffset = ui.Point{}
		if !a.compactNavA.phoneOnSessionList {
			a.markVisibleActiveSessionRead()
		}
		a.refreshMain()
		return
	}
	if a.compactNavA.compactWorkspace {
		a.compactNavA.compactSidebarOpen = !a.compactNavA.compactSidebarOpen
		if !a.compactNavA.compactSidebarOpen {
			a.markVisibleActiveSessionRead()
		}
		a.refreshMain()
		return
	}
	if a.win != nil && !a.prefs.Interface.PreserveWidth && a.prefs.Interface.Layout != 0 && !a.win.IsFullScreen() {
		w, h := a.win.Size()
		next := a.sidebarWindowWidth(w)
		if next != w {
			a.win.SetSize(next, h)
		}
	} else {
		a.sidebarDrag.sidebarWindowResize = 0
	}
	a.collapsed = !a.collapsed
	a.refreshMain()
}

// sidebarWindowWidth preserves the actual size change across a collapse/expand
// pair, keeping automatic resizing in the docked layout.
func (a *app) sidebarWindowWidth(width int) int {
	if a.collapsed {
		width += a.sidebarDrag.sidebarWindowResize
		a.sidebarDrag.sidebarWindowResize = 0
		return width
	}
	zoom := a.resolvedUIZoom()
	scaledSidebar := int(math.Round(float64(a.effectiveSidebarWidth(float32(width)) * zoom)))
	dockedFloor := max(mainWindowAutoResizeFloor, int(math.Ceil(float64(kit.CompactWorkspaceWidth*zoom))))
	a.sidebarDrag.sidebarWindowResize = min(scaledSidebar, max(0, width-dockedFloor))
	return width - a.sidebarDrag.sidebarWindowResize
}

// refreshSystemAppearance separates the host appearance from the in-app
// Light/Dark override used for native materials and controls.
func (a *app) refreshSystemAppearance() bool {
	dark := hostsys.SystemAppearanceIsDark()
	changed := a.winLifecycle.systemDark != dark
	a.winLifecycle.systemDark = dark
	return changed
}

var (
	nativeRuntimeReady = func() bool { return mygo.App.IsReady() }
	setDockIconFn      = func(icon []byte) error { return mygo.App.Dock.SetIcon(icon) }
	createTrayFn       func(a *app, icon *appIconArtwork) (*mygo.Tray, error)
	setTrayIconFn      = func(tray *mygo.Tray, icon []byte) error { return tray.SetIcon(icon, false) }
	destroyTrayFn      func(a *app)
)

func (a *app) updateAppIcon() {
	if !kit.PlatformDesktop || !a.winLifecycle.runtimeReady {
		return
	}
	appearanceChanged := a.refreshSystemAppearance()
	iconChanged := a.refreshThemedAppIcon()
	icon := a.currentAppIcon()
	if appearanceChanged || iconChanged {
		a.invalidateAllWindows()
	}
	a.clearSettingsError(errCreateTrayIcon, errSetTrayIcon, errSetDockIcon)
	if !nativeRuntimeReady() {
		return
	}
	if runtime.GOOS == "darwin" && a.winLifecycle.appliedDockIcon != icon {
		if err := setDockIconFn(icon.dock); err != nil {
			a.setSettingsError(errSetDockIcon, err)
		} else {
			a.winLifecycle.appliedDockIcon = icon
		}
	}
	location := a.prefs.Interface.IconLocation
	if location != "Dock only" {
		if a.subsystems.tray == nil {
			var (
				tray *mygo.Tray
				err  error
			)
			if createTrayFn != nil {
				tray, err = createTrayFn(a, icon)
			} else {
				tray, err = mygo.NewTray(mygo.TrayOptions{ID: "kong", Icon: icon.tray, ToolTip: a.msg().AppName(), Menu: a.trayMenu()})
				if err == nil {
					a.subsystems.tray = tray
					a.installTrayPanel()
				}
			}
			if err != nil {
				a.setSettingsError(errCreateTrayIcon, err)
				a.updateDockVisibility()
				return
			}
			a.subsystems.tray = tray
			a.winLifecycle.appliedTrayIcon = icon
		} else if a.winLifecycle.appliedTrayIcon != icon {
			if err := setTrayIconFn(a.subsystems.tray, icon.tray); err != nil {
				a.setSettingsError(errSetTrayIcon, err)
			} else {
				a.winLifecycle.appliedTrayIcon = icon
			}
			a.syncTrayMenu()
		}
	} else if a.subsystems.tray != nil {
		if destroyTrayFn != nil {
			destroyTrayFn(a)
		} else {
			a.closeTrayPanel()
			a.subsystems.tray.Destroy()
			a.subsystems.tray = nil
			a.winLifecycle.appliedTrayIcon = nil
		}
	}
	a.updateDockVisibility()
}
