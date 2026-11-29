package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/kongrpc"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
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

func (d *paneReqDeckInputState) approvalDraft() approvalsui.DraftState {
	if d == nil {
		return approvalsui.DraftState{}
	}
	return approvalsui.DraftState{
		QuestionIdx:   &d.reqQuestionIdx,
		ActiveID:      &d.reqActiveID,
		ScopeSession:  &d.reqScopeSession,
		DraftAnswers:  &d.reqDraftAnswers,
		OtherSelected: &d.reqOtherSelected,
		OtherText:     &d.reqOtherText,
		MultiSelect:   &d.reqMultiSelect,
		Submitting:    &d.reqSubmitting,
	}
}

type agentDeckUIState struct {
	deck             approvalsui.DeckState
	lastGroupBounds  ui.Rect
	dockedCardBounds ui.Rect
	burstAt          time.Time
}

func getAgentDeckUIState(a *app, blockID string, create bool) *agentDeckUIState {
	if a == nil {
		return nil
	}
	if a.agent.approvalDecks == nil {
		if !create {
			return nil
		}
		a.agent.approvalDecks = make(map[string]*agentDeckUIState)
	}
	st := a.agent.approvalDecks[blockID]
	if st == nil && create {
		if a.layout != nil {
			for existingID := range a.agent.approvalDecks {
				if a.layout.Blocks[existingID] == nil {
					delete(a.agent.approvalDecks, existingID)
				}
			}
		}
		st = &agentDeckUIState{}
		st.deck.Init(&st.lastGroupBounds, &st.dockedCardBounds, &st.burstAt)
		a.agent.approvalDecks[blockID] = st
	}
	return st
}

func markAnsweredInputItemSeen(seen map[string]bool, it *agentRenderItem) {
	if seen == nil || it == nil {
		return
	}
	if it.AnsweredInput != nil && it.AnsweredInput.ID != "" {
		seen[it.AnsweredInput.ID] = true
	}
	if trimmed := strings.TrimPrefix(it.ID, "answered-input:"); trimmed != "" && trimmed != it.ID {
		seen[trimmed] = true
	}
}

func agentRecordAnsweredUserInput(sv *agentSessionView, req agentproto.PendingRequest, answers map[string][]string, now time.Time) {
	if sv == nil {
		return
	}
	turnID := kit.FirstNonEmptyString(req.TurnID, sv.activeTurnID)
	qsCopy, masked := approvalsui.MaskAnsweredUserInput(req.Questions, answers)
	if sv.disclosures.answeredUserInputs == nil {
		sv.disclosures.answeredUserInputs = make(map[string]agentAnsweredUserInput)
	}
	sv.disclosures.answeredUserInputs[req.ID] = agentAnsweredUserInput{
		Questions: qsCopy,
		Answers:   masked,
		At:        now,
		TurnID:    turnID,
		ItemID:    req.ItemID,
	}
	if len(sv.disclosures.answeredUserInputs) > 64 {
		oldestID := ""
		var oldest time.Time
		for id, rec := range sv.disclosures.answeredUserInputs {
			if oldestID == "" || rec.At.Before(oldest) {
				oldestID = id
				oldest = rec.At
			}
		}
		delete(sv.disclosures.answeredUserInputs, oldestID)
	}
	if turnID != "" && len(qsCopy) > 0 {
		if itemID := agentproto.AnsweredInputTurnItemID(req.ID); itemID != "" {
			atMs := now.UnixMilli()
			if now.IsZero() || atMs <= 0 {
				atMs = time.Now().UnixMilli()
			}
			startedAtMs := atMs
			if req.CreatedAt > 0 {
				startedAtMs = req.CreatedAt
			}
			recCopy := agentproto.AnsweredInputRecord{
				ID:        req.ID,
				TurnID:    turnID,
				ItemID:    req.ItemID,
				AtMs:      atMs,
				Questions: qsCopy,
				Answers:   masked,
			}
			if existing := sv.lookupRenderItem(turnID, itemID); existing != nil {
				existing.Kind = agentproto.TurnItemKindAnsweredInput
				existing.Status = "completed"
				existing.Completed = true
				existing.CompletedAtMs = atMs
				existing.AnsweredInput = cloneAgentAnsweredInputRecord(&recCopy)
			} else {
				ri := &agentRenderItem{
					ID:            itemID,
					TurnID:        turnID,
					Kind:          agentproto.TurnItemKindAnsweredInput,
					Status:        "completed",
					StartedAtMs:   startedAtMs,
					CompletedAtMs: atMs,
					Completed:     true,
					AnsweredInput: cloneAgentAnsweredInputRecord(&recCopy),
				}
				insIdx := len(sv.items)
				if req.ItemID != "" {
					for i, it := range sv.items {
						if it != nil && it.ID == req.ItemID && (it.TurnID == "" || it.TurnID == turnID) {
							insIdx = i + 1
							break
						}
					}
				}
				sv.items = slices.Insert(sv.items, insIdx, ri)
				sv.indexRenderItem(ri)
			}
		}
	}
	sv.contentSeq++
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
	mdOptsKeyLight        agentMdOptsKey
	mdOptsKeyDark         agentMdOptsKey
	traceMdOptsKeyLight   agentMdOptsKey
	traceMdOptsKeyDark    agentMdOptsKey
	cardMdOptsKeyLight    agentMdOptsKey
	cardMdOptsKeyDark     agentMdOptsKey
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
