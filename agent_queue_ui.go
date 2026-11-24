package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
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
	if sv.queueEventSeq == since {
		sv.queuedTurns = mergeServerQueuedTurns(sv.queuedTurns, items)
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
		sv.queueEventSeq++
		if merged := mergeServerQueuedTurns(sv.queuedTurns, ev.QueuedTurns); !agentQueuedTurnsEqual(sv.queuedTurns, merged) {
			sv.queuedTurns = merged
			sv.contentSeq++
		}
		return true

	case "queued_turn_dispatched":
		sv.queueEventSeq++
		sv.queuedTurns = mergeServerQueuedTurns(sv.queuedTurns, ev.QueuedTurns)
		sv.promptSuggestion = nil
		sv.turnError = ""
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
		sv.queueEventSeq++
		sv.queuedTurns = mergeServerQueuedTurns(sv.queuedTurns, ev.QueuedTurns)
		if ev.ItemID != "" {
			removeUnacceptedOptimisticAgentItem(sv, ev.ItemID)
		}
		if ev.Error != "" {
			sv.turnError = ev.Error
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
		sv.queuedTurns = append([]agentsvc.QueuedTurn{optQT}, sv.queuedTurns...)
	} else {
		sv.queuedTurns = append(sv.queuedTurns, optQT)
	}
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.draft = ""
		pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientM2()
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

	queueEventSeq := sv.queueEventSeq
	reconcileAck := func(res agentsvc.EnqueueTurnResult, err error) {
		var pendingAction string
		var pendingBlockID string
		if sv.optQueueActions != nil {
			pendingAction = sv.optQueueActions[optQueueID]
			delete(sv.optQueueActions, optQueueID)
		}
		if sv.optQueueActionBlock != nil {
			pendingBlockID = sv.optQueueActionBlock[optQueueID]
			delete(sv.optQueueActionBlock, optQueueID)
		}
		if pendingBlockID == "" {
			pendingBlockID = blockID
		}
		sv.queuedTurns, _, _ = removeQueuedTurnByID(sv.queuedTurns, optQueueID)

		if err != nil {
			if pendingAction != "remove" && pendingAction != "edit" {
				a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
			}
			sv.turnError = a.formatAppError(err)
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
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				res, err := svc.EnqueueTurn(context.Background(), opts)
				finish := func() {
					reconcileAck(res, err)
					a.recordLocalAgentIndex(svc.Index())
				}
				if a.runtimeReady {
					mygo.RunOnMain(finish)
				} else {
					finish()
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		}
		return
	}

	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	go func() {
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
		mygo.RunOnMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && a.agent.sessions[sessionID] == sv {
					reconcileAck(res, err)
				}
				return
			}
			reconcileAck(res, err)
		})
	}()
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
	sv.turnError = ""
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
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if !a.runtimeReady {
				a.queueErrorToast(svc.MoveQueuedTurn(sessionID, queueID, targetID, before))
				return
			}
			go func() {
				if err := svc.MoveQueuedTurn(sessionID, queueID, targetID, before); err != nil {
					mygo.RunOnMain(func() { a.queueErrorToast(err) })
				}
			}()
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.queue.move", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
			"target_id":  targetID,
			"before":     before,
		}, nil)
		if err != nil {
			mygo.RunOnMain(func() {
				if a.serverGenFor(sid) == gen {
					a.queueErrorToast(err)
				}
			})
		}
	}()
}

func (a *app) agentRemoveQueuedTurn(sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if isOptimisticQueueID(queueID) {
		if sv.optQueueActions == nil {
			sv.optQueueActions = make(map[string]string)
		}
		sv.optQueueActions[queueID] = "remove"
		sv.queuedTurns, _, _ = removeQueuedTurnByID(sv.queuedTurns, queueID)
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	var removed agentsvc.QueuedTurn
	var ok bool
	sv.queuedTurns, removed, ok = removeQueuedTurnByID(sv.queuedTurns, queueID)
	if !ok {
		return
	}
	sv.contentSeq++
	a.invalidateAllWindows()

	queueEventSeq := sv.queueEventSeq
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				_, snap, _, err := svc.RemoveQueuedTurn(sessionID, queueID)
				finish := func() {
					if err != nil {
						sv.queuedTurns = append([]agentsvc.QueuedTurn{removed}, sv.queuedTurns...)
						sv.turnError = a.formatAppError(err)
					} else {
						sv.reconcileQueuedTurnSnapshot(queueEventSeq, snap)
					}
					sv.contentSeq++
					a.invalidateAllWindows()
				}
				if a.runtimeReady {
					mygo.RunOnMain(finish)
				} else {
					finish()
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			QueuedTurns []agentsvc.QueuedTurn `json:"queued_turns"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.turn.queue.remove", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				sv.queuedTurns = append([]agentsvc.QueuedTurn{removed}, sv.queuedTurns...)
				sv.turnError = a.formatAppError(err)
			} else {
				sv.reconcileQueuedTurnSnapshot(queueEventSeq, out.QueuedTurns)
			}
			sv.contentSeq++
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentEditQueuedTurn(c *ui.Context, blockID, sessionID, queueID string) {
	if blockID == "" || sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	var target *agentsvc.QueuedTurn
	for i := range sv.queuedTurns {
		if sv.queuedTurns[i].ID == queueID {
			cp := cloneAgentQueuedTurn(sv.queuedTurns[i])
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.optQueueActions == nil {
			sv.optQueueActions = make(map[string]string)
		}
		sv.optQueueActions[queueID] = "edit"
		sv.queuedTurns, _, _ = removeQueuedTurnByID(sv.queuedTurns, queueID)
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
	pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: nextDraft}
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
		pv.composerHandle.Focus(c)
	}
	a.invalidateAllWindows()
}

func (a *app) agentSteerQueuedTurn(blockID, sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.queueOpInFlight != nil && sv.queueOpInFlight[queueID] {
		return
	}
	if isOptimisticQueueID(queueID) {
		if sv.optQueueActions == nil {
			sv.optQueueActions = make(map[string]string)
		}
		if sv.optQueueActionBlock == nil {
			sv.optQueueActionBlock = make(map[string]string)
		}
		sv.optQueueActions[queueID] = "steer"
		sv.optQueueActionBlock[queueID] = blockID
		return
	}

	origIdx := -1
	var qt agentsvc.QueuedTurn
	for i, item := range sv.queuedTurns {
		if item.ID == queueID {
			origIdx = i
			qt = cloneAgentQueuedTurn(item)
			break
		}
	}
	if origIdx < 0 {
		return
	}
	if sv.queueOpInFlight == nil {
		sv.queueOpInFlight = make(map[string]bool)
	}
	sv.queueOpInFlight[queueID] = true

	sess, hasSess := a.agentFindSession(sessionID)
	wasRunning := (hasSess && sess.Status == "running") || sv.status == "running"

	sv.queuedTurns = slices.Delete(slices.Clone(sv.queuedTurns), origIdx, origIdx+1)
	if len(sv.queuedTurns) == 0 {
		sv.queuedTurns = nil
	}

	optText := qt.Prompt
	if strings.TrimSpace(qt.Prompt) == "" {
		if label := agentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
			optText = label
		}
	}
	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-steer-%d", a.agent.localOptimistic)
	phase := ""
	turnID := ""
	if wasRunning {
		phase = "steer"
		turnID = sv.activeTurnID
	} else {
		sv.status = "running"
		sv.interrupted = false
		a.setAgentSessionStatus(sessionID, "running", "")
	}
	sv.turnError = ""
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
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
	}
	a.invalidateAllWindows()

	queueEventSeq := sv.queueEventSeq
	reconcileResult := func(res agentsvc.SteerQueuedTurnResult, err error) {
		delete(sv.queueOpInFlight, queueID)
		if err != nil {
			removeUnacceptedOptimisticAgentItem(sv, optID)
			insertAt := min(origIdx, len(sv.queuedTurns))
			hasAlready := false
			for _, cur := range sv.queuedTurns {
				if cur.ID == qt.ID {
					hasAlready = true
					break
				}
			}
			if !hasAlready {
				sv.queuedTurns = slices.Insert(slices.Clone(sv.queuedTurns), insertAt, qt)
			}
			sv.turnError = a.formatAppError(err)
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
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				res, err := svc.SteerQueuedTurn(context.Background(), sessionID, queueID)
				finish := func() {
					reconcileResult(res, err)
					a.recordLocalAgentIndex(svc.Index())
				}
				if a.runtimeReady {
					mygo.RunOnMain(finish)
				} else {
					finish()
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		}
		return
	}

	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	go func() {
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
		mygo.RunOnMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				delete(sv.queueOpInFlight, queueID)
				return
			}
			reconcileResult(res, err)
		})
	}()
}

func (a *app) agentQueuedTurnLabel(tx locales.Messages, qt agentsvc.QueuedTurn) string {
	if refs := collectAgentPromptReferences(qt.Prompt); len(refs) > 0 {
		return a.agentPromptReferenceLabel(tx, refs[0])
	}
	trimmed := strings.TrimSpace(qt.Prompt)
	if trimmed != "" {
		collapsed := strings.Join(strings.Fields(trimmed), " ")
		if collapsed != "" {
			return collapsed
		}
	}
	if label := agentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
		return label
	}
	if len(qt.Skills) > 0 {
		return "$" + qt.Skills[0].Name
	}
	if len(qt.Mentions) > 0 {
		return "@" + qt.Mentions[0].Name
	}
	return "…"
}

func (a *app) renderAgentQueuedTurnsDeck(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, sv *agentSessionView,
	projectRoot string, running, disableMotion bool,
) {
	if blk == nil || pv == nil {
		return
	}
	hasQueue := sv != nil && len(sv.queuedTurns) > 0
	if !hasQueue {
		st := a.getAgentQueueDeckState(blk.ID, true)
		if st == nil {
			return
		}
		if disableMotion || len(st.snap) == 0 || st.lastH <= 0 {
			st.seenClosed = true
			st.openPrimed = false
			st.animOut = false
			st.snap = nil
			st.lastH = 0
			return
		}
		st.animOut = true
		st.openPrimed = false
		deck := ui.Column(c.Key("composer-queue-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.agentProgress(deck, "queue-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("composer-queue-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				a.renderAgentQueuedTurnsDeckBody(c, t, p, tones, surf, tx, blk, st, projectRoot, st.snap, st.snapRun, disableMotion, true)
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
		}
		if prog <= 0.005 || targetH <= 0 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.seenClosed = true
			st.animOut = false
			st.snap = nil
			st.lastH = 0
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	st := a.getAgentQueueDeckState(blk.ID, true)
	st.animOut = false
	st.snap = cloneAgentQueuedTurns(sv.queuedTurns)
	st.snapRun = running
	if a.viewport.KeyboardOpen && !st.prevKBOpen {
		// Opening the mobile keyboard reclaims reading height for the live stream;
		// users can still tap the compact queue strip to expand without losing focus.
		st.mobileExpanded = false
	}
	st.prevKBOpen = a.viewport.KeyboardOpen

	deck := ui.Column(c.Key("composer-queue-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.openPrimed = true
		prog = deck.Jump("queue-deck-"+blk.ID, 1)
	} else if st.seenClosed && !st.openPrimed {
		st.openPrimed = true
		deck.Jump("queue-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.openPrimed = true
		prog = a.agentProgress(deck, "queue-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("composer-queue-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			a.renderAgentQueuedTurnsDeckBody(c, t, p, tones, surf, tx, blk, st, projectRoot, sv.queuedTurns, running, disableMotion, false)
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}
}

func (a *app) renderAgentQueuedTurnsDeckBody(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock, st *agentQueueDeckUIState, projectRoot string, items []agentsvc.QueuedTurn,
	running, disableMotion, closing bool,
) {
	if len(items) == 0 {
		return
	}
	sessionID := blk.SessionID
	primary, _, _ := pixelAccents(t.Dark, p)
	sectionBg := surf.SegmentTrackBg.Alpha(mapBoolFloat(t.Dark, 0.55, 0.65))
	dotCol := primary
	if !running {
		dotCol = p.Warning
	}
	compactMobile := a.viewport.DockedComposer && a.viewport.IsCompactOrShort()
	canCollapseMobile := compactMobile && (a.viewport.KeyboardOpen || a.viewport.IsShort())
	if canCollapseMobile && (st == nil || !st.mobileExpanded) {
		barH := float32(44)
		quickH := float32(34)
		if a.viewport.IsShort() && a.viewport.KeyboardOpen {
			barH = 38
			quickH = 30
		}
		firstPreview := strings.Join(strings.Fields(items[0].Prompt), " ")
		if firstPreview == "" {
			firstPreview = a.agentQueuedTurnLabel(tx, items[0])
		}
		ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
			Background(sectionBg).Children(func() {
			row := ui.Row(c.Key("composer-queue-compact-bar-"+blk.ID)).
				FillWidth().MinWidth(0).Height(barH).Padding(0, 10).Gap(6).AlignItems(ui.Center)
			row.Children(func() {
				expandBtn := ui.ButtonBase(c.Key("composer-queue-expand-"+blk.ID)).
					Grow(1).MinWidth(0).Height(barH).Gap(6).AlignItems(ui.Center).
					Label(tx.AgentQueueDeckTitle(len(items))).Disabled(closing)
				expandBtn.KeepFocus()
				applyTouchPressScale(c, expandBtn, 0.98, disableMotion)
				expandBtn.Children(func() {
					renderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
						FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
					ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
					ui.Text(c, firstPreview).
						FontSize(12.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					renderAgentDisclosureChevron(c, 11, 0.85, 90, tones.Secondary)
				})
				expandBtn.OnClick(func() {
					if closing || st == nil {
						return
					}
					a.touchHapticSelection(c)
					st.mobileExpanded = true
				})

				firstID := items[0].ID
				quickLabel := tx.AgentSteerButton()
				quickTooltip := tx.AgentSteerTooltip()
				quickKey := "queued-steer-" + blk.ID + "-" + firstID
				if !running {
					quickLabel = tx.AgentQueueSendNowButton()
					quickTooltip = tx.AgentQueueSendNowTooltip()
					quickKey = "queued-send-now-" + blk.ID + "-" + firstID
				}
				quickBtn := ui.ButtonBase(c.Key(quickKey)).
					Height(quickH).Padding(0, 12).Radius(quickH / 2).Center().Shrink(0).
					Label(quickLabel).Tooltip(quickTooltip).Disabled(closing)
				quickBtn.KeepFocus()
				fg := p.Accent
				if quickBtn.Pressed() {
					quickBtn.Background(p.Accent)
					fg = p.AccentOnSolid
				} else if touchHover(c, quickBtn) {
					quickBtn.Background(p.Accent)
					fg = p.AccentOnSolid
				} else {
					quickBtn.Background(p.Accent.Alpha(mapBoolFloat(t.Dark, 0.18, 0.12))).
						Border(0.75, p.Accent.Alpha(0.42))
				}
				applyTouchPressScale(c, quickBtn, 0.95, disableMotion)
				quickBtn.Children(func() {
					ui.Text(c, quickLabel).FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
				})
				quickBtn.OnClick(func() {
					if closing {
						return
					}
					a.touchHapticMedium(c)
					a.agentSteerQueuedTurn(blk.ID, blk.SessionID, firstID)
				})
			})
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
		})
		return
	}

	confirmed := 0
	for _, item := range items {
		if !isOptimisticQueueID(item.ID) {
			confirmed++
			if confirmed == 2 {
				break
			}
		}
	}
	var movedID, targetID string
	var moveBefore bool
	_, windowH := c.Size()
	availableH := windowH - a.viewport.SafeTop - a.viewport.SafeBottom
	listMaxH := max(56, min(300, availableH*0.35))
	if compactMobile {
		if a.viewport.KeyboardOpen {
			listMaxH = max(68, min(148, max(0, availableH-44)*0.36))
		} else {
			listMaxH = max(76, min(176, availableH*0.26))
		}
	}
	ui.Column(c.Key("composer-queue-section-" + blk.ID)).FillWidth().MinWidth(0).
		Background(sectionBg).
		Children(func() {
			padY, padX := float32(8), float32(12)
			if compactMobile {
				padY, padX = 6, 10
			}
			ui.Column(c.Key("composer-queue-pad-"+blk.ID)).FillWidth().MinWidth(0).
				Padding(padY, padX, padY, padX).Gap(5).Children(func() {
				ui.Row(c.Key("composer-queue-hdr-" + blk.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					renderPixelStateDot(c, 8, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					ui.Text(c, tx.AgentQueueDeckTitle(len(items))).
						FontSize(11).FontWeight(600).TextColor(tones.Secondary).SingleLine().Shrink(0)
					ui.Box(c).Grow(1).MinWidth(4)
					hintText := tx.AgentQueueDeckHintRunning()
					hintCol := tones.Tertiary
					if !running {
						hintText = tx.AgentQueueDeckHintPaused()
						hintCol = p.Warning
					}
					ui.Text(c, hintText).FontSize(11).TextColor(hintCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if canCollapseMobile && st != nil {
						colBtn := ui.ButtonBase(c.Key("composer-queue-collapse-"+blk.ID)).
							Size(36, 32).Radius(8).Center().Shrink(0).
							Background(surf.PopoverBg).Border(0.5, tones.CardBorder).
							Label(tx.AgentQueueDeckTitle(len(items))).Disabled(closing)
						colBtn.KeepFocus()
						if colBtn.Pressed() {
							colBtn.Background(p.Pressed)
						}
						applyTouchPressScale(c, colBtn, 0.93, disableMotion)
						colBtn.Children(func() {
							renderAgentDisclosureChevron(c, 11, 0.85, -90, tones.Secondary)
						})
						colBtn.OnClick(func() {
							if closing {
								return
							}
							a.touchHapticSelection(c)
							st.mobileExpanded = false
						})
					}
				})

				ui.Scroll(c.Key("composer-queue-scroll-" + blk.ID)).
					FillWidth().MinWidth(0).MaxHeight(listMaxH).Gap(5).Children(func() {
					for idx, qt := range items {
						item := qt
						rowIdx := idx
						if compactMobile {
							qOv := a.lookupQueuedUserOverlay(sessionID, item.Prompt)
							qDisplay := item.Prompt
							if qOv != nil && qOv.OriginalText != "" && a.prefs.Translation.Enabled && a.prefs.Translation.ReadingMode != translationModeEnglish {
								qDisplay = qOv.OriginalText
							}
							preview := strings.Join(strings.Fields(qDisplay), " ")
							if preview == "" {
								preview = a.agentQueuedTurnLabel(tx, item)
							}
							cardBg := surf.PopoverBg
							if t.Dark {
								cardBg = surf.PopoverBg.Mix(p.Text, 0.045)
							}
							ui.Column(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
								FillWidth().MinWidth(0).
								Padding(6, 9, 5, 9).Gap(5).Radius(10).
								Background(cardBg).Border(0.75, tones.CardBorder).
								Children(func() {
									ui.Row(c.Key("queued-message-"+blk.ID+"-"+item.ID)).
										FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
										if len(items) > 1 {
											ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
												Background(surf.SegmentTrackBg).Children(func() {
												ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
													Font(a.monoFontFamily()).FontSize(10.5).FontWeight(600).
													TextColor(tones.Tertiary).SingleLine()
											})
										}
										ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
											if item.ScheduledTaskID != "" || item.FreshContext {
												ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
													if item.ScheduledTaskID != "" {
														lbl := a.scheduledTaskTitleByID(sessionID, item.ScheduledTaskID)
														if lbl == "" {
															lbl = tx.SchedTaskPromptBadge()
														}
														ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
															ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(160)
														})
													}
													if item.FreshContext {
														ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
															ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
														})
													}
												})
											}
											ui.Text(c, preview).FontSize(13).TextColor(p.Text).
												FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
										})
									})
									ui.Row(c.Key("queued-actions-"+blk.ID+"-"+item.ID)).
										FillWidth().MinWidth(0).Gap(6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
										actionLabel := tx.AgentSteerButton()
										actionTooltip := tx.AgentSteerTooltip()
										actionKey := "queued-steer-" + blk.ID + "-" + item.ID
										actionDisabled := closing
										if !running {
											actionLabel = tx.AgentQueueSendNowButton()
											actionTooltip = tx.AgentQueueSendNowTooltip()
											actionKey = "queued-send-now-" + blk.ID + "-" + item.ID
										} else if item.FreshContext {
											actionDisabled = true
											actionTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
										}
										actBtn := ui.ButtonBase(c.Key(actionKey)).
											Height(38).Padding(0, 14).Radius(19).Center().Shrink(0).
											Label(actionLabel).Tooltip(actionTooltip).Disabled(actionDisabled)
										actBtn.KeepFocus()
										fg := p.Accent
										if actBtn.Pressed() {
											actBtn.Background(p.Accent)
											fg = p.AccentOnSolid
										} else {
											actBtn.Background(p.Accent.Alpha(mapBoolFloat(t.Dark, 0.18, 0.12))).
												Border(0.75, p.Accent.Alpha(0.42))
										}
										applyTouchPressScale(c, actBtn, 0.95, disableMotion)
										actBtn.Children(func() {
											ui.Text(c, actionLabel).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
										})
										actBtn.OnClick(func() {
											if closing {
												return
											}
											a.touchHapticMedium(c)
											a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
										})

										editBtn := ui.ButtonBase(c.Key("queued-edit-"+blk.ID+"-"+item.ID)).
											Size(40, 38).Radius(9).Center().Shrink(0).
											Background(surf.SegmentTrackBg.Alpha(0.7)).
											Label(tx.AgentQueueEditTooltip()).Tooltip(tx.AgentQueueEditTooltip()).
											Disabled(closing)
										editBtn.KeepFocus()
										editCol := tones.Secondary
										if editBtn.Pressed() {
											editBtn.Background(p.Pressed)
											editCol = p.Text
										}
										applyTouchPressScale(c, editBtn, 0.93, disableMotion)
										editBtn.Children(func() {
											agentSquarePenIcon.standardView(c, editCol)
										})
										editBtn.OnClick(func() {
											if closing {
												return
											}
											a.touchHapticLight(c)
											a.agentEditQueuedTurn(c, blk.ID, blk.SessionID, item.ID)
										})

										rmBtn := ui.ButtonBase(c.Key("queued-remove-"+blk.ID+"-"+item.ID)).
											Size(40, 38).Radius(9).Center().Shrink(0).
											Background(surf.SegmentTrackBg.Alpha(0.7)).
											Label(tx.AgentQueueRemoveTooltip()).Tooltip(tx.AgentQueueRemoveTooltip()).
											Disabled(closing)
										rmBtn.KeepFocus()
										rmCol := tones.Tertiary
										if rmBtn.Pressed() {
											rmBtn.Background(p.DangerContainer)
											rmCol = p.DangerOnContainer
										}
										applyTouchPressScale(c, rmBtn, 0.93, disableMotion)
										rmBtn.Children(func() {
											closeIcon.standardView(c, rmCol)
										})
										rmBtn.OnClick(func() {
											if closing {
												return
											}
											a.touchHapticWarning(c)
											a.agentRemoveQueuedTurn(blk.SessionID, item.ID)
										})
									})
								})
							continue
						}

						row := ui.Row(c.Key("queued-turn-row-"+blk.ID+"-"+item.ID)).
							FillWidth().MinWidth(0).MinHeight(32).
							Padding(4, 6, 4, 10).Gap(8).Radius(8).AlignItems(ui.Start).
							Background(surf.PopoverBg).Border(0.5, tones.CardBorder)

						reorderable := !closing && confirmed >= 2 && !isOptimisticQueueID(item.ID)
						if reorderable {
							drag, dropped := ui.Drop[agentQueueDrag](row)
							if !dropped {
								drag, _ = ui.DragOver[agentQueueDrag](row)
							}
							if drag.blockID == blk.ID && drag.sessionID == sessionID && drag.queueID != item.ID {
								from := slices.IndexFunc(items, func(qt agentsvc.QueuedTurn) bool { return qt.ID == drag.queueID })
								if from >= 0 {
									before := from > rowIdx
									if dropped {
										movedID, targetID, moveBefore = drag.queueID, item.ID, before
									} else {
										row.DrawOver(func(pt *ui.Painter, r ui.Rect) {
											y := r.Y
											if !before {
												y += r.H - 2
											}
											pt.Fill(ui.Rect{X: r.X + 4, Y: y, W: max(0, r.W-8), H: 2}, p.Accent, 1)
										})
									}
								}
							}
						}

						row.Children(func() {
							messageKey := "queued-message-" + blk.ID + "-" + item.ID
							message := ui.Row(c.Key(messageKey)).
								Grow(1).MinWidth(0).MinHeight(24).AlignItems(ui.Start).Gap(8).Radius(5)
							gripColor := tones.Tertiary
							if reorderable {
								message.Drag(agentQueueDrag{blk.ID, sessionID, item.ID}).
									Cursor(ui.CursorGrab).Tooltip(tx.AgentQueueReorderTooltip()).
									Focusable().FocusRing(true).Label(a.agentQueuedTurnLabel(tx, item))
								if message.Dragging() {
									message.Cursor(ui.CursorGrabbing).Opacity(0.38).Background(surf.SegmentTrackBg)
								} else if message.Hovered() || message.FocusVisible() {
									gripColor = tones.Secondary
								}
								if rowIdx > 0 && !isOptimisticQueueID(items[rowIdx-1].ID) {
									previous := items[rowIdx-1].ID
									message.OnShortcut(0, ui.KeyUp, func() {
										a.agentMoveQueuedTurn(sessionID, item.ID, previous, true)
									})
								}
								if rowIdx+1 < len(items) && !isOptimisticQueueID(items[rowIdx+1].ID) {
									next := items[rowIdx+1].ID
									message.OnShortcut(0, ui.KeyDown, func() {
										a.agentMoveQueuedTurn(sessionID, item.ID, next, false)
									})
								}
							}
							message.Children(func() {
								if len(items) > 1 {
									ui.Row(c).Height(24).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
										iconRef{
											symbol: "line.3.horizontal",
											svg: ui.MustParseSVG([]byte(
												`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
													`<path d="M3 4.75h10M3 8h10M3 11.25h10"/>` +
													`</svg>`,
											)),
										}.standardView(c, gripColor)
										ui.Box(c).Height(18).Padding(0, 5).Radius(5).Center().Shrink(0).
											Background(surf.SegmentTrackBg).Children(func() {
											ui.Text(c, fmt.Sprintf("#%d", rowIdx+1)).
												Font(a.monoFontFamily()).FontSize(10.5).FontWeight(600).
												TextColor(tones.Tertiary).SingleLine()
										})
									})
								}
								ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
									if item.ScheduledTaskID != "" || item.FreshContext {
										ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
											if item.ScheduledTaskID != "" {
												lbl := a.scheduledTaskTitleByID(sessionID, item.ScheduledTaskID)
												if lbl == "" {
													lbl = tx.SchedTaskPromptBadge()
												}
												ui.Row(c).Padding(1, 6).Radius(99).Gap(4).AlignItems(ui.Center).Background(p.Accent.Alpha(0.12)).Children(func() {
													tdAutomateIcon.standardView(c, p.Accent).Shrink(0)
													ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").MaxWidth(180)
												})
											}
											if item.FreshContext {
												ui.Box(c).Padding(1, 6).Radius(99).Background(p.Text.Alpha(0.08)).Children(func() {
													ui.Text(c, tx.SchedTaskFreshContextBadge()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
												})
											}
										})
									}
									body := ui.Box(c.Key("queued-message-body")).FillWidth().MinWidth(0)
									qItem := &agentRenderItem{
										uiKey: messageKey, Text: item.Prompt, Attachments: item.Attachments,
										Media: item.Media, Skills: item.Skills, Mentions: item.Mentions,
									}
									if qOv := a.lookupQueuedUserOverlay(sessionID, item.Prompt); qOv != nil {
										qItem.ExtensionOverlays = map[string]*agentsvc.TurnItemOverlay{translationPluginID: qOv}
									}
									a.renderAgentUserMessageBody(c, body, tones, p, tx, nil, a.agentMessageLocation(blk.ID, projectRoot), qItem, false)
								})
							})

							if running {
								steerTooltip := tx.AgentSteerTooltip()
								steerDisabled := closing
								if item.FreshContext {
									steerDisabled = true
									steerTooltip = tx.SchedTaskFreshSteerDisabledTooltip()
								} else if rowIdx == 0 && !usesTouchControls(c) {
									steerTooltip += platformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
								}
								steerBtn := ui.ButtonBase(c.Key("queued-steer-"+blk.ID+"-"+item.ID)).
									Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
									Label(tx.AgentSteerButton()).Tooltip(steerTooltip).
									Disabled(steerDisabled)
								fg := p.Accent
								if steerBtn.Pressed() {
									steerBtn.Background(p.Accent)
									fg = p.AccentOnSolid
									if !disableMotion {
										steerBtn.Scale(0.96, 0.96)
									}
								} else if steerBtn.Hovered() {
									steerBtn.Background(p.Accent)
									fg = p.AccentOnSolid
								} else {
									steerBtn.Background(p.Accent.Alpha(mapBoolFloat(t.Dark, 0.18, 0.12))).
										Border(0.75, p.Accent.Alpha(0.42))
								}
								steerBtn.Children(func() {
									ui.Text(c, tx.AgentSteerButton()).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
								})
								steerBtn.OnClick(func() {
									if closing {
										return
									}
									a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
								})
							} else {
								sendNowTooltip := tx.AgentQueueSendNowTooltip()
								if rowIdx == 0 && !usesTouchControls(c) {
									sendNowTooltip += platformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
								}
								sendNowBtn := ui.ButtonBase(c.Key("queued-send-now-"+blk.ID+"-"+item.ID)).
									Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
									Label(tx.AgentQueueSendNowButton()).Tooltip(sendNowTooltip).
									Disabled(closing)
								fg := p.Accent
								if sendNowBtn.Pressed() {
									sendNowBtn.Background(p.Accent)
									fg = p.AccentOnSolid
									if !disableMotion {
										sendNowBtn.Scale(0.96, 0.96)
									}
								} else if sendNowBtn.Hovered() {
									sendNowBtn.Background(p.Accent)
									fg = p.AccentOnSolid
								} else {
									sendNowBtn.Background(p.Accent.Alpha(mapBoolFloat(t.Dark, 0.18, 0.12))).
										Border(0.75, p.Accent.Alpha(0.42))
								}
								sendNowBtn.Children(func() {
									ui.Text(c, tx.AgentQueueSendNowButton()).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
								})
								sendNowBtn.OnClick(func() {
									if closing {
										return
									}
									a.agentSteerQueuedTurn(blk.ID, blk.SessionID, item.ID)
								})
							}

							editBtn := ui.ButtonBase(c.Key("queued-edit-"+blk.ID+"-"+item.ID)).
								Size(24, 24).Radius(6).Center().Shrink(0).
								Label(tx.AgentQueueEditTooltip()).Tooltip(tx.AgentQueueEditTooltip()).
								Disabled(closing)
							editCol := tones.Secondary
							if editBtn.Pressed() {
								editBtn.Background(p.Pressed)
								editCol = p.Text
								if !disableMotion {
									editBtn.Scale(0.95, 0.95)
								}
							} else if editBtn.Hovered() {
								editBtn.Background(surf.RowHover)
								editCol = p.Text
							}
							editBtn.Children(func() {
								agentSquarePenIcon.standardView(c, editCol)
							})
							editBtn.OnClick(func() {
								if closing {
									return
								}
								a.agentEditQueuedTurn(c, blk.ID, blk.SessionID, item.ID)
							})

							rmBtn := ui.ButtonBase(c.Key("queued-remove-"+blk.ID+"-"+item.ID)).
								Size(24, 24).Radius(6).Center().Shrink(0).
								Label(tx.AgentQueueRemoveTooltip()).Tooltip(tx.AgentQueueRemoveTooltip()).
								Disabled(closing)
							rmCol := tones.Tertiary
							if rmBtn.Pressed() {
								rmBtn.Background(p.DangerContainer)
								rmCol = p.DangerOnContainer
								if !disableMotion {
									rmBtn.Scale(0.95, 0.95)
								}
							} else if rmBtn.Hovered() {
								rmBtn.Background(surf.RowHover)
								rmCol = p.Danger
							}
							rmBtn.Children(func() {
								closeIcon.standardView(c, rmCol)
							})
							rmBtn.OnClick(func() {
								if closing {
									return
								}
								a.agentRemoveQueuedTurn(blk.SessionID, item.ID)
							})
						})
					}
				})
			})
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
		})
	if movedID != "" {
		a.agentMoveQueuedTurn(sessionID, movedID, targetID, moveBefore)
	}
}
