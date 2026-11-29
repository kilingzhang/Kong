package main

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *app) performAgentPendingRequestPrimary(c *ui.Context, blk *UIBlock, pv *agentPaneView, st *agentDeckUIState, req agentproto.PendingRequest) {
	tx := a.tx(c)
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	sessionID := kit.FirstNonEmptyString(req.SessionID, blk.SessionID)
	switch req.Kind {
	case agentproto.PendingRequestCommandExecution:
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestFileChange:
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestPermissions:
		scope := "turn"
		if pv.reqDeck.reqScopeSession {
			scope = "session"
		}
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			GrantScope:         scope,
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestUserInput:
		st.cancelAgentQuestionAdvance()
		if len(req.Questions) > 0 {
			qIdx := max(0, min(pv.reqDeck.reqQuestionIdx, len(req.Questions)-1))
			q := req.Questions[qIdx]
			canAnswer := len(pv.reqDeck.reqDraftAnswers[q.ID]) > 0 ||
				(pv.reqDeck.reqOtherSelected[q.ID] && strings.TrimSpace(pv.reqDeck.reqOtherText[q.ID]) != "")
			if !canAnswer {
				return
			}
		}
		if len(req.Questions) > 1 && pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
			pv.reqDeck.reqQuestionIdx++
			return
		}
		answers := buildAgentUserInputAnswers(req, pv)
		if sv := a.agent.sessions[blk.SessionID]; sv != nil {
			agentRecordAnsweredUserInput(sv, req, answers, c.Now())
		}
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            answers,
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestMcpElicitation:
		if len(req.ElicitationFields) > 0 {
			if !isAgentMcpFormValid(tx, req, pv) {
				return
			}
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "accept",
				Answers:            buildAgentMcpFormAnswers(req, pv),
				HandlerAttribution: "user",
			})
			return
		}
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			HandlerAttribution: "user",
		})
	case agentproto.PendingRequestDynamicToolCall:
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            buildAgentDynamicToolAnswers(pv),
			HandlerAttribution: "user",
		})
	}
}

func (a *app) bindAgentUserInputOptionShortcuts(c *ui.Context, pv *agentPaneView, st *agentDeckUIState, req agentproto.PendingRequest) {
	if req.Kind != agentproto.PendingRequestUserInput || len(req.Questions) == 0 {
		return
	}
	q := req.Questions[pv.reqDeck.reqQuestionIdx]
	multi := agentQuestionMultiSelect(pv, q)
	selectOption := func(idx int) {
		if idx < 0 {
			return
		}
		if pv.reqDeck.reqOtherSelected == nil {
			pv.reqDeck.reqOtherSelected = make(map[string]bool)
		}
		if pv.reqDeck.reqDraftAnswers == nil {
			pv.reqDeck.reqDraftAnswers = make(map[string][]string)
		}
		if idx < len(q.Options) {
			label := q.Options[idx].Label
			if multi {
				if pv.reqDeck.reqMultiSelect == nil {
					pv.reqDeck.reqMultiSelect = make(map[string]bool)
				}
				pv.reqDeck.reqMultiSelect[q.ID] = true
				cur := append([]string(nil), pv.reqDeck.reqDraftAnswers[q.ID]...)
				if slices.Contains(cur, label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == label })
				} else {
					cur = append(cur, label)
				}
				pv.reqDeck.reqDraftAnswers[q.ID] = cur
			} else {
				pv.reqDeck.reqOtherSelected[q.ID] = false
				pv.reqDeck.reqDraftAnswers[q.ID] = []string{label}
				st.scheduleAgentQuestionAdvance(c, pv, req, pv.reqDeck.reqQuestionIdx, a.agentMotionDisabled(c))
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			return
		}
		if idx == len(q.Options) && q.IsOther {
			pv.reqDeck.reqOtherSelected[q.ID] = true
			if !multi {
				pv.reqDeck.reqDraftAnswers[q.ID] = nil
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			st.wantFocusOther = true
		}
	}

	totalChoices := len(q.Options)
	if q.IsOther {
		totalChoices++
	}
	focusOption := func(idx int) {
		if idx < 0 || idx >= totalChoices {
			return
		}
		st.qFocusReqID = req.ID
		st.qFocusIdx = idx
	}
	maxDigits := min(9, totalChoices)
	for i := 0; i < maxDigits; i++ {
		idx := i
		c.OnWindowShortcut(0, ui.Key1+ui.Key(idx), func() {
			selectOption(idx)
		})
	}
	if totalChoices > 0 {
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID {
					cur = -1
				}
				focusOption(cur + 1)
				return
			}
			cur := agentQuestionSelectedIndex(pv, q)
			if cur < 0 {
				selectOption(0)
			} else if cur+1 < totalChoices {
				selectOption(cur + 1)
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID || cur <= 0 {
					cur = 1
				}
				focusOption(cur - 1)
				return
			}
			cur := agentQuestionSelectedIndex(pv, q)
			if cur <= 0 {
				selectOption(0)
			} else {
				selectOption(cur - 1)
			}
		})
	}
	if len(req.Questions) > 1 {
		c.OnWindowShortcut(0, ui.KeyLeft, func() {
			st.cancelAgentQuestionAdvance()
			if pv.reqDeck.reqQuestionIdx > 0 {
				pv.reqDeck.reqQuestionIdx--
			}
		})
		c.OnWindowShortcut(0, ui.KeyRight, func() {
			st.cancelAgentQuestionAdvance()
			if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqDeck.reqQuestionIdx++
			}
		})
	}
}
