package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"math"
	"slices"
	"strings"
	"time"
)

type agentQueueDeckUIState struct {
	seenClosed     bool
	openPrimed     bool
	animOut        bool
	snap           []agentsvc.QueuedTurn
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

func cloneAgentQueuedTurn(qt agentsvc.QueuedTurn) agentsvc.QueuedTurn {
	qt.Attachments = cloneAgentStrings(qt.Attachments)
	qt.Media = cloneAgentMedia(qt.Media)
	qt.Skills = cloneAgentSkills(qt.Skills)
	qt.Mentions = cloneAgentMentions(qt.Mentions)
	return qt
}

func cloneAgentQueuedTurns(list []agentsvc.QueuedTurn) []agentsvc.QueuedTurn {
	if len(list) == 0 {
		return nil
	}
	out := make([]agentsvc.QueuedTurn, len(list))
	for i, qt := range list {
		out[i] = cloneAgentQueuedTurn(qt)
	}
	return out
}

func isOptimisticQueueID(id string) bool {
	return strings.HasPrefix(id, "opt-queue-")
}

func agentQueuedTurnsEqual(a, b []agentsvc.QueuedTurn) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Prompt != b[i].Prompt ||
			a[i].ScheduledTaskID != b[i].ScheduledTaskID ||
			a[i].FreshContext != b[i].FreshContext ||
			len(a[i].Attachments) != len(b[i].Attachments) ||
			len(a[i].Media) != len(b[i].Media) ||
			len(a[i].Skills) != len(b[i].Skills) ||
			len(a[i].Mentions) != len(b[i].Mentions) {
			return false
		}
	}
	return true
}

// mergeServerQueuedTurns reconciles authoritative daemon queue items while keeping any
// still-in-flight local optimistic entries ("opt-queue-*") appended at the tail.
func mergeServerQueuedTurns(cur, incoming []agentsvc.QueuedTurn) []agentsvc.QueuedTurn {
	merged := cloneAgentQueuedTurns(incoming)
	for _, item := range cur {
		if isOptimisticQueueID(item.ID) {
			merged = append(merged, cloneAgentQueuedTurn(item))
		}
	}
	return merged
}

func (sv *agentSessionView) reconcileQueuedTurnSnapshot(since uint64, items []agentsvc.QueuedTurn) {
	// RPC completion can reach the UI after a newer queue event.
	if sv.schedUI.queueEventSeq == since {
		sv.schedUI.queuedTurns = mergeServerQueuedTurns(sv.schedUI.queuedTurns, items)
	}
}

func removeQueuedTurnByID(list []agentsvc.QueuedTurn, id string) ([]agentsvc.QueuedTurn, agentsvc.QueuedTurn, bool) {
	for i, qt := range list {
		if qt.ID == id {
			removed := cloneAgentQueuedTurn(qt)
			next := slices.Delete(slices.Clone(list), i, i+1)
			if len(next) == 0 {
				next = nil
			}
			return next, removed, true
		}
	}
	return list, agentsvc.QueuedTurn{}, false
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

func (a *app) applyAgentQueueSessionEvent(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	switch ev.Type {
	case "queue_updated":
		sv.schedUI.queueEventSeq++
		if merged := mergeServerQueuedTurns(sv.schedUI.queuedTurns, ev.QueuedTurns); !agentQueuedTurnsEqual(sv.schedUI.queuedTurns, merged) {
			sv.schedUI.queuedTurns = merged
			sv.contentSeq++
		}
		return true

	case "queued_turn_dispatched":
		sv.schedUI.queueEventSeq++
		sv.schedUI.queuedTurns = mergeServerQueuedTurns(sv.schedUI.queuedTurns, ev.QueuedTurns)
		sv.promptSuggestion = nil
		sv.clearTurnError()
		sv.interrupted = false
		sv.status = "running"
		a.setAgentSessionStatus(ev.SessionID, "running", "")
		optID := ev.ItemID
		if optID == "" {
			a.agent.localOptimistic++
			optID = fmt.Sprintf("optimistic-queued-%d", a.agent.localOptimistic)
		}
		if findAgentItemByOptKey(sv, optID) == nil && sv.lookupRenderItem("", optID) == nil {
			prompt := ev.Text
			var atts []string
			var media []agentsvc.MediaInput
			var skills []agentsvc.SkillInput
			var mentions []agentsvc.MentionInput
			if ev.Item != nil {
				if prompt == "" {
					prompt = ev.Item.Text
				}
				atts = cloneAgentStrings(ev.Item.Attachments)
				media = cloneAgentMedia(ev.Item.Media)
				skills = cloneAgentSkills(ev.Item.Skills)
				mentions = cloneAgentMentions(ev.Item.Mentions)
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
				uiKey:       optID,
				Kind:        "user",
				Text:        optText,
				Status:      "completed",
				Completed:   true,
				SentAtMs:    time.Now().UnixMilli(),
				Attachments: atts,
				Media:       media,
				Skills:      skills,
				Mentions:    mentions,
				optimistic:  true,
			}
			sv.items = append(sv.items, optItem)
			sv.indexRenderItem(optItem)
		}
		sv.contentSeq++
		return true

	case "queued_turn_failed":
		sv.schedUI.queueEventSeq++
		sv.schedUI.queuedTurns = mergeServerQueuedTurns(sv.schedUI.queuedTurns, ev.QueuedTurns)
		if ev.ItemID != "" {
			removeUnacceptedOptimisticAgentItem(sv, ev.ItemID)
		}
		if ev.Error != "" {
			sv.setTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
		}
		sv.status = "error"
		a.setAgentSessionStatus(ev.SessionID, "error", ev.Error)
		sv.contentSeq++
		return true
	case "goal_command_completed":
		a.finishAgentGoalCommand(ev.SessionID, ev.Text, sv)
		return true
	}
	return false
}

func (a *app) agentEnqueueTurn(
	blockID, sessionID, prompt, model, effort, sandboxMode, serviceTier string,
	attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput,
	priority bool,
) {
	a.agentEnqueueTurnWithEngine(blockID, sessionID, prompt, "", model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, priority)
}

func (a *app) agentEnqueueTurnWithEngine(
	blockID, sessionID, prompt, engine, model, effort, sandboxMode, serviceTier string,
	attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput,
	priority bool,
) {
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentCleanSkills(skills)
	cleanMentions := agentPruneMentions(prompt, mentions)
	engine = strings.TrimSpace(engine)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.promptSuggestion = nil

	a.agent.localOptimistic++
	optQueueID := fmt.Sprintf("opt-queue-%d", a.agent.localOptimistic)
	optQT := agentsvc.QueuedTurn{
		ID:              optQueueID,
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          prompt,
		Engine:          engine,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		Attachments:     cloneAgentStrings(atts),
		Media:           cloneAgentMedia(cleanMedia),
		Skills:          cloneAgentSkills(cleanSkills),
		Mentions:        cloneAgentMentions(cleanMentions),
		Priority:        priority,
	}
	if priority {
		sv.schedUI.queuedTurns = append([]agentsvc.QueuedTurn{optQT}, sv.schedUI.queuedTurns...)
	} else {
		sv.schedUI.queuedTurns = append(sv.schedUI.queuedTurns, optQT)
	}
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.draft = ""
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientState()
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			a.clearPersistedComposerDraftForPane(blk, pv)
		} else {
			a.clearPersistedComposerDraftByKey(agentSessionDraftKey(sessionID))
		}
	} else {
		a.clearPersistedComposerDraftByKey(agentSessionDraftKey(sessionID))
	}
	a.invalidateAllWindows()

	if uOv := a.consumePendingUserOverlay(sessionID, blockID, prompt); uOv != nil {
		a.recordQueuedUserOverlay(sessionID, prompt, uOv)
		a.persistTranslationOverlayAsync(sessionID, "", a.userOverlayContentHash(uOv, prompt), *uOv)
	}
	queueExtraCtx := a.consumePendingExtraContext(sessionID, blockID)
	opts := agentsvc.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          prompt,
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
		ExtraContext:    queueExtraCtx,
	}

	queueEventSeq := sv.schedUI.queueEventSeq
	reconcileAck := func(res agentsvc.EnqueueTurnResult, err error) {
		var pendingAction string
		var pendingBlockID string
		if sv.schedUI.optQueueActions != nil {
			pendingAction = sv.schedUI.optQueueActions[optQueueID]
			delete(sv.schedUI.optQueueActions, optQueueID)
		}
		if sv.schedUI.optQueueActionBlock != nil {
			pendingBlockID = sv.schedUI.optQueueActionBlock[optQueueID]
			delete(sv.schedUI.optQueueActionBlock, optQueueID)
		}
		if pendingBlockID == "" {
			pendingBlockID = blockID
		}
		sv.schedUI.queuedTurns, _, _ = removeQueuedTurnByID(sv.schedUI.queuedTurns, optQueueID)

		if err != nil {
			if pendingAction != "remove" && pendingAction != "edit" {
				a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
			}
			sv.setTurnError(a.formatAppError(err), "", "")
			sv.contentSeq++
			a.invalidateAllWindows()
			return
		}

		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.Dispatched {
			a.agentInsertDispatchedQueueOptimisticItem(sv, sessionID, res.TurnID, optQT)
			a.invalidateAllWindows()
			return
		}

		sv.contentSeq++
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
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var res agentsvc.EnqueueTurnResult
		err := stageErr
		if err == nil {
			wireOpts := opts
			wireOpts.Attachments = wireAtts
			wireOpts.Media = wireMedia
			var sentGen uint64
			_, sentGen, err = a.callAgentRPCWithGeneration(ctx, sid, "agent.turn.enqueue", wireOpts, &res)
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

func (a *app) agentInsertDispatchedQueueOptimisticItem(sv *agentSessionView, sessionID, turnID string, qt agentsvc.QueuedTurn) {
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
	sv.clearTurnError()
	sv.interrupted = false
	sv.status = "running"
	if turnID != "" {
		sv.activeTurnID = turnID
	}
	a.setAgentSessionStatus(sessionID, "running", "")
	optItem := &agentRenderItem{
		ID:          optID,
		uiKey:       optID,
		TurnID:      turnID,
		Kind:        "user",
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: cloneAgentStrings(qt.Attachments),
		Media:       cloneAgentMedia(qt.Media),
		Skills:      cloneAgentSkills(qt.Skills),
		Mentions:    cloneAgentMentions(qt.Mentions),
		optimistic:  true,
	}
	if uOv := a.lookupQueuedUserOverlay(sessionID, optText); uOv != nil {
		optItem.ExtensionOverlays = map[string]*agentsvc.TurnItemOverlay{translationPluginID: uOv}
	}
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++
}

func (a *app) agentMoveQueuedTurn(sessionID, queueID, targetID string, before bool) {
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.queue.move", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
			"target_id":  targetID,
			"before":     before,
		}, nil)
		if err != nil {
			a.agentRunMain(func() {
				if a.serverGenFor(sid) == gen {
					a.queueErrorToast(err)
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
		if sv.schedUI.optQueueActions == nil {
			sv.schedUI.optQueueActions = make(map[string]string)
		}
		sv.schedUI.optQueueActions[queueID] = "remove"
		sv.schedUI.queuedTurns, _, _ = removeQueuedTurnByID(sv.schedUI.queuedTurns, queueID)
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	var removed agentsvc.QueuedTurn
	var ok bool
	sv.schedUI.queuedTurns, removed, ok = removeQueuedTurnByID(sv.schedUI.queuedTurns, queueID)
	if !ok {
		return
	}
	sv.contentSeq++
	a.invalidateAllWindows()

	queueEventSeq := sv.schedUI.queueEventSeq
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			QueuedTurns []agentsvc.QueuedTurn `json:"queued_turns"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.queue.remove", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				sv.schedUI.queuedTurns = append([]agentsvc.QueuedTurn{removed}, sv.schedUI.queuedTurns...)
				sv.setTurnError(a.formatAppError(err), "", "")
			} else {
				sv.reconcileQueuedTurnSnapshot(queueEventSeq, out.QueuedTurns)
			}
			sv.contentSeq++
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentEditQueuedTurn(c *ui.Context, blockID, sessionID, queueID string) {
	if blockID == "" || sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	var target *agentsvc.QueuedTurn
	for i := range sv.schedUI.queuedTurns {
		if sv.schedUI.queuedTurns[i].ID == queueID {
			cp := cloneAgentQueuedTurn(sv.schedUI.queuedTurns[i])
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.schedUI.optQueueActions == nil {
			sv.schedUI.optQueueActions = make(map[string]string)
		}
		sv.schedUI.optQueueActions[queueID] = "edit"
		sv.schedUI.queuedTurns, _, _ = removeQueuedTurnByID(sv.schedUI.queuedTurns, queueID)
		sv.contentSeq++
	} else {
		a.agentRemoveQueuedTurn(sessionID, queueID)
	}

	pv := a.agent.ensurePaneView(blockID)
	editPrompt := a.userOriginalPromptForSent(sessionID, blockID, target.Prompt)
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
	pv.media = append(pv.media, cloneAgentMedia(target.Media)...)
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
	if sv.schedUI.queueOpInFlight != nil && sv.schedUI.queueOpInFlight[queueID] {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.schedUI.optQueueActions == nil {
			sv.schedUI.optQueueActions = make(map[string]string)
		}
		if sv.schedUI.optQueueActionBlock == nil {
			sv.schedUI.optQueueActionBlock = make(map[string]string)
		}
		sv.schedUI.optQueueActions[queueID] = "steer"
		sv.schedUI.optQueueActionBlock[queueID] = blockID
		return
	}

	origIdx := -1
	var qt agentsvc.QueuedTurn
	for i, item := range sv.schedUI.queuedTurns {
		if item.ID == queueID {
			origIdx = i
			qt = cloneAgentQueuedTurn(item)
			break
		}
	}
	if origIdx < 0 {
		return
	}
	if sv.schedUI.queueOpInFlight == nil {
		sv.schedUI.queueOpInFlight = make(map[string]bool)
	}
	sv.schedUI.queueOpInFlight[queueID] = true

	sess, hasSess := a.agentFindSession(sessionID)
	wasRunning := (hasSess && sess.Status == "running") || sv.status == "running"

	sv.schedUI.queuedTurns = slices.Delete(slices.Clone(sv.schedUI.queuedTurns), origIdx, origIdx+1)
	if len(sv.schedUI.queuedTurns) == 0 {
		sv.schedUI.queuedTurns = nil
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
		agentsvc.NormalizeEngine(qt.Engine) != sess.EffectiveEngine()
	phase := ""
	turnID := ""
	if wasRunning && !isCrossEngine {
		phase = "steer"
		turnID = sv.activeTurnID
	} else if !wasRunning {
		sv.status = "running"
		sv.interrupted = false
		a.setAgentSessionStatus(sessionID, "running", "")
	}
	sv.clearTurnError()
	optItem := &agentRenderItem{
		ID:          optID,
		uiKey:       optID,
		TurnID:      turnID,
		Kind:        "user",
		Phase:       phase,
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: cloneAgentStrings(qt.Attachments),
		Media:       cloneAgentMedia(qt.Media),
		Skills:      cloneAgentSkills(qt.Skills),
		Mentions:    cloneAgentMentions(qt.Mentions),
		optimistic:  true,
	}
	if uOv := a.lookupQueuedUserOverlay(sessionID, optText); uOv != nil {
		optItem.ExtensionOverlays = map[string]*agentsvc.TurnItemOverlay{translationPluginID: uOv}
	}
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = true
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
	}
	a.invalidateAllWindows()

	queueEventSeq := sv.schedUI.queueEventSeq
	reconcileResult := func(res agentsvc.SteerQueuedTurnResult, err error) {
		delete(sv.schedUI.queueOpInFlight, queueID)
		if err != nil {
			removeUnacceptedOptimisticAgentItem(sv, optID)
			insertAt := min(origIdx, len(sv.schedUI.queuedTurns))
			hasAlready := false
			for _, cur := range sv.schedUI.queuedTurns {
				if cur.ID == qt.ID {
					hasAlready = true
					break
				}
			}
			if !hasAlready {
				sv.schedUI.queuedTurns = slices.Insert(slices.Clone(sv.schedUI.queuedTurns), insertAt, qt)
			}
			sv.setTurnError(a.formatAppError(err), "", "")
			if !wasRunning {
				sv.status = "error"
				a.setAgentSessionStatus(sessionID, "error", sv.turnError)
			}
			sv.contentSeq++
			a.invalidateAllWindows()
			return
		}
		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.TurnID != "" {
			sv.activeTurnID = res.TurnID
		}
		if res.Session.Status != "" {
			sv.status = res.Session.Status
			a.setAgentSessionStatus(sessionID, res.Session.Status, res.Session.LastError)
		}
		if it := findAgentItemByOptKey(sv, optID); it != nil {
			oldTurnID := it.TurnID
			if !res.Steered && it.Phase == "steer" {
				it.Phase = ""
				sv.contentSeq++
			}
			if res.TurnID != "" && it.TurnID != res.TurnID {
				sv.unindexRenderItemID(oldTurnID, it.ID)
				it.TurnID = res.TurnID
				sv.indexRenderItem(it)
				sv.contentSeq++
			}
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var res agentsvc.SteerQueuedTurnResult
		_, sentGen, err := a.callAgentRPCWithGeneration(ctx, sid, "agent.turn.queue.steer", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &res)
		if sid != localServerID {
			gen = sentGen
		}
		a.agentRunMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				delete(sv.schedUI.queueOpInFlight, queueID)
				return
			}
			reconcileResult(res, err)
		})
	})
}
