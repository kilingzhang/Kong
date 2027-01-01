package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	_ "kong/internal/fdlimit"
	"kong/internal/nodebridge"
	"kong/internal/transport/netproxy"
	browserui "kong/internal/ui/browser"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/chat/gitpanel"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/chat/wireinspector"
	creationui "kong/internal/ui/creation"
	devicesui "kong/internal/ui/devices"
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
	defaultTitleBarHeight = 36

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
	sidebarWidth        float32
	auxScrolls          appAuxScrollState
	ws                  *workspace.Controller
	term                *terminalui.Controller
	paneMaps            appWorkspacePaneMaps
	creation            *creationui.Controller
	usage               *usageui.Controller
	overview            *overviewui.Controller
	overviewFocusBlock  string
	swipe               historySwipe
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

// currentLocale is the language of the app.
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

// tx are the texts of the app.
func (a *app) tx() locales.Messages { return locales.In(a.currentLocale()) }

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
	m := a.tx()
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
	}
	a.invalidateAllWindows()
}

func (a *app) applicationMenu() *mygo.Menu {
	m := a.tx()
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
