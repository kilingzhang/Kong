//go:build !ios && !android

package main

import (
	"context"
	settingsui "kong/internal/ui/settings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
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
	wasOpen := a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	if wasOpen {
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
	if !wasOpen {
		a.settingsCtrl().LeaveDevicePath()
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
			a.subsystems.devices.EnsureRemoteHostStatus(true)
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
	var w *mygo.Window
	w = mygo.NewWindow(mygo.WindowOptions{
		Title:                title,
		Width:                1240,
		Height:               780,
		MinWidth:             remotedesktop.WindowMinWidth,
		MinHeight:            remotedesktop.WindowMinHeight,
		TitleBarStyle:        mygo.TitleBarHiddenInset,
		TitleBarHeight:       40,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 14},
		StateKey:             "remote-desktop",
		Content: ui.View(func(c *ui.Context) {
			// A window on its way out draws nothing: the screen has moved on.
			if a.winLifecycle.desktopWin != w {
				return
			}
			if a.subsystems.screenApps.child {
				a.drawScreenAppWindow(c)
				return
			}
			a.remoteDesktop().WindowView(c)
		}),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	a.winLifecycle.desktopWin = w
	// A saved size below the minimum is a mini monitor's, kept by a process
	// that ended while it was up.
	if width, height := w.Size(); !w.IsFullScreen() && (width < remotedesktop.WindowMinWidth || height < remotedesktop.WindowMinHeight) {
		w.SetSize(1240, 780)
		w.Center()
	}
	w.OnClose(func(e *mygo.CloseEvent) {
		if a.winLifecycle.desktopWin != w {
			return
		}
		fullScreen := w.IsFullScreen()
		// A full screen window the request let go of closes itself, once it
		// is out of full screen.
		if a.remoteDesktop().HandleDedicatedWindowCloseRequest() || fullScreen && a.winLifecycle.desktopWin != w {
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
		if w.IsFullScreen() {
			// Leave first, so that it is not remembered, and does not open
			// over the main window next time, as a full screen window.
			w.OnLeaveFullScreen(w.Close)
			w.SetFullScreen(false)
			return
		}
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

// resizeRemoteDesktopWindowToAspect fits the dedicated Remote Desktop window to
// the remote display's shape on initial connection, so there are no black bars.
// A full screen or maximized window already has the size the user asked for.
func (a *app) resizeRemoteDesktopWindowToAspect(frameW, frameH int) {
	w := a.winLifecycle.desktopWin
	if w == nil || w.IsDestroyed() || w.IsFullScreen() || w.IsMaximized() {
		return
	}
	cur := w.Bounds()
	if next, ok := remotedesktop.AspectWindowFrame(cur, mygo.Screen.DisplayMatching(cur).WorkArea, frameW, frameH); ok {
		w.SetBounds(next)
	}
}
