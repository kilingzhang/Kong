package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
)

func (a *app) agentSubmitTurn(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
	a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: sessionID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
		Attachments: attachments, Media: media, Skills: skills, Mentions: mentions,
	})
}
