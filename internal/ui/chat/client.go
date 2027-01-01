package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/cosmos"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"time"

	"github.com/egoist/mygo/ui"
)

const agentMaxClientOutputBytes = 64 * 1024

const (
	// remoteAgentSwitchDebounce delays uncached remote hydrations briefly only
	// when another attach on the same host is already in flight, avoiding piles
	// of whole-session replies while rapidly clicking or arrow-keying through
	// sessions.
	remoteAgentSwitchDebounce = 120 * time.Millisecond
)

type AgentPendingReplace = agentchat.PendingReplace
type agentPaneDraft = agentchat.PaneDraft
type AgentRenderItem = agentchat.RenderItem
type AgentRenderDetailMeta = agentchat.RenderDetailMeta
type agentPendingItemApproval = agentchat.PendingItemApproval

type SessionView struct {
	agentchat.SessionCore
	SendFailure   *SendFailure
	filesOffSetUp fileAccessSetUp // Set Up of filesOff
	// ToolCards are the cards of the steps, each under its key in its pane.
	ToolCards        map[string]*toolcards.CardState
	TimelineGroups   map[string]*AgentTimelineGroupState
	streamedReply    streamedReply
	historyRetention sessionHistoryRetention
	wholeStepWaits   map[string][]func(*AgentRenderItem) // see withWholeStep
}

func (sv *SessionView) core() *agentchat.SessionCore {
	if sv == nil {
		return nil
	}
	return &sv.SessionCore
}

type AgentRemoteStatEntry = agentchat.RemoteStatEntry

type agentRuntimeModeLimitEntry struct {
	supported []string
	limits    []agentproto.RuntimeModeLimit
	fetchedAt time.Time
	inFlight  bool
}

type PaneView struct {
	// FullChatOf is the group whose chat this pane shows as its own
	// transcript, because the person stepped out of the group to read it.
	FullChatOf string
	// Shown is the chat the pane shows.
	Shown string
	paneAbout
	Draft string
	// botBusy says that the bot of this chat is at work, and botBusyAt when it
	// last was.
	botBusy         bool
	botBusyAt       time.Time
	botWhys         map[string]*botWhy
	DevicePlacement kit.DevicePlacementState
	Scroll          ui.ScrollState
	// Column is how wide the messages stand, zero before they are laid out.
	Column    ui.Signal[float32]
	ComposerH float32
	// Reading is where the reader is in the messages.
	Reading                  paneReading
	Creating                 paneCreatingSessionState
	PickerUI                 PaneModelPickerState
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
	ComposerSelProject       string
	ComposerSelDevice        string
	// composerSelCarried is set while the picked device runs its agent for
	// the project for the first time and the user has chosen nothing for it.
	composerSelCarried bool
	ComposerSelApplied prefs.ComposerProjectSelection
	TargetProjectID    string
	Cosmos             cosmos.DirectorState
	EmptyFluid         kit.PixelFluidState
	CompFocus          paneComposerFocusState
	TransUI            translationui.PaneState
	Flow               FlowDraft
	flowMenu           flowMenuState
	flowAsked          string // the run whose question the next message answers
	LastSendAt         time.Time
	queue              queueFold
	EffortSlider       AgentEffortSliderState
	Attachments        []string
	Media              []agentproto.MediaInput
	TriggerUI          paneTriggerSearchState
	SelectedSkills     []agentproto.SkillInput
	Mentions           []agentproto.MentionInput
	SkillCard          AgentSkillCardState
	ReqDeck            PaneReqDeckInputState
	WtPicker           paneWorktreePickerState
	Citations          paneCitationState
	// Reveal is the place in the chat that the pane is being led to.
	Reveal paneReveal
	paneParts
}

// paneParts are the elements of the messages on screen that are looked for.
type paneParts struct {
	// Places are the elements that show a message or a step, by its key and its ID.
	Places map[string][]ui.Element
	// Messages is the list of them while it is on screen.
	Messages ui.Element
	// quotable are the texts that can be quoted, each with the ID of its message.
	quotable map[ui.Element]string
	// stepRows are the lines of steps, each with those it stands for.
	stepRows map[ui.Element]func() []*AgentRenderItem
	// loadsUnder are the lines under which earlier steps come in, and stepLists
	// the lists of steps.
	loadsUnder map[ui.Element]bool
	stepLists  map[ui.Element]stepList
	// boxes are the parts of the messages that scroll on their own.
	boxes []*textBox
	// Hold is how the list of messages keeps its place.
	Hold paneHold
}

// boxScrollKey is where a session keeps the scroll of a box in this pane's
// timeline, such as a thought or a tool's output. A session has one scroll per
// box, which follows it from pane to pane. An overview card is drawn next to
// the session's pane, so it keeps its own: a window takes a scroll state on one
// control only.
func (pv *PaneView) boxScrollKey(key string) string {
	if pv == nil {
		return key
	}
	return pv.Reading.boxPrefix + key
}

type AgentGitBranchEntry struct {
	Branch      string
	IsRepo      bool
	CheckedAt   time.Time
	NextCheckAt time.Time
	FailCount   int
	loading     bool
}

type agentGitSummaryEntry struct {
	Summary     kongrpc.FSGitSummaryOutput
	CheckedAt   time.Time
	NextCheckAt time.Time
	FailCount   int
	loading     bool
	Err         string
	gen         uint64
}

type AgentThumbEntry = toolcards.ThumbEntry

type WorkspaceNavEntry struct {
	WindowID          string
	BlockID           string
	Kind              string // "session", "draft", "file", "tasks", "schedules", "workflows"
	SessionID         string
	BesideID          string // the chat a helper stands beside
	IssueID           string // the task the Tasks page shows, none for the list
	Flow              string // what the Workflow page shows, in that page's words
	ProjectID         string
	FilePath          string
	FileServerID      string
	FileProjectRoot   string
	TargetLine        int
	TargetEndLine     int
	TargetCol         int
	TurnDiffSessionID string
}

type FrontendState struct {
	Index agentproto.IndexSnapshot
	// indexLoaded reports that the local server's codex index has arrived
	// since the last connect. Until then the session list is empty, so
	// restart policies must not treat that emptiness as "no running turns".
	IndexLoaded          bool
	StatCaches           agentFrontendCaches
	ProviderStat         agentProviderStatusState
	Claude               agentproto.ClaudeStatus
	ClaudePrompts        claudeSessionPromptsState
	Sessions             map[string]*SessionView
	Panes                map[string]*PaneView
	CollapsedProjects    map[string]bool
	SidebarSearch        agentSidebarSearchState
	SearchQuery          string
	SidebarShelves       agentSidebarShelfState
	PaletteNav           agentPaletteNavState
	MediaModals          agentMediaOverlayState
	Attached             map[string]bool
	ReplayingEvents      int
	WtPrefsA             agentWorktreeDraftState
	WtPrefsB             agentWorktreeCleanupState
	ReqInFlight          map[string]bool
	approvalDecks        map[string]*agentDeckUIState
	PendingOps           map[string]agentPendingOp
	ActionNotices        map[string]AgentActionNotice
	StateDir             string
	ScheduledTasks       *agentchat.ScheduledTasksController
	Bots                 *agentchat.BotsController
	Rooms                *agentchat.RoomsController
	Issues               *agentchat.IssuesController
	LocalOptimistic      int
	CosmosSeedOverride   uint64
	BinCodex             agentCodexBinUIState
	AgyBinary            agentproto.ProviderBinaryState
	BinExtA              agentAgyBinUIState
	BinExtB              agentExtCLIBinUIState
	KongCLI              agentproto.KongCLICommandState
	KongCLILoaded        bool
	KongCLILoading       bool
	KongCLIReqBusy       bool
	KongCLIErrFallback   string
	dismissedSuggestions map[string]bool
	settingSyncs         agentSettingSyncs
	PrefetchActive       map[string]bool
	ComposerDrafts       composerDraftsState
}

// agentSettingSyncs counts the changes of settings that go to the servers, so
// that an answer to an earlier one is known as such.
type agentSettingSyncs struct {
	experimental, archivePolicy uint64
}

func NewFrontendState() FrontendState {
	return FrontendState{
		Sessions:             make(map[string]*SessionView),
		Panes:                make(map[string]*PaneView),
		CollapsedProjects:    make(map[string]bool),
		Attached:             make(map[string]bool),
		ReqInFlight:          make(map[string]bool),
		PendingOps:           make(map[string]agentPendingOp),
		ActionNotices:        make(map[string]AgentActionNotice),
		dismissedSuggestions: make(map[string]bool),
		PrefetchActive:       make(map[string]bool),
		SidebarSearch: agentSidebarSearchState{
			ProjectFilterIDs: make(map[string]bool),
			MachineFilterIDs: make(map[string]bool),
		},
		PaletteNav: agentPaletteNavState{
			NavIndex: -1,
		},
		StatCaches: agentFrontendCaches{
			CodeLinkStatCache:       make(map[string]pathfmt.PathKind),
			RemoteCodeLinkStatCache: make(map[string]*AgentRemoteStatEntry),
			GitBranchCache:          make(map[string]*AgentGitBranchEntry),
			GitSummaryCache:         make(map[string]*agentGitSummaryEntry),
			SkillsByProject:         make(map[string][]agentproto.SkillMeta),
			SkillsLoading:           make(map[string]bool),
			runtimeModeLimits:       make(map[string]*agentRuntimeModeLimitEntry),
		},
		BinExtB: gateway.NewExtCLIBinState(),
		BinCodex: agentCodexBinUIState{
			RestartContinueSent: make(map[string]int64),
		},
	}
}
