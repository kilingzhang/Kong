package chat

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TDResidentOverlayOpts configures the thread-details resident overlay pass.
type TDResidentOverlayOpts struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	Block   *kit.UIBlock
	PaneW   float32
}

// OrchestratorTopStripOpts configures rendering the orchestrator top strip.
type OrchestratorTopStripOpts struct {
	Palette          kit.Palette
	Tones            kit.AgentTones
	Tx               locales.Messages
	BlockID          string
	SessionID        string
	ViewStatus       string
	SessStatus       string
	HasItemsOrEvents bool
	MessageCount     int
	Orc              *agentproto.OrchestratorState
}

// ExtensionArtifactCardOpts configures rendering an Artideck artifact card.
type ExtensionArtifactCardOpts struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	CardBorder  ui.Color
	Secondary   ui.Color
	Tx          locales.Messages
	BlockID     string
	ItemKey     string
	Card        *agentproto.ArtifactCardMeta
	AutoOpen    bool
	StatusLabel string
}

// ExtensionEventCardOpts configures rendering an extension timeline event card.
type ExtensionEventCardOpts struct {
	Palette    kit.Palette
	CardBorder ui.Color
	Secondary  ui.Color
	Tx         locales.Messages
	BlockID    string
	ItemKey    string
	Event      *agentproto.ExtensionEventMeta
}

// ChatHostOfflineStripOpts configures the remote host offline status strip.
type ChatHostOfflineStripOpts struct {
	Palette       kit.Palette
	Tx            locales.Messages
	CardBorder    ui.Color
	TextSecondary ui.Color
	BlockID       string
	ServerID      string
	SidePad       float32
	InsetStart    float32
	InsetEnd      float32
	ColMaxW       float32
}

// PreviewSnapshotRef holds file-preview restoration metadata for workspace navigation.
type PreviewSnapshotRef struct {
	ProjectRoot   string
	TargetLine    int
	TargetEndLine int
	TargetCol     int
}

// ThreadDetailsPort bridges chat to the sibling internal/ui/threaddetails package.
type ThreadDetailsPort interface {
	SetTDChatPaneBounds(blockID string, r ui.Rect)
	TDChatPaneWidth(blockID string) float32
	TDBlockingOrMenuOpen(blockID string) bool
	TDPopoverOpen(blockID string) bool
	ResetTDTransientState(blockID string)
	ResolveTDChatLane(c *ui.Context, blk *kit.UIBlock, paneW, sidePad, colMaxW float32) kit.ChatCanvasLane
	RenderTDResidentOverlay(c *ui.Context, opts TDResidentOverlayOpts)
}

// OrchestratorPort bridges chat to the sibling internal/ui/orchestrator package (Orchestrator & Swarm).
type OrchestratorPort interface {
	RenderOrchestratorTopStrip(c *ui.Context, opts OrchestratorTopStripOpts)
	ParseOrchestratorCommand(prompt string) (action, plannerSlot, executorSlot string, ok bool)
	HandleOrchestratorCommand(blockID, sessionID, action, plannerSlot, executorSlot, orchID string)
	ParseSwarmCommand(prompt string) (action, argText, mode string, ok bool)
	HandleSwarmCommand(blockID, sessionID, action, argText, mode string)
	ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string)
	EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string
	MaybeAutoOpenOrchestratorSplit(sessionID string)
	EnsureSwarmBoardSplitOpen(chatBlockID, sessionID string) string
	MaybeAutoOpenSwarmBoardSplit(sessionID, swarmID string)
	FindSwarmBoardBlockInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock
	SwarmBoardJumpToSeq(sessionID string, seq int64)
}

// ExtensionsPort bridges chat to the sibling internal/ui/extensions and translation hooks.
type ExtensionsPort interface {
	HasPendingInlineArtideckReveal(blockID, sessionID string) bool
	ReconcileInlineArtideckChoice(blockID string)
	InlineArtideckBlockVisible(blockID string) bool
	InstalledExtensions() []kongrpc.ExtensionStatusInfo
	AutoOpenIncomingArtifact(blockID, serverID string, card agentproto.ArtifactCardMeta, installed []kongrpc.ExtensionStatusInfo)
	OpenArtifactLink(blockID, serverID, dest string) bool
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool
	CloseInlineArtideckSession(sessionID string)
	ArtideckReviewStatus(card *agentproto.ArtifactCardMeta, tx locales.Messages) string
	RenderExtensionArtifactCard(c *ui.Context, opts ExtensionArtifactCardOpts)
	RenderExtensionEventCard(c *ui.Context, opts ExtensionEventCardOpts)
	RecordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string)
	RecordFollowUpSendError(sv *SessionView, blockID, prompt string, steerNow bool, err error)
	SelectionTranslationTargetNode(blk *kit.UIBlock, pv *PaneView, sessionID string) string
}

// ExplorerPort bridges chat to the sibling internal/ui/explorer file/diff preview panes.
type ExplorerPort interface {
	DestroyFilePreviewPane(blockID string)
	OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget)
	SyncTurnDiffPreviewPanes(sessionID, diff string)
	SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool)
	RenderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView)
	PreviewSnapshot(blockID string) (PreviewSnapshotRef, bool)
}

// DevicesPort bridges chat to the sibling internal/ui/devices remote host and picker flows.
type DevicesPort interface {
	RenderChatHostOfflineStrip(c *ui.Context, opts ChatHostOfflineStripOpts)
	OpenRemoteFolderPicker(serverID string, onPick func(chosenSID, chosenPath string))
	PairRemoteHostFromInput(raw string)
	AddRemoteProjectForBlock(serverID, remotePath, bindBlockID string)
	OpenRemoteProjectPicker(serverID, bindBlockID string)
}

// ShellAlertsPort bridges chat to root shell diagnostics, toasts, update triggers, and creation mode.
type ShellAlertsPort interface {
	DiagEnabled() bool
	IsBlockingOverlayOpen() bool
	IsRemoteDesktopCoveringMainWindow() bool
	ShowDevicesSettings()
	RecordDiag(category, event string, fields map[string]any)
	ClearAgentWorkingActivity(sessionID string)
	NotifyAgentTurnStarted(sessionID, workingTitle string) bool
	MaybeApplyUpdateWhenIdle()
	MaybeAdvanceServerUpdate()
	QueueToast(kind, title, body string)
	ActionBlockedToast(title, reason string)
	QueueErrorToast(err error)
	QueueToastID(id, kind, title, body string, timeout time.Duration)
	QueueToastSpec(t ui.Toast)
	CloseToastID(id string)
	CreationModeEnabled() bool
	CreationVirtualProjectID() string
	OpenCreationSession(forceNew bool)
}
