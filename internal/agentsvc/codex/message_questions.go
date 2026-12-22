//go:build !ios && !android

package codex

import (
	"strconv"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// asyncQuestionItem returns an agent message that asks the user something
// while Codex keeps working. It shows as a question card, not as a reply.
func asyncQuestionItem(raw protocol.ThreadItem) (*protocol.AgentMessageThreadItem, bool) {
	it, ok := raw.(*protocol.AgentMessageThreadItem)
	if !ok || it.Delivery == nil || *it.Delivery != protocol.AgentMessageDeliveryAsync || it.Questions == nil {
		return nil, false
	}
	for _, q := range *it.Questions {
		if strings.TrimSpace(q.Title) != "" {
			return it, true
		}
	}
	return nil, false
}

// messageQuestionRequest turns the questions into a card that is answered by
// message. Codex lets the user type an answer besides the suggested ones.
func messageQuestionRequest(sessionID, threadID, turnID string, it *protocol.AgentMessageThreadItem) agentproto.PendingRequest {
	req := agentproto.PendingRequest{
		ID:        agentsvc.MessageQuestionIDPrefix + it.ID,
		Kind:      agentproto.PendingRequestUserInput,
		SessionID: sessionID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    it.ID,
	}
	for i, q := range *it.Questions {
		title := strings.TrimSpace(q.Title)
		if title == "" {
			continue
		}
		pq := agentproto.PendingQuestion{ID: strconv.Itoa(i), Question: title, IsOther: true}
		if q.Options != nil {
			for _, opt := range *q.Options {
				if opt = strings.TrimSpace(opt); opt != "" {
					pq.Options = append(pq.Options, agentproto.PendingQuestionOption{Label: opt})
				}
			}
		}
		req.Questions = append(req.Questions, pq)
	}
	return req
}
