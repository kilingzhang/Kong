package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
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
	PaneW   func() float32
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
	SessionID string
	Key       string
	Detail    string
	// Time is what the row says of when it came, AtMs when that was.
	Time  func() string
	AtMs  func() int64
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
	PaneW   func() float32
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

// ChatHostOfflineStripOpts configures the remote host offline status strip.
type ChatHostOfflineStripOpts struct {
	Palette       kit.Palette
	Tx            locales.Messages
	CardBorder    s.Color
	TextSecondary s.Color
	BlockID       string
	// ServerID is the computer the chat lives on, and FilesServerID the one
	// with its files.
	ServerID, FilesServerID func() string
	// FilesWait says that a message waits for the one with the files.
	FilesWait func() bool
	// Width is the room the strip has.
	Width func() float32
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
	// ChatPaneRoom tells how much room the pane of a chat has.
	ChatPaneRoom(blockID string, room ui.Size)
	TDBlockingOrMenuOpen(blockID string) bool
	TDPopoverOpen(blockID string) bool
	ResetTDTransientState(blockID string)
	ResolveTDChatLane(blk *kit.UIBlock, paneW, sidePad, colMaxW float32) kit.ChatCanvasLane
	RenderTDResidentOverlay(opts TDResidentOverlayOpts)
}

// BrowserTranslationPort bridges chat to the sibling internal/ui/browser and translation hooks.
type BrowserTranslationPort interface {
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool
	// WebLinkWorksOutside reports whether an address named on serverID opens in
	// this computer's browser.
	WebLinkWorksOutside(serverID, rawURL string) bool
	RecordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string)
	SelectionTranslationTargetNode(blk *kit.UIBlock, pv *PaneView, sessionID string) string
}

// ExplorerPort bridges chat to the sibling internal/ui/explorer file/diff preview panes.
type ExplorerPort interface {
	OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget)
	SyncTurnDiffPreviewPanes(sessionID, diff string)
	SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool)
	InvalidatePreviewGitCacheForRepo(serverID, repoRoot string)
	RenderMermaidBlock(p kit.Palette, b *markdown.CodeBlockView)
	PreviewSnapshot(blockID string) (PreviewSnapshotRef, bool)
}

// DevicesPort bridges chat to the sibling internal/ui/devices remote host and picker flows.
type DevicesPort interface {
	// RenderChatHostOfflineStrip says that a computer the chat needs is offline,
	// and returns whether it does.
	RenderChatHostOfflineStrip(opts ChatHostOfflineStripOpts) (told func() bool)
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
