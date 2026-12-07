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
	return r.remoteDesktopDefaultViewModeFor(c, r.remoteDesktopState())
}

func (r *Controller) remoteDesktopDefaultViewModeFor(c *ui.Context, st *remoteDesktopState) string {
	if r.host.IsDesktopPlatform() {
		return rdViewModeDesktop
	}
	if st != nil && st.connMeta.embeddedRPBlockID != "" {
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

func (r *Controller) remoteDesktopShouldShowAppLibrary(st *remoteDesktopState) bool {
	if st == nil || !r.remoteDesktopIsAppMode(st) || !st.appLib.appModeHome {
		return false
	}
	return st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady ||
		(st.phase == remoteDesktopConnecting && st.client != nil)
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
	r.closeMobileSoftKeyboard(nil, st)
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
	r.remoteDesktopRefreshAppLibrarySession(st)
	r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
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
		applied := make(chan bool, 1)
		r.host.PostHubUIUpdate(func() {
			cur := r.sessionByGen(gen)
			if cur == nil || !cur.open || cur.gen != gen {
				applied <- false
				return
			}
			cur.appStage.appVirtualEnsuring = false
			if cur.client != client || !r.remoteDesktopIsAppMode(cur) {
				applied <- false
				return
			}
			if err != nil || out.Display.ID == 0 {
				if cur.stream == nil && !cur.busy && cur.targetValid() {
					r.startRemoteDesktopTargetSession(cur, cur.target, false)
				}
				applied <- true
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
			if cur.target.Kind != "display" || cur.target.DisplayID != out.Display.ID || (cur.stream == nil && !cur.busy) {
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			} else if r.isActiveSession(cur) {
				r.invalidateRemoteDesktopWindow()
			}
			applied <- true
		})
		if !<-applied && err == nil && out.Display.ID != 0 && client != nil {
			dCtx, dCancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer dCancel()
			_, _ = client.Call(dCtx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
		}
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
				r.remoteDesktopRefreshAppLibrarySession(st)
			}
			r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
			if !st.avDisplay.virtualDisplayOn && !st.appStage.appVirtualEnsuring && st.client != nil {
				r.remoteDesktopEnsureAppModeVirtualDisplayAsync(st.gen)
			}
		} else {
			st.appStage.appOpGen++
			st.appStage.appReplacePID = 0
			st.appStage.appReplaceKnown = nil
			st.appStage.appReplaceUntil = time.Time{}
			remoteDesktopDismissAppScreenshot(st)
			r.closeMobileSoftKeyboard(nil, st)
			st.appLib.appModeHome = false
			st.cursorClip.trackpadMode = !r.host.IsDesktopPlatform()
			if st.client != nil && (st.avDisplay.virtualDisplayOn || st.avDisplay.virtualDisplayID != 0 || hasKongVirtualDisplay(st.displays)) {
				r.remoteDesktopDisableVirtualDisplay(true, false)
			}
		}
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	st.appLib.viewMode = mode
	st.closeMenus()
	r.closeMobileSoftKeyboard(nil, st)
	r.remoteDesktopSetViewport(1, 0, 0)
	if mode == rdViewModeApp {
		if st.appLib.appTab == "" {
			st.appLib.appTab = "running"
		}
		st.cursorClip.trackpadMode = false
		r.remoteDesktopOpenAppLibrary(st)
		// Automatically create a portrait/aspect-matched mobile virtual display so
		// apps open full-bleed with readable text instead of letterboxed 16:9.
		if !st.avDisplay.virtualDisplayOn && !st.appStage.appVirtualEnsuring && st.client != nil {
			r.remoteDesktopEnsureAppModeVirtualDisplayAsync(st.gen)
		}
	} else {
		st.appStage.appOpGen++
		st.appStage.appReplacePID = 0
		st.appStage.appReplaceKnown = nil
		st.appStage.appReplaceUntil = time.Time{}
		remoteDesktopDismissAppScreenshot(st)
		st.appLib.appModeHome = false
		st.appLib.appOrderLocked = false
		st.appLib.activeAppWindow = nil
		st.appStage.activeAppZoom = 0
		st.appStage.activeAppZoomable = false
		st.appStage.activeAppWidth = 0
		remoteDesktopClearAppBusy(st)
		st.cursorClip.trackpadMode = !r.host.IsDesktopPlatform()
		if st.appLib.appModeUsed && st.client != nil {
			r.remoteDesktopRestoreAppWindows(false)
		}
		// Force-tear down the mobile virtual display and return to the Mac's physical monitor.
		if st.client != nil && (st.avDisplay.virtualDisplayOn || st.avDisplay.virtualDisplayID != 0 || hasKongVirtualDisplay(st.displays)) {
			r.remoteDesktopDisableVirtualDisplay(true, false)
		}
	}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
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

func rdMergeAppIcons(dst, src []kongproto.RemoteHostApp, overwrite bool) bool {
	if len(dst) == 0 || len(src) == 0 {
		return false
	}
	byKey := make(map[string][]byte, len(src)*2)
	for _, item := range src {
		if len(item.IconPNG) == 0 {
			continue
		}
		if item.Path != "" {
			byKey["p:"+item.Path] = item.IconPNG
		}
		if item.BundleID != "" {
			byKey["b:"+strings.ToLower(item.BundleID)] = item.IconPNG
		}
	}
	changed := false
	for i := range dst {
		if !overwrite && len(dst[i].IconPNG) > 0 {
			continue
		}
		pngBytes := byKey["p:"+dst[i].Path]
		if len(pngBytes) == 0 && dst[i].BundleID != "" {
			pngBytes = byKey["b:"+strings.ToLower(dst[i].BundleID)]
		}
		if len(pngBytes) > 0 && len(dst[i].IconPNG) != len(pngBytes) {
			dst[i].IconPNG = pngBytes
			changed = true
		}
	}
	return changed
}

func (r *Controller) remoteDesktopFetchAppIconsAsync(gen uint64, client *kongrpc.Client) {
	st := r.sessionByGen(gen)
	if st == nil || client == nil || st.appLib.iconsPhase != rdAppIconsPending {
		return
	}
	st.appLib.iconsPhase = rdAppIconsLoading
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var appOut struct {
			Apps []kongproto.RemoteHostApp `json:"apps"`
		}
		_, err := client.Call(ctx, "remotehost.apps", map[string]any{"include_icons": true}, &appOut)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.client != client {
				if cur.appLib.iconsPhase == rdAppIconsLoading {
					cur.appLib.iconsPhase = rdAppIconsPending
				}
				return
			}
			if err != nil {
				cur.appLib.iconsPhase = rdAppIconsPending
				return
			}
			cur.appLib.iconsPhase = rdAppIconsLoaded
			rdMergeAppIcons(cur.appLib.remoteApps, appOut.Apps, true)
		})
	}()
}

func (r *Controller) remoteDesktopRefreshAppLibrary() {
	r.remoteDesktopRefreshAppLibrarySession(r.remoteDesktopState())
}

func (r *Controller) remoteDesktopRefreshAppLibrarySession(st *remoteDesktopState) {
	if st == nil || st.client == nil || st.appLib.appsLoading {
		return
	}
	client := st.client
	gen := st.gen
	beforeForget := st.appLib.appForgetGen
	reorder := !st.appLib.appOrderLocked
	st.appLib.appsLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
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
			// Fetch lightweight metadata first so the app list opens immediately;
			// icons stream in separately without blocking selection.
			_, appErr = client.Call(ctx, "remotehost.apps", map[string]any{"include_icons": false}, &appOut)
		}()
		wg.Wait()
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.appLib.appsLoading = false
			if appErr == nil {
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
				if len(cur.appLib.remoteApps) > 0 {
					rdMergeAppIcons(appOut.Apps, cur.appLib.remoteApps, false)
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
			if appErr == nil && len(cur.appLib.remoteApps) > 0 && cur.appLib.iconsPhase == rdAppIconsPending {
				r.remoteDesktopFetchAppIconsAsync(cur.gen, client)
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

// exitRDMiniMonitor restores the screen to where it was shrunk from.
func (r *Controller) exitRDMiniMonitor(st *remoteDesktopState) {
	if st.appLib.miniMonitor.fromPanel && r.isActiveSession(st) && r.remoteDesktopWorkspaceAnchorBlockID() != "" {
		r.dockRemoteDesktopToRightPanel()
		return
	}
	r.exitRDFloatingPiP(st)
}

// OpenHostWithViewMode connects to rec and applies an initial "app" or "desktop" view mode.
// Passing an empty viewMode resumes the session while preserving its current mode.
func (r *Controller) OpenHostWithViewMode(rec kongproto.HostRecord, viewMode string) {
	if r == nil {
		return
	}
	r.OpenHost(rec)
	st := r.remoteDesktopState()
	if st.appLib.miniMonitor.active {
		r.exitRDFloatingPiP(st)
	}
	if viewMode != rdViewModeApp && viewMode != rdViewModeDesktop {
		if r.remoteDesktopIsAppMode(st) && st.appLib.activeAppWindow == nil {
			r.remoteDesktopOpenAppLibrary(st)
		}
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	if st.client != nil {
		r.remoteDesktopSetViewMode(viewMode)
		return
	}
	st.appLib.viewMode = viewMode
	if viewMode == rdViewModeApp {
		if st.appLib.appTab == "" {
			st.appLib.appTab = "running"
		}
		st.cursorClip.trackpadMode = false
		st.appLib.appModeHome = true
	} else {
		st.appLib.appModeHome = false
		st.cursorClip.trackpadMode = !r.host.IsDesktopPlatform()
	}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}
