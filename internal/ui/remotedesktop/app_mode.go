package remotedesktop

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"sync"
	"time"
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

func rdAppModeColors(p kit.Palette, dark bool) rdAppModePalette {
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
func (r *Controller) remoteDesktopDefaultViewMode(c *ui.Context) string {
	if r.host.IsDesktopPlatform() {
		return rdViewModeDesktop
	}
	if c != nil && kit.IsPhoneWorkspace(c) {
		return rdViewModeApp
	}
	if c == nil && r.host.PhoneWorkspace() {
		return rdViewModeApp
	}
	return rdViewModeDesktop
}

func (r *Controller) remoteDesktopIsAppMode(st *remoteDesktopState) bool {
	if st == nil || r.host.IsDesktopPlatform() {
		return false
	}
	return st.appLib.viewMode == rdViewModeApp
}

// ensureRemoteDesktopDefaultViewMode resolves the initial view mode once per
// remote session without ever overriding an explicit manual user switch.
func (r *Controller) ensureRemoteDesktopDefaultViewMode(c *ui.Context) {
	st := r.remoteDesktopState()
	if r.host.IsDesktopPlatform() {
		st.appLib.viewMode = rdViewModeDesktop
		st.appLib.appModeHome = false
		return
	}
	if st.appLib.viewMode != "" {
		return
	}
	mode := r.remoteDesktopDefaultViewMode(c)
	st.appLib.viewMode = mode
	if mode == rdViewModeApp {
		if st.appLib.appTab == "" {
			st.appLib.appTab = "running"
		}
		// Snug App Mode uses native touch (single-finger scroll + tap + long-press right-click).
		st.cursorClip.trackpadMode = false
		r.remoteDesktopOpenAppLibrary(st)
	}
}

// remoteDesktopOpenAppLibrary reveals the App Library home, unlocks MRU
// ordering for the first refresh (Snug AppCatalog reorder=true), resets any
// min-width-stepped virtual display back to base width (Snug Desk.showList ->
// matchWidth), and ensures the live monitor loop is running.
func (r *Controller) remoteDesktopOpenAppLibrary(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appLib.appModeHome = true
	st.appLib.appOrderLocked = false
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appLib.appSelectedKey = ""
	st.appStage.appRunningScroll.Y = 0
	st.appStage.appAllScroll.Y = 0
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopDismissAppScreenshot(st)
	if st.avDisplay.virtualDisplayOn && st.avDisplay.virtualDisplayID != 0 && st.client != nil &&
		st.avDisplay.virtualBaseW > 0 && st.avDisplay.virtualBaseH > 0 &&
		(absInt(st.avDisplay.virtualDisplayW-st.avDisplay.virtualBaseW) > 8 || absInt(st.avDisplay.virtualDisplayH-st.avDisplay.virtualBaseH) > 8) {
		st.avDisplay.virtualResizeGen++
		rGen := st.avDisplay.virtualResizeGen
		r.remoteDesktopResizeVirtualDisplay(st.gen, rGen, st.avDisplay.virtualBaseW, st.avDisplay.virtualBaseH)
	}
	r.remoteDesktopRefreshAppLibrary()
	r.remoteDesktopEnsureAppLibraryRefreshLoop()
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
	if st == nil || !st.appStage.appDefaultZoomSet {
		return 2
	}
	return st.appStage.appDefaultZoom
}

// remoteDesktopSetDefaultZoom implements Snug DeskSet.setDefaultZoom: updates
// the default auto-zoom steps and clears per-app overrides on the host.
func (r *Controller) remoteDesktopSetDefaultZoom(steps int) {
	if steps < -4 {
		steps = -4
	} else if steps > 8 {
		steps = 8
	}
	st := r.remoteDesktopState()
	st.appStage.appDefaultZoom = steps
	st.appStage.appDefaultZoomSet = true
	r.host.InvalidateAllWindows()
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
	st.appStage.appNoticeTitle = ""
	st.appStage.appNoticeDetail = ""
	st.appStage.appNoticeKind = ""
	st.appStage.appNoticePID = 0
	st.appStage.appNoticeApp = ""
}

func remoteDesktopSetAppNotice(st *remoteDesktopState, kind, title, detail string, pid int, appName string) {
	if st == nil {
		return
	}
	st.appStage.appNoticeKind = kind
	st.appStage.appNoticeTitle = title
	st.appStage.appNoticeDetail = detail
	st.appStage.appNoticePID = pid
	st.appStage.appNoticeApp = appName
	// Snug TouchHomeView: scroll back to top whenever a NoticeBanner appears.
	st.appStage.appRunningScroll.Y = 0
	st.appStage.appAllScroll.Y = 0
}

func remoteDesktopClearAppBusy(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appStage.appBusyLabel = ""
	st.appStage.appBusySubtitle = ""
	st.appStage.appBusyStatus = ""
	st.appStage.appBusyIconKey = ""
}

func remoteDesktopSetAppBusy(st *remoteDesktopState, label, subtitle, status, iconKey string) {
	if st == nil {
		return
	}
	st.appStage.appBusyLabel = label
	st.appStage.appBusySubtitle = subtitle
	st.appStage.appBusyStatus = status
	st.appStage.appBusyIconKey = iconKey
}

func (r *Controller) remoteDesktopAppModeDesiredVirtualSize(st *remoteDesktopState) (int, int) {
	var w, h float64
	if st != nil && st.appStage.appStageW > 0 && st.appStage.appStageH > 0 {
		w, h = float64(st.appStage.appStageW), float64(st.appStage.appStageH)
	} else if st != nil && st.viewportHUD.lastCanvasW > 0 && st.viewportHUD.lastCanvasH > 0 {
		w, h = float64(st.viewportHUD.lastCanvasW), float64(st.viewportHUD.lastCanvasH)
	} else if w0, h0 := r.host.ViewportSize(nil); w0 > 0 && h0 > 0 {
		w, h = float64(w0), float64(max(240, h0-100))
	}
	return rdAppModeVirtualSize(w, h, r.host.PhoneWorkspace())
}

// remoteDesktopEnsureAppModeVirtualDisplayAsync creates and streams the mobile
// aspect-matched virtual display in the background as soon as App Mode connects
// or activates (Snug ScreenPlan).
func (r *Controller) remoteDesktopEnsureAppModeVirtualDisplayAsync(gen uint64) {
	st := r.remoteDesktopState()
	if st.client == nil || st.avDisplay.virtualDisplayOn || st.appStage.appVirtualEnsuring {
		return
	}
	if !st.status.RemoteDesktopControl || !st.status.AccessibilityReady {
		return
	}
	client := st.client
	w, h := r.remoteDesktopAppModeDesiredVirtualSize(st)
	st.appStage.appVirtualEnsuring = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Display kongproto.RemoteHostDisplay `json:"display"`
		}
		_, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.appStage.appVirtualEnsuring = false
			if cur.client != client || !r.remoteDesktopIsAppMode(cur) {
				return
			}
			if err != nil || out.Display.ID == 0 {
				if cur.stream == nil && !cur.busy && cur.targetValid() {
					r.startRemoteDesktopTarget(cur.target, false)
				}
				return
			}
			cur.avDisplay.virtualDisplayOn = true
			cur.avDisplay.virtualDisplayID = out.Display.ID
			cur.avDisplay.virtualDisplayW = w
			cur.avDisplay.virtualDisplayH = h
			cur.avDisplay.virtualBaseW = w
			cur.avDisplay.virtualBaseH = h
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
				r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			}
		})
	}()
}

// remoteDesktopSetViewMode manually switches between Desktop Mode and Snug App Mode
// on mobile devices (iPhone / iPad). PC stays strictly in Desktop Mode.
func (r *Controller) remoteDesktopSetViewMode(mode string) {
	st := r.remoteDesktopState()
	if r.host.IsDesktopPlatform() {
		st.appLib.viewMode = rdViewModeDesktop
		st.appLib.appModeHome = false
		return
	}
	if mode != rdViewModeDesktop && mode != rdViewModeApp {
		return
	}
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	remoteDesktopClearAppNotice(st)
	if st.appLib.viewMode == mode {
		if mode == rdViewModeApp {
			if st.appLib.appModeHome {
				if st.appLib.activeAppWindow != nil {
					r.remoteDesktopReturnToPlaced()
				} else {
					st.appLib.appModeHome = false
					st.appLib.appOrderLocked = false
				}
			} else {
				r.remoteDesktopOpenAppLibrary(st)
			}
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		}
		return
	}
	st.appLib.viewMode = mode
	st.closeMenus()
	if mode == rdViewModeApp {
		if st.appLib.appTab == "" {
			st.appLib.appTab = "running"
		}
		st.cursorClip.trackpadMode = false
		r.remoteDesktopOpenAppLibrary(st)
		// Automatically create a portrait/aspect-matched mobile virtual display so
		// apps open full-bleed with readable text instead of letterboxed 16:9.
		if !st.avDisplay.virtualDisplayOn && st.client != nil {
			r.remoteDesktopEnsureAppModeVirtualDisplayAsync(st.gen)
		}
	} else {
		st.appLib.appModeHome = false
		st.appLib.appOrderLocked = false
		st.appLib.activeAppWindow = nil
		st.appStage.activeAppZoom = 0
		st.appStage.activeAppZoomable = false
		st.appStage.activeAppWidth = 0
		remoteDesktopClearAppBusy(st)
		if st.appLib.appModeUsed && st.client != nil {
			r.remoteDesktopRestoreAppWindows(false)
		}
		// Tear down the mobile virtual display and return to the Mac's physical monitor.
		if st.avDisplay.virtualDisplayOn && st.client != nil {
			r.remoteDesktopToggleVirtualDisplay()
		}
	}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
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
func (r *Controller) remoteDesktopEnsureAppLibraryRefreshLoop() {
	st := r.remoteDesktopState()
	if st.client == nil || st.appLib.appRefreshRunning || !st.open || !r.remoteDesktopIsAppMode(st) {
		return
	}
	gen := st.gen
	st.appLib.appRefreshRunning = true
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		verifyTick := 0
		for range ticker.C {
			action := ""
			var client *kongrpc.Client
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if !cur.open || cur.client == nil || !r.remoteDesktopIsAppMode(cur) {
					cur.appLib.appRefreshRunning = false
					return
				}
				client = cur.client
				// Prune expired optimistic closing/quitting badges.
				now := time.Now()
				for wid, ts := range cur.appStage.appClosingWinIDs {
					if now.Sub(ts) > 6*time.Second {
						delete(cur.appStage.appClosingWinIDs, wid)
					}
				}
				for pid, ts := range cur.appStage.appQuittingPIDs {
					if now.Sub(ts) > 60*time.Second {
						delete(cur.appStage.appQuittingPIDs, pid)
					}
				}
				// Snug Desk.followReplacement: keep polling for cold-start replacement
				// windows even while App Library is visible!
				if !cur.busy && cur.appStage.appReplacePID > 0 && now.Before(cur.appStage.appReplaceUntil) {
					action = "verify_placed"
					return
				}
				if cur.appLib.appModeHome {
					if !cur.busy && !cur.appLib.appsLoading {
						action = "refresh_home"
					}
					return
				}
				verifyTick++
				if !cur.busy && cur.appLib.activeAppWindow != nil && verifyTick%2 == 0 {
					action = "verify_placed"
				}
			})
			switch action {
			case "":
				if client == nil {
					return
				}
			case "refresh_home":
				r.remoteDesktopRefreshAppLibrary()
			case "verify_placed":
				r.remoteDesktopVerifyPlacedWindow(gen, client)
			}
		}
	}()
}

// remoteDesktopVerifyPlacedWindow implements Snug Desk.verify + Desk.followReplacement:
// checks if the placed window was closed/minimized outside Kong and either follows
// a newly opened replacement window for the same PID or returns to App Library.
func (r *Controller) remoteDesktopVerifyPlacedWindow(gen uint64, client *kongrpc.Client) {
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var winOut struct {
		Windows []kongproto.RemoteHostWindow `json:"windows"`
	}
	if _, err := client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); err != nil {
		return
	}
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.open || cur.client != client || !r.remoteDesktopIsAppMode(cur) {
			return
		}
		cur.windows = winOut.Windows

		// 1. Snug Desk.followReplacement: if a placed window disappeared outside Kong
		//    (e.g. Electron/ChatGPT cold-start splash replaced by main window), watch
		//    even while App Library is visible and auto-place the new window!
		if cur.appStage.appReplacePID > 0 {
			if time.Now().After(cur.appStage.appReplaceUntil) {
				cur.appStage.appReplacePID = 0
				cur.appStage.appReplaceKnown = nil
				return
			}
			for _, w := range winOut.Windows {
				if w.PID == cur.appStage.appReplacePID && w.IsOnScreen && !w.Minimized && w.Width >= 80 && w.Height >= 60 {
					if _, known := cur.appStage.appReplaceKnown[w.ID]; !known {
						cur.appStage.appReplacePID = 0
						cur.appStage.appReplaceKnown = nil
						r.remoteDesktopFocusAppWindow(w)
						return
					}
				}
			}
			return
		}

		// 2. Verify activeAppWindow still exists and is shown on screen (Snug Desk.verify).
		if cur.appLib.appModeHome || cur.appLib.activeAppWindow == nil {
			return
		}
		activeID := cur.appLib.activeAppWindow.ID
		activePID := cur.appLib.activeAppWindow.PID
		for _, w := range winOut.Windows {
			if w.ID == activeID {
				// Window minimized, app hidden (Cmd+H), or hidden-on-close (WeChat/Lark):
				// return to App Library while preserving activeAppWindow & restore ledger.
				if w.Minimized || !w.IsOnScreen {
					r.remoteDesktopOpenAppLibrary(cur)
				}
				return
			}
		}

		// Window disappeared outside Kong: start 10s replacement watch (Snug Desk.replaceWait = 10s)
		// and show App Library meanwhile.
		// If it was a .workspace zoomable app (VS Code / Cursor) with zoom > 0,
		// surface Snug's zoomLeftBehind notice (LeftBehindLedger.add).
		closedApp := cur.appLib.activeAppWindow.AppName
		closedBundle := cur.appLib.activeAppWindow.BundleID
		closedZoom := cur.appStage.activeAppZoom
		known := make(map[uint32]struct{})
		for _, w := range winOut.Windows {
			if w.PID == activePID {
				known[w.ID] = struct{}{}
			}
		}
		known[activeID] = struct{}{}
		cur.appLib.activeAppWindow = nil
		cur.appStage.activeAppZoom = 0
		cur.appStage.activeAppZoomable = false
		cur.appStage.activeAppWidth = 0
		r.remoteDesktopOpenAppLibrary(cur)
		cur.appStage.appReplacePID = activePID
		cur.appStage.appReplaceKnown = known
		cur.appStage.appReplaceUntil = time.Now().Add(10 * time.Second)
		if closedZoom > 0 && rdIsWorkspaceZoomApp(closedBundle) {
			tx := r.host.Msg()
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

func rdWindowsEqual(a, b []kongproto.RemoteHostWindow) bool {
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

func rdAppsEqual(a, b []kongproto.RemoteHostApp) bool {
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
	groups := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, "", st.appLib.appShownOrder, st.appLib.appShownWinOrder, !reorder && st.appLib.appOrderLocked)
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
	st.appLib.appShownOrder = order
	st.appLib.appShownWinOrder = winOrder
	st.appLib.appOrderLocked = true
}

func (r *Controller) remoteDesktopRefreshAppLibrary() {
	st := r.remoteDesktopState()
	if st.client == nil || st.appLib.appsLoading {
		return
	}
	client := st.client
	gen := st.gen
	beforeForget := st.appLib.appForgetGen
	reorder := !st.appLib.appOrderLocked
	st.appLib.appsLoading = true
	needIcons := len(st.appLib.remoteApps) == 0
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		var appOut struct {
			Apps []kongproto.RemoteHostApp `json:"apps"`
		}
		var winErr, appErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, winErr = client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
		}()
		go func() {
			defer wg.Done()
			_, appErr = client.Call(ctx, "remotehost.apps", map[string]any{"include_icons": needIcons}, &appOut)
		}()
		wg.Wait()
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.appLib.appsLoading = false
			if winErr == nil || appErr == nil {
				cur.appLib.appsLoaded = true
			}
			// Discard stale refresh snapshots if a local close/quit/reset occurred mid-flight
			// (Snug AppCatalog forgotten counter).
			if cur.appLib.appForgetGen != beforeForget {
				return
			}
			changed := false
			if winErr == nil && (len(winOut.Windows) > 0 || cur.windows == nil || len(cur.windows) > 0) {
				if !rdWindowsEqual(cur.windows, winOut.Windows) {
					cur.windows = winOut.Windows
					changed = true
				}
			}
			if appErr == nil && (len(appOut.Apps) > 0 || cur.appLib.remoteApps == nil) {
				if !needIcons && len(cur.appLib.remoteApps) > 0 {
					byKey := make(map[string][]byte, len(cur.appLib.remoteApps)*2)
					for _, prev := range cur.appLib.remoteApps {
						if len(prev.IconPNG) == 0 {
							continue
						}
						if prev.Path != "" {
							byKey["p:"+prev.Path] = prev.IconPNG
						}
						if prev.BundleID != "" {
							byKey["b:"+strings.ToLower(prev.BundleID)] = prev.IconPNG
						}
					}
					for i := range appOut.Apps {
						if len(appOut.Apps[i].IconPNG) > 0 {
							continue
						}
						if pngBytes := byKey["p:"+appOut.Apps[i].Path]; len(pngBytes) > 0 {
							appOut.Apps[i].IconPNG = pngBytes
						} else if pngBytes := byKey["b:"+strings.ToLower(appOut.Apps[i].BundleID)]; len(pngBytes) > 0 {
							appOut.Apps[i].IconPNG = pngBytes
						}
					}
				}
				if !rdAppsEqual(cur.appLib.remoteApps, appOut.Apps) {
					cur.appLib.remoteApps = appOut.Apps
					changed = true
				}
			}
			// Clear activeAppWindow if it was closed on the host.
			if cur.appLib.activeAppWindow != nil && winErr == nil {
				found := false
				for _, w := range cur.windows {
					if w.ID == cur.appLib.activeAppWindow.ID {
						if *cur.appLib.activeAppWindow != w {
							changed = true
						}
						wCopy := w
						cur.appLib.activeAppWindow = &wCopy
						found = true
						break
					}
				}
				if !found {
					closedApp := cur.appLib.activeAppWindow.AppName
					closedBundle := cur.appLib.activeAppWindow.BundleID
					closedZoom := cur.appStage.activeAppZoom
					_, wasClosing := cur.appStage.appClosingWinIDs[cur.appLib.activeAppWindow.ID]
					_, wasQuitting := cur.appStage.appQuittingPIDs[cur.appLib.activeAppWindow.PID]
					cur.appLib.activeAppWindow = nil
					cur.appStage.activeAppZoom = 0
					cur.appStage.activeAppZoomable = false
					cur.appStage.activeAppWidth = 0
					if !wasClosing && !wasQuitting && closedZoom > 0 && rdIsWorkspaceZoomApp(closedBundle) {
						tx := r.host.Msg()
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
			if winErr == nil && len(cur.appStage.appClosingWinIDs) > 0 {
				liveWin := make(map[uint32]bool, len(cur.windows))
				for _, w := range cur.windows {
					liveWin[w.ID] = true
				}
				for wid := range cur.appStage.appClosingWinIDs {
					if !liveWin[wid] {
						delete(cur.appStage.appClosingWinIDs, wid)
					}
				}
			}
			if appErr == nil && len(cur.appStage.appQuittingPIDs) > 0 {
				livePID := make(map[int]bool, len(cur.appLib.remoteApps))
				for _, ap := range cur.appLib.remoteApps {
					if ap.Running && ap.PID > 0 {
						livePID[ap.PID] = true
					}
				}
				for pid := range cur.appStage.appQuittingPIDs {
					if !livePID[pid] {
						delete(cur.appStage.appQuittingPIDs, pid)
					}
				}
			}
			if cur.appLib.appModeHome {
				rdUpdateAppOrderLock(cur, reorder)
			}
			if changed {
				r.invalidateRemoteDesktopWindow()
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
func (r *Controller) remoteDesktopReturnToPlaced() {
	st := r.remoteDesktopState()
	if st.appLib.activeAppWindow == nil {
		st.appLib.appModeHome = false
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	if st.client == nil {
		st.appLib.appModeHome = false
		st.appLib.appConfirmKind = ""
		st.appLib.appConfirmKey = ""
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	r.remoteDesktopFocusAppWindow(*st.appLib.activeAppWindow)
}

func (r *Controller) remoteDesktopToggleMiniMonitor() {
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if !st.appLib.miniMonitor.active {
		r.enterRDMiniMonitor(st)
		return
	}
	r.exitRDMiniMonitor(st)
}

func (r *Controller) enterRDMiniMonitor(st *remoteDesktopState) {
	r.enterRDFloatingPiP(st)
}

func (r *Controller) exitRDMiniMonitor(st *remoteDesktopState) {
	r.exitRDFloatingPiP(st)
}

// OpenHostWithViewMode connects to rec and applies an initial "app" or "desktop" view mode.
//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
func (r *Controller) OpenHostWithViewMode(rec kongproto.HostRecord, viewMode string) {
	if r == nil {
		return
	}
	r.OpenHost(rec)
	if viewMode != rdViewModeApp && viewMode != rdViewModeDesktop {
		return
	}
	st := r.remoteDesktopState()
	st.appLib.viewMode = viewMode
	if viewMode == rdViewModeApp {
		if st.appLib.appTab == "" {
			st.appLib.appTab = "running"
		}
		st.cursorClip.trackpadMode = false
		r.remoteDesktopOpenAppLibrary(st)
	} else {
		st.appLib.appModeHome = false
		st.cursorClip.trackpadMode = !r.host.IsDesktopPlatform()
	}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// RenderCompactStage renders a compact embedded Remote Desktop stream for phone vertical split panes.
//archlint:keep Phase 0 contract for parallel worktree callers; remove in Phase 2
func (r *Controller) RenderCompactStage(c *ui.Context, p kit.Palette, availW, availH float32) bool {
	if r == nil || !r.IsOpen() {
		return false
	}
	st := r.remoteDesktopState()
	tx := r.host.Tx(c)
	ch := remoteDesktopChrome(p)
	bindRemoteDesktopClipboardServices(st, c.Services())
	hostLbl := kit.DisplayHostLabel(st.label)
	if hostLbl == "" {
		hostLbl = tx.RemoteDesktopTitle()
	}
	ui.Column(c.Key("rd-compact-stage")).Fill().Background(ch.stageBg).Clip().Children(func() {
		ui.Row(c.Key("rd-compact-bar")).FillWidth().Height(28).Padding(0, 10).Gap(6).AlignItems(ui.Center).
			Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder).Children(func() {
			dot := ch.emerald
			if st.residency.reconnecting {
				dot = ch.amber
			} else if st.phase != remoteDesktopStreaming {
				dot = ch.accent
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
			ui.Text(c, hostLbl).FontSize(11.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Grow(1).Ellipsis("…")
			expBtn := ui.ButtonBase(c.Key("rd-compact-expand")).Height(22).Padding(0, 8).Radius(11).
				Background(ch.pillBg).Center().Label(tx.MobileRDPiPExpand())
			expBtn.Children(func() {
				ui.Text(c, tx.MobileRDPiPExpand()).FontSize(10.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			})
			expBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				if st.appLib.miniMonitor.active {
					r.exitRDFloatingPiP(st)
				}
				r.FocusSession(st.connMeta.sessionKey)
			})
		})
		ui.Box(c.Key("rd-compact-video")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
				r.renderRDVideoCanvas(c, p, ch, tx, false)
			} else {
				ui.Column(c).Fill().Center().Padding(12).Children(func() {
					ui.Text(c, kit.FirstNonEmptyString(st.detail, tx.RemoteDesktopStatusReconnecting())).
						FontSize(12).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
				})
			}
		})
	})
	return true
}
