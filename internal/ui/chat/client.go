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
	// codexAttachTimeout bounds one codex.session.attach round trip. It stays
	// longer than the server's internal 15s hydrate budget so the server's
	// descriptive error can reach the UI before the client gives up.
	agentAttachTimeout = 20 * time.Second
	// remoteAgentAttachTimeout gives high-latency P2P/relay links enough room
	// for server hydration plus transfer of a bounded 450 KiB hydrate payload.
	remoteAgentAttachTimeout = 30 * time.Second
	// remoteAgentDetachGrace keeps recently-viewed remote sessions subscribed
	// briefly after switching away so flipping back and forth is instant with
	// zero detach/re-attach round trips or missed live events.
	remoteAgentDetachGrace = 5 * time.Second
	// remoteAgentSwitchDebounce delays uncached remote hydrations briefly only
	// when another attach on the same host is already in flight, avoiding piles
	// of 450 KiB payloads while rapidly clicking or arrow-keying through sessions.
	remoteAgentSwitchDebounce = 120 * time.Millisecond
	// codexAttachMaxAttempts is the total number of hydration attempts
	// (initial try plus automatic retries) before asking the user to retry.
	AgentAttachMaxAttempts = 3
	agentAttachRetryDelay  = 900 * time.Millisecond
)

func agentAttachTimeoutForServer(ownerSID string) time.Duration {
	if pathfmt.NormalizeServerID(ownerSID) != gateway.LocalServerID {
		return remoteAgentAttachTimeout
	}
	return agentAttachTimeout
}

type AgentPendingReplace = agentchat.PendingReplace
type agentPaneDraft = agentchat.PaneDraft
type AgentRenderItem = agentchat.RenderItem
type AgentRenderDetailMeta = agentchat.RenderDetailMeta
type AgentTurnOmittedState = agentchat.TurnOmittedState
type agentPendingItemApproval = agentchat.PendingItemApproval

type SessionView struct {
	agentchat.SessionCore
	ToolScrolls      map[string]*ui.ScrollState
	TimelineGroups   map[string]*AgentTimelineGroupState
	SwarmBoard       *agentSwarmBoardView
	streamedReply    streamedReply
	historyRetention sessionHistoryRetention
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
	Draft                    string
	DevicePlacement          kit.DevicePlacementState
	Scroll                   ui.ScrollState
	ComposerH                float32
	ScrollAnchor             paneScrollAnchorState
	Creating                 paneCreatingSessionState
	PickerUI                 PaneModelPickerState
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
	ComposerSelProject       string
	ComposerSelApplied       prefs.ComposerProjectSelection
	TargetProjectID          string
	ProjectPickerVal         string
	Cosmos                   cosmos.DirectorState
	EmptyFluid               kit.PixelFluidState
	CompFocus                paneComposerFocusState
	TransUI                  translationui.PaneState
	PendingOrchestrationID   string
	LastSendAt               time.Time
	turnMinimapY             []float32
	turnMinimapLabels        []string
	lastRenderedEffort       string
	prevRenderedEffort       string
	lastRenderedEffortSess   string
	lastRenderedEffortLoc    string
	effortChangedAt          time.Time
	EffortSlider             AgentEffortSliderState
	Attachments              []string
	Media                    []agentproto.MediaInput
	TriggerUI                paneTriggerSearchState
	SelectedSkills           []agentproto.SkillInput
	Mentions                 []agentproto.MentionInput
	SkillCard                AgentSkillCardState
	ReqDeck                  PaneReqDeckInputState
	WtPicker                 paneWorktreePickerState
	MdLayout                 paneMarkdownLayoutCache
	Citations                paneCitationState
	ItemReveal               paneItemRevealState
	ComposerChips            paneComposerChipState
	ComposerTyping           paneComposerTypingState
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
	Kind              string // "session", "draft", "file"
	SessionID         string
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
	experimentalSyncSeq  uint64
	archivePolicySyncSeq uint64
	Profiles             []agentproto.ExecutionProfile
	PrefetchActive       map[string]bool
	ComposerDrafts       composerDraftsState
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
			CodeLinkStatCache:       make(map[string]bool),
			RemoteCodeLinkStatCache: make(map[string]*AgentRemoteStatEntry),
			GitBranchCache:          make(map[string]*AgentGitBranchEntry),
			GitSummaryCache:         make(map[string]*agentGitSummaryEntry),
			SkillsByProject:         make(map[string][]agentproto.SkillMeta),
			SkillsLoading:           make(map[string]bool),
			SkillsCacheGen:          make(map[string]uint64),
			runtimeModeLimits:       make(map[string]*agentRuntimeModeLimitEntry),
		},
		BinExtB: gateway.NewExtCLIBinState(),
		BinCodex: agentCodexBinUIState{
			RestartContinueSent: make(map[string]int64),
		},
	}
}
