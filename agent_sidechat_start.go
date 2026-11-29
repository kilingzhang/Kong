package main

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	shellui "kong/internal/ui/shell"
	translationui "kong/internal/ui/chat/translation"
	"math"
	"slices"
	"strings"
	"time"
)

type agentSideChatTurnReq struct {
	blockID     string
	prompt      string
	model       string
	effort      string
	sandboxMode string
	serviceTier string
	atts        []string
	media       []agentproto.MediaInput
	skills      []agentproto.SkillInput
	mentions    []agentproto.MentionInput
}

type agentSideChatStartInput struct {
	parentBlockID   string
	parentSessionID string
	rawCommand      string
	prompt          string
	fromComposer    bool
	hasInput        bool
	parent          agentproto.Session
	blk             *UIBlock
	pv              *agentPaneView
	wl              *workspaceLayout
	atts            []string
	media           []agentproto.MediaInput
	skills          []agentproto.SkillInput
	origMentions    []agentproto.MentionInput
	mentions        []agentproto.MentionInput
	onAccepted      func()
	restoreDraft    func()
	stillOnParent   func() bool
}

func (a *app) dispatchAgentSideChatStart(in agentSideChatStartInput) {
	parentBlockID, parentSessionID, rawCommand, prompt := in.parentBlockID, in.parentSessionID, in.rawCommand, in.prompt
	fromComposer, hasInput, parent, blk, pv, wl := in.fromComposer, in.hasInput, in.parent, in.blk, in.pv, in.wl
	atts, media, skills, origMentions, mentions := in.atts, in.media, in.skills, in.origMentions, in.mentions
	onAccepted, restoreComposerDraft, stillOnParent := in.onAccepted, in.restoreDraft, in.stillOnParent

	key := agentPendingOpKey(agentPendingSideChat, parent.ID)
	if !a.beginAgentPendingOp(key, agentSideChatOpTimeout, "") {
		restoreComposerDraft()
		return
	}
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	opts := agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandbox,
	}
	sid, _ := splitServerEntityID(parent.ID)
	recordOpenFailure := func(stage, sessionID string, err error) {
		if !a.shell().DiagEnabled() {
			return
		}
		fields := shellui.DiagnosticErrorFields(err)
		fields["stage"] = stage
		fields["server_id"] = sid
		fields["parent_session_id"] = parent.ID
		if sessionID != "" {
			fields["session_id"] = sessionID
		}
		a.shell().RecordDiag("agent", "sidechat.open_failed", fields)
	}
	startFinished := func(sess agentproto.Session, err error) {
		a.finishAgentPendingOp(key)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				recordOpenFailure("first_turn", sess.ID, err)
				a.agentDiscardUnusedSideChat(sess.ID)
				a.shell().QueueErrorToast(err)
			}
			restoreComposerDraft()
			a.invalidateAllWindows()
			return
		}
		if stillOnParent() {
			a.agentOpenSideChatPane(sess.ID, parentBlockID)
			if onAccepted != nil {
				onAccepted()
			}
			if fromComposer && pv.draft == rawCommand {
				pv.draft = ""
				pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
				if slices.Equal(pv.attachments, atts) {
					pv.attachments = nil
				}
				if slices.Equal(pv.media, media) {
					pv.media = nil
				}
				if slices.Equal(pv.selectedSkills, skills) {
					pv.selectedSkills = nil
				}
				if slices.Equal(pv.mentions, origMentions) {
					pv.mentions = nil
				}
				pv.resetComposerTransientState()
				a.syncComposerDraftForPane(wl.Blocks[parentBlockID], pv)
				a.flushComposerDraftsNow()
			}
		} else if !hasInput {
			recordOpenFailure("parent_view_changed", sess.ID, nil)
			a.agentDiscardUnusedSideChat(sess.ID)
		}
		a.invalidateAllWindows()
	}
	apply := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.translation().InheritSessionOverride(parentSessionID, sess.ID)
		}
		if !hasInput {
			startFinished(sess, nil)
			return
		}
		startTurn := func(sendPrompt string) {
			a.submitAgentTurn(agentTurnSubmitRequest{
				SessionID: sess.ID, Prompt: sendPrompt,
				Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
				Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
				OnStart: func(err error) { startFinished(sess, err) },
			})
		}
		if sess.ID != "" && a.translation().EnabledFor(sess.ID, sess.EffectiveEngine()) {
			trIn := translationui.BeforeSendInput{ServerID: sid, SessionID: sess.ID, Engine: sess.EffectiveEngine(), Prompt: prompt}
			run := func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				res, err := a.translation().RunBeforeSend(ctx, trIn)
				a.translation().PostUIUpdate(func() {
					if err != nil {
						startFinished(sess, err)
						return
					}
					a.translation().RecordPendingUser(sess.ID, "", res.SentPrompt, res.UserOverlay, res.ExtraContext)
					startTurn(res.SentPrompt)
				})
			}
			if a.winLifecycle.runtimeReady {
				go run()
			} else {
				run()
			}
			return
		}
		startTurn(prompt)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSideChatOpTimeout)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				recordOpenFailure("connection_changed", out.Session.ID, err)
				a.finishAgentPendingOp(key)
				return
			}
			if err != nil {
				recordOpenFailure("create", "", err)
				a.finishAgentPendingOp(key)
				restoreComposerDraft()
				a.shell().QueueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			apply(out.Session, out.Index)
		})
	})
}

func (a *app) agentCreateSideChatAndStartTurn(req agentSideChatTurnReq) {
	blockID, prompt, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions :=
		req.blockID, req.prompt, req.model, req.effort, req.sandboxMode, req.serviceTier, req.atts, req.media, req.skills, req.mentions
	blk := a.findBlockIncludingHidden(blockID)
	if !isDraftSideChatBlock(blk) {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creating.creatingSession {
		return
	}
	tx := a.msg()
	parent, ok := a.agentFindSession(blk.OwnerSessionID)
	if !ok || parent.ArchivedAt != nil {
		cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
		restoreAgentFailedDraft(pv, a.translation().UserOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, agentchat.CleanSkills(skills), agentchat.PruneMentions(prompt, mentions))
		a.shell().ActionBlockedToast(tx.AgentSideChatFleeting(), tx.AgentSideChatParentMissing())
		a.invalidateAllWindows()
		return
	}
	if reason := a.agentSideChatDisabledReasonForSession(tx, parent, true); reason != "" {
		cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
		restoreAgentFailedDraft(pv, a.translation().UserOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, agentchat.CleanSkills(skills), agentchat.PruneMentions(prompt, mentions))
		a.shell().ActionBlockedToast(tx.AgentSideChatFleeting(), reason)
		a.invalidateAllWindows()
		return
	}
	cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
	cleanSkills := agentchat.CleanSkills(skills)
	cleanMentions := agentchat.PruneMentions(prompt, mentions)
	optItem := a.newOptimisticAgentUserItem(prompt, strings.TrimSpace(prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)

	pv.creating.creatingSession = true
	pv.creating.creatingProjectID = parent.ProjectID
	pv.creating.creatingModel = model
	pv.creating.creatingEffort = effort
	pv.creating.creatingSandbox = sandboxMode
	pv.creating.creatingSessionView = &agentSessionView{
		status: "running",
		items:  []*agentRenderItem{optItem},
		hydration: agentSessionHydrateState{
			hydrated: true,
		},
	}
	pv.creating.creatingSessionView.indexRenderItem(optItem)
	pv.creating.pinnedBottom = true
	pv.scrollAnchor.holdScrollFrames = 0
	pv.scroll.Y = math.MaxFloat32
	a.invalidateAllWindows()

	opts := agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
	}
	sid, _ := splitServerEntityID(parent.ID)
	failCreate := func(err error) {
		pv.creating.creatingSession = false
		pv.creating.creatingSessionView = nil
		restoreAgentFailedDraft(pv, a.translation().UserOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
		if err != nil {
			a.shell().QueueErrorToast(err)
		}
		a.invalidateAllWindows()
	}
	bindAndStart := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.translation().InheritSessionOverride(parent.ID, sess.ID)
		}
		pv.creating.creatingSession = false
		pv.creating.creatingSessionView = nil
		liveBlk := a.findBlockIncludingHidden(blockID)
		if liveBlk == nil {
			a.agentDiscardUnusedSideChat(sess.ID)
			a.invalidateAllWindows()
			return
		}
		sv := a.agent.ensureSessionView(sess.ID)
		sv.hydration.hydrated = true
		sv.hydration.needsHydrate = false
		if liveBlk.SessionID == "" {
			liveBlk.SessionID = sess.ID
			if rpID := a.rightPanelOwningSubBlock(blockID); rpID != "" {
				if rp := a.paneMaps.rightPanels[rpID]; rp != nil {
					for _, s := range rp.surfaces {
						if s.SubBlockID == blockID && strings.TrimSpace(sess.Title) != "" {
							s.Title = strings.TrimSpace(sess.Title)
							break
						}
					}
				}
			}
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
		}
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID: sess.ID, BlockID: blockID, Prompt: prompt,
			Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, PrebuiltOpt: optItem,
			OnStart: func(err error) {
				if err != nil && !errors.Is(err, context.Canceled) {
					if curBlk := a.findBlockIncludingHidden(blockID); curBlk != nil && curBlk.SessionID == sess.ID {
						curBlk.SessionID = ""
					}
					a.agentDiscardUnusedSideChat(sess.ID)
					a.invalidateAllWindows()
				}
			},
		})
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSideChatOpTimeout)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				failCreate(nil)
				return
			}
			if err != nil {
				failCreate(err)
				return
			}
			bindAndStart(out.Session, out.Index)
		})
	})
}
