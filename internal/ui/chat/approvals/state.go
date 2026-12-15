package approvals

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// DraftState borrows pointers to a pane's persisted request draft fields so edits inside
// approval and question cards update pane state in place.
type DraftState struct {
	QuestionIdx       *int
	ActiveID          *string
	ScopeSession      *bool
	DraftAnswers      *map[string][]string
	OtherSelected     *map[string]bool
	OtherText         *map[string]string
	MultiSelect       *map[string]bool
	Submitting        *bool
	TranslationErrors *map[string]string
	FailedDecisions   *map[string]agentproto.RequestDecision
}

func (d DraftState) questionIdx() int {
	if d.QuestionIdx == nil {
		return 0
	}
	return *d.QuestionIdx
}

func (d DraftState) setQuestionIdx(idx int) {
	if d.QuestionIdx != nil {
		*d.QuestionIdx = idx
	}
}

func (d DraftState) activeID() string {
	if d.ActiveID == nil {
		return ""
	}
	return *d.ActiveID
}

func (d DraftState) scopeSession() bool {
	return d.ScopeSession != nil && *d.ScopeSession
}

func (d DraftState) setScopeSession(v bool) {
	if d.ScopeSession != nil {
		*d.ScopeSession = v
	}
}

func (d DraftState) submitting() bool {
	return d.Submitting != nil && *d.Submitting
}

func (d DraftState) ensureDraftAnswers() map[string][]string {
	if d.DraftAnswers == nil {
		return nil
	}
	if *d.DraftAnswers == nil {
		*d.DraftAnswers = make(map[string][]string)
	}
	return *d.DraftAnswers
}

func (d DraftState) ensureOtherSelected() map[string]bool {
	if d.OtherSelected == nil {
		return nil
	}
	if *d.OtherSelected == nil {
		*d.OtherSelected = make(map[string]bool)
	}
	return *d.OtherSelected
}

func (d DraftState) ensureOtherText() map[string]string {
	if d.OtherText == nil {
		return nil
	}
	if *d.OtherText == nil {
		*d.OtherText = make(map[string]string)
	}
	return *d.OtherText
}

func (d DraftState) ensureMultiSelect() map[string]bool {
	if d.MultiSelect == nil {
		return nil
	}
	if *d.MultiSelect == nil {
		*d.MultiSelect = make(map[string]bool)
	}
	return *d.MultiSelect
}

func (d DraftState) answersFor(key string) []string {
	if d.DraftAnswers == nil || *d.DraftAnswers == nil {
		return nil
	}
	return (*d.DraftAnswers)[key]
}

func (d DraftState) setAnswers(key string, vals []string) {
	m := d.ensureDraftAnswers()
	if m != nil {
		m[key] = vals
	}
}

func (d DraftState) deleteAnswers(key string) {
	if d.DraftAnswers != nil && *d.DraftAnswers != nil {
		delete(*d.DraftAnswers, key)
	}
}

func (d DraftState) otherSelected(key string) bool {
	if d.OtherSelected == nil || *d.OtherSelected == nil {
		return false
	}
	return (*d.OtherSelected)[key]
}

func (d DraftState) setOtherSelected(key string, v bool) {
	m := d.ensureOtherSelected()
	if m != nil {
		m[key] = v
	}
}

func (d DraftState) otherText(key string) string {
	if d.OtherText == nil || *d.OtherText == nil {
		return ""
	}
	return (*d.OtherText)[key]
}

func (d DraftState) setOtherText(key, v string) {
	m := d.ensureOtherText()
	if m != nil {
		m[key] = v
	}
}

func (d DraftState) deleteOtherText(key string) {
	if d.OtherText != nil && *d.OtherText != nil {
		delete(*d.OtherText, key)
	}
}

func (d DraftState) multiSelectOverride(key string) (bool, bool) {
	if d.MultiSelect == nil || *d.MultiSelect == nil {
		return false, false
	}
	v, ok := (*d.MultiSelect)[key]
	return v, ok
}

func (d DraftState) setMultiSelect(key string, v bool) {
	m := d.ensureMultiSelect()
	if m != nil {
		m[key] = v
	}
}

func (d DraftState) translationErrorFor(reqID string) string {
	if d.TranslationErrors == nil || *d.TranslationErrors == nil {
		return ""
	}
	return strings.TrimSpace((*d.TranslationErrors)[reqID])
}

func (d DraftState) clearTranslationError(reqID string) {
	if d.TranslationErrors != nil && *d.TranslationErrors != nil {
		delete(*d.TranslationErrors, reqID)
	}
	if d.FailedDecisions != nil && *d.FailedDecisions != nil {
		delete(*d.FailedDecisions, reqID)
	}
}

func (d DraftState) failedDecisionFor(reqID string) (agentproto.RequestDecision, bool) {
	if d.FailedDecisions == nil || *d.FailedDecisions == nil {
		return agentproto.RequestDecision{}, false
	}
	dec, ok := (*d.FailedDecisions)[reqID]
	return dec, ok
}

// Clear resets all draft fields to zero.
func (d DraftState) Clear() {
	if d.QuestionIdx != nil {
		*d.QuestionIdx = 0
	}
	if d.ActiveID != nil {
		*d.ActiveID = ""
	}
	if d.ScopeSession != nil {
		*d.ScopeSession = false
	}
	if d.DraftAnswers != nil {
		*d.DraftAnswers = nil
	}
	if d.OtherSelected != nil {
		*d.OtherSelected = nil
	}
	if d.OtherText != nil {
		*d.OtherText = nil
	}
	if d.MultiSelect != nil {
		*d.MultiSelect = nil
	}
	if d.Submitting != nil {
		*d.Submitting = false
	}
}

func (d DraftState) resetForRequest(reqID string, submitting bool) {
	d.Clear()
	if d.ActiveID != nil {
		*d.ActiveID = reqID
	}
	if d.Submitting != nil {
		*d.Submitting = submitting
	}
}

func (d DraftState) clampQuestionIdx(total int) int {
	if total <= 0 {
		d.setQuestionIdx(0)
		return 0
	}
	idx := d.questionIdx()
	if idx < 0 {
		idx = 0
	} else if idx >= total {
		idx = total - 1
	}
	d.setQuestionIdx(idx)
	return idx
}

type deckFoldAnim struct {
	seenClosed   bool
	openPrimed   bool
	animatingOut bool
	lastH        float32
}

// DeckState stores transient animation, scroll, focus, and burst geometry per pane block.
type DeckState struct {
	approvalAnim        deckFoldAnim
	userInputAnim       deckFoldAnim
	snap                agentproto.PendingRequest
	snapQueueLen        int
	uiSnap              agentproto.PendingRequest
	uiSnapQueueLen      int
	lastQReqID          string
	lastQIdx            int
	qStepDir            int
	qSwitchAt           time.Time
	qAdvanceAt          time.Time
	qAdvanceReqID       string
	qAdvanceFrom        int
	cmdScroll           *ui.ScrollState
	cmdScrollReqID      string
	fcScroll            *ui.ScrollState
	fcScrollReqID       string
	qScroll             *ui.ScrollState
	qScrollReqID        string
	qFocusIdx           int
	qFocusReqID         string
	otherInputHandle    ui.Handle
	wantFocusOther      bool
	lastGroupBounds     ui.Rect
	dockedCardBounds    ui.Rect
	primaryBtnBounds    ui.Rect
	burstAt             time.Time
	burstDXFromRight    float32
	burstDYFromBottom   float32
	groupBoundsPtr      *ui.Rect
	dockedCardBoundsPtr *ui.Rect
	burstAtPtr          *time.Time
}

// Init binds shared root geometry and burst timestamps so root callers observe updates live.
func (st *DeckState) Init(groupBounds, dockedCardBounds *ui.Rect, burstAt *time.Time) {
	if st == nil {
		return
	}
	st.qFocusIdx = -1
	st.groupBoundsPtr = groupBounds
	st.dockedCardBoundsPtr = dockedCardBounds
	st.burstAtPtr = burstAt
}

func (st *DeckState) groupBounds() ui.Rect {
	if st == nil {
		return ui.Rect{}
	}
	if st.groupBoundsPtr != nil {
		return *st.groupBoundsPtr
	}
	return st.lastGroupBounds
}

func (st *DeckState) clearGroupBounds() {
	if st == nil {
		return
	}
	st.lastGroupBounds = ui.Rect{}
	if st.groupBoundsPtr != nil {
		*st.groupBoundsPtr = ui.Rect{}
	}
}

func (st *DeckState) setDockedCardBounds(r ui.Rect) {
	if st == nil {
		return
	}
	st.dockedCardBounds = r
	if st.dockedCardBoundsPtr != nil {
		*st.dockedCardBoundsPtr = r
	}
}

func (st *DeckState) getBurstAt() time.Time {
	if st == nil {
		return time.Time{}
	}
	if st.burstAtPtr != nil {
		return *st.burstAtPtr
	}
	return st.burstAt
}

func (st *DeckState) setBurstAt(t time.Time) {
	if st == nil {
		return
	}
	st.burstAt = t
	if st.burstAtPtr != nil {
		*st.burstAtPtr = t
	}
}

func (st *DeckState) scheduleQuestionAdvance(c *ui.Context, draft DraftState, req agentproto.PendingRequest, qIdx int, disableMotion bool) {
	if st == nil || qIdx < 0 || qIdx >= len(req.Questions)-1 {
		return
	}
	if QuestionMultiSelect(draft, req.Questions[qIdx]) {
		return
	}
	if disableMotion || c.Instant() {
		draft.setQuestionIdx(qIdx + 1)
		st.wantFocusOther = false
		st.qAdvanceAt = time.Time{}
		return
	}
	st.qAdvanceReqID = req.ID
	st.qAdvanceFrom = qIdx
	st.qAdvanceAt = c.Now().Add(200 * time.Millisecond)
	c.After(200 * time.Millisecond)
}

func (st *DeckState) cancelQuestionAdvance() {
	if st != nil {
		st.qAdvanceAt = time.Time{}
	}
}

func (st *DeckState) triggerBurst(c *ui.Context, disableMotion bool) {
	if st == nil || disableMotion {
		if st != nil {
			st.setBurstAt(time.Time{})
		}
		return
	}
	st.setBurstAt(c.Now())
	st.burstDXFromRight = 44
	st.burstDYFromBottom = 132
	br := st.primaryBtnBounds
	gr := st.groupBounds()
	if br.W > 0 && gr.W > 0 {
		st.burstDXFromRight = (gr.X + gr.W) - (br.X + br.W*0.5)
		st.burstDYFromBottom = (gr.Y + gr.H) - (br.Y + br.H*0.5)
	}
}

func (st *DeckState) scrollForCommand(reqID string) *ui.ScrollState {
	if st.cmdScroll == nil || st.cmdScrollReqID != reqID {
		st.cmdScroll = &ui.ScrollState{}
		st.cmdScrollReqID = reqID
	}
	return st.cmdScroll
}

func (st *DeckState) scrollForChanges(reqID string) *ui.ScrollState {
	if st.fcScroll == nil || st.fcScrollReqID != reqID {
		st.fcScroll = &ui.ScrollState{}
		st.fcScrollReqID = reqID
	}
	return st.fcScroll
}

func (st *DeckState) scrollForQuestions(reqID string) *ui.ScrollState {
	if st.qScroll == nil || st.qScrollReqID != reqID {
		st.qScroll = &ui.ScrollState{}
		st.qScrollReqID = reqID
	}
	return st.qScroll
}

// QuestionMultiSelect reports whether a question allows selecting multiple options.
func QuestionMultiSelect(draft DraftState, q agentproto.PendingQuestion) bool {
	if v, ok := draft.multiSelectOverride(q.ID); ok {
		return v
	}
	return q.IsMultiSelect
}

// QuestionSelectedIndex returns the active option index (or typed-answer index) for single-select navigation.
func QuestionSelectedIndex(draft DraftState, q agentproto.PendingQuestion) int {
	if draft.otherSelected(q.ID) {
		if q.AllowsTypedAnswer() {
			return len(q.Options)
		}
		return -1
	}
	if ans := draft.answersFor(q.ID); len(ans) > 0 {
		for i, opt := range q.Options {
			if opt.Label == ans[0] {
				return i
			}
		}
	}
	return -1
}

// IsDockedInteractiveRequest reports whether req renders in the docked card above the composer.
// What Auto Review leaves to the user is a card of the deck, whoever asked.
func IsDockedInteractiveRequest(req agentproto.PendingRequest) bool {
	return (req.Kind == agentproto.PendingRequestUserInput && len(req.Questions) > 0) ||
		(req.Kind == agentproto.PendingRequestMcpElicitation && req.Review == nil)
}

// BuildUserInputAnswers collects answers for req from draft, omitting unanswered optional questions
// and preserving empty slices for unanswered required questions.
func BuildUserInputAnswers(req agentproto.PendingRequest, draft DraftState) map[string][]string {
	answers := make(map[string][]string, len(req.Questions))
	for _, q := range req.Questions {
		useCustom := draft.otherSelected(q.ID) || len(q.Options) == 0
		var picked []string
		if cur := draft.answersFor(q.ID); len(cur) > 0 {
			picked = append([]string(nil), cur...)
		}
		if useCustom {
			raw := draft.otherText(q.ID)
			if !q.IsSecret {
				raw = strings.TrimSpace(raw)
			}
			if raw != "" {
				if QuestionMultiSelect(draft, q) && len(picked) > 0 {
					answers[q.ID] = append(picked, raw)
				} else {
					answers[q.ID] = []string{raw}
				}
			} else if len(picked) > 0 {
				answers[q.ID] = picked
			} else if !q.Optional {
				answers[q.ID] = []string{}
			}
			continue
		}
		if len(picked) > 0 {
			answers[q.ID] = picked
		} else if !q.Optional {
			answers[q.ID] = []string{}
		}
	}
	return answers
}

// BuildDynamicToolAnswers extracts non-empty dynamic tool text output from draft.
func BuildDynamicToolAnswers(draft DraftState) map[string][]string {
	vals := draft.answersFor("output")
	if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
		return nil
	}
	return map[string][]string{"output": {vals[0]}}
}

// MaskAnsweredUserInput clones questions and redacts secret answers for timeline persistence and display.
func MaskAnsweredUserInput(questions []agentproto.PendingQuestion, answers map[string][]string) ([]agentproto.PendingQuestion, map[string][]string) {
	return agentchat.MaskAnsweredUserInput(questions, answers)
}

// MergePendingRequestItemFallback fills missing fileChange diffs or command fields from
// the matching turn item metadata when approval request params omit them.
func MergePendingRequestItemFallback(
	req agentproto.PendingRequest,
	itemChanges []agentproto.FileChangeSummary,
	itemCommand, itemCwd string,
) agentproto.PendingRequest {
	switch req.Kind {
	case agentproto.PendingRequestFileChange:
		if len(req.Changes) == 0 && len(itemChanges) > 0 {
			req.Changes = append([]agentproto.FileChangeSummary(nil), itemChanges...)
		} else if len(req.Changes) > 0 && len(itemChanges) > 0 {
			needMerge := false
			for _, ch := range req.Changes {
				if ch.Diff == "" {
					needMerge = true
					break
				}
			}
			if needMerge {
				merged := append([]agentproto.FileChangeSummary(nil), req.Changes...)
				for i := range merged {
					if merged[i].Diff != "" {
						continue
					}
					var src *agentproto.FileChangeSummary
					if i < len(itemChanges) && itemChanges[i].Path == merged[i].Path {
						src = &itemChanges[i]
					} else {
						for j := range itemChanges {
							if itemChanges[j].Path == merged[i].Path && merged[i].Path != "" {
								src = &itemChanges[j]
								break
							}
						}
					}
					if src != nil {
						if merged[i].Kind == "" {
							merged[i].Kind = src.Kind
						}
						if merged[i].MovePath == "" {
							merged[i].MovePath = src.MovePath
						}
						merged[i].Diff = src.Diff
						if merged[i].Additions == 0 && merged[i].Deletions == 0 {
							merged[i].Additions = src.Additions
							merged[i].Deletions = src.Deletions
						}
					}
				}
				req.Changes = merged
			}
		}
	case agentproto.PendingRequestCommandExecution:
		if strings.TrimSpace(req.Command) == "" && strings.TrimSpace(itemCommand) != "" {
			req.Command = itemCommand
		}
		if strings.TrimSpace(req.Cwd) == "" && strings.TrimSpace(itemCwd) != "" {
			req.Cwd = itemCwd
		}
	}
	return req
}
