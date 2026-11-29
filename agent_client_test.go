package main

import (
	"kong/internal/client/agentchat"
	"kong/internal/agentsvc"
)

func (a *app) agentStartTurn(sessionID, blockID, prompt, model, effort string) {
	a.agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, "", "", nil)
}

func (a *app) bindCreatedAgentSessionAndStartTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, nil, nil, nil, sess, snap)
}

func (a *app) agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string) {
	var media []agentsvc.MediaInput
	var skills []agentsvc.SkillInput
	var mentions []agentsvc.MentionInput
	if pv := a.agent.panes[blockID]; pv != nil {
		media = cloneAgentMedia(pv.media)
		skills = cloneAgentSkills(pv.selectedSkills)
		mentions = agentchat.PruneMentions(prompt, pv.mentions)
	}
	a.agentSubmitTurn(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, sess, snap, false, 0, nil)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, sess agentsvc.Session, snap agentsvc.IndexSnapshot, alreadyAttached bool, lastSeq uint64, prebuiltOpt *agentRenderItem) {
	a.bindCreatedAgentSession(agentTurnSubmitRequest{
		ProjectID: projectID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
		Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
	}, agentCreatedSessionBind{
		Session: sess, Index: &snap, AlreadyAttached: alreadyAttached, LastSeq: lastSeq, PrebuiltOpt: prebuiltOpt,
	})
}
