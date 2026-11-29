package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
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

type (
	paneWorkspaceBranchState = threaddetails.BranchState
	paneWorkspaceCommitState = threaddetails.CommitState
	paneDetailsMenuAState    = threaddetails.MenusAState
	paneDetailsMenuBState    = threaddetails.MenusBState
	paneDetailsLayoutState   = threaddetails.LayoutState
	chatCanvasLane           = threaddetails.ChatCanvasLane
)

func (pv *agentPaneView) tdState() threaddetails.PaneState {
	if pv == nil {
		return threaddetails.PaneState{}
	}
	return threaddetails.PaneState{
		Branch: &pv.wsGitA,
		Commit: &pv.wsGitB,
		MenusA: &pv.tdMenusA,
		MenusB: &pv.tdMenusB,
		Layout: &pv.tdLayout,
	}
}

func (pv *agentPaneView) closeAllTDMenus() { pv.tdState().CloseAllMenus() }
func (pv *agentPaneView) anyTDMenuOpen() bool { return pv.tdState().AnyMenuOpen() }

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
