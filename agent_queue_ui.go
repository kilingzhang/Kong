package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"math"
	"slices"
	"strings"
	"time"
)

type agentQueueDeckUIState struct {
	seenClosed     bool
	openPrimed     bool
	animOut        bool
	snap           []agentproto.QueuedTurn
	snapRun        bool
	lastH          float32
	mobileExpanded bool
	prevKBOpen     bool
}

type agentQueueDrag struct {
	blockID   string
	sessionID string
	queueID   string
}

func isOptimisticQueueID(id string) bool {
	return strings.HasPrefix(id, "opt-queue-")
}

func (sv *agentSessionView) reconcileQueuedTurnSnapshot(since uint64, items []agentproto.QueuedTurn) {
	// RPC completion can reach the UI after a newer queue event.
	if sv.Sched.QueueEventSeq == since {
		sv.Sched.QueuedTurns = agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, items)
	}
}

func removeQueuedTurnByID(list []agentproto.QueuedTurn, id string) ([]agentproto.QueuedTurn, agentproto.QueuedTurn, bool) {
	for i, qt := range list {
		if qt.ID == id {
			removed := agentchat.CloneQueuedTurn(qt)
			next := slices.Delete(slices.Clone(list), i, i+1)
			if len(next) == 0 {
				next = nil
			}
			return next, removed, true
		}
	}
	return list, agentproto.QueuedTurn{}, false
}

func (a *app) getAgentQueueDeckState(blockID string, create bool) *agentQueueDeckUIState {
	if blockID == "" {
		return nil
	}
	if a.agent.queueDecks == nil {
		if !create {
			return nil
		}
		a.agent.queueDecks = make(map[string]*agentQueueDeckUIState)
	}
	st := a.agent.queueDecks[blockID]
	if st == nil && create {
		st = &agentQueueDeckUIState{seenClosed: true}
		a.agent.queueDecks[blockID] = st
	}
	return st
}

func (a *app) applyAgentQueueSessionEvent(sv *agentSessionView, ev agentproto.SessionEvent) bool {
	if sv == nil {
		return false
	}
	switch ev.Type {
	case "queue_updated":
		sv.Sched.QueueEventSeq++
		if merged := agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, ev.QueuedTurns); !agentchat.QueuedTurnsEqual(sv.Sched.QueuedTurns, merged) {
			sv.Sched.QueuedTurns = merged
			sv.ContentSeq++
		}
		return true

	case "queued_turn_dispatched":
		sv.Sched.QueueEventSeq++
		sv.Sched.QueuedTurns = agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, ev.QueuedTurns)
		sv.PromptSuggestion = nil
		sv.ClearTurnError()
		sv.Interrupted = false
		sv.Status = "running"
		a.setAgentSessionStatus(ev.SessionID, "running", "")
		optID := ev.ItemID
		if optID == "" {
			a.agent.localOptimistic++
			optID = fmt.Sprintf("optimistic-queued-%d", a.agent.localOptimistic)
		}
		if findAgentItemByOptKey(sv, optID) == nil && sv.LookupRenderItem("", optID) == nil {
			prompt := ev.Text
			var atts []string
			var media []agentproto.MediaInput
			var skills []agentproto.SkillInput
			var mentions []agentproto.MentionInput
			if ev.Item != nil {
				if prompt == "" {
					prompt = ev.Item.Text
				}
				atts = agentchat.CloneStrings(ev.Item.Attachments)
				media = agentchat.CloneMedia(ev.Item.Media)
				skills = agentchat.CloneSkills(ev.Item.Skills)
				mentions = agentchat.CloneMentions(ev.Item.Mentions)
			}
			sess, _ := a.agentFindSession(ev.SessionID)
			if prompt != "" {
				prompt = agentUserMessageText(prompt, sess)
			}
			optText := prompt
			if strings.TrimSpace(prompt) == "" {
				if label := agentOptimisticMediaLabel("", media, atts); label != "" {
					optText = label
				}
			}
			optItem := &agentRenderItem{
				ID:          optID,
				UIKey:       optID,
				Kind:        "user",
				Text:        optText,
				Status:      "completed",
				Completed:   true,
				SentAtMs:    time.Now().UnixMilli(),
				Attachments: atts,
				Media:       media,
				Skills:      skills,
				Mentions:    mentions,
				Optimistic:  true,
			}
			sv.Items = append(sv.Items, optItem)
			sv.IndexRenderItem(optItem)
		}
		sv.ContentSeq++
		return true

	case "queued_turn_failed":
		sv.Sched.QueueEventSeq++
		sv.Sched.QueuedTurns = agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, ev.QueuedTurns)
		if ev.ItemID != "" {
			removeUnacceptedOptimisticAgentItem(sv, ev.ItemID)
		}
		if ev.Error != "" {
			sv.SetTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
		}
		sv.Status = "error"
		a.setAgentSessionStatus(ev.SessionID, "error", ev.Error)
		sv.ContentSeq++
		return true
	case "goal_command_completed":
		a.finishAgentGoalCommand(ev.SessionID, ev.Text, sv)
		return true
	}
	return false
}

func (a *app) agentEnqueueTurn(req agentTurnEnqueueReq) {
	req.engine = ""
	a.agentEnqueueTurnWithEngine(req)
}

func (a *app) agentEnqueueTurnWithEngine(req agentTurnEnqueueReq) {
	blockID, sessionID, prompt, engine, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, priority :=
		req.blockID, req.sessionID, req.prompt, req.engine, req.model, req.effort, req.sandboxMode, req.serviceTier, req.attachments, req.media, req.skills, req.mentions, req.priority
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentchat.CleanSkills(skills)
	cleanMentions := agentchat.PruneMentions(prompt, mentions)
	engine = strings.TrimSpace(engine)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.PromptSuggestion = nil

	a.agent.localOptimistic++
	optQueueID := fmt.Sprintf("opt-queue-%d", a.agent.localOptimistic)
	optQT := agentproto.QueuedTurn{
		ID:              optQueueID,
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          prompt,
		Engine:          engine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		Attachments:     agentchat.CloneStrings(atts),
		Media:           agentchat.CloneMedia(cleanMedia),
		Skills:          agentchat.CloneSkills(cleanSkills),
		Mentions:        agentchat.CloneMentions(cleanMentions),
		Priority:        priority,
	}
	if priority {
		sv.Sched.QueuedTurns = append([]agentproto.QueuedTurn{optQT}, sv.Sched.QueuedTurns...)
	} else {
		sv.Sched.QueuedTurns = append(sv.Sched.QueuedTurns, optQT)
	}
	sv.ContentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.draft = ""
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientState()
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
			a.clearPersistedComposerDraftForPane(blk, pv)
		} else {
			a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
		}
	} else {
		a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
	}
	a.invalidateAllWindows()

	opts := agentproto.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          a.canonicalizeSessionReferences(prompt),
		Engine:          engine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		Attachments:     atts,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
		Priority:        priority,
		SkipTranslation: req.skipTranslation,
	}

	queueEventSeq := sv.Sched.QueueEventSeq
	reconcileAck := func(res agentproto.EnqueueTurnResult, err error) {
		var pendingAction string
		var pendingBlockID string
		if sv.Sched.OptQueueActions != nil {
			pendingAction = sv.Sched.OptQueueActions[optQueueID]
			delete(sv.Sched.OptQueueActions, optQueueID)
		}
		if sv.Sched.OptQueueActionBlock != nil {
			pendingBlockID = sv.Sched.OptQueueActionBlock[optQueueID]
			delete(sv.Sched.OptQueueActionBlock, optQueueID)
		}
		if pendingBlockID == "" {
			pendingBlockID = blockID
		}
		sv.Sched.QueuedTurns, _, _ = removeQueuedTurnByID(sv.Sched.QueuedTurns, optQueueID)

		if err != nil {
			if pendingAction != "remove" && pendingAction != "edit" {
				a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
			}
			a.recordFollowUpSendError(sv, blockID, prompt, false, err)
			a.invalidateAllWindows()
			return
		}

		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.Dispatched {
			a.agentInsertDispatchedQueueOptimisticItem(sv, sessionID, res.TurnID, optQT)
			a.invalidateAllWindows()
			return
		}

		sv.ContentSeq++
		if res.Queued != nil && res.Queued.ID != "" {
			switch pendingAction {
			case "remove", "edit":
				a.agentRemoveQueuedTurn(sessionID, res.Queued.ID)
				return
			case "steer":
				a.agentSteerQueuedTurn(pendingBlockID, sessionID, res.Queued.ID)
				return
			}
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	a.syncAgentAttachments()
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.gwMgr().RemoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.gwMgr().StageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var res agentproto.EnqueueTurnResult
		err := stageErr
		if err == nil {
			wireOpts := opts
			wireOpts.Attachments = wireAtts
			wireOpts.Media = wireMedia
			var sentGen uint64
			res, sentGen, err = a.chatPort().EnqueueOrSteerTurn(ctx, sid, wireOpts)
			if sid != localServerID {
				gen = sentGen
			}
		}
		a.agentRunMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && a.agent.sessions[sessionID] == sv {
					reconcileAck(res, err)
				}
				return
			}
			reconcileAck(res, err)
		})
	})
}

func (a *app) agentInsertDispatchedQueueOptimisticItem(sv *agentSessionView, sessionID, turnID string, qt agentproto.QueuedTurn) {
	if sv == nil {
		return
	}
	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-user-%d", a.agent.localOptimistic)
	optText := qt.Prompt
	if strings.TrimSpace(qt.Prompt) == "" {
		if label := agentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
			optText = label
		}
	}
	sv.ClearTurnError()
	sv.Interrupted = false
	sv.Status = "running"
	if turnID != "" {
		sv.ActiveTurnID = turnID
	}
	a.setAgentSessionStatus(sessionID, "running", "")
	optItem := &agentRenderItem{
		ID:          optID,
		UIKey:       optID,
		TurnID:      turnID,
		Kind:        "user",
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: agentchat.CloneStrings(qt.Attachments),
		Media:       agentchat.CloneMedia(qt.Media),
		Skills:      agentchat.CloneSkills(qt.Skills),
		Mentions:    agentchat.CloneMentions(qt.Mentions),
		Optimistic:  true,
	}
	sv.Items = append(sv.Items, optItem)
	sv.IndexRenderItem(optItem)
	sv.ContentSeq++
}

func (a *app) agentMoveQueuedTurn(sessionID, queueID, targetID string, before bool) {
	sid, _ := splitServerEntityID(sessionID)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.gwMgr().CallAgentRPC(ctx, sid, "agent.turn.queue.move", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
			"target_id":  targetID,
			"before":     before,
		}, nil)
		if err != nil {
			a.agentRunMain(func() {
				if a.gwMgr().ServerGenFor(sid) == gen {
					a.shell().QueueErrorToast(err)
				}
			})
		}
	})
}

func (a *app) agentRemoveQueuedTurn(sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if isOptimisticQueueID(queueID) {
		if sv.Sched.OptQueueActions == nil {
			sv.Sched.OptQueueActions = make(map[string]string)
		}
		sv.Sched.OptQueueActions[queueID] = "remove"
		sv.Sched.QueuedTurns, _, _ = removeQueuedTurnByID(sv.Sched.QueuedTurns, queueID)
		sv.ContentSeq++
		a.invalidateAllWindows()
		return
	}
	var removed agentproto.QueuedTurn
	var ok bool
	sv.Sched.QueuedTurns, removed, ok = removeQueuedTurnByID(sv.Sched.QueuedTurns, queueID)
	if !ok {
		return
	}
	sv.ContentSeq++
	a.invalidateAllWindows()

	queueEventSeq := sv.Sched.QueueEventSeq
	sid, _ := splitServerEntityID(sessionID)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			QueuedTurns []agentproto.QueuedTurn `json:"queued_turns"`
		}
		_, err := a.gwMgr().CallAgentRPC(ctx, sid, "agent.turn.queue.remove", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &out)
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				sv.Sched.QueuedTurns = append([]agentproto.QueuedTurn{removed}, sv.Sched.QueuedTurns...)
				sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
			} else {
				sv.reconcileQueuedTurnSnapshot(queueEventSeq, out.QueuedTurns)
			}
			sv.ContentSeq++
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentEditQueuedTurn(c *ui.Context, blockID, sessionID, queueID string) {
	if blockID == "" || sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	var target *agentproto.QueuedTurn
	for i := range sv.Sched.QueuedTurns {
		if sv.Sched.QueuedTurns[i].ID == queueID {
			cp := agentchat.CloneQueuedTurn(sv.Sched.QueuedTurns[i])
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.Sched.OptQueueActions == nil {
			sv.Sched.OptQueueActions = make(map[string]string)
		}
		sv.Sched.OptQueueActions[queueID] = "edit"
		sv.Sched.QueuedTurns, _, _ = removeQueuedTurnByID(sv.Sched.QueuedTurns, queueID)
		sv.ContentSeq++
	} else {
		a.agentRemoveQueuedTurn(sessionID, queueID)
	}

	pv := a.agent.ensurePaneView(blockID)
	editPrompt := a.translation().UserOriginalPromptForSent(sessionID, blockID, target.Prompt)
	nextDraft := editPrompt
	if strings.TrimSpace(pv.draft) != "" && strings.TrimSpace(editPrompt) != "" {
		nextDraft = strings.TrimRight(pv.draft, "\n") + "\n" + editPrompt
	} else if strings.TrimSpace(pv.draft) != "" {
		nextDraft = pv.draft
	}
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: nextDraft}
	for _, att := range target.Attachments {
		if !slices.Contains(pv.attachments, att) {
			pv.attachments = append(pv.attachments, att)
		}
	}
	pv.media = append(pv.media, agentchat.CloneMedia(target.Media)...)
	for _, sk := range target.Skills {
		exists := false
		for _, cur := range pv.selectedSkills {
			if cur.Path == sk.Path && cur.Name == sk.Name {
				exists = true
				break
			}
		}
		if !exists {
			pv.selectedSkills = append(pv.selectedSkills, sk)
		}
	}
	for _, mn := range target.Mentions {
		exists := false
		for _, cur := range pv.mentions {
			if cur.Path == mn.Path && cur.Name == mn.Name {
				exists = true
				break
			}
		}
		if !exists {
			pv.mentions = append(pv.mentions, mn)
		}
	}
	if c != nil {
		pv.compFocus.composerHandle.Focus(c)
	}
	a.invalidateAllWindows()
}

func (a *app) agentSteerQueuedTurn(blockID, sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.Sched.QueueOpInFlight != nil && sv.Sched.QueueOpInFlight[queueID] {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.Sched.OptQueueActions == nil {
			sv.Sched.OptQueueActions = make(map[string]string)
		}
		if sv.Sched.OptQueueActionBlock == nil {
			sv.Sched.OptQueueActionBlock = make(map[string]string)
		}
		sv.Sched.OptQueueActions[queueID] = "steer"
		sv.Sched.OptQueueActionBlock[queueID] = blockID
		return
	}

	origIdx := -1
	var qt agentproto.QueuedTurn
	for i, item := range sv.Sched.QueuedTurns {
		if item.ID == queueID {
			origIdx = i
			qt = agentchat.CloneQueuedTurn(item)
			break
		}
	}
	if origIdx < 0 {
		return
	}
	if sv.Sched.QueueOpInFlight == nil {
		sv.Sched.QueueOpInFlight = make(map[string]bool)
	}
	sv.Sched.QueueOpInFlight[queueID] = true

	sess, hasSess := a.agentFindSession(sessionID)
	wasRunning := (hasSess && sess.Status == "running") || sv.Status == "running"

	sv.Sched.QueuedTurns = slices.Delete(slices.Clone(sv.Sched.QueuedTurns), origIdx, origIdx+1)
	if len(sv.Sched.QueuedTurns) == 0 {
		sv.Sched.QueuedTurns = nil
	}

	optText := qt.Prompt
	if strings.TrimSpace(qt.Prompt) == "" {
		if label := agentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
			optText = label
		}
	}
	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-steer-%d", a.agent.localOptimistic)
	isCrossEngine := strings.TrimSpace(qt.Engine) != "" && hasSess &&
		agentproto.NormalizeEngine(qt.Engine) != sess.EffectiveEngine()
	phase := ""
	turnID := ""
	if wasRunning && !isCrossEngine {
		phase = "steer"
		turnID = sv.ActiveTurnID
	} else if !wasRunning {
		sv.Status = "running"
		sv.Interrupted = false
		a.setAgentSessionStatus(sessionID, "running", "")
	}
	sv.ClearTurnError()
	optItem := &agentRenderItem{
		ID:          optID,
		UIKey:       optID,
		TurnID:      turnID,
		Kind:        "user",
		Phase:       phase,
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: agentchat.CloneStrings(qt.Attachments),
		Media:       agentchat.CloneMedia(qt.Media),
		Skills:      agentchat.CloneSkills(qt.Skills),
		Mentions:    agentchat.CloneMentions(qt.Mentions),
		Optimistic:  true,
	}
	sv.Items = append(sv.Items, optItem)
	sv.IndexRenderItem(optItem)
	sv.ContentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
	}
	a.invalidateAllWindows()

	queueEventSeq := sv.Sched.QueueEventSeq
	reconcileResult := func(res agentproto.SteerQueuedTurnResult, err error) {
		delete(sv.Sched.QueueOpInFlight, queueID)
		if err != nil {
			removeUnacceptedOptimisticAgentItem(sv, optID)
			insertAt := min(origIdx, len(sv.Sched.QueuedTurns))
			hasAlready := false
			for _, cur := range sv.Sched.QueuedTurns {
				if cur.ID == qt.ID {
					hasAlready = true
					break
				}
			}
			if !hasAlready {
				sv.Sched.QueuedTurns = slices.Insert(slices.Clone(sv.Sched.QueuedTurns), insertAt, qt)
			}
			sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
			if !wasRunning {
				sv.Status = "error"
				a.setAgentSessionStatus(sessionID, "error", sv.TurnError)
			}
			sv.ContentSeq++
			a.invalidateAllWindows()
			return
		}
		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.TurnID != "" {
			sv.ActiveTurnID = res.TurnID
		}
		if res.Session.Status != "" {
			sv.Status = res.Session.Status
			a.setAgentSessionStatus(sessionID, res.Session.Status, res.Session.LastError)
		}
		if it := findAgentItemByOptKey(sv, optID); it != nil {
			oldTurnID := it.TurnID
			if !res.Steered && it.Phase == "steer" {
				it.Phase = ""
				sv.ContentSeq++
			}
			if res.TurnID != "" && it.TurnID != res.TurnID {
				sv.UnindexRenderItemID(oldTurnID, it.ID)
				it.TurnID = res.TurnID
				sv.IndexRenderItem(it)
				sv.ContentSeq++
			}
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	a.syncAgentAttachments()
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var res agentproto.SteerQueuedTurnResult
		_, sentGen, err := a.gwMgr().CallAgentRPCWithGeneration(ctx, sid, "agent.turn.queue.steer", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &res)
		if sid != localServerID {
			gen = sentGen
		}
		a.agentRunMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				delete(sv.Sched.QueueOpInFlight, queueID)
				return
			}
			reconcileResult(res, err)
		})
	})
}
