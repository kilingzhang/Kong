package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

type paneScrollAnchorState struct {
	boxPrefix                string // see PaneView.boxScrollKey
	LastMaxY                 float32
	LastViewportH            float32
	LastSessionID            string
	LastContentSeq           uint64
	LastDisclosureSeq        uint64
	prependAnchor            bool
	prependAnchorY           float32
	prependAnchorMaxY        float32
	atBottomOf               string             // the chat whose turns stand at the bottom of a window they do not fill
	closedSteps              []*AgentRenderItem // on screen in the frame being drawn, see loadStepsOnScreen
	HoldScrollFrames         int
	DisclosureAnimating      bool
	disclosureAnchorKey      string
	disclosureAnchorTargetY  float32
	disclosureAnchorCurrentY float32
	disclosureAnchorObserved bool
	disclosureAnchorFrames   int
	disclosureAnchorMode     uint8
	LastRenderedScrollY      float32
	ScrollMoving             bool
	StreamRevealFrames       uint8
	PinnedTopSessionID       string
	PinnedTopStageKey        string
	PinnedTopFollow          bool
	PinnedTopJustArmed       bool
	PinnedTopOutboxSpacerH   float32
	PinnedTopMsgHandle       ui.Handle
	// turnsHandle is the column of turns, and afterTurnsH the height of what
	// stood below it in the last frame, such as a notice of the engine.
	turnsHandle ui.Handle
	turnMounts  map[string]*turnMount // waiting for the frame to be laid out
	afterTurnsH float32
	view        paneTurnsView
}

type paneCreatingSessionState struct {
	CreatingSession     bool
	CreatingProjectID   string
	CreatingModel       string
	CreatingEffort      string
	CreatingSandbox     string
	CreatingOptItem     *AgentRenderItem
	CreatingSessionView *SessionView
	Failure             *SendFailure // why the new chat did not start
	pendingChipLabel    string
	pendingChipError    bool
	streamingActive     bool
	PinnedBottom        bool
}

type paneComposerFocusState struct {
	ComposerHandle     ui.Handle
	ComposerFocusBind  bool
	ComposerFocused    bool
	ComposerExpanded   bool
	touchFocusTracked  bool
	touchFocusAnchorY  float32
	composerPtrOver    bool
	composerPtrX       float32
	composerPtrY       float32
	composerPtrMovedAt time.Time
	composerPtrSettled bool
	ultraCacheDraft    string
	ultraCacheMode     string
}

type PaneModelPickerState struct {
	ModelPickerOpen           bool
	ModelPickerOpenedAt       time.Time
	ModelPickerQuery          string
	modelPickerFavOnly        bool
	ModelPickerScope          string
	modelPickerStageChangedAt time.Time
	modelPickerExpanded       bool
	ModelListOpen             bool
	FastMode                  bool
	fastModeInited            bool
	EngineOverride            string
	ModelOverride             string
	EffortOverride            string
	SandboxOverride           string
	ContextWindowOverride     string
}

type composerTriggerMemo struct {
	detectValid    bool
	detectDraft    string
	detectSelStart int
	detectSelEnd   int
	detectTrig     AgentComposerTrigger
	popupValid     bool
	popupKind      string
	popupQuery     string
	popupProjID    string
	popupBlockID   string
	popupEngine    string
	popupBotsRev   uint64
	popupIssuesRev uint64
	popupModel     string
	popupEffort    string
	popupFileSeq   uint64
	popupSkillsLen int
	popupItems     []AgentComposerPopupItem
}

type paneTriggerSearchState struct {
	MicDenied            bool
	MicDeniedMsg         string
	ComposerTriggerKind  string // "", "@", "#", "$", "/"
	composerTriggerStart int
	composerTriggerEnd   int
	composerTriggerQuery string
	composerTriggerIdx   int
	composerTriggerShown string
	composerTriggerRows  int // in the popup when nothing was being looked up
	fileHits             []agentproto.FuzzyFileHit
	files                paneFileSearch
	PendingTextReplace   *AgentPendingReplace
	ComposerSelStart     int
	ComposerSelEnd       int
	ComposerSelTracked   bool
	memo                 composerTriggerMemo
}

type PaneReqDeckInputState struct {
	ReqQuestionIdx       int
	ReqActiveID          string
	reqScopeSession      bool
	ReqDraftAnswers      map[string][]string
	ReqOtherSelected     map[string]bool
	ReqOtherText         map[string]string
	ReqMultiSelect       map[string]bool
	reqSubmitting        bool
	ReqTranslationErrors map[string]string
	ReqFailedDecisions   map[string]agentproto.RequestDecision
	ContextPopoverOpen   bool
	CreationPopoverOpen  bool
	ReviewPopoverOpen    bool
	HooksPopoverOpen     bool
	ReviewError          string
	reviewOpenedAt       time.Time
	reviewTargetKind     string
	reviewBranch         string
	reviewCommitSHA      string
	reviewInstructions   string
}

func (d *PaneReqDeckInputState) ApprovalDraft() approvalsui.DraftState {
	if d == nil {
		return approvalsui.DraftState{}
	}
	return approvalsui.DraftState{
		QuestionIdx:       &d.ReqQuestionIdx,
		ActiveID:          &d.ReqActiveID,
		ScopeSession:      &d.reqScopeSession,
		DraftAnswers:      &d.ReqDraftAnswers,
		OtherSelected:     &d.ReqOtherSelected,
		OtherText:         &d.ReqOtherText,
		MultiSelect:       &d.ReqMultiSelect,
		Submitting:        &d.reqSubmitting,
		TranslationErrors: &d.ReqTranslationErrors,
		FailedDecisions:   &d.ReqFailedDecisions,
	}
}

type agentDeckUIState struct {
	Deck             approvalsui.DeckState
	LastGroupBounds  ui.Rect
	dockedCardBounds ui.Rect
	BurstAt          time.Time
}

func GetAgentDeckUIState(a *Controller, blockID string, create bool) *agentDeckUIState {
	if a == nil {
		return nil
	}
	if a.State.approvalDecks == nil {
		if !create {
			return nil
		}
		a.State.approvalDecks = make(map[string]*agentDeckUIState)
	}
	st := a.State.approvalDecks[blockID]
	if st == nil && create {
		if a.Host.WorkspaceLayout() != nil {
			for existingID := range a.State.approvalDecks {
				if a.Host.WorkspaceLayout().Blocks[existingID] == nil {
					delete(a.State.approvalDecks, existingID)
				}
			}
		}
		st = &agentDeckUIState{}
		st.Deck.Init(&st.LastGroupBounds, &st.dockedCardBounds, &st.BurstAt)
		a.State.approvalDecks[blockID] = st
	}
	return st
}

func markAnsweredInputItemSeen(seen map[string]bool, it *AgentRenderItem) {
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

func AgentRecordAnsweredUserInput(sv *SessionView, req agentproto.PendingRequest, answers map[string][]string, now time.Time) {
	if sv == nil {
		return
	}
	turnID := kit.FirstNonEmptyString(req.TurnID, sv.ActiveTurnID)
	qsCopy, masked := approvalsui.MaskAnsweredUserInput(req.Questions, answers)
	reqOverlays := agentproto.CloneOverlayMap(req.ExtensionOverlays)
	if sv.Disclosures.AnsweredUserInputs == nil {
		sv.Disclosures.AnsweredUserInputs = make(map[string]AgentAnsweredUserInput)
	}
	sv.Disclosures.AnsweredUserInputs[req.ID] = AgentAnsweredUserInput{
		SessionID:         req.SessionID,
		Questions:         qsCopy,
		Answers:           masked,
		ExtensionOverlays: agentproto.CloneOverlayMap(reqOverlays),
		At:                now,
		TurnID:            turnID,
		ItemID:            req.ItemID,
	}
	if len(sv.Disclosures.AnsweredUserInputs) > 64 {
		oldestID := ""
		var oldest time.Time
		for id, rec := range sv.Disclosures.AnsweredUserInputs {
			if oldestID == "" || rec.At.Before(oldest) {
				oldestID = id
				oldest = rec.At
			}
		}
		delete(sv.Disclosures.AnsweredUserInputs, oldestID)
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
				ID:                req.ID,
				TurnID:            turnID,
				ItemID:            req.ItemID,
				AtMs:              atMs,
				Questions:         qsCopy,
				Answers:           masked,
				ExtensionOverlays: agentproto.CloneOverlayMap(reqOverlays),
			}
			if existing := sv.LookupRenderItem(turnID, itemID); existing != nil {
				existing.Kind = agentproto.TurnItemKindAnsweredInput
				existing.Status = "completed"
				existing.Completed = true
				existing.CompletedAtMs = atMs
				existing.AnsweredInput = agentchat.CloneAnsweredInputRecord(&recCopy)
				existing.ExtensionOverlays = agentproto.CloneOverlayMap(reqOverlays)
				sv.UpdatePendingBackgroundCommand(existing)
			} else {
				ri := &AgentRenderItem{
					ID:                itemID,
					TurnID:            turnID,
					Kind:              agentproto.TurnItemKindAnsweredInput,
					Status:            "completed",
					StartedAtMs:       startedAtMs,
					CompletedAtMs:     atMs,
					Completed:         true,
					AnsweredInput:     agentchat.CloneAnsweredInputRecord(&recCopy),
					ExtensionOverlays: agentproto.CloneOverlayMap(reqOverlays),
				}
				insIdx := len(sv.Items)
				if req.ItemID != "" {
					for i, it := range sv.Items {
						if it != nil && it.ID == req.ItemID && (it.TurnID == "" || it.TurnID == turnID) {
							insIdx = i + 1
							break
						}
					}
				}
				sv.Items = slices.Insert(sv.Items, insIdx, ri)
				sv.IndexRenderItem(ri)
			}
		}
	}
	sv.ContentSeq++
}

// RollbackAnsweredUserInput reverts an optimistic AnsweredUserInput entry and timeline card
// when agent.request.respond fails before reaching the underlying driver.
func RollbackAnsweredUserInput(sv *SessionView, requestID string) {
	if sv == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	changed := false
	if sv.Disclosures.AnsweredUserInputs != nil {
		if _, ok := sv.Disclosures.AnsweredUserInputs[requestID]; ok {
			delete(sv.Disclosures.AnsweredUserInputs, requestID)
			changed = true
		}
	}
	itemID := agentproto.AnsweredInputTurnItemID(requestID)
	kept := sv.Items[:0]
	for _, it := range sv.Items {
		if it != nil && (it.ID == itemID || (it.AnsweredInput != nil && it.AnsweredInput.ID == requestID)) {
			changed = true
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) != len(sv.Items) {
		sv.Items = kept
		sv.RebuildItemIndexes()
	}
	if changed {
		sv.ContentSeq++
	}
}

type paneWorktreePickerState = worktreeui.PickerState

type chatResizeFreeze struct {
	frozen        bool
	frozenColW    float32
	frozenColMaxW float32
	frozenPaneW   float32
	frozenLane    kit.ChatCanvasLane
}

type paneTurnHeightKey struct {
	colW       float32
	fontSize   float32
	lineHeight float32
	transSig   uint8
	touch      bool
}

type paneMarkdownLayoutCache struct {
	MdOptsLight           *markdown.Options
	MdOptsDark            *markdown.Options
	traceMdOptsLight      *markdown.Options
	traceMdOptsDark       *markdown.Options
	cardMdOptsLight       *markdown.Options
	cardMdOptsDark        *markdown.Options
	userMdOptsLight       *markdown.Options
	userMdOptsDark        *markdown.Options
	mdOptsKeyLight        AgentMdOptsKey
	mdOptsKeyDark         AgentMdOptsKey
	traceMdOptsKeyLight   AgentMdOptsKey
	noteTheme             noteTheme
	traceMdOptsKeyDark    AgentMdOptsKey
	cardMdOptsKeyLight    AgentMdOptsKey
	cardMdOptsKeyDark     AgentMdOptsKey
	userMdOptsKeyLight    AgentMdOptsKey
	userMdOptsKeyDark     AgentMdOptsKey
	mdFrameServices       ui.Services
	mdFrameTx             locales.Messages
	userChipMentions      []agentproto.MentionInput
	userChipSkills        []agentproto.SkillInput
	userChipCommand       string
	userChipFullText      string
	codeLinkCacheRoot     string
	codeLinkCacheRemoteFS bool
	CodeLinkCacheServerID string
	CodeLinkCache         map[string]AgentCodeLinkCacheEntry
	itemBounds            map[string]ui.Rect
	ChatViewportBounds    ui.Rect
	ChatColHandle         ui.Handle
	ChatColID             uint64
	HasChatSelection      bool
	textWasWritten        bool
	chatSelectionText     string
	TurnHeights           map[string]float32
	turnHeightSegCounts   map[string]int
	turnVirtState         map[string]uint8
	turnElementKeys       map[uint64]string
	selectedTurnKeys      map[string]struct{}
	turnHeightKey         paneTurnHeightKey
	turnCollapseDefer     uint8
	seenTurnKeys          map[string]int
	seenTraceKeys         map[string]int
	seenAnswered          map[string]bool
	ResizeFreeze          chatResizeFreeze
}

// turnHeightsKept bounds the heights a pane remembers of the chats it showed.
const turnHeightsKept = 8192

// showOtherChat forgets what is on screen. The heights stay: a chat that comes
// back needs them to draw only what is in view.
func (m *paneMarkdownLayoutCache) showOtherChat() {
	if len(m.TurnHeights) > turnHeightsKept {
		clear(m.TurnHeights)
		clear(m.turnHeightSegCounts)
	}
	clear(m.turnVirtState)
	clear(m.turnElementKeys)
	m.turnCollapseDefer = 0
}

type paneCitationState struct {
	CitationMessageIDs        map[uint64]string
	CitationMessageElementIDs map[string][]uint64
	citationSelection         *agentCitationSelection
	citationPendingReveal     *citation.Citation
	citationPendingRevealAlt  *citation.Citation
	CitationHighlight         citation.Citation
	CitationHighlightAlt      *citation.Citation
	citationHighlightUntil    time.Time
	CitationComment           *agentCitationCommentState
	citationCommentHandle     ui.Handle
	ComposerCitationRects     []ui.Rect
	draftRestoredKey          string
	LastSyncedDraft           agentchat.DraftSnapshot
	filesTo                   string // the computer that gets the draft's files, "" without any
}

type paneComposerChipState struct {
	Rects []ui.Rect
}

// paneComposerTypingState remembers the draft and caret the composer built
// last, so a marker typed at a line start can take the space Markdown wants.
type paneComposerTypingState struct {
	draft    string
	caret    int
	seen     bool
	fixDraft string
	fixCaret int
	fixSet   bool
}
