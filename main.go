package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	_ "kong/internal/fdlimit"
	"kong/internal/nodebridge"
	"kong/internal/streamreveal"
	"kong/internal/transport/netproxy"
	browserui "kong/internal/ui/browser"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/chat/gitpanel"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/chat/wireinspector"
	creationui "kong/internal/ui/creation"
	devicesui "kong/internal/ui/devices"
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	overviewui "kong/internal/ui/overview"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/ui/simdevices"
	terminalui "kong/internal/ui/terminal"
	usageui "kong/internal/ui/usage"
	"kong/internal/ui/workspace"
	"kong/locales"
	"os"
	"runtime"
)

// CoreBuildID identifies the active libKongCore.dylib build ("factory" for stock builds).
var CoreBuildID = "factory"

// KongServerDomainSHA256 identifies the server source inputs this app was
// built with, matching kongd.ServerDomainHash of the bundled server. Windows
// builds inject it because they have no Info.plist to carry it; an empty value
// leaves the server-domain comparison to the bundle lookup or disables it.
var KongServerDomainSHA256 string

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
	// ScreenApp runs one computer's screen for the main app (screen_app.go).
	ScreenApp bool
}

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
	prefs               prefs.Preferences
	devicePrefs         prefs.DevicePreferences
	persistSettings     bool
	settingsError       string
	settingsErrKind     settingsErrKind
	settingsErr         error
	settingsErrServerID string
	subsystems          appFeatureSubsystems
	server              gateway.ServerRuntime
	gw                  gateway.Runtime
	nodeBridge          nodebridge.Bridge
	layout              *workspaceLayout
	winLifecycle        appWindowLifecycleState
	allowQuit           bool
	backgrounded        bool
	win                 *mygo.Window
	settings            *settingsui.Controller
	section             string
	material            int // 0 = Glass, 1 = Classic.
	density             int // 0 = Compact, 1 = Comfortable.
	motion              int
	motionSeg           int
	collapsed           bool
	viewport            kit.ViewportProfile
	heldKeys            ui.Modifiers // as the main window's frame began
	sidebarWidth        float32
	auxScrolls          appAuxScrollState
	ws                  *workspace.Controller
	term                *terminalui.Controller
	paneMaps            appWorkspacePaneMaps
	creation            *creationui.Controller
	usage               *usageui.Controller
	overview            *overviewui.Controller
	overviewFocusBlock  string
}

func newApp() *app {
	netproxy.InstallDefaultTransport()
	a := &app{
		material:     1,
		paneStyle:    1,
		prefs:        prefs.Default(),
		section:      sectionWorkspace,
		layout:       kit.NewWorkspaceLayout(),
		sidebarWidth: kit.Metrics(false).SidebarWidth,
		gw:           gateway.NewRuntime(),
	}
	a.ws = workspace.New(&workspaceHost{a: a})
	a.ws.NavA.PhoneOnSessionList = true
	a.term = terminalui.New(&terminalHost{a: a})
	a.settings = settingsui.New(&settingsHost{a: a})
	a.creation = creationui.New(&creationHost{a: a})
	a.usage = usageui.New(&usageHost{a: a})
	a.subsystems.simDevices = simdevices.New(&simDeviceHost{a: a})
	a.subsystems.browser = browserui.New(&browserHost{a: a})
	a.subsystems.devices = devicesui.New(&devicesHost{a: a})
	a.subsystems.wireInspector = wireinspector.New(&wireInspectorHost{a: a})
	a.subsystems.gitPanel = gitpanel.New(&gitPanelHost{a: a})
	a.subsystems.media = mediaui.New(&mediaHost{a: a})
	a.subsystems.shell = shellui.New(&shellHost{a: a})
	a.layout.OnCloseBlock = a.ws.ParkSideChatPanesForClosingBlock
	a.layout.OnDeleteBlock = a.deletePaneBlock
	return a
}

// deletePaneBlock forgets every per-pane resource a block owns. It is shared
// by live-pane close and by parked session layouts, so a pane cleaned up in
// either place releases the same preview state, chat view, and terminal PTY.
func (a *app) deletePaneBlock(blockID string) {
	if blockID == "" {
		return
	}
	if wl := a.wsCtrl().EnsureLayout(); wl != nil {
		if blk := wl.Blocks[blockID]; blk != nil && blk.Kind == blockKindAgentChat {
			if pv := a.chatCtrl().State.Panes[blockID]; pv != nil {
				if blk.SessionID != "" {
					chat.ApplyAgentPaneDraftToSession(a.chatCtrl().State.EnsureSessionView(blk.SessionID), pv)
				}
				a.chatCtrl().SavePersistedPaneDraft(blk, pv, "")
			}
		}
	}
	a.explorer().DestroyFilePreviewPane(blockID)
	a.explorer().DestroyExplorerPane(blockID)
	a.gitPanel().DestroyPane(blockID)
	a.wsCtrl().DestroyRightPanelPane(blockID)
	a.chatCtrl().DestroyPanelSelection(blockID)
	a.wsCtrl().DestroyHiddenRightPanelsForDraftBlock(blockID)
	a.wsCtrl().DestroyClosedRightPanelTabsForDraftBlock(blockID)
	delete(a.chatCtrl().State.Panes, blockID)
	delete(a.paneMaps.paneTD, blockID)
	a.term.DeleteBlock(blockID)
}

func (a *app) currentLocale() string {
	if a.prefs.Interface.Language != "" {
		return a.prefs.Interface.Language
	}
	if a.winLifecycle.runtimeReady && !cloudmesh.IsGoTestProcess() {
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
	if a.winLifecycle.runtimeReady && !cloudmesh.IsGoTestProcess() {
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
	tag = prefs.NormalizeLanguagePreference(tag)
	a.prefs.Interface.Language = tag
	a.preferencesChanged()
	a.applyLanguageChange(tag)
}

func (a *app) applyLanguageChange(tag string) {
	if a == nil {
		return
	}
	tag = prefs.NormalizeLanguagePreference(tag)
	if a.winLifecycle.runtimeReady && !cloudmesh.IsGoTestProcess() {
		mygo.App.SetLocale(tag)
	}
	if a.prefs.Developer.FakeAgentSandbox {
		a.chatCtrl().RefreshFakeProviderStatusForServerAsync(localServerID)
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
			a.settingsErrServerID = a.settingsCtrl().EffectiveSettingsTarget()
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
	if a.settingsErrServerID != "" && a.settingsErrServerID != a.settingsCtrl().EffectiveSettingsTarget() {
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
	if a.settings.ThemeEditor.DefaultName && a.themeEditorOpen() {
		a.settings.ThemeEditor.Draft.Name = m.ThemesUntitled()
	}
	if a.winLifecycle.runtimeReady {
		if kit.PlatformDesktop {
			mygo.App.SetMenu(a.applicationMenu())
			a.shell().SyncTrayMenu()
			a.shell().SyncUpdateActivityPill()
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.SetTitle(m.AppName())
		}
		if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
			a.winLifecycle.settingsWin.SetTitle(m.SettingsTitle())
		}
		if a.settings.ThemeEditor.Editor != nil && !a.settings.ThemeEditor.Editor.IsDestroyed() {
			a.settings.ThemeEditor.Editor.SetTitle(m.ThemesWindowTitle())
		}
	}
	a.nodeBridge.SetLocale(a.currentLocale())
	a.invalidateAllWindows()
	if a.settings.ThemeEditor.Editor != nil && !a.settings.ThemeEditor.Editor.IsDestroyed() {
		a.settings.ThemeEditor.Editor.Invalidate()
	}
}

func (a *app) applyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	kit.SetMotionContext(c, kit.MotionMode(a.motion))
	if a.motion == int(kit.MotionOff) {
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
	themeID := settingsui.SelectedThemeID(a.prefs.Themes, dark)
	uiFont := a.uiFontFamily()
	livePreview := a.themeEditorOpen() && a.settings.ThemeEditor.Preview &&
		(a.settings.ThemeEditor.Draft.Appearance == "dark") == dark
	key := settingsui.AppliedThemeCacheKey{
		Valid:        true,
		CacheGen:     a.subsystems.themes.CacheGen,
		Dark:         dark,
		ThemeID:      themeID,
		CustomCount:  len(a.prefs.Themes.Custom),
		Density:      a.density,
		UIFont:       uiFont,
		PrefAccent:   prefs.Accent,
		HighContrast: prefs.HighContrast,
		TextScale:    prefs.TextScale,
	}
	if !livePreview && a.subsystems.themes.AppliedTheme != nil && a.subsystems.themes.AppliedKey == key {
		c.SetTheme(a.subsystems.themes.AppliedTheme)
		streamreveal.SetContext(c, a.streamRevealConfig(c, a.subsystems.themes.AppliedPalette))
		return a.subsystems.themes.AppliedTheme, a.subsystems.themes.AppliedPalette, a.subsystems.themes.AppliedMetrics
	}
	t := *cur
	t.Dark = dark
	p := a.themePalette(t.Dark, kit.Colors(t.Dark))
	m := kit.Metrics(a.density == 1)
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
	t.FontSize = kit.FontBody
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
		a.subsystems.themes.AppliedKey = key
		a.subsystems.themes.AppliedTheme = resolved
		a.subsystems.themes.AppliedPalette = p
		a.subsystems.themes.AppliedMetrics = m
	}
	streamreveal.SetContext(c, a.streamRevealConfig(c, p))
	return resolved, p, m
}

func (a *app) streamRevealConfig(c *ui.Context, p kit.Palette) streamreveal.Config {
	scale := kit.StreamRevealMotionScale(kit.MotionMode(a.motion))
	dark := c.Theme().Dark
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	return streamreveal.Config{
		Effect:          a.prefs.Interface.StreamRevealEffect,
		Unit:            a.prefs.Interface.StreamRevealUnit,
		MotionScale:     scale,
		DisableMotion:   a.agentMotionDisabled(c),
		Dark:            dark,
		AccentPrimary:   primary,
		AccentSecondary: secondary,
		AccentTertiary:  tertiary,
	}
}

func (a *app) applyMainRootBackdrop(c *ui.Context, root ui.Element, t *ui.Theme, p kit.Palette) {
	desktopPlatform := a.wsCtrl().IsDesktopPlatform()
	prefs := c.Preferences()
	switch {
	case a.material != 0:
		_, activeSurface, _, _ := a.mainSurfaces(t, p)
		root.Background(activeSurface)
	case prefs.ReduceTransparency:
		opaque := t.Surface
		if !desktopPlatform {
			opaque = p.Canvas
		} else if p.ShellTint.A > 0 {
			opaque = opaque.Mix(p.ShellTint, float32(p.ShellTint.A)/255*0.88)
		}
		opaque.A = 255
		root.Background(opaque)
	case c.Vibrancy():
		root.Background(ui.Transparent)
	case !desktopPlatform:
		_, activeSurface, _, _ := a.mainSurfaces(t, p)
		canvas := p.Canvas
		if activeSurface.A == 255 {
			canvas = activeSurface
		}
		canvas.A = 255
		root.Background(canvas)
	default:
		if t.Dark {
			root.Background(ui.Hex("#36383c"))
		} else {
			root.Background(ui.Hex("#b4b6be"))
		}
	}
}

func (a *app) renderMainSafeInsetBands(c *ui.Context, t *ui.Theme, p kit.Palette, vp kit.ViewportProfile, contentW float32) {
	safeTop, safeRight, safeBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	hasSafeInsets := safeTop > 0 || safeRight > 0 || safeBottom > 0 || safeLeft > 0
	if !hasSafeInsets {
		return
	}
	if a.wsCtrl().NavA.CompactWorkspace {
		return
	}
	surface, _, _, _ := a.mainSurfaces(t, p)
	if surface.A == 0 {
		return
	}
	edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
	// The column on the left edge and the list beside it go on under the
	// screen's rounded corners.
	band := func(key string, x, w, h float32, top bool) {
		if h <= 0 || w <= 0 {
			return
		}
		el := ui.Box(c.Key(key)).Absolute().Left(x).Width(w).Height(h).Background(surface).IgnoreInput(true)
		if top {
			el.Top(0)
		} else {
			el.Bottom(0)
		}
		if edge.A > 0 {
			el.BorderWidth(0, edgeWidth, 0, 0).BorderColor(edge)
		}
	}
	column := safeLeft + a.wsCtrl().SideColumnTaken()
	list := a.wsCtrl().SideWidth(max(0, contentW)) - a.wsCtrl().SideColumnTaken()
	band("side-safe-top", 0, column, safeTop, true)
	band("side-safe-bottom", 0, column, safeBottom, false)
	band("sidebar-safe-top", column, list, safeTop, true)
	band("sidebar-safe-bottom", column, list, safeBottom, false)
	if safeLeft > 0 {
		ui.Box(c.Key("side-safe-left")).Absolute().Left(0).Top(safeTop).Bottom(safeBottom).Width(safeLeft).Background(surface).IgnoreInput(true)
	}
}

func (a *app) bindMainShellNavigation(c *ui.Context, shell ui.Element) {
	desktopPlatform := a.wsCtrl().IsDesktopPlatform()
	if !a.wsCtrl().NavA.CompactWorkspace {
		if !a.wsCtrl().NavB.TouchInputActive && !kit.UsesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.handleSidebarGestureWithContext(c, ev)
			})
		}
	} else if a.wsCtrl().UsesPhoneSessionRoot() {
		a.wsCtrl().NavA.CompactSidebarOpen = false
		a.wsCtrl().NavA.CompactDrawerDragMode = compactDrawerDragIdle
		a.wsCtrl().NavB.CompactDrawerOpenOffset = ui.Point{}
		if a.wsCtrl().NavA.PhoneOnSessionList {
			a.wsCtrl().NavB.PhoneRootPopOffset = ui.Point{}
		}
	} else if !a.wsCtrl().NavA.CompactSidebarOpen {
		if desktopPlatform && !a.wsCtrl().NavB.TouchInputActive && !kit.UsesTouchControls(c) {
			shell.HandleInput(func(ev ui.InputEvent) bool {
				return a.wsCtrl().HandleCompactSidebarTrackpadSwipeWithContext(c, ev)
			})
		}
		if !a.wsCtrl().UseTouchUI(c) || a.wsCtrl().CanPopCompactPane() || a.shell().Onboarding.Open || a.shell().Screensaver.Open || a.shell().Feedback.Open || a.usage.IsBlockingOverlayOpen() || a.settings.Window.InWindowOpen {
			a.wsCtrl().NavB.CompactDrawerOpenOffset = ui.Point{}
		}
	} else {
		a.wsCtrl().NavB.CompactDrawerOpenOffset = ui.Point{}
	}
	if !a.shell().Screensaver.Open {
		c.OnWindowShortcut(0, ui.KeyBack, func() {
			if !a.navigateFocusedBrowserHistory(-1) {
				a.chatCtrl().NavigateHistory(-1)
			}
		})
		c.OnWindowShortcut(0, ui.KeyForward, func() {
			if !a.navigateFocusedBrowserHistory(1) {
				a.chatCtrl().NavigateHistory(1)
			}
		})
		if !a.shell().Onboarding.Open && !a.shell().Feedback.Open && !a.usage.IsBlockingOverlayOpen() && !a.settings.Window.InWindowOpen && !a.chatCtrl().State.PaletteNav.PaletteOpen {
			c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyT, func() {
				if win := a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil {
					a.wsCtrl().ReopenLastClosedRightPanelTab(win.FocusedBlockID)
				}
			})
		}
	}
}

func (a *app) renderCompactMainShell(c *ui.Context, shell ui.Element, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	vp := a.viewport
	bar := c.TitleBar()
	if !a.wsCtrl().IsDesktopPlatform() {
		bar = ui.TitleBar{}
	}
	h := a.wsCtrl().TouchControlSize(c, max(float32(bar.Height), m.PaneHeaderHeight))
	if vp.IsShort() && vp.KeyboardOpen {
		h = 36
	}
	a.wsCtrl().NavA.CompactTogglePane = a.wsCtrl().CompactSidebarTogglePane()
	if a.wsCtrl().UsesPhoneSessionRoot() {
		a.wsCtrl().RenderPhoneRootNavigationStack(c, bar, shell, workspace.PhoneRootNavArgs{Theme: t, Pal: p, Met: m, VP: vp, WindowW: vp.WindowW, H: h})
		return
	}
	shell.Children(func() {
		if !a.wsCtrl().NavA.CompactSidebarOpen && a.wsCtrl().UseTouchUI(c) && !a.wsCtrl().CanPopCompactPane() && !a.shell().Onboarding.Open && !a.shell().Screensaver.Open && !a.shell().Feedback.Open && !a.usage.IsBlockingOverlayOpen() && !a.settings.Window.InWindowOpen {
			drawerW := max(1, a.wsCtrl().CompactDrawerWidth(c, vp.WindowW))
			drawerEdge := ui.Box(c.Key("compact-drawer-edge-open")).Absolute().
				Left(0).Top(h).Bottom(0).Width(kit.CompactSidebarEdge).ZIndex(25)
			dragOpts := ui.DraggableOptions{
				Axis: ui.Horizontal, Bounds: &ui.Rect{W: drawerW}, Rigid: true,
				Snap: ui.Nearest(ui.Point{}, ui.Point{X: drawerW}), Animation: a.wsCtrl().GestureNavAnim(c),
			}
			drawerEdge.Draggable(&a.wsCtrl().NavB.CompactDrawerOpenOffset, dragOpts)
			dragX := drawerEdge.DragOffset().X
			drawerEdge.Translate(-dragX, 0)
			disableMotion := a.agentMotionDisabled(c) || c.Instant()
			if !drawerEdge.Dragging() && a.wsCtrl().NavB.CompactDrawerOpenOffset.X >= drawerW*0.5 &&
				(disableMotion || !drawerEdge.Transitioning() || dragX >= drawerW*0.90) {
				a.wsCtrl().NavA.CompactSidebarOpen = true
				a.wsCtrl().NavB.CompactDrawerOpenOffset = ui.Point{}
				a.wsCtrl().NavA.CompactDrawerDragMode = compactDrawerDragIdle
				a.wsCtrl().NavA.CompactDrawerDragProgress = 0
				a.wsCtrl().BlurFocusedInputs(c)
				a.wsCtrl().TouchHapticSelection(c)
				c.Invalidate()
			} else if drawerEdge.Dragging() || dragX > 0.5 {
				if dragX > 16 && vp.KeyboardOpen {
					a.wsCtrl().BlurFocusedInputs(c)
				}
				a.wsCtrl().NavA.CompactDrawerDragMode = compactDrawerDragOpen
				a.wsCtrl().NavA.CompactDrawerDragProgress = max(0, min(1, dragX/drawerW))
			} else if a.wsCtrl().NavB.CompactDrawerOpenOffset.X == 0 && !drawerEdge.Dragging() && a.wsCtrl().NavA.CompactDrawerDragMode == compactDrawerDragOpen {
				a.wsCtrl().NavA.CompactDrawerDragMode = compactDrawerDragIdle
			}
		}
		if a.wsCtrl().NavA.CompactTogglePane == "" {
			chrome := ui.Row(c.Key("compact-chrome")).FillWidth().Height(h).Shrink(0).
				Padding(0, 8, 0, max(8, float32(bar.Left)+8)).AlignItems(ui.Center)
			if a.wsCtrl().IsDesktopPlatform() {
				chrome.DragWindow()
			}
			chrome.Children(func() {
				if !a.wsCtrl().RenderPhoneCompactChromeBack(c, p) {
					a.wsCtrl().CompactSidebarToggle(c, p, false)
				}
			})
		}
		a.wsCtrl().RenderContentSlot(c, t, p, m, h, 0)
	})
	a.wsCtrl().RenderCompactSidebar(c, t, p, m, shell, vp.WindowW, h)
}

func (a *app) renderMainGlobalOverlays(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32) {
	a.renderPlatformSettings(c, p)
	a.renderPlatformQRScanner(c, p)
	a.renderGlobalRemoteModals(c, p, false)
	a.subsystems.simDevices.RenderFloatingMiniPlayer(c, t, p)
	a.botsUI().RenderOverlays(c, p)
	a.issuesUI().RenderDialogs(c, issuesui.Args{Theme: t, Palette: p, Tx: a.tx(c)})
	a.renderWorkflowDialogs(c, t, p)
	a.shell().RenderFeedbackOverlay(c, p, false)
	a.media().RenderImagePreviewOverlayForWindow(c, t, p, false)
	a.media().RenderEditorOverlayForWindow(c, t, p, false)
	a.voice().RenderMobileFloatingVoicePill(c, t, p)
	a.shell().RenderServerUpdateOverlay(c, p)
	a.shell().RenderMobileCapturePromptOverlay(c, p)
	a.shell().RenderWindowPillToasts(c, p)
	a.shell().NotificationOverlay(c, p)
	hudTop := shellui.MetalHUDTopOffset(h, m.PaneHeaderHeight)
	a.shell().RenderMetalDebugHUD(c, a.tx(c), hudTop)
	a.shell().RenderLayoutGuides(c, p)
}

func (a *app) view(c *ui.Context) {
	a.heldKeys = c.Modifiers()
	c.SetZoom(a.resolvedUIZoom())
	a.shell().SyncMetalPerfMonitor(c)
	a.shell().BeginLayoutGuides()
	defer a.term.NoteInView(a.isMainSurfaceHidden(c))
	t, p, m := a.applyTheme(c)
	a.shell().ObserveRenderDiagnostics(c, t.Dark)
	a.noteChatInFront()
	a.noteSide()
	if a.subsystems.bots != nil {
		if blk, shown := a.shownBotBlock(); !shown || blk.SessionID == "" {
			a.subsystems.bots.ReleaseWorkPreview()
		}
	}
	desktopPlatform := a.wsCtrl().IsDesktopPlatform()
	vp := a.wsCtrl().UpdateViewportProfile(c)
	kit.SettleAfterResize(c)
	if a.winLifecycle.fullScreen || !desktopPlatform || vp.SafeTop > 0 || vp.SafeRight > 0 || vp.HWBottom > 0 || vp.SafeLeft > 0 {
		m.WindowRadius = 0
	}
	root := c.Root().Radius(m.WindowRadius)
	root.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp:
			if ev.Pointer == ui.PointerTouch {
				a.wsCtrl().NavB.TouchInputActive = true
			} else if ev.Pointer == ui.PointerMouse {
				a.wsCtrl().NavB.TouchInputActive = false
			}
		case ui.InputScroll:
			if !ev.Precise {
				a.wsCtrl().NavB.TouchInputActive = false
			}
		}
		a.shell().NoteUserActivity(ev, c.Now())
	})
	a.applyMainRootBackdrop(c, root, t, p)
	bar := c.TitleBar()
	if !desktopPlatform {
		bar = ui.TitleBar{}
	}
	h := a.wsCtrl().TouchControlSize(c, max(float32(bar.Height), m.PaneHeaderHeight))
	if vp.IsShort() && vp.KeyboardOpen {
		h = 36
	}
	a.wsCtrl().NavA.CompactTogglePane = ""
	if !a.wsCtrl().NavA.CompactWorkspace {
		a.wsCtrl().NavA.CompactSidebarOpen = false
		a.wsCtrl().NavA.CompactDrawerDragMode = compactDrawerDragIdle
	}
	a.shell().ObserveIdlePointerActivity(root, c)
	a.shell().ArmScreensaverIdleTimer(c)
	if browser := a.subsystems.browser; browser.MobilePreview != nil {
		if browser.MobilePreviewHides() {
			browser.RenderMobilePreview(c, t, p, vp)
			return
		}
		// A finger takes the page aside: it draws last, over everything.
		defer browser.RenderMobilePreview(c, t, p, vp)
	}
	onboardProg := a.shell().OnboardingVisibilityProgress(root, c)
	if a.shell().Onboarding.Open && onboardProg >= 0.999 {
		a.shell().OnboardingView(c, a.shellOverlayFrame(t, p, m, h, bar))
		a.renderPlatformQRScanner(c, p)
		a.renderGlobalRemoteModals(c, p, false)
		a.shell().RenderFeedbackOverlay(c, p, false)
		a.media().RenderImagePreviewOverlayForWindow(c, t, p, false)
		a.media().RenderEditorOverlayForWindow(c, t, p, false)
		a.shell().RenderMobileCapturePromptOverlay(c, p)
		a.shell().RenderWindowPillToasts(c, p)
		a.shell().NotificationOverlay(c, p)
		return
	}
	saverProg := a.shell().ScreensaverVisibilityProgress(root, c)
	if a.shell().Screensaver.Open && saverProg >= 0.999 {
		a.shell().ScreensaverView(c, a.shellOverlayFrame(t, p, m, h, bar))
		a.shell().RenderFeedbackOverlay(c, p, false)
		a.media().RenderImagePreviewOverlayForWindow(c, t, p, false)
		a.media().RenderEditorOverlayForWindow(c, t, p, false)
		a.shell().RenderMobileCapturePromptOverlay(c, p)
		a.shell().RenderWindowPillToasts(c, p)
		a.shell().NotificationOverlay(c, p)
		return
	}
	overviewProg := a.overviewCtrl().VisibilityProgress(root, c, a.agentMotionDisabled(c))
	if a.sessionOverviewOpen() && overviewProg >= 0.999 {
		a.renderSessionOverview(c, t, p, vp.WindowW, vp.WindowH, bar)
		a.renderMainGlobalOverlays(c, t, p, m, h)
		return
	}
	if !a.shell().Screensaver.Open && !a.sessionOverviewOpen() {
		a.shortcuts().Register(c)
	}
	a.renderMainSafeInsetBands(c, t, p, vp, vp.UsableW)
	shell := ui.Column(c.Key("shell")).Fill().AlignItems(ui.Stretch).Radius(m.WindowRadius)
	if a.shell().LayoutGuidesOn() {
		shell.Debug()
	}
	prefs := c.Preferences()
	if a.material == 0 {
		if !desktopPlatform && !c.Vibrancy() {
			shell.Radius(m.WindowRadius)
		} else if !prefs.ReduceTransparency {
			shell.Radius(m.WindowRadius).Background(kit.ShellGlassBackdrop(p))
		} else if prefs.HighContrast {
			shell.Radius(m.WindowRadius).Border(1, t.Border)
		}
	}
	a.bindMainShellNavigation(c, shell)
	kit.BeginWorkspaceResizeFrame(c)
	if desktopPlatform {
		kit.ObserveWindowLiveResize(c)
	}
	if a.wsCtrl().NavA.CompactWorkspace {
		a.renderCompactMainShell(c, shell, t, p, m)
	} else {
		a.wsCtrl().RenderDesktopWorkspace(c, bar, shell, workspace.DesktopWorkspaceArgs{Theme: t, Pal: p, Met: m, WindowW: vp.WindowW, H: h})
	}
	a.usage.RenderOverlay(c, t, p, m)
	a.sidebarUI().RenderQuickPaletteOverlay(c, t, p)
	a.sidebarUI().RenderDecisionDeckOverlay(c, t, p)
	a.sidebarUI().RenderSettleReadConfirmOverlay(c, t, p, m)
	a.chatCtrl().AgentRollbackOverlay(c, t, p)
	a.chatCtrl().AgentStopConfirmOverlay(c, t, p)
	a.chatCtrl().AgentSwitchConfirmOverlay(c, t, p)
	a.companion().RenderSideChatDeleteOverlay(c, t, p)
	a.worktreeUI().RenderOrphanDeleteModal(c, t, p, kit.AgentTones(a.agentChatTones(t, p)), a.agentSurfaces(t, p), a.tx(c))
	a.media().RenderVideoPreviewOverlay(c, t, p)
	if onboardProg > 0.005 {
		a.shell().OnboardingTransitionLayer(c, a.shellOverlayFrame(t, p, m, h, bar), onboardProg)
	}
	if saverProg > 0.005 || a.shell().Screensaver.Open {
		a.shell().ScreensaverTransitionLayer(c, a.shellOverlayFrame(t, p, m, h, bar), saverProg)
	}
	if overviewProg > 0.005 || a.sessionOverviewOpen() {
		a.overviewCtrl().TransitionLayer(c, a.sessionOverviewArgs(c, t, p, vp.WindowW, vp.WindowH, bar), overviewProg)
	}
	a.renderMainGlobalOverlays(c, t, p, m, h)
	if a.overviewCtrl().TakeFocusRestore() && a.overviewCtrl().FocusHeld {
		a.focusComposerAfterSessionOverview(c)
	}
	phase := kit.RenderWorkspaceResizeOverlay(c)
	if !phase.Active && a.wsCtrl().SplitResize.Active {
		a.wsCtrl().SplitResize = workspace.WorkspaceResizeState{}
	}
}

// mainWindowFullScreen reports whether the main window is in full screen.
func (a *app) mainWindowFullScreen() bool {
	return a.win != nil && !a.win.IsDestroyed() && a.win.IsFullScreen()
}

// syncSettingsFullScreenSpace lets the settings window join the main window's
// full-screen Space while it is in full screen, so that it shows above the
// main window instead of on another Space. The window stays independent: a
// child window would keep macOS from giving the main window a Space of its
// own when it enters full screen while Settings is open.
func (a *app) syncSettingsFullScreenSpace() {
	a.syncWindowFullScreenSpace(a.winLifecycle.settingsWin)
}

// syncWindowFullScreenSpace lets an independent window such as Settings join
// the main window's full-screen Space as an ordinary window while it is in full
// screen, instead of being taken full screen with it. It also drops that
// behavior again once the main window leaves full screen, so the window goes
// back to its own Space.
func (a *app) syncWindowFullScreenSpace(w *mygo.Window) {
	if w == nil || w.IsDestroyed() {
		return
	}
	w.SetVisibleOnAllWorkspaces(a.mainWindowFullScreen())
}

func (a *app) refreshMain() {
	if a.win != nil && !a.win.IsDestroyed() {
		a.wsCtrl().SyncMainWindowMaterial()
		a.win.Invalidate()
	}
}

func (a *app) applicationMenu() *mygo.Menu {
	m := a.msg()
	appSubmenu := []*mygo.MenuItem{
		{Role: mygo.RoleAbout, Label: m.MenuAboutKong()},
		a.shell().CheckUpdatesMenuItem(),
		{ID: "welcome-guide", Label: m.MenuWelcomeGuide(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.shell().ReopenOnboarding()
		}},
		{ID: "send-feedback", Label: m.MenuSendFeedback(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.shell().OpenFeedbackDialog(false, false)
		}},
		{ID: "session-overview", Label: m.MenuSessionOverview(), Checked: a.sessionOverviewOpen(), Accelerator: a.shortcuts().MenuAccelerator("session.overview"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.ToggleSessionOverview()
		}},
		{ID: "screensaver", Label: m.MenuScreensaver(), Checked: a.shell().Screensaver.Open, Accelerator: a.shortcuts().MenuAccelerator("client.screensaver"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.shell().ToggleScreensaver()
		}},
		{ID: "usage", Label: m.MenuUsage(), Accelerator: a.shortcuts().MenuAccelerator("client.usage.open"), Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			a.usage.Toggle()
		}},
		mygo.Separator(),
		a.shortcuts().SettingsMenuItem(),
		mygo.Separator(),
	}
	if runtime.GOOS == "darwin" {
		appSubmenu = append(appSubmenu,
			&mygo.MenuItem{Role: mygo.RoleServices}, mygo.Separator(),
			&mygo.MenuItem{Role: mygo.RoleHide}, &mygo.MenuItem{Role: mygo.RoleHideOthers}, &mygo.MenuItem{Role: mygo.RoleUnhide}, mygo.Separator(),
		)
	}
	appSubmenu = append(appSubmenu, &mygo.MenuItem{Role: mygo.RoleQuit})
	return a.shortcuts().AttachMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: appSubmenu},
		// File > Close is Kong's own item: it gives ⌘W/Ctrl+W to the focused pane,
		// and to the main window only when that pane was the last one.
		{Label: m.MenuFile(), Submenu: []*mygo.MenuItem{
			{ID: shortcutsui.ClosePaneMenuItemID, Label: m.MenuClosePane(), Accelerator: a.shortcuts().MenuAccelerator("client.close"),
				Click: func(_ *mygo.MenuItem, w *mygo.Window) {
					a.shortcuts().PerformCloseShortcut(w)
				}},
		}},
		{Role: mygo.RoleEditMenu}, {Role: mygo.RoleViewMenu}, {Role: mygo.RoleWindowMenu},
	}))
}
