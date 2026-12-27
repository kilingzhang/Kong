package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/hostsys"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/healthreport"
	botsui "kong/internal/ui/bots"
	browserui "kong/internal/ui/browser"
	chat "kong/internal/ui/chat"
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
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/internal/ui/remotedesktop"
	roomui "kong/internal/ui/room"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/ui/simdevices"
	threaddetails "kong/internal/ui/threaddetails"
	workflowsui "kong/internal/ui/workflows"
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
	singleInstance  *hostsys.SingleInstanceGuard
}

type appAuxScrollState struct {
	usageRefresh       ui.RefreshState
	usageDismissOffset ui.Point
	settingsBackOffset ui.Point
	serverScroll       ui.ScrollState
}

type paneTDState struct {
	wsGitA   threaddetails.BranchState
	wsGitB   threaddetails.CommitState
	tdMenusA threaddetails.MenusAState
	tdMenusB threaddetails.MenusBState
	tdLayout threaddetails.LayoutState
}

func (s *paneTDState) tdState() threaddetails.PaneState {
	if s == nil {
		return threaddetails.PaneState{}
	}
	return threaddetails.PaneState{
		Branch: &s.wsGitA,
		Commit: &s.wsGitB,
		MenusA: &s.tdMenusA,
		MenusB: &s.tdMenusB,
		Layout: &s.tdLayout,
	}
}

func (s *paneTDState) closeAllTDMenus()    { s.tdState().CloseAllMenus() }
func (s *paneTDState) anyTDMenuOpen() bool { return s.tdState().AnyMenuOpen() }

func (a *app) resetTDTransientState(blockID string) {
	if td := a.paneTD(blockID, false); td != nil {
		td.wsGitA.WorkspacePopoverOpen = false
		td.wsGitA.WorkspacePopoverView = ""
		td.wsGitB.GitErr = ""
		td.wsGitA.BranchesErr = ""
		td.wsGitA.ScriptErr = ""
	}
}

func (a *app) paneTD(blockID string, create bool) *paneTDState {
	if a == nil || blockID == "" {
		return nil
	}
	if a.paneMaps.paneTD == nil {
		if !create {
			return nil
		}
		a.paneMaps.paneTD = make(map[string]*paneTDState)
	}
	st := a.paneMaps.paneTD[blockID]
	if st == nil && create {
		st = &paneTDState{}
		a.paneMaps.paneTD[blockID] = st
	}
	return st
}

func (a *app) ensureOrchestratorPaneUIState(sessionID string) *orchestratorui.PaneUIState {
	if a.paneMaps.orchPaneUI == nil {
		a.paneMaps.orchPaneUI = make(map[string]*orchestratorui.PaneUIState)
	}
	st := a.paneMaps.orchPaneUI[sessionID]
	if st == nil {
		st = &orchestratorui.PaneUIState{}
		a.paneMaps.orchPaneUI[sessionID] = st
	}
	return st
}

type appWorkspacePaneMaps struct {
	explorerCtrl        *explorer.Controller
	remoteMediaCacheDir string
	paneTD              map[string]*paneTDState
	orchPaneUI          map[string]*orchestratorui.PaneUIState
	terminalCwdMu       sync.Mutex
}

type appFeatureSubsystems struct {
	chat        *chat.Controller
	themes      settingsui.ThemeCache
	shortcuts   *shortcutsui.Controller
	browser     *browserui.Controller
	pageHost    *browserui.PageHost
	remotePages *browserui.RemotePageManager
	// webRoutes caches whether web views can load through another computer.
	webRoutes        *bool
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
	screenApps       screenAppsState
	cloudMesh        *cloudmesh.Controller
	mobile           *mobileclient.Controller
	outbox           *outboxui.Controller
	qrScanner        mobileQRScannerState
	pendingOpenURL   string
	pendingOpenFiles []string
	shell            *shellui.Controller
	sidebar          *sidebarui.Controller
	bots             *botsui.Controller
	room             *roomui.Controller
	issues           *issuesui.Controller
	workflows        *workflowsui.Controller
	flowStore        *agentchat.FlowsController
	botNotices       botNoticeState
	phoneAlerts      phoneAlertState
	healthReports    *healthreport.Reporter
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
