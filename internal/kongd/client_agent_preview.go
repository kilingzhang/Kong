package kongd

import (
	"context"

	"kong/internal/agentsvc"
)

// AgentFirstUserMessages reads first-message previews for a batch of sessions.
func (c *Client) AgentFirstUserMessages(ctx context.Context, sessionIDs []string) (map[string]*agentsvc.TurnItem, error) {
	var out agentsvc.FirstUserMessagesResult
	_, err := c.Call(ctx, "agent.session.first_user_messages", struct {
		SessionIDs []string `json:"session_ids"`
	}{SessionIDs: sessionIDs}, &out)
	return out.Items, err
}
