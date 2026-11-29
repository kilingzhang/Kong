package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	mobileclient "kong/internal/client/mobile"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/gitpanel"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	outboxui "kong/internal/ui/chat/outbox"
	sidebarui "kong/internal/ui/chat/sidebar"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/chat/wireinspector"
	worktreeui "kong/internal/ui/chat/worktree"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/explorer"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/internal/ui/remotedesktop"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/ui/simdevices"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/internal/windowchrome"
	"sync"
	"time"
)

type appWindowLifecycleState struct {
	gestureX        float32
	gestureTime     time.Time
	gestureIgnored  bool
	runtimeReady    bool
	appliedVibrancy mygo.Vibrancy
	settingsWin     *mygo.Window
	desktopWin      *mygo.Window
	fullScreen      bool
	windowMinimized bool
	windowUnfocused bool
	windowChrome    windowchrome.Service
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
	touchInputActive          bool
	platformDesktopOverride   *bool
	hwSafeBottom              float32
	compactInspectorDismissed map[string]bool
	compactInspectorLastFocus map[string]string
	compactInspectorLastCount map[string]int
	serverScroll              ui.ScrollState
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
}

type appFeatureSubsystems struct {
	themes           settingsui.ThemeCache
	shortcuts        *shortcutsui.Controller
	extUI            *extensionsui.Controller
	extDispatchMain  func(func())
	selectionActions chatSelectionActionRegistry
	simDevices       *simdevices.Controller
	translation      *translationui.Controller
	voice            *voiceui.Controller
	devices          *devicesui.Controller
	wireInspector    *wireinspector.Controller
	approvals        *approvalsui.Controller
	orchestrator     *orchestratorui.Controller
	toolCards        *toolcards.Controller
	worktree         *worktreeui.Controller
	companion        *companionui.Controller
	threadDetails    *threaddetails.Controller
	gitPanel         *gitpanel.Controller
	markdown         *markdownui.Controller
	media            *mediaui.Controller
	remoteDesktop    *remotedesktop.Controller
	cloudMesh        *cloudmesh.Controller
	mobile           *mobileclient.Controller
	outbox           *outboxui.Controller
	qrScanner        mobileQRScannerState
	pendingOpenURL   string
	shell            *shellui.Controller
	sidebar          *sidebarui.Controller
	gwMgr            *gateway.Manager
	launchOpts       LaunchOptions
}

type agentTones = kit.AgentTones

type agentCardPalette = kit.CardPalette

func (a *app) agentChatTones(t *ui.Theme, p kit.Palette) agentTones {
	return kit.AgentChatTones(a.material, t, p)
}

func (a *app) agentMotionDisabled(c *ui.Context) bool {
	return kit.MotionDisabled(a.motion, c)
}

func (a *app) agentDisclosureAnim() ui.Animation {
	return kit.DisclosureAnim(a.motion)
}

func (a *app) agentScrollGlideAnim() ui.Animation {
	return kit.ScrollGlideAnim(a.motion)
}

func (a *app) agentProgress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	return kit.Progress(el, key, open, a.motion, c)
}

var (
	agentChevronRight    = kit.AgentChevronRight
	agentFolderIcon      = kit.AgentFolderIcon
	agentSendIcon        = kit.AgentSendIcon
	agentQueueIcon       = kit.AgentQueueIcon
	agentSteerIcon       = kit.AgentSteerIcon
	agentStopIcon        = kit.AgentStopIcon
	agentShieldWriteIcon = kit.AgentShieldWriteIcon
	agentShieldReadIcon  = kit.AgentShieldReadIcon
	agentShieldFullIcon  = kit.AgentShieldFullIcon
	agentSearchIcon      = kit.AgentSearchIcon
	agentFolderPlusIcon  = kit.AgentFolderPlusIcon
	agentSquarePenIcon   = kit.AgentSquarePenIcon
	agentPinIcon         = kit.AgentPinIcon
	agentPinSlashIcon    = kit.AgentPinSlashIcon
	agentCheckIcon       = kit.AgentCheckIcon
	navForwardIcon       = kit.NavForwardIcon
	agentSparkIcon       = kit.AgentSparkIcon
	agentPaperclipIcon   = kit.AgentPaperclipIcon
	agentBoltOutlineIcon = kit.AgentBoltOutlineIcon
	agentStarOutlineIcon = kit.AgentStarOutlineIcon
	agentStarFilledIcon  = kit.AgentStarFilledIcon
	agentPromptTraceIcon = kit.AgentPromptTraceIcon
	agentMicIcon         = kit.MicIcon
	agentPlayIcon        = kit.PlayIcon
	agentPauseIcon       = kit.PauseIcon
	agentVisionIcon      = kit.AgentVisionIcon
)
