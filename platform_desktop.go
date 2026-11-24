//go:build !ios && !android

package main

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const platformDesktop = true

type mobileQRScannerState struct{}

func (*app) openMobileQRScanner()                            {}
func (*app) closeMobileQRScanner()                           {}
func (*app) renderPlatformQRScanner(*ui.Context, uiPalette) {}
func (*app) agentPickImages(string, bool)                    {}
func (*app) feedbackPickImages(bool)                         {}
func ensureMobilePhotosPermission(context.Context) bool      { return false }

func (a *app) openSettings() {
	a.refreshServerStatus()
	a.refreshCodexBinaryStatusAsync()
	a.refreshAntigravityBinaryStatusAsync()
	if !a.isDesktopPlatform() {
		s := &a.settings
		if a.viewport.IsCompactOrShort() {
			s.showCategories = true
		} else {
			s.showCategories = false
		}
		s.inWindowOpen = true
		a.invalidateAllWindows()
		return
	}
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		if a.mainWindowFullScreen() && !a.settings.onFullScreenSpace {
			// Recreate the window on the active Space.
			a.settingsWin.Close()
		} else {
			a.settingsWin.Show()
			a.settingsWin.Focus()
			if a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "devices" {
				a.ensureRemoteHostStatus(true)
			}
			return
		}
	}
	w := mygo.NewWindow(a.settingsWindowOptions())
	a.settingsWin = w
	a.settings.onFullScreenSpace = a.mainWindowFullScreen()
	a.syncSettingsFullScreenSpace()
	a.refreshNotificationPermission()
	if a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "devices" {
		a.ensureRemoteHostStatus(true)
	}
	if a.metalHUDWanted() {
		a.syncMetalHUDWindow(w, false)
	}
	w.OnClosed(func() {
		a.cancelShortcutRecording()
		if a.settingsWin == w {
			a.settingsWin = nil
			a.settings.onFullScreenSpace = false
		}
	})
	w.OnFocus(func() {
		if a.settingsWin != w || a.settings.selected < 0 || a.settings.selected >= len(settingsCategories) {
			return
		}
		switch settingsCategories[a.settings.selected].id {
		case "notifications":
			a.refreshNotificationPermission()
		case "devices":
			a.ensureRemoteHostStatus(true)
		}
	})
	w.Focus()
}

func (a *app) renderPlatformSettings(c *ui.Context, p uiPalette) {
	if a.settings.inWindowOpen {
		a.renderInWindowSettings(c, p)
	}
}

func (a *app) bindPlatformAttachmentPicker(c *ui.Context, p uiPalette, btn ui.Element, blockID string) {
	if !a.isDesktopPlatform() {
		a.bindMobileAttachmentPickerSheet(c, p, btn, blockID)
		return
	}
	btn.OnClick(func() { a.agentOpenAttachmentPicker(blockID) })
}

func (a *app) bindFeedbackAttachmentPicker(_ *ui.Context, _ uiPalette, btn ui.Element) {
	btn.OnClick(func() { a.openFeedbackFilePicker() })
}

func (a *app) openRemoteDesktopWindow() bool {
	if !a.runtimeReady || !a.isDesktopPlatform() {
		return false
	}
	st := a.remoteDesktopState()
	title := a.msg().RemoteDesktopTitle()
	if st.label != "" {
		title = st.label + " — " + title
	}
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		a.desktopWin.SetTitle(title)
		a.desktopWin.Show()
		a.desktopWin.Focus()
		a.desktopWin.Invalidate()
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
		Content:              ui.View(a.remoteDesktopWindowView),
		Page:                 mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	a.desktopWin = w
	w.OnClosed(func() {
		if a.desktopWin == w {
			a.desktopWin = nil
			a.closeRemoteDesktop(true)
		}
	})
	w.Focus()
	return true
}

func (a *app) closeRemoteDesktopWindow() {
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		w := a.desktopWin
		a.desktopWin = nil
		w.Close()
	}
}

func (a *app) toggleRemoteDesktopFullScreen() {
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		a.desktopWin.ToggleFullScreen()
		a.desktopWin.Invalidate()
	}
}

func (a *app) isRemoteDesktopFullScreen() bool {
	return a.desktopWin != nil && !a.desktopWin.IsDestroyed() && a.desktopWin.IsFullScreen()
}

// resizeRemoteDesktopWindowToAspect fits the dedicated macOS Remote Desktop
// window cleanly to the remote display's aspect ratio (plus the 40pt top bar)
// so there are no wasted black letterbox bars on initial connection.
func (a *app) resizeRemoteDesktopWindowToAspect(frameW, frameH int) {
	if a.desktopWin == nil || a.desktopWin.IsDestroyed() || a.desktopWin.IsFullScreen() {
		return
	}
	if frameW <= 0 || frameH <= 0 {
		return
	}
	const chromeBarH = 40
	curW, _ := a.desktopWin.Size()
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
	a.desktopWin.SetSize(targetW, targetVideoH+chromeBarH)
}
