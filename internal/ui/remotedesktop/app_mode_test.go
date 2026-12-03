package remotedesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func testSyntheticAppIconPNG() []byte {
	return makeSyntheticPNG(32, 32, color.RGBA{R: 54, G: 112, B: 235, A: 255})
}

func TestRemoteDesktopViewModeDefaultsByDeviceClass(t *testing.T) {
	iconPNG := testSyntheticAppIconPNG()

	t.Run("PC stays Desktop-only without Snug App Mode switcher", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = true
		st := r.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.label = "studio-mac"
		st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true, Name: "Main"}}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.windows = []kongproto.RemoteHostWindow{
			{ID: 10, PID: 101, AppName: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh", Width: 900, Height: 600, IsOnScreen: true},
		}

		tt := ui.NewTester(func(c *ui.Context) {
			r.remoteDesktopWindowView(c)
		}, 1200, 760)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop || r.remoteDesktopIsAppMode(st) {
			t.Fatalf("PC viewMode = %q isApp=%v, want desktop-only", st.appLib.viewMode, r.remoteDesktopIsAppMode(st))
		}
		if tt.HasText(h.Msg().RemoteDesktopViewModeApp()) {
			t.Fatalf("PC toolbar must NOT show Apps mode switcher; texts=%v", tt.Texts())
		}

		r.remoteDesktopSetViewMode(rdViewModeApp)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome {
			t.Fatalf("PC must stay in desktop mode even after SetViewMode(app); mode=%q home=%v", st.appLib.viewMode, st.appLib.appModeHome)
		}

		tt.SetSize(520, 620)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop {
			t.Fatalf("narrow PC resize changed viewMode to %q, want %q", st.appLib.viewMode, rdViewModeDesktop)
		}
	})

	t.Run("iPad defaults to Desktop mode and supports manual switch to 2-column Kong-themed App mode", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		st := r.remoteDesktopState()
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
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 101, IconPNG: iconPNG},
			{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 102, IconPNG: iconPNG},
			{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "beiwanglu bwl", Running: false, IconPNG: iconPNG},
		}

		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 1024, 768)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeDesktop {
			t.Fatalf("iPad default viewMode = %q, want %q", st.appLib.viewMode, rdViewModeDesktop)
		}

		r.remoteDesktopSetViewMode(rdViewModeApp)
		activeWin := st.windows[0]
		st.appLib.activeAppWindow = &activeWin
		tt.Frame()
		if st.appLib.viewMode != rdViewModeApp || !st.appLib.appModeHome {
			t.Fatalf("expected manual switch to App mode with home visible, got mode=%q home=%v", st.appLib.viewMode, st.appLib.appModeHome)
		}
		if !tt.HasText("Safari") || !tt.HasText(h.Msg().RemoteDesktopAppOnScreenTag()) || !tt.HasText(h.Msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected 2-column detail card with On Screen + PlacedControls; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-ipad-snug-library")
	})

	t.Run("Phone defaults to Kong-themed Snug App mode with icons, sections, Pinyin search, 2-tap confirm, 4-col SpringBoard, and Home Bar", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		st := r.remoteDesktopState()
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
			{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 202, IconPNG: iconPNG},
			{Name: "Terminal", BundleID: "com.apple.Terminal", Running: true, PID: 203, IconPNG: iconPNG},
			{Name: "备忘录", BundleID: "com.apple.Notes", SearchKey: "beiwanglu bwl", Running: true, PID: 204, IconPNG: iconPNG},
			{Name: "Finder", BundleID: "com.apple.finder", Running: true, PID: 205, IconPNG: iconPNG},
			{Name: "Calendar", BundleID: "com.apple.iCal", Running: false, IconPNG: iconPNG},
			{Name: "Mail", BundleID: "com.apple.mail", Running: false, IconPNG: iconPNG},
			{Name: "Preview", BundleID: "com.apple.Preview", Running: false, IconPNG: iconPNG},
			{Name: "System Settings", BundleID: "com.apple.systempreferences", Running: false, IconPNG: iconPNG},
		}

		darkMode := true
		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(darkMode))
		}, 390, 844)
		tt.Frame()
		if st.appLib.viewMode != rdViewModeApp || !st.appLib.appModeHome || st.cursorClip.trackpadMode {
			t.Fatalf("Phone App mode init mismatch: mode=%q home=%v trackpad=%v", st.appLib.viewMode, st.appLib.appModeHome, st.cursorClip.trackpadMode)
		}

		tt.Click("GitHub — zephyr4123/snug")
		tt.Frame()
		if st.appLib.appModeHome || st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 11 {
			t.Fatalf("clicking window should place Safari and hide App Library; home=%v active=%+v", st.appLib.appModeHome, st.appLib.activeAppWindow)
		}
		if tt.HasText(h.Msg().RemoteDesktopRightClick()) {
			t.Fatalf("Snug App Mode must hide desktop floating thumb capsule; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-homebar")

		tt.Click("Safari")
		tt.Frame()
		if !st.appLib.appModeHome {
			t.Fatalf("tapping Home Bar should return to App Library")
		}
		if !tt.HasText(h.Msg().RemoteDesktopAppSectionCurrent()) || !tt.HasText(h.Msg().RemoteDesktopAppSectionOther()) {
			t.Fatalf("expected Current App and Other Apps sections; texts=%v", tt.Texts())
		}
		if !tt.HasText(h.Msg().RemoteDesktopAppOnScreenTag()) || !tt.HasText(h.Msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected On Screen badge and Put Back control; texts=%v", tt.Texts())
		}
		if len(st.appLib.appIconCache) == 0 {
			t.Fatalf("expected icons to be decoded into appIconCache")
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-running")

		darkMode = false
		tt.Frame()
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-running-light")
		darkMode = true
		tt.Frame()

		tt.Click(h.Msg().RemoteDesktopAppQuit())
		tt.Frame()
		if !tt.HasText(h.Msg().RemoteDesktopAppConfirmQuitTitle()) || !tt.HasText(h.Msg().RemoteDesktopAppConfirmCancel()) {
			t.Fatalf("expected 2-tap inline Quit confirmation; texts=%v", tt.Texts())
		}
		tt.Click(h.Msg().RemoteDesktopAppConfirmCancel())
		tt.Frame()
		if tt.HasText(h.Msg().RemoteDesktopAppConfirmQuitTitle()) {
			t.Fatalf("Cancel should dismiss Quit confirmation")
		}

		st.appLib.appSearch = "bwl"
		tt.Frame()
		if !tt.HasText("备忘录") || tt.HasText("Terminal") {
			t.Fatalf("pinyin search 'bwl' should match 备忘录 and filter out Terminal; texts=%v", tt.Texts())
		}
		st.appLib.appSearch = ""
		tt.Frame()

		if err := tt.Click(h.Msg().RemoteDesktopAppTabAll()); err != nil {
			t.Fatalf("click All Apps tab: %v", err)
		}
		tt.Frame()
		if !tt.HasText("Safari") || !tt.HasText("Calendar") || !tt.HasText("Mail") {
			t.Fatalf("expected 4-column All Apps SpringBoard grid; texts=%v", tt.Texts())
		}
		saveRemoteHostSnapshot(t, tt, "rd-phone-snug-allapps")

		tt.Click(h.Msg().RemoteDesktopViewModeDesktop())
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
					{Name: "Notes", BundleID: "com.apple.Notes", Running: true, PID: 4},
				},
			},
		}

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
		if locked[0].windows[0].ID != 10 || locked[0].windows[1].ID != 11 {
			t.Fatalf("window keepingOrder mismatch: got [%d, %d], want [10, 11]", locked[0].windows[0].ID, locked[0].windows[1].ID)
		}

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
		if w := rdScreenFitWidth(668, 950, 540, 950, 540); w != 670 {
			t.Fatalf("min-width step mismatch: got %d, want 670", w)
		}
		if w := rdScreenFitWidth(540, 1050, 540, 950, 540); w != 600 {
			t.Fatalf("min-height step mismatch: got %d, want 600", w)
		}
	})

	t.Run("Minimized badge, quitting/force-quit, closing, busy overlay, and dual Apps+Windows search", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		st := r.remoteDesktopState()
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
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 390, 844)
		tt.Frame()

		if !tt.HasText(h.Msg().RemoteDesktopAppMinimizedTag()) {
			t.Fatalf("expected Minimized tag for minimized window; texts=%v", tt.Texts())
		}
		if !tt.HasText(h.Msg().RemoteDesktopAppQuitting()) || !tt.HasText(h.Msg().RemoteDesktopAppForceQuit()) {
			t.Fatalf("expected Quitting and Force Quit controls after 8s; texts=%v", tt.Texts())
		}
		if !tt.HasText(h.Msg().RemoteDesktopAppClosing()) {
			t.Fatalf("expected Closing indicator on closing window; texts=%v", tt.Texts())
		}

		st.appStage.appBusyLabel = "Xcode"
		tt.Frame()
		if !tt.HasText("Xcode") || !tt.HasText(h.Msg().RemoteDesktopAppOpening()) {
			t.Fatalf("expected Busy overlay while opening Xcode; texts=%v", tt.Texts())
		}
		st.appStage.appBusyLabel = ""

		st.appLib.appTab = "all"
		st.appLib.appSearch = "note"
		tt.Frame()
		if !tt.HasText(h.Msg().RemoteDesktopAppSectionApps()) || !tt.HasText(h.Msg().RemoteDesktopAppSectionWindows()) || !tt.HasText("Release Notes") {
			t.Fatalf("expected dual Apps + Windows search results for 'note'; texts=%v", tt.Texts())
		}
	})

	t.Run("Snug ScreenFit mobile virtual display sizing guarantees 2x HiDPI thresholds for phones and tablets", func(t *testing.T) {
		pw, ph := rdAppModeVirtualSize(393, 710, true)
		if pw < 540 || ph < 800 || pw%2 != 0 || ph%2 != 0 {
			t.Fatalf("portrait phone virtual size = %dx%d, want even >=540x800", pw, ph)
		}
		sw, sh := rdAppModeVirtualSize(375, 540, true)
		if sw < 540 || sh < 800 || sw%2 != 0 || sh%2 != 0 {
			t.Fatalf("short portrait phone virtual size = %dx%d, want even >=540x800", sw, sh)
		}
		lw, lh := rdAppModeVirtualSize(852, 340, true)
		if lw < 800 || lh < 526 || lw%2 != 0 || lh%2 != 0 {
			t.Fatalf("landscape phone virtual size = %dx%d, want even >=800x526", lw, lh)
		}
		tw, th := rdAppModeVirtualSize(1194, 760, false)
		if tw < 900 || tw > 1050 || th < 560 || tw%2 != 0 || th%2 != 0 {
			t.Fatalf("tablet landscape virtual size = %dx%d, want ~964x614 even", tw, th)
		}
		dw, dh := remoteDesktopVirtualDisplayLogicalSize(393, 780)
		if dw < 526 || dh < 800 || dw%2 != 0 || dh%2 != 0 {
			t.Fatalf("desktop virtual display portrait size = %dx%d, want even >=526x800", dw, dh)
		}
	})

	t.Run("Zoom controls appear only for ZoomBook apps, NoticeBanner supports quit_stalled, and BusyView shows window subtitle", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		st := r.remoteDesktopState()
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

		st.appLib.activeAppWindow = &safari
		st.appStage.activeAppZoomable = false
		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 390, 844)
		tt.Frame()
		if !tt.HasText(h.Msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected Put Back for placed Safari; texts=%v", tt.Texts())
		}
		if tt.HasText("A+") || tt.HasText("A−") {
			t.Fatalf("non-zoomable app Safari must not render A-/A+ zoom buttons; texts=%v", tt.Texts())
		}

		st.appLib.activeAppWindow = &term
		st.appStage.activeAppZoomable = true
		st.appStage.activeAppZoom = 2
		tt.Frame()
		if !tt.HasText("A+") || !tt.HasText("A−") || !tt.HasText("Text +2") {
			t.Fatalf("expected A-, Text +2, A+ for placed Terminal; texts=%v", tt.Texts())
		}

		remoteDesktopSetAppNotice(st, "quit_stalled", "Safari hasn't quit yet", h.Msg().RemoteDesktopAppNoticeQuitStalledDetail(), 21, "Safari")
		tt.Frame()
		if !tt.HasText("Safari hasn't quit yet") || !tt.HasText(h.Msg().RemoteDesktopAppLater()) || !tt.HasText(h.Msg().RemoteDesktopAppForceQuit()) {
			t.Fatalf("expected quit_stalled NoticeBanner with Later + Force Quit; texts=%v", tt.Texts())
		}
		remoteDesktopClearAppNotice(st)

		remoteDesktopSetAppBusy(st, "Terminal", "zsh", h.Msg().RemoteDesktopAppAdjustingScreen(), "com.apple.terminal")
		tt.Frame()
		if !tt.HasText("Terminal") || !tt.HasText("zsh") || !tt.HasText(h.Msg().RemoteDesktopAppAdjustingScreen()) {
			t.Fatalf("expected BusyView with app name, window subtitle, and Adjusting screen status; texts=%v", tt.Texts())
		}
		remoteDesktopClearAppBusy(st)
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
		shrunk := rdCropResize(sel, rdCropHandleTopLeft, 999, 999, shown, 44)
		if shrunk.W < 43.9 || shrunk.H < 43.9 {
			t.Fatalf("minSide violated: %+v", shrunk)
		}
		expanded := rdCropResize(sel, rdCropHandleBottomRight, 999, 999, shown, 44)
		if expanded.X+expanded.W > shown.X+shown.W+0.5 || expanded.Y+expanded.H > shown.Y+shown.H+0.5 {
			t.Fatalf("bounds clamping violated: %+v vs shown %+v", expanded, shown)
		}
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
		r, h := newTestController(t)
		h.desktop = false
		st := r.remoteDesktopState()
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
		img := image.NewRGBA(image.Rect(0, 0, 120, 180))
		st.appShot.appShotImg = img
		st.appShot.appShotBmp = ui.NewBitmap(img)
		st.appShot.appShotW, st.appShot.appShotH = 120, 180
		st.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}

		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 390, 844)
		tt.Frame()
		if !tt.HasText(h.Msg().RemoteDesktopAppSnapshotTapToCrop()) {
			t.Fatalf("expected floating screenshot thumbnail ('Tap to crop'); texts=%v", tt.Texts())
		}
		tt.Click(h.Msg().RemoteDesktopAppSnapshotTapToCrop())
		tt.Frame()
		if !st.appShot.appShotCropping || !tt.HasText(h.Msg().RemoteDesktopAppSnapshotCropDone()) {
			t.Fatalf("expected full-screen CropView on thumbnail tap; cropping=%v texts=%v", st.appShot.appShotCropping, tt.Texts())
		}
		// Drag bottom-right corner handle inside shown rect (22..368, 181.5..700.5) to shrink selection.
		tt.FingerDown(368, 700)
		tt.FingerMove(268, 560)
		tt.FingerUp(268, 560)
		tt.Frame()
		if st.appShot.appShotCropRect.W >= 0.85 || st.appShot.appShotCropRect.H >= 0.85 {
			t.Fatalf("expected corner handle drag to shrink crop rect below 0.85x0.85, got %+v", st.appShot.appShotCropRect)
		}
		tt.Click(h.Msg().RemoteDesktopAppSnapshotCropDone())
		tt.Frame()
		if st.appShot.appShotCropping || !tt.HasText(h.Msg().RemoteDesktopAppSnapshotCropped()) {
			t.Fatalf("expected CropView Done to show Selection copied pill; cropping=%v texts=%v", st.appShot.appShotCropping, tt.Texts())
		}

		st.appStage.appRunningScroll.Y = 240
		remoteDesktopSetAppNotice(st, "zoom_left_behind", "VS Code window closed", "Reset with ⌘-", 0, "VS Code")
		if st.appStage.appRunningScroll.Y != 0 {
			t.Fatalf("expected NoticeBanner to auto-scroll appRunningScroll.Y to 0, got %v", st.appStage.appRunningScroll.Y)
		}

		st.menusA.mobileSheetOpen = true
		tt.Frame()
		if !tt.HasText(h.Msg().RemoteDesktopAppDefaultTextSize()) {
			t.Fatalf("expected Default App Text Size control in Mobile Control Sheet; texts=%v", tt.Texts())
		}
		st.menusA.mobileSheetOpen = false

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
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: true}, displays, 1); spot != rdSpotOnThisDisplay {
			t.Fatalf("expected rdSpotOnThisDisplay, got %v", spot)
		}
		if spot, name := rdWindowSpot(kongproto.RemoteHostWindow{X: 1600, Y: 100, Width: 900, Height: 700, IsOnScreen: true}, displays, 1); spot != rdSpotOtherDisplay || name != "Studio Display" {
			t.Fatalf("expected rdSpotOtherDisplay on Studio Display, got %v %q", spot, name)
		}
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 0, Y: 0, Width: 1440, Height: 900, IsOnScreen: false}, displays, 1); spot != rdSpotFullScreen {
			t.Fatalf("expected rdSpotFullScreen, got %v", spot)
		}
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: false}, displays, 1); spot != rdSpotHidden {
			t.Fatalf("expected rdSpotHidden for off-screen non-fullscreen window, got %v", spot)
		}
		if spot, _ := rdWindowSpot(kongproto.RemoteHostWindow{X: 100, Y: 100, Width: 800, Height: 600, IsOnScreen: true, Minimized: true}, displays, 1); spot != rdSpotHidden {
			t.Fatalf("expected rdSpotHidden for minimized window, got %v", spot)
		}

		r, h := newTestController(t)
		h.desktop = true
		st := r.remoteDesktopState()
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
			h.ViewportSize(c)
			r.remoteDesktopWindowView(c)
		}, 1200, 760)
		tt.Frame()
		if !tt.HasText("Studio Display") || !tt.HasText(h.Msg().RemoteDesktopWindowBring()) {
			t.Fatalf("expected WindowSpot ('Studio Display') and Bring button in Desktop menu; texts=%v", tt.Texts())
		}
		tt.Click(h.Msg().RemoteDesktopWindowBring())
		st.menusA.targetMenuOpen = true
		tt.Frame()
		if !st.appStage.desktopBroughtWinIDs[701] || !tt.HasText(h.Msg().RemoteDesktopAppPutBack()) {
			t.Fatalf("expected Put Back button after bringing window 701; brought=%v texts=%v", st.appStage.desktopBroughtWinIDs, tt.Texts())
		}

		h.desktop = false
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false
		st.menusA.targetMenuOpen = false
		win := kongproto.RemoteHostWindow{ID: 701, PID: 71, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Docs", Width: 900, Height: 600, IsOnScreen: true}
		st.appLib.activeAppWindow = &win
		ttMob := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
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

func dialAppModeTestControlClient(t *testing.T, addr string) *kongrpc.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  "ws://" + addr,
		AutoStart: false,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "tcp", addr)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return cli
}

func waitForControlMethod(t *testing.T, methods <-chan string, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-methods:
			if m == want {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for RPC method %q", want)
		}
	}
}

func TestRemoteDesktopModeSwitching(t *testing.T) {
	addr, methods := startMockControlWSServer(t)
	cli := dialAppModeTestControlClient(t, addr)

	r, ah := newAsyncTestController(t)
	rec := kongproto.HostRecord{ID: "mac-studio", HostID: "host:mac-studio", Label: "Mac Studio"}
	win := kongproto.RemoteHostWindow{ID: 44, PID: 404, AppName: "Safari", BundleID: "com.apple.Safari", Title: "Docs"}
	var st *remoteDesktopState
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

	ah.syncUI(t, func() {
		var key string
		st, key, _ = r.activatePoolKey(rec)
		st.connMeta.sessionKey = key
		st.open = true
		st.gen = 1
		st.hostID = rec.HostID
		st.recordID = rec.ID
		st.client = cli
		st.sessionID = "sess-1"
		st.phase = remoteDesktopStreaming
		st.status.RemoteDesktopControl = true
		st.status.AccessibilityReady = true
		st.displays = []kongproto.RemoteHostDisplay{
			{ID: 1, Name: "Studio Display", Width: 2560, Height: 1440, IsMain: true},
			{ID: 26, Name: "Kong Virtual Display", Width: 540, Height: 950},
		}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 26}
		st.avDisplay.virtualDisplayOn = true
		st.avDisplay.virtualDisplayID = 26
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false
		st.appLib.activeAppWindow = &win

		// Calling SetViewMode("app") on empty App Library home must keep appModeHome open.
		st.appLib.appModeHome = true
		st.appLib.activeAppWindow = nil
		r.remoteDesktopSetViewMode(rdViewModeApp)
		if !st.appLib.appModeHome {
			t.Fatal("re-selecting App mode on home with no active window must keep App Library visible")
		}
		st.appLib.appModeHome = false
		st.appLib.activeAppWindow = &win

		// Enter PiP, then resume with OpenHostWithViewMode(rec, ""): exits PiP and preserves App mode.
		r.enterRDFloatingPiP(st)
		if !st.appLib.miniMonitor.active || !st.decoder.userViewOnly {
			t.Fatalf("expected PiP active & userViewOnly; mini=%+v userView=%v", st.appLib.miniMonitor, st.decoder.userViewOnly)
		}
		r.OpenHostWithViewMode(rec, "")
		if st.appLib.miniMonitor.active || st.decoder.userViewOnly || st.appLib.viewMode != rdViewModeApp {
			t.Fatalf("resume with empty viewMode should exit PiP and preserve App mode; mini=%v userView=%v mode=%q",
				st.appLib.miniMonitor.active, st.decoder.userViewOnly, st.appLib.viewMode)
		}

		// Re-enter PiP, then reopen explicitly as Desktop mode -> exits PiP, forces virtual display off, restores trackpad.
		r.enterRDFloatingPiP(st)
		st.busy = true
		r.OpenHostWithViewMode(rec, rdViewModeDesktop)
		if st.appLib.miniMonitor.active || st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome || !st.cursorClip.trackpadMode {
			t.Fatalf("OpenHostWithViewMode(desktop) mismatch: mini=%v mode=%q home=%v trackpad=%v",
				st.appLib.miniMonitor.active, st.appLib.viewMode, st.appLib.appModeHome, st.cursorClip.trackpadMode)
		}
		if st.avDisplay.virtualDisplayOn || st.target.DisplayID != 1 {
			t.Fatalf("expected virtual display disabled & physical main target 1, got vdOn=%v target=%+v",
				st.avDisplay.virtualDisplayOn, st.target)
		}
	})
	waitForControlMethod(t, methods, "remotehost.display.virtual.destroy")

	ah.syncUI(t, func() {
		// remoteDesktopShouldShowAppLibrary keeps App Library visible while connecting if client is attached.
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = true
		st.phase = remoteDesktopConnecting
		if !r.remoteDesktopShouldShowAppLibrary(st) {
			t.Fatal("expected App Library to stay visible during connecting phase when client is attached")
		}
		st.client = nil
		if r.remoteDesktopShouldShowAppLibrary(st) {
			t.Fatal("expected App Library hidden when client is nil during connecting phase")
		}

		// Canceled touch on Home Bar must not open App Library.
		st.phase = remoteDesktopStreaming
		st.appLib.appModeHome = false
		st.appLib.activeAppWindow = &win
		ttHome := ui.NewTester(func(c *ui.Context) {
			ah.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 390, 844)
		ttHome.Frame()
		ttHome.Press(195, 824)
		ttHome.CancelPress()
		ttHome.Frame()
		if st.appLib.appModeHome {
			t.Fatal("canceled press on Home Bar must not open App Library")
		}
	})
}

func TestRemoteDesktopDisplaySelection(t *testing.T) {
	displays := []kongproto.RemoteHostDisplay{
		{ID: 26, Name: "Kong Virtual Display", Width: 540, Height: 950, IsMain: true},
		{ID: 2, Name: "Studio Display", Width: 2560, Height: 1440, IsMain: false},
	}
	pref, ok := pickPreferredPhysicalDisplay(displays, 0)
	if !ok || pref.ID != 2 {
		t.Fatalf("pickPreferredPhysicalDisplay picked %+v ok=%v, want ID 2", pref, ok)
	}

	addr, methods := startMockControlWSServer(t)
	cli := dialAppModeTestControlClient(t, addr)
	r, ah := newAsyncTestController(t)
	var st *remoteDesktopState
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

	ah.syncUI(t, func() {
		st = r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.appLib.viewMode = rdViewModeDesktop
		st.phase = remoteDesktopConnecting
		st.busy = false
	})

	r.remoteDesktopApplyConnectedHostState(
		1,
		cli,
		kongproto.RemoteHostStatus{RemoteScreenView: true, RemoteDesktopControl: true, AccessibilityReady: true},
		displays,
		nil,
		kongproto.RemoteHostTarget{Kind: "display", DisplayID: 26},
	)
	waitUntilOnAsyncUI(t, ah, func() bool {
		return st.target.Kind == "display" && st.target.DisplayID == 2 && !hasKongVirtualDisplay(st.displays)
	})
	waitForControlMethod(t, methods, "remotehost.display.virtual.destroy")
}

func TestRemoteDesktopVirtualDisplayTeardownRefreshesRenumberedDisplay(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var startDisplays []uint32
	var destroyed bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongproto.ControlProtocol,
			APIRevision: kongproto.CurrentAPIRevision,
			Features:    []string{kongproto.FeatureRemoteHostV1},
			Client:      &kongproto.WelcomeClient{ID: "mock-client"},
		})
		if err := ws.WriteText(welcome); err != nil {
			return
		}
		for {
			op, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op != kongrpc.WsOpText {
				continue
			}
			var req kongproto.RequestMessage
			if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
				continue
			}
			var payload any = map[string]any{}
			mu.Lock()
			calls = append(calls, req.Method)
			switch req.Method {
			case "remotehost.display.virtual.destroy":
				destroyed = true
			case "remotehost.displays":
				if destroyed {
					payload = map[string]any{
						"displays": []kongproto.RemoteHostDisplay{
							{ID: 146, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
						},
					}
				} else {
					payload = map[string]any{
						"displays": []kongproto.RemoteHostDisplay{
							{ID: 144, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
							{ID: 145, Name: "Kong Virtual Display", Width: 540, Height: 992},
						},
					}
				}
			case "remotehost.capture.start":
				var in kongproto.RemoteHostCaptureOptions
				_ = json.Unmarshal(req.Payload, &in)
				startDisplays = append(startDisplays, in.Target.DisplayID)
			}
			mu.Unlock()
			rawPayload, _ := json.Marshal(payload)
			resp, _ := json.Marshal(kongproto.ResponseMessage{
				Type:    "response",
				ID:      req.ID,
				Payload: json.RawMessage(rawPayload),
			})
			if err := ws.WriteText(resp); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	cli := dialAppModeTestControlClient(t, strings.TrimPrefix(srv.URL, "http://"))
	r, ah := newAsyncTestController(t)
	var st *remoteDesktopState
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

	ah.syncUI(t, func() {
		ah.desktop = false
		ah.phone = true
		st = r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.client = cli
		st.phase = remoteDesktopStreaming
		st.status.RemoteDesktopControl = true
		st.status.AccessibilityReady = true
		st.displays = []kongproto.RemoteHostDisplay{
			{ID: 144, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
			{ID: 145, Name: "Kong Virtual Display", Width: 540, Height: 992},
		}
		st.avDisplay.virtualDisplayOn = true
		st.avDisplay.virtualDisplayID = 145
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 145}
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false

		r.remoteDesktopSetViewMode(rdViewModeDesktop)
	})

	waitUntilOnAsyncUI(t, ah, func() bool {
		return st.target.Kind == "display" && st.target.DisplayID == 146 && len(st.displays) == 1 && st.displays[0].ID == 146
	})

	mu.Lock()
	defer mu.Unlock()
	destroyIdx, displaysIdx := -1, -1
	for i, m := range calls {
		if m == "remotehost.display.virtual.destroy" && destroyIdx == -1 {
			destroyIdx = i
		}
		if m == "remotehost.displays" && displaysIdx == -1 {
			displaysIdx = i
		}
	}
	if destroyIdx == -1 || displaysIdx == -1 || destroyIdx > displaysIdx {
		t.Fatalf("expected virtual.destroy before remotehost.displays, calls=%v", calls)
	}
	for _, did := range startDisplays {
		if did == 144 {
			t.Fatalf("expected capture.start never to attach stale display 144 after teardown, got starts=%v", startDisplays)
		}
	}
}

func TestRemoteDesktopVirtualDisplayTeardownPollsUntilLiveDisplay(t *testing.T) {
	var mu sync.Mutex
	var displayCalls int
	var startDisplays []uint32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongproto.ControlProtocol,
			APIRevision: kongproto.CurrentAPIRevision,
			Features:    []string{kongproto.FeatureRemoteHostV1},
			Client:      &kongproto.WelcomeClient{ID: "mock-client"},
		})
		if err := ws.WriteText(welcome); err != nil {
			return
		}
		for {
			op, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op != kongrpc.WsOpText {
				continue
			}
			var req kongproto.RequestMessage
			if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
				continue
			}
			var payload any = map[string]any{}
			mu.Lock()
			switch req.Method {
			case "remotehost.displays":
				displayCalls++
				if displayCalls <= 2 {
					payload = map[string]any{
						"displays": []kongproto.RemoteHostDisplay{
							{ID: 149, Name: "Kong Virtual Display", Width: 540, Height: 992},
						},
					}
				} else {
					payload = map[string]any{
						"displays": []kongproto.RemoteHostDisplay{
							{ID: 150, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
						},
					}
				}
			case "remotehost.capture.start":
				var in kongproto.RemoteHostCaptureOptions
				_ = json.Unmarshal(req.Payload, &in)
				startDisplays = append(startDisplays, in.Target.DisplayID)
			}
			mu.Unlock()
			rawPayload, _ := json.Marshal(payload)
			resp, _ := json.Marshal(kongproto.ResponseMessage{
				Type:    "response",
				ID:      req.ID,
				Payload: json.RawMessage(rawPayload),
			})
			if err := ws.WriteText(resp); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	cli := dialAppModeTestControlClient(t, strings.TrimPrefix(srv.URL, "http://"))
	r, ah := newAsyncTestController(t)
	var st *remoteDesktopState
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

	ah.syncUI(t, func() {
		ah.desktop = false
		ah.phone = true
		st = r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.client = cli
		st.phase = remoteDesktopStreaming
		st.status.RemoteDesktopControl = true
		st.status.AccessibilityReady = true
		st.displays = []kongproto.RemoteHostDisplay{
			{ID: 148, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
			{ID: 149, Name: "Kong Virtual Display", Width: 540, Height: 992},
		}
		st.avDisplay.virtualDisplayOn = true
		st.avDisplay.virtualDisplayID = 149
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 149}
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false

		r.remoteDesktopSetViewMode(rdViewModeDesktop)
	})

	waitUntilOnAsyncUI(t, ah, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return st.target.Kind == "display" && st.target.DisplayID == 150 && len(startDisplays) > 0
	})

	mu.Lock()
	defer mu.Unlock()
	if displayCalls < 3 {
		t.Fatalf("expected polling until non-virtual display 150 appeared (>=3 calls), got %d", displayCalls)
	}
	for _, did := range startDisplays {
		if did == 148 || did == 149 {
			t.Fatalf("capture.start attached stale/virtual display %d, starts=%v", did, startDisplays)
		}
	}
}

func TestRemoteDesktopTargetNotFoundRecoverRemapsLiveDisplay(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var startDisplays []uint32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongproto.ControlProtocol,
			APIRevision: kongproto.CurrentAPIRevision,
			Features:    []string{kongproto.FeatureRemoteHostV1},
			Client:      &kongproto.WelcomeClient{ID: "mock-client"},
		})
		if err := ws.WriteText(welcome); err != nil {
			return
		}
		for {
			op, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op != kongrpc.WsOpText {
				continue
			}
			var req kongproto.RequestMessage
			if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
				continue
			}
			var payload any = map[string]any{}
			mu.Lock()
			calls = append(calls, req.Method)
			switch req.Method {
			case "remotehost.status":
				payload = kongproto.RemoteHostStatus{
					RemoteScreenView:     true,
					RemoteDesktopControl: true,
					AccessibilityReady:   true,
					ScreenRecording:      kongproto.RemoteHostPermissionGranted,
				}
			case "remotehost.displays":
				payload = map[string]any{
					"displays": []kongproto.RemoteHostDisplay{
						{ID: 150, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
					},
				}
			case "remotehost.capture.start":
				var in kongproto.RemoteHostCaptureOptions
				_ = json.Unmarshal(req.Payload, &in)
				startDisplays = append(startDisplays, in.Target.DisplayID)
			}
			mu.Unlock()
			rawPayload, _ := json.Marshal(payload)
			resp, _ := json.Marshal(kongproto.ResponseMessage{
				Type:    "response",
				ID:      req.ID,
				Payload: json.RawMessage(rawPayload),
			})
			if err := ws.WriteText(resp); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	cli := dialAppModeTestControlClient(t, strings.TrimPrefix(srv.URL, "http://"))
	r, ah := newAsyncTestController(t)
	var st *remoteDesktopState
	t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

	ah.syncUI(t, func() {
		ah.desktop = false
		ah.phone = true
		st = r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.client = cli
		st.phase = remoteDesktopStreaming
		st.appLib.viewMode = rdViewModeDesktop
		st.displays = []kongproto.RemoteHostDisplay{
			{ID: 148, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
		}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 148}
		st.leaseInput.lastSessionID = "rhs_dead"
	})

	r.handleRDStreamReadError(
		rdReadLoopHandle{gen: 1, client: cli, stream: nil},
		kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The desktop target is no longer available."),
	)
	waitUntilOnAsyncUI(t, ah, func() bool {
		return st.leaseInput.lastSessionID == "" && st.residency.reconnecting
	})
	ah.syncUI(t, func() {
		r.NotifyNetworkOrHostReady("")
	})

	waitUntilOnAsyncUI(t, ah, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return st.target.Kind == "display" && st.target.DisplayID == 150 && len(startDisplays) > 0
	})

	mu.Lock()
	defer mu.Unlock()
	for _, m := range calls {
		if m == "remotehost.ticket" {
			t.Fatalf("expected target_not_found recovery to skip remotehost.ticket on dead session, calls=%v", calls)
		}
	}
	for _, did := range startDisplays {
		if did != 150 {
			t.Fatalf("expected recovery capture.start on remapped live display 150, got starts=%v", startDisplays)
		}
	}
}
