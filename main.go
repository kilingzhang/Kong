package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"kong/internal/creation"
	_ "kong/internal/fdlimit"
	"kong/internal/kongd"
	"kong/internal/nodebridge"
	"kong/internal/windowchrome"
	"kong/locales"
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
	paneStyle                 int
	prefs                     Preferences
	persistSettings           bool
	settingsError             string
	settingsErrKind           settingsErrKind
	settingsErr               error
	settingsErrServerID       string
	pendingToasts             []ui.Toast
	pendingToastCloses        []string
	themes                    themeState
	shortcuts                 shortcutState
	notices                   notificationRuntime
	feedback                  feedbackReportState
	server                    serverRuntime
	gw                        gatewayRuntime
	nodeBridge                nodebridge.Bridge
	extUI                     extensionUIState
	deviceUI                  deviceUIState
	translation               translationPluginRuntime
	uiDispatch                uiMainDispatchState
	sshPrompts                sshPromptCenter
	remotePicker              remoteFolderPickerState
	remoteHostsUI             remoteHostsUIState
	cloudMesh                 appleCloudState
	mobileKeepAlive           mobileKeepAliveState
	mobileLiveActivity        mobileLiveActivityState
	qrScanner                 mobileQRScannerState
	pendingOpenURL            string
	layout                    *workspaceLayout
	tray                      *mygo.Tray
	trayPanel                 trayPanelState
	gestureX                  float32
	gestureTime               time.Time
	gestureIgnored            bool
	allowQuit                 bool
	backgrounded              bool
	runtimeReady              bool
	systemDark                bool
	appIcon                   *appIconArtwork
	appliedDockIcon           *appIconArtwork
	appliedTrayIcon           *appIconArtwork
	win                       *mygo.Window
	appliedVibrancy           mygo.Vibrancy
	settingsWin               *mygo.Window
	desktopWin                *mygo.Window
	settings                  settingsState
	section                   string
	material                  int // 0 = Glass, 1 = Classic.
	density                   int // 0 = Compact, 1 = Comfortable.
	motion                    int
	motionSeg                 int
	metalHUDLayoutSeg         int
	metalHUDScale             float64
	metalHUDMainEnabled       bool
	metalHUDAppliedLayout     string
	metalHUDSampledAt         time.Time
	metalHUDSampledLayout     string
	metalHUDSampled           ui.PerfMetrics
	collapsed                 bool
	phoneWorkspace            bool
	phoneOnSessionList        bool
	phoneRootSkipAnim         bool
	compactWorkspace          bool
	compactSidebarOpen        bool
	compactTogglePane         string
	compactDrawerDragMode     uint8
	compactDrawerDragProgress float32
	compactTouchStartAt       time.Time
	compactSwipePopping       bool
	compactDrawerOpenOffset   ui.Point
	compactDrawerCloseOffset  ui.Point
	phoneRootPopOffset        ui.Point
	compactPanePopOffset      ui.Point
	compactSlideOverOffset    ui.Point
	compactHeaderSwipeOffset  ui.Point
	usageRefresh              ui.RefreshState
	usageDismissOffset        ui.Point
	settingsBackOffset        ui.Point
	onboardingSwipeOffset     ui.Point
	screensaverDragOffset     ui.Point
	touchInputActive          bool
	platformDesktopOverride   *bool
	hwSafeBottom              float32
	viewport                  ViewportProfile
	compactInspectorDismissed map[string]bool
	compactInspectorLastFocus map[string]string
	compactInspectorLastCount map[string]int
	fullScreen                bool
	windowMinimized           bool
	windowChrome              windowchrome.Service
	pingCount                 int
	sidebarWidth              float32
	sidebarHandle             ui.Handle
	sidebarDragBase           float32
	sidebarDragTotal          float32
	sidebarDragging           bool
	sidebarTouchDrag          bool
	sidebarWindowResize       int
	agent                     agentFrontendState
	term                      terminalRuntime
	filePreviews              map[string]*filePreviewPane
	remoteMediaCacheDir       string
	explorers                 map[string]*explorerPane
	gitChanges                map[string]*gitChangesPane
	gitChangesFileListHeight  float32
	rightPanels               map[string]*rightPanelPane
	panelSelections           map[string]*panelSelectionState
	hiddenRightPanels         map[string]*hiddenRightPanel
	closedRightPanelTabs      map[string][]closedRightPanelTab
	rpSubBlockParents         map[string]string
	localServersCache         localServersCacheState
	openInAppHook             func(appID, dirPath string) error
	onboarding                onboardingState
	screensaver               screensaverState
	creation                  creationFrontendState
	usage                     usageState
	historyImport             historyImportState
	updater                   appUpdaterState
	diag                      diagnosticsRuntime
	launchOpts                LaunchOptions
	layoutGuides              layoutGuidesState
	remoteHost                remoteHostUIState
}

func newApp() *app {
	a := &app{
		material:           1,
		paneStyle:          1,
		phoneOnSessionList: true,
		prefs:              defaultPreferences(),
		section:           sectionWorkspace,
		layout:            newWorkspaceLayout(),
		sidebarWidth:      uiMetrics(false).SidebarWidth,
		settings:          newSettingsState(),
		notices:           notificationRuntime{previewPos: -1},
		gw:                newGatewayRuntime(),
		agent:             newAgentFrontendState(),
		term:              newTerminalRuntime(),
		creation:          newCreationFrontendState(),
		usage:             newUsageState(),
		filePreviews:      make(map[string]*filePreviewPane),
		explorers:         make(map[string]*explorerPane),
		gitChanges:        make(map[string]*gitChangesPane),
		rightPanels:          make(map[string]*rightPanelPane),
		hiddenRightPanels:    make(map[string]*hiddenRightPanel),
		closedRightPanelTabs: make(map[string][]closedRightPanelTab),
		rpSubBlockParents:    make(map[string]string),
	}
	a.sshPrompts = newSSHPromptCenter(a)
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
	if a.runtimeReady && !isGoTestProcess() {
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
	if a.runtimeReady && !isGoTestProcess() {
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
	if a.runtimeReady && !isGoTestProcess() {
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

func (a *app) setSettingsErrorForServer(serverID, msg string) {
	a.settingsErrKind = errNone
	a.settingsErr = nil
	a.settingsError = strings.TrimSpace(msg)
	if a.settingsError != "" {
		a.settingsErrServerID = normalizeServerID(serverID)
	} else {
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
	if a.themes.defaultName && a.themeEditorOpen() {
		a.themes.draft.Name = m.ThemesUntitled()
	}
	if a.runtimeReady {
		if platformDesktop {
			mygo.App.SetMenu(a.applicationMenu())
			a.syncTrayMenu()
			a.syncUpdateActivityPill()
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.SetTitle(m.AppName())
		}
		if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
			a.settingsWin.SetTitle(m.SettingsTitle())
		}
		if a.themes.editor != nil && !a.themes.editor.IsDestroyed() {
			a.themes.editor.SetTitle(m.ThemesWindowTitle())
		}
	}
	a.refreshExtensionPreviewLocales()
	a.invalidateAllWindows()
	if a.themes.editor != nil && !a.themes.editor.IsDestroyed() {
		a.themes.editor.Invalidate()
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
	livePreview := a.themeEditorOpen() && a.themes.preview &&
		(a.themes.draft.Appearance == "dark") == dark
	key := appliedThemeCacheKey{
		valid:        true,
		cacheGen:     a.themes.cacheGen,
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
	if !livePreview && a.themes.appliedTheme != nil && a.themes.appliedKey == key {
		c.SetTheme(a.themes.appliedTheme)
		return a.themes.appliedTheme, a.themes.appliedPalette, a.themes.appliedMetrics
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
		a.themes.appliedKey = key
		a.themes.appliedTheme = resolved
		a.themes.appliedPalette = p
		a.themes.appliedMetrics = m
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
	if a.fullScreen || !desktopPlatform || hasSafeInsets {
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
				a.touchInputActive = true
			} else if ev.Pointer == ui.PointerMouse {
				a.touchInputActive = false
			}
		case ui.InputScroll:
			if !ev.Precise {
				a.touchInputActive = false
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
	a.compactTogglePane = ""
	if !a.compactWorkspace {
		a.compactSidebarOpen = false
		a.compactDrawerDragMode = compactDrawerDragIdle
	}
	a.observeIdlePointerActivity(root, c)
	a.armScreensaverIdleTimer(c)
	if a.extUI.mobilePreview != nil {
		a.renderMobileExtensionPreview(c, t, p, vp)
		return
	}
	onboardProg := a.onboardingVisibilityProgress(root, c)
	if a.onboarding.open && onboardProg >= 0.999 {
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
	if a.screensaver.open && saverProg >= 0.999 {
		a.screensaverView(c, t, p, m, h, bar)
		a.renderFeedbackOverlay(c, p, false)
		a.agentImagePreviewOverlayForWindow(c, t, p, false)
		a.agentImageEditorOverlayForWindow(c, t, p, false)
		a.renderMobileCapturePromptOverlay(c, p)
		a.renderWindowPillToasts(c, p)
		a.notificationOverlay(c, p)
		return
	}
	if !a.screensaver.open {
		a.registerShortcuts(c)
	}
	if !a.compactWorkspace && hasSafeInsets && f.Layout != 0 {
		shown := !a.collapsed && f.ToolbarBehavior != "Hidden" &&
			(f.ToolbarBehavior != "Show on hover" || effectiveNoHover(c) || a.layoutGuides.sidebar.Bounds(c).W > 0)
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
	if !a.compactWorkspace {
		if !a.touchInputActive && !usesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.handleSidebarGestureWithContext(c, ev)
			})
		}
	} else if a.usesPhoneSessionRoot() {
		a.compactSidebarOpen = false
		a.compactDrawerDragMode = compactDrawerDragIdle
		a.compactDrawerOpenOffset = ui.Point{}
		if !a.phoneOnSessionList {
			if touches := shell.Touches(); len(touches) > 0 {
				a.handlePhoneRootTouchPop(c, touches, windowW)
			}
		} else {
			a.phoneRootPopOffset = ui.Point{}
		}
	} else if !a.compactSidebarOpen {
		if desktopPlatform && !a.touchInputActive && !usesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.handleCompactSidebarTrackpadSwipeWithContext(c, ev)
			})
		}
		if touches := shell.Touches(); len(touches) > 0 {
			a.handleCompactSidebarTouchOpen(c, touches, windowW)
		}
		if !a.useTouchUI(c) || a.canPopCompactPane() || a.onboarding.open || a.screensaver.open || a.usage.open || a.settings.inWindowOpen {
			a.compactDrawerOpenOffset = ui.Point{}
		}
	} else {
		a.compactDrawerOpenOffset = ui.Point{}
	}
	if !a.screensaver.open {
		c.OnWindowShortcut(0, ui.KeyBack, func() { a.navigateHistory(-1) })
		c.OnWindowShortcut(0, ui.KeyForward, func() { a.navigateHistory(1) })
		if !a.onboarding.open && !a.usage.open && !a.settings.inWindowOpen && !a.agent.paletteOpen {
			c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyT, func() {
				if win := a.ensureLayout().activeWindow(); win != nil {
					a.reopenLastClosedRightPanelTab(win.FocusedBlockID)
				}
			})
		}
	}

	if a.compactWorkspace {
		a.compactTogglePane = a.compactSidebarTogglePane()
		if a.usesPhoneSessionRoot() {
			a.renderPhoneRootNavigationStack(c, t, p, m, bar, shell, vp, windowW, h)
		} else {
			shell.Children(func() {
				if !a.compactSidebarOpen && a.useTouchUI(c) && !a.canPopCompactPane() && !a.onboarding.open && !a.screensaver.open && !a.usage.open && !a.settings.inWindowOpen {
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
					drawerEdge.Draggable(&a.compactDrawerOpenOffset, dragOpts)
					dragX := drawerEdge.DragOffset().X
					drawerEdge.Translate(-dragX, 0)
					disableMotion := a.agentMotionDisabled(c) || c.Instant()
					if !drawerEdge.Dragging() && a.compactDrawerOpenOffset.X >= drawerW*0.5 &&
						(disableMotion || !drawerEdge.Transitioning() || dragX >= drawerW*0.90) {
						a.compactSidebarOpen = true
						a.compactDrawerOpenOffset = ui.Point{}
						a.compactDrawerDragMode = compactDrawerDragIdle
						a.compactDrawerDragProgress = 0
						a.blurFocusedInputs(c)
						a.touchHapticSelection(c)
						c.Invalidate()
					} else if drawerEdge.Dragging() || dragX > 0.5 {
						if dragX > 16 && vp.KeyboardOpen {
							a.blurFocusedInputs(c)
						}
						a.compactDrawerDragMode = compactDrawerDragOpen
						a.compactDrawerDragProgress = max(0, min(1, dragX/drawerW))
					} else if a.compactDrawerOpenOffset.X == 0 && len(shell.Touches()) == 0 && a.compactDrawerDragMode == compactDrawerDragOpen {
						a.compactDrawerDragMode = compactDrawerDragIdle
					}
				}
				if a.compactTogglePane == "" {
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
	if saverProg > 0.005 || a.screensaver.open {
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
	hasTopTabBar := !a.compactWorkspace && f.Layout == 0 && !a.collapsed
	hudTop := metalHUDTopOffset(h, m.PaneHeaderHeight, hasTopTabBar)
	a.renderMetalDebugHUD(c, a.tx(c), hudTop)
	a.renderLayoutGuides(c, p)
}

func (a *app) renderDesktopWorkspace(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, bar ui.TitleBar, shell ui.Element, windowW, h float32) {
	f := &a.prefs.Interface
	tx := a.tx(c)
	shown := !a.collapsed
	if f.ToolbarBehavior == "Hidden" {
		shown = false
	}
	if f.ToolbarBehavior == "Show on hover" && !effectiveNoHover(c) && !shell.Hovered() {
		shown = false
	}
	progress := sidebarProgress(shell, boolToFloat(shown), motionMode(a.motion), c.Preferences().ReduceMotion)
	_, safeRight, _, safeLeft := c.SafeArea()
	contentW := max(float32(0), windowW-safeLeft-safeRight)
	sidebarW := a.effectiveSidebarWidth(contentW)
	width := max(float32(0), sidebarW*progress)
	shell.Children(func() {
		if f.Layout == 0 {
			sidebarSurface, _, _, _ := a.mainSurfaces(t, p)
			topBar := ui.Column(c.Key("top-chrome")).Shrink(0)
			if sidebarSurface.A > 0 {
				topBar.Background(sidebarSurface)
			}
			topBar.Children(func() {
				ui.Box(c).Height(h).Shrink(0).DragWindow()
				ui.Row(c.Key("top-toolbar")).Height(44*progress).Shrink(0).Padding(4, 12).Gap(8).Clip().Children(func() {
					wl := a.ensureLayout()
					for _, w := range wl.Windows {
						title, icon := a.windowTabMeta(tx, w)
						a.windowTabRow(c, t, p, m, w, title, icon)
					}
					toolbarBtn := func(key, label string, onClick func()) {
						btn := ui.ButtonBase(c.Key(key)).Height(m.ControlHeight).Padding(0, 10).Radius(6).Center().Shrink(0).
							Background(p.SurfaceSubtle).Border(0.5, p.Border).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Text(c, label).FontSize(m.SmallFont).FontWeight(500).TextColor(p.Text).SingleLine()
						})
						btn.OnClick(onClick)
					}
					toolbarBtn("top-add-tab", tx.LayoutNewTab(), func() {
						a.ensureLayout().addWindow(blockKindAgentChat)
					})
					toolbarBtn("top-add-terminal-tab", tx.LayoutNewTerminalTab(), func() {
						a.openNewTerminalInWorkspace("tab", "")
					})
					ui.Box(c).Grow(1)
					toolbarBtn("top-settings-btn", tx.SettingsEllipsis(), a.openSettings)
				})
			})
			a.renderContentSlot(c, t, p, m, 40, 1)
		} else {
			ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
				side := func() {
					ui.Box(c.Key("sidebar-slot")).Bind(&a.layoutGuides.sidebar).Width(width).Shrink(0).Clip().Children(func() {
						ui.Column(c).Width(sidebarW).FillHeight().Margin(0, 0, 0, width-sidebarW).Children(func() { a.sidebar(c, t, p, m, h) })
					})
					a.trackLayoutGuide(tx.LayoutGuidesSidebar(), &a.layoutGuides.sidebar)
				}
				if f.Layout == 1 {
					side()
				}
				leftShown := progress
				if f.Layout == 2 {
					leftShown = 0
				}
				a.renderContentSlot(c, t, p, m, h, leftShown)
				if f.Layout == 2 {
					side()
				}
			})
		}
	})
	a.toggle(c, t, p, m, h, width, bar)
	if f.Layout != 0 && !a.collapsed && progress >= .999 {
		a.resizeSidebar(c, h)
	}
}

func (a *app) renderContentSlot(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, topH, leftShown float32) {
	slot := ui.Box(c.Key("content-slot")).Grow(1).MinHeight(0).MinWidth(0)
	slot.HandleInput(func(ev ui.InputEvent) bool {
		return a.handleContentHistoryGestureWithContext(c, ev)
	})
	slot.Children(func() {
		a.workspaceLayoutView(c, t, p, m, topH, leftShown)
		a.historySwipeOverlay(c, p)
	})
}

func (a *app) sidebar(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, barHeight float32) {
	m.FontSize = float32(a.prefs.Interface.SidebarText)
	wl := a.ensureLayout()
	phoneRoot := a.usesPhoneSessionRoot()
	sidebarSurface, activeSurface, _, _ := a.mainSurfaces(t, p)
	side := ui.Column(c).FillWidth().FillHeight().MinHeight(0)
	if phoneRoot {
		// On phones the session list is the full-screen root page rather than an
		// adjacent sidebar pane, so match the active canvas seamlessly edge-to-edge.
		bg := activeSurface
		if bg.A < 255 {
			bg = p.Canvas
		}
		bg.A = 255
		side.Background(bg)
		barHeight = max(barHeight, 54)
	} else if sidebarSurface.A > 0 {
		// Over the native material the sidebar is a translucent step, not a
		// fill, so the desktop keeps showing through it.
		side.Background(sidebarSurface)
	}
	side.Children(func() {
		titleBarBox := ui.Box(c.Key("sidebar-titlebar")).FillWidth().Height(barHeight).Shrink(0)
		if a.isDesktopPlatform() {
			titleBarBox.DragWindow()
		}
		titleBarBox.Children(func() {
			// The brand lives in the title bar beside the native traffic
			// lights, so the sidebar header starts with search.
			bar := c.TitleBar()
			brandLeft := float32(16)
			if phoneRoot {
				brandLeft = 14
			} else if a.isDesktopPlatform() && (a.compactWorkspace || a.prefs.Interface.Layout == 1) && bar.Left > 0 {
				brandLeft = bar.Left + 8
			}
			brandH := a.touchControlSize(c, 28)
			brand := ui.ButtonBase(c.Key("sidebar-brand-row")).Absolute().Left(brandLeft).Top(max(0, (barHeight-brandH)/2)).
				Height(brandH).Padding(0, 6, 0, 0).Radius(8).Gap(func() float32 {
				if phoneRoot {
					return 8
				}
				return 6
			}()).AlignItems(ui.Center).TabStop(false).FocusRing(false).Label("Kong")
			applyTouchPressScale(c, brand, 0.96, a.agentMotionDisabled(c))
			brand.Children(func() {
				if phoneRoot {
					renderPixelKongMark(c, 18, t.Dark, p, a.agentAnySessionRunning(), a.agentMotionDisabled(c))
					ui.Text(c, "Kong").FontSize(20).FontWeight(700).TextColor(p.Text).SingleLine()
				} else {
					renderPixelKongMark(c, 14, t.Dark, p, a.agentAnySessionRunning(), a.agentMotionDisabled(c))
					ui.Text(c, "Kong").FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
				}
			})
			brand.OnClick(func() {
				if a.agent.sidebarListScroll.Y > 1 {
					a.touchHapticLight(c)
					if a.agentMotionDisabled(c) {
						a.agent.sidebarListScroll.Y = 0
					} else {
						a.agent.sidebarListScroll.ScrollTo(0, 0, a.agentScrollGlideAnim())
					}
					c.Invalidate()
				}
			})
			if phoneRoot {
				size := a.touchControlSize(c, 44)
				tx := a.tx(c)
				newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Absolute().Top((barHeight - size) / 2).Right(10).
					Size(size, size).Radius(12).Center().Shrink(0).
					Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
				applyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
				pillBg := p.Accent.Alpha(0.14)
				iconCol := p.Accent
				if newBtn.Pressed() {
					pillBg = p.Accent.Alpha(0.24)
				}
				newBtn.Children(func() {
					ui.Box(c).Size(36, 36).Radius(11).Center().Background(pillBg).Children(func() {
						agentSquarePenIcon.standardView(c, iconCol)
					})
				})
				newBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.agent.projectFilterOpen = false
					a.triggerShortcutNewSession()
				})
				if a.agent.sidebarListScroll.Y > 4 {
					ui.Box(c.Key("phone-root-nav-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
						Background(p.Border.Alpha(0.65)).IgnoreInput(true)
				}
			} else if a.compactWorkspace {
				size := a.touchControlSize(c, 28)
				if a.useTouchUI(c) {
					tx := a.tx(c)
					ui.Row(c.Key("compact-sidebar-top-actions")).Absolute().Top((barHeight - size) / 2).Right(8).Gap(2).AlignItems(ui.Center).Children(func() {
						newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Size(size, size).Radius(8).Center().Shrink(0).
							Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
						col := p.Muted
						if newBtn.Pressed() {
							newBtn.Background(p.Pressed)
							col = p.Text
						} else if touchHover(c, newBtn) {
							newBtn.Background(p.Hover)
							col = p.Text
						}
						applyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
						newBtn.Children(func() { agentSquarePenIcon.standardView(c, col) })
						newBtn.OnClick(func() {
							a.touchHapticSelection(c)
							a.compactSidebarOpen = false
							a.triggerShortcutNewSession()
						})
						a.compactSidebarToggle(c, p, true)
					})
				} else {
					a.compactSidebarToggle(c, p, true).Absolute().Top((barHeight - size) / 2).Right(8)
				}
			} else if a.useTouchUI(c) {
				size := a.touchControlSize(c, 28)
				tx := a.tx(c)
				rightOffset := size + 12
				newBtn := ui.ButtonBase(c.Key("sidebar-top-new-chat")).Absolute().Top((barHeight - size) / 2).Right(rightOffset).
					Size(size, size).Radius(8).Center().Shrink(0).
					Label(tx.SidebarNewChat()).Tooltip(tx.SidebarNewChat())
				col := p.Muted
				if newBtn.Pressed() {
					newBtn.Background(p.Pressed)
					col = p.Text
				} else if touchHover(c, newBtn) {
					newBtn.Background(p.Hover)
					col = p.Text
				}
				applyTouchPressScale(c, newBtn, 0.92, a.agentMotionDisabled(c))
				newBtn.Children(func() { agentSquarePenIcon.standardView(c, col) })
				newBtn.OnClick(func() {
					a.touchHapticSelection(c)
					a.triggerShortcutNewSession()
				})
			}
		})
		topPadding := float32(2)
		if a.fullScreen {
			// Keep the search header below the revealed native traffic-light capsule in macOS full screen.
			topPadding = 30
		}
		a.renderAgentSidebarBody(c, t, p, m, wl, topPadding)
		// The reference app separates the glass sidebar from the pane with a one point line
		// in both schemes: a lit line in dark mode and a subtle dark hairline
		// in light mode reinforcing the sidebar's tonal step.
		edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
		if edge.A > 0 && !a.compactWorkspace {
			divider := ui.Box(c.Key("sidebar-edge")).Absolute().Top(0).Bottom(0).Width(edgeWidth).Background(edge)
			if a.prefs.Interface.Layout == 2 && !a.compactWorkspace {
				divider.Left(0)
			} else {
				divider.Right(0)
			}
		}
	})
}

func (a *app) windowTabRow(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, w *WorkspaceWindow, label string, icon iconRef) {
	tx := a.tx(c)
	wl := a.ensureLayout()
	active := wl.ActiveWindowID == w.ID
	glass := a.material == 0
	inSidebar := a.prefs.Interface.Layout != 0
	canClose := len(wl.Windows) > 1

	closeSize := float32(22)
	if a.useTouchUI(c) {
		closeSize = max(float32(22), min(m.RowHeight-4, 30))
	}
	closeInset := (m.RowHeight - closeSize) / 2

	row := ui.Row(c.Key("nav-row-" + w.ID)).Height(m.RowHeight).Radius(m.RowRadius).AlignItems(ui.Center).Shrink(0)
	rowHovered := row.Hovered()
	showClose := canClose && (rowHovered || a.useTouchUI(c))

	rightPad := float32(10)
	if showClose || (!inSidebar && canClose) {
		rightPad = closeInset + closeSize + 4
	}

	row.Children(func() {
		b := ui.ButtonBase(c.Key("nav-"+w.ID)).FillHeight().Padding(0, rightPad, 0, 10).Radius(m.RowRadius).
			Label(label).Role(ui.RoleTab).AccessSelected(active).Gap(5).AlignItems(ui.Center).Justify(ui.Start).
			// Every row reserves the same hairline, so the label does not shift
			// when the active row gains its rim.
			Border(selectionRimWidth(t.Dark), ui.Color{})
		if inSidebar {
			b.Grow(1).MinWidth(0)
		}
		if active {
			// The reference app draws the active row as a lit capsule: a faint fill that glows
			// toward the top and bottom edges, a rim that is bright at those
			// edges and dark along the sides, and semibold text.
			if glass {
				b.LinearGradient(selectionCapsule(t.Dark)).BorderLinearGradient(selectionRim(t.Dark))
			} else {
				_, _, _, selectedSurface := a.mainSurfaces(t, p)
				b.Background(selectedSurface)
			}
		} else if b.Pressed() {
			b.Background(p.Pressed)
		} else if rowHovered {
			b.Background(p.Hover)
		}
		b.Children(func() {
			// Over the glass material the reference app quiets an unselected label to a share
			// of the theme's content color and keeps the selected one whole.
			chrome := a.material == 0
			if a.prefs.Interface.TabIcons > 0 {
				// The reference app draws each session icon as a small terminal badge: a face
				// that contrasts with the row and a shell glyph inside. The glyph
				// keeps the theme's own text color even over the glass material,
				// where the label beside it is quieted.
				color := p.Text
				if a.prefs.Interface.TabColor != "Never" && (a.prefs.Interface.TabColor == "Always" || active && c.WindowActive()) {
					color = p.Accent
				}
				tabBadge(c, a.resolvedShellDark(t.Dark), icon, color)
			}
			textColor := tabLabelColor(t.Dark, p)
			if active {
				textColor = p.Text
			}
			if chrome {
				// The reference app keeps the badge glyph at full strength and quiets the label
				// of an unselected row.
				textColor = p.Text
				if !active {
					textColor = textColor.Alpha(chromeMuted(t.Dark))
				}
			}
			text := ui.Text(c, label).FontSize(m.FontSize).SingleLine().Ellipsis("…").TextColor(textColor)
			if inSidebar {
				text.MinWidth(0)
			}
			if active {
				text.FontWeight(600)
			}
		})
		b.OnClick(func() {
			wl.ActiveWindowID = w.ID
			a.recordWorkspaceNav()
		})

		if showClose {
			closeLabel := tx.LayoutCloseTab()
			cb := ui.ButtonBase(c.Key("nav-close-"+w.ID)).
				Absolute().Right(closeInset).Top(closeInset).
				Size(closeSize, closeSize).Radius(closeSize / 2).Center().
				Label(closeLabel).Tooltip(closeLabel)
			if cb.Pressed() {
				cb.Background(p.Pressed)
			} else if cb.Hovered() {
				cb.Background(p.Hover)
			}
			closeTone := p.Muted
			if glass {
				closeTone = p.Text.Alpha(chromeMuted(t.Dark))
			}
			if cb.Hovered() || cb.Pressed() {
				closeTone = p.Text
			}
			cb.Children(func() { tabCloseIcon.standardView(c, closeTone) })
			cb.OnClick(func() {
				wl.closeWindow(w.ID)
				a.syncAgentAttachments()
			})
		}
	})
}

func (a *app) toggle(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, h, sidebarWidth float32, bar ui.TitleBar) {
	tx := a.tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	label := tx.HideSidebar()
	if a.collapsed {
		label = tx.ShowSidebar()
	}
	collapsedLeft := float32(8)
	if bar.Left > 0 {
		collapsedLeft = max(float32(bar.Left)+8, 84)
	}
	if !a.isDesktopPlatform() {
		collapsedLeft = 8
	} else if a.fullScreen {
		collapsedLeft = 4
	}
	toggleWidth := a.touchControlSize(c, 28)
	left := collapsedLeft
	if a.prefs.Interface.Layout == 1 {
		left = max(collapsedLeft, sidebarWidth-toggleWidth-8)
	}
	th := a.touchControlSize(c, max(float32(26), m.ControlHeight))
	top := (h - th) / 2
	tip := label
	if sc := a.shortcutDisplayFor("client.sidebar.toggle"); sc != "" {
		tip += "  " + sc
	}
	b := ui.ButtonBase(c.Key("sidebar-toggle")).Absolute().Left(safeLeft+left).Top(safeTop+top).Size(toggleWidth, th).Radius(6).
		Center().Label(label).Tooltip(tip)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if b.Hovered() {
		b.Background(p.Hover)
	}
	iconColor := p.Muted
	if a.material == 0 {
		iconColor = p.Text.Alpha(chromeMuted(t.Dark))
	}
	if b.Hovered() || b.Pressed() {
		iconColor = p.Text
	}
	b.Children(func() { sidebarIcon.standardView(c, iconColor) })
	b.OnClick(func() { a.toggleSidebar() })
}

func (a *app) navigationButtons(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, h, sidebarWidth float32, bar ui.TitleBar) {
	tx := a.tx(c)
	collapsedLeft := float32(8)
	if bar.Left > 0 {
		collapsedLeft = max(float32(bar.Left)+8, 84)
	}
	if a.fullScreen {
		collapsedLeft = 4
	}
	toggleLeft := collapsedLeft
	if a.prefs.Interface.Layout == 1 {
		toggleLeft = max(collapsedLeft, sidebarWidth-36)
	}
	navLeft := collapsedLeft + 30
	navOpacity := float32(1)
	if a.prefs.Interface.Layout == 1 {
		if toggleLeft >= collapsedLeft+56 {
			navLeft = collapsedLeft
			if !a.agentMotionDisabled(c) {
				navOpacity = min(float32(1), max(float32(0), (toggleLeft-(collapsedLeft+56))/12))
			}
		} else {
			navLeft = toggleLeft + 30
			if !a.agentMotionDisabled(c) {
				navOpacity = min(float32(1), max(float32(0), (collapsedLeft+42-toggleLeft)/18))
			}
		}
	}

	th := max(float32(26), m.ControlHeight)
	top := (h - th) / 2
	const btnW = float32(26)

	canBack := a.canNavigateHistory(-1)
	canFwd := a.canNavigateHistory(1)

	historyMenuItems := func() []phoneActionSheetItem {
		if len(a.agent.navHistory) == 0 {
			return nil
		}
		start := 0
		end := len(a.agent.navHistory)
		if end > 12 {
			start = max(0, a.agent.navIndex-5)
			end = min(len(a.agent.navHistory), start+12)
			if end-start < 12 {
				start = max(0, end-12)
			}
		}
		items := make([]phoneActionSheetItem, 0, end-start)
		for i := end - 1; i >= start; i-- {
			idx := i
			lbl := a.navEntryLabel(tx, a.agent.navHistory[idx])
			items = append(items, phoneActionSheetItem{
				label:   lbl,
				checked: idx == a.agent.navIndex,
				run:     func() { a.jumpToNavHistory(idx) },
			})
		}
		return items
	}

	renderNavBtn := func(key string, leftPos float32, icon iconRef, label, actionID string, enabled bool, dir int) {
		tip := label
		if sc := a.shortcutDisplayFor(actionID); sc != "" {
			tip += "  " + sc
		}
		btn := ui.ButtonBase(c.Key(key)).Absolute().Left(leftPos).Top(top).Size(btnW, th).Radius(6).
			Center().Label(label).Tooltip(tip).Disabled(!enabled)
		if navOpacity < 1 {
			btn.Opacity(navOpacity)
		}
		if len(a.agent.navHistory) > 0 {
			a.attachAdaptiveContextMenuLazy(c, p, btn, key+"-history-actions", label, historyMenuItems)
		}
		if enabled {
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
		}
		iconColor := p.Muted
		if a.material == 0 {
			iconColor = p.Text.Alpha(chromeMuted(t.Dark))
		}
		if !enabled {
			iconColor = iconColor.Alpha(0.32)
		} else if btn.Hovered() || btn.Pressed() {
			iconColor = p.Text
		}
		btn.Children(func() { icon.standardView(c, iconColor) })
		btn.OnClick(func() { a.navigateHistory(dir) })
	}

	renderNavBtn("nav-back", navLeft, navBackIcon, tx.NavBack(), "client.navigation.back", canBack, -1)
	renderNavBtn("nav-forward", navLeft+btnW+2, navForwardIcon, tx.NavForward(), "client.navigation.forward", canFwd, 1)
}

func (a *app) resizeSidebar(c *ui.Context, h float32) {
	tx := a.tx(c)
	vp := a.viewport
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	contentW := max(float32(0), vp.WindowW-safeLeft-safeRight)
	sideW := a.effectiveSidebarWidth(contentW)
	gripW := float32(8)
	if a.useTouchUI(c) {
		gripW = 28
	}
	x := safeLeft + sideW - gripW/2
	if a.prefs.Interface.Layout == 2 {
		x = vp.WindowW - safeRight - sideW - gripW/2
	}
	grip := ui.Box(c.Key("sidebar-divider")).Bind(&a.sidebarHandle).Absolute().Left(x).
		Top(safeTop + h).Bottom(hwBottom + 8).Width(gripW).Cursor(ui.CursorResizeEW).Label(tx.ResizeSidebar()).Focusable()
	direction := float32(1)
	if a.prefs.Interface.Layout == 2 {
		direction = -1
	}
	if dx, _, held := grip.Dragged(); held {
		if !a.sidebarDragging {
			a.sidebarDragging = true
			a.sidebarDragBase = sideW
			a.sidebarDragTotal = 0
		}
		a.sidebarDragTotal += dx
		a.sidebarWidth = min(float32(380), max(float32(220), a.sidebarDragBase+a.sidebarDragTotal*direction))
	}
	if _, _, ended := grip.DragEnded(); ended {
		a.sidebarDragging = false
		a.sidebarDragTotal = 0
		a.preferencesChanged()
	}
	resize := func(delta float32) {
		a.sidebarWidth = min(float32(380), max(float32(220), a.effectiveSidebarWidth(contentW)+delta*direction))
		a.preferencesChanged()
	}
	grip.OnShortcut(0, ui.KeyLeft, func() { resize(-8) })
	grip.OnShortcut(0, ui.KeyRight, func() { resize(8) })
}

// effectiveSidebarWidth is the width the sidebar is laid out at. The stored
// preference survives so widening the window restores the user's choice, while
// narrow windows cap the sidebar at sidebarWidthRatioMax of the window so the
// main area keeps usable room. sidebarWidthFloor keeps the sidebar readable
// when the window is extremely narrow.
func (a *app) effectiveSidebarWidth(winW float32) float32 {
	pref := a.sidebarWidth
	if pref <= 0 {
		pref = uiMetrics(a.density == 1).SidebarWidth
	}
	if winW <= 0 {
		return pref
	}
	return min(pref, max(sidebarWidthFloor, winW*sidebarWidthRatioMax))
}

// group is a flat tonal card inside pane content. Theme surfaces step toward
// the text color like the settings cards; glass panes follow the same light
// ladder, where a card sits a quiet step below the pane in both schemes. Over
// the material the card is a translucent wash, so the pane keeps its
// transmission under it.
func (a *app) group(c *ui.Context, t *ui.Theme, p uiPalette, children func()) {
	var card ui.Color
	if a.material == 0 && a.prefs.Interface.GlassPanes {
		if t.Dark {
			card = ui.RGBA(255, 255, 255, .05)
		} else {
			card = ui.RGBA(0, 0, 0, .022)
		}
	} else {
		_, _, card, _, _, _, _, _ = appSettingsSurfaces(t.Dark, p)
	}
	ui.Column(c).Radius(12).Background(card).Clip().Children(children)
}
func divider(c *ui.Context, p uiPalette) { ui.Box(c).Height(1).Margin(0, 10).Background(p.Border) }
func boolToFloat(v bool) float32 {
	if v {
		return 1
	}
	return 0
}

func (a *app) syncMainWindowMaterial() {
	if a.win == nil || a.win.IsDestroyed() {
		return
	}
	target := mygo.VibrancyNone
	if a.material == 0 {
		target = mygo.VibrancyHUD
	}
	if a.appliedVibrancy != target {
		a.win.SetVibrancy(target)
		a.appliedVibrancy = target
	}
}

// ensureMainWindow recreates a closed primary window while retaining the
// application model. Opening Settings alone does not create a primary window.
func (a *app) ensureMainWindow() *mygo.Window {
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: a.msg().AppName(), Width: 1360, Height: 840, MinWidth: mainWindowMinWidth, MinHeight: 556,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: defaultTitleBarHeight,
		TrafficLightPosition: &mygo.Point{X: mainTrafficLightX, Y: mainTrafficLightY}, Transparent: true, StateKey: "main", Hidden: true, Content: ui.View(a.view),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	})
	// Keep native glass and UI materials stable without changing input focus.
	w.SetActiveAppearance(true)
	a.win = w
	a.appliedVibrancy = ""
	a.syncMainWindowMaterial()
	if chrome := a.ensureWindowChrome(); chrome != nil {
		if err := chrome.Configure(w, func() {
			a.fullScreen = false
			w.Invalidate()
		}); err != nil {
			log.Printf("Configure native window chrome: %v", err)
		}
	}
	if a.metalHUDWanted() {
		a.syncMetalHUDMainWindow(w)
	}
	a.fullScreen = w.IsFullScreen()
	a.windowMinimized = w.IsMinimized()
	w.OnMinimize(func() {
		a.windowMinimized = true
		w.Invalidate()
	})
	w.OnRestore(func() {
		a.windowMinimized = false
		w.Invalidate()
	})
	w.OnEnterFullScreen(func() {
		a.fullScreen = true
		a.settings.onFullScreenSpace = false
		w.Invalidate()
	})
	w.OnLeaveFullScreen(func() {
		a.fullScreen = false
		if a.settings.onFullScreenSpace {
			a.settings.onFullScreenSpace = false
			a.syncSettingsFullScreenSpace()
			if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
				a.settingsWin.ShowInactive()
			}
		}
		w.Invalidate()
	})
	w.OnClosed(func() {
		a.agentStopAllAudioAndRecording()
		if a.win == w {
			a.win = nil
			a.closeMobileExtensionPreview()
			a.closeAllInlineRyugi()
			a.windowMinimized = false
			a.appliedVibrancy = ""
		}
	})
	return w
}
func (a *app) openMainWindow() {
	a.backgrounded = false
	a.windowMinimized = false
	a.updateDockVisibility()
	w := a.ensureMainWindow()
	w.Show()
	w.Focus()
	a.markVisibleActiveSessionRead()
}

// trackpadSwipeDX maps horizontal trackpad InputScroll travel into Kong's
// physical-gesture convention (negative = fingers moved right, positive =
// fingers moved left), regardless of whether macOS Natural Scrolling is on or off.
func trackpadSwipeDX(ev ui.InputEvent) float32 {
	if ev.ScrollDirection == ui.ScrollDirectionTraditional {
		return -ev.DX
	}
	return ev.DX
}

func (a *app) handleSidebarGesture(ev ui.InputEvent) bool {
	return a.handleSidebarGestureWithContext(nil, ev)
}

func (a *app) handleSidebarGestureWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if a.touchInputActive || !a.isDesktopPlatform() {
		return false
	}
	f := &a.prefs.Interface
	// Pinch is deliberately not consumed: this preview has no pane zoom runtime.
	if !f.Trackpad || ev.Kind != ui.InputScroll || !ev.Precise || ev.Momentum || ev.Mods&ui.Alt != 0 || f.Gesture == "Off" {
		return false
	}
	if ev.Phase == ui.ScrollPhaseEnded || ev.Phase == ui.ScrollPhaseCanceled {
		a.gestureX = 0
		a.gestureIgnored = false
		return false
	}
	if ev.Phase == ui.ScrollPhaseBegan {
		a.gestureX = 0
		a.gestureIgnored = false
		if ev.DX == 0 && ev.DY == 0 {
			return false
		}
	}
	if !ev.Time.IsZero() && ev.Time.Sub(a.gestureTime) > 300*time.Millisecond {
		a.gestureX = 0
		a.gestureIgnored = false
	}
	if a.gestureIgnored {
		if !ev.Time.IsZero() {
			a.gestureTime = ev.Time
		}
		return false
	}
	if math.Abs(float64(ev.DX)) <= math.Abs(float64(ev.DY))*1.5 {
		return false
	}
	// Never steal horizontal scrolling from wide code blocks, diffs, or tables,
	// including when the same finger drag hits the horizontal scroll edge.
	if c != nil && ev.DX != 0 && c.CanScrollUnderPointer(ev.DX, 0) {
		a.gestureX = 0
		if ev.Phase != ui.ScrollPhaseNone {
			a.gestureIgnored = true
		}
		if !ev.Time.IsZero() {
			a.gestureTime = ev.Time
		}
		return false
	}
	if ev.Time.Sub(a.gestureTime) > 300*time.Millisecond {
		a.gestureX = 0
	}
	a.gestureTime = ev.Time
	swipeDX := trackpadSwipeDX(ev)
	if f.Layout == 2 {
		// Right-docked sidebar hides on swipe right and opens on swipe left.
		swipeDX = -swipeDX
	}
	a.gestureX += swipeDX
	if a.gestureX > 80 {
		if !a.collapsed {
			a.toggleSidebar()
		}
		a.gestureX = 0
	}
	if a.gestureX < -80 {
		if a.collapsed {
			a.toggleSidebar()
		}
		a.gestureX = 0
	}
	return true
}

func (a *app) resetContentHistorySwipe() {
	a.agent.swipeDir = 0
	a.agent.swipeDist = 0
	a.agent.swipeY = 0
	a.agent.swipeLocked = false
	a.agent.swipeIgnored = false
}

func (a *app) handleContentHistoryGesture(ev ui.InputEvent) bool {
	return a.handleContentHistoryGestureWithContext(nil, ev)
}

func (a *app) handleContentHistoryGestureWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if a.touchInputActive || !a.isDesktopPlatform() || (c != nil && usesTouchControls(c)) {
		return false
	}
	f := &a.prefs.Interface
	if !f.Trackpad || ev.Kind != ui.InputScroll || !ev.Precise || ev.Mods != 0 {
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
		if a.agent.swipeLocked && a.agent.swipeDir != 0 {
			return true
		}
		return false
	}
	if a.isCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	now := ev.Time
	if now.IsZero() {
		now = time.Now()
	}
	if now.Sub(a.agent.swipeTime) > 300*time.Millisecond {
		a.resetContentHistorySwipe()
	}
	swipeDX := trackpadSwipeDX(ev)
	// Preserve the left-edge trackpad swipe to reopen a collapsed left sidebar.
	if a.collapsed && f.Layout == 1 && f.Gesture != "Off" && ev.X < 48 && swipeDX < 0 && !a.agent.swipeLocked {
		return false
	}
	if a.agent.swipeIgnored {
		a.agent.swipeTime = now
		return false
	}
	if !a.agent.swipeLocked && ev.DX != 0 && c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		a.resetContentHistorySwipe()
		a.agent.swipeIgnored = true
		a.agent.swipeTime = now
		return false
	}
	if !a.agent.swipeLocked {
		a.agent.swipeDist += swipeDX
		a.agent.swipeY += ev.DY
		a.agent.swipeTime = now
		absX := math.Abs(float64(a.agent.swipeDist))
		absY := math.Abs(float64(a.agent.swipeY))
		if absX < 12 && absY < 12 {
			return false
		}
		a.agent.swipeLocked = true
		if absX <= absY*2.0 || absX <= 0 {
			a.agent.swipeIgnored = true
			return false
		}
		dir := 1
		if a.agent.swipeDist < 0 {
			dir = -1
		}
		if !a.canNavigateHistory(dir) {
			a.agent.swipeIgnored = true
			a.agent.swipeDir = 0
			a.agent.swipeDist = 0
			return false
		}
		a.agent.swipeDir = dir
	} else {
		a.agent.swipeDist += swipeDX
		a.agent.swipeTime = now
	}
	const triggerDist = 80
	if a.agent.swipeDir < 0 {
		if a.agent.swipeDist <= -triggerDist {
			a.navigateHistory(-1)
			a.resetContentHistorySwipe()
		}
		return true
	}
	if a.agent.swipeDir > 0 {
		if a.agent.swipeDist >= triggerDist {
			a.navigateHistory(1)
			a.resetContentHistorySwipe()
		}
		return true
	}
	return false
}

func (a *app) historySwipeOverlay(c *ui.Context, p uiPalette) {
	if a.agent.swipeDir == 0 || a.agent.swipeDist == 0 || time.Since(a.agent.swipeTime) > 280*time.Millisecond {
		return
	}
	if !a.canNavigateHistory(a.agent.swipeDir) {
		return
	}
	prog := min(float32(1), float32(math.Abs(float64(a.agent.swipeDist))/80))
	if prog < 0.12 {
		return
	}
	const size = float32(34)
	strip := ui.Row(c.Key("nav-swipe-overlay")).Absolute().Top(0).Bottom(0).AlignItems(ui.Center).IgnoreInput(true)
	icon := navForwardIcon
	if a.agent.swipeDir < 0 {
		icon = navBackIcon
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
			Children(func() { icon.standardView(c, fg) })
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
	if a.launchOpts.Canary {
		return
	}
	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: a.server.cfg.StateDir})
	if err != nil || cfg.StateDir == "" {
		return
	}
	_ = os.Remove(creation.BootSentinelPath(cfg.StateDir))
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
		Slot:           a.launchOpts.Slot,
		CoreBuildID:    CoreBuildID,
		PID:            os.Getpid(),
		Windows:        len(mygo.Windows()),
		FallbackReason: a.launchOpts.BootFallbackReason,
	})
	if outPath := a.launchOpts.CanaryOutPath; outPath != "" {
		_ = os.MkdirAll(filepath.Dir(outPath), 0700)
		_ = os.WriteFile(outPath, append(payload, '\n'), 0600)
	}
	fmt.Printf("KONG_CANARY_OK %s\n", payload)
	a.allowQuit = true
	mygo.App.Quit()
}

func runMain(args []string, baseOpts LaunchOptions) int {
	if handled, code := handleServerCLI(args); handled {
		return code
	}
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
	a := newApp()
	defer a.flushComposerDraftsNow()
	defer a.closeDiagnostics()
	defer a.shutdownTerminals()
	defer a.stopMobileLiveActivityRuntime()
	defer a.stopMobileKeepAliveRuntime()
	defer a.stopAppleCloudRuntime()
	defer a.shutdownRemoteHub()
	a.launchOpts = opts
	if err := a.loadPreferences(); err != nil {
		log.Printf("Settings: %v", err)
		a.setSettingsError(errLoadPreferences, err)
	}
	if !opts.Canary {
		a.installGoCrashOutput()
	}
	a.applyPersonalIrohRelaysToClient()
	if opts.Canary {
		a.persistSettings = false
		a.onboarding.open = false
		a.screensaver.open = false
	}
	a.refreshSystemAppearance()
	a.syncNativeAppearance()
	if !opts.Canary && os.Getenv("KONG_OPEN_ONBOARDING") == "1" && os.Getenv("KONG_SKIP_ONBOARDING") != "1" {
		a.onboarding.promptChecked = true
		a.startOnboarding(false)
	}
	if !opts.Canary && !a.onboarding.open && os.Getenv("KONG_OPEN_SCREENSAVER") == "1" {
		a.startScreensaver()
	}
	if a.prefs.Interface.Language != "" {
		mygo.App.SetLocale(a.prefs.Interface.Language)
	}
	if platformDesktop {
		a.configureLifecycle()
		mygo.Theme.OnUpdated(func() {
			a.updateAppIcon()
		})
		observeSystemAppearance(func() {
			mygo.RunOnMain(func() {
				a.updateAppIcon()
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
	mygo.App.WhenReady(func() {
		a.runtimeReady = true
		if platformDesktop {
			mygo.App.SetMenu(a.applicationMenu())
			a.setupTray()
		}
		if !opts.Canary {
			a.startServerRuntime()
			a.startAppleCloudRuntime()
			a.checkPendingCrashOnStartup()
			if platformDesktop {
				a.startDesktopWakeRecovery()
			} else {
				a.startMobileKeepAliveRuntime()
				a.startMobileLiveActivityRuntime()
			}
		}
		if !platformDesktop || opts.Canary || a.prefs.Interface.ShowOnLaunch || a.onboarding.open || a.screensaver.open {
			a.openMainWindow()
		} else {
			a.backgrounded = a.tray != nil
			a.updateDockVisibility()
		}
		if opts.Canary {
			time.AfterFunc(150*time.Millisecond, func() {
				mygo.RunOnMain(a.writeCanaryReportAndQuit)
			})
			return
		}
		if opts.RestoreSnapshotPath != "" {
			restoreCreationUISnapshotFn(a, opts.RestoreSnapshotPath)
		}
		if opts.BootFallbackReason != "" {
			handleCreationBootNoticesFn(a)
		}
		if platformDesktop {
			a.clearCreationBootSentinel()
			a.startUpdaterRuntime()
		}
		if os.Getenv("KONG_OPEN_SETTINGS") == "1" {
			a.settings.navigate(settingsCategoryIndex("general"))
			a.openSettings()
		}
		if os.Getenv("KONG_DEMO_PILL_WORKFLOW") == "1" {
			a.startPillDemoWorkflow()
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
