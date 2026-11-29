package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

func (a *app) agentStartTurn(sessionID, blockID, prompt, model, effort string) {
	a.agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, "", "", nil)
}

func (a *app) bindCreatedAgentSessionAndStartTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, sess agentproto.Session, snap agentproto.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, nil, nil, nil, sess, snap)
}

func (a *app) agentStartTurnWithOptions(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string) {
	var media []agentproto.MediaInput
	var skills []agentproto.SkillInput
	var mentions []agentproto.MentionInput
	if pv := a.agent.panes[blockID]; pv != nil {
		media = agentchat.CloneMedia(pv.media)
		skills = agentchat.CloneSkills(pv.selectedSkills)
		mentions = agentchat.PruneMentions(prompt, pv.mentions)
	}
	a.agentSubmitTurn(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurn(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, sess agentproto.Session, snap agentproto.IndexSnapshot) {
	a.bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions, sess, snap, false, 0, nil)
}

func (a *app) bindCreatedAgentSessionAndSubmitTurnWithAttach(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput, sess agentproto.Session, snap agentproto.IndexSnapshot, alreadyAttached bool, lastSeq uint64, prebuiltOpt *agentRenderItem) {
	a.bindCreatedAgentSession(agentTurnSubmitRequest{
		ProjectID: projectID, BlockID: blockID, Prompt: prompt,
		Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
		Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
	}, agentCreatedSessionBind{
		Session: sess, Index: &snap, AlreadyAttached: alreadyAttached, LastSeq: lastSeq, PrebuiltOpt: prebuiltOpt,
	})
}
