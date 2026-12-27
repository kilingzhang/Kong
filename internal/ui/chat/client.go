package chat

import (
	"github.com/egoist/mygo/ui"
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
)

const agentMaxClientOutputBytes = 64 * 1024

const (
	// remoteAgentDetachGrace keeps recently-viewed remote sessions subscribed
	// briefly after switching away so flipping back and forth is instant with
	// zero detach/re-attach round trips or missed live events.
	remoteAgentDetachGrace = 5 * time.Second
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
	SendFailure      *SendFailure
	filesOffSetUp    fileAccessSetUp // Set Up in renderFilesOffNotice
	ToolScrolls      map[string]*ui.ScrollState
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

type AgentMdOptsKey struct {
	inited          bool
	Dark            bool
	uiFont          string
	monoFont        string
	fontSize        float32
	lineHeight      float32
	BlockID         string
	ServerID        string
	chatServerID    string
	ProjectRoot     string
	remoteFS        bool
	compactViewport bool
	userBubble      bool
	textColor       ui.Color
	mutedColor      ui.Color
	accentColor     ui.Color
	cardBg          ui.Color
	cardBorder      ui.Color
	cardSubHeader   ui.Color
	cardHeaderBg    ui.Color
	cardFooterBg    ui.Color
	cardSep         ui.Color
	cardBadgeBg     ui.Color
}

type AgentCodeLinkCacheEntry struct {
	Url string
	Ok  bool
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
	// Issue is the task a new chat is started for. It is sent along with the
	// first message.
	Issue *agentproto.IssueRef
	// ApartDraft says that the pane was opened for Issue, so that its text does
	// not mix with what is written for the next new chat of the project.
	ApartDraft               bool
	Draft                    string
	botBusyAt                time.Time // when a bot was last at work in this chat
	DevicePlacement          kit.DevicePlacementState
	Scroll                   ui.ScrollState
	ComposerH                float32
	ComposerCardBounds       ui.Rect
	ScrollAnchor             paneScrollAnchorState
	Creating                 paneCreatingSessionState
	PickerUI                 PaneModelPickerState
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
	ComposerSelProject       string
	ComposerSelDevice        string
	// composerSelCarried is set while the picked device runs its agent for
	// the project for the first time and the user has chosen nothing for it.
	composerSelCarried     bool
	ComposerSelApplied     prefs.ComposerProjectSelection
	TargetProjectID        string
	ProjectPickerVal       string
	Cosmos                 cosmos.DirectorState
	EmptyFluid             kit.PixelFluidState
	CompFocus              paneComposerFocusState
	TransUI                translationui.PaneState
	PendingOrchestrationID string
	Flow                   FlowDraft
	LastSendAt             time.Time
	turnMinimapY           []float32
	turnMinimapLabels      []string
	effortShown            paneEffortShown
	EffortSlider           AgentEffortSliderState
	Attachments            []string
	Media                  []agentproto.MediaInput
	TriggerUI              paneTriggerSearchState
	SelectedSkills         []agentproto.SkillInput
	Mentions               []agentproto.MentionInput
	SkillCard              AgentSkillCardState
	ReqDeck                PaneReqDeckInputState
	WtPicker               paneWorktreePickerState
	MdLayout               paneMarkdownLayoutCache
	Citations              paneCitationState
	ItemReveal             paneItemRevealState
	ComposerChips          paneComposerChipState
	ComposerTyping         paneComposerTypingState
}

// paneEffortShown is the effort the message box showed last, so that another one
// comes in with a motion, and only when it is the user's change.
type paneEffortShown struct {
	label, before string
	sess, locale  string
	at            time.Time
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
	return pv.ScrollAnchor.boxPrefix + key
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
	opSeq                uint64
	WtPrefsA             agentWorktreeDraftState
	WtPrefsB             agentWorktreeCleanupState
	ReqInFlight          map[string]bool
	queueDecks           map[string]*agentQueueDeckUIState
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
	Profiles             []agentproto.ExecutionProfile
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
