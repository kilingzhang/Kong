//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/remotehost"
	"kong/internal/ui/kit"
)

func loadRealMacAppsForTest(t *testing.T) map[string]kongproto.RemoteHostApp {
	t.Helper()
	out := map[string]kongproto.RemoteHostApp{}
	if runtime.GOOS != "darwin" {
		return out
	}
	svc, err := remotehost.New()
	if err != nil {
		t.Logf("remotehost.New unavailable in this test env: %v", err)
		return out
	}
	defer func() { _ = svc.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	apps, err := svc.Apps(ctx)
	if err != nil {
		t.Fatalf("remotehost.Apps failed: %v", err)
	}
	iconCount := 0
	for _, ap := range apps {
		item := kongproto.RemoteHostApp(ap)
		if len(item.IconPNG) > 0 {
			if _, err := png.Decode(bytes.NewReader(item.IconPNG)); err != nil {
				t.Fatalf("invalid IconPNG for %s: %v", item.Name, err)
			}
			iconCount++
		}
		if item.BundleID != "" {
			out[strings.ToLower(item.BundleID)] = item
		}
		if item.Name != "" {
			out["name:"+strings.ToLower(item.Name)] = item
		}
	}
	if len(apps) > 0 && iconCount == 0 {
		t.Fatalf("expected real macOS app icons from remotehost.Apps, got 0/%d", len(apps))
	}
	if _, forbidden := out["app.kong.server"]; forbidden {
		t.Fatalf("protected Kong Server helper must stay excluded from remotehost.Apps")
	}
	if _, hasFinder := out["com.apple.finder"]; !hasFinder {
		t.Fatalf("expected Finder (com.apple.finder) to be listed in remotehost.Apps (Snug AppService.extras)")
	}
	if _, err := os.Stat("/Applications/Kong.app"); err == nil {
		kongApp, ok := out["app.kong"]
		if !ok {
			t.Fatalf("expected /Applications/Kong.app (app.kong) to be listed in remotehost.Apps, got keys count=%d", len(out))
		}
		if len(kongApp.IconPNG) == 0 {
			t.Fatalf("expected Kong.app to include a real IconPNG")
		}
		t.Logf("Kong.app exposed in remotehost.Apps: name=%q running=%v iconBytes=%d", kongApp.Name, kongApp.Running, len(kongApp.IconPNG))
	}
	return out
}

func testHostAppWithRealIcon(realApps map[string]kongproto.RemoteHostApp, fallback kongproto.RemoteHostApp) kongproto.RemoteHostApp {
	if hit, ok := realApps[strings.ToLower(fallback.BundleID)]; ok && len(hit.IconPNG) > 0 {
		fallback.IconPNG = hit.IconPNG
		if fallback.SearchKey == "" {
			fallback.SearchKey = hit.SearchKey
		}
		return fallback
	}
	if hit, ok := realApps["name:"+strings.ToLower(fallback.Name)]; ok && len(hit.IconPNG) > 0 {
		fallback.IconPNG = hit.IconPNG
		if fallback.SearchKey == "" {
			fallback.SearchKey = hit.SearchKey
		}
	}
	return fallback
}

func TestRemoteDesktopViewModeDefaultsByDeviceClass(t *testing.T) {
	realApps := loadRealMacAppsForTest(t)

	t.Run("PC stays Desktop-only without Snug App Mode switcher", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := true
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.label = "studio-mac"
		st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true, Name: "Main"}}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 10, PID: 101, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh", Width: 900, Height: 600, IsOnScreen: true},
		}

		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopWindowView(c)
		}, 1200, 760)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop || a.remoteDesktopIsAppMode(st) {
			t.Fatalf("PC viewMode = %q isApp=%v, want desktop-only", st.appLib.viewMode, a.remoteDesktopIsAppMode(st))
		}
		if tt.HasText(a.msg().RemoteDesktopViewModeApp()) {
			t.Fatalf("PC toolbar must NOT show Apps mode switcher; texts=%v", tt.Texts())
		}

		// Attempting to switch to App Mode on PC must stay Desktop-only.
		a.remoteDesktopSetViewMode(rdViewModeApp)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome {
			t.Fatalf("PC must stay in desktop mode even after SetViewMode(app); mode=%q home=%v", st.appLib.viewMode, st.appLib.appModeHome)
		}

		// Resizing a PC window narrow must NOT swap to mobile or App mode.
		tt.SetSize(520, 620)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop {
			t.Fatalf("narrow PC resize changed viewMode to %q, want %q", st.appLib.viewMode, rdViewModeDesktop)
		}
	})

	t.Run("iPad defaults to Desktop mode and supports manual switch to 2-column Kong-themed App mode", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := false
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.label = "studio-mac"
		st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true, Name: "Main"}}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 10, PID: 101, AppName: "Safari", BundleID: "com.apple.Safari", Title: "GitHub — zephyr4123/snug", Width: 1400, Height: 900, IsOnScreen: true},
			{ID: 11, PID: 102, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh — kong", Width: 960, Height: 640, IsOnScreen: true},
		}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 101}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 102}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "beiwanglu bwl", Running: false}),
		}

		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(true, kit.Colors(true)))
		}, 1024, 768)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop {
			t.Fatalf("iPad default viewMode = %q, want %q", st.appLib.viewMode, rdViewModeDesktop)
		}

		// Manual switch to App mode on iPad renders 2-column sidebar + detail card with real macOS icons.
		a.remoteDesktopSetViewMode(rdViewModeApp)
		activeWin := st.windows[0]
		st.appLib.activeAppWindow = &activeWin
		tt.Frame()
		if st.appLib.viewMode != rdViewModeApp || !st.appLib.appModeHome {
			t.Fatalf("expected manual switch to App mode with home visible, got mode=%q home=%v", st.appLib.viewMode, st.appLib.appModeHome)
		}
		if !tt.HasText("Safari") || !tt.HasText(a.msg().RemoteDesktopAppOnScreenTag()) || !tt.HasText(a.msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected 2-column detail card with On Screen + PlacedControls; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-ipad-snug-library")
	})

	t.Run("Phone defaults to Kong-themed Snug App mode with real macOS icons, sections, Pinyin search, 2-tap confirm, 4-col SpringBoard, and Home Bar", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := false
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.leaseID = "lease-1"
		st.label = "117-mac"
		st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true, Name: "Main"}}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 11, PID: 202, AppName: "Safari", BundleID: "com.apple.Safari", Title: "GitHub — zephyr4123/snug", Width: 1200, Height: 800, IsOnScreen: true},
			{ID: 12, PID: 203, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "claude — kong", Width: 1000, Height: 700, IsOnScreen: true},
			{ID: 13, PID: 204, AppName: "备忘录", BundleID: "com.apple.Notes", Title: "项目清单", Width: 880, Height: 620, IsOnScreen: true},
		}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 202}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 203}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "beiwanglu bwl", Running: true, PID: 204}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Finder", BundleID: "com.apple.finder", Running: true, PID: 205}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Calendar", BundleID: "com.apple.iCal", Running: false}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Mail", BundleID: "com.apple.mail", Running: false}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "Preview", BundleID: "com.apple.Preview", Running: false}),
			testHostAppWithRealIcon(realApps, kongproto.RemoteHostApp{Name: "System Settings", BundleID: "com.apple.systempreferences", Running: false}),
		}

		darkMode := true
		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(darkMode, kit.Colors(darkMode)))
		}, 390, 844)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeApp || !st.appLib.appModeHome || st.cursorClip.trackpadMode {
			t.Fatalf("Phone App mode init mismatch: mode=%q home=%v trackpad=%v", st.appLib.viewMode, st.appLib.appModeHome, st.cursorClip.trackpadMode)
		}

		// Focus Safari -> enters focused app stage with bottom Home Bar (no floating thumb capsule).
		tt.Click("GitHub — zephyr4123/snug")
		tt.Frame()
		if st.appLib.appModeHome || st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 11 {
			t.Fatalf("clicking window should place Safari and hide App Library; home=%v active=%+v", st.appLib.appModeHome, st.appLib.activeAppWindow)
		}
		if tt.HasText(a.msg().RemoteDesktopRightClick()) {
			t.Fatalf("Snug App Mode must hide desktop floating thumb capsule; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-homebar")

		// Tap bottom Home Bar -> returns to App Library with Current App / Other Apps sections & PlacedControls.
		tt.Click("Safari")
		tt.Frame()
		if !st.appLib.appModeHome {
			t.Fatalf("tapping Home Bar should return to App Library")
		}
		if !tt.HasText(a.msg().RemoteDesktopAppSectionCurrent()) || !tt.HasText(a.msg().RemoteDesktopAppSectionOther()) {
			t.Fatalf("expected Current App and Other Apps sections; texts=%v", tt.Texts())
		}
		if !tt.HasText(a.msg().RemoteDesktopAppOnScreenTag()) || !tt.HasText(a.msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected On Screen badge and Put Back control; texts=%v", tt.Texts())
		}
		if runtime.GOOS == "darwin" && len(realApps) > 0 && len(st.appLib.appIconCache) == 0 {
			t.Fatalf("expected real macOS icons to be decoded into appIconCache")
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-running")

		// Also verify Light theme ("Starlight Mist") renders with matching warm coral palette.
		darkMode = false
		tt.Frame()
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-running-light")
		darkMode = true
		tt.Frame()

		// Test 2-tap inline Quit confirmation (first tap shows confirm bar, never quits immediately).
		tt.Click(a.msg().RemoteDesktopAppQuit())
		tt.Frame()
		if !tt.HasText(a.msg().RemoteDesktopAppConfirmQuitTitle()) || !tt.HasText(a.msg().RemoteDesktopAppConfirmCancel()) {
			t.Fatalf("expected 2-tap inline Quit confirmation; texts=%v", tt.Texts())
		}
		// Cancel dismisses confirmation cleanly.
		tt.Click(a.msg().RemoteDesktopAppConfirmCancel())
		tt.Frame()
		if tt.HasText(a.msg().RemoteDesktopAppConfirmQuitTitle()) {
			t.Fatalf("Cancel should dismiss Quit confirmation")
		}

		// Test Pinyin initials search ("bwl" -> matches "备忘录").
		st.appLib.appSearch = "bwl"
		tt.Frame()
		if !tt.HasText("备忘录") || tt.HasText("Terminal") {
			t.Fatalf("pinyin search 'bwl' should match 备忘录 and filter out Terminal; texts=%v", tt.Texts())
		}
		st.appLib.appSearch = ""
		tt.Frame()

		// Switch to All Apps tab -> 4-column iOS SpringBoard icon grid with real macOS icons.
		if err := tt.Click(a.msg().RemoteDesktopAppTabAll()); err != nil {
			t.Fatalf("click All Apps tab: %v", err)
		}
		tt.Frame()
		if !tt.HasText("Safari") || !tt.HasText("Calendar") || !tt.HasText("Mail") {
			t.Fatalf("expected 4-column All Apps SpringBoard grid; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-allapps")

		// Manual switch back to Desktop mode via header Desktop button.
		tt.Click(a.msg().RemoteDesktopViewModeDesktop())
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome {
			t.Fatalf("expected manual switch to Desktop mode, got mode=%q home=%v", st.appLib.viewMode, st.appLib.appModeHome)
		}
	})
}

func TestRemoteDesktopSnugAlignment(t *testing.T) {
	t.Run("MRU order, order lock (keepingOrder), zero-window running apps, and optimistic forget", func(t *testing.T) {
		st := &remoteDesktopState{
			windows: []kongproto.RemoteHostWindow{
				{ID: 30, PID: 3, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh", Width: 900, Height: 600, IsOnScreen: true},
				{ID: 10, PID: 1, AppName: "Kong", BundleID: "app.kong", Title: "Kong Workspace", Width: 1200, Height: 800, IsOnScreen: true},
				{ID: 20, PID: 2, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Snug", Width: 1100, Height: 750, IsOnScreen: true},
				{ID: 11, PID: 1, AppName: "Kong", BundleID: "app.kong", Title: "Kong Settings", Width: 800, Height: 600, IsOnScreen: true},
			},
			appLib: rdAppLibraryState{
				appModeHome: true,
				remoteApps: []kongproto.RemoteHostApp{
					{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 3},
					{Name: "Kong", BundleID: "app.kong", Running: true, PID: 1},
					{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 2},
					{Name: "Notes", BundleID: "com.apple.Notes", Running: true, PID: 4}, // running with 0 windows
				},
			},
		}

		// Initial open preserves host MRU order (Terminal -> Kong -> Safari), followed by 0-window running app (Notes).
		rdUpdateAppOrderLock(st, true)
		groups := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, "", st.appLib.appShownOrder, st.appLib.appShownWinOrder, st.appLib.appOrderLocked)
		if len(groups) != 4 {
			t.Fatalf("expected 4 running groups (incl. Kong and 0-window Notes), got %d", len(groups))
		}
		gotKeys := []string{groups[0].key, groups[1].key, groups[2].key, groups[3].key}
		wantKeys := []string{"com.apple.terminal", "app.kong", "com.apple.safari", "com.apple.notes"}
		for i := range wantKeys {
			if gotKeys[i] != wantKeys[i] {
				t.Fatalf("MRU order mismatch at %d: got %v, want %v", i, gotKeys, wantKeys)
			}
		}
		if len(groups[1].windows) != 2 || groups[1].windows[0].ID != 10 || groups[1].windows[1].ID != 11 {
			t.Fatalf("Kong window order mismatch: %+v", groups[1].windows)
		}

		// Subsequent live refresh with reordered windows + one closed + one newly opened app:
		// existing items keep their exact locked visual positions, closed disappears, new appends.
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 20, PID: 2, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Snug Updated", Width: 1100, Height: 750, IsOnScreen: true},
			{ID: 11, PID: 1, AppName: "Kong", BundleID: "app.kong", Title: "Kong Settings", Width: 800, Height: 600, IsOnScreen: true},
			{ID: 10, PID: 1, AppName: "Kong", BundleID: "app.kong", Title: "Kong Workspace", Width: 1200, Height: 800, IsOnScreen: true},
			{ID: 40, PID: 5, AppName: "Finder", BundleID: "com.apple.finder", Title: "Downloads", Width: 900, Height: 600, IsOnScreen: true},
		}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 2},
			{Name: "Kong", BundleID: "app.kong", Running: true, PID: 1},
			{Name: "Notes", BundleID: "com.apple.Notes", Running: true, PID: 4},
			{Name: "Finder", BundleID: "com.apple.finder", Running: true, PID: 5},
		}
		rdUpdateAppOrderLock(st, false)
		locked := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, "", st.appLib.appShownOrder, st.appLib.appShownWinOrder, st.appLib.appOrderLocked)
		wantLocked := []string{"app.kong", "com.apple.safari", "com.apple.notes", "com.apple.finder"}
		if len(locked) != len(wantLocked) {
			t.Fatalf("locked count = %d, want %d", len(locked), len(wantLocked))
		}
		for i := range wantLocked {
			if locked[i].key != wantLocked[i] {
				t.Fatalf("keepingOrder mismatch at %d: got %q, want %q", i, locked[i].key, wantLocked[i])
			}
		}
		// Kong windows also stay locked [10, 11] even though host sent [11, 10].
		if locked[0].windows[0].ID != 10 || locked[0].windows[1].ID != 11 {
			t.Fatalf("window keepingOrder mismatch: got [%d, %d], want [10, 11]", locked[0].windows[0].ID, locked[0].windows[1].ID)
		}

		// Optimistic forget bumps appForgetGen and removes closed window / quit app immediately.
		gen0 := st.appLib.appForgetGen
		remoteDesktopForgetWindow(st, 10)
		if st.appLib.appForgetGen <= gen0 {
			t.Fatalf("expected appForgetGen to increment on window forget")
		}
		for _, w := range st.windows {
			if w.ID == 10 {
				t.Fatalf("expected window 10 to be forgotten immediately")
			}
		}
		remoteDesktopForgetApp(st, 2)
		for _, w := range st.windows {
			if w.PID == 2 {
				t.Fatalf("expected Safari windows to be forgotten immediately on quit")
			}
		}
	})

	t.Run("Finder cannot be quit while Kong.app remains controllable", func(t *testing.T) {
		if rdCanQuitApp("com.apple.finder") || rdCanQuitApp("COM.APPLE.FINDER") {
			t.Fatalf("Finder must not be quittable (Snug AppList.canQuit)")
		}
		if !rdCanQuitApp("app.kong") || !rdCanQuitApp("com.apple.Safari") {
			t.Fatalf("Kong.app and Safari must remain quittable")
		}
	})

	t.Run("Search scoring ranks prefix matches before substring matches and strips spaces", func(t *testing.T) {
		apps := []kongproto.RemoteHostApp{
			{Name: "Visual Studio Code", BundleID: "com.microsoft.VSCode", SearchKey: "visual studio code vscode"},
			{Name: "Xcode", BundleID: "com.apple.dt.Xcode", SearchKey: "xcode"},
			{Name: "CodeRunner", BundleID: "com.krill.CodeRunner", SearchKey: "coderunner"},
			{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "备忘录 notes beiwanglu bwl"},
		}
		got := rdFilterAllApps(apps, "code")
		if len(got) < 3 {
			t.Fatalf("expected at least 3 matches for 'code', got %d", len(got))
		}
		// CodeRunner (prefix) and Visual Studio Code (token prefix "code") rank ahead of Xcode (substring).
		if got[len(got)-1].Name != "Xcode" {
			t.Fatalf("expected substring-only match Xcode to rank last, got order: %v", []string{got[0].Name, got[1].Name, got[2].Name})
		}
		pinyin := rdFilterAllApps(apps, "bei wang")
		if len(pinyin) != 1 || pinyin[0].Name != "备忘录" {
			t.Fatalf("expected whitespace-stripped pinyin query 'bei wang' to match 备忘录, got %+v", pinyin)
		}
	})

	t.Run("ScreenFit stepped width handles both min-width and min-height overflow", func(t *testing.T) {
		if w := rdScreenFitWidth(540, 950, 540, 950, 540); w != 540 {
			t.Fatalf("fitting window changed width: got %d, want 540", w)
		}
		// App enforces 668pt minimum width on a 540pt screen -> steps cleanly to 670pt.
		if w := rdScreenFitWidth(668, 950, 540, 950, 540); w != 670 {
			t.Fatalf("min-width step mismatch: got %d, want 670", w)
		}
		// App enforces 1050pt minimum height on a 540x950 screen -> steps width proportionally to 600pt.
		if w := rdScreenFitWidth(540, 1050, 540, 950, 540); w != 600 {
			t.Fatalf("min-height step mismatch: got %d, want 600", w)
		}
	})

	t.Run("Minimized badge, quitting/force-quit, closing, busy overlay, and dual Apps+Windows search", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := false
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = true
		st.appLib.appTab = "running"
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 101, PID: 11, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Release Notes", Width: 1100, Height: 700, Minimized: true},
			{ID: 102, PID: 12, AppName: "Notes", BundleID: "com.apple.Notes", Title: "Project Roadmap", Width: 900, Height: 600, IsOnScreen: true},
		}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 11},
			{Name: "Notes", BundleID: "com.apple.Notes", Running: true, PID: 12},
		}
		st.appStage.appQuittingPIDs = map[int]time.Time{11: time.Now().Add(-10 * time.Second)}
		st.appStage.appClosingWinIDs = map[uint32]time.Time{102: time.Now()}

		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(true, kit.Colors(true)))
		}, 390, 844)
		tt.Frame()

		if !tt.HasText(a.msg().RemoteDesktopAppMinimizedTag()) {
			t.Fatalf("expected Minimized tag for minimized window; texts=%v", tt.Texts())
		}
		if !tt.HasText(a.msg().RemoteDesktopAppQuitting()) || !tt.HasText(a.msg().RemoteDesktopAppForceQuit()) {
			t.Fatalf("expected Quitting and Force Quit controls after 8s; texts=%v", tt.Texts())
		}
		if !tt.HasText(a.msg().RemoteDesktopAppClosing()) {
			t.Fatalf("expected Closing indicator on closing window; texts=%v", tt.Texts())
		}

		// Busy overlay while launching an app.
		st.appStage.appBusyLabel = "Xcode"
		tt.Frame()
		if !tt.HasText("Xcode") || !tt.HasText(a.msg().RemoteDesktopAppOpening()) {
			t.Fatalf("expected Busy overlay while opening Xcode; texts=%v", tt.Texts())
		}
		st.appStage.appBusyLabel = ""

		// Dual Apps + Windows search in All Apps tab.
		st.appLib.appTab = "all"
		st.appLib.appSearch = "note"
		tt.Frame()
		if !tt.HasText(a.msg().RemoteDesktopAppSectionApps()) || !tt.HasText(a.msg().RemoteDesktopAppSectionWindows()) || !tt.HasText("Release Notes") {
			t.Fatalf("expected dual Apps + Windows search results for 'note'; texts=%v", tt.Texts())
		}
	})

	t.Run("Snug ScreenFit mobile virtual display sizing guarantees 2x HiDPI thresholds for phones and tablets", func(t *testing.T) {
		// iPhone 15/16/17 Pro portrait unobstructed area (393 x 710) -> >=540w, >=800h, even, HiDPI safe.
		pw, ph := rdAppModeVirtualSize(393, 710, true)
		if pw < 540 || ph < 800 || pw%2 != 0 || ph%2 != 0 {
			t.Fatalf("portrait phone virtual size = %dx%d, want even >=540x800", pw, ph)
		}
		// Short 16:9 portrait phone (375 x 540) -> steps up width so height >= 800.
		sw, sh := rdAppModeVirtualSize(375, 540, true)
		if sw < 540 || sh < 800 || sw%2 != 0 || sh%2 != 0 {
			t.Fatalf("short portrait phone virtual size = %dx%d, want even >=540x800", sw, sh)
		}
		// Landscape phone (852 x 340) -> long >= 800, short >= 526 (above macOS 525pt HiDPI floor).
		lw, lh := rdAppModeVirtualSize(852, 340, true)
		if lw < 800 || lh < 526 || lw%2 != 0 || lh%2 != 0 {
			t.Fatalf("landscape phone virtual size = %dx%d, want even >=800x526", lw, lh)
		}
		// iPad 11" landscape (1194 x 760) -> scaled by 1.24 for comfortable touch text (~964x614).
		tw, th := rdAppModeVirtualSize(1194, 760, false)
		if tw < 900 || tw > 1050 || th < 560 || tw%2 != 0 || th%2 != 0 {
			t.Fatalf("tablet landscape virtual size = %dx%d, want ~964x614 even", tw, th)
		}
		// Desktop virtual display helper never rounds short side below 526 (which would break 2x HiDPI).
		dw, dh := remoteDesktopVirtualDisplayLogicalSize(393, 780)
		if dw < 526 || dh < 800 || dw%2 != 0 || dh%2 != 0 {
			t.Fatalf("desktop virtual display portrait size = %dx%d, want even >=526x800", dw, dh)
		}
	})

	t.Run("Zoom controls appear only for ZoomBook apps, NoticeBanner supports quit_stalled, and BusyView shows window subtitle", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := false
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = true
		st.appLib.appTab = "running"
		safari := kongproto.RemoteHostWindow{ID: 201, PID: 21, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Docs", Width: 1100, Height: 700, IsOnScreen: true}
		term := kongproto.RemoteHostWindow{ID: 202, PID: 22, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh", Width: 900, Height: 600, IsOnScreen: true}
		st.windows = []kongproto.RemoteHostWindow{safari, term}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 21},
			{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 22},
		}

		// Non-zoomable app (Safari) must show Put Back without A− / A+.
		st.appLib.activeAppWindow = &safari
		st.appStage.activeAppZoomable = false
		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(true, kit.Colors(true)))
		}, 390, 844)
		tt.Frame()
		if !tt.HasText(a.msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected Put Back for placed Safari; texts=%v", tt.Texts())
		}
		if tt.HasText("A+") || tt.HasText("A−") {
			t.Fatalf("non-zoomable app Safari must not render A-/A+ zoom buttons; texts=%v", tt.Texts())
		}

		// Zoomable app (Terminal) shows A−, zoom level (+2), A+, and Put Back.
		st.appLib.activeAppWindow = &term
		st.appStage.activeAppZoomable = true
		st.appStage.activeAppZoom = 2
		tt.Frame()
		if !tt.HasText("A+") || !tt.HasText("A−") || !tt.HasText("Text +2") {
			t.Fatalf("expected A-, Text +2, A+ for placed Terminal; texts=%v", tt.Texts())
		}

		// NoticeBanner with quit_stalled shows headline, detail, Later, and Force Quit.
		remoteDesktopSetAppNotice(st, "quit_stalled", "Safari hasn't quit yet", a.msg().RemoteDesktopAppNoticeQuitStalledDetail(), 21, "Safari")
		tt.Frame()
		if !tt.HasText("Safari hasn't quit yet") || !tt.HasText(a.msg().RemoteDesktopAppLater()) || !tt.HasText(a.msg().RemoteDesktopAppForceQuit()) {
			t.Fatalf("expected quit_stalled NoticeBanner with Later + Force Quit; texts=%v", tt.Texts())
		}
		remoteDesktopClearAppNotice(st)

		// BusyView shows app name, window subtitle, and custom Adjusting screen status.
		remoteDesktopSetAppBusy(st, "Terminal", "zsh", a.msg().RemoteDesktopAppAdjustingScreen(), "com.apple.terminal")
		tt.Frame()
		if !tt.HasText("Terminal") || !tt.HasText("zsh") || !tt.HasText(a.msg().RemoteDesktopAppAdjustingScreen()) {
			t.Fatalf("expected BusyView with app name, window subtitle, and Adjusting screen status; texts=%v", tt.Texts())
		}
		remoteDesktopClearAppBusy(st)
	})

	t.Run("Host native SetStateDir initializes isolated workspace ledger cleanly", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			return
		}
		svc, err := remotehost.New()
		if err != nil {
			t.Skipf("remotehost.New unavailable: %v", err)
		}
		defer func() { _ = svc.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.SetStateDir(ctx, t.TempDir()); err != nil {
			t.Fatalf("SetStateDir failed: %v", err)
		}
		wins, err := svc.Windows(ctx)
		if err != nil {
			if errors.Is(err, remotehost.ErrPermissionDenied) {
				t.Logf("skipping window-list check without screen recording TCC: %v", err)
			} else {
				t.Fatalf("Windows after SetStateDir failed: %v", err)
			}
		} else {
			// Verify Snug regular-app-only window filtering: no macOS system daemons,
			// Notification Center widgets, WindowManager wallpapers, or input switchers.
			for _, w := range wins {
				if rdIsSystemDaemonWindow(kongproto.RemoteHostWindow(w)) {
					t.Fatalf("remotehost.Windows leaked non-app system daemon window: %+v", w)
				}
			}
		}
		// Verify global set_default_zoom action succeeds cleanly on the native host.
		if err := svc.WindowAction(ctx, 0, 0, "set_default_zoom:3"); err != nil {
			t.Fatalf("set_default_zoom:3 failed: %v", err)
		}
		if err := svc.WindowAction(ctx, 0, 0, "set_default_zoom:2"); err != nil {
			t.Fatalf("set_default_zoom:2 restore failed: %v", err)
		}
	})

	t.Run("Non-regular system daemons, widgets, and menu-bar accessory apps are excluded from Running list and search", func(t *testing.T) {
		apps := []kongproto.RemoteHostApp{
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 101},
			{Name: "Kong", BundleID: "app.kong", Running: true, PID: 102},
		}
		wins := []kongproto.RemoteHostWindow{
			{ID: 1, PID: 101, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Snug", Width: 1200, Height: 800, IsOnScreen: true},
			{ID: 2, PID: 201, AppName: "Notification Center", BundleID: "com.apple.notificationcenterui", Title: "Month", Width: 180, Height: 180, IsOnScreen: true},
			{ID: 3, PID: 202, AppName: "Tinycast Beta", BundleID: "com.tinycast.beta", Title: "Tinycast Beta", Width: 500, Height: 500, IsOnScreen: true},
			{ID: 4, PID: 203, AppName: "TextInputSwitcher", BundleID: "com.apple.TextInputSwitcher", Title: "Keyboard Input", Width: 247, Height: 280, IsOnScreen: true},
			{ID: 5, PID: 204, AppName: "WindowManager", BundleID: "com.apple.WindowManager", Title: "Wallpaper", Width: 1920, Height: 1080, IsOnScreen: true},
			{ID: 6, PID: 102, AppName: "Kong", BundleID: "app.kong", Title: "Kong", Width: 1200, Height: 800, IsOnScreen: true},
		}
		groups := rdGroupRunningWindowsOrdered(wins, apps, "", nil, nil, false)
		if len(groups) != 2 {
			t.Fatalf("expected only Safari and Kong in Running list, got %d groups: %+v", len(groups), groups)
		}
		if groups[0].key != "com.apple.safari" || groups[1].key != "app.kong" {
			t.Fatalf("unexpected Running groups: [%q, %q]", groups[0].key, groups[1].key)
		}
		// Search must also exclude leaked daemons / non-running accessory windows.
		if res := rdSearchAppsAndWindows("wallpaper", apps, wins); len(res.Apps) != 0 || len(res.Windows) != 0 {
			t.Fatalf("expected WindowManager Wallpaper to be excluded from search, got %+v", res)
		}
		if res := rdSearchAppsAndWindows("tinycast", apps, wins); len(res.Apps) != 0 || len(res.Windows) != 0 {
			t.Fatalf("expected non-regular accessory Tinycast Beta to be excluded from search, got %+v", res)
		}
	})

	t.Run("Snug CropGeometry handles all 8 corners/edges, clamping, minSide, and lossless PNG crop", func(t *testing.T) {
		area := rdCropRect{X: 20, Y: 60, W: 350, H: 600}
		shown := rdCropFittedRect(1080, 1920, area)
		if shown.W <= 0 || shown.H <= 0 || shown.X < area.X-0.5 || shown.Y < area.Y-0.5 {
			t.Fatalf("unexpected fitted rect: %+v", shown)
		}
		sel := rdCropViewRect(rdCropRect{X: 0.1, Y: 0.2, W: 0.8, H: 0.6}, shown)
		if h := rdCropHitHandle(sel.X, sel.Y, sel, 20); h != rdCropHandleTopLeft {
			t.Fatalf("top-left handle = %v, want TopLeft", h)
		}
		if h := rdCropHitHandle(sel.X+sel.W, sel.Y+sel.H, sel, 20); h != rdCropHandleBottomRight {
			t.Fatalf("bottom-right handle = %v, want BottomRight", h)
		}
		if h := rdCropHitHandle(sel.X+sel.W*0.5, sel.Y, sel, 20); h != rdCropHandleTop {
			t.Fatalf("top edge handle = %v, want Top", h)
		}
		if h := rdCropHitHandle(sel.X+sel.W*0.5, sel.Y+sel.H*0.5, sel, 20); h != rdCropHandleNone {
			t.Fatalf("center should not hit handle, got %v", h)
		}
		// Resizing beyond bounds clamps inside shown and respects minSide=44.
		shrunk := rdCropResize(sel, rdCropHandleTopLeft, 999, 999, shown, 44)
		if shrunk.W < 43.9 || shrunk.H < 43.9 {
			t.Fatalf("minSide violated: %+v", shrunk)
		}
		expanded := rdCropResize(sel, rdCropHandleBottomRight, 999, 999, shown, 44)
		if expanded.X+expanded.W > shown.X+shown.W+0.5 || expanded.Y+expanded.H > shown.Y+shown.H+0.5 {
			t.Fatalf("bounds clamping violated: %+v vs shown %+v", expanded, shown)
		}
		// Lossless PNG crop produces exact sub-rectangle pixel dimensions.
		src := image.NewRGBA(image.Rect(0, 0, 200, 100))
		for y := 0; y < 100; y++ {
			for x := 0; x < 200; x++ {
				src.Set(x, y, color.RGBA{R: 30, G: 120, B: 220, A: 255})
			}
		}
		raw, err := rdCropPNG(src, rdCropRect{X: 0.25, Y: 0.2, W: 0.5, H: 0.5})
		if err != nil {
			t.Fatalf("rdCropPNG failed: %v", err)
		}
		dec, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("cropped PNG decode failed: %v", err)
		}
		if dec.Bounds().Dx() != 100 || dec.Bounds().Dy() != 50 {
			t.Fatalf("cropped PNG size = %dx%d, want 100x50", dec.Bounds().Dx(), dec.Bounds().Dy())
		}
	})

	t.Run("Active window first, A-Z Pinyin grouping, and unified search including non-installed running apps", func(t *testing.T) {
		grp := rdRunningAppGroup{
			key: "com.apple.safari",
			windows: []kongproto.RemoteHostWindow{
				{ID: 1, Title: "First"},
				{ID: 2, Title: "Active Placed"},
				{ID: 3, Title: "Third"},
			},
		}
		reordered := rdOrderGroupActiveWindowFirst(grp, 2)
		if reordered.windows[0].ID != 2 || reordered.windows[1].ID != 1 || reordered.windows[2].ID != 3 {
			t.Fatalf("expected active window 2 first, got [%d, %d, %d]", reordered.windows[0].ID, reordered.windows[1].ID, reordered.windows[2].ID)
		}

		apps := []kongproto.RemoteHostApp{
			{Name: "1Password", BundleID: "com.1password", SearchKey: "1password"},
			{Name: "终端", BundleID: "com.apple.Terminal", SearchKey: "zhongduan 终端 terminal z d"},
			{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "beiwanglu 备忘录 notes bwl"},
			{Name: "Safari", BundleID: "com.apple.Safari", SearchKey: "safari"},
		}
		grouped := rdGroupAppsByLetter(apps)
		if len(grouped) != 4 {
			t.Fatalf("expected 4 letter groups (B, S, Z, #), got %d", len(grouped))
		}
		gotLetters := []string{grouped[0].Letter, grouped[1].Letter, grouped[2].Letter, grouped[3].Letter}
		wantLetters := []string{"B", "S", "Z", "#"}
		for i := range wantLetters {
			if gotLetters[i] != wantLetters[i] {
				t.Fatalf("A-Z group order mismatch: got %v, want %v", gotLetters, wantLetters)
			}
		}

		// Unified search finds a running dev build not present in installed apps + matching window titles.
		wins := []kongproto.RemoteHostWindow{
			{ID: 99, PID: 999, AppName: "MyDevBuild", BundleID: "dev.local.tool", Title: "Inspector Window", Width: 900, Height: 600, IsOnScreen: true},
		}
		res := rdSearchAppsAndWindows("mydev", apps, wins)
		if len(res.Apps) != 1 || res.Apps[0].Name != "MyDevBuild" {
			t.Fatalf("expected unified search to include non-installed running app MyDevBuild, got %+v", res.Apps)
		}
		resWin := rdSearchAppsAndWindows("inspector", apps, wins)
		if len(resWin.Windows) != 1 || resWin.Windows[0].ID != 99 {
			t.Fatalf("expected unified search to find window title 'Inspector Window', got %+v", resWin.Windows)
		}
	})

	t.Run("Screenshot thumbnail -> CropView -> Done, Landscape All Apps selection, Default Text Size, and Auto-scroll on Notice", func(t *testing.T) {
		a := newRemoteHostUITestApp(t)
		desktop := false
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.leaseID = "lease-1"
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false
		st.appLib.appModeUsed = true
		st.appLib.appsLoaded = true
		win := kongproto.RemoteHostWindow{ID: 301, PID: 31, AppName: "VS Code", BundleID: "com.microsoft.VSCode", Title: "main.go", Width: 900, Height: 600, IsOnScreen: true}
		st.appLib.activeAppWindow = &win
		st.windows = []kongproto.RemoteHostWindow{win}
		st.appLib.remoteApps = []kongproto.RemoteHostApp{
			{Name: "VS Code", BundleID: "com.microsoft.VSCode", Running: true, PID: 31, SearchKey: "vscode"},
			{Name: "Safari", BundleID: "com.apple.Safari", Running: false, SearchKey: "safari"},
		}
		// Seed a captured Retina PNG to verify floating thumbnail -> CropView -> Done flow.
		img := image.NewRGBA(image.Rect(0, 0, 120, 180))
		st.appShot.appShotImg = img
		st.appShot.appShotBmp = ui.NewBitmap(img)
		st.appShot.appShotW, st.appShot.appShotH = 120, 180
		st.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}

		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(true, kit.Colors(true)))
		}, 390, 844)
		tt.Frame()
		if !tt.HasText(a.msg().RemoteDesktopAppSnapshotTapToCrop()) {
			t.Fatalf("expected floating screenshot thumbnail ('Tap to crop'); texts=%v", tt.Texts())
		}
		// Tap thumbnail -> opens full-screen CropView with Done & Cancel.
		tt.Click(a.msg().RemoteDesktopAppSnapshotTapToCrop())
		tt.Frame()
		if !st.appShot.appShotCropping || !tt.HasText(a.msg().RemoteDesktopAppSnapshotCropDone()) {
			t.Fatalf("expected full-screen CropView on thumbnail tap; cropping=%v texts=%v", st.appShot.appShotCropping, tt.Texts())
		}
		// Tap Done -> finishes crop and displays Selection copied pill.
		tt.Click(a.msg().RemoteDesktopAppSnapshotCropDone())
		tt.Frame()
		if st.appShot.appShotCropping || !tt.HasText(a.msg().RemoteDesktopAppSnapshotCropped()) {
			t.Fatalf("expected CropView Done to show Selection copied pill; cropping=%v texts=%v", st.appShot.appShotCropping, tt.Texts())
		}

		// NoticeBanner auto-scrolls App Library scroll views back to top.
		st.appStage.appRunningScroll.Y = 240
		remoteDesktopSetAppNotice(st, "zoom_left_behind", "VS Code window closed", "Reset with ⌘-", 0, "VS Code")
		if st.appStage.appRunningScroll.Y != 0 {
			t.Fatalf("expected NoticeBanner to auto-scroll appRunningScroll.Y to 0, got %v", st.appStage.appRunningScroll.Y)
		}

		// Mobile Control Sheet renders Default App Text Size selector in App Mode.
		st.menusA.mobileSheetOpen = true
		tt.Frame()
		if !tt.HasText(a.msg().RemoteDesktopAppDefaultTextSize()) {
			t.Fatalf("expected Default App Text Size control in Mobile Control Sheet; texts=%v", tt.Texts())
		}
		st.menusA.mobileSheetOpen = false

		// Landscape 2-column All Apps: tapping a running app selects it in the right detail pane.
		st.appLib.appModeHome = true
		st.appLib.appTab = "all"
		st.appLib.appSelectedKey = ""
		tt.SetSize(1024, 768)
		tt.Frame()
		tt.Click("VS Code")
		tt.Frame()
		if st.appLib.appSelectedKey != "com.microsoft.vscode" {
			t.Fatalf("expected tapping running app in landscape All Apps to select it, got %q", st.appLib.appSelectedKey)
		}
	})

	t.Run("Desktop Mode WindowSpot classification, Bring/Put Back controls, and Home Bar swipe-up", func(t *testing.T) {
		displays := []kongproto.RemoteHostDisplay{
			{ID: 1, Name: "Built-in", X: 0, Y: 0, Width: 1440, Height: 900, IsMain: true},
			{ID: 2, Name: "Studio Display", X: 1440, Y: 0, Width: 2560, Height: 1440},
		}
		// On current display
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: true}, displays, 1); spot != rdSpotOnThisDisplay {
			t.Fatalf("expected rdSpotOnThisDisplay, got %v", spot)
		}
		// On another display
		if spot, name := rdWindowSpot(kongproto.RemoteHostWindow{X: 1600, Y: 100, Width: 900, Height: 700, IsOnScreen: true}, displays, 1); spot != rdSpotOtherDisplay || name != "Studio Display" {
			t.Fatalf("expected rdSpotOtherDisplay on Studio Display, got %v %q", spot, name)
		}
		// Full screen space on display 1 (off-screen, exact display bounds)
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 0, Y: 0, Width: 1440, Height: 900, IsOnScreen: false}, displays, 1); spot != rdSpotFullScreen {
			t.Fatalf("expected rdSpotFullScreen, got %v", spot)
		}
		// Minimized or hidden on another Space
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: false}, displays, 1); spot != rdSpotHidden {
			t.Fatalf("expected rdSpotHidden for off-screen non-fullscreen window, got %v", spot)
		}
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: true, Minimized: true}, displays, 1); spot != rdSpotHidden {
			t.Fatalf("expected rdSpotHidden for minimized window, got %v", spot)
		}

		// Desktop target menu renders WindowSpot subtitle and Bring here -> Put Back toggle.
		a := newRemoteHostUITestApp(t)
		desktop := true
		a.compactNavB.platformDesktopOverride = &desktop
		st := a.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.leaseID = "lease-1"
		st.status.AccessibilityReady = true
		st.status.RemoteDesktopControl = true
		st.displays = displays
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.menusA.targetMenuOpen = true
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 701, PID: 71, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Docs", X: 1600, Y: 120, Width: 1000, Height: 700, IsOnScreen: true},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopWindowView(c)
		}, 1200, 760)
		tt.Frame()
		if !tt.HasText("Studio Display") || !tt.HasText(a.msg().RemoteDesktopWindowBring()) {
			t.Fatalf("expected WindowSpot ('Studio Display') and Bring button in Desktop menu; texts=%v", tt.Texts())
		}
		// Clicking Bring marks the window as brought and switches button to Put Back.
		tt.Click(a.msg().RemoteDesktopWindowBring())
		st.menusA.targetMenuOpen = true
		tt.Frame()
		if !st.appStage.desktopBroughtWinIDs[701] || !tt.HasText(a.msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected Put Back button after bringing window 701; brought=%v texts=%v", st.appStage.desktopBroughtWinIDs, tt.Texts())
		}

		// Home Bar swipe-up gesture (>= 12pt) opens App Library without requiring a tap.
		mobile := false
		a.compactNavB.platformDesktopOverride = &mobile
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false
		st.menusA.targetMenuOpen = false
		win := kongproto.RemoteHostWindow{ID: 701, PID: 71, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Docs", Width: 900, Height: 600, IsOnScreen: true}
		st.appLib.activeAppWindow = &win
		ttMob := ui.NewTester(func(c *ui.Context) {
			a.updateViewportProfile(c)
			a.remoteDesktopDialog(c, a.themePalette(true, kit.Colors(true)))
		}, 390, 844)
		ttMob.Frame()
		ttMob.FingerDown(195, 824)
		ttMob.FingerMove(195, 804)
		ttMob.FingerUp(195, 804)
		ttMob.Frame()
		if !st.appLib.appModeHome {
			t.Fatalf("expected swiping up on Home Bar to open App Library")
		}
	})
}
