package main

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"image/png"
	"math"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/locales"
)

const (
	rdViewModeDesktop = "desktop"
	rdViewModeApp     = "app"
)

// rdAppModePalette derives every App Mode surface, border, and accent directly
// from Kong's active theme palette (DESIGN.md §2.3 & §4) so both light and dark
// themes stay completely unified with the rest of Kong.
type rdAppModePalette struct {
	bg            ui.Color
	sidebarBg     ui.Color
	cardBg        ui.Color
	fieldBg       ui.Color
	segActive     ui.Color
	tint          ui.Color
	tintBg        ui.Color
	tintOnBg      ui.Color
	tintOnSolid   ui.Color
	tintBorder    ui.Color
	danger        ui.Color
	dangerBg      ui.Color
	dangerOnBg    ui.Color
	green         ui.Color
	label         ui.Color
	secondary     ui.Color
	tertiary      ui.Color
	sep           ui.Color
	borderStrong  ui.Color
	pillBg        ui.Color
	pillHover     ui.Color
	homeBarBg     ui.Color
	homeGrabber   ui.Color
	shadow        ui.Color
	monogramTheme []ui.Color
}

func rdAppModeColors(p uiPalette, dark bool) rdAppModePalette {
	shadow := ui.RGBA(0, 0, 0, 0.10)
	homeBarBg := p.SurfaceSubtle.Alpha(0.96)
	homeGrabber := p.Tertiary.Alpha(0.55)
	if dark {
		shadow = ui.RGBA(0, 0, 0, 0.34)
		homeBarBg = p.Canvas.Alpha(0.95)
		homeGrabber = p.Text.Alpha(0.36)
	}
	return rdAppModePalette{
		bg:           p.Canvas,
		sidebarBg:    p.SurfaceSubtle,
		cardBg:       p.SurfaceRaised,
		fieldBg:      p.Pane,
		segActive:    p.SurfaceRaised,
		tint:         p.Accent,
		tintBg:       p.AccentContainer,
		tintOnBg:     p.AccentOnContainer,
		tintOnSolid:  p.AccentOnSolid,
		tintBorder:   p.Accent.Alpha(0.34),
		danger:       p.Danger,
		dangerBg:     p.DangerContainer,
		dangerOnBg:   p.DangerOnContainer,
		green:        p.Success,
		label:        p.Text,
		secondary:    p.Muted,
		tertiary:     p.Tertiary,
		sep:          p.Border,
		borderStrong: p.BorderStrong,
		pillBg:       p.Hover,
		pillHover:    p.Pressed,
		homeBarBg:    homeBarBg,
		homeGrabber:  homeGrabber,
		shadow:       shadow,
		monogramTheme: []ui.Color{
			p.Accent,
			p.PixelSecondary,
			p.Success,
			p.Warning,
			p.Danger,
			p.PixelTertiary,
		},
	}
}

// remoteDesktopDefaultViewMode returns the platform/device-class default view mode:
// - PC (macOS/Windows/Linux desktop) -> Desktop mode only (no Snug App Mode switcher)
// - iPad / tablet (non-phone mobile viewport) -> Desktop mode by default (manual switch supported)
// - Phone (compact mobile viewport) -> Snug-style App mode by default (manual switch supported)
func (a *app) remoteDesktopDefaultViewMode(c *ui.Context) string {
	if a.isDesktopPlatform() {
		return rdViewModeDesktop
	}
	if c != nil && isPhoneWorkspace(c) {
		return rdViewModeApp
	}
	if c == nil && a.phoneWorkspace {
		return rdViewModeApp
	}
	return rdViewModeDesktop
}

func (a *app) remoteDesktopIsAppMode(st *remoteDesktopState) bool {
	if st == nil || a.isDesktopPlatform() {
		return false
	}
	return st.viewMode == rdViewModeApp
}

// ensureRemoteDesktopDefaultViewMode resolves the initial view mode once per
// remote session without ever overriding an explicit manual user switch.
func (a *app) ensureRemoteDesktopDefaultViewMode(c *ui.Context) {
	st := a.remoteDesktopState()
	if a.isDesktopPlatform() {
		st.viewMode = rdViewModeDesktop
		st.appModeHome = false
		return
	}
	if st.viewMode != "" {
		return
	}
	mode := a.remoteDesktopDefaultViewMode(c)
	st.viewMode = mode
	if mode == rdViewModeApp {
		if st.appTab == "" {
			st.appTab = "running"
		}
		// Snug App Mode uses native touch (single-finger scroll + tap + long-press right-click).
		st.trackpadMode = false
		a.remoteDesktopOpenAppLibrary(st)
	}
}

// remoteDesktopOpenAppLibrary reveals the App Library home, unlocks MRU
// ordering for the first refresh (Snug AppCatalog reorder=true), resets any
// min-width-stepped virtual display back to base width (Snug Desk.showList ->
// matchWidth), and ensures the live monitor loop is running.
func (a *app) remoteDesktopOpenAppLibrary(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appModeHome = true
	st.appOrderLocked = false
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	st.appSelectedKey = ""
	st.appRunningScroll.Y = 0
	st.appAllScroll.Y = 0
	st.appReplacePID = 0
	st.appReplaceKnown = nil
	st.appReplaceUntil = time.Time{}
	remoteDesktopDismissAppScreenshot(st)
	if st.virtualDisplayOn && st.virtualDisplayID != 0 && st.client != nil &&
		st.virtualBaseW > 0 && st.virtualBaseH > 0 &&
		(absInt(st.virtualDisplayW-st.virtualBaseW) > 8 || absInt(st.virtualDisplayH-st.virtualBaseH) > 8) {
		st.virtualResizeGen++
		rGen := st.virtualResizeGen
		a.remoteDesktopResizeVirtualDisplay(st.gen, rGen, st.virtualBaseW, st.virtualBaseH)
	}
	a.remoteDesktopRefreshAppLibrary()
	a.remoteDesktopEnsureAppLibraryRefreshLoop()
}

// rdIsZoomableApp matches Snug ZoomBook.isZoomable: terminals and code editors
// where Cmd+=/Cmd- safely adjusts editor/terminal font size without side effects.
func rdIsZoomableApp(bundleID string) bool {
	switch strings.ToLower(strings.TrimSpace(bundleID)) {
	case "com.mitchellh.ghostty",
		"com.apple.terminal",
		"com.googlecode.iterm2",
		"com.microsoft.vscode",
		"com.todesktop.230313mzl4w4u92",
		"dev.zed.zed":
		return true
	default:
		return false
	}
}

// rdIsWorkspaceZoomApp matches Snug ZoomScope.workspace (VS Code / Cursor):
// zoom persists per workspace, so if a zoomed window closes outside Kong we
// surface Snug's zoomLeftBehind hint.
func rdIsWorkspaceZoomApp(bundleID string) bool {
	switch strings.ToLower(strings.TrimSpace(bundleID)) {
	case "com.microsoft.vscode", "com.todesktop.230313mzl4w4u92":
		return true
	default:
		return false
	}
}

func rdEffectiveDefaultZoom(st *remoteDesktopState) int {
	if st == nil || !st.appDefaultZoomSet {
		return 2
	}
	return st.appDefaultZoom
}

// remoteDesktopSetDefaultZoom implements Snug DeskSet.setDefaultZoom: updates
// the default auto-zoom steps and clears per-app overrides on the host.
func (a *app) remoteDesktopSetDefaultZoom(steps int) {
	if steps < -4 {
		steps = -4
	} else if steps > 8 {
		steps = 8
	}
	st := a.remoteDesktopState()
	st.appDefaultZoom = steps
	st.appDefaultZoomSet = true
	a.invalidateAllWindows()
	if st.client == nil {
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       0,
			"window_id": uint32(0),
			"action":    fmt.Sprintf("set_default_zoom:%d", steps),
		}, nil)
	}()
}

func remoteDesktopClearAppNotice(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appNoticeTitle = ""
	st.appNoticeDetail = ""
	st.appNoticeKind = ""
	st.appNoticePID = 0
	st.appNoticeApp = ""
}

func remoteDesktopSetAppNotice(st *remoteDesktopState, kind, title, detail string, pid int, appName string) {
	if st == nil {
		return
	}
	st.appNoticeKind = kind
	st.appNoticeTitle = title
	st.appNoticeDetail = detail
	st.appNoticePID = pid
	st.appNoticeApp = appName
	// Snug TouchHomeView: scroll back to top whenever a NoticeBanner appears.
	st.appRunningScroll.Y = 0
	st.appAllScroll.Y = 0
}

func remoteDesktopClearAppBusy(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appBusyLabel = ""
	st.appBusySubtitle = ""
	st.appBusyStatus = ""
	st.appBusyIconKey = ""
}

func remoteDesktopSetAppBusy(st *remoteDesktopState, label, subtitle, status, iconKey string) {
	if st == nil {
		return
	}
	st.appBusyLabel = label
	st.appBusySubtitle = subtitle
	st.appBusyStatus = status
	st.appBusyIconKey = iconKey
}

func (a *app) remoteDesktopAppModeDesiredVirtualSize(st *remoteDesktopState) (int, int) {
	var w, h float64
	if st != nil && st.appStageW > 0 && st.appStageH > 0 {
		w, h = float64(st.appStageW), float64(st.appStageH)
	} else if st != nil && st.lastCanvasW > 0 && st.lastCanvasH > 0 {
		w, h = float64(st.lastCanvasW), float64(st.lastCanvasH)
	} else if a.viewport.WindowW > 0 && a.viewport.WindowH > 0 {
		w, h = float64(a.viewport.WindowW), float64(max(240, a.viewport.WindowH-100))
	}
	return rdAppModeVirtualSize(w, h, a.phoneWorkspace)
}

// remoteDesktopEnsureAppModeVirtualDisplayAsync creates and streams the mobile
// aspect-matched virtual display in the background as soon as App Mode connects
// or activates (Snug ScreenPlan).
func (a *app) remoteDesktopEnsureAppModeVirtualDisplayAsync(gen uint64) {
	st := a.remoteDesktopState()
	if st.client == nil || st.virtualDisplayOn || st.appVirtualEnsuring {
		return
	}
	if !st.status.RemoteDesktopControl || !st.status.AccessibilityReady {
		return
	}
	client := st.client
	w, h := a.remoteDesktopAppModeDesiredVirtualSize(st)
	st.appVirtualEnsuring = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Display kongd.RemoteHostDisplay `json:"display"`
		}
		_, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.appVirtualEnsuring = false
			if cur.client != client || !a.remoteDesktopIsAppMode(cur) {
				return
			}
			if err != nil || out.Display.ID == 0 {
				if cur.stream == nil && !cur.busy && cur.targetValid() {
					a.startRemoteDesktopTarget(cur.target, false)
				}
				return
			}
			cur.virtualDisplayOn = true
			cur.virtualDisplayID = out.Display.ID
			cur.virtualDisplayW = w
			cur.virtualDisplayH = h
			cur.virtualBaseW = w
			cur.virtualBaseH = h
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == out.Display.ID {
					cur.displays[i] = out.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, out.Display)
			}
			if cur.target.Kind != "display" || cur.target.DisplayID != out.Display.ID || cur.stream == nil {
				a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			}
		})
	}()
}

// remoteDesktopSetViewMode manually switches between Desktop Mode and Snug App Mode
// on mobile devices (iPhone / iPad). PC stays strictly in Desktop Mode.
func (a *app) remoteDesktopSetViewMode(mode string) {
	st := a.remoteDesktopState()
	if a.isDesktopPlatform() {
		st.viewMode = rdViewModeDesktop
		st.appModeHome = false
		return
	}
	if mode != rdViewModeDesktop && mode != rdViewModeApp {
		return
	}
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	remoteDesktopClearAppNotice(st)
	if st.viewMode == mode {
		if mode == rdViewModeApp {
			if st.appModeHome {
				if st.activeAppWindow != nil {
					a.remoteDesktopReturnToPlaced()
				} else {
					st.appModeHome = false
					st.appOrderLocked = false
				}
			} else {
				a.remoteDesktopOpenAppLibrary(st)
			}
			a.syncRemoteDesktopNativeInteraction()
			a.invalidateAllWindows()
		}
		return
	}
	st.viewMode = mode
	st.closeMenus()
	if mode == rdViewModeApp {
		if st.appTab == "" {
			st.appTab = "running"
		}
		st.trackpadMode = false
		a.remoteDesktopOpenAppLibrary(st)
		// Automatically create a portrait/aspect-matched mobile virtual display so
		// apps open full-bleed with readable text instead of letterboxed 16:9.
		if !st.virtualDisplayOn && st.client != nil {
			a.remoteDesktopEnsureAppModeVirtualDisplayAsync(st.gen)
		}
	} else {
		st.appModeHome = false
		st.appOrderLocked = false
		st.activeAppWindow = nil
		st.activeAppZoom = 0
		st.activeAppZoomable = false
		st.activeAppWidth = 0
		remoteDesktopClearAppBusy(st)
		if st.appModeUsed && st.client != nil {
			a.remoteDesktopRestoreAppWindows(false)
		}
		// Tear down the mobile virtual display and return to the Mac's physical monitor.
		if st.virtualDisplayOn && st.client != nil {
			a.remoteDesktopToggleVirtualDisplay()
		}
	}
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

// remoteDesktopEnsureAppLibraryRefreshLoop runs a Snug-aligned background loop
// strictly while in App Mode:
//   - When App Library is visible: refreshes running/installed apps every 1.5s.
//   - When viewing a placed window: verifies every 2s (Snug Desk.verify) that the
//     active window still exists and is visible; if closed/replaced (e.g. cold
//     start splash -> main window), follows the replacement window on that PID
//     for up to 8s (Snug Desk.followReplacement) or returns to the App Library.
//
// Drops to 0 timers / 0 RPCs the instant App Mode exits or disconnects.
func (a *app) remoteDesktopEnsureAppLibraryRefreshLoop() {
	st := a.remoteDesktopState()
	if st.client == nil || st.appRefreshRunning || !st.open || !a.remoteDesktopIsAppMode(st) {
		return
	}
	gen := st.gen
	st.appRefreshRunning = true
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		verifyTick := 0
		for range ticker.C {
			action := ""
			var client *kongd.Client
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if !cur.open || cur.client == nil || !a.remoteDesktopIsAppMode(cur) {
					cur.appRefreshRunning = false
					return
				}
				client = cur.client
				// Prune expired optimistic closing/quitting badges.
				now := time.Now()
				for wid, ts := range cur.appClosingWinIDs {
					if now.Sub(ts) > 6*time.Second {
						delete(cur.appClosingWinIDs, wid)
					}
				}
				for pid, ts := range cur.appQuittingPIDs {
					if now.Sub(ts) > 60*time.Second {
						delete(cur.appQuittingPIDs, pid)
					}
				}
				// Snug Desk.followReplacement: keep polling for cold-start replacement
				// windows even while App Library is visible!
				if !cur.busy && cur.appReplacePID > 0 && now.Before(cur.appReplaceUntil) {
					action = "verify_placed"
					return
				}
				if cur.appModeHome {
					if !cur.busy && !cur.appsLoading {
						action = "refresh_home"
					}
					return
				}
				verifyTick++
				if !cur.busy && cur.activeAppWindow != nil && verifyTick%2 == 0 {
					action = "verify_placed"
				}
			})
			switch action {
			case "":
				if client == nil {
					return
				}
			case "refresh_home":
				a.remoteDesktopRefreshAppLibrary()
			case "verify_placed":
				a.remoteDesktopVerifyPlacedWindow(gen, client)
			}
		}
	}()
}

// remoteDesktopVerifyPlacedWindow implements Snug Desk.verify + Desk.followReplacement:
// checks if the placed window was closed/minimized outside Kong and either follows
// a newly opened replacement window for the same PID or returns to App Library.
func (a *app) remoteDesktopVerifyPlacedWindow(gen uint64, client *kongd.Client) {
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var winOut struct {
		Windows []kongd.RemoteHostWindow `json:"windows"`
	}
	if _, err := client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); err != nil {
		return
	}
	a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.open || cur.client != client || !a.remoteDesktopIsAppMode(cur) {
			return
		}
		cur.windows = winOut.Windows

		// 1. Snug Desk.followReplacement: if a placed window disappeared outside Kong
		//    (e.g. Electron/ChatGPT cold-start splash replaced by main window), watch
		//    even while App Library is visible and auto-place the new window!
		if cur.appReplacePID > 0 {
			if time.Now().After(cur.appReplaceUntil) {
				cur.appReplacePID = 0
				cur.appReplaceKnown = nil
				return
			}
			for _, w := range winOut.Windows {
				if w.PID == cur.appReplacePID && w.IsOnScreen && !w.Minimized && w.Width >= 80 && w.Height >= 60 {
					if _, known := cur.appReplaceKnown[w.ID]; !known {
						cur.appReplacePID = 0
						cur.appReplaceKnown = nil
						a.remoteDesktopFocusAppWindow(w)
						return
					}
				}
			}
			return
		}

		// 2. Verify activeAppWindow still exists and is shown on screen (Snug Desk.verify).
		if cur.appModeHome || cur.activeAppWindow == nil {
			return
		}
		activeID := cur.activeAppWindow.ID
		activePID := cur.activeAppWindow.PID
		for _, w := range winOut.Windows {
			if w.ID == activeID {
				// Window minimized, app hidden (Cmd+H), or hidden-on-close (WeChat/Lark):
				// return to App Library while preserving activeAppWindow & restore ledger.
				if w.Minimized || !w.IsOnScreen {
					a.remoteDesktopOpenAppLibrary(cur)
				}
				return
			}
		}

		// Window disappeared outside Kong: start 10s replacement watch (Snug Desk.replaceWait = 10s)
		// and show App Library meanwhile.
		// If it was a .workspace zoomable app (VS Code / Cursor) with zoom > 0,
		// surface Snug's zoomLeftBehind notice (LeftBehindLedger.add).
		closedApp := cur.activeAppWindow.AppName
		closedBundle := cur.activeAppWindow.BundleID
		closedZoom := cur.activeAppZoom
		known := make(map[uint32]struct{})
		for _, w := range winOut.Windows {
			if w.PID == activePID {
				known[w.ID] = struct{}{}
			}
		}
		known[activeID] = struct{}{}
		cur.activeAppWindow = nil
		cur.activeAppZoom = 0
		cur.activeAppZoomable = false
		cur.activeAppWidth = 0
		a.remoteDesktopOpenAppLibrary(cur)
		cur.appReplacePID = activePID
		cur.appReplaceKnown = known
		cur.appReplaceUntil = time.Now().Add(10 * time.Second)
		if closedZoom > 0 && rdIsWorkspaceZoomApp(closedBundle) {
			tx := a.msg()
			remoteDesktopSetAppNotice(
				cur,
				"zoom_left_behind",
				fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindTitle(), closedApp),
				fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindDetail(), closedZoom),
				0,
				closedApp,
			)
		}
	})
}

func rdWindowsEqual(a, b []kongd.RemoteHostWindow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func rdAppsEqual(a, b []kongd.RemoteHostApp) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].BundleID != b[i].BundleID ||
			a[i].Path != b[i].Path ||
			a[i].Running != b[i].Running ||
			a[i].PID != b[i].PID ||
			a[i].SearchKey != b[i].SearchKey ||
			len(a[i].IconPNG) != len(b[i].IconPNG) {
			return false
		}
	}
	return true
}

// rdSnapshotAppOrder captures or updates the locked visual order of running
// apps and their windows while the App Library stays open (Snug AppList.keepingOrder).
func rdUpdateAppOrderLock(st *remoteDesktopState, reorder bool) {
	if st == nil {
		return
	}
	groups := rdGroupRunningWindowsOrdered(st.windows, st.remoteApps, "", st.appShownOrder, st.appShownWinOrder, !reorder && st.appOrderLocked)
	order := make([]string, 0, len(groups))
	winOrder := make(map[string][]uint32, len(groups))
	for _, g := range groups {
		order = append(order, g.key)
		ids := make([]uint32, 0, len(g.windows))
		for _, w := range g.windows {
			ids = append(ids, w.ID)
		}
		winOrder[g.key] = ids
	}
	st.appShownOrder = order
	st.appShownWinOrder = winOrder
	st.appOrderLocked = true
}

func (a *app) remoteDesktopRefreshAppLibrary() {
	st := a.remoteDesktopState()
	if st.client == nil || st.appsLoading {
		return
	}
	client := st.client
	gen := st.gen
	beforeForget := st.appForgetGen
	reorder := !st.appOrderLocked
	st.appsLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var winOut struct {
			Windows []kongd.RemoteHostWindow `json:"windows"`
		}
		var appOut struct {
			Apps []kongd.RemoteHostApp `json:"apps"`
		}
		_, winErr := client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
		_, appErr := client.Call(ctx, "remotehost.apps", map[string]any{}, &appOut)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.appsLoading = false
			if winErr == nil || appErr == nil {
				cur.appsLoaded = true
			}
			// Discard stale refresh snapshots if a local close/quit/reset occurred mid-flight
			// (Snug AppCatalog forgotten counter).
			if cur.appForgetGen != beforeForget {
				return
			}
			changed := false
			if winErr == nil && (len(winOut.Windows) > 0 || cur.windows == nil || len(cur.windows) > 0) {
				if !rdWindowsEqual(cur.windows, winOut.Windows) {
					cur.windows = winOut.Windows
					changed = true
				}
			}
			if appErr == nil && (len(appOut.Apps) > 0 || cur.remoteApps == nil) {
				if !rdAppsEqual(cur.remoteApps, appOut.Apps) {
					cur.remoteApps = appOut.Apps
					changed = true
				}
			}
			// Clear activeAppWindow if it was closed on the host.
			if cur.activeAppWindow != nil && winErr == nil {
				found := false
				for _, w := range cur.windows {
					if w.ID == cur.activeAppWindow.ID {
						if *cur.activeAppWindow != w {
							changed = true
						}
						wCopy := w
						cur.activeAppWindow = &wCopy
						found = true
						break
					}
				}
				if !found {
					closedApp := cur.activeAppWindow.AppName
					closedBundle := cur.activeAppWindow.BundleID
					closedZoom := cur.activeAppZoom
					_, wasClosing := cur.appClosingWinIDs[cur.activeAppWindow.ID]
					_, wasQuitting := cur.appQuittingPIDs[cur.activeAppWindow.PID]
					cur.activeAppWindow = nil
					cur.activeAppZoom = 0
					cur.activeAppZoomable = false
					cur.activeAppWidth = 0
					if !wasClosing && !wasQuitting && closedZoom > 0 && rdIsWorkspaceZoomApp(closedBundle) {
						tx := a.msg()
						remoteDesktopSetAppNotice(
							cur,
							"zoom_left_behind",
							fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindTitle(), closedApp),
							fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindDetail(), closedZoom),
							0,
							closedApp,
						)
					}
					changed = true
				}
			}
			// Reconcile optimistic closing / quitting trackers against live host state.
			if winErr == nil && len(cur.appClosingWinIDs) > 0 {
				liveWin := make(map[uint32]bool, len(cur.windows))
				for _, w := range cur.windows {
					liveWin[w.ID] = true
				}
				for wid := range cur.appClosingWinIDs {
					if !liveWin[wid] {
						delete(cur.appClosingWinIDs, wid)
					}
				}
			}
			if appErr == nil && len(cur.appQuittingPIDs) > 0 {
				livePID := make(map[int]bool, len(cur.remoteApps))
				for _, ap := range cur.remoteApps {
					if ap.Running && ap.PID > 0 {
						livePID[ap.PID] = true
					}
				}
				for pid := range cur.appQuittingPIDs {
					if !livePID[pid] {
						delete(cur.appQuittingPIDs, pid)
					}
				}
			}
			if cur.appModeHome {
				rdUpdateAppOrderLock(cur, reorder)
			}
			if changed {
				a.invalidateAllWindows()
			}
		})
	}()
}

// rdScreenFitWidth computes the narrowest stepped virtual display width that
// fits a window enforcing a minimum width or height, matching Snug ScreenFit.width(toFit:in:at:).
func rdScreenFitWidth(actualW, actualH, areaW, areaH, currentW int) int {
	if currentW <= 0 || areaW <= 0 || areaH <= 0 {
		return currentW
	}
	if actualW <= areaW+2 && actualH <= areaH+2 {
		return currentW
	}
	needW := float64(currentW) * float64(actualW) / float64(areaW)
	needH := float64(currentW) * float64(actualH) / float64(areaH)
	needed := math.Ceil(max(needW, needH))
	// Step in 10pt increments (Snug ScreenFit.step = 10) capped to 2x currentW and 1600.
	const step = 10
	stepped := int(math.Ceil(needed/float64(step))) * step
	maxW := min(1600, currentW*2)
	if stepped < currentW {
		stepped = currentW
	}
	if stepped > maxW {
		stepped = maxW
	}
	return stepped &^ 1
}

func rdFormatAppErrorNotice(tx locales.Messages, appName string, err error) (string, string) {
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "permission_required") || strings.Contains(msg, "permission_denied") || strings.Contains(msg, "accessibility") {
			return tx.RemoteDesktopAccessibilityNeeded(), tx.RemoteDesktopAppNoticeAccessibility()
		}
	}
	return fmt.Sprintf(tx.RemoteDesktopAppNoticeWindowUnresponsive(), appName), ""
}

// remoteDesktopReturnToPlaced implements Snug DeskSet.returnToPlaced / Desk.reveal:
// restores the placed window's stepped display width, refills/focuses it, and hides
// the App Library only once the window is ready on screen.
func (a *app) remoteDesktopReturnToPlaced() {
	st := a.remoteDesktopState()
	if st.activeAppWindow == nil {
		st.appModeHome = false
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
		return
	}
	if st.client == nil {
		st.appModeHome = false
		st.appConfirmKind = ""
		st.appConfirmKey = ""
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
		return
	}
	a.remoteDesktopFocusAppWindow(*st.activeAppWindow)
}

func (a *app) remoteDesktopFocusAppWindow(win kongd.RemoteHostWindow) {
	st := a.remoteDesktopState()
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	st.appSelectedKey = ""
	st.appReplacePID = 0
	st.appReplaceKnown = nil
	st.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	if st.client == nil || win.PID <= 0 {
		// Allow local UI focus transitions in headless tests without a live host.
		winCopy := win
		st.activeAppWindow = &winCopy
		st.activeAppZoomable = rdIsZoomableApp(win.BundleID)
		st.appModeHome = false
		st.appOrderLocked = false
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
		return
	}

	tx := a.msg()
	client := st.client
	gen := st.gen
	st.appOpGen++
	opGen := st.appOpGen
	iconKey := strings.ToLower(strings.TrimSpace(win.BundleID))
	if iconKey == "" {
		iconKey = fmt.Sprintf("pid:%d", win.PID)
	}
	title := strings.TrimSpace(win.Title)
	if strings.EqualFold(title, strings.TrimSpace(win.AppName)) {
		title = ""
	}
	// Snug Desk.place: keep App Library covered with BusyView ("Opening…") while
	// ensuring virtual display, restoring previous window, fitting, min-width stepping,
	// and applying ZoomBook auto-zoom. Reveal ONLY once the window is ready on screen!
	remoteDesktopSetAppBusy(st, win.AppName, title, tx.RemoteDesktopAppOpening(), iconKey)
	desiredBaseW, desiredBaseH := a.remoteDesktopAppModeDesiredVirtualSize(st)
	prevVDOn := st.virtualDisplayOn
	prevVDID := st.virtualDisplayID
	prevVDW := st.virtualDisplayW
	prevVDH := st.virtualDisplayH
	prevBaseW := st.virtualBaseW
	prevBaseH := st.virtualBaseH
	samePlaced := st.activeAppWindow != nil && st.activeAppWindow.ID == win.ID
	prevPlacedW := st.activeAppWidth
	canUseVirtual := st.status.RemoteDesktopControl && st.status.AccessibilityReady
	fallbackDispID := st.target.DisplayID
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()

		isCurrent := func() bool {
			ok := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				ok = cur.open && cur.gen == gen && cur.appOpGen == opGen && cur.client == client
			})
			return ok
		}

		if !canUseVirtual {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				remoteDesktopSetAppNotice(cur, "error", tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), tx.RemoteDesktopAppNoticeAccessibility(), 0, "")
			})
			return
		}

		// Step 1: Ensure mobile virtual display exists BEFORE moving/fitting any window.
		vdID := prevVDID
		curW := prevVDW
		curH := prevVDH
		baseW := prevBaseW
		baseH := prevBaseH
		if baseW <= 0 || baseH <= 0 {
			baseW, baseH = desiredBaseW, desiredBaseH
		}

		needEnsure := !prevVDOn || vdID == 0 || curW <= 0 || curH <= 0
		wantW, wantH := baseW, baseH
		if samePlaced && prevPlacedW > baseW && baseW > 0 && baseH > 0 {
			wantW = prevPlacedW
			wantH = int(math.Round(float64(wantW)*float64(baseH)/float64(baseW))) &^ 1
		}
		if !needEnsure && (absInt(curW-wantW) > 6 || absInt(curH-wantH) > 6) {
			needEnsure = true
		}

		if needEnsure {
			var vdOut struct {
				Display kongd.RemoteHostDisplay `json:"display"`
			}
			_, vdErr := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
				"width": wantW, "height": wantH, "hidpi": true,
			}, &vdOut)
			if vdErr != nil || vdOut.Display.ID == 0 {
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appOpGen != opGen {
						return
					}
					remoteDesktopClearAppBusy(cur)
					head, det := tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), ""
					if vdErr != nil {
						det = vdErr.Error()
					}
					remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
				})
				return
			}
			vdID = vdOut.Display.ID
			curW = vdOut.Display.Width
			curH = vdOut.Display.Height
			if curW <= 0 || curH <= 0 {
				curW, curH = wantW, wantH
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				cur.virtualDisplayOn = true
				cur.virtualDisplayID = vdID
				cur.virtualDisplayW = curW
				cur.virtualDisplayH = curH
				cur.virtualBaseW = baseW
				cur.virtualBaseH = baseH
				replaced := false
				for i := range cur.displays {
					if cur.displays[i].ID == vdID {
						cur.displays[i] = vdOut.Display
						replaced = true
						break
					}
				}
				if !replaced {
					cur.displays = append(cur.displays, vdOut.Display)
				}
				if cur.target.Kind != "display" || cur.target.DisplayID != vdID || cur.stream == nil {
					a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
				} else if cur.stream != nil {
					stream := cur.stream
					go func() {
						time.Sleep(120 * time.Millisecond)
						_ = stream.RequestKeyframe()
					}()
				}
			})
			// Short beat for macOS NSScreen to observe the newly active virtual display dimensions.
			time.Sleep(150 * time.Millisecond)
		} else if vdID == 0 {
			vdID = fallbackDispID
		} else {
			// Ensure live stream is attached to the virtual display.
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				if cur.target.Kind != "display" || cur.target.DisplayID != vdID || cur.stream == nil {
					a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
				}
			})
		}

		if !isCurrent() {
			return
		}

		// Step 2: Move, fit, unminimize/exit-fullscreen, and apply ZoomBook on the virtual display.
		var out struct {
			Placement kongd.RemoteHostWindowPlacement `json:"placement"`
		}
		_, err := client.Call(ctx, "remotehost.window.focus", map[string]any{
			"pid":        win.PID,
			"window_id":  win.ID,
			"display_id": vdID,
			"fit":        true,
		}, &out)
		if err != nil || !out.Placement.Fitted {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				head, det := rdFormatAppErrorNotice(tx, win.AppName, err)
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return
		}

		finalW := curW
		finalPlacement := out.Placement

		// Step 3: Snug ScreenFit — if the macOS app enforces a minimum width or height
		// larger than our mobile virtual display's usable area, step up the virtual
		// display width in-place (preserving exact aspect ratio) and refit cleanly
		// BEFORE revealing the window!
		if out.Placement.MinWidthExceeded && out.Placement.ActualWidth > 0 && curW > 0 && curH > 0 {
			areaW := out.Placement.AreaWidth
			areaH := out.Placement.AreaHeight
			if areaW <= 0 || areaH <= 0 {
				areaW, areaH = curW, curH
			}
			targetW := rdScreenFitWidth(out.Placement.ActualWidth, out.Placement.ActualHeight, areaW, areaH, curW)
			if targetW > curW+2 {
				aspect := float64(curH) / float64(curW)
				targetH := int(math.Round(float64(targetW)*aspect)) &^ 1
				if targetH < 526 {
					targetH = 526
				}
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appOpGen == opGen {
						cur.appBusyStatus = tx.RemoteDesktopAppAdjustingScreen()
					}
				})
				var stepOut struct {
					Display kongd.RemoteHostDisplay `json:"display"`
				}
				if _, stepErr := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
					"width": targetW, "height": targetH, "hidpi": true,
				}, &stepOut); stepErr == nil && stepOut.Display.ID != 0 {
					oldVD := vdID
					vdID = stepOut.Display.ID
					finalW = targetW
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.appOpGen != opGen {
							return
						}
						cur.virtualDisplayID = vdID
						cur.virtualDisplayW = targetW
						cur.virtualDisplayH = targetH
						for i := range cur.displays {
							if cur.displays[i].ID == vdID {
								cur.displays[i] = stepOut.Display
							}
						}
						if vdID != oldVD {
							a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
						} else if cur.stream != nil {
							stream := cur.stream
							go func() {
								time.Sleep(120 * time.Millisecond)
								_ = stream.RequestKeyframe()
							}()
						}
					})
					time.Sleep(260 * time.Millisecond)
					if !isCurrent() {
						return
					}
					var refitOut struct {
						Placement kongd.RemoteHostWindowPlacement `json:"placement"`
					}
					if _, rErr := client.Call(ctx, "remotehost.window.focus", map[string]any{
						"pid":        win.PID,
						"window_id":  win.ID,
						"display_id": vdID,
						"fit":        true,
					}, &refitOut); rErr == nil && refitOut.Placement.Fitted {
						finalPlacement = refitOut.Placement
					}
				}
			}
		}

		// Step 4: Reveal the crisp, mobile-adapted window on screen!
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appOpGen != opGen {
				return
			}
			winCopy := win
			if finalPlacement.WindowID != 0 {
				winCopy.ID = finalPlacement.WindowID
			}
			if finalPlacement.ActualWidth > 0 && finalPlacement.ActualHeight > 0 {
				winCopy.Width = finalPlacement.ActualWidth
				winCopy.Height = finalPlacement.ActualHeight
			}
			cur.activeAppWindow = &winCopy
			cur.activeAppZoom = finalPlacement.ZoomSteps
			cur.activeAppZoomable = finalPlacement.Zoomable || rdIsZoomableApp(winCopy.BundleID)
			cur.activeAppWidth = finalW
			cur.appModeHome = false
			cur.appOrderLocked = false
			cur.appModeUsed = true
			remoteDesktopClearAppBusy(cur)
			if cur.leaseID == "" && a.remoteDesktopCanAutoAcquire(cur) {
				a.remoteDesktopAcquireControl()
			}
			if finalW > baseW+2 {
				a.remoteDesktopShowToast(tx.RemoteDesktopAppToastMinWidthFit())
			}
		})
	}()
}

// remoteDesktopOpenRemoteApp implements Snug AppList.action + DeskSet.openWindow:
// if already running with a standard window, immediately pulls its frontmost window;
// otherwise launches/reopens the app, polls every 150ms (up to 30s cold start / 10s
// already running) for a newly shown window, and fits it onto the mobile virtual display.
func (a *app) remoteDesktopOpenRemoteApp(appEntry kongd.RemoteHostApp) {
	st := a.remoteDesktopState()
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	st.appReplacePID = 0
	st.appReplaceKnown = nil
	st.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	for _, w := range st.windows {
		if (appEntry.PID > 0 && w.PID == appEntry.PID) ||
			(appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) {
			if w.Width >= 80 && w.Height >= 60 {
				a.remoteDesktopFocusAppWindow(w)
				return
			}
		}
	}
	if st.client == nil {
		return
	}
	tx := a.msg()
	client := st.client
	gen := st.gen
	st.appOpGen++
	opGen := st.appOpGen
	iconKey := strings.ToLower(strings.TrimSpace(appEntry.BundleID))
	if iconKey == "" {
		iconKey = strings.ToLower(strings.TrimSpace(appEntry.Name))
	}
	remoteDesktopSetAppBusy(st, appEntry.Name, "", tx.RemoteDesktopAppOpening(), iconKey)
	waitLimit := 30 * time.Second
	if appEntry.Running {
		waitLimit = 10 * time.Second
	}
	a.invalidateAllWindows()

	go func() {
		// Snapshot currently on-screen windows of this app BEFORE opening so we recognize
		// both newly created windows AND unhidden existing windows (Snug DeskSet.openWindow).
		beforeShown := map[uint32]bool{}
		{
			bCtx, bCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var pre struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.IsOnScreen && !w.Minimized &&
						((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
							strings.EqualFold(w.AppName, appEntry.Name)) {
						beforeShown[w.ID] = true
					}
				}
			}
			bCancel()
		}

		openCtx, openCancel := context.WithTimeout(context.Background(), 12*time.Second)
		_, openErr := client.Call(openCtx, "remotehost.app.open", map[string]any{
			"bundle_id": appEntry.BundleID,
			"path":      appEntry.Path,
		}, nil)
		openCancel()
		if openErr != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeOpenFailed(), appEntry.Name), "", 0, "")
			})
			return
		}

		deadline := time.Now().Add(waitLimit)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			stillCurrent := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				stillCurrent = cur.open && cur.gen == gen && cur.appOpGen == opGen && cur.client == client
			})
			if !stillCurrent {
				return
			}
			pCtx, pCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var winOut struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
			pCancel()
			if wErr != nil {
				continue
			}
			var matched *kongd.RemoteHostWindow
			for i := range winOut.Windows {
				w := winOut.Windows[i]
				if w.Width < 80 || w.Height < 60 || w.Minimized {
					continue
				}
				if !((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
					strings.EqualFold(w.AppName, appEntry.Name)) {
					continue
				}
				if len(beforeShown) == 0 || !beforeShown[w.ID] {
					wCopy := w
					matched = &wCopy
					break
				}
			}
			if matched != nil {
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appOpGen != opGen {
						return
					}
					cur.windows = winOut.Windows
					a.remoteDesktopFocusAppWindow(*matched)
				})
				return
			}
		}

		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), appEntry.Name), "", 0, "")
		})
		a.remoteDesktopRefreshAppLibrary()
	}()
}

// remoteDesktopNewAppWindow implements Snug DeskSet.newWindow: inspects the app's
// menu bar for New Window, polls up to 10s for the newly created window, and
// immediately fits it onto the mobile virtual display.
func (a *app) remoteDesktopNewAppWindow(grp rdRunningAppGroup) {
	st := a.remoteDesktopState()
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	st.appReplacePID = 0
	st.appReplaceKnown = nil
	st.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	if st.client == nil || grp.pid <= 0 {
		return
	}
	tx := a.msg()
	client := st.client
	gen := st.gen
	st.appOpGen++
	opGen := st.appOpGen
	remoteDesktopSetAppBusy(st, grp.appName, "", tx.RemoteDesktopAppOpening(), grp.key)
	a.invalidateAllWindows()

	go func() {
		beforeShown := map[uint32]bool{}
		{
			bCtx, bCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var pre struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.PID == grp.pid && w.IsOnScreen && !w.Minimized {
						beforeShown[w.ID] = true
					}
				}
			}
			bCancel()
		}

		actCtx, actCancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, actErr := client.Call(actCtx, "remotehost.window.action", map[string]any{
			"pid":       grp.pid,
			"window_id": uint32(0),
			"action":    "new_window",
		}, nil)
		actCancel()
		if actErr != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				head := fmt.Sprintf(tx.RemoteDesktopAppNoticeNoNewWindow(), grp.appName)
				det := ""
				if strings.Contains(strings.ToLower(actErr.Error()), "permission") {
					head, det = rdFormatAppErrorNotice(tx, grp.appName, actErr)
				}
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return
		}

		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			stillCurrent := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				stillCurrent = cur.open && cur.gen == gen && cur.appOpGen == opGen && cur.client == client
			})
			if !stillCurrent {
				return
			}
			pCtx, pCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var winOut struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
			pCancel()
			if wErr != nil {
				continue
			}
			for i := range winOut.Windows {
				w := winOut.Windows[i]
				if w.PID == grp.pid && !w.Minimized && w.Width >= 80 && w.Height >= 60 && !beforeShown[w.ID] {
					matched := w
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.appOpGen != opGen {
							return
						}
						cur.windows = winOut.Windows
						a.remoteDesktopFocusAppWindow(matched)
					})
					return
				}
			}
		}

		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), grp.appName), "", 0, "")
		})
		a.remoteDesktopRefreshAppLibrary()
	}()
}

// remoteDesktopForgetWindow optimistically removes a closed window from the
// library and bumps appForgetGen so stale in-flight refreshes cannot resurrect it.
func remoteDesktopForgetWindow(st *remoteDesktopState, windowID uint32) {
	if st == nil || windowID == 0 {
		return
	}
	st.appForgetGen++
	filtered := make([]kongd.RemoteHostWindow, 0, len(st.windows))
	for _, w := range st.windows {
		if w.ID != windowID {
			filtered = append(filtered, w)
		}
	}
	st.windows = filtered
	if st.activeAppWindow != nil && st.activeAppWindow.ID == windowID {
		st.activeAppWindow = nil
	}
}

// remoteDesktopForgetApp optimistically removes a quit app's windows and clears
// its running flag while bumping appForgetGen (Snug AppCatalog.forget).
func remoteDesktopForgetApp(st *remoteDesktopState, pid int) {
	if st == nil || pid <= 0 {
		return
	}
	st.appForgetGen++
	filtered := make([]kongd.RemoteHostWindow, 0, len(st.windows))
	for _, w := range st.windows {
		if w.PID != pid {
			filtered = append(filtered, w)
		}
	}
	st.windows = filtered
	for i := range st.remoteApps {
		if st.remoteApps[i].PID == pid {
			st.remoteApps[i].Running = false
			st.remoteApps[i].PID = 0
		}
	}
	if st.activeAppWindow != nil && st.activeAppWindow.PID == pid {
		st.activeAppWindow = nil
	}
}

func (a *app) remoteDesktopRunWindowAction(pid int, windowID uint32, action string) {
	st := a.remoteDesktopState()
	st.appConfirmKind = ""
	st.appConfirmKey = ""
	remoteDesktopClearAppNotice(st)
	tx := a.msg()
	gen := st.gen

	appName := ""
	wasOnScreen := false
	for _, w := range st.windows {
		if (windowID != 0 && w.ID == windowID) || (windowID == 0 && w.PID == pid) {
			if appName == "" {
				appName = w.AppName
			}
			if windowID != 0 && w.ID == windowID {
				wasOnScreen = w.IsOnScreen
			}
		}
	}
	if appName == "" {
		for _, ap := range st.remoteApps {
			if ap.PID == pid {
				appName = ap.Name
				break
			}
		}
	}
	if appName == "" {
		appName = "App"
	}

	prevActive := st.activeAppWindow
	prevZoom := st.activeAppZoom
	prevZoomable := st.activeAppZoomable
	prevWidth := st.activeAppWidth

	switch action {
	case "put_back":
		if st.activeAppWindow != nil && (windowID == 0 || st.activeAppWindow.ID == windowID) {
			st.activeAppWindow = nil
			st.activeAppZoom = 0
			st.activeAppZoomable = false
			st.activeAppWidth = 0
		}
	case "zoom_in":
		if st.activeAppZoom < 8 {
			st.activeAppZoom++
		}
	case "zoom_out":
		if st.activeAppZoom > -4 {
			st.activeAppZoom--
		}
	case "zoom_reset":
		st.activeAppZoom = 0
	case "close":
		// Snug DeskSet.close: keep the row visible with "Closing…" until confirmed closed!
		if st.appClosingWinIDs == nil {
			st.appClosingWinIDs = map[uint32]time.Time{}
		}
		if windowID != 0 {
			st.appClosingWinIDs[windowID] = time.Now()
		}
	case "quit":
		// Snug DeskSet.quit: keep the card visible with "Quitting…" until confirmed gone or stalled!
		if st.appQuittingPIDs == nil {
			st.appQuittingPIDs = map[int]time.Time{}
		}
		if pid > 0 {
			st.appQuittingPIDs[pid] = time.Now()
		}
	case "force_quit":
		delete(st.appQuittingPIDs, pid)
	}
	a.invalidateAllWindows()
	if st.client == nil || pid <= 0 {
		if action == "close" && windowID != 0 {
			delete(st.appClosingWinIDs, windowID)
			remoteDesktopForgetWindow(st, windowID)
		} else if action == "quit" || action == "force_quit" {
			delete(st.appQuittingPIDs, pid)
			remoteDesktopForgetApp(st, pid)
		} else if action == "put_back" {
			a.remoteDesktopShowToast(tx.RemoteDesktopAppToastRestored())
		}
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       pid,
			"window_id": windowID,
			"action":    action,
		}, nil)
		cancel()

		if err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				switch action {
				case "close":
					delete(cur.appClosingWinIDs, windowID)
				case "quit":
					delete(cur.appQuittingPIDs, pid)
				case "zoom_in", "zoom_out", "zoom_reset":
					// Snug Desk.changeZoom: roll back optimistic zoom step on host failure.
					cur.activeAppZoom = prevZoom
				case "put_back":
					// Snug Desk.putBackPlaced: keep window marked placed if host could not restore it.
					if prevActive != nil && cur.activeAppWindow == nil {
						cur.activeAppWindow = prevActive
						cur.activeAppZoom = prevZoom
						cur.activeAppZoomable = prevZoomable
						cur.activeAppWidth = prevWidth
					}
				}
				head, det := rdFormatAppErrorNotice(tx, appName, err)
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return
		}

		switch action {
		case "close":
			// Snug RequestWatcher.awaitAnswer: poll every 250ms up to 5s; if an
			// AXDialog/AXSheet ("Save changes?") appears on this PID, immediately
			// reveal the virtual display so the user can answer it, pause timeout
			// while asking, then wait 2s answerGrace after dismissal (done vs canceled).
			deadline := time.Now().Add(5 * time.Second)
			var askedID uint32
			var answeredAt time.Time
			for {
				time.Sleep(250 * time.Millisecond)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var winOut struct {
					Windows []kongd.RemoteHostWindow `json:"windows"`
				}
				_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
				pCancel()
				if wErr != nil {
					if askedID == 0 && time.Now().After(deadline) {
						break
					}
					continue
				}
				stillOpen := false
				var askingWin *kongd.RemoteHostWindow
				for i := range winOut.Windows {
					w := winOut.Windows[i]
					if w.ID == windowID {
						// Apps like WeChat/Lark hide on close instead of destroying the window.
						if !wasOnScreen || w.IsOnScreen {
							stillOpen = true
						}
					}
					if w.PID == pid && w.Asking && askingWin == nil {
						wCopy := w
						askingWin = &wCopy
					}
				}
				if !stillOpen {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appClosingWinIDs, windowID)
						wasActive := cur.activeAppWindow != nil && cur.activeAppWindow.ID == windowID
						remoteDesktopForgetWindow(cur, windowID)
						if wasActive {
							cur.activeAppZoom = 0
							cur.activeAppZoomable = false
							cur.activeAppWidth = 0
						}
					})
					return
				}
				if askingWin != nil {
					answeredAt = time.Time{}
					if askingWin.ID != askedID {
						askedID = askingWin.ID
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.appModeHome {
								cur.appModeHome = false
								a.syncRemoteDesktopNativeInteraction()
							}
							a.remoteDesktopShowToast(fmt.Sprintf(tx.RemoteDesktopAppDialogToast(), appName))
						})
					}
					continue
				}
				if askedID != 0 {
					if answeredAt.IsZero() {
						answeredAt = time.Now()
					}
					if time.Since(answeredAt) >= 2*time.Second {
						// User clicked Cancel in the confirmation dialog -> clear Closing cleanly.
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							delete(cur.appClosingWinIDs, windowID)
						})
						return
					}
					continue
				}
				if time.Now().After(deadline) {
					break
				}
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appClosingWinIDs, windowID)
				remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeWindowUnresponsive(), appName), "", 0, "")
			})

		case "quit":
			// Snug RequestWatcher + DeskSet.watchQuit: poll up to 10s while watching
			// for Save/Confirm dialogs (AXDialog/AXSheet). Reveal dialog immediately on
			// the virtual display; if dismissed with Cancel, clear Quitting without
			// falsely flagging Quit Stalled.
			deadline := time.Now().Add(10 * time.Second)
			var askedID uint32
			var answeredAt time.Time
			for {
				time.Sleep(300 * time.Millisecond)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var appOut struct {
					Apps []kongd.RemoteHostApp `json:"apps"`
				}
				_, aErr := client.Call(pCtx, "remotehost.apps", map[string]any{}, &appOut)
				var winOut struct {
					Windows []kongd.RemoteHostWindow `json:"windows"`
				}
				_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
				pCancel()
				if aErr != nil {
					if askedID == 0 && time.Now().After(deadline) {
						break
					}
					continue
				}
				stillRunning := false
				for _, ap := range appOut.Apps {
					if ap.Running && ap.PID == pid {
						stillRunning = true
						break
					}
				}
				if !stillRunning {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appQuittingPIDs, pid)
						if cur.appNoticeKind == "quit_stalled" && cur.appNoticePID == pid {
							remoteDesktopClearAppNotice(cur)
						}
						if cur.activeAppWindow != nil && cur.activeAppWindow.PID == pid {
							cur.activeAppZoom = 0
							cur.activeAppZoomable = false
							cur.activeAppWidth = 0
						}
						remoteDesktopForgetApp(cur, pid)
					})
					return
				}
				var askingWin *kongd.RemoteHostWindow
				if wErr == nil {
					for i := range winOut.Windows {
						if winOut.Windows[i].PID == pid && winOut.Windows[i].Asking {
							wCopy := winOut.Windows[i]
							askingWin = &wCopy
							break
						}
					}
				}
				if askingWin != nil {
					answeredAt = time.Time{}
					if askingWin.ID != askedID {
						askedID = askingWin.ID
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.appModeHome {
								cur.appModeHome = false
								a.syncRemoteDesktopNativeInteraction()
							}
							a.remoteDesktopShowToast(fmt.Sprintf(tx.RemoteDesktopAppDialogToast(), appName))
						})
					}
					continue
				}
				if askedID != 0 {
					if answeredAt.IsZero() {
						answeredAt = time.Now()
					}
					if time.Since(answeredAt) >= 2*time.Second {
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							delete(cur.appQuittingPIDs, pid)
						})
						return
					}
					continue
				}
				if time.Now().After(deadline) {
					break
				}
			}
			// Snug DeskSet.watchQuit: after 10s without exit, offer Force Quit in NoticeBanner
			// and keep checking for 60s in case a large app finishes exiting on its own.
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appQuittingPIDs, pid)
				remoteDesktopSetAppNotice(
					cur,
					"quit_stalled",
					fmt.Sprintf(tx.RemoteDesktopAppNoticeQuitStalled(), appName),
					tx.RemoteDesktopAppNoticeQuitStalledDetail(),
					pid,
					appName,
				)
			})
			followUntil := time.Now().Add(60 * time.Second)
			for time.Now().Before(followUntil) {
				time.Sleep(1 * time.Second)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var appOut struct {
					Apps []kongd.RemoteHostApp `json:"apps"`
				}
				_, aErr := client.Call(pCtx, "remotehost.apps", map[string]any{}, &appOut)
				pCancel()
				if aErr != nil {
					continue
				}
				stillRunning := false
				for _, ap := range appOut.Apps {
					if ap.Running && ap.PID == pid {
						stillRunning = true
						break
					}
				}
				if !stillRunning {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appQuittingPIDs, pid)
						if cur.appNoticeKind == "quit_stalled" && cur.appNoticePID == pid {
							remoteDesktopClearAppNotice(cur)
						}
						remoteDesktopForgetApp(cur, pid)
					})
					return
				}
			}

		case "force_quit":
			time.Sleep(350 * time.Millisecond)
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appQuittingPIDs, pid)
				if cur.appNoticeKind == "quit_stalled" && cur.appNoticePID == pid {
					remoteDesktopClearAppNotice(cur)
				}
				remoteDesktopForgetApp(cur, pid)
			})
			a.remoteDesktopRefreshAppLibrary()

		case "put_back":
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				a.remoteDesktopShowToast(tx.RemoteDesktopAppToastRestored())
				if cur.virtualDisplayOn && cur.virtualDisplayID != 0 && cur.client != nil &&
					cur.virtualBaseW > 0 && cur.virtualBaseH > 0 &&
					(absInt(cur.virtualDisplayW-cur.virtualBaseW) > 8 || absInt(cur.virtualDisplayH-cur.virtualBaseH) > 8) {
					cur.virtualResizeGen++
					rGen := cur.virtualResizeGen
					a.remoteDesktopResizeVirtualDisplay(cur.gen, rGen, cur.virtualBaseW, cur.virtualBaseH)
				}
			})
			time.Sleep(350 * time.Millisecond)
			a.remoteDesktopRefreshAppLibrary()
		}
	}()
}

func (a *app) remoteDesktopRestoreAppWindows(showToast bool) {
	st := a.remoteDesktopState()
	st.appModeUsed = false
	st.activeAppWindow = nil
	if showToast {
		a.remoteDesktopShowToast(a.msg().RemoteDesktopAppToastRestored())
	}
	if st.client == nil {
		a.invalidateAllWindows()
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
	}()
}

// Snug CropGeometry (1:1 port of SnugCore/Screens/CropGeometry.swift):
// normalized 0..1 selection rect, 8 interactive handles (4 corners + 4 edges),
// aspect-fitted preview calculation, and lossless PNG cropping.
type rdCropHandle int

const (
	rdCropHandleNone rdCropHandle = iota
	rdCropHandleTopLeft
	rdCropHandleTop
	rdCropHandleTopRight
	rdCropHandleLeft
	rdCropHandleRight
	rdCropHandleBottomLeft
	rdCropHandleBottom
	rdCropHandleBottomRight
)

type rdCropRect struct {
	X, Y, W, H float64
}

func rdCropFittedRect(imgW, imgH float64, area rdCropRect) rdCropRect {
	if imgW <= 0 || imgH <= 0 || area.W <= 0 || area.H <= 0 {
		return rdCropRect{}
	}
	scale := math.Min(area.W/imgW, area.H/imgH)
	w := imgW * scale
	h := imgH * scale
	return rdCropRect{
		X: area.X + (area.W-w)*0.5,
		Y: area.Y + (area.H-h)*0.5,
		W: w,
		H: h,
	}
}

func rdCropUnitRect(r, shown rdCropRect) rdCropRect {
	if shown.W <= 0 || shown.H <= 0 {
		return rdCropRect{X: 0, Y: 0, W: 1, H: 1}
	}
	return rdCropRect{
		X: (r.X - shown.X) / shown.W,
		Y: (r.Y - shown.Y) / shown.H,
		W: r.W / shown.W,
		H: r.H / shown.H,
	}
}

func rdCropViewRect(unit, shown rdCropRect) rdCropRect {
	return rdCropRect{
		X: shown.X + unit.X*shown.W,
		Y: shown.Y + unit.Y*shown.H,
		W: unit.W * shown.W,
		H: unit.H * shown.H,
	}
}

func rdCropPixelRect(unit rdCropRect, imgW, imgH int) image.Rectangle {
	if imgW <= 0 || imgH <= 0 {
		return image.Rectangle{}
	}
	x0 := math.Max(0, math.Min(1, unit.X))
	y0 := math.Max(0, math.Min(1, unit.Y))
	x1 := math.Max(0, math.Min(1, unit.X+unit.W))
	y1 := math.Max(0, math.Min(1, unit.Y+unit.H))
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	minX := int(math.Round(x0 * float64(imgW)))
	minY := int(math.Round(y0 * float64(imgH)))
	maxX := int(math.Round(x1 * float64(imgW)))
	maxY := int(math.Round(y1 * float64(imgH)))
	if maxX > imgW {
		maxX = imgW
	}
	if maxY > imgH {
		maxY = imgH
	}
	if maxX <= minX || maxY <= minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

func rdCropHitHandle(px, py float64, sel rdCropRect, radius float64) rdCropHandle {
	if px < sel.X-radius || px > sel.X+sel.W+radius || py < sel.Y-radius || py > sel.Y+sel.H+radius {
		return rdCropHandleNone
	}
	nearer := func(v, lo, hi float64) int {
		dLo := math.Abs(v - lo)
		dHi := math.Abs(v - hi)
		if math.Min(dLo, dHi) > radius {
			return 0
		}
		if dLo <= dHi {
			return -1
		}
		return 1
	}
	hx := nearer(px, sel.X, sel.X+sel.W)
	hy := nearer(py, sel.Y, sel.Y+sel.H)
	switch {
	case hx == -1 && hy == -1:
		return rdCropHandleTopLeft
	case hx == 1 && hy == -1:
		return rdCropHandleTopRight
	case hx == -1 && hy == 1:
		return rdCropHandleBottomLeft
	case hx == 1 && hy == 1:
		return rdCropHandleBottomRight
	case hx == -1 && hy == 0:
		return rdCropHandleLeft
	case hx == 1 && hy == 0:
		return rdCropHandleRight
	case hx == 0 && hy == -1:
		return rdCropHandleTop
	case hx == 0 && hy == 1:
		return rdCropHandleBottom
	default:
		return rdCropHandleNone
	}
}

func rdCropResize(start rdCropRect, handle rdCropHandle, dx, dy float64, bounds rdCropRect, minSide float64) rdCropRect {
	minX := start.X
	maxX := start.X + start.W
	minY := start.Y
	maxY := start.Y + start.H
	if minSide > bounds.W {
		minSide = bounds.W
	}
	if minSide > bounds.H {
		minSide = bounds.H
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleLeft, rdCropHandleBottomLeft:
		minX = math.Min(math.Max(start.X+dx, bounds.X), maxX-minSide)
	case rdCropHandleTopRight, rdCropHandleRight, rdCropHandleBottomRight:
		maxX = math.Max(math.Min(start.X+start.W+dx, bounds.X+bounds.W), minX+minSide)
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleTop, rdCropHandleTopRight:
		minY = math.Min(math.Max(start.Y+dy, bounds.Y), maxY-minSide)
	case rdCropHandleBottomLeft, rdCropHandleBottom, rdCropHandleBottomRight:
		maxY = math.Max(math.Min(start.Y+start.H+dy, bounds.Y+bounds.H), minY+minSide)
	}
	return rdCropRect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

func rdCropPNG(src image.Image, unit rdCropRect) ([]byte, error) {
	if src == nil {
		return nil, fmt.Errorf("no source image")
	}
	b := src.Bounds()
	rect := rdCropPixelRect(unit, b.Dx(), b.Dy())
	if rect.Empty() {
		return nil, fmt.Errorf("empty crop selection")
	}
	rect = rect.Add(b.Min)
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func remoteDesktopDismissAppScreenshot(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appShotGen++
	st.appShotPNG = nil
	st.appShotImg = nil
	st.appShotBmp = nil
	st.appShotW = 0
	st.appShotH = 0
	st.appShotCropping = false
	st.appShotNotice = ""
	st.appShotNoticeIsErr = false
	st.appShotDragHandle = rdCropHandleNone
}

func (a *app) remoteDesktopScheduleShotExpire(gen, shotGen uint64, dur time.Duration) {
	go func() {
		time.Sleep(dur)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appShotGen != shotGen || cur.appShotCropping {
				return
			}
			remoteDesktopDismissAppScreenshot(cur)
		})
	}()
}

// remoteDesktopTakeLosslessSnapshot implements Snug Screenshots.take:
// captures the placed window at native Retina resolution via remotehost.window.snapshot
// (copying the full PNG to Mac pasteboard immediately), then floats Snug's 5-second
// thumbnail preview ("Tap to crop") above the Home Bar.
func (a *app) remoteDesktopTakeLosslessSnapshot() {
	st := a.remoteDesktopState()
	if st.appShotCropping {
		return
	}
	tx := a.msg()
	if a.remoteDesktopIsAppMode(st) && st.activeAppWindow != nil && st.activeAppWindow.PID > 0 && st.activeAppWindow.ID != 0 && st.client != nil {
		client := st.client
		gen := st.gen
		pid := st.activeAppWindow.PID
		wid := st.activeAppWindow.ID
		st.appShotGen++
		shotGen := st.appShotGen
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var out struct {
				PNG []byte `json:"png"`
			}
			_, err := client.Call(ctx, "remotehost.window.snapshot", map[string]any{
				"window_id": wid,
			}, &out)
			if err != nil {
				// Graceful fallback for older hosts without remotehost.window.snapshot.
				_, fbErr := client.Call(ctx, "remotehost.window.action", map[string]any{
					"pid":       pid,
					"window_id": wid,
					"action":    "snapshot",
				}, nil)
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appShotGen != shotGen || cur.appShotCropping {
						return
					}
					if fbErr != nil {
						cur.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
						cur.appShotNoticeIsErr = true
						a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
						return
					}
					cur.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShotNoticeIsErr = false
					a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
				})
				return
			}
			img, decErr := png.Decode(bytes.NewReader(out.PNG))
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appShotGen != shotGen || cur.appShotCropping {
					return
				}
				if decErr != nil || img == nil {
					cur.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShotNoticeIsErr = false
					a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
					return
				}
				cur.appShotPNG = out.PNG
				cur.appShotImg = img
				cur.appShotBmp = ui.NewBitmap(img)
				cur.appShotW = img.Bounds().Dx()
				cur.appShotH = img.Bounds().Dy()
				cur.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
				cur.appShotCropping = false
				cur.appShotNotice = ""
				cur.appShotNoticeIsErr = false
				a.remoteDesktopScheduleShotExpire(gen, shotGen, 5*time.Second)
			})
		}()
		return
	}
	if st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" {
		a.remoteDesktopSendKeyTap("3", "cmd", "ctrl", "shift")
	}
	a.remoteDesktopShowToast(tx.RemoteDesktopAppSnapshotCopied())
}

// remoteDesktopFinishAppCrop implements Snug Screenshots.finishCrop: crops the
// lossless PNG by the normalized selection rect, replaces the Mac pasteboard
// image via the live stream, and shows Snug's 3-second "Selection copied" pill.
func (a *app) remoteDesktopFinishAppCrop() {
	st := a.remoteDesktopState()
	if !st.appShotCropping || st.appShotImg == nil {
		return
	}
	tx := a.msg()
	cropped, err := rdCropPNG(st.appShotImg, st.appShotCropRect)
	st.appShotGen++
	shotGen := st.appShotGen
	st.appShotCropping = false
	st.appShotPNG = nil
	st.appShotImg = nil
	st.appShotBmp = nil
	st.appShotDragHandle = rdCropHandleNone
	if err != nil || len(cropped) == 0 {
		st.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
		st.appShotNoticeIsErr = true
		a.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
		a.invalidateAllWindows()
		return
	}
	if st.stream != nil && st.leaseID != "" {
		stream := st.stream
		leaseID := st.leaseID
		go func() {
			_ = stream.SetClipboardImage(leaseID, cropped)
		}()
	}
	st.appShotNotice = tx.RemoteDesktopAppSnapshotCropped()
	st.appShotNoticeIsErr = false
	a.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
	a.invalidateAllWindows()
}

// renderRDSnugScreenshotOverlays renders Snug's floating screenshot thumbnail
// (above left of Home Bar), 3s result pill, or full-screen 8-handle CropView.
func (a *app) renderRDSnugScreenshotOverlays(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, safeTop, safeRight, safeBottom, safeLeft float32) {
	st := a.remoteDesktopState()
	if st.appShotCropping && st.appShotBmp != nil {
		a.renderRDSnugCropView(c, p, tx, st, safeTop, safeRight, safeBottom, safeLeft)
		return
	}
	botOffset := max(float32(52), safeBottom+48)
	if st.appShotBmp != nil {
		// Snug ScreenshotThumbnail: floating dark rounded card above left of Home Bar (5s).
		thumbBtn := ui.ButtonBase(c.Key("rd-snug-shot-thumb")).Absolute().
			Left(max(12, safeLeft+12)).Bottom(botOffset).
			Padding(8, 12, 8, 8).Radius(14).
			Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5)).
			Label(tx.RemoteDesktopAppSnapshotTapToCrop())
		thumbBtn.Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(44, 44).Radius(8).Clip().Background(ui.Hex("#000000")).Shrink(0).Children(func() {
					ui.Image(c, st.appShotBmp).Fill().Fit(ui.Cover)
				})
				ui.Column(c).Gap(2).AlignItems(ui.Start).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppSnapshotCopied()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					ui.Text(c, tx.RemoteDesktopAppSnapshotTapToCrop()).FontSize(11.5).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine()
				})
			})
		})
		thumbBtn.OnClick(func() {
			playTouchHapticSelection(c)
			st.appShotGen++ // stop 5s auto-expire while cropping
			st.appShotCropping = true
			st.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
			st.appShotDragHandle = rdCropHandleNone
			a.invalidateAllWindows()
		})
		return
	}
	if st.appShotNotice != "" {
		ui.Row(c.Key("rd-snug-shot-notice")).Absolute().Left(16).Right(16).Bottom(botOffset).Justify(ui.Center).Children(func() {
			dotCol := p.Success
			if st.appShotNoticeIsErr {
				dotCol = p.Danger
			}
			ui.Row(c).Padding(9, 14).Gap(8).Radius(14).AlignItems(ui.Center).
				Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(c, st.appShotNotice).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
		})
	}
}

func (a *app) renderRDSnugCropView(c *ui.Context, p uiPalette, tx locales.Messages, st *remoteDesktopState, safeTop, safeRight, safeBottom, safeLeft float32) {
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	topBarH := max(float32(52), safeTop+44)
	margin := float32(22)
	area := rdCropRect{
		X: float64(max(margin, safeLeft+margin)),
		Y: float64(topBarH + 8),
		W: float64(max(40, viewW-max(margin, safeLeft+margin)-max(margin, safeRight+margin))),
		H: float64(max(40, viewH-topBarH-8-max(margin, safeBottom+margin))),
	}
	shown := rdCropFittedRect(float64(st.appShotW), float64(st.appShotH), area)
	st.appShotShownRect = shown
	sel := rdCropViewRect(st.appShotCropRect, shown)

	ui.Box(c.Key("rd-snug-crop-root")).Absolute().Fill().Background(ui.Hex("#000000")).Children(func() {
		// Drag-handle & background input sink sits behind the top bar so Cancel/Done remain clickable.
		ui.Box(c.Key("rd-crop-gesture")).Absolute().Fill().HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				h := rdCropHitHandle(float64(ev.X), float64(ev.Y), sel, 34)
				if h != rdCropHandleNone {
					st.appShotDragHandle = h
					st.appShotDragStart = sel
					st.appShotDragOriginX = ev.X
					st.appShotDragOriginY = ev.Y
					return true
				}
				return true
			case ui.InputPointerMove:
				if st.appShotDragHandle == rdCropHandleNone {
					return false
				}
				dx := float64(ev.X - st.appShotDragOriginX)
				dy := float64(ev.Y - st.appShotDragOriginY)
				moved := rdCropResize(st.appShotDragStart, st.appShotDragHandle, dx, dy, st.appShotShownRect, 44)
				st.appShotCropRect = rdCropUnitRect(moved, st.appShotShownRect)
				a.invalidateAllWindows()
				return true
			case ui.InputPointerUp:
				if st.appShotDragHandle != rdCropHandleNone {
					st.appShotDragHandle = rdCropHandleNone
					return true
				}
			}
			return false
		})
		// Fitted full screenshot image.
		ui.Box(c.Key("rd-crop-img")).Absolute().
			Left(float32(shown.X)).Top(float32(shown.Y)).
			Size(float32(shown.W), float32(shown.H)).Children(func() {
			ui.Image(c, st.appShotBmp).Fill().Fit(ui.FillBox)
		})

		// 4 dimmed surround masks outside selection rect (Snug CropView 0.55 black).
		dim := ui.RGBA(0, 0, 0, 0.56)
		sx, sy, sw, sh := float32(sel.X), float32(sel.Y), float32(sel.W), float32(sel.H)
		if sy > 0 {
			ui.Box(c).Absolute().Left(0).Top(0).Size(viewW, sy).Background(dim)
		}
		if botY := sy + sh; botY < viewH {
			ui.Box(c).Absolute().Left(0).Top(botY).Size(viewW, viewH-botY).Background(dim)
		}
		if sx > 0 {
			ui.Box(c).Absolute().Left(0).Top(sy).Size(sx, sh).Background(dim)
		}
		if rightX := sx + sw; rightX < viewW {
			ui.Box(c).Absolute().Left(rightX).Top(sy).Size(viewW-rightX, sh).Background(dim)
		}

		// Crisp white selection outline + 8 corner/edge drag handles (Snug CropView.handles).
		ui.Box(c.Key("rd-crop-border")).Absolute().Left(sx).Top(sy).Size(sw, sh).
			Border(1.5, ui.RGBA(255, 255, 255, 0.9))

		arm := min(float32(20), min(sw/3, sh/3))
		thick := float32(3.5)
		white := ui.Hex("#FFFFFF")
		// 4 L-shaped corners.
		ui.Box(c).Absolute().Left(sx-1).Top(sy-1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy-1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-arm+1).Top(sy-1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy-1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+sh-thick+1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+sh-arm+1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-arm+1).Top(sy+sh-thick+1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy+sh-arm+1).Size(thick, arm).Radius(1.5).Background(white)
		// 4 edge midpoint ticks.
		tick := min(float32(20), sw/4)
		ui.Box(c).Absolute().Left(sx+(sw-tick)/2).Top(sy-1).Size(tick, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+(sw-tick)/2).Top(sy+sh-thick+1).Size(tick, thick).Radius(1.5).Background(white)
		tickV := min(float32(20), sh/4)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+(sh-tickV)/2).Size(thick, tickV).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy+(sh-tickV)/2).Size(thick, tickV).Radius(1.5).Background(white)

		// Top bar: Cancel (left) and Done (right).
		ui.Row(c.Key("rd-crop-topbar")).Absolute().Left(0).Right(0).Top(0).Height(topBarH).
			Padding(max(8, safeTop+4), max(16, safeRight+16), 4, max(16, safeLeft+16)).
			AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("rd-crop-cancel")).Height(36).Padding(0, 12).Radius(10).Center().
				Label(tx.RemoteDesktopAppConfirmCancel())
			cancelBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppConfirmCancel()).FontSize(15).FontWeight(500).TextColor(white).SingleLine()
			})
			cancelBtn.OnClick(func() {
				playTouchHapticLight(c)
				st.appShotCropping = false
				st.appShotGen++
				a.remoteDesktopScheduleShotExpire(st.gen, st.appShotGen, 5*time.Second)
				a.invalidateAllWindows()
			})

			ui.Box(c).Grow(1)

			doneBtn := ui.ButtonBase(c.Key("rd-crop-done")).Height(36).Padding(0, 14).Radius(10).Center().
				Background(p.Accent).Label(tx.RemoteDesktopAppSnapshotCropDone())
			doneBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppSnapshotCropDone()).FontSize(15).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			})
			doneBtn.OnClick(func() {
				playTouchHapticSelection(c)
				a.remoteDesktopFinishAppCrop()
			})
		})
	})
}

// remoteDesktopAppIconBitmap lazily decodes and caches macOS app icon PNG bytes.
func (a *app) remoteDesktopAppIconBitmap(st *remoteDesktopState, key string, raw []byte) *ui.Bitmap {
	if len(raw) == 0 || key == "" {
		return nil
	}
	if st.appIconCache == nil {
		st.appIconCache = map[string]*ui.Bitmap{}
	}
	if bmp, ok := st.appIconCache[key]; ok {
		return bmp
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		st.appIconCache[key] = nil
		return nil
	}
	bmp := ui.NewBitmap(img)
	st.appIconCache[key] = bmp
	return bmp
}

func rdMonogramColor(sp rdAppModePalette, name string) ui.Color {
	if len(sp.monogramTheme) == 0 {
		return sp.tint
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	return sp.monogramTheme[int(h.Sum32())%len(sp.monogramTheme)]
}

func snugFirstGlyph(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "?"
	}
	r, _ := utf8.DecodeRuneInString(s)
	return strings.ToUpper(string(r))
}

func renderSnugAppIcon(c *ui.Context, sp rdAppModePalette, name string, bmp *ui.Bitmap, size float32) {
	if bmp != nil {
		// Real macOS app icons already carry native squircle shape and alpha shadow.
		ui.Box(c).Size(size, size).Shrink(0).Center().Children(func() {
			ui.Image(c, bmp).Fill().Fit(ui.Contain)
		})
		return
	}
	radius := size * 0.225
	bg := rdMonogramColor(sp, name)
	ui.Box(c).Size(size, size).Radius(radius).Shrink(0).Center().
		Background(bg).Border(0.5, sp.sep).Children(func() {
		ui.Text(c, snugFirstGlyph(name)).FontSize(size * 0.45).FontWeight(700).TextColor(sp.tintOnSolid).SingleLine()
	})
}

type rdRunningAppGroup struct {
	key       string
	appName   string
	bundleID  string
	path      string
	pid       int
	searchKey string
	iconPNG   []byte
	windows   []kongd.RemoteHostWindow
}

// rdCanQuitApp matches Snug AppList.canQuit: Finder has no Quit action on macOS
// (terminating it removes desktop icons), while Kong.app remains controllable.
func rdCanQuitApp(bundleID string) bool {
	return !strings.EqualFold(strings.TrimSpace(bundleID), "com.apple.finder")
}

func rdNormalizeSearch(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range strings.ToLower(text) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rdAppSearchScore mirrors Snug SearchKeys.score: prefix match = 2, substring = 1, none = 0.
func rdAppSearchScore(normQuery string, fields ...string) int {
	if normQuery == "" {
		return 1
	}
	best := 0
	for _, f := range fields {
		if f == "" {
			continue
		}
		norm := rdNormalizeSearch(f)
		if strings.HasPrefix(norm, normQuery) {
			return 2
		}
		// Also check whitespace-delimited tokens (e.g. searchKey "备忘录 notes beiwanglu bwl").
		for _, tok := range strings.Fields(strings.ToLower(f)) {
			if strings.HasPrefix(tok, normQuery) {
				return 2
			}
			if best < 1 && strings.Contains(tok, normQuery) {
				best = 1
			}
		}
		if best < 1 && strings.Contains(norm, normQuery) {
			best = 1
		}
	}
	return best
}

func rdMatchesAppQuery(q string, fields ...string) bool {
	return rdAppSearchScore(rdNormalizeSearch(q), fields...) > 0
}

func rdKeepWindowOrder(shown []uint32, fresh []kongd.RemoteHostWindow) []kongd.RemoteHostWindow {
	if len(shown) == 0 || len(fresh) <= 1 {
		return fresh
	}
	byID := make(map[uint32]kongd.RemoteHostWindow, len(fresh))
	for _, w := range fresh {
		byID[w.ID] = w
	}
	seen := make(map[uint32]struct{}, len(shown))
	out := make([]kongd.RemoteHostWindow, 0, len(fresh))
	for _, id := range shown {
		if w, ok := byID[id]; ok {
			out = append(out, w)
			seen[id] = struct{}{}
		}
	}
	for _, w := range fresh {
		if _, ok := seen[w.ID]; !ok {
			out = append(out, w)
		}
	}
	return out
}

func rdKeepAppGroupOrder(shown []string, shownWins map[string][]uint32, fresh []rdRunningAppGroup) []rdRunningAppGroup {
	if len(shown) == 0 {
		return fresh
	}
	byKey := make(map[string]rdRunningAppGroup, len(fresh))
	for _, g := range fresh {
		byKey[g.key] = g
	}
	seen := make(map[string]struct{}, len(shown))
	out := make([]rdRunningAppGroup, 0, len(fresh))
	for _, k := range shown {
		if g, ok := byKey[k]; ok {
			if shownWins != nil {
				g.windows = rdKeepWindowOrder(shownWins[k], g.windows)
			}
			out = append(out, g)
			seen[k] = struct{}{}
		}
	}
	for _, g := range fresh {
		if _, ok := seen[g.key]; !ok {
			out = append(out, g)
		}
	}
	return out
}

// rdIsSystemDaemonWindow filters macOS non-app system UI daemons (widgets,
// wallpaper, input switcher, menu bar, dock) as client-side defense-in-depth
// even when connected to an older Kong Server build.
func rdIsSystemDaemonWindow(w kongd.RemoteHostWindow) bool {
	bid := strings.ToLower(strings.TrimSpace(w.BundleID))
	switch bid {
	case "com.apple.notificationcenterui",
		"com.apple.windowmanager",
		"com.apple.textinputswitcher",
		"com.apple.controlcenter",
		"com.apple.dock",
		"com.apple.systemuiserver",
		"com.apple.spotlight",
		"com.apple.screencaptureui",
		"com.apple.loginwindow",
		"com.apple.universalcontrol",
		"com.apple.inputmethod.scim",
		"com.apple.inputmethod.tcim",
		"com.apple.pressandhold",
		"app.kong.server":
		return true
	}
	if strings.HasPrefix(bid, "com.apple.wallpaper") || strings.HasPrefix(bid, "com.apple.notificationcenter") {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(w.AppName))
	switch name {
	case "notification center", "windowmanager", "textinputswitcher", "control center",
		"dock", "systemuiserver", "spotlight", "wallpaper", "kong server":
		return true
	}
	return false
}

func rdGroupRunningWindows(windows []kongd.RemoteHostWindow, apps []kongd.RemoteHostApp, query string) []rdRunningAppGroup {
	return rdGroupRunningWindowsOrdered(windows, apps, query, nil, nil, false)
}

// rdGroupRunningWindowsOrdered groups running apps and windows preserving host
// front-to-back MRU order (Snug AppList.ordered), includes running apps with 0
// open windows after windowed apps, locks visual order while the library is open
// (Snug AppList.keepingOrder), and scores search queries (prefix before contains).
func rdGroupRunningWindowsOrdered(
	windows []kongd.RemoteHostWindow,
	apps []kongd.RemoteHostApp,
	query string,
	shownOrder []string,
	shownWinOrder map[string][]uint32,
	orderLocked bool,
) []rdRunningAppGroup {
	normQ := rdNormalizeSearch(query)
	appByBundle := make(map[string]kongd.RemoteHostApp, len(apps))
	appByPID := make(map[int]kongd.RemoteHostApp, len(apps))
	appByName := make(map[string]kongd.RemoteHostApp, len(apps))
	runningBundles := make(map[string]bool)
	runningPIDs := make(map[int]bool)
	hasRunningApps := false
	for _, ap := range apps {
		if ap.BundleID != "" {
			appByBundle[strings.ToLower(ap.BundleID)] = ap
		}
		if ap.PID > 0 {
			appByPID[ap.PID] = ap
		}
		if ap.Name != "" {
			appByName[strings.ToLower(ap.Name)] = ap
		}
		if ap.Running {
			hasRunningApps = true
			if ap.BundleID != "" {
				runningBundles[strings.ToLower(ap.BundleID)] = true
			}
			if ap.PID > 0 {
				runningPIDs[ap.PID] = true
			}
		}
	}

	byKey := map[string]*rdRunningAppGroup{}
	scoreByKey := map[string]int{}
	var order []string
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		if hasRunningApps {
			bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
			if !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
				continue
			}
		}
		appName := strings.TrimSpace(w.AppName)
		if appName == "" {
			appName = w.BundleID
		}
		if appName == "" {
			continue
		}
		var meta kongd.RemoteHostApp
		if w.BundleID != "" {
			meta = appByBundle[strings.ToLower(w.BundleID)]
		}
		if len(meta.IconPNG) == 0 && w.PID > 0 {
			if byPID, ok := appByPID[w.PID]; ok {
				meta = byPID
			}
		}
		if len(meta.IconPNG) == 0 && appName != "" {
			if byName, ok := appByName[strings.ToLower(appName)]; ok {
				meta = byName
			}
		}
		sc := rdAppSearchScore(normQ, appName, w.Title, w.BundleID, meta.SearchKey, meta.Name)
		if sc == 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(w.BundleID))
		if key == "" {
			key = fmt.Sprintf("pid:%d", w.PID)
		}
		grp := byKey[key]
		if grp == nil {
			displayName := appName
			if strings.TrimSpace(meta.Name) != "" {
				displayName = strings.TrimSpace(meta.Name)
			}
			grp = &rdRunningAppGroup{
				key:       key,
				appName:   displayName,
				bundleID:  w.BundleID,
				path:      meta.Path,
				pid:       w.PID,
				searchKey: meta.SearchKey,
				iconPNG:   meta.IconPNG,
			}
			byKey[key] = grp
			order = append(order, key)
		} else if len(grp.iconPNG) == 0 && len(meta.IconPNG) > 0 {
			grp.iconPNG = meta.IconPNG
		}
		if sc > scoreByKey[key] {
			scoreByKey[key] = sc
		}
		grp.windows = append(grp.windows, w)
	}

	// Include running apps that currently have 0 open windows (e.g. red close button
	// clicked while the app stays running, matching Snug RunningApp), placed after
	// apps with active windows.
	for _, ap := range apps {
		if !ap.Running {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(ap.BundleID))
		if key == "" && ap.PID > 0 {
			key = fmt.Sprintf("pid:%d", ap.PID)
		}
		if key == "" || byKey[key] != nil {
			continue
		}
		sc := rdAppSearchScore(normQ, ap.Name, ap.BundleID, ap.SearchKey)
		if sc == 0 {
			continue
		}
		byKey[key] = &rdRunningAppGroup{
			key:       key,
			appName:   ap.Name,
			bundleID:  ap.BundleID,
			path:      ap.Path,
			pid:       ap.PID,
			searchKey: ap.SearchKey,
			iconPNG:   ap.IconPNG,
		}
		scoreByKey[key] = sc
		order = append(order, key)
	}

	out := make([]rdRunningAppGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}

	if normQ != "" {
		sort.SliceStable(out, func(i, j int) bool {
			return scoreByKey[out[i].key] > scoreByKey[out[j].key]
		})
		return out
	}
	if orderLocked {
		return rdKeepAppGroupOrder(shownOrder, shownWinOrder, out)
	}
	return out
}

func rdFilterAllApps(apps []kongd.RemoteHostApp, query string) []kongd.RemoteHostApp {
	normQ := rdNormalizeSearch(query)
	type scoredApp struct {
		app   kongd.RemoteHostApp
		score int
	}
	scored := make([]scoredApp, 0, len(apps))
	for _, item := range apps {
		sc := rdAppSearchScore(normQ, item.Name, item.BundleID, item.SearchKey)
		if sc == 0 {
			continue
		}
		scored = append(scored, scoredApp{app: item, score: sc})
	}
	if normQ != "" {
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
	}
	out := make([]kongd.RemoteHostApp, len(scored))
	for i, s := range scored {
		out[i] = s.app
	}
	return out
}

// rdOrderGroupActiveWindowFirst matches Snug AppCatalog.app(of:): ensures the
// currently placed window always sorts at index 0 inside its AppCard.
func rdOrderGroupActiveWindowFirst(grp rdRunningAppGroup, activeID uint32) rdRunningAppGroup {
	if activeID == 0 || len(grp.windows) <= 1 {
		return grp
	}
	idx := -1
	for i, w := range grp.windows {
		if w.ID == activeID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return grp
	}
	reordered := make([]kongd.RemoteHostWindow, 0, len(grp.windows))
	reordered = append(reordered, grp.windows[idx])
	for i, w := range grp.windows {
		if i != idx {
			reordered = append(reordered, w)
		}
	}
	grp.windows = reordered
	return grp
}

type rdAppLetterGroup struct {
	Letter string
	Apps   []kongd.RemoteHostApp
}

// rdAppSortLetter extracts the uppercase ASCII initial (A..Z or #) from the
// leading Mandarin-Pinyin token in SearchKey (falling back to Name), matching
// Snug AppList.grouped.
func rdAppSortLetter(ap kongd.RemoteHostApp) string {
	src := strings.TrimSpace(ap.SearchKey)
	if fields := strings.Fields(src); len(fields) > 0 {
		src = fields[0]
	}
	if src == "" {
		src = strings.TrimSpace(ap.Name)
	}
	for _, r := range src {
		if r >= 'a' && r <= 'z' {
			return string(r - 'a' + 'A')
		}
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
		return "#"
	}
	return "#"
}

// rdGroupAppsByLetter groups apps alphabetically A..Z with "#" last (Snug AppList.grouped).
func rdGroupAppsByLetter(apps []kongd.RemoteHostApp) []rdAppLetterGroup {
	buckets := map[string][]kongd.RemoteHostApp{}
	for _, ap := range apps {
		l := rdAppSortLetter(ap)
		buckets[l] = append(buckets[l], ap)
	}
	letters := make([]string, 0, len(buckets))
	for l := range buckets {
		letters = append(letters, l)
	}
	sort.Slice(letters, func(i, j int) bool {
		if letters[i] == "#" {
			return false
		}
		if letters[j] == "#" {
			return true
		}
		return letters[i] < letters[j]
	})
	out := make([]rdAppLetterGroup, 0, len(letters))
	for _, l := range letters {
		list := buckets[l]
		sort.SliceStable(list, func(i, j int) bool {
			ki := strings.ToLower(strings.TrimSpace(list[i].SearchKey))
			if ki == "" {
				ki = strings.ToLower(list[i].Name)
			}
			kj := strings.ToLower(strings.TrimSpace(list[j].SearchKey))
			if kj == "" {
				kj = strings.ToLower(list[j].Name)
			}
			return ki < kj
		})
		out = append(out, rdAppLetterGroup{Letter: l, Apps: list})
	}
	return out
}

type rdSearchResult struct {
	Apps    []kongd.RemoteHostApp
	Windows []kongd.RemoteHostWindow
}

// rdSearchAppsAndWindows matches Snug AppList.search: searches BOTH installed apps
// AND running apps not in standard /Applications directories (e.g. dev builds /
// Downloads apps), plus matching window titles, scoring prefix matches ahead of contains.
func rdSearchAppsAndWindows(query string, installed []kongd.RemoteHostApp, windows []kongd.RemoteHostWindow) rdSearchResult {
	normQ := rdNormalizeSearch(query)
	if normQ == "" {
		return rdSearchResult{}
	}
	seenBundles := make(map[string]bool, len(installed))
	seenPIDs := make(map[int]bool, len(installed))
	candidates := make([]kongd.RemoteHostApp, 0, len(installed)+8)
	runningBundles := make(map[string]bool)
	runningPIDs := make(map[int]bool)
	hasRunningApps := false
	for _, ap := range installed {
		if ap.BundleID != "" {
			seenBundles[strings.ToLower(ap.BundleID)] = true
		}
		if ap.PID > 0 {
			seenPIDs[ap.PID] = true
		}
		if ap.Running {
			hasRunningApps = true
			if ap.BundleID != "" {
				runningBundles[strings.ToLower(ap.BundleID)] = true
			}
			if ap.PID > 0 {
				runningPIDs[ap.PID] = true
			}
		}
		candidates = append(candidates, ap)
	}
	// Include running apps discovered via windows that aren't in installed list.
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
		if hasRunningApps && !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
			continue
		}
		if (bidLower != "" && seenBundles[bidLower]) || (w.PID > 0 && seenPIDs[w.PID]) {
			continue
		}
		name := strings.TrimSpace(w.AppName)
		if name == "" {
			name = w.BundleID
		}
		if name == "" {
			continue
		}
		if bidLower != "" {
			seenBundles[bidLower] = true
		}
		if w.PID > 0 {
			seenPIDs[w.PID] = true
		}
		candidates = append(candidates, kongd.RemoteHostApp{
			Name:     name,
			BundleID: w.BundleID,
			Running:  true,
			PID:      w.PID,
		})
	}
	apps := rdFilterAllApps(candidates, query)
	var matchedWins []kongd.RemoteHostWindow
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		if hasRunningApps {
			bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
			if !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
				continue
			}
		}
		if rdAppSearchScore(normQ, w.Title, w.AppName, w.BundleID) > 0 {
			matchedWins = append(matchedWins, w)
		}
	}
	return rdSearchResult{Apps: apps, Windows: matchedWins}
}

func rdWindowCountSummary(tx locales.Messages, count int) string {
	switch count {
	case 0:
		return tx.RemoteDesktopAppNoWindows()
	case 1:
		return tx.RemoteDesktopAppOneWindow()
	default:
		return fmt.Sprintf(tx.RemoteDesktopAppWindowCount(), count)
	}
}

// renderRDAppLibrary renders the Snug-aligned App Library home screen on mobile,
// styled strictly with Kong's active theme palette (DESIGN.md §2.3 & §4).
func (a *app) renderRDAppLibrary(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, isMobile bool) {
	st := a.remoteDesktopState()
	// Ensure apps + icons are fetched automatically once the control client connects
	// and keep the 1.5s live refresh loop active while the App Library is shown.
	if st.client != nil {
		if len(st.remoteApps) == 0 && !st.appsLoading {
			a.remoteDesktopRefreshAppLibrary()
		}
		a.remoteDesktopEnsureAppLibraryRefreshLoop()
	}
	sp := rdAppModeColors(p, c.Theme().Dark)
	top, right, bottom, left := c.SafeArea()
	padTop := max(float32(14), top+10)
	padBot := max(float32(18), bottom+12)
	padLeft := max(float32(14), left+12)
	padRight := max(float32(14), right+12)
	viewW, _ := c.Size()
	twoCol := viewW >= 680

	ui.Box(c.Key("rd-app-library-overlay")).Absolute().Fill().
		Background(sp.bg).
		OnClick(func() {}).Children(func() {
		if twoCol {
			a.renderSnugLandscapeLibrary(c, sp, tx, st, viewW, padTop, padRight, padBot, padLeft)
		} else {
			a.renderSnugPortraitLibrary(c, sp, tx, st, viewW, padTop, padRight, padBot, padLeft)
		}
		if st.appBusyLabel != "" {
			statusText := st.appBusyStatus
			if statusText == "" {
				statusText = tx.RemoteDesktopAppOpening()
			}
			var busyBmp *ui.Bitmap
			if st.appBusyIconKey != "" && st.appIconCache != nil {
				busyBmp = st.appIconCache[st.appBusyIconKey]
			}
			ui.Box(c.Key("rd-app-busy-backdrop")).Absolute().Fill().
				Background(sp.bg.Alpha(0.94)).Center().OnClick(func() {}).Children(func() {
				ui.Column(c).MaxWidth(280).Padding(24, 28).Gap(12).Radius(18).AlignItems(ui.Center).
					Background(sp.cardBg).Border(0.5, sp.sep).Shadow(0, 8, 24, 0, sp.shadow).Children(func() {
					renderSnugAppIcon(c, sp, st.appBusyLabel, busyBmp, 56)
					ui.Column(c).Gap(3).AlignItems(ui.Center).Children(func() {
						ui.Text(c, st.appBusyLabel).FontSize(16).FontWeight(600).TextColor(sp.label).SingleLine().MaxWidth(220).Ellipsis("…")
						if st.appBusySubtitle != "" {
							ui.Text(c, st.appBusySubtitle).FontSize(12.5).TextColor(sp.secondary).SingleLine().MaxWidth(220).Ellipsis("…")
						}
					})
					ui.Row(c).Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
						renderPixelOrbitSpinner(c, 16, c.Theme().Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, statusText).FontSize(12.5).TextColor(sp.secondary).SingleLine()
					})
				})
			})
		}
	})
}

func (a *app) renderSnugSearchField(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	ui.Row(c.Key("rd-snug-search-wrap")).FillWidth().Height(36).Padding(0, 10).Gap(7).Radius(10).
		Background(sp.fieldBg).Border(0.5, sp.sep).AlignItems(ui.Center).Children(func() {
		searchIcon.standardView(c, sp.secondary).Shrink(0)
		ui.TextInputBase(c.Key("rd-app-search"), &st.appSearch).
			Grow(1).FillHeight().FontSize(13.5).TextColor(sp.label).
			Placeholder(tx.RemoteDesktopAppSearchPlaceholder()).
			OnChange(func() {
				st.appConfirmKind = ""
				st.appConfirmKey = ""
				a.invalidateAllWindows()
			})
		if st.appSearch != "" {
			clr := ui.ButtonBase(c.Key("rd-app-search-clear")).Size(20, 20).Radius(10).Center().
				Background(sp.pillBg).Label(tx.RemoteDesktopAppConfirmCancel())
			clr.Children(func() { closeIcon.standardView(c, sp.secondary) })
			clr.OnClick(func() {
				st.appSearch = ""
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) renderSnugTabPicker(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	activeTab := st.appTab
	if activeTab == "" {
		activeTab = "running"
	}
	ui.Row(c.Key("rd-snug-tab-picker")).FillWidth().Height(32).Padding(2).Gap(2).Radius(10).
		Background(sp.fieldBg).Border(0.5, sp.sep).AlignItems(ui.Center).Children(func() {
		tabBtn := func(id, lbl string) {
			sel := activeTab == id
			tb := ui.ButtonBase(c.Key("rd-app-tab-" + id)).Grow(1).Height(27).Radius(8).Center().
				Label(lbl).AccessSelected(sel)
			if sel {
				tb.Background(sp.segActive).Border(0.5, sp.borderStrong).Shadow(0, 1, 3, 0, sp.shadow)
			}
			fg := sp.secondary
			if sel {
				fg = sp.label
			}
			tb.Children(func() {
				ui.Text(c, lbl).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
			})
			tb.OnClick(func() {
				playTouchHapticSelection(c)
				st.appTab = id
				st.appConfirmKind = ""
				st.appConfirmKey = ""
				a.invalidateAllWindows()
			})
		}
		tabBtn("running", tx.RemoteDesktopAppTabRunning())
		tabBtn("all", tx.RemoteDesktopAppTabAll())
	})
}

func (a *app) renderSnugBackCapsule(c *ui.Context, sp rdAppModePalette, st *remoteDesktopState) {
	if st.activeAppWindow == nil {
		return
	}
	name := strings.TrimSpace(st.activeAppWindow.AppName)
	if name == "" {
		name = a.msg().RemoteDesktopAppBackToLibrary()
	}
	backBtn := ui.ButtonBase(c.Key("rd-snug-back-active")).Height(30).Padding(0, 11, 0, 8).Radius(15).
		Background(sp.tintBg).Border(0.5, sp.tintBorder).AlignItems(ui.Center).Label(name).Shrink(1).MinWidth(0)
	backBtn.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			backIcon.standardView(c, sp.tintOnBg).Shrink(0)
			ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(sp.tintOnBg).SingleLine().MaxWidth(140).Ellipsis("…")
		})
	})
	backBtn.OnClick(func() {
		playTouchHapticLight(c)
		a.remoteDesktopReturnToPlaced()
	})
}

// renderSnugNoticeBanner renders Snug's top NoticeBanner for placement errors,
// missing Accessibility permission, or stalled Quit with Force Quit action.
func (a *app) renderSnugNoticeBanner(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	if st.appNoticeTitle == "" {
		return
	}
	ui.Column(c.Key("rd-snug-notice-banner")).FillWidth().Padding(11, 13).Gap(8).Radius(13).
		Background(sp.cardBg).Border(0.5, sp.borderStrong).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, st.appNoticeTitle).FontSize(13).FontWeight(600).TextColor(sp.label)
				if st.appNoticeDetail != "" {
					ui.Text(c, st.appNoticeDetail).FontSize(12).LineHeight(1.35).TextColor(sp.secondary)
				}
			})
			if st.appNoticeKind != "quit_stalled" {
				dis := ui.ButtonBase(c.Key("rd-snug-notice-dismiss")).Size(24, 24).Radius(12).Center().
					Background(sp.pillBg).Label(tx.RemoteDesktopClose()).Shrink(0)
				dis.Children(func() { closeIcon.standardView(c, sp.secondary) })
				dis.OnClick(func() {
					remoteDesktopClearAppNotice(st)
					a.invalidateAllWindows()
				})
			}
		})
		if st.appNoticeKind == "quit_stalled" && st.appNoticePID > 0 {
			pid := st.appNoticePID
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				laterBtn := ui.ButtonBase(c.Key("rd-snug-notice-later")).Height(28).Padding(0, 12).Radius(14).Center().
					Background(sp.pillBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppLater())
				laterBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppLater()).FontSize(12).FontWeight(600).TextColor(sp.label).SingleLine()
				})
				laterBtn.OnClick(func() {
					remoteDesktopClearAppNotice(st)
					a.invalidateAllWindows()
				})

				fqBtn := ui.ButtonBase(c.Key("rd-snug-notice-force-quit")).Height(28).Padding(0, 12).Radius(14).Center().
					Background(sp.danger).Label(tx.RemoteDesktopAppForceQuit())
				fqBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppForceQuit()).FontSize(12).FontWeight(600).TextColor(sp.tintOnSolid).SingleLine()
				})
				fqBtn.OnClick(func() {
					playTouchHapticLight(c)
					a.remoteDesktopRunWindowAction(pid, 0, "force_quit")
				})
			})
		}
	})
}

func (a *app) renderSnugPortraitLibrary(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, viewW, padTop, padRight, padBot, padLeft float32) {
	ui.Column(c).Fill().Padding(padTop, padRight, padBot, padLeft).Gap(12).Children(func() {
		// 1. Top Navigation Row: Back capsule (if an app is placed) or Title + Desktop / Refresh / More / Close.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if st.activeAppWindow != nil {
				a.renderSnugBackCapsule(c, sp, st)
				ui.Box(c).Grow(1)
			} else {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppLibraryTitle()).FontSize(20).FontWeight(700).TextColor(sp.label).SingleLine()
					if st.label != "" {
						ui.Text(c, st.label).FontSize(11.5).TextColor(sp.secondary).SingleLine().Ellipsis("…")
					}
				})
			}

			deskBtn := ui.ButtonBase(c.Key("rd-app-to-desktop")).Height(30).Padding(0, 11).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopViewModeDesktop()).Shrink(0)
			deskBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopViewModeDesktop()).FontSize(12).FontWeight(600).TextColor(sp.label).SingleLine()
			})
			deskBtn.OnClick(func() {
				playTouchHapticSelection(c)
				a.remoteDesktopSetViewMode(rdViewModeDesktop)
			})

			refBtn := ui.ButtonBase(c.Key("rd-app-refresh")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRefresh()).Disabled(st.appsLoading).Shrink(0)
			refBtn.Children(func() { refreshIcon.standardView(c, sp.secondary) })
			refBtn.OnClick(func() {
				playTouchHapticLight(c)
				a.remoteDesktopRefreshAppLibrary()
			})

			moreBtn := ui.ButtonBase(c.Key("rd-app-mobile-more")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopMoreControls()).Shrink(0)
			moreBtn.Children(func() { rdMoreIcon.standardView(c, sp.secondary) })
			moreBtn.OnClick(func() {
				playTouchHapticSelection(c)
				st.mobileSheetOpen = true
				a.invalidateAllWindows()
			})

			closeBtn := ui.ButtonBase(c.Key("rd-app-mobile-close")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopClose()).Shrink(0)
			closeBtn.Children(func() { closeIcon.standardView(c, sp.secondary) })
			closeBtn.OnClick(func() { a.closeRemoteDesktop(true) })
		})

		// 2. Search Bar + Notice Banner + Segmented TabPicker (hidden while searching).
		a.renderSnugSearchField(c, sp, tx, st)
		a.renderSnugNoticeBanner(c, sp, tx, st)
		if rdNormalizeSearch(st.appSearch) != "" {
			a.renderSnugUnifiedSearchResults(c, sp, tx, st)
			return
		}
		a.renderSnugTabPicker(c, sp, tx, st)

		// 3. Content Area.
		activeTab := st.appTab
		if activeTab == "" {
			activeTab = "running"
		}
		if activeTab == "all" {
			contentW := max(float32(280), viewW-padLeft-padRight)
			a.renderSnugAllAppsSpringBoard(c, sp, tx, st, contentW, 4)
		} else {
			a.renderSnugPortraitRunningCards(c, sp, tx, st)
		}
	})
}

// renderSnugUnifiedSearchResults matches Snug TouchSearchPage: searches both
// installed + running non-installed apps AND open window titles across all apps.
func (a *app) renderSnugUnifiedSearchResults(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	res := rdSearchAppsAndWindows(st.appSearch, st.remoteApps, st.windows)
	if len(res.Apps) == 0 && len(res.Windows) == 0 {
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, tx.RemoteDesktopAppSearchNoResults()).FontSize(13.5).TextColor(sp.secondary)
		})
		return
	}
	winCountByBundle := map[string]int{}
	winCountByPID := map[int]int{}
	for _, w := range st.windows {
		if w.Width < 80 || w.Height < 60 {
			continue
		}
		if w.BundleID != "" {
			winCountByBundle[strings.ToLower(w.BundleID)]++
		}
		if w.PID > 0 {
			winCountByPID[w.PID]++
		}
	}
	ui.Scroll(c.Key("rd-app-search-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(14).Padding(2, 0, 16, 0).Children(func() {
			if len(res.Apps) > 0 {
				ui.Text(c, tx.RemoteDesktopAppSectionApps()).Padding(0, 4).FontSize(11.5).FontWeight(600).TextColor(sp.secondary)
				ui.Column(c.Key("rd-search-apps-card")).FillWidth().Radius(13).Clip().
					Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
					for idx, item := range res.Apps {
						ap := item
						if idx > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 52).Background(sp.sep)
						}
						iconKey := ap.BundleID
						if iconKey == "" {
							iconKey = ap.Name
						}
						bmp := a.remoteDesktopAppIconBitmap(st, iconKey, ap.IconPNG)
						_, isQuitting := st.appQuittingPIDs[ap.PID]
						sub := tx.RemoteDesktopAppNotOpen()
						if isQuitting {
							sub = tx.RemoteDesktopAppQuitting()
						} else if ap.Running {
							wc := winCountByBundle[strings.ToLower(ap.BundleID)]
							if wc == 0 && ap.PID > 0 {
								wc = winCountByPID[ap.PID]
							}
							sub = rdWindowCountSummary(tx, wc)
						}
						rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-search-app-%d-%s", idx, iconKey))).
							FillWidth().Padding(10, 13).AlignItems(ui.Start).Label(ap.Name).Disabled(isQuitting)
						rowBtn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								renderSnugAppIcon(c, sp, ap.Name, bmp, 30)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, ap.Name).FontSize(14).FontWeight(600).TextColor(sp.label).SingleLine().Ellipsis("…")
									ui.Text(c, sub).FontSize(11.5).TextColor(sp.secondary).SingleLine()
								})
								if ap.Running {
									ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
								}
							})
						})
						rowBtn.OnClick(func() {
							playTouchHapticLight(c)
							st.appSearch = ""
							a.remoteDesktopOpenRemoteApp(ap)
						})
					}
				})
			}
			if len(res.Windows) > 0 {
				ui.Text(c, tx.RemoteDesktopAppSectionWindows()).Padding(0, 4).FontSize(11.5).FontWeight(600).TextColor(sp.secondary)
				ui.Column(c.Key("rd-search-windows-card")).FillWidth().Radius(13).Clip().
					Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
					for idx, w := range res.Windows {
						win := w
						if idx > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 14).Background(sp.sep)
						}
						title := strings.TrimSpace(win.Title)
						if title == "" {
							title = win.AppName
						}
						_, isClosing := st.appClosingWinIDs[win.ID]
						_, isQuitting := st.appQuittingPIDs[win.PID]
						rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-search-win-%d-%d", win.ID, idx))).
							FillWidth().Padding(10, 13).AlignItems(ui.Start).Label(title).Disabled(isClosing || isQuitting)
						rowBtn.Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(func() {
								ui.Text(c, title).FontSize(13.5).FontWeight(500).TextColor(sp.label).SingleLine().Ellipsis("…")
								ui.Text(c, win.AppName).FontSize(11.5).TextColor(sp.secondary).SingleLine()
							})
						})
						rowBtn.OnClick(func() {
							playTouchHapticLight(c)
							st.appSearch = ""
							a.remoteDesktopFocusAppWindow(win)
						})
					}
				})
			}
		})
	})
}

func (a *app) renderSnugPortraitRunningCards(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	groups := rdGroupRunningWindowsOrdered(st.windows, st.remoteApps, st.appSearch, st.appShownOrder, st.appShownWinOrder, st.appOrderLocked)
	if len(groups) == 0 {
		msg := tx.RemoteDesktopAppEmptyRunning()
		if !st.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(13.5).TextColor(sp.secondary)
		})
		return
	}

	// Split into Current App (pinned top, with placed window sorted FIRST per Snug
	// AppCatalog.app(of:)) and Other Apps, matching Snug TouchHomeView.
	var currentGrp *rdRunningAppGroup
	var otherGrps []rdRunningAppGroup
	if st.activeAppWindow != nil {
		for i := range groups {
			g := groups[i]
			matched := g.pid == st.activeAppWindow.PID
			if !matched {
				for _, w := range g.windows {
					if w.ID == st.activeAppWindow.ID {
						matched = true
						break
					}
				}
			}
			if matched && currentGrp == nil {
				grpCopy := rdOrderGroupActiveWindowFirst(g, st.activeAppWindow.ID)
				currentGrp = &grpCopy
			} else {
				otherGrps = append(otherGrps, g)
			}
		}
	} else {
		otherGrps = groups
	}

	ui.Scroll(c.Key("rd-app-running-scroll")).TrackScroll(&st.appRunningScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(0, 0, 12, 0).Children(func() {
			if currentGrp != nil {
				ui.Text(c, tx.RemoteDesktopAppSectionCurrent()).Padding(0, 4).FontSize(11.5).FontWeight(600).TextColor(sp.secondary)
				a.renderSnugAppCard(c, sp, tx, st, *currentGrp)
				if len(otherGrps) > 0 {
					ui.Text(c, tx.RemoteDesktopAppSectionOther()).Padding(4, 4, 0, 4).FontSize(11.5).FontWeight(600).TextColor(sp.secondary)
				}
			}
			for _, grp := range otherGrps {
				a.renderSnugAppCard(c, sp, tx, st, grp)
			}
		})
	})
}

func (a *app) renderSnugLandscapeLibrary(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, viewW, padTop, padRight, padBot, padLeft float32) {
	sidebarW := min(float32(300), max(float32(236), viewW*0.34))
	activeTab := st.appTab
	if activeTab == "" {
		activeTab = "running"
	}
	groups := rdGroupRunningWindowsOrdered(st.windows, st.remoteApps, st.appSearch, st.appShownOrder, st.appShownWinOrder, st.appOrderLocked)
	allApps := rdFilterAllApps(st.remoteApps, st.appSearch)

	ui.Row(c).Fill().Gap(0).Children(func() {
		// Left Sidebar (SurfaceSubtle, receding one luminance level per DESIGN.md §2.3).
		ui.Column(c.Key("rd-snug-sidebar")).Width(sidebarW).FillHeight().Shrink(0).
			Background(sp.sidebarBg).BorderWidth(0, 0.5, 0, 0).BorderColor(sp.sep).
			Padding(padTop, 12, padBot, padLeft).Gap(10).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppLibraryTitle()).Grow(1).MinWidth(0).FontSize(18).FontWeight(700).TextColor(sp.label).SingleLine()
				refBtn := ui.ButtonBase(c.Key("rd-app-refresh")).Size(28, 28).Radius(14).Center().
					Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRefresh()).Disabled(st.appsLoading)
				refBtn.Children(func() { refreshIcon.standardView(c, sp.secondary) })
				refBtn.OnClick(func() { a.remoteDesktopRefreshAppLibrary() })

				closeBtn := ui.ButtonBase(c.Key("rd-app-mobile-close")).Size(28, 28).Radius(14).Center().
					Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopClose())
				closeBtn.Children(func() { closeIcon.standardView(c, sp.secondary) })
				closeBtn.OnClick(func() { a.closeRemoteDesktop(true) })
			})

			a.renderSnugSearchField(c, sp, tx, st)
			a.renderSnugTabPicker(c, sp, tx, st)

			if activeTab == "all" {
				if len(allApps) == 0 {
					msg := tx.RemoteDesktopAppEmptyAll()
					if !st.appsLoaded && st.client != nil {
						msg = tx.RemoteDesktopAppLoading()
					}
					ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
						ui.Text(c, msg).FontSize(13).TextColor(sp.secondary)
					})
				} else {
					runningByBundle := make(map[string]rdRunningAppGroup, len(groups))
					for _, g := range groups {
						if g.bundleID != "" {
							runningByBundle[strings.ToLower(g.bundleID)] = g
						}
					}
					ui.Scroll(c.Key("rd-app-left-all-scroll")).TrackScroll(&st.appAllScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Gap(3).Children(func() {
							for idx, item := range allApps {
								appEntry := item
								iconKey := appEntry.BundleID
								if iconKey == "" {
									iconKey = appEntry.Name
								}
								bmp := a.remoteDesktopAppIconBitmap(st, iconKey, appEntry.IconPNG)
								runGrp, isRunningGrp := runningByBundle[strings.ToLower(appEntry.BundleID)]
								chosen := isRunningGrp && st.appSelectedKey == runGrp.key
								rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-side-all-%d-%s", idx, iconKey))).
									FillWidth().Padding(7, 9).Radius(10).Label(appEntry.Name).AccessSelected(chosen)
								if chosen {
									rowBtn.Background(sp.tintBg).Border(0.5, sp.tintBorder)
								} else if rowBtn.Hovered() {
									rowBtn.Background(sp.pillBg)
								}
								fg := sp.label
								subFg := sp.secondary
								if chosen {
									fg = sp.tintOnBg
									subFg = sp.tintOnBg
								}
								rowBtn.Children(func() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(9).Children(func() {
										renderSnugAppIcon(c, sp, appEntry.Name, bmp, 26)
										ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
											ui.Text(c, appEntry.Name).FontSize(13).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
											if isRunningGrp {
												sub := fmt.Sprintf(tx.RemoteDesktopAppRunningSummary(), rdWindowCountSummary(tx, len(runGrp.windows)))
												ui.Text(c, sub).FontSize(10.5).TextColor(subFg).SingleLine().Ellipsis("…")
											}
										})
										if appEntry.Running || isRunningGrp {
											ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
										}
									})
								})
								// Snug TouchHomeView.sideRow(installed:): running app selects to inspect
								// its windows in the right detail pane; non-running app opens directly.
								rowBtn.OnClick(func() {
									playTouchHapticSelection(c)
									if isRunningGrp {
										st.appSelectedKey = runGrp.key
										st.appConfirmKind = ""
										st.appConfirmKey = ""
										a.invalidateAllWindows()
									} else {
										a.remoteDesktopOpenRemoteApp(appEntry)
									}
								})
							}
						})
					})
				}
			} else {
				if len(groups) == 0 {
					msg := tx.RemoteDesktopAppEmptyRunning()
					if !st.appsLoaded && st.client != nil {
						msg = tx.RemoteDesktopAppLoading()
					}
					ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
						ui.Text(c, msg).FontSize(13).TextColor(sp.secondary)
					})
				} else {
					selectedIdx := 0
					foundSelected := false
					if st.appSelectedKey != "" {
						for i, g := range groups {
							if g.key == st.appSelectedKey {
								selectedIdx = i
								foundSelected = true
								break
							}
						}
					}
					if !foundSelected && st.activeAppWindow != nil {
						for i, g := range groups {
							for _, w := range g.windows {
								if w.ID == st.activeAppWindow.ID {
									selectedIdx = i
									foundSelected = true
									break
								}
							}
							if foundSelected {
								break
							}
						}
					}
					ui.Scroll(c.Key("rd-app-left-scroll")).TrackScroll(&st.appRunningScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							for i, g := range groups {
								grp := g
								active := i == selectedIdx
								bmp := a.remoteDesktopAppIconBitmap(st, grp.key, grp.iconPNG)
								btn := ui.ButtonBase(c.Key("rd-app-grp-"+grp.key)).FillWidth().Padding(8, 10).Radius(10).
									Label(grp.appName).AccessSelected(active)
								if active {
									btn.Background(sp.tintBg).Border(0.5, sp.tintBorder)
								} else if btn.Hovered() {
									btn.Background(sp.pillBg)
								}
								fg := sp.label
								subFg := sp.secondary
								if active {
									fg = sp.tintOnBg
									subFg = sp.tintOnBg
								}
								btn.Children(func() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(9).Children(func() {
										renderSnugAppIcon(c, sp, grp.appName, bmp, 26)
										ui.Text(c, grp.appName).Grow(1).MinWidth(0).FontSize(13).FontWeight(600).TextColor(fg).SingleLine().Ellipsis("…")
										ui.Text(c, fmt.Sprintf("%d", len(grp.windows))).FontSize(11.5).FontFeatures("tnum").TextColor(subFg).SingleLine()
									})
								})
								btn.OnClick(func() {
									st.appSelectedKey = grp.key
									st.appConfirmKind = ""
									st.appConfirmKey = ""
									a.invalidateAllWindows()
								})
							}
						})
					})
				}
			}
		})

		// Right Detail Pane (Canvas, brightest focus level per DESIGN.md §2.3).
		ui.Column(c.Key("rd-snug-detail")).Grow(1).MinWidth(0).FillHeight().
			Padding(padTop, padRight, padBot, 16).Gap(14).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				if st.activeAppWindow != nil {
					a.renderSnugBackCapsule(c, sp, st)
				} else if st.label != "" {
					ui.Text(c, st.label).FontSize(13).FontWeight(500).TextColor(sp.secondary).SingleLine()
				}
				ui.Box(c).Grow(1)

				if st.appModeUsed {
					rstBtn := ui.ButtonBase(c.Key("rd-app-restore-wins")).Height(30).Padding(0, 11).Radius(15).Center().
						Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRestoreWindows())
					rstBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAppRestoreWindows()).FontSize(12).FontWeight(500).TextColor(sp.label).SingleLine()
					})
					rstBtn.OnClick(func() { a.remoteDesktopRestoreAppWindows(true) })
				}

				deskBtn := ui.ButtonBase(c.Key("rd-app-to-desktop")).Height(30).Padding(0, 12).Radius(15).Center().
					Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopViewModeDesktop())
				deskBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopViewModeDesktop()).FontSize(12).FontWeight(600).TextColor(sp.label).SingleLine()
				})
				deskBtn.OnClick(func() { a.remoteDesktopSetViewMode(rdViewModeDesktop) })

				moreBtn := ui.ButtonBase(c.Key("rd-app-mobile-more")).Size(30, 30).Radius(15).Center().
					Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopMoreControls())
				moreBtn.Children(func() { rdMoreIcon.standardView(c, sp.secondary) })
				moreBtn.OnClick(func() {
					st.mobileSheetOpen = true
					a.invalidateAllWindows()
				})
			})

			a.renderSnugNoticeBanner(c, sp, tx, st)
			if rdNormalizeSearch(st.appSearch) != "" {
				a.renderSnugUnifiedSearchResults(c, sp, tx, st)
			} else if len(groups) > 0 {
				// Snug TouchHomeView.split detail pane: always displays the selected
				// running app's AppCard (with placed window sorted first).
				sel := groups[0]
				matched := false
				if st.appSelectedKey != "" {
					for _, g := range groups {
						if g.key == st.appSelectedKey {
							sel = g
							matched = true
							break
						}
					}
				}
				if !matched && st.activeAppWindow != nil {
					for _, g := range groups {
						if g.pid == st.activeAppWindow.PID {
							sel = g
							break
						}
					}
				}
				if st.activeAppWindow != nil && sel.pid == st.activeAppWindow.PID {
					sel = rdOrderGroupActiveWindowFirst(sel, st.activeAppWindow.ID)
				}
				ui.Scroll(c.Key("rd-app-right-scroll")).Grow(1).FillWidth().MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(10).Children(func() {
						a.renderSnugAppCard(c, sp, tx, st, sel)
						ui.Text(c, tx.RemoteDesktopAppLandscapeHint()).Padding(0, 4).FontSize(12).TextColor(sp.tertiary)
					})
				})
			} else {
				msg := tx.RemoteDesktopAppEmptyRunning()
				if !st.appsLoaded && st.client != nil {
					msg = tx.RemoteDesktopAppLoading()
				}
				ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
					ui.Text(c, msg).FontSize(13.5).TextColor(sp.secondary)
				})
			}
		})
	})
}

// renderSnugConfirmButtons renders Snug's two-tap inline destructive confirmation
// bar ("Close this window?" / "Quit this app?" + Cancel + Danger Confirm button).
func (a *app) renderSnugConfirmButtons(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, keyPrefix, title, confirmLbl string, onConfirm func()) {
	ui.Row(c.Key(keyPrefix+"-confirm")).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Background(sp.dangerBg).Children(func() {
		ui.Text(c, title).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(600).TextColor(sp.dangerOnBg).SingleLine().Ellipsis("…")
		cancelBtn := ui.ButtonBase(c.Key(keyPrefix+"-cancel")).Height(28).Padding(0, 10).Radius(14).Center().
			Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppConfirmCancel()).Shrink(0)
		cancelBtn.Children(func() {
			ui.Text(c, tx.RemoteDesktopAppConfirmCancel()).FontSize(12).FontWeight(600).TextColor(sp.label).SingleLine()
		})
		cancelBtn.OnClick(func() {
			st.appConfirmKind = ""
			st.appConfirmKey = ""
			a.invalidateAllWindows()
		})

		okBtn := ui.ButtonBase(c.Key(keyPrefix+"-ok")).Height(28).Padding(0, 12).Radius(14).Center().
			Background(sp.danger).Label(confirmLbl).Shrink(0)
		okBtn.Children(func() {
			ui.Text(c, confirmLbl).FontSize(12).FontWeight(600).TextColor(sp.tintOnSolid).SingleLine()
		})
		okBtn.OnClick(func() {
			playTouchHapticLight(c)
			onConfirm()
		})
	})
}

// renderSnugAppCard renders one Snug TouchAppCard styled with Kong's SurfaceRaised
// card, 13pt radius (DESIGN.md Fibonacci ladder), hairline borders, and theme Accent.
func (a *app) renderSnugAppCard(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, grp rdRunningAppGroup) {
	bmp := a.remoteDesktopAppIconBitmap(st, grp.key, grp.iconPNG)
	confirmingQuit := st.appConfirmKind == "quit" && st.appConfirmKey == grp.key
	quitStarted, isQuitting := st.appQuittingPIDs[grp.pid]
	canForceQuit := isQuitting && time.Since(quitStarted) >= 8*time.Second

	ui.Column(c.Key("rd-app-card-"+grp.key)).FillWidth().Radius(13).Clip().
		Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
		// App Card Header (tapping app icon/name follows Snug AppList.action:
		// pulls frontmost window if open, or opens the app if running with 0 windows).
		ui.Row(c).FillWidth().Padding(11, 13).Gap(10).AlignItems(ui.Center).Children(func() {
			headBtn := ui.ButtonBase(c.Key("rd-app-head-" + grp.key)).Grow(1).MinWidth(0).AlignItems(ui.Start).Label(grp.appName).Disabled(isQuitting)
			headBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					renderSnugAppIcon(c, sp, grp.appName, bmp, 30)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, grp.appName).FontSize(14.5).FontWeight(600).TextColor(sp.label).SingleLine().Ellipsis("…")
						subText := tx.RemoteDesktopAppNoWindows()
						switch len(grp.windows) {
						case 0:
							subText = tx.RemoteDesktopAppNoWindows()
						case 1:
							subText = tx.RemoteDesktopAppOneWindow()
						default:
							subText = fmt.Sprintf(tx.RemoteDesktopAppWindowCount(), len(grp.windows))
						}
						if isQuitting {
							subText = tx.RemoteDesktopAppQuitting()
						}
						ui.Text(c, subText).FontSize(11).TextColor(sp.secondary).SingleLine()
					})
				})
			})
			headBtn.OnClick(func() {
				playTouchHapticLight(c)
				if len(grp.windows) > 0 {
					a.remoteDesktopFocusAppWindow(grp.windows[0])
				} else {
					a.remoteDesktopOpenRemoteApp(kongd.RemoteHostApp{
						Name:     grp.appName,
						BundleID: grp.bundleID,
						Path:     grp.path,
						Running:  true,
						PID:      grp.pid,
					})
				}
			})

			if canForceQuit {
				fqBtn := ui.ButtonBase(c.Key("rd-app-force-quit-"+grp.key)).Height(26).Padding(0, 10).Radius(13).Center().
					Background(sp.danger).Label(tx.RemoteDesktopAppForceQuit()).Shrink(0)
				fqBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppForceQuit()).FontSize(11.5).FontWeight(600).TextColor(sp.tintOnSolid).SingleLine()
				})
				fqBtn.OnClick(func() {
					playTouchHapticLight(c)
					a.remoteDesktopRunWindowAction(grp.pid, 0, "force_quit")
				})
			} else if !isQuitting {
				newBtn := ui.ButtonBase(c.Key("rd-app-new-"+grp.key)).Height(26).Padding(0, 9).Radius(13).Center().
					Background(sp.pillBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppNewWindow()).Shrink(0)
				newBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppNewWindow()).FontSize(11.5).FontWeight(500).TextColor(sp.label).SingleLine()
				})
				newBtn.OnClick(func() {
					playTouchHapticLight(c)
					a.remoteDesktopNewAppWindow(grp)
				})

				if rdCanQuitApp(grp.bundleID) {
					quitBtn := ui.ButtonBase(c.Key("rd-app-quit-"+grp.key)).Height(26).Padding(0, 9).Radius(13).Center().
						Background(sp.dangerBg).Label(tx.RemoteDesktopAppQuit()).Shrink(0)
					quitBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAppQuit()).FontSize(11.5).FontWeight(600).TextColor(sp.dangerOnBg).SingleLine()
					})
					quitBtn.OnClick(func() {
						playTouchHapticSelection(c)
						if confirmingQuit {
							st.appConfirmKind = ""
							st.appConfirmKey = ""
						} else {
							st.appConfirmKind = "quit"
							st.appConfirmKey = grp.key
						}
						a.invalidateAllWindows()
					})
				}
			}
		})

		if confirmingQuit && !isQuitting && rdCanQuitApp(grp.bundleID) {
			a.renderSnugConfirmButtons(c, sp, tx, st, "rd-quit-"+grp.key,
				tx.RemoteDesktopAppConfirmQuitTitle(), tx.RemoteDesktopAppQuit(),
				func() { a.remoteDesktopRunWindowAction(grp.pid, 0, "quit") })
		}

		// Window Rows separated by inset hairlines.
		for idx, win := range grp.windows {
			w := win
			winKey := fmt.Sprintf("%d", w.ID)
			isOnScreen := st.activeAppWindow != nil && st.activeAppWindow.ID == w.ID
			confirmingClose := st.appConfirmKind == "close" && st.appConfirmKey == winKey
			_, isClosing := st.appClosingWinIDs[w.ID]

			ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 14).Background(sp.sep)

			title := strings.TrimSpace(w.Title)
			if title == "" {
				title = w.AppName
			}

			rowBg := ui.Transparent
			if isOnScreen {
				rowBg = sp.tintBg
			}

			ui.Column(c.Key(fmt.Sprintf("rd-app-win-%d-%d", w.ID, idx))).FillWidth().Background(rowBg).Children(func() {
				ui.Row(c).FillWidth().MinHeight(46).Padding(8, 13).Gap(8).AlignItems(ui.Center).Children(func() {
					mainBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-app-win-open-%d-%d", w.ID, idx))).
						Grow(1).MinWidth(0).AlignItems(ui.Start).Label(title).Disabled(isQuitting || isClosing)
					mainBtn.Children(func() {
						ui.Column(c).FillWidth().Gap(3).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, title).Shrink(1).MinWidth(0).FontSize(13.5).FontWeight(500).TextColor(sp.label).SingleLine().Ellipsis("…")
								if isOnScreen {
									ui.Box(c).Height(18).Padding(0, 7).Radius(8).Center().Shrink(0).
										Background(sp.tint).Children(func() {
										ui.Text(c, tx.RemoteDesktopAppOnScreenTag()).FontSize(10).FontWeight(700).TextColor(sp.tintOnSolid).SingleLine()
									})
								}
								if w.Minimized {
									ui.Box(c).Height(18).Padding(0, 7).Radius(8).Center().Shrink(0).
										Background(sp.pillBg).Border(0.5, sp.sep).Children(func() {
										ui.Text(c, tx.RemoteDesktopAppMinimizedTag()).FontSize(10).FontWeight(600).TextColor(sp.secondary).SingleLine()
									})
								}
							})
							ui.Text(c, fmt.Sprintf("%d × %d", w.Width, w.Height)).FontSize(11).FontFeatures("tnum").TextColor(sp.tertiary).SingleLine()
						})
					})
					mainBtn.OnClick(func() {
						playTouchHapticLight(c)
						if isOnScreen {
							a.remoteDesktopReturnToPlaced()
						} else {
							a.remoteDesktopFocusAppWindow(w)
						}
					})

					if isClosing {
						ui.Text(c, tx.RemoteDesktopAppClosing()).FontSize(11).TextColor(sp.secondary).SingleLine().Shrink(0)
					} else {
						cls := ui.ButtonBase(c.Key(fmt.Sprintf("rd-app-win-close-%d-%d", w.ID, idx))).
							Size(28, 28).Radius(14).Center().Background(sp.pillBg).Label(tx.RemoteDesktopAppCloseWindow()).Shrink(0).Disabled(isQuitting)
						if confirmingClose {
							cls.Background(sp.dangerBg)
						}
						cls.Children(func() {
							icCol := sp.secondary
							if confirmingClose {
								icCol = sp.dangerOnBg
							}
							closeIcon.standardView(c, icCol)
						})
						cls.OnClick(func() {
							playTouchHapticSelection(c)
							if confirmingClose {
								st.appConfirmKind = ""
								st.appConfirmKey = ""
							} else {
								st.appConfirmKind = "close"
								st.appConfirmKey = winKey
							}
							a.invalidateAllWindows()
						})
					}
				})

				// PlacedControls directly under the active on-screen window:
				// Zoom controls ([A−] [Default / Text +2] [A+]) ONLY for zoomable apps
				// (Snug TouchAppCard PlacedControls), plus [Put Back].
				if isOnScreen && !confirmingClose {
					zoomable := st.activeAppZoomable || rdIsZoomableApp(w.BundleID)
					ui.Row(c.Key("rd-snug-placed-controls")).FillWidth().Padding(0, 13, 10, 13).Gap(8).AlignItems(ui.Center).Children(func() {
						if zoomable {
							canSmaller := st.activeAppZoom > -4
							canLarger := st.activeAppZoom < 8
							zOut := ui.ButtonBase(c.Key("rd-snug-zoom-out")).Height(30).Padding(0, 12).Radius(8).Center().
								Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppZoomSmaller()).Disabled(!canSmaller)
							zOutCol := sp.label
							if !canSmaller {
								zOutCol = sp.tertiary
							}
							zOut.Children(func() {
								ui.Text(c, "A−").FontSize(13).FontWeight(600).TextColor(zOutCol).SingleLine()
							})
							zOut.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopRunWindowAction(w.PID, w.ID, "zoom_out")
							})

							zoomLabel := tx.RemoteDesktopAppZoomDefault()
							if st.activeAppZoom > 0 {
								zoomLabel = fmt.Sprintf(tx.RemoteDesktopAppZoomLevel(), fmt.Sprintf("+%d", st.activeAppZoom))
							} else if st.activeAppZoom < 0 {
								zoomLabel = fmt.Sprintf(tx.RemoteDesktopAppZoomLevel(), fmt.Sprintf("%d", st.activeAppZoom))
							}
							ui.Text(c, zoomLabel).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(sp.secondary).SingleLine()

							zIn := ui.ButtonBase(c.Key("rd-snug-zoom-in")).Height(30).Padding(0, 12).Radius(8).Center().
								Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppZoomLarger()).Disabled(!canLarger)
							zInCol := sp.label
							if !canLarger {
								zInCol = sp.tertiary
							}
							zIn.Children(func() {
								ui.Text(c, "A+").FontSize(13).FontWeight(600).TextColor(zInCol).SingleLine()
							})
							zIn.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopRunWindowAction(w.PID, w.ID, "zoom_in")
							})
						}

						ui.Box(c).Grow(1)

						putBack := ui.ButtonBase(c.Key("rd-snug-put-back")).Height(30).Padding(0, 12).Radius(8).Center().
							Background(sp.cardBg).Border(0.5, sp.tintBorder).Label(tx.RemoteDesktopAppPutBack())
						putBack.Children(func() {
							ui.Text(c, tx.RemoteDesktopAppPutBack()).FontSize(12).FontWeight(600).TextColor(sp.tintOnBg).SingleLine()
						})
						putBack.OnClick(func() {
							playTouchHapticSelection(c)
							a.remoteDesktopRunWindowAction(w.PID, w.ID, "put_back")
						})
					})
				}

				if confirmingClose {
					a.renderSnugConfirmButtons(c, sp, tx, st, "rd-close-"+winKey,
						tx.RemoteDesktopAppConfirmCloseTitle(), tx.RemoteDesktopAppConfirmCloseBtn(),
						func() { a.remoteDesktopRunWindowAction(w.PID, w.ID, "close") })
				}
			})
		}
	})
}

// renderSnugAllAppsSpringBoard renders Snug's 4-column iOS SpringBoard icon grid
// OR A-Z + # Mandarin Pinyin grouped list (Snug AppList.grouped / TouchSearchPage).
func (a *app) renderSnugAllAppsSpringBoard(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState, availW float32, cols int) {
	filtered := rdFilterAllApps(st.remoteApps, st.appSearch)
	if len(filtered) == 0 {
		msg := tx.RemoteDesktopAppEmptyAll()
		if !st.appsLoaded && st.client != nil {
			msg = tx.RemoteDesktopAppLoading()
		}
		ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, msg).FontSize(13.5).TextColor(sp.secondary)
		})
		return
	}
	if cols < 3 {
		cols = 4
	}
	const gap = float32(10)
	tileW := (availW - gap*float32(cols-1)) / float32(cols)
	if tileW < 64 {
		tileW = 64
	}
	iconSize := min(float32(56), max(float32(44), tileW*0.66))

	ui.Scroll(c.Key("rd-app-all-scroll")).TrackScroll(&st.appAllScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Padding(2, 0, 16, 0).Children(func() {
			// Compact Grid / A–Z toggle row at top of All Apps.
			ui.Row(c.Key("rd-all-view-toggle")).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(6).Children(func() {
				togglePill := func(key, lbl string, active bool, onClick func()) {
					b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 10).Radius(12).Center().
						Label(lbl).AccessSelected(active)
					fg := sp.secondary
					if active {
						b.Background(sp.tintBg).Border(0.5, sp.tintBorder)
						fg = sp.tintOnBg
					} else {
						b.Background(sp.fieldBg).Border(0.5, sp.sep)
					}
					b.Children(func() {
						ui.Text(c, lbl).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
					})
					b.OnClick(onClick)
				}
				togglePill("rd-all-mode-grid", tx.RemoteDesktopAppListGrid(), !st.appAllAZMode, func() {
					playTouchHapticSelection(c)
					st.appAllAZMode = false
					a.invalidateAllWindows()
				})
				togglePill("rd-all-mode-az", tx.RemoteDesktopAppListAZ(), st.appAllAZMode, func() {
					playTouchHapticSelection(c)
					st.appAllAZMode = true
					a.invalidateAllWindows()
				})
			})

			if st.appAllAZMode {
				// Snug TouchSearchPage empty-query A–Z + # Mandarin Pinyin grouped list.
				winCountByBundle := map[string]int{}
				for _, w := range st.windows {
					if w.Width >= 80 && w.Height >= 60 && w.BundleID != "" {
						winCountByBundle[strings.ToLower(w.BundleID)]++
					}
				}
				letterGroups := rdGroupAppsByLetter(filtered)
				for _, lg := range letterGroups {
					ui.Text(c, lg.Letter).Padding(2, 4, 0, 4).FontSize(11.5).FontWeight(700).TextColor(sp.secondary)
					ui.Column(c.Key("rd-az-card-"+lg.Letter)).FillWidth().Radius(13).Clip().
						Background(sp.cardBg).Border(0.5, sp.sep).Children(func() {
						for idx, item := range lg.Apps {
							ap := item
							if idx > 0 {
								ui.Box(c).FillWidth().Height(0.5).Margin(0, 0, 0, 52).Background(sp.sep)
							}
							iconKey := ap.BundleID
							if iconKey == "" {
								iconKey = ap.Name
							}
							bmp := a.remoteDesktopAppIconBitmap(st, iconKey, ap.IconPNG)
							_, isQuitting := st.appQuittingPIDs[ap.PID]
							sub := tx.RemoteDesktopAppNotOpen()
							if isQuitting {
								sub = tx.RemoteDesktopAppQuitting()
							} else if ap.Running {
								sub = rdWindowCountSummary(tx, winCountByBundle[strings.ToLower(ap.BundleID)])
							}
							rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-az-app-%s-%d-%s", lg.Letter, idx, iconKey))).
								FillWidth().Padding(9, 13).AlignItems(ui.Start).Label(ap.Name).Disabled(isQuitting)
							rowBtn.Children(func() {
								ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
									renderSnugAppIcon(c, sp, ap.Name, bmp, 30)
									ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
										ui.Text(c, ap.Name).FontSize(14).FontWeight(500).TextColor(sp.label).SingleLine().Ellipsis("…")
										ui.Text(c, sub).FontSize(11.5).TextColor(sp.secondary).SingleLine()
									})
									if ap.Running {
										ui.Box(c).Size(6, 6).Radius(3).Background(sp.green).Shrink(0)
									}
								})
							})
							rowBtn.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopOpenRemoteApp(ap)
							})
						}
					})
				}
				return
			}

			for start := 0; start < len(filtered); start += cols {
				end := min(len(filtered), start+cols)
				ui.Row(c.Key(fmt.Sprintf("rd-sb-row-%d", start))).FillWidth().Gap(gap).AlignItems(ui.Start).Children(func() {
					for idx := start; idx < end; idx++ {
						appEntry := filtered[idx]
						iconKey := appEntry.BundleID
						if iconKey == "" {
							iconKey = appEntry.Name
						}
						bmp := a.remoteDesktopAppIconBitmap(st, iconKey, appEntry.IconPNG)
						_, isQuitting := st.appQuittingPIDs[appEntry.PID]
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-all-app-%d-%s", idx, iconKey))).
							Width(tileW).Padding(4, 2).Radius(12).Label(appEntry.Name).Disabled(isQuitting)
						if btn.Hovered() || btn.Pressed() {
							btn.Background(sp.pillBg)
						}
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								renderSnugAppIcon(c, sp, appEntry.Name, bmp, iconSize)
								ui.Text(c, appEntry.Name).FontSize(11.5).FontWeight(500).TextColor(sp.label).
									SingleLine().MaxWidth(tileW - 4).Ellipsis("…")
								if appEntry.Running {
									ui.Box(c).Size(5, 5).Radius(2.5).Background(sp.green)
								} else {
									ui.Box(c).Size(5, 5)
								}
							})
						})
						btn.OnClick(func() {
							playTouchHapticLight(c)
							a.remoteDesktopOpenRemoteApp(appEntry)
						})
					}
				})
			}
		})
	})
}

// renderRDAppModeHomeBar renders the docked bottom HomeBarView when viewing
// a placed Mac app window on iPhone / iPad, following Kong's active theme palette.
func (a *app) renderRDAppModeHomeBar(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, isMobile bool) {
	st := a.remoteDesktopState()
	sp := rdAppModeColors(p, c.Theme().Dark)
	_, right, bottom, left := c.SafeArea()
	botPad := max(float32(6), bottom)
	sideLeft := max(float32(12), left+8)
	sideRight := max(float32(12), right+8)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""

	label := tx.RemoteDesktopAppBackToLibrary()
	if st.activeAppWindow != nil && strings.TrimSpace(st.activeAppWindow.AppName) != "" {
		label = strings.TrimSpace(st.activeAppWindow.AppName)
	}

	ui.Row(c.Key("rd-app-home-bar-wrap")).FillWidth().Shrink(0).
		Height(40+botPad).Padding(4, sideRight, botPad, sideLeft).AlignItems(ui.Center).
		Background(sp.homeBarBg).BorderWidth(0.5, 0, 0, 0).BorderColor(sp.sep).Children(func() {
		// Left: Lossless Snapshot Camera button.
		camBtn := ui.ButtonBase(c.Key("rd-snug-home-camera")).Size(34, 32).Radius(16).Center().
			Label(tx.RemoteDesktopAppSnapshot()).Shrink(0)
		if camBtn.Pressed() || camBtn.Hovered() {
			camBtn.Background(sp.pillBg)
		}
		camBtn.Children(func() { rdCameraIcon.standardView(c, sp.secondary) })
		camBtn.OnClick(func() {
			playTouchHapticLight(c)
			a.remoteDesktopTakeLosslessSnapshot()
		})

		// Center: Grabber + App Name (tap OR swipe up >= 12pt returns to App Library, Snug HomeBarView).
		centerBtn := ui.ButtonBase(c.Key("rd-app-home-bar")).Grow(1).Height(34).Radius(13).Center().
			Label(tx.RemoteDesktopAppLibraryTitle())
		if centerBtn.Pressed() || centerBtn.Hovered() {
			centerBtn.Background(sp.pillBg)
		}
		centerBtn.Children(func() {
			ui.Column(c).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(36, 3.5).Radius(2).Background(sp.homeGrabber)
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					rdChevronUpIcon.standardView(c, sp.secondary).Shrink(0)
					ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(sp.label).SingleLine().MaxWidth(170).Ellipsis("…")
				})
			})
		})
		centerBtn.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				st.homeBarSwipeActive = true
				st.homeBarSwipeStartY = ev.Y
				return true
			case ui.InputPointerMove:
				if st.homeBarSwipeActive && (st.homeBarSwipeStartY-ev.Y) >= 12 {
					st.homeBarSwipeActive = false
					playTouchHapticSelection(c)
					a.remoteDesktopOpenAppLibrary(st)
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
					return true
				}
				return st.homeBarSwipeActive
			case ui.InputPointerUp:
				if st.homeBarSwipeActive {
					st.homeBarSwipeActive = false
					playTouchHapticSelection(c)
					a.remoteDesktopOpenAppLibrary(st)
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
					return true
				}
				return false
			}
			return false
		})
		// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
		centerBtn.OnClick(func() {
			st.homeBarSwipeActive = false
			playTouchHapticSelection(c)
			a.remoteDesktopOpenAppLibrary(st)
			a.syncRemoteDesktopNativeInteraction()
			a.invalidateAllWindows()
		})

		// Right: Keyboard + More (⋯) buttons.
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			kbBtn := ui.ButtonBase(c.Key("rd-snug-home-kb")).Size(34, 32).Radius(16).Center().
				Label(tx.RemoteDesktopKeyboard()).Disabled(!controlling)
			kbCol := sp.secondary
			if !controlling {
				kbCol = sp.tertiary
			} else if kbBtn.Pressed() || kbBtn.Hovered() {
				kbBtn.Background(sp.pillBg)
			}
			kbBtn.Children(func() { rdKeyboardIcon.standardView(c, kbCol) })
			kbBtn.OnClick(func() {
				playTouchHapticSelection(c)
				st.keyboardOpen = !st.keyboardOpen
				if st.keyboardOpen {
					st.mobileSheetOpen = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(true)
					} else {
						st.kbPendingFocus = true
						st.kbFocusBind = true
					}
				} else {
					st.kbFocusBind = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(false)
					} else {
						a.blurFocusedInputs(c)
					}
				}
				a.invalidateAllWindows()
			})

			moreBtn := ui.ButtonBase(c.Key("rd-snug-home-more")).Size(34, 32).Radius(16).Center().
				Label(tx.RemoteDesktopMoreControls())
			if moreBtn.Pressed() || moreBtn.Hovered() {
				moreBtn.Background(sp.pillBg)
			}
			moreBtn.Children(func() { rdMoreIcon.standardView(c, sp.secondary) })
			moreBtn.OnClick(func() {
				playTouchHapticSelection(c)
				st.mobileSheetOpen = !st.mobileSheetOpen
				a.invalidateAllWindows()
			})
		})
	})
}

// MARK: - Desktop Mode WindowSpot & Bring / Put Back (Snug WindowSpot + Desk.bring)

type rdWindowSpotKind int

const (
	rdSpotHidden rdWindowSpotKind = iota
	rdSpotOnThisDisplay
	rdSpotOtherDisplay
	rdSpotFullScreen
)

// rdWindowSpot implements Snug WindowSpot.init(frame:shown:displays:): classifies
// where a window lives relative to the currently streamed display using its center
// point in global display coordinates.
func rdWindowSpot(w kongd.RemoteHostWindow, displays []kongd.RemoteHostDisplay, currentDisplayID uint32) (rdWindowSpotKind, string) {
	if w.Minimized || w.Width <= 0 || w.Height <= 0 {
		return rdSpotHidden, ""
	}
	cx := w.X + float64(w.Width)*0.5
	cy := w.Y + float64(w.Height)*0.5
	var host *kongd.RemoteHostDisplay
	for i := range displays {
		d := &displays[i]
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if cx >= d.X && cx < d.X+float64(d.Width) && cy >= d.Y && cy < d.Y+float64(d.Height) {
			host = d
			break
		}
	}
	if host == nil {
		return rdSpotHidden, ""
	}
	if w.IsOnScreen {
		if currentDisplayID != 0 && host.ID == currentDisplayID {
			return rdSpotOnThisDisplay, host.Name
		}
		return rdSpotOtherDisplay, host.Name
	}
	if math.Abs(w.X-host.X) <= 2 && math.Abs(w.Y-host.Y) <= 2 &&
		math.Abs(float64(w.Width-host.Width)) <= 2 && math.Abs(float64(w.Height-host.Height)) <= 2 {
		return rdSpotFullScreen, host.Name
	}
	return rdSpotHidden, ""
}

func rdWindowSpotLabel(tx locales.Messages, spot rdWindowSpotKind, displayName string) string {
	switch spot {
	case rdSpotOnThisDisplay:
		return tx.RemoteDesktopWindowSpotHere()
	case rdSpotFullScreen:
		return tx.RemoteDesktopWindowSpotFullScreen()
	case rdSpotOtherDisplay:
		if strings.TrimSpace(displayName) != "" {
			return strings.TrimSpace(displayName)
		}
		return tx.RemoteDesktopWindowSpotOther()
	default:
		return tx.RemoteDesktopWindowSpotHidden()
	}
}

// rdDesktopWindowRow renders a Desktop Mode window picker item with Snug's
// WindowSpot subtitle and one-tap "Bring here" / "Put Back" action button.
func (a *app) rdDesktopWindowRow(
	c *ui.Context,
	key string,
	ch rdChromePalette,
	tx locales.Messages,
	title, spotLabel string,
	selected, disabled, canBring, brought, onThisDisplay bool,
	onViewOnly func(),
	onBringOrPutBack func(),
) {
	ui.Row(c.Key(key+"-wrap")).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		btn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).MinHeight(34).Padding(6, 8).Radius(8).
			AlignItems(ui.Center).Label(title).Disabled(disabled).AccessSelected(selected)
		if selected {
			btn.Background(ch.pillHover)
		} else if btn.Hovered() {
			btn.Background(ch.pillBg)
		}
		btn.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					if spotLabel != "" {
						ui.Text(c, spotLabel).FontSize(10.5).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					}
				})
				if selected {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
				}
			})
		})
		btn.OnClick(onViewOnly)

		if canBring && (brought || !onThisDisplay) {
			actLbl := tx.RemoteDesktopWindowBring()
			actKey := key + "-bring"
			if brought {
				actLbl = tx.RemoteDesktopAppPutBack()
				actKey = key + "-putback"
			}
			act := ui.ButtonBase(c.Key(actKey)).Height(26).Padding(0, 9).Radius(7).Center().Shrink(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(actLbl).Disabled(disabled)
			if act.Hovered() {
				act.Background(ch.pillHover)
			}
			act.Children(func() {
				col := ch.accent
				if brought {
					col = ch.fgPrimary
				}
				ui.Text(c, actLbl).FontSize(11).FontWeight(600).TextColor(col).SingleLine()
			})
			act.OnClick(onBringOrPutBack)
		}
	})
}

// remoteDesktopBringDesktopWindow implements Snug Desk.bring: centers a window
// from another display/Space onto the currently streamed Desktop Mode display
// without resizing or zooming, recording it for one-tap Put Back or disconnect restore.
func (a *app) remoteDesktopBringDesktopWindow(win kongd.RemoteHostWindow, displayID uint32) {
	st := a.remoteDesktopState()
	if st.desktopBroughtWinIDs == nil {
		st.desktopBroughtWinIDs = map[uint32]bool{}
	}
	st.desktopBroughtWinIDs[win.ID] = true
	a.invalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	action := "bring"
	if displayID != 0 {
		action = fmt.Sprintf("bring:%d", displayID)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    action,
		}, nil)
		cancel()
		if err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.desktopBroughtWinIDs, win.ID)
			})
			return
		}
		var winOut struct {
			Windows []kongd.RemoteHostWindow `json:"windows"`
		}
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		if _, wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
		rCancel()
	}()
}

// remoteDesktopPutBackDesktopWindow implements Snug Desk.putBackBrought: returns
// a previously brought Desktop Mode window to its original display/position.
func (a *app) remoteDesktopPutBackDesktopWindow(win kongd.RemoteHostWindow) {
	st := a.remoteDesktopState()
	delete(st.desktopBroughtWinIDs, win.ID)
	a.invalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    "put_back",
		}, nil)
		cancel()
		if err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.desktopBroughtWinIDs == nil {
					cur.desktopBroughtWinIDs = map[uint32]bool{}
				}
				cur.desktopBroughtWinIDs[win.ID] = true
			})
			return
		}
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			a.remoteDesktopShowToast(a.msg().RemoteDesktopAppToastRestored())
		})
		var winOut struct {
			Windows []kongd.RemoteHostWindow `json:"windows"`
		}
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		if _, wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
		rCancel()
	}()
}
