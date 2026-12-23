package chat

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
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

// RoomMemberLineOpts place the line naming a session's room above its chat.
type RoomMemberLineOpts struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	BlockID   string
	SessionID string
}

// RoomWakeRowOpts place the row of a room wake in a member's chat.
type RoomWakeRowOpts struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	Dark      bool
	SessionID string
	Key       string
	Detail    string
	Time      string
	// AtMs is when the wake came.
	AtMs  int64
	Plain bool
}

// ParseHiveCommand reads "/hive" and the goal typed after it. "/goal" written
// before or after it asks the hive to keep going until that goal is done.
func ParseHiveCommand(prompt string) (goal string, keepGoing, ok bool) {
	first, rest := cutSlashCommand(prompt)
	second, after := cutSlashCommand(rest)
	switch {
	case first == "hive" && second == "goal", first == "goal" && second == "hive":
		return after, true, true
	case first == "hive":
		return rest, false, true
	}
	return "", false, false
}

// cutSlashCommand splits a leading "/name" from what follows it.
func cutSlashCommand(prompt string) (name, rest string) {
	t, ok := strings.CutPrefix(strings.TrimSpace(prompt), "/")
	if !ok {
		return "", ""
	}
	end := strings.IndexAny(t, " \t\r\n")
	if end < 0 {
		end = len(t)
	}
	return strings.ToLower(t[:end]), strings.TrimSpace(t[end:])
}

// RoomPaneOpts places a room in a chat block.
type RoomPaneOpts struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	Block   *kit.UIBlock
	PaneW   float32
}

// BotRoomCardOpts place a room a bot opened in the bot's chat.
type BotRoomCardOpts struct {
	Theme    *ui.Theme
	Palette  kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	RoomKey  string
	Title    string // what the bot called it, while the room is not known here
	FontSize float32
	Fade     bool // the bot has just opened it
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

// ChatHostOfflineStripOpts configures the remote host offline status strip.
type ChatHostOfflineStripOpts struct {
	Palette       kit.Palette
	Tx            locales.Messages
	CardBorder    ui.Color
	TextSecondary ui.Color
	BlockID       string
	ServerID      string // the computer the chat lives on
	FilesServerID string // the one with its files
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

// OrchestratorPort bridges chat to the sibling internal/ui/orchestrator package.
type OrchestratorPort interface {
	RenderOrchestratorTopStrip(c *ui.Context, opts OrchestratorTopStripOpts)
	ParseOrchestratorCommand(prompt string) (action, plannerSlot, executorSlot string, ok bool)
	HandleOrchestratorCommand(blockID, sessionID, action, plannerSlot, executorSlot, orchID string)
	ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string)
	EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string
	MaybeAutoOpenOrchestratorSplit(sessionID string)
}

// BrowserTranslationPort bridges chat to the sibling internal/ui/browser and translation hooks.
type BrowserTranslationPort interface {
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool
	RecordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string)
	RecordFollowUpSendError(sv *SessionView, blockID, prompt string, steerNow bool, err error)
	SelectionTranslationTargetNode(blk *kit.UIBlock, pv *PaneView, sessionID string) string
}

// ExplorerPort bridges chat to the sibling internal/ui/explorer file/diff preview panes.
type ExplorerPort interface {
	OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget)
	SyncTurnDiffPreviewPanes(sessionID, diff string)
	SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool)
	InvalidatePreviewGitCacheForRepo(serverID, repoRoot string)
	RenderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView)
	PreviewSnapshot(blockID string) (PreviewSnapshotRef, bool)
}

// DevicesPort bridges chat to the sibling internal/ui/devices remote host and picker flows.
type DevicesPort interface {
	RenderChatHostOfflineStrip(c *ui.Context, opts ChatHostOfflineStripOpts) bool
	OpenRemoteFolderPicker(serverID string, onPick func(chosenSID, chosenPath string))
	JoinWithLink(raw string)
	AddRemoteProjectForBlock(serverID, remotePath, bindBlockID string)
	OpenRemoteProjectPicker(serverID, bindBlockID string)
	// DeviceSummary is one of the user's devices by the server ID requests
	// go to: its name, status, and hardware.
	DeviceSummary(tx locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool)
	// OpenDevicePage opens Settings › Devices › {device}.
	OpenDevicePage(serverID string)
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
