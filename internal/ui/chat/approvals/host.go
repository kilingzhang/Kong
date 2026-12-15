package approvals

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Controller owns pending approval, user-input, dynamic-tool, and MCP elicitation UI.
type Controller struct {
	host Host
}

// AgentMarkdownStyle selects the shared transcript typography used for
// agent-authored prose shown inside approval and user-input cards.
type AgentMarkdownStyle uint8

const (
	AgentMarkdownChatStyle AgentMarkdownStyle = iota
	AgentMarkdownPreviewStyle
	AgentMarkdownCardStyle
)

// AgentMarkdownOpts describes one agent-authored Markdown block rendered by
// the chat transcript pipeline through the optional host capability.
type AgentMarkdownOpts struct {
	BlockID      string
	Source       string
	Style        AgentMarkdownStyle
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	Streaming    bool
}

type agentMarkdownRenderer interface {
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element
}

// BilingualRailBlockOpts configures rendering a Chinese translation Markdown block
// prefixed with the Phrase Translate vertical accent rail inside approval/input cards.
type BilingualRailBlockOpts struct {
	Theme      *ui.Theme
	Palette    kit.Palette
	Secondary  ui.Color
	Tertiary   ui.Color
	CardBg     ui.Color
	CardBorder ui.Color
	BlockID    string
	Key        string
	ZhMarkdown string
	Streaming  bool
	Style      AgentMarkdownStyle
}

type requestTranslationProvider interface {
	TranslationPrefsForSession(sessionID string) (enabled bool, readingMode string)
	RequestPendingRequestTranslation(sessionID string, req agentproto.PendingRequest, force bool)
	RequestAnsweredInputTranslation(sessionID, requestID string, rec AnsweredUserInput, force bool)
	RenderBilingualRailBlock(c *ui.Context, opts BilingualRailBlockOpts)
}

// New constructs an approvals Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// renderAgentMarkdown renders agent-authored prose through the shared chat
// Markdown pipeline when the host provides it. Older and test hosts without
// the optional capability keep their plain-text fallback.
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
	// OpenBotReview opens Auto-review in Settings, at the rule with ruleID when it names one.
	OpenBotReview(ruleID string)
	OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget)
	ActionBlockedToast(action, detail string)
	OpenInternalBrowserURL(blockID, sessionID, rawURL string)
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
type AnsweredUserInput = agentchat.AnsweredUserInput
