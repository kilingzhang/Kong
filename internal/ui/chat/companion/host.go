package companion

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ComposerSideChatPayload holds resolved composer attachments, media, skills, and mentions for /btw launch.
type ComposerSideChatPayload struct {
	Prompt       string
	Attachments  []string
	Media        []agentproto.MediaInput
	Skills       []agentproto.SkillInput
	OrigMentions []agentproto.MentionInput
	Mentions     []agentproto.MentionInput
}

// DraftStartOpts describes the first turn submitted from an empty draft sidechat pane.
type DraftStartOpts struct {
	BlockID     string
	ProjectID   string
	Prompt      string
	Model       string
	Effort      string
	SandboxMode string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
}

// DraftStartPrepared reports the normalized inputs and optimistic render item handle from PrepareDraftSideChatStart.
type DraftStartPrepared struct {
	Started       bool
	Attachments   []string
	Media         []agentproto.MediaInput
	Skills        []agentproto.SkillInput
	Mentions      []agentproto.MentionInput
	OptItemHandle any
}

// RestoreDraftOpts passes normalized failed-turn payload back to the pane composer.
type RestoreDraftOpts struct {
	BlockID     string
	SentPrompt  string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
}

// SubmitTurnOpts launches the initial or queued turn for a newly bound sidechat session.
type SubmitTurnOpts struct {
	SessionID   string
	BlockID     string
	Prompt      string
	Engine      string
	Model       string
	Effort      string
	SandboxMode string
	ServiceTier string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
	PrebuiltOpt any
	OnStart     func(error)
}

// StopTaskButtonOpts configures the inline subagent task stop pill.
type StopTaskButtonOpts struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	KeyPrefix     string
	ConfirmKey    string
	Hint          string
	PadX          float32
	DisableMotion bool
	OnConfirm     func()
}

// AdaptivePanelOpts styles modal/bottom-sheet containers for the delete confirmation dialog.
type AdaptivePanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// SheetGestureOpts binds swipe-to-dismiss gestures on adaptive sheets.
type SheetGestureOpts struct {
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// Host provides session, layout, right-panel, translation, RPC, and theme hooks to companion UI.
type Host interface {
	LocalServerID() string
	SplitServerEntityID(id string) (serverID, rawID string)
	ServerGenFor(serverID string) uint64
	EnsureServerReadyForAction(serverID string)
	CallAgentRPC(ctx context.Context, serverID, method string, params, out any) error
	RunAgentRPC(fn func())
	RunMain(fn func())
	RuntimeReady() bool

	FindSession(sessionID string) (agentproto.Session, bool)
	FindSessionAny(sessionID string) (agentproto.Session, bool)
	AllSessions() []agentproto.Session
	SessionViewSnapshot(sessionID string) SessionStatusSnapshot
	DeleteSession(sessionID string)
	RecordMutationAgentIndex(serverID string, snap *agentproto.IndexSnapshot)
	ApplySideChatClose(serverID, sessionID string, snap *agentproto.IndexSnapshot, deleted bool)
	ApplySideChatPromote(serverID, sessionID string, snap *agentproto.IndexSnapshot, rehydrate bool)

	BlockByID(blockID string) (BlockRef, bool)
	FindBlockIncludingHidden(blockID string) (BlockRef, bool)
	AllLayoutBlocks() []BlockRef
	WindowContainingBlock(blockID string) (windowID string, leafIDs []string, ok bool)
	ActiveWindowID() string
	SetActiveWindowID(windowID string)
	WindowZoomedBlockID(windowID string) string
	ClearWindowZoom(windowID string)
	UnzoomWindowExcept(windowID, keepBlockID string)
	BlockOwnerSlot(blockID string) (ownerSess, ownerChat string, isCompanion, isAux bool)
	MarkCompanionBlockOwner(blockID, rootSessionID, rootBlockID string)
	FocusWorkspaceBlock(windowID, blockID string) bool
	SwitchBlockSession(blockID, sessionID string)
	ResetAndSwitchBlockSession(blockID, sessionID string)
	SetBlockSideChatTabs(blockID string, tabs []string)
	SplitCompanionChatRight(windowID, rootBlockID, rootSessionID, childSessionID string) (newBlockID string, ok bool)
	CloseBlockWithReplacement(windowID, blockID string) bool
	ToggleZoomBlock(blockID string)
	BindActivePaneToSession(sessionID string)
	BindWorkspaceChat(rootID, preferredParentBlockID string) (blockID string)
	ChatBlockForSessionInWindow(windowID, rootID string) (blockID string)

	FindRightPanelSideChat(sideChatID string) (winID, rpBlockID, surfID, subBlockID string, found bool)
	OpenRightPanelSurface(parentBlockID, sideChatID string) (surfID string)
	ActivateRightPanelSideChat(winID, rpBlockID, surfID, subBlockID string) bool
	CloseRightPanelForSubBlock(subBlockID string)
	RightPanelOwningSubBlock(subBlockID string) string
	FocusPaneComposer(blockID string)
	RecordWorkspaceNav()
	SyncAgentAttachments()

	SideChatDeleteConfirm() *SideChatDeleteConfirm
	BeginPendingSideChatOp(parentSessionID string) (opKey string, ok bool)
	BeginPendingAction(kind, sessionID string, timeout time.Duration) (opKey string, ok bool)
	IsPendingAction(c *ui.Context, kind, sessionID string) bool
	FinishPendingOp(opKey string)
	PanePickerOverrides(blockID string) (engine, model, effort, sandbox string)
	PaneShownSelection(blockID string) (selection agentproto.ExecutionProfile, runtimeMode string)
	SessionShownSelection(sess agentproto.Session) (selection agentproto.ExecutionProfile, runtimeMode string)
	PrepareComposerSideChatStart(parentBlockID, prompt string, fromComposer bool) (ComposerSideChatPayload, bool)
	RestoreComposerSideChatDraft(parentBlockID, rawCommand string)
	ConsumeComposerSideChatDraft(parentBlockID, rawCommand string, sent ComposerSideChatPayload)
	SubmitAgentTurn(opts SubmitTurnOpts)
	PrepareDraftSideChatStart(opts DraftStartOpts) DraftStartPrepared
	RestoreDraftSideChatFailed(opts RestoreDraftOpts)
	BindCreatedDraftSideChat(blockID, sessionID, sessionTitle string) (stillOpen bool)
	UnbindDraftSideChatIfMatching(blockID, sessionID string)
	// ShowDraftSendFailure says, above its message box, why the first message
	// of a side chat did not go out.
	ShowDraftSendFailure(blockID, serverID string, err error)

	DiagEnabled() bool
	RecordDiag(category, event string, fields map[string]any)

	TranslationInheritSessionOverride(fromSessionID, toSessionID string)
	TranslationEnabledFor(sessionID, engine string) bool
	TranslationRunBeforeSend(ctx context.Context, serverID, sessionID, engine, prompt string) (sentPrompt string, userOverlay *agentproto.TurnItemOverlay, extraContext string, err error)
	TranslationPostUIUpdate(fn func())
	TranslationRecordPendingUser(sessionID, blockID, sentPrompt string, userOverlay *agentproto.TurnItemOverlay, extraContext string)
	TranslationUserOriginalPromptForSent(sessionID, blockID, prompt string) string

	ResolveChatLaneInsets(c *ui.Context, blockID string, paneW, sidePad, colMaxW float32) (insetStart, insetEnd float32)
	ChatColumnMaxWidth(paneW float32) float32
	InterruptTurn(sessionID string)
	StopClaudeTaskForSession(blockID, taskID string)
	BlockWorkspaceServerID(blockID string) string
	SupportsStopTask(serverID, engine string) bool
	ExpandedScriptOpen(sessionID, key string) bool
	ToggleExpandedScript(sessionID, key string)
	TDWorkflowExpanded(blockID, subID string, defaultOpen bool) bool
	ToggleTDWorkflowExpanded(blockID, subID string, next bool)
	TDWorkflowPhaseOpen(blockID, phaseKey string) bool
	ToggleTDWorkflowPhaseOpen(blockID, phaseKey string, next bool)
	DismissTDTransient(blockID string)
	ToggleSubagentGroupExpanded(sessionID string, sessionView any, groupKey string, forceOpen bool) (expanded bool, flip func())

	RenderTimelineLoader(c *ui.Context, sessionID string, fontSize float32, dark bool, p kit.Palette, disableMotion bool)
	RenderStopTaskButton(c *ui.Context, opts StopTaskButtonOpts)
	IsStopTaskConfirming(c *ui.Context, confirmKey string) bool
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element
	RenderTraceChevron(c *ui.Context, rotDeg float32, col ui.Color)
	RenderTraceExternalArrow(c *ui.Context, col ui.Color)
	TraceLabelColor(dark bool, p kit.Palette, active bool) ui.Color
	TraceMetaColor(dark bool, p kit.Palette, active bool) ui.Color
	TraceStatusGutter(c *ui.Context) ui.Element

	FormatWorkDuration(ms int64) string
	FormatSentTime(ms int64, now time.Time) string
	ScaledDocFont(base float32) float32
	MonoFontFamily() string
	TouchControlSize(c *ui.Context, base float32) float32
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	ChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentProgress(el ui.Element, key string, active bool, c *ui.Context) float32
	SetDisclosureAnimating(blockID string)
	MotionDisabled(c *ui.Context) bool
	TouchHapticSelection(c *ui.Context)
	TouchHapticMedium(c *ui.Context)
	TouchHapticSuccess(c *ui.Context)
	TouchHapticWarning(c *ui.Context)
	Msg() locales.Messages
	Tx(c *ui.Context) locales.Messages
	QueueToast(kind, title, detail string)
	QueueErrorToast(err error)
	ActionBlockedToast(title, reason string)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (sheet bool)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptivePanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts SheetGestureOpts) bool
	InvalidateAllWindows()
}

// Controller manages sidechat lifecycle, companion tabs, subagent rows, workflows, and wake notifications.
type Controller struct {
	host          Host
	notifExpanded map[string]bool
	subagentCards map[string]*subagentCardState
}

// NewController creates a companion UI controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}
