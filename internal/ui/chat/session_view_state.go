package chat

import (
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

type AgentSessionHydrateState = agentchat.SessionHydrateState

// isRootChatPane reports whether blk can run Goal or a room. Side chats and
// subagents cannot.
func (a *Controller) isRootChatPane(blk *kit.UIBlock) bool {
	if kit.IsDraftSideChatBlock(blk) {
		return false
	}
	if blk == nil || blk.SessionID == "" {
		return true
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	return !ok || (!sess.IsSideChat() && !sess.IsSubagent())
}
