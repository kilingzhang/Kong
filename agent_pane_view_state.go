package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/kongrpc"
	"kong/locales"
	"time"
)

type paneScrollAnchorState struct {
	lastMaxY                 float32
	lastViewportH            float32
	lastSessionID            string
	lastContentSeq           uint64
	lastDisclosureSeq        uint64
	prependAnchor            bool
	prependAnchorY           float32
	prependAnchorMaxY        float32
	holdScrollFrames         int
	disclosureAnimating      bool
	disclosureAnchorKey      string
	disclosureAnchorTargetY  float32
	disclosureAnchorCurrentY float32
	disclosureAnchorObserved bool
	disclosureAnchorFrames   int
	lastRenderedScrollY      float32
	scrollMoving             bool
	streamRevealFrames       uint8
}

type paneCreatingSessionState struct {
	creatingSession     bool
	creatingProjectID   string
	creatingModel       string
	creatingEffort      string
	creatingSandbox     string
	creatingOptItem     *agentRenderItem
	creatingSessionView *agentSessionView
	pendingChipLabel    string
	pendingChipError    bool
	streamingActive     bool
	pinnedBottom        bool
}

type paneTranslationState struct {
	transBusy           bool
	transReqSeq         uint64
	transErr            string
	transFailedDraft    string
	transFailedSteer    bool
	transScopeMenuOpen  bool
	transExprExpanded   map[string]bool
	transSelectionPopup *agentTranslationSelectionPopup
}

type paneComposerFocusState struct {
	composerHandle     ui.Handle
	composerFocusBind  bool
	composerFocused    bool
	composerExpanded   bool
	touchFocusTracked  bool
	touchFocusAnchorY  float32
	composerPtrOver    bool
	composerPtrX       float32
	composerPtrY       float32
	composerPtrMovedAt time.Time
	composerPtrSettled bool
}

type paneModelPickerState struct {
	modelPickerOpen           bool
	modelPickerOpenedAt       time.Time
	modelPickerQuery          string
	modelPickerFavOnly        bool
	modelPickerScope          string
	modelPickerStageChangedAt time.Time
	modelPickerExpanded       bool
	modelListOpen             bool
	fastMode                  bool
	fastModeInited            bool
	engineOverride            string
	modelOverride             string
	effortOverride            string
	sandboxOverride           string
	contextWindowOverride     string
}

type paneTriggerSearchState struct {
	micDenied            bool
	micDeniedMsg         string
	composerTriggerKind  string // "", "@", "$", "/"
	composerTriggerStart int
	composerTriggerEnd   int
	composerTriggerQuery string
	composerTriggerIdx   int
	composerTriggerShown string
	fileHits             []agentproto.FuzzyFileHit
	fileSearchLoading    bool
	fileSearchSeq        uint64
	pendingTextReplace   *agentPendingReplace
	composerSelStart     int
	composerSelEnd       int
	composerSelTracked   bool
}

type paneReqDeckInputState struct {
	reqQuestionIdx      int
	reqActiveID         string
	reqScopeSession     bool
	reqDraftAnswers     map[string][]string
	reqOtherSelected    map[string]bool
	reqOtherText        map[string]string
	reqMultiSelect      map[string]bool
	reqSubmitting       bool
	contextPopoverOpen  bool
	creationPopoverOpen bool
	reviewPopoverOpen   bool
	reviewError         string
	reviewOpenedAt      time.Time
	reviewTargetKind    string
	reviewBranch        string
	reviewCommitSHA     string
	reviewInstructions  string
}

type paneWorkspaceBranchState struct {
	workspacePopoverOpen     bool
	workspacePopoverOpenedAt time.Time
	workspacePopoverView     string // "", "env", "open_in", "script_form", "branches", "git_menu", "git_action"
	wsEnvQuery               string
	wsBranchQuery            string
	wsBranches               []kongrpc.FSGitBranchItem
	wsBranchesLoading        bool
	wsBranchesErr            string
	wsBranchesRoot           string
	wsCheckoutBusy           bool
	wsBranchHold             string
	wsBranchHoldUntil        time.Time
	wsScriptEditID           string
	wsScriptName             string
	wsScriptCmd              string
	wsScriptErr              string
	wsScriptBusy             bool
}

type paneWorkspaceCommitState struct {
	wsGitActionMode    string // "commit_push", "commit", "create_pr"
	wsGitMsg           string
	wsGitMsgDirty      bool
	wsGitMsgGenLoading bool
	wsGitMsgGenKey     string
	wsGitStageAll      bool
	wsPRTitle          string
	wsPRBase           string
	wsPRDraft          bool
	wsGitBusy          bool
	wsGitErr           string
}

type paneDetailsMenuAState struct {
	tdOpenMenu           string // "", "env", "open_in", "scripts", "branch", "git_actions", "visibility"
	tdEnvMenuOpen        bool
	tdOpenInMenuOpen     bool
	tdScriptsMenuOpen    bool
	tdBranchMenuOpen     bool
	tdGitActionsMenuOpen bool
	tdVisibilityMenuOpen bool
}

type paneDetailsMenuBState struct {
	tdStartFromRemote           bool
	tdScriptModalOpen           bool
	tdScriptIcon                string
	tdScriptDeleteConfirm       bool
	tdScriptRunOnWorktreeCreate bool
	tdScriptAsync               bool
	tdPrevAgentsExpanded        bool
}

type paneWorktreePickerState struct {
	wtMode             string
	wtBaseBranch       string
	wtStartFromRemote  *bool
	wtExistingPath     string
	wtExistingBranch   string
	wtSelectedRepos    []string
	wtReposQuery       string
	wtActiveRepoPath   string
	wtModeMenuOpen     bool
	wtBaseMenuOpen     bool
	wtReposMenuOpen    bool
	wtCompactNarrow    bool
	wtSetupDetailsOpen bool
}

type paneDetailsLayoutState struct {
	tdCommitDialogOpen      bool
	tdCommitEditFiles       bool
	tdCommitExcluded        map[string]bool
	tdCardScroll            ui.ScrollState
	tdCommitFilesScroll     ui.ScrollState
	tdBranchScroll          ui.ScrollState
	chatPaneBounds          ui.Rect
	tdCardCoreKey           string
	tdCardCoreFullH         float32
	tdCardCoreCompactH      float32
	tdLineageSessionID      string
	tdActiveVisibleCount    int
	tdPrevVisibleCount      int
	tdSideChatsVisibleCount int
	tdActiveScroll          ui.ScrollState
	tdPrevScroll            ui.ScrollState
	tdSideChatsScroll       ui.ScrollState
	tdWorkflowExpanded      map[string]bool
	tdWorkflowPhaseOpen     map[string]bool
}

type paneMarkdownLayoutCache struct {
	mdOptsLight           *markdown.Options
	mdOptsDark            *markdown.Options
	traceMdOptsLight      *markdown.Options
	traceMdOptsDark       *markdown.Options
	cardMdOptsLight       *markdown.Options
	cardMdOptsDark        *markdown.Options
	bilingualMdOpts       [2]*markdown.Options
	bilingualTraceMdOpts  [2]*markdown.Options
	mdOptsKeyLight        agentMdOptsKey
	mdOptsKeyDark         agentMdOptsKey
	traceMdOptsKeyLight   agentMdOptsKey
	traceMdOptsKeyDark    agentMdOptsKey
	cardMdOptsKeyLight    agentMdOptsKey
	cardMdOptsKeyDark     agentMdOptsKey
	bilingualMdKeys       [2]agentMdOptsKey
	bilingualTraceMdKeys  [2]agentMdOptsKey
	mdFrameServices       ui.Services
	mdFrameTx             locales.Messages
	codeLinkCacheRoot     string
	codeLinkCacheRemoteFS bool
	codeLinkCacheServerID string
	codeLinkCache         map[string]agentCodeLinkCacheEntry
	itemBounds            map[string]ui.Rect
	chatViewportBounds    ui.Rect
	chatColHandle         ui.Handle
	chatColID             uint64
	hasChatSelection      bool
	chatSelectionText     string
	turnHeights           map[string]float32
	turnHeightSegCounts   map[string]int
	turnHeightsW          float32
	turnHeightsFontSize   float32
	turnHeightsLineHeight float32
	turnHeightsDiscSeq    uint64
	turnHeightsToggleSig  int
	turnHeightsTouch      bool
	seenTurnKeys          map[string]int
	seenTraceKeys         map[string]int
	seenAnswered          map[string]bool
}

type paneCitationState struct {
	citationMessageIDs        map[uint64]string
	citationMessageElementIDs map[string][]uint64
	citationSelection         *agentCitationSelection
	citationPendingReveal     *citation.Citation
	citationPendingRevealAlt  *citation.Citation
	citationHighlight         citation.Citation
	citationHighlightAlt      *citation.Citation
	citationHighlightUntil    time.Time
	citationComment           *agentCitationCommentState
	citationCommentHandle     ui.Handle
	composerCitationRects     []ui.Rect
	draftRestoredKey          string
	lastSyncedDraft           agentchat.DraftSnapshot
}
