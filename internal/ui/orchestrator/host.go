package orchestrator

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// OrchestratorSplitPct is the golden-ratio split width for the Orchestrator companion pane.
	OrchestratorSplitPct float32 = 61.8
	// DefaultStepLimit caps Orchestrator execution steps displayed in status hints.
	DefaultStepLimit = 30
)

// Controller owns the Orchestrator split pane UI.
type Controller struct {
	host Host
}

// New constructs an orchestrator Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// Host supplies session actions, Markdown rendering, and split-pane navigation
// without importing root or sibling internal/ui packages.
type Host interface {
	Messages() locales.Messages
	PlanRunIcon() kit.IconRef
	SlotProfileDetail(tx locales.Messages, slotID string) (modelLabel, effortLabel string)
	ExecutionProfiles() []agentproto.ExecutionProfile
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element

	EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string
	TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot string)
	TriggerOrchestratorDisable(sessionID string)
	TriggerOrchestratorForceReview(sessionID string)
	SessionOrchestratorEnabled(sessionID string) bool
	SetDraftPendingOrchestration(blockID, orchID string)
	OpenOrchestrationPicker(blockID string)
}

// AgentMarkdownOpts selects transcript Markdown rendering for agent-generated
// content in Orchestrator surfaces.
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

// PaneUIState stores per-session scroll, dismiss, and tab selection for the Orchestrator pane.
type PaneUIState struct {
	Scroll    ui.ScrollState
	Dismissed bool
	ActiveTab int // 0 = Active Plan, 1 = Handoff Log
}

// TopStripArgs holds inputs for rendering the top Orchestrator status strip inside a chat pane.
type TopStripArgs struct {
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

// PaneBlockArgs holds inputs for rendering the dedicated Orchestrator companion split pane.
type PaneBlockArgs struct {
	Palette          kit.Palette
	BlockID          string
	OwnerSessionID   string
	SessionID        string
	ViewStatus       string
	SessStatus       string
	HasItemsOrEvents bool
	MessageCount     int
	SoftGateNotice   string
	SchedulerEvents  []agentproto.SchedulerEventMeta
	Orc              *agentproto.OrchestratorState
	State            *PaneUIState
	RenderPlan       func()
}
