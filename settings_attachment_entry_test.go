//go:build !ios && !android

package main

import (
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestPhoneSettingsEntryKeepsDesktopCapabilities(t *testing.T) {
	a := newApp()
	a.server.Cfg.StateDir = t.TempDir()
	a.wsCtrl().NavA.PhoneWorkspace = true
	a.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	if !a.wsCtrl().UsesPhoneSessionRoot() {
		t.Fatal("parent workspace phone presentation is unavailable")
	}
	a.openSettings()
	if !a.settings.Window.InWindowOpen || a.winLifecycle.settingsWin != nil {
		t.Fatal("phone-width desktop settings must open in the current window")
	}
	if !a.wsCtrl().IsDesktopPlatform() || !(&settingsHost{a: a}).PlatformDesktop() {
		t.Fatal("phone presentation changed native desktop capabilities")
	}
}

func TestPhoneAttachmentEntryUsesAvailableDesktopActions(t *testing.T) {
	for _, feedback := range []bool{false, true} {
		t.Run(map[bool]string{false: "chat", true: "feedback"}[feedback], func(t *testing.T) {
			a := newApp()
			a.server.Cfg.StateDir = t.TempDir()
			a.prefs.Interface.Language = "en"
			a.wsCtrl().NavA.PhoneWorkspace = true
			a.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
			tester := newClockTester(t, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					button := ui.Button("Attach")
					if feedback {
						a.bindFeedbackAttachmentPicker(kit.Colors(false), button)
					} else {
						a.bindPlatformAttachmentPicker(kit.Colors(false), button, "pane")
					}
				})
			}, 390, 844)
			if err := tester.Click("Attach"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !tester.HasText(a.tx().AgentAttachPhotos()) || !tester.HasText(a.tx().AgentAttachChooseFiles()) {
				t.Fatalf("missing mobile-style attachment choices: %v", tester.Texts())
			}
			if tester.HasText(a.tx().AgentAttachTakePhoto()) {
				t.Fatal("desktop must not offer the mobile-only camera picker")
			}
		})
	}
}

func TestDesktopAttachmentPhotoPickerOptions(t *testing.T) {
	parent := &mygo.Window{}
	options := desktopAttachmentImageOptions(parent, "Photos")
	if options.Parent != parent || options.Title != "Photos" || !options.Multiple || len(options.Filters) != 1 {
		t.Fatalf("invalid desktop photo dialog options: %+v", options)
	}
	for _, extension := range []string{"png", "heic", "gif", "mp4", "mov"} {
		found := false
		for _, allowed := range options.Filters[0].Extensions {
			found = found || allowed == extension
		}
		if !found {
			t.Fatalf("photo/video picker excludes %s", extension)
		}
	}
}
