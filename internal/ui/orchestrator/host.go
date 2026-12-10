package orchestrator

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// OrchestratorSplitPct is the golden-ratio split width for the Orchestrator companion pane.
	OrchestratorSplitPct float32 = 61.8
	// SwarmBoardGoldenSplitPct is the golden-ratio split width for the Swarm Board companion pane.
	SwarmBoardGoldenSplitPct float32 = 61.8
	// DefaultStepLimit caps Orchestrator execution steps displayed in status hints.
	DefaultStepLimit = 30
)

// Controller owns the Orchestrator split pane and Swarm Board UI.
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
	LoadScreenshotImage(path string) ui.ImageSource
	RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element

	EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string
	TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot string)
	TriggerOrchestratorDisable(sessionID string)
	TriggerOrchestratorForceReview(sessionID string)
	SessionOrchestratorEnabled(sessionID string) bool
	SetDraftPendingOrchestration(blockID, orchID string)
	OpenOrchestrationPicker(blockID string)

	EnsureSwarmBoardSplitOpen(chatBlockID, sessionID string) string
	TriggerSwarmSetMode(sessionID, mode string)
	TriggerSwarmStop(sessionID string)
	TriggerSwarmPost(sessionID, text string, onDone func(error))
	TriggerSwarmMemberKill(sessionID, name string)
	TriggerSwarmMemberModel(sessionID, name, profileID string)
	SwarmBoardJumpToSeq(sessionID string, seq int64)
	RequestSwarmBoardDeltaOnce(sessionID, swarmID string, afterSeq int64)
	StartSwarm(blockID, sessionID, goal, mode string)
}

// AgentMarkdownOpts selects transcript Markdown rendering for agent-generated
// content in Orchestrator and Swarm surfaces.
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

// SwarmScreenshotEntry describes a single screenshot extracted from Swarm board messages.
type SwarmScreenshotEntry struct {
	Seq     int64
	Path    string
	Caption string
}

// SwarmBoardView tracks incrementally merged cursor-paged Swarm board state for one session.
type SwarmBoardView = agentchat.SwarmBoardView

// SwarmBoardUIState stores UI scroll, slider, selection, and handle state for a Swarm Board pane.
type SwarmBoardUIState struct {
	Scroll              ui.ScrollState
	PinnedBottom        bool
	Inited              bool
	LastContentSeq      uint64
	LastMaxY            float32
	LastRenderedScrollY float32
	ModeSeg             int
	JumpSeqInput        string
	HighlightSeq        int64
	PendingJumpSeq      int64
	PostDraft           string
	SliderVal           float64
	SliderPos           float32
	SliderDragging      bool
	DismissedSwarmID    string
	ModelPickerMember   string
	ContentHandle       ui.Handle
	SliderHandle        ui.Handle
	SeqHandles          map[int64]ui.Handle
}

// NewSwarmBoardUIState constructs an initialized SwarmBoardUIState pinned to bottom.
func NewSwarmBoardUIState() *SwarmBoardUIState {
	return &SwarmBoardUIState{
		PinnedBottom: true,
		Inited:       true,
		SliderVal:    0.5,
		SliderPos:    0.5,
		SeqHandles:   make(map[int64]ui.Handle),
	}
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

// SwarmBoardBlockArgs holds inputs for rendering the Swarm Board companion split pane.
type SwarmBoardBlockArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	SessionID     string
	ContentSeq    uint64
	FadeContent   bool
	DisableMotion bool
	MotionMode    kit.MotionMode
	Board         *SwarmBoardView
	State         *SwarmBoardUIState
}
