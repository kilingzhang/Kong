package approvals

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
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
	BlockID string
	Source  string
	Style   AgentMarkdownStyle
	// Tone is the color of the text, unset for the one its style has.
	Tone     s.Color
	MaxLines int
}

type agentMarkdownRenderer interface {
	RenderAgentMarkdown(opts AgentMarkdownOpts) ui.Element
}

// BilingualRailBlockOpts configures rendering a Chinese translation Markdown block
// prefixed with the Phrase Translate vertical accent rail inside approval/input cards.
type BilingualRailBlockOpts struct {
	Palette    kit.Palette
	Secondary  s.Color
	Tertiary   s.Color
	BlockID    string
	Key        string
	ZhMarkdown string
	Style      AgentMarkdownStyle
}

type requestTranslationProvider interface {
	TranslationPrefsForSession(sessionID string) (enabled bool, readingMode string)
	RequestPendingRequestTranslation(sessionID string, req agentproto.PendingRequest, force bool)
	RequestAnsweredInputTranslation(sessionID, requestID string, rec AnsweredUserInput, force bool)
	RenderBilingualRailBlock(opts BilingualRailBlockOpts)
}

// New constructs an approvals Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// renderAgentMarkdown renders agent-authored prose through the shared chat
// Markdown pipeline when the host provides it. Test hosts without the optional
// capability get plain text from what calls this.
func (ctrl *Controller) renderAgentMarkdown(opts AgentMarkdownOpts) (ui.Element, bool) {
	renderer, ok := ctrl.host.(agentMarkdownRenderer)
	if !ok || strings.TrimSpace(opts.Source) == "" {
		return ui.Element{}, false
	}
	return renderer.RenderAgentMarkdown(opts), true
}

// Host supplies application services and layout/session state needed by approval cards
// without importing root or sibling internal/ui packages.
type Host interface {
	Viewport() kit.ViewportProfile
	Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	MonoFontFamily() string
	ScaledDocFont(base float32) float32
	ScaledCardMonoFont(base float32) float32

	// DeckState is what the pane of blockID keeps of its requests.
	DeckState(blockID string) *DeckState
	IsBlockFocused(blockID string) bool
	RequestInFlight(requestID string) bool
	HasBlockingPopover(blockID string) bool
	HasComposerDraftOrTrigger(blockID string) bool
	// ComposerFocused is whether the message box has the keyboard.
	ComposerFocused(blockID string) bool
	PaneProjectRoot(blockID string) string
	ResolvePendingRequestFallback(sessionID string, req agentproto.PendingRequest) agentproto.PendingRequest
	RespondRequest(sessionID, requestID string, decision agentproto.RequestDecision)
	RecordAnsweredUserInput(sessionID string, req agentproto.PendingRequest, answers map[string][]string, now time.Time)
	OpenSubagentPane(subagentSessionID, sourceBlockID string)
	OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget)
	ActionBlockedToast(action, detail string)
	OpenInternalBrowserURL(blockID, sessionID, rawURL string)
	TrySideChatFromOther(tx locales.Messages, blockID, raw string, onDone func()) bool
	FocusComposer(blockID string)
}

// DeckRenderArgs holds the pane and session inputs for rendering approval or user-input decks.
type DeckRenderArgs struct {
	Palette         kit.Palette
	Tones           kit.AgentTones
	Tx              locales.Messages
	BlockID         string
	SessionID       func() string
	PendingRequests func() []agentproto.PendingRequest
	Draft           func() DraftState
}

// AnsweredUserInput captures a resolved AskUserQuestion submission for timeline cards.
type AnsweredUserInput = agentchat.AnsweredUserInput
