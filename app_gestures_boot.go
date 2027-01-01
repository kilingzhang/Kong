package main

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/gateway"
	"kong/internal/client/hostsys"
	"kong/internal/client/prefs"
	"kong/internal/client/screenapp"
	"kong/internal/daemonctl"
	"kong/internal/genui/answerui"
	"kong/internal/kongproto"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/internal/ui/workspace"
	"kong/internal/workshopslot"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"
)

func (a *app) handleSidebarGestureWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if a.wsCtrl().NavB.TouchInputActive || !a.wsCtrl().IsDesktopPlatform() {
		return false
	}
	// Pinch is deliberately not consumed: this preview has no pane zoom runtime.
	if ev.Kind != ui.InputScroll || !ev.Precise || ev.Momentum || ev.Mods&ui.Alt != 0 {
		return false
	}
	if ev.Phase == ui.ScrollPhaseEnded || ev.Phase == ui.ScrollPhaseCanceled {
		a.winLifecycle.gestureX = 0
		a.winLifecycle.gestureIgnored = false
		return false
	}
	if ev.Phase == ui.ScrollPhaseBegan {
		a.winLifecycle.gestureX = 0
		a.winLifecycle.gestureIgnored = false
		if ev.DX == 0 && ev.DY == 0 {
			return false
		}
	}
	if !ev.Time.IsZero() && ev.Time.Sub(a.winLifecycle.gestureTime) > 300*time.Millisecond {
		a.winLifecycle.gestureX = 0
		a.winLifecycle.gestureIgnored = false
	}
	if a.winLifecycle.gestureIgnored {
		if !ev.Time.IsZero() {
			a.winLifecycle.gestureTime = ev.Time
		}
		return false
	}
	if math.Abs(float64(ev.DX)) <= math.Abs(float64(ev.DY))*1.5 {
		return false
	}
	// Never steal horizontal scrolling from wide code blocks, diffs, or tables,
	// including when the same finger drag hits the horizontal scroll edge.
	if c != nil && ev.DX != 0 && c.CanScrollUnderPointer(ev.DX, 0) {
		a.winLifecycle.gestureX = 0
		if ev.Phase != ui.ScrollPhaseNone {
			a.winLifecycle.gestureIgnored = true
		}
		if !ev.Time.IsZero() {
			a.winLifecycle.gestureTime = ev.Time
		}
		return false
	}
	if ev.Time.Sub(a.winLifecycle.gestureTime) > 300*time.Millisecond {
		a.winLifecycle.gestureX = 0
	}
	a.winLifecycle.gestureTime = ev.Time
	swipeDX := workspace.TrackpadSwipeDX(ev)
	a.winLifecycle.gestureX += swipeDX
	if a.winLifecycle.gestureX > 80 {
		if !a.collapsed {
			a.wsCtrl().ToggleSidebar()
		}
		a.winLifecycle.gestureX = 0
	}
	if a.winLifecycle.gestureX < -80 {
		if a.collapsed {
			a.wsCtrl().ToggleSidebar()
		}
		a.winLifecycle.gestureX = 0
	}
	return true
}

func (a *app) resetContentHistorySwipe() {
	a.chatCtrl().State.PaletteNav.SwipeDir = 0
	a.chatCtrl().State.PaletteNav.SwipeDist = 0
	a.chatCtrl().State.PaletteNav.SwipeY = 0
	a.chatCtrl().State.PaletteNav.SwipeLocked = false
	a.chatCtrl().State.PaletteNav.SwipeIgnored = false
}

func (a *app) handleContentHistoryGestureWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if a.wsCtrl().NavB.TouchInputActive || !a.wsCtrl().IsDesktopPlatform() || kit.HasTouchPointer(c) {
		return false
	}
	// At phone width the same two-finger back swipe leaves the conversation
	// for the session list, as the edge drag and the Back button do.
	phone := a.wsCtrl().UsesPhoneSessionRoot()
	if ev.Kind != ui.InputScroll || !ev.Precise || ev.Mods != 0 {
		return false
	}
	if ev.Momentum {
		return false
	}
	if ev.Phase == ui.ScrollPhaseBegan {
		a.resetContentHistorySwipe()
		if ev.DX == 0 && ev.DY == 0 {
			return false
		}
	}
	if ev.Phase == ui.ScrollPhaseEnded || ev.Phase == ui.ScrollPhaseCanceled {
		defer a.resetContentHistorySwipe()
		if a.chatCtrl().State.PaletteNav.SwipeLocked && a.chatCtrl().State.PaletteNav.SwipeDir != 0 {
			return true
		}
		return false
	}
	if !phone && a.wsCtrl().IsCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	now := ev.Time
	if now.IsZero() {
		now = time.Now()
	}
	if now.Sub(a.chatCtrl().State.PaletteNav.SwipeTime) > 300*time.Millisecond {
		a.resetContentHistorySwipe()
	}
	swipeDX := workspace.TrackpadSwipeDX(ev)
	// Preserve the trackpad swipe next to the section column that reopens a
	// collapsed left sidebar. The Tasks page has none.
	if !phone && a.collapsed && ev.X < a.wsCtrl().SideColumnTaken()+48 && !a.wsCtrl().EnsureLayout().InPage() && swipeDX < 0 && !a.chatCtrl().State.PaletteNav.SwipeLocked {
		return false
	}
	if a.chatCtrl().State.PaletteNav.SwipeIgnored {
		a.chatCtrl().State.PaletteNav.SwipeTime = now
		return false
	}
	if !a.chatCtrl().State.PaletteNav.SwipeLocked && ev.DX != 0 && c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		a.resetContentHistorySwipe()
		a.chatCtrl().State.PaletteNav.SwipeIgnored = true
		a.chatCtrl().State.PaletteNav.SwipeTime = now
		return false
	}
	if !a.chatCtrl().State.PaletteNav.SwipeLocked {
		a.chatCtrl().State.PaletteNav.SwipeDist += swipeDX
		a.chatCtrl().State.PaletteNav.SwipeY += ev.DY
		a.chatCtrl().State.PaletteNav.SwipeTime = now
		absX := math.Abs(float64(a.chatCtrl().State.PaletteNav.SwipeDist))
		absY := math.Abs(float64(a.chatCtrl().State.PaletteNav.SwipeY))
		if absX < 12 && absY < 12 {
			return false
		}
		a.chatCtrl().State.PaletteNav.SwipeLocked = true
		if absX <= absY*2.0 || absX <= 0 {
			a.chatCtrl().State.PaletteNav.SwipeIgnored = true
			return false
		}
		dir := 1
		if a.chatCtrl().State.PaletteNav.SwipeDist < 0 {
			dir = -1
		}
		canGo := a.chatCtrl().CanNavigateHistory(dir)
		if phone {
			canGo = dir < 0 && a.wsCtrl().CanPopPhoneRoot()
		}
		if !canGo {
			a.chatCtrl().State.PaletteNav.SwipeIgnored = true
			a.chatCtrl().State.PaletteNav.SwipeDir = 0
			a.chatCtrl().State.PaletteNav.SwipeDist = 0
			return false
		}
		a.chatCtrl().State.PaletteNav.SwipeDir = dir
	} else {
		a.chatCtrl().State.PaletteNav.SwipeDist += swipeDX
		a.chatCtrl().State.PaletteNav.SwipeTime = now
	}
	const triggerDist = 80
	if a.chatCtrl().State.PaletteNav.SwipeDir < 0 {
		if a.chatCtrl().State.PaletteNav.SwipeDist <= -triggerDist {
			if phone {
				a.wsCtrl().PopPhoneScreen(c)
			} else {
				a.chatCtrl().NavigateHistory(-1)
			}
			a.resetContentHistorySwipe()
		}
		return true
	}
	if a.chatCtrl().State.PaletteNav.SwipeDir > 0 {
		if a.chatCtrl().State.PaletteNav.SwipeDist >= triggerDist {
			a.chatCtrl().NavigateHistory(1)
			a.resetContentHistorySwipe()
		}
		return true
	}
	return false
}

func (a *app) historySwipeOverlay(c *ui.Context, p kit.Palette) {
	if a.chatCtrl().State.PaletteNav.SwipeDir == 0 || a.chatCtrl().State.PaletteNav.SwipeDist == 0 || time.Since(a.chatCtrl().State.PaletteNav.SwipeTime) > 280*time.Millisecond {
		return
	}
	dir := a.chatCtrl().State.PaletteNav.SwipeDir
	if a.wsCtrl().UsesPhoneSessionRoot() {
		if dir > 0 || !a.wsCtrl().CanPopPhoneRoot() {
			return
		}
	} else if !a.chatCtrl().CanNavigateHistory(dir) {
		return
	}
	prog := min(float32(1), float32(math.Abs(float64(a.chatCtrl().State.PaletteNav.SwipeDist))/80))
	if prog < 0.12 {
		return
	}
	const size = float32(34)
	strip := ui.Row(c.Key("nav-swipe-overlay")).Absolute().Top(0).Bottom(0).AlignItems(ui.Center).IgnoreInput(true)
	icon := navForwardIcon
	if a.chatCtrl().State.PaletteNav.SwipeDir < 0 {
		icon = kit.NavBackIcon
		strip.Left(10 + 12*prog)
	} else {
		strip.Right(10 + 12*prog)
	}
	strip.Children(func() {
		bg := p.SurfaceRaised
		border := p.BorderStrong
		fg := p.Text
		if prog >= 0.85 {
			bg = p.AccentContainer
			border = p.Accent.Alpha(0.5)
			fg = p.AccentOnContainer
		}
		ui.Box(c).Size(size, size).Radius(size/2).Center().Opacity(min(1, 0.35+0.65*prog)).
			Background(bg).Border(1, border).
			Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.18)).
			Children(func() { icon.StandardView(c, fg) })
	})
}

func parseLaunchOptions(args []string, base LaunchOptions) LaunchOptions {
	opts := base
	start := 0
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		start = 1
	}
	for i := start; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-psn_") {
			continue
		}
		key, val, hasEq := strings.Cut(arg, "=")
		nextVal := func() string {
			if hasEq {
				return val
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch key {
		case "--slot":
			opts.Slot = strings.TrimSpace(nextVal())
		case screenapp.Arg:
			opts.ScreenApp = true
		case "--canary":
			if hasEq {
				opts.Canary = val == "" || val == "1" || strings.EqualFold(val, "true")
			} else {
				opts.Canary = true
			}
		case "--canary-user-data":
			opts.CanaryUserDataDir = strings.TrimSpace(nextVal())
		case "--canary-out":
			opts.CanaryOutPath = strings.TrimSpace(nextVal())
		case "--restore-snapshot":
			opts.RestoreSnapshotPath = strings.TrimSpace(nextVal())
		case "--boot-fallback-reason":
			opts.BootFallbackReason = strings.TrimSpace(nextVal())
		case "--upgraded-from-slot":
			opts.UpgradedFromSlot = strings.TrimSpace(nextVal())
		}
	}
	if base.HostResolvedSlot || strings.TrimSpace(os.Getenv("KONG_BOOT_FALLBACK_REASON")) != "" {
		resolved := strings.TrimSpace(os.Getenv("KONG_ACTIVE_SLOT"))
		if resolved == "" {
			resolved = strings.TrimSpace(base.Slot)
		}
		if resolved == "" {
			resolved = "factory"
		}
		opts.Slot = resolved
	} else {
		if opts.Slot == "" {
			opts.Slot = strings.TrimSpace(os.Getenv("KONG_ACTIVE_SLOT"))
		}
		if opts.Slot == "" {
			opts.Slot = "factory"
		}
	}
	if opts.BootFallbackReason == "" {
		opts.BootFallbackReason = strings.TrimSpace(os.Getenv("KONG_BOOT_FALLBACK_REASON"))
	}
	if opts.UpgradedFromSlot == "" {
		opts.UpgradedFromSlot = strings.TrimSpace(os.Getenv("KONG_UPGRADED_FROM_SLOT"))
	}
	if opts.CanaryUserDataDir == "" {
		opts.CanaryUserDataDir = strings.TrimSpace(os.Getenv("KONG_USER_DATA_DIR"))
	}
	return opts
}

func (a *app) clearCreationBootSentinel() {
	if a.subsystems.launchOpts.Canary {
		return
	}
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.Cfg.StateDir})
	if err != nil || cfg.StateDir == "" {
		return
	}
	_ = os.Remove(workshopslot.BootSentinelPath(cfg.StateDir))
}

func (a *app) writeCanaryReportAndQuit() {
	payload, _ := json.Marshal(struct {
		OK             bool   `json:"ok"`
		Slot           string `json:"slot"`
		CoreBuildID    string `json:"core_build_id"`
		PID            int    `json:"pid"`
		Windows        int    `json:"windows"`
		FallbackReason string `json:"fallback_reason,omitempty"`
	}{
		OK:             true,
		Slot:           a.subsystems.launchOpts.Slot,
		CoreBuildID:    CoreBuildID,
		PID:            os.Getpid(),
		Windows:        len(mygo.Windows()),
		FallbackReason: a.subsystems.launchOpts.BootFallbackReason,
	})
	if outPath := a.subsystems.launchOpts.CanaryOutPath; outPath != "" {
		_ = os.MkdirAll(filepath.Dir(outPath), 0700)
		_ = os.WriteFile(outPath, append(payload, '\n'), 0600)
	}
	fmt.Printf("KONG_CANARY_OK %s\n", payload)
	a.allowQuit = true
	mygo.App.Quit()
}

func (a *app) closeAllWindows() {
	for _, w := range mygo.Windows() {
		if !a.allowQuit && w == a.winLifecycle.desktopWin && a.remoteDesktop().IsOpen() {
			a.remoteDesktop().ParkActiveToBackground()
			continue
		}
		w.Close()
	}
}

func (a *app) quitFromTray() {
	a.allowQuit = true
	mygo.App.Quit()
}

func (a *app) shouldAllowQuit(e *mygo.QuitEvent) bool {
	if (e != nil && e.SessionEnding) || a.gwMgr().IsTestAutoQuit() {
		a.allowQuit = true
		return true
	}
	// With no tray recovery/quit surface, retain normal Cmd+Q semantics.
	return a.allowQuit || a.winLifecycle.runtimeReady && a.shell().AppIcon.Tray == nil
}

// draftSaveWait is how long Kong waits for unsent messages to be saved before it
// quits, updates or leaves its server.
const draftSaveWait = 1500 * time.Millisecond

func (a *app) configureLifecycle() {
	mygo.App.OnWindowAllClosed(func() {
		a.chatCtrl().FlushComposerDraftsNow()
		if !a.allowQuit {
			a.backgrounded = a.shell().AppIcon.Tray != nil
			a.shell().UpdateDockVisibility()
		}
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows && !a.allowQuit && a.winLifecycle.runtimeReady {
			a.wsCtrl().OpenMainWindow()
		}
	})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		a.chatCtrl().FlushComposerDraftsNow()
		if a.shouldAllowQuit(e) {
			return
		}
		e.PreventDefault()
		a.backgrounded = true
		a.closeAllWindows()
		a.shell().UpdateDockVisibility()
	})
	mygo.App.OnQuitCanceled(func() {
		a.allowQuit = false
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		a.releaseSingleInstance()
		a.chatCtrl().FlushComposerDraftsSync(draftSaveWait)
		a.stopBotNotices()
		a.remoteDesktop().CloseAll(true)
		a.waitForScreenApps(screenAppQuitWait)
		a.voice().CloseSpeechRuntime()
		a.shell().StopUpdaterRuntime()
		a.cloudMesh().StopRuntime()
		a.gwMgr().ShutdownRemoteHub()
		a.gwMgr().CloseClientCache()
		a.gwMgr().StopIsolatedServerIfIdle()
		a.gwMgr().DisconnectServerClient()
		a.shell().DestroyTray()
	})
}

func shouldEnforceSingleInstance(opts LaunchOptions) bool {
	if !kit.PlatformDesktop || opts.Canary || opts.CanaryUserDataDir != "" {
		return false
	}
	if os.Getenv("MYGO_AUTOMATION") != "" || os.Getenv("KONG_ALLOW_MULTI_INSTANCE") == "1" || os.Getenv("KONG_TEST_AUTO_QUIT") != "" {
		return false
	}
	if len(os.Args) > 0 {
		base := strings.ToLower(filepath.Base(os.Args[0]))
		if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
			return false
		}
	}
	return true
}

func (a *app) releaseSingleInstance() {
	if a == nil || a.winLifecycle.singleInstance == nil {
		return
	}
	a.winLifecycle.singleInstance.Release()
	a.winLifecycle.singleInstance = nil
}

// runMain starts the app. Started with answerui.PreviewArg, as the server's
// preview_ui tool does, it only draws one block headless: no window, no
// settings, no single-instance guard.
func runMain(args []string, baseOpts LaunchOptions) int {
	if len(args) > 1 && args[1] == answerui.PreviewArg {
		return answerview.RunPreviewCommand(os.Stdin, os.Stdout)
	}
	daemonctl.LiftToNormalPriority()
	kongproto.SetTransportWords(kit.TransportErrorText)
	opts := parseLaunchOptions(args, baseOpts)
	if opts.Canary && opts.CanaryUserDataDir == "" {
		if tmp, err := os.MkdirTemp("", "kong-canary-userdata-*"); err == nil {
			opts.CanaryUserDataDir = tmp
			defer os.RemoveAll(tmp)
		}
	}
	if opts.CanaryUserDataDir != "" {
		mygo.App.SetPath(mygo.PathUserData, opts.CanaryUserDataDir)
	}
	// Before the single-instance guard: a screen app runs beside the app that
	// started it.
	if opts.ScreenApp {
		return runScreenApp()
	}
	var singleInstance *hostsys.SingleInstanceGuard
	if shouldEnforceSingleInstance(opts) {
		guard, primary, err := hostsys.AcquireSingleInstance(hostsys.DefaultSingleInstanceScopeDir())
		if err != nil {
			log.Printf("Single instance check: %v", err)
		} else if !primary {
			return 0
		} else {
			singleInstance = guard
		}
	}
	a := newApp()
	a.winLifecycle.singleInstance = singleInstance
	defer a.releaseSingleInstance()
	defer a.chatCtrl().FlushComposerDraftsSync(draftSaveWait)
	defer a.shell().CloseDiagnostics()
	defer a.term.Shutdown()
	defer a.mobileRuntime().StopLiveActivityRuntime()
	defer a.mobileRuntime().StopKeepAliveRuntime()
	defer a.cloudMesh().StopRuntime()
	defer a.gwMgr().ShutdownRemoteHub()
	a.subsystems.launchOpts = opts
	// Cmd+Tab and the Dock are what screen apps are for, so only macOS has them.
	if runtime.GOOS == "darwin" && kit.PlatformDesktop && !opts.Canary {
		a.subsystems.screenApps.command = screenAppCommand(opts.Slot)
	}
	if err := a.loadPreferences(); err != nil {
		log.Printf("Settings: %v", err)
		a.setSettingsError(errLoadPreferences, err)
	}
	a.shell().InstallGoCrashOutput()
	a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
	if opts.Canary {
		a.persistSettings = false
		a.shell().Onboarding.Open = false
		a.shell().Screensaver.Open = false
	}
	a.shell().RefreshSystemAppearance()
	a.syncNativeAppearance()
	if !opts.Canary && os.Getenv("KONG_OPEN_ONBOARDING") == "1" && os.Getenv("KONG_SKIP_ONBOARDING") != "1" {
		a.shell().Onboarding.PromptChecked = true
		a.shell().StartOnboarding(false)
	}
	if !opts.Canary && !a.shell().Onboarding.Open && os.Getenv("KONG_OPEN_SCREENSAVER") == "1" {
		a.shell().StartScreensaver()
	}
	if a.prefs.Interface.Language != "" {
		mygo.App.SetLocale(a.prefs.Interface.Language)
	}
	if kit.PlatformDesktop {
		a.configureLifecycle()
		mygo.Theme.OnUpdated(func() {
			a.shell().UpdateAppIcon()
		})
		hostsys.ObserveSystemAppearance(func() {
			mygo.RunOnMain(func() {
				a.shell().UpdateAppIcon()
			})
		})
	}
	mygo.App.OnLocaleChanged(func(string) {
		a.refreshLocalizedChrome()
	})
	mygo.App.OnOpenURL(func(rawURL string) {
		mygo.RunOnMain(func() {
			a.handleOpenURL(rawURL)
		})
	})
	mygo.App.OnOpenFile(func(path string) {
		mygo.RunOnMain(func() {
			a.handleOpenFile(path)
		})
	})
	mygo.App.OnNotificationClick(func(id string) {
		mygo.RunOnMain(func() {
			a.handleNotificationClick(id)
		})
	})
	if !opts.Canary {
		for _, p := range parseOpenPathArgs(args) {
			a.handleOpenFile(p)
		}
	}
	mygo.App.WhenReady(func() {
		a.winLifecycle.runtimeReady = true
		if a.winLifecycle.singleInstance != nil {
			a.winLifecycle.singleInstance.SetActivateHandler(func() {
				mygo.RunOnMain(func() {
					if !a.allowQuit && a.winLifecycle.runtimeReady {
						a.wsCtrl().OpenMainWindow()
					}
				})
			})
		}
		if kit.PlatformDesktop {
			mygo.App.SetMenu(a.applicationMenu())
			a.shell().SetupTray()
		}
		if !opts.Canary {
			a.whenClientDataReadable(gateway.ClientDataLocked, mygo.App.OnDidBecomeActive, a.startRuntimes)
		}
		showWindow := a.prefs.Interface.ShowOnLaunch
		if kit.PlatformDesktop && !opts.Canary {
			if back, updated := a.shell().TakeUpdateReturn(); updated {
				showWindow = back.Window
				if back.Screensaver {
					a.shell().StartScreensaver()
				}
			}
		}
		if !kit.PlatformDesktop || opts.Canary || showWindow || a.shell().Onboarding.Open || a.shell().Screensaver.Open || len(a.subsystems.pendingOpenFiles) > 0 {
			a.wsCtrl().OpenMainWindow()
		} else {
			a.backgrounded = a.shell().AppIcon.Tray != nil
			a.shell().UpdateDockVisibility()
		}
		if opts.Canary {
			time.AfterFunc(150*time.Millisecond, func() {
				mygo.RunOnMain(a.writeCanaryReportAndQuit)
			})
			return
		}
		a.drainPendingOpenFiles()
		if opts.RestoreSnapshotPath != "" {
			a.restoreCreationUISnapshot(opts.RestoreSnapshotPath)
		}
		if opts.BootFallbackReason != "" {
			a.creation.HandleBootNotices()
		}
		if kit.PlatformDesktop {
			a.clearCreationBootSentinel()
			a.shell().StartUpdaterRuntime()
		}
		if os.Getenv("KONG_OPEN_SETTINGS") == "1" {
			a.settings.Navigate(settingsui.CategoryIndex("general"))
			a.openSettings()
		}
		if os.Getenv("KONG_DEMO_PILL_WORKFLOW") == "1" {
			a.shell().StartPillDemoWorkflow()
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Printf("Kong runtime error: %v", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(runMain(os.Args, LaunchOptions{}))
}

func parseOpenPathArgs(args []string) []string {
	if len(args) <= 1 {
		return nil
	}
	var out []string
	afterDashDash := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "" {
			continue
		}
		if !afterDashDash {
			if arg == "--" {
				afterDashDash = true
				continue
			}
			if strings.HasPrefix(arg, "-psn_") {
				continue
			}
			key, _, hasEq := strings.Cut(arg, "=")
			switch key {
			case "--slot", "--canary-user-data", "--canary-out", "--restore-snapshot", "--boot-fallback-reason", "--upgraded-from-slot":
				if !hasEq && i+1 < len(args) {
					i++
				}
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		if clean, ok := resolveExistingOpenPath(arg); ok {
			out = append(out, clean)
		}
	}
	return out
}

func resolveExistingOpenPath(raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", false
	}
	if u, err := url.Parse(p); err == nil && strings.EqualFold(u.Scheme, "file") {
		p = filepath.FromSlash(u.Path)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	// iOS names a file by its URL, and the engine hands its path over as it
	// is written there: "My%20notes.pdf".
	if decoded, err := url.PathUnescape(p); err == nil && decoded != p {
		if _, err := os.Stat(decoded); err == nil {
			return decoded, true
		}
	}
	return "", false
}

func (a *app) handleOpenFile(rawPath string) {
	if a == nil {
		return
	}
	clean, ok := resolveExistingOpenPath(rawPath)
	if !ok {
		return
	}
	if !a.winLifecycle.runtimeReady || (a.wsCtrl().IsDesktopPlatform() && !a.gwMgr().HasControlBackendFor(localServerID)) {
		if !slices.Contains(a.subsystems.pendingOpenFiles, clean) {
			a.subsystems.pendingOpenFiles = append(a.subsystems.pendingOpenFiles, clean)
		}
		if a.winLifecycle.runtimeReady {
			a.wsCtrl().OpenMainWindow()
		}
		return
	}
	info, err := os.Stat(clean)
	if err != nil {
		return
	}
	if a.shell().Screensaver.Open {
		a.shell().Screensaver.Open = false
	}
	if !a.wsCtrl().IsDesktopPlatform() {
		// Another app of the phone shared it.
		a.subsystems.devices.OfferFile(clean)
		return
	}
	a.wsCtrl().OpenMainWindow()
	a.explorer().OpenSystemPath(clean, info.IsDir())
}

func (a *app) drainPendingOpenFiles() {
	if a == nil || len(a.subsystems.pendingOpenFiles) == 0 {
		return
	}
	if !a.winLifecycle.runtimeReady || (a.wsCtrl().IsDesktopPlatform() && !a.gwMgr().HasControlBackendFor(localServerID)) {
		return
	}
	pending := a.subsystems.pendingOpenFiles
	a.subsystems.pendingOpenFiles = nil
	for _, p := range pending {
		a.handleOpenFile(p)
	}
}

// startRuntimes starts what works from Kong's saved files: the connection to
// the user's devices first of all.
func (a *app) startRuntimes() {
	a.gwMgr().StartServerRuntime()
	a.cloudMesh().StartRuntime()
	a.shell().InstallGoCrashOutput()
	a.shell().StartCrashWatch()
	if kit.PlatformDesktop {
		a.mobileRuntime().StartDesktopWakeRecovery()
	} else {
		a.mobileRuntime().StartKeepAliveRuntime()
		a.mobileRuntime().StartLiveActivityRuntime()
		a.startPhoneAlerts()
	}
	a.startBotNotices()
	a.openLastSide()
}

// whenClientDataReadable runs start now, or, when iOS started Kong before the
// phone's first unlock since a restart (gateway.ClientDataLocked), once the
// user opens Kong. Until then the settings are defaults that must not be
// saved, and nothing connects: the phone would do so as a stranger.
func (a *app) whenClientDataReadable(locked func() bool, onActive func(func()) func(), start func()) {
	if !locked() {
		start()
		return
	}
	log.Print("Kong was started before the phone's first unlock; waiting for it")
	a.persistSettings = false
	var off func()
	off = onActive(func() {
		if off == nil || locked() {
			return
		}
		off()
		off = nil
		a.clearSettingsError(errLoadPreferences)
		if err := a.loadPreferences(); err != nil {
			a.setSettingsError(errLoadPreferences, err)
		}
		a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
		if a.prefs.Interface.Language != "" {
			mygo.App.SetLocale(a.prefs.Interface.Language)
		}
		a.invalidateThemeCache()
		a.syncNativeAppearance()
		a.refreshLocalizedChrome()
		start()
	})
}

// loadPreferences initializes pure in-memory preference defaults without reading
// or creating client-side preferences.json; authoritative MeshProfile arrives via
// server.bootstrap when the gateway connects.
func (a *app) loadPreferences() error {
	p := prefs.Default()
	var deviceErr error
	if d, ok, err := gateway.LoadDevicePreferencesChecked(); err != nil {
		deviceErr = err
		a.devicePrefs = prefs.DevicePreferencesFrom(p)
		a.gw.NeedLegacyDevicePreferences = true
	} else if ok {
		prefs.ApplyDevicePreferences(&p, d)
		a.devicePrefs = d
		a.gw.NeedLegacyDevicePreferences = !d.LegacyMeshAdopted
	} else {
		a.devicePrefs = prefs.DevicePreferencesFrom(p)
		a.gw.NeedLegacyDevicePreferences = true
	}
	a.prefs = p
	a.material = p.Interface.EffectiveMaterial(kit.PlatformDesktop)
	a.density = p.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = p.Interface.Motion
	a.sidebarWidth = p.Interface.SidebarWidth
	a.persistSettings = true
	a.limitKeptFiles()
	a.shell().SyncDiagnosticsCollection()
	if deviceErr != nil {
		log.Printf("Settings: load device preferences: %v", deviceErr)
		a.setSettingsError(errLoadPreferences, deviceErr)
	}
	return nil
}

// limitKeptFiles has the disk keep as much as the settings say. A gateway
// manager made later starts with it.
func (a *app) limitKeptFiles() {
	if mgr := a.subsystems.gwMgr; mgr != nil {
		mgr.LimitKeptFiles(a.prefs.Files.KeepGB)
	}
}

// persistDevicePreferences writes this installation's device-local settings
// when they change. Account-wide settings continue to sync through MeshProfile.
func (a *app) persistDevicePreferences() {
	if !a.persistSettings {
		return
	}
	d := prefs.DevicePreferencesFrom(a.prefs)
	d.LegacyMeshAdopted = a.devicePrefs.LegacyMeshAdopted
	d.Normalize()
	if reflect.DeepEqual(d, a.devicePrefs) {
		return
	}
	a.devicePrefs = d
	if err := gateway.SaveDevicePreferences(d); err != nil {
		log.Printf("Settings: save device preferences: %v", err)
		a.setSettingsError(errSavePreferences, err)
	} else {
		a.clearSettingsError(errSavePreferences)
	}
}

// adoptDevicePreferences refreshes appearance mirrors after the one-time
// per-device migration and persists the adopted document.
func (a *app) adoptDevicePreferences() {
	a.material = a.prefs.Interface.EffectiveMaterial(kit.PlatformDesktop)
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.motionSeg = kit.MotionToSegmentIndex(kit.MotionMode(a.motion))
	a.sidebarWidth = a.prefs.Interface.SidebarWidth
	a.devicePrefs = prefs.DevicePreferencesFrom(a.prefs)
	a.devicePrefs.LegacyMeshAdopted = true
	if a.persistSettings {
		if err := gateway.SaveDevicePreferences(a.devicePrefs); err != nil {
			log.Printf("Settings: save adopted device preferences: %v", err)
			a.setSettingsError(errSavePreferences, err)
		} else {
			a.clearSettingsError(errLoadPreferences, errSavePreferences)
		}
	}
	a.invalidateThemeCache()
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.syncTrayIconForAppearance()
	a.term.ApplySettingsLive()
	a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
	a.shell().SyncDiagnosticsCollection()
	a.shell().SyncMetalHUDWindows()
	a.invalidateAllWindows()
	a.refreshMain()
}

// syncNativeAppearance keeps AppKit materials and native controls in the same
// appearance as the application's UI theme. ThemeSystem removes the override.
func (a *app) syncNativeAppearance() {
	applyNativeAppearance(a.prefs.Interface.Scheme, mygo.Theme.Source(), mygo.Theme.SetSource)
}

func applyNativeAppearance(scheme int, current mygo.ThemeSource, apply func(mygo.ThemeSource)) {
	source := mygo.ThemeSystem
	switch scheme {
	case 1:
		source = mygo.ThemeLight
	case 2:
		source = mygo.ThemeDark
	}
	if current != source {
		apply(source)
	}
}

func (a *app) syncTrayIconForAppearance() {
	if a.winLifecycle.runtimeReady && kit.PlatformDesktop {
		wantTray := a.prefs.Interface.IconLocation != "Dock only"
		if a.shell().AppIcon.Current == nil || a.shell().AppIcon.Current.Palette != a.shell().ActiveAppIconPalette() || wantTray != (a.shell().AppIcon.Tray != nil) {
			a.shell().UpdateAppIcon()
		}
	} else if a.shell().AppIcon.Current != nil {
		a.shell().RefreshThemedAppIcon()
	}
}

func (a *app) syncLocalNodeClientStateIfChanged() {
	if a == nil || !a.persistSettings || !kit.PlatformDesktop || a.gateway() == nil {
		return
	}
	nc, ok := a.gwMgr().NodeConfigFor(localServerID)
	if !ok {
		return
	}
	want := kongproto.NodeClientStateConfig{
		SkippedVersion:       strings.TrimSpace(a.prefs.Updates.SkippedVersion),
		LastCheckedAt:        strings.TrimSpace(a.prefs.Updates.LastCheckedAt),
		LastReportedCrashKey: strings.TrimSpace(a.prefs.Developer.LastReportedCrashKey),
	}
	if nc.ClientState == want {
		return
	}
	a.profileSync().MutateNodeConfigAsync(localServerID, func(cur *kongproto.NodeConfig) {
		cur.ClientState = want
	}, nil, false, nil)
}

func (a *app) preferencesChanged() {
	a.prefs.Interface.SetEffectiveMaterial(kit.PlatformDesktop, a.material)
	a.prefs.Interface.Density = a.density
	a.paneStyle = 1 - a.density
	a.prefs.Interface.Motion = a.motion
	a.prefs.Interface.SidebarWidth = a.sidebarWidth
	prefs.NormalizeAll(&a.prefs)

	a.invalidateThemeCache()
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.syncTrayIconForAppearance()
	a.term.ApplySettingsLive()
	a.limitKeptFiles()
	a.mobileRuntime().SyncKeepAlive()
	a.shell().SyncDiagnosticsCollection()
	a.shell().SyncMetalHUDWindows()
	if a.persistSettings {
		a.persistDevicePreferences()
		a.profileSync().PushMeshProfileAsync()
		if !kit.PlatformDesktop {
			if bs := a.gwMgr().BootstrapStore(); bs != nil {
				ka := a.prefs.Network.BackgroundKeepAlive
				if bs.BackgroundKeepAlive() != ka {
					if a.winLifecycle.runtimeReady {
						go func() { _ = bs.SetBackgroundKeepAlive(ka) }()
					} else {
						_ = bs.SetBackgroundKeepAlive(ka)
					}
				}
			}
		} else {
			a.syncLocalNodeClientStateIfChanged()
		}
	}
	a.refreshMain()
	if a.winLifecycle.settingsWin != nil {
		a.winLifecycle.settingsWin.Invalidate()
	}
}
