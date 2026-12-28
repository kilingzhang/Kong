//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
)

// Codex can ask the user something and keep working (its async question tool,
// used in Persistent mode). Nothing waits for the answer, so the card holds up
// no turn. The answer reaches the agent as the user's message: into the turn
// under way, or as a new turn when it has ended. Skip closes the card and sends
// nothing. This follows T3 Code's message-mode questions, which also means the
// open cards come back after Kong restarts.

// MessageQuestionIDPrefix begins the id of such a card. The rest is the id of
// the agent's question item, so the same question opens one card.
const MessageQuestionIDPrefix = "async-question:"

// The open cards are kept together as one record of the store.
const (
	messageQuestionStateNS  = "message_questions"
	messageQuestionStateKey = "open"
)

// OpenMessageQuestion shows a question the agent asked without waiting.
func (s *Service) OpenMessageQuestion(req agentproto.PendingRequest) {
	if strings.TrimSpace(req.SessionID) == "" || len(req.Questions) == 0 {
		return
	}
	req = clonePendingRequest(req)
	req.Kind = agentproto.PendingRequestUserInput
	req.Parked = true
	if req.ID == "" {
		req.ID = MessageQuestionIDPrefix + req.ItemID
	}
	if req.CreatedAt <= 0 {
		req.CreatedAt = s.currentTime().UnixMilli()
	}
	s.reqs.reqMu.Lock()
	open := s.reqs.pendingReqs[req.ID] != nil
	s.reqs.reqMu.Unlock()
	if open {
		return
	}
	settled := s.tellLead(&req)
	s.reqs.reqMu.Lock()
	if s.reqs.reqClosed || s.reqs.pendingReqs[req.ID] != nil {
		s.reqs.reqMu.Unlock()
		return
	}
	s.reqs.pendingReqs[req.ID] = &pendingRequestEntry{req: req, byMessage: true, settled: settled}
	s.reqs.reqMu.Unlock()
	s.saveMessageQuestions()
	shown := clonePendingRequest(req)
	s.emitEvent(agentproto.SessionEvent{
		Type: "request_opened", SessionID: shown.SessionID, ThreadID: shown.ThreadID, TurnID: shown.TurnID,
		ItemID: shown.ItemID, RequestID: shown.ID, RequestKind: shown.Kind, Request: &shown,
	})
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
}

// answerMessageQuestion closes a card taken out of the pending requests and
// sends the answer, if there is one, as the user's message.
func (s *Service) answerMessageQuestion(ctx context.Context, req agentproto.PendingRequest, d agentproto.RequestDecision) error {
	text := ""
	if acceptsRequest(d) {
		text = messageQuestionAnswerText(req.Questions, d.Answers)
	}
	outcome := "answered"
	if text == "" {
		outcome = "cancelled"
	}
	s.saveMessageQuestions()
	s.emitEvent(agentproto.SessionEvent{
		Type: "request_resolved", SessionID: req.SessionID, ThreadID: req.ThreadID, TurnID: req.TurnID, ItemID: req.ItemID,
		RequestID: req.ID, RequestKind: req.Kind, Outcome: outcome, HandlerAttribution: firstNonEmptyString(normalizeHandlerAttribution(d.HandlerAttribution), "user"),
	})
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	if text == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scheduledTaskDispatchTimeout)
	defer cancel()
	if _, _, _, err := s.SteerTurnDetailed(sendCtx, agentproto.StartTurnOptions{
		SessionID: req.SessionID, Prompt: text, ClientMessageID: "async-answer:" + req.ID,
	}); err != nil {
		// The answer did not arrive, so the card comes back to answer again.
		s.diagEvent("agent", "message_question.send_failed", map[string]any{"session_id": req.SessionID, "request_id": req.ID, "error": err.Error()})
		s.OpenMessageQuestion(req)
		return err
	}
	return nil
}

// messageQuestionAnswerText writes each answered question with its answer, as
// T3 Code does, so the agent knows which question each answer is for.
func messageQuestionAnswerText(questions []agentproto.PendingQuestion, answers map[string][]string) string {
	var parts []string
	for _, q := range questions {
		answer := strings.TrimSpace(strings.Join(answers[q.ID], ", "))
		if answer == "" {
			continue
		}
		parts = append(parts, strings.TrimSpace(q.Question)+"\n"+answer)
	}
	return strings.Join(parts, "\n\n")
}

// dropMessageQuestions closes the open cards of a session that is archived or deleted.
func (s *Service) dropMessageQuestions(sessionID string) {
	var dropped []agentproto.PendingRequest
	s.reqs.reqMu.Lock()
	for id, entry := range s.reqs.pendingReqs {
		if entry.byMessage && entry.req.SessionID == sessionID {
			delete(s.reqs.pendingReqs, id)
			if entry.settled != nil {
				defer entry.settled()
			}
			dropped = append(dropped, entry.req)
		}
	}
	s.reqs.reqMu.Unlock()
	if len(dropped) > 0 {
		s.saveMessageQuestions()
	}
	for _, req := range dropped {
		s.emitEvent(agentproto.SessionEvent{
			Type: "request_resolved", SessionID: req.SessionID, RequestID: req.ID, RequestKind: req.Kind, Outcome: "cancelled",
		})
	}
}

// saveMessageQuestions records the open cards. saveMu keeps an older list from
// being written over a newer one.
func (s *Service) saveMessageQuestions() {
	if s.db == nil {
		return
	}
	s.reqs.questionSaveMu.Lock()
	defer s.reqs.questionSaveMu.Unlock()
	open := []agentproto.PendingRequest{}
	s.reqs.reqMu.Lock()
	for _, entry := range s.reqs.pendingReqs {
		if entry.byMessage {
			open = append(open, clonePendingRequest(entry.req))
		}
	}
	s.reqs.reqMu.Unlock()
	raw, err := json.Marshal(open)
	if err == nil {
		err = s.db.PutEngineSessionState(messageQuestionStateNS, messageQuestionStateKey, string(raw), s.currentTime().UnixMilli())
	}
	if err != nil {
		s.diagEvent("agent", "message_question.persist_failed", map[string]any{"error": err.Error()})
	}
}

// restoreMessageQuestions brings the open cards back when Kong starts. A card
// whose session was archived or removed since stays closed.
func (s *Service) restoreMessageQuestions() {
	if s.db == nil {
		return
	}
	raw, _, ok, err := s.db.GetEngineSessionState(messageQuestionStateNS, messageQuestionStateKey)
	var open []agentproto.PendingRequest
	if err == nil && ok {
		err = json.Unmarshal([]byte(raw), &open)
	}
	if err != nil {
		s.diagEvent("agent", "message_question.restore_failed", map[string]any{"error": err.Error()})
		return
	}
	for _, req := range open {
		sess, _, found := s.store.FindSession(req.SessionID)
		if !found || sess.ArchivedAt != nil {
			continue
		}
		s.reqs.reqMu.Lock()
		s.reqs.pendingReqs[req.ID] = &pendingRequestEntry{req: req, byMessage: true}
		s.reqs.reqMu.Unlock()
	}
}
