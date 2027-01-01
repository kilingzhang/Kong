package companion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SideChatOpTimeout bounds backend sidechat create RPCs.
const SideChatOpTimeout = 30 * time.Second

// SideChatDeleteConfirm stores modal confirmation state for deleting a sidechat session.
type SideChatDeleteConfirm struct {
	Open      bool
	SessionID string
	Title     string
}

// SideChatTurnReq carries inputs to create a fleeting sidechat and start its first turn.
type SideChatTurnReq struct {
	BlockID     string
	Prompt      string
	Model       string
	Effort      string
	SandboxMode string
	ServiceTier string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
}

// BlockRef is a lightweight value snapshot of a layout UIBlock.
type BlockRef struct {
	ID              string
	SessionID       string
	OwnerSessionID  string
	KindIsAgentChat bool
	Companion       bool
	IsDraftSideChat bool
	SideChatTabs    []string
}

// SessionStatusSnapshot summarizes runtime session status needed by companion headers and waiting banners.
type SessionStatusSnapshot struct {
	Status                  string
	ActiveTurnID            string
	SideChatCompletedTurnID string
	HasItems                bool
	QueuedTurnCount         int
	PendingRequests         []agentproto.PendingRequest
}

// RenderItem projects a timeline subagent or wake notification entry into companion rendering.
type RenderItem struct {
	ItemKey       string
	ID            string
	TurnID        string
	Source        string
	Text          string
	Query         string
	Output        string
	Cwd           string
	Status        string
	StartedAtMs   int64
	CompletedAtMs int64
	SentAtMs      int64
	DurationMs    int64
	Subagents     []agentproto.SubagentStateMeta
	SystemEvents  []agentproto.PendingSystemEvent
}

// HeaderArgs configures sidechat and subagent pane headers.
type HeaderArgs struct {
	Palette          kit.Palette
	Tones            kit.AgentTones
	Tx               locales.Messages
	BlockID          string
	Session          agentproto.Session
	LeafW            func() float32
	HeaderActionTone s.Color
	ShowUnzoom       func() bool
	ShowClose        bool
	// InList says whether a helper has a row in the user's list, and OnList
	// takes it in or out. Nil when that is not the user's to choose.
	InList bool
	OnList func()
}

// CompanionTabStripArgs configures the companion pane multi-tab header strip.
type CompanionTabStripArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	// SessionID is the chat of the tab that shows.
	SessionID string
}

// SubagentRowArgs configures rendering an individual subagent timeline row.
type SubagentRowArgs struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	Item        func() *RenderItem
	TwoColumn   bool
	GutterMode  uint8 // 0 = standard/inline, 1 = A3 20pt left gutter, 2 = drawer rail-mounted node (+10pt), 3 = align settled row with active siblings
	HoverStop   bool
	ShowRoleTag bool
	// MetaInline keeps the status and elapsed time next to the title instead of
	// pinning them to the far edge. Use it when the row stands alone, so the
	// eye does not have to cross the whole column to pair name and time.
	MetaInline bool
}

// SubagentGroupArgs configures rendering a collapsible group of subagent timeline rows.
type SubagentGroupArgs struct {
	Theme              *ui.Theme
	Palette            kit.Palette
	Tones              kit.AgentTones
	Tx                 locales.Messages
	BlockID            string
	SessionID          string
	SessionView        func() any
	TraceKey           string
	GroupKey           string
	Items              func() []*RenderItem
	ForceOpen          bool
	TwoColumn          bool
	GutterMode         uint8
	HoverStop          bool
	ShowRoleTag        bool
	RunningSummaryOnly bool
}

// WorkflowOpeningBlockArgs configures the structured workflow plan card in timeline headers or items.
type WorkflowOpeningBlockArgs struct {
	Theme      *ui.Theme
	Palette    kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	BlockID    string
	Session    func() agentproto.Session
	ScriptKey  string
	ScriptText func() string
	PaneW      func() float32
}

// WorkflowLineageRowArgs configures workflow tree rows inside the Thread Details drawer.
type WorkflowLineageRowArgs struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Surface kit.AgentSurfaceSpec
	Tx      locales.Messages
	BlockID string
	Session agentproto.Session
}

// NotificationRowArgs configures wake-notification rows in the timeline.
type NotificationRowArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	Item          func() *RenderItem
	OnOpenSession func(sessionID string)
}

// AgentMarkdownOpts selects transcript Markdown rendering for agent-generated
// content in companion rows, details, and tooltips.
type AgentMarkdownOpts struct {
	BlockID      string
	Source       func() string
	Tone         s.Color
	ToneOverride bool
	MaxLines     func() int
	Preview      bool
	// FontSize, when given, is that of a name, drawn in FontWeight.
	FontSize   func() float32
	FontWeight s.Weight
}
