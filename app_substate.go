package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/chat/gitpanel"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/explorer"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/remotedesktop"
	"kong/internal/ui/simdevices"
	"kong/internal/windowchrome"
	"sync"
	"time"
)

type appWindowLifecycleState struct {
	gestureX        float32
	gestureTime     time.Time
	gestureIgnored  bool
	runtimeReady    bool
	systemDark      bool
	appIcon         *appIconArtwork
	appliedDockIcon *appIconArtwork
	appliedTrayIcon *appIconArtwork
	appliedVibrancy mygo.Vibrancy
	settingsWin     *mygo.Window
	desktopWin      *mygo.Window
	fullScreen      bool
	windowMinimized bool
	windowUnfocused bool
	windowChrome    windowchrome.Service
}

type appMetalHUDState struct {
	motionSeg             int
	metalHUDLayoutSeg     int
	metalHUDScale         float64
	metalHUDMainEnabled   bool
	metalHUDAppliedLayout string
	metalHUDSampledAt     time.Time
	metalHUDSampledLayout string
	metalHUDSampled       ui.PerfMetrics
}

type appCompactPhoneState struct {
	phoneWorkspace            bool
	phoneOnSessionList        bool
	phoneRootSkipAnim         bool
	compactWorkspace          bool
	compactSidebarOpen        bool
	compactTogglePane         string
	compactDrawerDragMode     uint8
	compactDrawerDragProgress float32
	compactTouchStartAt       time.Time
}

type appCompactOffsetsState struct {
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
	compactInspectorDismissed map[string]bool
	compactInspectorLastFocus map[string]string
	compactInspectorLastCount map[string]int
}

type appSidebarDragState struct {
	sidebarHandle       ui.Handle
	sidebarDragBase     float32
	sidebarDragTotal    float32
	sidebarDragging     bool
	sidebarTouchDrag    bool
	sidebarWindowResize int
}

type appWorkspacePaneMaps struct {
	explorerCtrl         *explorer.Controller
	remoteMediaCacheDir  string
	rightPanels          map[string]*rightPanelPane
	panelSelections      map[string]*panelSelectionState
	hiddenRightPanels    map[string]*hiddenRightPanel
	closedRightPanelTabs map[string][]closedRightPanelTab
	rpSubBlockParents    map[string]string
	sessionLayouts       map[string]*sessionPaneLayout
	terminalCwdMu        sync.Mutex
	localServersCache    localServersCacheState
	openInAppHook        func(appID, dirPath string) error
}

type appFeatureSubsystems struct {
	themes             themeState
	shortcuts          shortcutState
	notices            notificationRuntime
	feedback           feedbackReportState
	extUI              *extensionsui.Controller
	extDispatchMain    func(func())
	selectionActions   chatSelectionActionRegistry
	simDevices         *simdevices.Controller
	translation        translationPluginRuntime
	speech             speechRuntime
	uiDispatch         uiMainDispatchState
	devices            *devicesui.Controller
	wireInspector      *wireinspector.Controller
	gitPanel           *gitpanel.Controller
	media              *mediaui.Controller
	remoteDesktop      *remotedesktop.Controller
	cloudMesh          appleCloudState
	mobileKeepAlive    mobileKeepAliveState
	mobileLiveActivity mobileLiveActivityState
	qrScanner          mobileQRScannerState
	pendingOpenURL     string
	tray               *mygo.Tray
	trayPanel          trayPanelState
	onboarding         onboardingState
	screensaver        screensaverState
	updater            appUpdaterState
	launchOpts         LaunchOptions
	layoutGuides       layoutGuidesState
}
