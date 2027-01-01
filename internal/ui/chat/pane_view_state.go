package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"slices"
	"strings"
	"time"
)

type paneCreatingSessionState struct {
	CreatingSession     bool
	CreatingProjectID   string
	CreatingModel       string
	CreatingEffort      string
	CreatingSandbox     string
	CreatingOptItem     *AgentRenderItem
	CreatingSessionView *SessionView
	Drafted             *SessionView // of a side chat in which nothing was said yet
	Failure             *SendFailure // why the new chat did not start
}

type paneComposerFocusState struct {
	// ComposerFocused is whether the message box has the focus. Set by FocusComposer,
	// the box takes it as soon as it is there.
	ComposerFocused bool
	// box is the message box while it is on screen.
	box *ui.TextAreaElement
	// card is the surface around it.
	card ui.Element
	// cards are where the commands, skills, files and tasks in its text stand.
	cards            func() []ui.Rect
	ComposerExpanded bool
	ultraCacheDraft  string
	ultraCacheMode   string
}

// FocusComposer gives the message box the focus, once it is on screen.
func (pv *PaneView) FocusComposer() { pv.CompFocus.ComposerFocused = true }

// composer is the message box, nil while it is not on screen.
func (pv *PaneView) composer() *ui.TextAreaElement { return pv.CompFocus.box }

// ComposerCards are where the commands, skills, files and tasks named in the
// message box stand as cards, in the window.
func (pv *PaneView) ComposerCards() []ui.Rect {
	if pv.CompFocus.box == nil || pv.CompFocus.cards == nil {
		return nil
	}
	return pv.CompFocus.cards()
}

// ComposerPlace is where the message box stands in the window, nowhere while it
// is not on screen.
func (pv *PaneView) ComposerPlace() ui.Rect {
	if !pv.CompFocus.card.Valid() {
		return ui.Rect{}
	}
	return pv.CompFocus.card.LayoutBounds()
}

// ComposerShows reports whether the message box is on screen.
func (pv *PaneView) ComposerShows() bool { return pv.CompFocus.box != nil }

type PaneModelPickerState struct {
	// Models is the picker of the model and its effort.
	Models                kit.ModelPickerUI
	EngineOverride        string
	ModelOverride         string
	EffortOverride        string
	ServiceTierOverride   string
	SandboxOverride       string
	ContextWindowOverride string
}

type paneTriggerSearchState struct {
	MicDenied           bool
	MicDeniedMsg        string
	ComposerTriggerKind string // "", "@", "#", "$", "/"
	// trig is the word the list over the message box is open for, items what it
	// offers, and at which of them a key takes.
	trig  AgentComposerTrigger
	items []AgentComposerPopupItem
	at    int
	// rows is how many it offered when nothing was being looked up.
	rows int
	// putAway is the word whose list the user closed.
	putAway            AgentComposerTrigger
	fileHits           []agentproto.FuzzyFileHit
	files              paneFileSearch
	PendingTextReplace *AgentPendingReplace
	ComposerSelStart   int
	ComposerSelEnd     int
	ComposerSelTracked bool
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
	Deck approvalsui.DeckState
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

type paneCitationState struct {
	// Selecting says that text of the chat is selected, selectedText is that text,
	// empty once what is offered for it was put away, and citationSelection the
	// quote of it, if it can be quoted.
	Selecting         bool
	selectedText      string
	citationSelection *agentCitationSelection
	CitationComment   *agentCitationCommentState
	draftRestoredKey  string
	LastSyncedDraft   agentchat.DraftSnapshot
	filesTo           string // the computer that gets the draft's files, "" without any
}
