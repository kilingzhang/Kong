package approvals

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Controller owns pending approval, user-input, dynamic-tool, and MCP elicitation UI.
type Controller struct {
	host Host
}

// New constructs an approvals Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// Host supplies application services and layout/session state needed by approval cards
// without importing root or sibling internal/ui packages.
type Host interface {
	Messages(c *ui.Context) locales.Messages
	Viewport() kit.ViewportProfile
	Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	MotionDisabled(c *ui.Context) bool
	OverdriveMotion(c *ui.Context) bool
	HD2DEnergyScale(c *ui.Context) float32
	Progress(el ui.Element, key string, open bool, c *ui.Context) float32
	MonoFontFamily() string
	ScaledDocFont(base float32) float32
	ScaledCardMonoFont(base float32) float32
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, minPx float32) float32
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	TouchHapticSuccess(c *ui.Context)

	FolderIcon() kit.IconRef
	ShieldReadIcon() kit.IconRef
	SquarePenIcon() kit.IconRef
	ToolFileIcon(path string) kit.IconRef

	DeckState(blockID string, create bool) *DeckState
	IsBlockFocused(blockID string) bool
	RequestInFlight(requestID string) bool
	HasBlockingPopover(blockID string) bool
	HasComposerDraftOrTrigger(blockID string) bool
	PaneProjectRoot(blockID string) string
	ResolvePendingRequestFallback(sessionID string, req agentproto.PendingRequest) agentproto.PendingRequest
	RespondRequest(sessionID, requestID string, decision agentproto.RequestDecision)
	RecordAnsweredUserInput(sessionID string, req agentproto.PendingRequest, answers map[string][]string, now time.Time)
	OpenSubagentPane(subagentSessionID, sourceBlockID string)
	OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget)
	ActionBlockedToast(action, detail string)
	OpenExternalURL(rawURL string)
	TrySideChatFromOther(tx locales.Messages, blockID, raw string, onDone func()) bool
	FocusComposer(c *ui.Context, blockID string)
}

// DeckRenderArgs holds the pane and session inputs for rendering approval or user-input decks.
type DeckRenderArgs struct {
	Theme           *ui.Theme
	Palette         kit.Palette
	Tones           kit.AgentTones
	Tx              locales.Messages
	BlockID         string
	SessionID       string
	PendingRequests []agentproto.PendingRequest
	Draft           DraftState
	DisableMotion   bool
}

// AnsweredUserInput captures a resolved AskUserQuestion submission for timeline cards.
type AnsweredUserInput struct {
	Questions []agentproto.PendingQuestion
	Answers   map[string][]string
	At        time.Time
	TurnID    string
	ItemID    string
}
