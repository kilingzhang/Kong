package main

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

import (
	"github.com/egoist/mygo/ui"
)

func agentBatch1StepIcon(item *agentRenderItem, p kit.Palette, tones agentTones, active, running, failed, declined bool) (kit.IconRef, ui.Color, bool) {
	col := tones.Tertiary
	if failed {
		col = p.Danger
	} else if declined {
		col = p.Warning
	} else if active || running {
		col = p.Accent
	}
	switch item.Kind {
	case "review_entered", "review_exited":
		return agentReviewIcon, col, true
	case "image_gen":
		return agentVisionIcon, col, true
	case "hook_prompt", "hook":
		return agentHookIcon, col, true
	case "sleep":
		return agentSleepIcon, col, true
	case "tool_output":
		return kit.AgentMcpIcon, col, true
	case "unknown_item":
		return kit.InfoIcon, col, true
	default:
		return kit.IconRef{}, ui.Color{}, false
	}
}

func (a *app) agentSubmitTurn(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
	a.submitAgentTurn(agentTurnSubmitRequest{
		SessionID: sessionID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
		Attachments: attachments, Media: media, Skills: skills, Mentions: mentions,
	})
}
