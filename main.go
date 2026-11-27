package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	_ "kong/internal/fdlimit"
	"kong/internal/nodebridge"
	"kong/locales"
	"os"
)

// CoreBuildID identifies the active libKongCore.dylib build ("factory" for stock builds).
var CoreBuildID = "factory"

// LaunchOptions captures host-validated slot, canary, and continuity options.
type LaunchOptions struct {
	Slot                string
	Canary              bool
	CanaryUserDataDir   string
	CanaryOutPath       string
	RestoreSnapshotPath string
	BootFallbackReason  string
	UpgradedFromSlot    string
	HostResolvedSlot    bool
}

var (
	restoreCreationUISnapshotFn = func(*app, string) {}
	handleCreationBootNoticesFn = func(*app) {}
)

const (
	mainWindowMinWidth        = 480
	mainWindowAutoResizeFloor = 900
	// The sidebar keeps at most this share of the window so narrow and
	// mirrored displays still leave the main area usable. The stored
	// preference is untouched: widening the window restores it.
	sidebarWidthRatioMax  = 0.30
	sidebarWidthFloor     = 200
	defaultTitleBarHeight = 36
	// The close button's top-left corner in the main window, in points from
	// the window's top-left corner. The title bar is as tall as the buttons
	// plus twice Y, so the lights and the row the app draws (the brand and the
	// pane header, centered in that height) share one line.
	mainTrafficLightX = 12
	mainTrafficLightY = 14
	sectionWorkspace  = "workspace"
	sectionAppearance = "appearance"
)

type settingsErrKind string

const (
	errNone              settingsErrKind = ""
	errLoadPreferences   settingsErrKind = "load-prefs"
	errSavePreferences   settingsErrKind = "save-prefs"
	errCreateTrayIcon    settingsErrKind = "create-tray-icon"
	errSetTrayIcon       settingsErrKind = "set-tray-icon"
	errSetDockIcon       settingsErrKind = "set-dock-icon"
	errImportTheme       settingsErrKind = "import-theme"
	errExportDiagnostics settingsErrKind = "export-diagnostics"
	errRelaunchClient    settingsErrKind = "relaunch-client"
)

// app stores persistent model state only. UI elements are scoped to each build.
type app struct {
	paneStyle           int
	prefs               Preferences
	persistSettings     bool
	settingsError       string
	settingsErrKind     settingsErrKind
	settingsErr         error
	settingsErrServerID string
	pendingToasts       []ui.Toast
	pendingToastCloses  []string
	subsystems          appFeatureSubsystems
	server              serverRuntime
	gw                  gatewayRuntime
	nodeBridge          nodebridge.Bridge
	layout              *workspaceLayout
	winLifecycle        appWindowLifecycleState
	allowQuit           bool
	backgrounded        bool
	win                 *mygo.Window
	settings            settingsState
	section             string
	material            int // 0 = Glass, 1 = Classic.
	density             int // 0 = Compact, 1 = Comfortable.
	motion              int
	metalPerf           appMetalHUDState
	collapsed           bool
	compactNavA         appCompactPhoneState
	compactNavB         appCompactOffsetsState
	viewport            ViewportProfile
	sidebarWidth        float32
	sidebarDrag         appSidebarDragState
	agent               agentFrontendState
	term                terminalRuntime
	paneMaps            appWorkspacePaneMaps
	creation            creationFrontendState
	usage               usageState
	historyImport       historyImportState
	diag                diagnosticsRuntime
	remoteHost          remoteHostUIState
}

func newApp() *app {
	a := &app{
		material:     1,
		paneStyle:    1,
		prefs:        defaultPreferences(),
		section:      sectionWorkspace,
		layout:       newWorkspaceLayout(),
		sidebarWidth: uiMetrics(false).SidebarWidth,
		settings:     newSettingsState(),
		gw:           newGatewayRuntime(),
		agent:        newAgentFrontendState(),
		term:         newTerminalRuntime(),
		creation:     newCreationFrontendState(),
		usage:        newUsageState(),
		compactNavA: appCompactPhoneState{
			phoneOnSessionList: true,
		},
		subsystems: appFeatureSubsystems{
			notices: notificationRuntime{previewPos: -1},
		},
		paneMaps: appWorkspacePaneMaps{
			filePreviews:         make(map[string]*filePreviewPane),
			explorers:            make(map[string]*explorerPane),
			gitChanges:           make(map[string]*gitChangesPane),
			rightPanels:          make(map[string]*rightPanelPane),
			hiddenRightPanels:    make(map[string]*hiddenRightPanel),
			closedRightPanelTabs: make(map[string][]closedRightPanelTab),
			rpSubBlockParents:    make(map[string]string),
		},
	}
	a.subsystems.sshPrompts = newSSHPromptCenter(a)
	a.layout.onCloseBlock = a.parkSideChatPanesForClosingBlock
	a.layout.onDeleteBlock = a.deletePaneBlock
	return a
}

// deletePaneBlock forgets every per-pane resource a block owns. It is shared
// by live-pane close and by parked session layouts, so a pane cleaned up in
// either place releases the same preview state, chat view, and terminal PTY.
func (a *app) deletePaneBlock(blockID string) {
	if blockID == "" {
		return
	}
	if wl := a.ensureLayout(); wl != nil {
		if blk := wl.Blocks[blockID]; blk != nil && blk.Kind == blockKindAgentChat {
			if pv := a.agent.panes[blockID]; pv != nil {
				if blk.SessionID != "" {
					applyAgentPaneDraftToSession(a.agent.ensureSessionView(blk.SessionID), pv)
				}
				a.savePersistedPaneDraft(blk, pv, "")
			}
		}
	}
	a.destroyFilePreviewPane(blockID)
	a.destroyExplorerPane(blockID)
	a.destroyGitChangesPane(blockID)
	a.destroyRightPanelPane(blockID)
	a.destroyPanelSelection(blockID)
	a.destroyHiddenRightPanelsForDraftBlock(blockID)
	a.destroyClosedRightPanelTabsForDraftBlock(blockID)
	delete(a.agent.panes, blockID)
	a.deleteTerminalBlock(blockID)
}

func (a *app) currentLocale() string {
	if a.prefs.Interface.Language != "" {
		return a.prefs.Interface.Language
	}
	if a.winLifecycle.runtimeReady && !isGoTestProcess() {
		return mygo.App.Locale()
	}
	if env := i18n.Normalize(os.Getenv("MYGO_LOCALE")); env != "" {
		return env
	}
	return "en"
}

func (a *app) effectiveLocale(c *ui.Context) string {
	if a.prefs.Interface.Language != "" {
		return a.prefs.Interface.Language
	}
	if a.winLifecycle.runtimeReady && !isGoTestProcess() {
		if c != nil {
			if loc := c.Locale(); loc != "" {
				return loc
			}
		}
		return mygo.App.Locale()
	}
	if c != nil {
		if loc := c.Locale(); loc != "" {
			return loc
		}
	}
	return a.currentLocale()
}

func (a *app) msg() locales.Messages {
	return locales.In(a.currentLocale())
}

func (a *app) tx(c *ui.Context) locales.Messages {
	return locales.In(a.effectiveLocale(c))
}

func (a *app) setLanguage(tag string) {
	tag = normalizeLanguagePreference(tag)
	a.prefs.Interface.Language = tag
	a.preferencesChanged()
	if a.winLifecycle.runtimeReady && !isGoTestProcess() {
		mygo.App.SetLocale(tag)
	}
	a.refreshLocalizedChrome()
}

func (a *app) setSettingsError(kind settingsErrKind, err error) {
	a.settingsErrKind = kind
	a.settingsErr = err
	if err != nil {
		a.settingsError = err.Error()
		switch kind {
		case errLoadPreferences, errSavePreferences, errCreateTrayIcon, errSetTrayIcon, errSetDockIcon, errExportDiagnostics, errRelaunchClient:
			a.settingsErrServerID = localServerID
		default:
			a.settingsErrServerID = a.effectiveSettingsTarget()
		}
	} else {
		a.settingsError = ""
		a.settingsErrServerID = ""
	}
}

func (a *app) clearSettingsError(kinds ...settingsErrKind) {
	if len(kinds) == 0 {
		a.settingsErrKind = errNone
		a.settingsErr = nil
		a.settingsError = ""
		a.settingsErrServerID = ""
		return
	}
	for _, k := range kinds {
		if a.settingsErrKind == k {
			a.settingsErrKind = errNone
			a.settingsErr = nil
			a.settingsError = ""
			a.settingsErrServerID = ""
			return
		}
	}
}

func (a *app) settingsErrorText(tx locales.Messages) string {
	if a.settingsErrServerID != "" && a.settingsErrServerID != a.effectiveSettingsTarget() {
		return ""
	}
	if a.settingsErrKind != errNone && a.settingsErr != nil {
		detail := a.settingsErr.Error()
		switch a.settingsErrKind {
		case errLoadPreferences:
			return tx.ErrLoadPreferences(detail)
		case errSavePreferences:
			return tx.ErrSavePreferences(detail)
		case errCreateTrayIcon:
			return tx.ErrCreateTrayIcon(detail)
		case errSetTrayIcon:
			return tx.ErrSetTrayIcon(detail)
		case errSetDockIcon:
			return tx.ErrSetDockIcon(detail)
		case errImportTheme:
			return tx.ErrImportTheme(detail)
		case errExportDiagnostics:
			return tx.ErrExportDiagnostics(detail)
		case errRelaunchClient:
			return tx.ErrRelaunchClient(detail)
		}
	}
	return a.settingsError
}

func (a *app) refreshLocalizedChrome() {
	m := a.msg()
	if a.subsystems.themes.defaultName && a.themeEditorOpen() {
		a.subsystems.themes.draft.Name = m.ThemesUntitled()
	}
	if a.winLifecycle.runtimeReady {
		if platformDesktop {
			mygo.App.SetMenu(a.applicationMenu())
			a.syncTrayMenu()
			a.syncUpdateActivityPill()
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.SetTitle(m.AppName())
		}
		if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
			a.winLifecycle.settingsWin.SetTitle(m.SettingsTitle())
		}
		if a.subsystems.themes.editor != nil && !a.subsystems.themes.editor.IsDestroyed() {
			a.subsystems.themes.editor.SetTitle(m.ThemesWindowTitle())
		}
	}
	a.refreshExtensionPreviewLocales()
	a.invalidateAllWindows()
	if a.subsystems.themes.editor != nil && !a.subsystems.themes.editor.IsDestroyed() {
		a.subsystems.themes.editor.Invalidate()
	}
}

func (a *app) applyTheme(c *ui.Context) (*ui.Theme, uiPalette, UIMetrics) {
	setMotionContext(c, motionMode(a.motion))
	if a.motion == int(motionOff) {
		c.DisableAnimations()
	}
	cur := c.Theme()
	dark := cur.Dark
	if a.prefs.Interface.Scheme == 1 {
		dark = false
	} else if a.prefs.Interface.Scheme == 2 {
		dark = true
	}
	prefs := c.Preferences()
	themeID := selectedThemeID(a.prefs.Themes, dark)
	extended := a.prefs.Themes.LightExtended
	if dark {
		extended = a.prefs.Themes.DarkExtended
	}
	uiFont := a.uiFontFamily()
	livePreview := a.themeEditorOpen() && a.subsystems.themes.preview &&
		(a.subsystems.themes.draft.Appearance == "dark") == dark
	key := appliedThemeCacheKey{
		valid:        true,
		cacheGen:     a.subsystems.themes.cacheGen,
		dark:         dark,
		themeID:      themeID,
		extended:     extended,
		customCount:  len(a.prefs.Themes.Custom),
		density:      a.density,
		uiFont:       uiFont,
		prefAccent:   prefs.Accent,
		highContrast: prefs.HighContrast,
		textScale:    prefs.TextScale,
	}
	if !livePreview && a.subsystems.themes.appliedTheme != nil && a.subsystems.themes.appliedKey == key {
		c.SetTheme(a.subsystems.themes.appliedTheme)
		return a.subsystems.themes.appliedTheme, a.subsystems.themes.appliedPalette, a.subsystems.themes.appliedMetrics
	}
	t := *cur
	t.Dark = dark
	p := a.themePalette(t.Dark, uiColors(t.Dark))
	m := uiMetrics(a.density == 1)
	t.Background = p.Canvas
	t.Surface = p.Pane
	t.Text = p.Text
	t.TextMuted = p.Muted
	t.Accent = p.Accent
	t.AccentHover = p.Accent
	t.AccentPressed = p.Accent
	t.AccentText = p.AccentOnSolid
	t.Selection = p.Selection
	t.Focus = p.Accent
	t.Border = p.Border
	t.Radius = 7
	t.FontSize = m.FontSize
	t.Font = uiFont
	t.Spacing = 4
	t.SurfaceHover = p.Hover
	t.SurfacePressed = p.Pressed
	resolved := t.WithPreferences(prefs)
	resolved.Accent = p.Accent
	resolved.AccentHover = p.Accent
	resolved.AccentPressed = p.Accent
	resolved.AccentText = p.AccentOnSolid
	resolved.Focus = p.Accent
	resolved.Font = t.Font
	c.SetTheme(resolved)
	// Custom chrome must also honor high contrast, rather than bypass the theme.
	if prefs.HighContrast {
		p.Muted = resolved.TextMuted
		p.Border = resolved.Border
		p.Rim = resolved.Border
	}
	if !livePreview {
		a.subsystems.themes.appliedKey = key
		a.subsystems.themes.appliedTheme = resolved
		a.subsystems.themes.appliedPalette = p
		a.subsystems.themes.appliedMetrics = m
	}
	return resolved, p, m
}

func (a *app) view(c *ui.Context) {
	c.SetZoom(a.resolvedUIZoom())
	a.syncMetalPerfMonitor(c)
	a.beginLayoutGuides()
	t, p, m := a.applyTheme(c)
	a.observeRenderDiagnostics(c, t.Dark)
	desktopPlatform := a.isDesktopPlatform()
	vp := a.updateViewportProfile(c)
	safeTop, safeRight, safeBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	hasSafeInsets := safeTop > 0 || safeRight > 0 || safeBottom > 0 || safeLeft > 0
	if a.winLifecycle.fullScreen || !desktopPlatform || hasSafeInsets {
		m.WindowRadius = 0
	}
	// The rounded clip belongs to the content, not the root: MyGo's developer
	// tools panel is a child of the root to the right of the content, and a
	// root clip would cut it away.
	root := c.Root().Radius(m.WindowRadius)
	root.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp:
			if ev.Pointer == ui.PointerTouch {
				a.compactNavB.touchInputActive = true
			} else if ev.Pointer == ui.PointerMouse {
				a.compactNavB.touchInputActive = false
			}
		case ui.InputScroll:
			if !ev.Precise {
				a.compactNavB.touchInputActive = false
			}
		}
		a.noteUserActivity(ev, c.Now())
	})
	f := &a.prefs.Interface
	prefs := c.Preferences()
	switch {
	case a.material != 0:
		_, activeSurface, _, _ := a.mainSurfaces(t, p)
		root.Background(activeSurface)
	case prefs.ReduceTransparency:
		opaque := t.Surface
		if !desktopPlatform {
			opaque = p.Canvas
		}
		if f.Tint && p.ShellTint.A > 0 {
			opaque = opaque.Mix(p.ShellTint, float32(p.ShellTint.A)/255*0.88)
		}
		opaque.A = 255
		root.Background(opaque)
	case c.Vibrancy():
		// Leave the root clear so AppKit's behind-window frosted blur shows
		// through every translucent zone without Liquid Glass edge lensing or
		// EDR highlight clipping.
		root.Background(ui.Transparent)
	case !desktopPlatform:
		// Non-vibrancy platforms (iOS/Android/iPadOS) fill edge-to-edge with the
		// active pane canvas so top status bar and bottom home indicator match cleanly.
		_, activeSurface, _, _ := a.mainSurfaces(t, p)
		canvas := p.Canvas
		if f.Tint && p.ShellTint.A > 0 {
			canvas = canvas.Mix(p.ShellTint, float32(p.ShellTint.A)/255*0.88)
		}
		if activeSurface.A == 255 {
			canvas = activeSurface
		}
		canvas.A = 255
		root.Background(canvas)
	default:
		// Headless software renderer fallback models the measured AppKit
		// backdrop midpoint (hudWindow) so unit tests see the same ladder.
		if t.Dark {
			root.Background(ui.Hex("#36383c"))
		} else {
			root.Background(ui.Hex("#b4b6be"))
		}
	}
	bar := c.TitleBar()
	if !desktopPlatform {
		bar = ui.TitleBar{}
	}
	h := a.touchControlSize(c, max(float32(bar.Height), m.PaneHeaderHeight))
	windowW, contentW := vp.WindowW, vp.UsableW
	a.compactNavA.compactTogglePane = ""
	if !a.compactNavA.compactWorkspace {
		a.compactNavA.compactSidebarOpen = false
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
	}
	a.observeIdlePointerActivity(root, c)
	a.armScreensaverIdleTimer(c)
	if a.subsystems.extUI.mobilePreview != nil {
		a.renderMobileExtensionPreview(c, t, p, vp)
		return
	}
	onboardProg := a.onboardingVisibilityProgress(root, c)
	if a.subsystems.onboarding.open && onboardProg >= 0.999 {
		a.onboardingView(c, t, p, m, h, bar)
		a.renderPlatformQRScanner(c, p)
		a.renderGlobalRemoteModals(c, p, false)
		a.renderFeedbackOverlay(c, p, false)
		a.agentImagePreviewOverlayForWindow(c, t, p, false)
		a.agentImageEditorOverlayForWindow(c, t, p, false)
		a.renderMobileCapturePromptOverlay(c, p)
		a.renderWindowPillToasts(c, p)
		a.notificationOverlay(c, p)
		return
	}
	saverProg := a.screensaverVisibilityProgress(root, c)
	if a.subsystems.screensaver.open && saverProg >= 0.999 {
		a.screensaverView(c, t, p, m, h, bar)
		a.renderFeedbackOverlay(c, p, false)
		a.agentImagePreviewOverlayForWindow(c, t, p, false)
		a.agentImageEditorOverlayForWindow(c, t, p, false)
		a.renderMobileCapturePromptOverlay(c, p)
		a.renderWindowPillToasts(c, p)
		a.notificationOverlay(c, p)
		return
	}
	if !a.subsystems.screensaver.open {
		a.registerShortcuts(c)
	}
	if !a.compactNavA.compactWorkspace && hasSafeInsets && f.Layout != 0 {
		shown := !a.collapsed && f.ToolbarBehavior != "Hidden" &&
			(f.ToolbarBehavior != "Show on hover" || effectiveNoHover(c) || a.subsystems.layoutGuides.sidebar.Bounds(c).W > 0)
		if shown {
			sidebarSurface, _, _, _ := a.mainSurfaces(t, p)
			if sidebarSurface.A > 0 {
				sideW := a.effectiveSidebarWidth(max(0, contentW))
				edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
				drawBand := func(key string, topBand bool) {
					bandH := safeBottom
					if topBand {
						bandH = safeTop
					}
					if bandH <= 0 {
						return
					}
					band := ui.Box(c.Key(key)).Absolute().Height(bandH).Background(sidebarSurface).IgnoreInput(true)
					if topBand {
						band.Top(0)
					} else {
						band.Bottom(0)
					}
					if f.Layout == 2 {
						band.Right(0).Width(safeRight + sideW)
						if edge.A > 0 {
							band.BorderWidth(0, 0, 0, edgeWidth).BorderColor(edge)
						}
					} else {
						band.Left(0).Width(safeLeft + sideW)
						if edge.A > 0 {
							band.BorderWidth(0, edgeWidth, 0, 0).BorderColor(edge)
						}
					}
				}
				drawBand("sidebar-safe-top", true)
				drawBand("sidebar-safe-bottom", false)
				if f.Layout == 2 && safeRight > 0 {
					ui.Box(c.Key("sidebar-safe-side")).Absolute().Right(0).Top(safeTop).Bottom(safeBottom).
						Width(safeRight).Background(sidebarSurface).IgnoreInput(true)
				} else if f.Layout != 2 && safeLeft > 0 {
					ui.Box(c.Key("sidebar-safe-side")).Absolute().Left(0).Top(safeTop).Bottom(safeBottom).
						Width(safeLeft).Background(sidebarSurface).IgnoreInput(true)
				}
			}
		}
	}
	if !desktopPlatform && !c.Vibrancy() && a.material == 0 && f.GlassPanes && hasSafeInsets {
		_, activeSurface, _, _ := a.mainSurfaces(t, p)
		if activeSurface.A > 0 && activeSurface.A < 255 {
			if safeTop > 0 {
				ui.Box(c.Key("mobile-safe-top")).Absolute().Top(0).Left(0).Right(0).Height(safeTop).
					Background(activeSurface).IgnoreInput(true)
			}
			if safeBottom > 0 {
				ui.Box(c.Key("mobile-safe-bottom")).Absolute().Bottom(0).Left(0).Right(0).Height(safeBottom).
					Background(activeSurface).IgnoreInput(true)
			}
			if safeLeft > 0 {
				ui.Box(c.Key("mobile-safe-left")).Absolute().Top(safeTop).Bottom(safeBottom).Left(0).Width(safeLeft).
					Background(activeSurface).IgnoreInput(true)
			}
			if safeRight > 0 {
				ui.Box(c.Key("mobile-safe-right")).Absolute().Top(safeTop).Bottom(safeBottom).Right(0).Width(safeRight).
					Background(activeSurface).IgnoreInput(true)
			}
		}
	}
	// Do not attach rounded .Clip() to the full-window shell: macOS NSWindow
	// clips the window frame natively, whereas a full-window rounded Clip()
	// makes MyGo's GPU builder flag shell, sidebar-slot, and every edge-touching
	// pane as masked (forcing multi-megapixel CPU ClipMask rasterization and
	// extra mask sampling across every page). Keep Radius(m.WindowRadius) for
	// shell's own background/border.
	shell := ui.Column(c.Key("shell")).Fill().AlignItems(ui.Stretch).Radius(m.WindowRadius)
	if a.layoutGuidesOn() {
		// The guides outline the app surface, not the floating modals and the
		// guides' own HUD over it.
		shell.Debug()
	}
	if a.material == 0 {
		if !desktopPlatform && !c.Vibrancy() {
			shell.Radius(m.WindowRadius)
		} else if !prefs.ReduceTransparency {
			shell.Radius(m.WindowRadius).Background(shellGlassBackdrop(t.Dark, p, f.Tint))
		} else if prefs.HighContrast {
			shell.Radius(m.WindowRadius).Border(1, t.Border)
		}
	}
	if !a.compactNavA.compactWorkspace {
		if !a.compactNavB.touchInputActive && !usesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.handleSidebarGestureWithContext(c, ev)
			})
		}
	} else if a.usesPhoneSessionRoot() {
		a.compactNavA.compactSidebarOpen = false
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		a.compactNavB.compactDrawerOpenOffset = ui.Point{}
		if !a.compactNavA.phoneOnSessionList {
			if touches := shell.Touches(); len(touches) > 0 {
				a.handlePhoneRootTouchPop(c, touches, windowW)
			}
		} else {
			a.compactNavB.phoneRootPopOffset = ui.Point{}
		}
	} else if !a.compactNavA.compactSidebarOpen {
		if desktopPlatform && !a.compactNavB.touchInputActive && !usesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.handleCompactSidebarTrackpadSwipeWithContext(c, ev)
			})
		}
		if touches := shell.Touches(); len(touches) > 0 {
			a.handleCompactSidebarTouchOpen(c, touches, windowW)
		}
		if !a.useTouchUI(c) || a.canPopCompactPane() || a.subsystems.onboarding.open || a.subsystems.screensaver.open || a.usage.open || a.settings.inWindowOpen {
			a.compactNavB.compactDrawerOpenOffset = ui.Point{}
		}
	} else {
		a.compactNavB.compactDrawerOpenOffset = ui.Point{}
	}
	if !a.subsystems.screensaver.open {
		c.OnWindowShortcut(0, ui.KeyBack, func() { a.navigateHistory(-1) })
		c.OnWindowShortcut(0, ui.KeyForward, func() { a.navigateHistory(1) })
		if !a.subsystems.onboarding.open && !a.usage.open && !a.settings.inWindowOpen && !a.agent.paletteNav.paletteOpen {
			c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyT, func() {
				if win := a.ensureLayout().activeWindow(); win != nil {
					a.reopenLastClosedRightPanelTab(win.FocusedBlockID)
				}
			})
		}
	}

	if a.compactNavA.compactWorkspace {
		a.compactNavA.compactTogglePane = a.compactSidebarTogglePane()
		if a.usesPhoneSessionRoot() {
			a.renderPhoneRootNavigationStack(c, t, p, m, bar, shell, vp, windowW, h)
		} else {
			shell.Children(func() {
				if !a.compactNavA.compactSidebarOpen && a.useTouchUI(c) && !a.canPopCompactPane() && !a.subsystems.onboarding.open && !a.subsystems.screensaver.open && !a.usage.open && !a.settings.inWindowOpen {
					drawerW := max(1, a.compactDrawerWidth(c, windowW))
					drawerEdge := ui.Box(c.Key("compact-drawer-edge-open")).Absolute().
						Left(0).Top(h).Bottom(0).Width(16).ZIndex(25)
					dragOpts := ui.DraggableOptions{
						Axis:      ui.Horizontal,
						Bounds:    &ui.Rect{W: drawerW},
						Rigid:     true,
						Snap:      ui.Nearest(ui.Point{}, ui.Point{X: drawerW}),
						Animation: a.gestureNavAnim(c),
					}
					drawerEdge.Draggable(&a.compactNavB.compactDrawerOpenOffset, dragOpts)
					dragX := drawerEdge.DragOffset().X
					drawerEdge.Translate(-dragX, 0)
					disableMotion := a.agentMotionDisabled(c) || c.Instant()
					if !drawerEdge.Dragging() && a.compactNavB.compactDrawerOpenOffset.X >= drawerW*0.5 &&
						(disableMotion || !drawerEdge.Transitioning() || dragX >= drawerW*0.90) {
						a.compactNavA.compactSidebarOpen = true
						a.compactNavB.compactDrawerOpenOffset = ui.Point{}
						a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
						a.compactNavA.compactDrawerDragProgress = 0
						a.blurFocusedInputs(c)
						a.touchHapticSelection(c)
						c.Invalidate()
					} else if drawerEdge.Dragging() || dragX > 0.5 {
						if dragX > 16 && vp.KeyboardOpen {
							a.blurFocusedInputs(c)
						}
						a.compactNavA.compactDrawerDragMode = compactDrawerDragOpen
						a.compactNavA.compactDrawerDragProgress = max(0, min(1, dragX/drawerW))
					} else if a.compactNavB.compactDrawerOpenOffset.X == 0 && len(shell.Touches()) == 0 && a.compactNavA.compactDrawerDragMode == compactDrawerDragOpen {
						a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
					}
				}
				if a.compactNavA.compactTogglePane == "" {
					chrome := ui.Row(c.Key("compact-chrome")).FillWidth().Height(h).Shrink(0).
						Padding(0, 8, 0, max(8, float32(bar.Left)+8)).AlignItems(ui.Center)
					if desktopPlatform {
						chrome.DragWindow()
					}
					chrome.Children(func() {
						if !a.renderPhoneCompactChromeBack(c, p) {
							a.compactSidebarToggle(c, p, false)
						}
					})
				}
				a.renderContentSlot(c, t, p, m, h, 1)
			})
			a.renderCompactSidebar(c, t, p, m, shell, windowW, h)
		}
	} else {
		a.renderDesktopWorkspace(c, t, p, m, bar, shell, windowW, h)
	}
	a.usageOverlay(c, t, p, m)
	a.quickPaletteOverlay(c, t, p, m)
	a.agentRollbackOverlay(c, t, p)
	a.agentSideChatDeleteOverlay(c, t, p)
	a.renderOrphanWorktreeDeleteModal(c, t, p, a.agentChatTones(t, p), a.agentSurfaces(t, p), a.tx(c))
	a.agentVideoPreviewOverlay(c, t, p)
	if onboardProg > 0.005 {
		a.onboardingTransitionLayer(c, t, p, m, h, bar, onboardProg)
	}
	if saverProg > 0.005 || a.subsystems.screensaver.open {
		a.screensaverTransitionLayer(c, t, p, m, h, bar, saverProg)
	}
	a.renderPlatformSettings(c, p)
	a.renderPlatformQRScanner(c, p)
	a.renderGlobalRemoteModals(c, p, false)
	a.renderFloatingDeviceMiniPlayer(c, t, p)
	a.renderFeedbackOverlay(c, p, false)
	a.agentImagePreviewOverlayForWindow(c, t, p, false)
	a.agentImageEditorOverlayForWindow(c, t, p, false)
	a.renderMobileFloatingVoicePill(c, t, p, m, h)
	a.serverUpdateOverlay(c, p)
	a.renderMobileCapturePromptOverlay(c, p)
	a.renderWindowPillToasts(c, p)
	a.notificationOverlay(c, p)
	hasTopTabBar := !a.compactNavA.compactWorkspace && f.Layout == 0 && !a.collapsed
	hudTop := metalHUDTopOffset(h, m.PaneHeaderHeight, hasTopTabBar)
	a.renderMetalDebugHUD(c, a.tx(c), hudTop)
	a.renderLayoutGuides(c, p)
}
