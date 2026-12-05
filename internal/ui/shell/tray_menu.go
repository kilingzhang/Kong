package shell

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/pathfmt"
)

func (ctl *Controller) VersionClipboardText(notStarted string) string {
	snap := ctl.host.TrayServerSnapshot()
	version := snap.Version
	if version == "" {
		version = notStarted
	}
	text := fmt.Sprintf("Kong %s\nKong Server %s\nAPI %d", ctl.AppVersion(), version, snap.APIRevision)
	if coreID := ctl.host.CoreBuildID(); coreID != "" && coreID != "factory" {
		text += "\nCore Build " + coreID
	}
	return text
}

func serverLocalEndpointFrom(snap TrayServerSnapshot) string {
	if snap.SocketPath != "" {
		return snap.SocketPath
	}
	if strings.HasPrefix(snap.Endpoint, "unix://") {
		return strings.TrimPrefix(snap.Endpoint, "unix://")
	}
	return ""
}

// TrayMenu builds the fallback/context native menu attached to the status bar icon.
func (ctl *Controller) TrayMenu() *mygo.Menu {
	m := ctl.host.Messages(nil)
	snap := ctl.host.TrayServerSnapshot()
	busy := snap.Transition != ""
	running := snap.Connected && snap.Running
	subtitle := m.TrayServerDisconnected()
	if busy {
		subtitle = m.TrayServerConnecting()
	} else if running {
		subtitle = m.TrayServerRunning()
	}
	action := &mygo.MenuItem{
		ID:       "tray-server-start",
		Label:    m.ServerStart(),
		Disabled: busy,
		Click:    func(*mygo.MenuItem, *mygo.Window) { ctl.host.ConnectServerAsync() },
	}
	if running {
		action = &mygo.MenuItem{
			ID:       "tray-server-stop",
			Label:    m.ServerStop(),
			Disabled: busy,
			Click:    func(*mygo.MenuItem, *mygo.Window) { ctl.host.ConfirmStopServer() },
		}
	}
	localEndpoint := serverLocalEndpointFrom(snap)
	localLabel := m.ServerLocalEndpoint()
	address := snap.NetworkAddress
	remoteLabel := m.ServerRemoteAddress()
	if address != "" {
		remoteLabel = address
	}
	submenu := []*mygo.MenuItem{
		{ID: "tray-local-endpoint", Label: localLabel, Disabled: localEndpoint == "", ToolTip: pathfmt.ShortenHome(localEndpoint), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(localEndpoint) }},
		{ID: "tray-remote-address", Label: remoteLabel, Disabled: address == "", ToolTip: m.ServerRemoteAddress(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(address) }},
		{ID: "tray-pair", Label: m.ServerPair() + "…", Disabled: !snap.CanPairServer, Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.ShowDevicesSettings(); ctl.host.CreateServerPairing() }},
		mygo.Separator(),
		action,
	}
	if snap.UpdatePending {
		submenu = append(submenu, &mygo.MenuItem{
			ID:       "tray-server-update",
			Label:    m.ServerUpdatePending(),
			Disabled: busy || !running,
			Click:    func(*mygo.MenuItem, *mygo.Window) { ctl.ShowServerUpdatePrompt() },
		})
	}
	submenu = append(submenu,
		&mygo.MenuItem{ID: "tray-server-restart", Label: m.ServerRestart(), Disabled: !running || busy, Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.ConfirmRestartServer() }},
		&mygo.MenuItem{ID: "tray-server-reconnect", Label: m.ServerReconnect(), Disabled: busy, Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.ConnectServerAsync() }},
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-devices-settings", Label: m.CatDevices() + "…", Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.ShowDevicesSettings() }},
	)
	version := snap.Version
	if version == "" {
		version = m.ServerNotStarted()
	}
	versionInfo := ctl.VersionClipboardText(m.ServerNotStarted())
	icon, _ := mygo.NewMenuIcon(ctl.CurrentAppIconDockData(), false)
	updateLabel := m.MenuCheckUpdates()
	if ctl.Updater.Phase == UpdatePhaseReady {
		updateLabel = m.MenuRestartToUpdate()
	}
	screensaverLabel := m.MenuScreensaver()
	if ctl.Screensaver.Open {
		screensaverLabel = m.TrayExitScreensaver()
	}
	items := ctl.appendTrayTriageMenuItems(nil, m)
	items = append(items,
		&mygo.MenuItem{ID: "tray-server-status", Label: m.ServerTitle(), Subtitle: subtitle, Icon: icon, Submenu: submenu},
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-version", Label: "Kong " + ctl.AppVersion(), Subtitle: "Kong Server " + version, ToolTip: m.ServerCopyVersions(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.Clipboard.WriteText(versionInfo) }},
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-open", Label: m.TrayOpenKong(), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.OpenMainWindow() }},
		&mygo.MenuItem{ID: "tray-screensaver", Label: screensaverLabel, Checked: ctl.Screensaver.Open, Accelerator: ctl.host.ShortcutMenuAccelerator("client.screensaver"), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.ToggleScreensaver() }},
		&mygo.MenuItem{ID: "tray-usage", Label: m.MenuUsage(), Accelerator: ctl.host.ShortcutMenuAccelerator("client.usage.open"), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.OpenUsageFromTray() }},
	)
	items = ctl.appendTrayRemoteDesktopMenuItems(items, m)
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-check-updates", Label: updateLabel, Accelerator: ctl.host.ShortcutMenuAccelerator("client.update.check"), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.TriggerTrayUpdateAction() }},
		&mygo.MenuItem{ID: "tray-send-feedback", Label: m.MenuSendFeedback(), Click: func(*mygo.MenuItem, *mygo.Window) {
			ctl.host.OpenMainWindow()
			ctl.OpenFeedbackDialogWithTrigger(ctl.Feedback.Capture.PendingCrash != nil, false, "tray")
		}},
		&mygo.MenuItem{ID: "tray-settings", Label: m.SettingsEllipsis(), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.OpenSettingsFromTray() }},
		mygo.Separator(),
		&mygo.MenuItem{ID: "tray-quit", Label: m.TrayQuitKong(), Accelerator: "CmdOrCtrl+Q", Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.QuitFromTray() }},
	)
	return mygo.NewMenu(items)
}

func (ctl *Controller) SyncTrayMenu() {
	if ctl.Dispatch.DeferTraySync() {
		return
	}
	if runtime.GOOS == "darwin" {
		ctl.syncTrayResources()
		ctl.refreshTrayPanel()
		return
	}
	if ctl.host.RuntimeReady() && ctl.AppIcon.Tray != nil {
		ctl.AppIcon.Tray.SetMenu(ctl.TrayMenu())
	}
	ctl.refreshTrayPanel()
}
