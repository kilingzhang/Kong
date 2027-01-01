package approvals

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

// DeckState is what the requests of a pane keep beside what the user filled in.
type DeckState struct {
	// group is the message box with all it stands with, which the wave of an
	// approval runs over, and primary the button that sends it out.
	group, primary ui.Element
	// other is the field for an answer the user writes.
	other *ui.TextInputElement
	wave  wave
	// advance calls off going on to the next question by itself, and turned is
	// which way the last one went: 1 on, -1 back.
	advance func()
	turned  int
}

// wave is what runs over the message box as the user approves something.
type wave struct {
	began time.Time
	// x is how far from the left of the message box it begins, and up how far
	// over its bottom, which stays where it is while the card closes.
	x, up float32
}

// startWave has the wave go out from the button pressed.
func (st *DeckState) startWave() {
	if kit.MotionContextDisabled() {
		return
	}
	st.wave = wave{began: ui.Current().Now(), x: -1, up: 132}
	if b, g := st.primary.Bounds(), st.group.Bounds(); b.W > 0 && g.W > 0 {
		st.wave.x, st.wave.up = b.X+b.W/2-g.X, g.Y+g.H-(b.Y+b.H/2)
	}
}

// keepQuestion has the question shown stay, where it was about to give way to
// the next one.
func (st *DeckState) keepQuestion() {
	if st.advance != nil {
		st.advance()
		st.advance = nil
	}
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
// What Kong leaves to the user on a card is part of the deck, whoever asked.
func IsDockedInteractiveRequest(req agentproto.PendingRequest) bool {
	return (req.Kind == agentproto.PendingRequestUserInput && len(req.Questions) > 0) ||
		(req.Kind == agentproto.PendingRequestMcpElicitation && req.Card == nil)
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
