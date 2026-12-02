//go:build !ios && !android

package main

import (
	"context"
	settingsui "kong/internal/ui/settings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type mobileQRScannerState struct{}

func (*app) openMobileQRScanner()                             {}
func (*app) closeMobileQRScanner()                            {}
func (*app) renderPlatformQRScanner(*ui.Context, kit.Palette) {}
func ensureMobilePhotosPermission(context.Context) bool       { return false }

func (a *app) openSettings() {
	a.gwMgr().RefreshServerStatus()
	a.settingsCtrl().RefreshCodexBinaryStatusAsync()
	a.settingsCtrl().RefreshAntigravityBinaryStatusAsync()
	if a.settings.Window.InWindowOpen || a.wsCtrl().UsesPhoneSessionRoot() || !a.wsCtrl().IsDesktopPlatform() {
		if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
			a.winLifecycle.settingsWin.Close()
		}
		a.settingsCtrl().OpenInWindow()
		a.invalidateAllWindows()
		return
	}
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		if a.mainWindowFullScreen() && !a.settings.Window.OnFullScreenSpace {
			// Recreate the window on the active Space.
			a.winLifecycle.settingsWin.Close()
		} else {
			a.winLifecycle.settingsWin.Show()
			a.winLifecycle.settingsWin.Focus()
			if a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "devices" {
				a.subsystems.devices.EnsureRemoteHostStatus(true)
			}
			return
		}
	}
	w := mygo.NewWindow(a.settingsWindowOptions())
	a.winLifecycle.settingsWin = w
	a.settings.Window.OnFullScreenSpace = a.mainWindowFullScreen()
	a.syncSettingsFullScreenSpace()
	a.shell().RefreshNotificationPermission()
	if a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "devices" {
		a.subsystems.devices.EnsureRemoteHostStatus(true)
	}
	if a.shell().MetalHUDWanted() {
		a.shell().SyncMetalHUDWindow(w, false)
	}
	w.OnClosed(func() {
		a.shortcuts().CancelRecording()
		if a.winLifecycle.settingsWin == w {
			a.winLifecycle.settingsWin = nil
			a.settings.Window.OnFullScreenSpace = false
		}
	})
	w.OnFocus(func() {
		if a.winLifecycle.settingsWin != w || a.settings.Nav.Selected < 0 || a.settings.Nav.Selected >= len(settingsui.Categories) {
			return
		}
		switch settingsui.Categories[a.settings.Nav.Selected].ID {
		case "general":
			a.shell().RefreshNotificationPermission()
		case "devices":
			a.subsystems.devices.EnsureRemoteHostStatus(true)
		}
	})
	w.Focus()
}

func (a *app) renderPlatformSettings(c *ui.Context, p kit.Palette) {
	if a.settings.Window.InWindowOpen {
		a.renderInWindowSettings(c, p)
	}
}

func (a *app) bindPlatformAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element, blockID string) {
	if a.wsCtrl().UsesPhoneSessionRoot() || !a.wsCtrl().IsDesktopPlatform() {
		a.chatCtrl().BindMobileAttachmentPickerSheet(c, p, btn, blockID)
		return
	}
	btn.OnClick(func() { a.chatCtrl().AgentOpenAttachmentPicker(blockID) })
}

func (a *app) bindFeedbackAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element) {
	if a.wsCtrl().UsesPhoneSessionRoot() || !a.wsCtrl().IsDesktopPlatform() {
		a.bindFeedbackAttachmentSheet(c, p, btn)
		return
	}
	btn.OnClick(func() { a.shell().OpenFeedbackFilePicker() })
}

func (a *app) openRemoteDesktopWindow(title string) bool {
	if !a.winLifecycle.runtimeReady || !a.wsCtrl().IsDesktopPlatform() {
		return false
	}
	if title == "" {
		title = a.msg().RemoteDesktopTitle()
	}
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		a.winLifecycle.desktopWin.SetTitle(title)
		a.winLifecycle.desktopWin.Show()
		a.winLifecycle.desktopWin.Focus()
		a.winLifecycle.desktopWin.Invalidate()
		return true
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:                title,
		Width:                1240,
		Height:               780,
		MinWidth:             680,
		MinHeight:            440,
		TitleBarStyle:        mygo.TitleBarHiddenInset,
		TitleBarHeight:       40,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 14},
		StateKey:             "remote-desktop",
		Content:              ui.View(a.remoteDesktop().WindowView),
		Page:                 mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	a.winLifecycle.desktopWin = w
	w.OnClose(func(e *mygo.CloseEvent) {
		if a.winLifecycle.desktopWin == w && a.remoteDesktop().HandleDedicatedWindowCloseRequest() {
			e.PreventDefault()
		}
	})
	w.OnMinimize(func() {
		if a.winLifecycle.desktopWin == w {
			a.remoteDesktop().HandleDedicatedWindowMinimize()
		}
	})
	w.OnClosed(func() {
		if a.winLifecycle.desktopWin == w {
			a.winLifecycle.desktopWin = nil
			if a.remoteDesktop().IsOpen() {
				a.remoteDesktop().Close(true)
			}
		}
	})
	w.Focus()
	return true
}

func (a *app) closeRemoteDesktopWindow() {
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		w := a.winLifecycle.desktopWin
		a.winLifecycle.desktopWin = nil
		w.Close()
	}
}

func (a *app) toggleRemoteDesktopFullScreen() {
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		a.winLifecycle.desktopWin.ToggleFullScreen()
		a.winLifecycle.desktopWin.Invalidate()
	}
}

func (a *app) isRemoteDesktopFullScreen() bool {
	return a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() && a.winLifecycle.desktopWin.IsFullScreen()
}

// resizeRemoteDesktopWindowToAspect fits the dedicated macOS Remote Desktop
// window cleanly to the remote display's aspect ratio (plus the 40pt top bar)
// so there are no wasted black letterbox bars on initial connection.
func (a *app) resizeRemoteDesktopWindowToAspect(frameW, frameH int) {
	if a.winLifecycle.desktopWin == nil || a.winLifecycle.desktopWin.IsDestroyed() || a.winLifecycle.desktopWin.IsFullScreen() {
		return
	}
	if frameW <= 0 || frameH <= 0 {
		return
	}
	const chromeBarH = 40
	curW, _ := a.winLifecycle.desktopWin.Size()
	if curW < 760 {
		curW = 1180
	}
	if curW > 1440 {
		curW = 1440
	}
	aspect := float64(frameW) / float64(frameH)
	if aspect < 0.5 || aspect > 4.0 {
		return
	}
	targetW := curW
	targetVideoH := int(float64(targetW)/aspect + 0.5)
	const maxVideoH = 880
	const minVideoH = 420
	if targetVideoH > maxVideoH {
		targetVideoH = maxVideoH
		targetW = int(float64(targetVideoH)*aspect + 0.5)
	} else if targetVideoH < minVideoH {
		targetVideoH = minVideoH
		targetW = int(float64(targetVideoH)*aspect + 0.5)
	}
	if targetW < 680 {
		targetW = 680
	}
	if targetW > 1600 {
		targetW = 1600
	}
	a.winLifecycle.desktopWin.SetSize(targetW, targetVideoH+chromeBarH)
}
