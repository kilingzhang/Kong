//go:build !ios && !android

package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const platformDesktop = true

type mobileQRScannerState struct{}

func (*app) openMobileQRScanner()                            {}
func (*app) closeMobileQRScanner()                           {}
func (*app) renderPlatformQRScanner(*ui.Context, uiPalette) {}
func (*app) agentPickImages(string, bool)                    {}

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
			return
		}
	}
	w := mygo.NewWindow(a.settingsWindowOptions())
	a.settingsWin = w
	a.settings.onFullScreenSpace = a.mainWindowFullScreen()
	a.syncSettingsFullScreenSpace()
	a.refreshNotificationPermission()
	w.OnClosed(func() {
		a.cancelShortcutRecording()
		if a.settingsWin == w {
			a.settingsWin = nil
			a.settings.onFullScreenSpace = false
		}
	})
	w.OnFocus(func() {
		if a.settingsWin == w && a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) &&
			settingsCategories[a.settings.selected].id == "notifications" {
			a.refreshNotificationPermission()
		}
	})
	w.Focus()
}

func (a *app) renderPlatformSettings(c *ui.Context, p uiPalette) {
	if a.settings.inWindowOpen {
		a.renderInWindowSettings(c, p)
	}
}

func (a *app) bindPlatformAttachmentPicker(btn ui.Element, blockID string) {
	btn.OnClick(func() { a.agentOpenAttachmentPicker(blockID) })
}
