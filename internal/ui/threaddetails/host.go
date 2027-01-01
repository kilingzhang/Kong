package threaddetails

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"

	"github.com/egoist/mygo/ui"
)

// AgentMarkdownOpts selects the shared transcript Markdown renderer for
// agent-authored text shown in thread details.
type AgentMarkdownOpts struct {
	BlockID      string
	Source       string
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	Preview      bool
	Title        bool
	FontSize     float32
	FontWeight   int
}

type agentMarkdownRenderer interface {
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element
}

func (ctrl *Controller) renderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) (ui.Element, bool) {
	if ctrl == nil || ctrl.host == nil || strings.TrimSpace(opts.Source) == "" {
		return ui.Element{}, false
	}
	renderer, ok := ctrl.host.(agentMarkdownRenderer)
	if !ok {
		return ui.Element{}, false
	}
	return renderer.RenderAgentMarkdown(c, opts), true
}

func (ctrl *Controller) renderAgentTitleLine(
	c *ui.Context,
	blockID, source string,
	tone ui.Color,
	fontSize float32,
	fontWeight, maxLines int,
) (ui.Element, bool) {
	return ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: source, Tone: tone, ToneOverride: true,
		MaxLines: maxLines, Title: true, FontSize: fontSize, FontWeight: fontWeight,
	})
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}

// Host provides workspace, session, preferences, RPC, and theme integration to Controller.
type Host interface {
	PaneState(blockID string, create bool) PaneState
	BlockEffectiveServerAndRoot(blockID string) (sid, root string, proj agentproto.Project, hasProj bool)
	FindProject(projectID string) (agentproto.Project, bool)
	FindSession(sessionID string) (agentproto.Session, bool)
	SessionViewInfo(sessionID string) SessionViewInfo
	// OwnedChats returns the chats that belong to an owner, with up to archived of
	// those in the archive.
	OwnedChats(owner agentproto.SessionOwner, archived int) agentproto.OwnedChats
	// ScheduledTaskRuns lists the chats a task opened, limit at most and the
	// newest first, and tells how many there are, the archive included.
	ScheduledTaskRuns(taskID string, limit int) ([]agentproto.Session, int)
	// SessionOwner says what a chat is part of, false for one of the user's own.
	SessionOwner(tx locales.Messages, sess agentproto.Session) (OwnerRow, bool)
	SideChatsFor(sessionID string) []agentproto.Session
	SideChatDisabledReason(tx locales.Messages, blockID string) string
	SideChatAttentionKind(sessionID string) string
	// RenderChatTasks draws the tasks of a chat, width wide.
	RenderChatTasks(c *ui.Context, t *ui.Theme, p kit.Palette, blockID string, sess agentproto.Session, width float32)
	CanShowThreadDetails(blockID string) bool
	CanOpenInLocalHostShell(sid string) bool
	ServerLabel(sid string) string
	SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices
	LocalServerID() string
	NormalizeServerID(sid string) string
	LocalDeviceLabel() string

	ThreadDetailsOpen() bool
	SetThreadDetailsOpen(open bool)
	DefaultGitAction() string
	SetDefaultGitAction(mode string)
	SetDefaultOpenInApp(id string)
	IsItemVisible(id string) bool
	SetItemVisible(id string, vis bool)
	IsDefaultVisibility() bool
	ResetVisibility()
	PreferredProjectScriptID(projectID string) string
	SetPreferredProjectScriptID(projectID, scriptID string)
	IsCompactOrPhoneWorkspace() bool
	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, base float32) float32
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	MotionDisabled(c *ui.Context) bool
	MonoFontFamily() string
	EstimatedCanvasWidth(c *ui.Context) float32
	ViewportKeyboardState() (keyboardOpen bool, usableH, imeH, safeBottom float32)
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	SparkIcon() kit.IconRef
	FolderIcon() kit.IconRef
	CollabIcon() kit.IconRef
	Messages() locales.Messages
	InvalidateAllWindows()
	PostHubUIUpdate(fn func())

	HasGateway() bool
	CallNodeWorkspacePortsList(ctx context.Context, sid, root, sessionID string) ([]LocalDevServerEntry, error)
	CallNodeWorkspacePortStop(ctx context.Context, sid, root, sessionID string, pid int) error
	CallNodeSessionServicesList(ctx context.Context, sid, sessionID string) ([]agentproto.SessionService, error)
	CallNodeSessionServiceStop(ctx context.Context, sid, sessionID, serviceID string) (agentproto.SessionService, error)
	CallNodeSessionServiceLogs(ctx context.Context, sid, sessionID, serviceID string, tail int) (kongrpc.SessionServiceLogsOutput, error)
	GitSummaryForServer(sid, root, base string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	FetchGitBranchesForServer(sid, root string, onDone func(kongrpc.FSGitBranchesOutput, error))
	CheckoutGitBranchForServer(sid string, in kongrpc.FSGitCheckoutInput, onDone func(kongrpc.FSGitCheckoutOutput, error))
	ExecGitActionForServer(sid string, in kongrpc.FSGitActionInput, onDone func(kongrpc.FSGitActionOutput, error))
	ToastGitActionSuccess(out kongrpc.FSGitActionOutput, tx locales.Messages)
	SetProjectScripts(projectID string, scripts []agentproto.ProjectScript, onDone func(error))
	RunProjectScriptInTerminal(blockID string, script agentproto.ProjectScript)
	CheckoutPRInWorktree(blockID, sid, root, projectID, sessionID, ref string)
	RebindSessionToWorktree(blockID, sessionID, wtPath, branch string)
	ForceRefreshSession(sessionID string)
	ToggleTerminalSplit(blockID string)
	ToggleRightPanel(blockID string)
	OpenRightPanelSurface(blockID, kind, target string)
	SwitchBlockSession(blockID, sessionID string)
	// OpenOwnedChat opens a chat that belongs to the chat of a block, or to the
	// same schedule.
	OpenOwnedChat(sess agentproto.Session, blockID string)
	MayShowInList(sess agentproto.Session) bool
	SetInList(sessionID string, on bool)
	StopSession(sessionID string)
	SelectedOpenInApp() OpenInApp
	ResolvedOpenInApps() []OpenInApp
	LaunchOpenInApp(appID, root string) error
	QueueToast(kind, title, detail string)
	QueueErrorToast(err error)
	ClearComposerOverlaysOnPopoverOpen(blockID string)
	ClearComposerFocus(blockID string)

	ScheduledTasksForSession(sessionID string) []agentchat.TaskOnServer
	OpenScheduledTaskSettings(srvID, taskID string)
	RunScheduledTaskNow(srvID, taskID string, onDone func(err error))
	SetScheduledTaskEnabled(srvID, taskID string, enabled bool, onDone func(err error))
	IsScheduledTaskBusy(taskKey string) bool
	SetScheduledTaskBusy(taskKey string, busy bool)
	// ChatUsage returns the limits that count for the chat of a block, and reads
	// them again when they are old.
	ChatUsage(blockID string) []kongproto.ProviderAccountLimits
	SubagentStatusLabel(tx locales.Messages, status string) string
	IsWorkflowSession(sub agentproto.Session) bool
	RenderWorkflowLineageRow(c *ui.Context, args WorkflowLineageRowArgs)
	RenderWorktreeRepoSwitcher(c *ui.Context, args WorktreeRepoSwitcherArgs)
	AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []MenuActionItem)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, args AdaptiveSheetGestureArgs) bool
}

// Controller manages thread-details card layout, workspace header controls, git actions, and modals.
type Controller struct {
	host                 Host
	localServersCache    map[string]*LocalServersCacheState
	sessionServicesCache map[string]*SessionServicesCacheState
	sessionServiceUI     SessionServiceUIState
}

// NewController constructs a thread-details controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{
		host:                 host,
		sessionServicesCache: make(map[string]*SessionServicesCacheState),
		sessionServiceUI: SessionServiceUIState{
			LogsOpen:    make(map[string]bool),
			Logs:        make(map[string]kongrpc.SessionServiceLogsOutput),
			LogsLoading: make(map[string]bool),
			LogsErr:     make(map[string]string),
			StopBusy:    make(map[string]bool),
		},
	}
}
