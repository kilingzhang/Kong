package companion

import (
	"time"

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

// SubagentAvatarOpts configures the circular provider avatar and status dot.
type SubagentAvatarOpts struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Model   string
	Engine  string
	Status  string
	Size    float32
	ShowDot bool
}

// HeaderArgs configures sidechat and subagent pane headers.
type HeaderArgs struct {
	Palette          kit.Palette
	Tones            kit.AgentTones
	Tx               locales.Messages
	BlockID          string
	Session          agentproto.Session
	LeafW            float32
	HeaderActionTone ui.Color
	ShowUnzoom       bool
	ShowClose        bool
}

// CompanionTabStripArgs configures the companion pane multi-tab header strip.
type CompanionTabStripArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	Session agentproto.Session
}

// SubagentRowArgs configures rendering an individual subagent timeline row.
type SubagentRowArgs struct {
	Theme    *ui.Theme
	Palette  kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	BlockID  string
	Item     *RenderItem
	Indented bool
}

// SubagentGroupArgs configures rendering a collapsible group of subagent timeline rows.
type SubagentGroupArgs struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	SessionID   string
	SessionView any
	TraceKey    string
	GroupKey    string
	Items       []*RenderItem
	ForceOpen   bool
}

// WorkflowOpeningBlockArgs configures the structured workflow plan card in timeline headers or items.
type WorkflowOpeningBlockArgs struct {
	Theme      *ui.Theme
	Palette    kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	BlockID    string
	Session    agentproto.Session
	ScriptKey  string
	ScriptText string
	PaneW      float32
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
	Item          *RenderItem
	OnOpenSession func(sessionID string)
}
