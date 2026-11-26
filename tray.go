package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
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
	return a.allowQuit || a.runtimeReady && a.tray == nil
}

func (a *app) configureLifecycle() {
	mygo.App.OnWindowAllClosed(func() {
		a.flushComposerDraftsNow()
		if !a.allowQuit {
			a.backgrounded = a.tray != nil
			a.updateDockVisibility()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows && !a.allowQuit && a.runtimeReady {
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
		a.stopUpdaterRuntime()
		a.stopAppleCloudRuntime()
		a.shutdownRemoteHub()
		a.stopIsolatedServerIfIdle()
		a.disconnectServerClient()
		if a.tray != nil {
			a.closeTrayPanel()
			a.tray.Destroy()
			a.tray = nil
		}
	})
}

func (a *app) canPairServer() bool {
	if a == nil || !a.server.connected || !a.server.status.Running || a.server.connecting || a.server.busy || a.server.stopping {
		return false
	}
	n := a.server.status.Network
	return len(n.LANAddresses) > 0 || len(n.TailscaleAddresses) > 0 || len(n.P2PAddresses) > 0 || strings.TrimSpace(n.Address) != ""
}

func (a *app) showDevicesSettings() {
	a.settings.navigate(0)
	a.server.scroll.ScrollTo(0, 0, ui.Animation{})
	a.backgrounded = false
	a.updateDockVisibility()
	a.openSettings()
	a.discoverRemoteHostsAsync()
}

func (a *app) checkServerUpdate() {
	a.showDevicesSettings()
	gw, gen := a.gateway(), a.server.gen
	if gw == nil || a.server.busy {
		return
	}
	a.server.busy = true
	a.invalidateAllWindows()
	a.syncTrayMenu()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var status kongd.ServerStatus
		_, err := gw.CallNode(ctx, "", "server.status", nil, &status)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			if err != nil {
				a.server.lastErrScope = serverErrScopeServer
				a.server.lastErr = err.Error()
				a.invalidateAllWindows()
				a.syncTrayMenu()
				return
			}
			a.acceptServerStatus(status)
			a.invalidateAllWindows()
			a.syncTrayMenu()
			if status.Version != kongd.Version || status.APIRevision < kongd.APIRevision {
				a.confirmRestartServer()
				return
			}
			a.server.infoOpen = true
		})
	}()
}

func (a *app) versionClipboardText(notStarted string) string {
	version := a.server.status.Version
	if version == "" {
		version = notStarted
	}
	text := fmt.Sprintf("Kong %s\nKong Server %s\nAPI %d", a.appVersion(), version, a.server.status.APIRevision)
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
	busy := a.server.connecting || a.server.busy || a.server.stopping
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
		{ID: "tray-local-endpoint", Label: localLabel, Disabled: localEndpoint == "", ToolTip: displayHomePath(localEndpoint), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(localEndpoint) }},
		{ID: "tray-remote-address", Label: remoteLabel, Disabled: address == "", ToolTip: m.ServerRemoteAddress(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(address) }},
		{ID: "tray-pair", Label: m.ServerPair() + "…", Disabled: !a.canPairServer(), Click: func(*mygo.MenuItem, *mygo.Window) { a.showDevicesSettings(); a.createServerPairing() }},
		mygo.Separator(),
		action,
	}
	if a.server.updatePending {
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
	if a.updater.phase == updatePhaseReady {
		updateLabel = m.MenuRestartToUpdate()
	}
	screensaverLabel := m.MenuScreensaver()
	if a.screensaver.open {
		screensaverLabel = m.TrayExitScreensaver()
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{ID: "tray-server-status", Label: m.ServerTitle(), Subtitle: subtitle, Icon: icon, Submenu: submenu},
		mygo.Separator(),
		{ID: "tray-version", Label: "Kong " + a.appVersion(), Subtitle: "Kong Server " + version, ToolTip: m.ServerCopyVersions(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(versionInfo) }},
		mygo.Separator(),
		{ID: "tray-open", Label: m.TrayOpenKong(), Click: func(*mygo.MenuItem, *mygo.Window) { a.openMainWindow() }},
		{ID: "tray-screensaver", Label: screensaverLabel, Checked: a.screensaver.open, Accelerator: a.shortcutMenuAccelerator("client.screensaver"), Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleScreensaver() }},
		{ID: "tray-usage", Label: m.MenuUsage(), Accelerator: a.shortcutMenuAccelerator("client.usage.open"), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.backgrounded = false
			a.updateDockVisibility()
			a.openMainWindow()
			a.openUsage()
		}},
		mygo.Separator(),
		{ID: "tray-check-updates", Label: updateLabel, Accelerator: a.shortcutMenuAccelerator("client.update.check"), Click: func(*mygo.MenuItem, *mygo.Window) { a.triggerTrayUpdateAction() }},
		{ID: "tray-send-feedback", Label: m.MenuSendFeedback(), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.backgrounded = false
			a.updateDockVisibility()
			a.openMainWindow()
			a.openFeedbackDialogWithTrigger(a.feedback.pendingCrash != nil, false, "tray")
		}},
		{ID: "tray-settings", Label: m.SettingsEllipsis(), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { a.backgrounded = false; a.updateDockVisibility(); a.openSettings() }},
		mygo.Separator(),
		{ID: "tray-quit", Label: m.TrayQuitKong(), Accelerator: "CmdOrCtrl+Q", Click: func(*mygo.MenuItem, *mygo.Window) { a.quitFromTray() }},
	})
}

func (a *app) syncTrayMenu() {
	if a.uiDispatch.deferTraySync() {
		return
	}
	if runtime.GOOS == "darwin" {
		a.refreshTrayPanel()
		return
	}
	if a.tray != nil {
		a.tray.SetMenu(a.trayMenu())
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
	if a.tray == nil {
		return true
	}
	return a.prefs.Interface.IconLocation != "Menu bar only" && !a.backgrounded
}
func (a *app) updateDockVisibility() {
	if !platformDesktop || !nativeRuntimeReady() {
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
