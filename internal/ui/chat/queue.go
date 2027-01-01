package chat

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"strings"
	"time"
)

// maxQueuedTurnPreviewRunes is how much of a waiting message its line shows.
const maxQueuedTurnPreviewRunes = 240

// queueFold is whether the messages that wait in a pane are folded to the first.
type queueFold struct {
	session string
	folded  bool
	// picked says that the user folded or unfolded them.
	picked bool
	// waits, tight and keyboard are how things were the last time.
	waits, tight, keyboard bool
}

// follow folds the messages where there is little room, unless the user said
// otherwise, and as the keyboard comes up: what the agent writes is to stay in
// view then.
func (f *queueFold) follow(session string, waits, tight, keyboard bool) {
	if !waits {
		*f = queueFold{session: session, tight: f.tight, keyboard: f.keyboard}
		return
	}
	if !f.waits || f.session != session {
		f.folded, f.picked = tight, false
	}
	switch {
	case keyboard && !f.keyboard:
		f.folded = true
	case tight != f.tight && !f.picked:
		f.folded = tight
	}
	f.session, f.waits, f.tight, f.keyboard = session, true, tight, keyboard
}

func isOptimisticQueueID(id string) bool {
	return strings.HasPrefix(id, "opt-queue-")
}

func (sv *SessionView) reconcileQueuedTurnSnapshot(since uint64, items []agentproto.QueuedTurn) {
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

func (a *Controller) applyAgentQueueSessionEvent(sv *SessionView, ev agentproto.SessionEvent) bool {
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

	case "system_events_updated":
		if !agentchat.PendingSystemEventsEqual(sv.Sched.PendingSystemEvents, ev.PendingSystemEvents) {
			sv.Sched.PendingSystemEvents = agentchat.ClonePendingSystemEvents(ev.PendingSystemEvents)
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
		a.SetAgentSessionStatus(ev.SessionID, "running", "")
		rawPrompt := ev.Text
		if rawPrompt == "" && ev.Item != nil {
			rawPrompt = ev.Item.Text
		}
		isSysEvent := (ev.Item != nil && ev.Item.Kind == agentproto.TurnItemKindNotification) || agentproto.IsSystemEventPrompt(rawPrompt)
		optID := ev.ItemID
		if !isSysEvent {
			if optID == "" {
				a.State.LocalOptimistic++
				optID = fmt.Sprintf("optimistic-queued-%d", a.State.LocalOptimistic)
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
				sess, _ := a.AgentFindSession(ev.SessionID)
				if prompt != "" {
					prompt = AgentUserMessageText(prompt, sess)
				}
				optText := prompt
				if strings.TrimSpace(prompt) == "" {
					if label := AgentOptimisticMediaLabel("", media, atts); label != "" {
						optText = label
					}
				}
				optItem := &AgentRenderItem{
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
		}
		sv.ContentSeq++
		if !isSysEvent && optID != "" {
			a.armSessionPinTop(ev.SessionID, optID)
		}
		return true

	case "queued_turn_failed":
		sv.Sched.QueueEventSeq++
		sv.Sched.QueuedTurns = agentchat.MergeServerQueuedTurns(sv.Sched.QueuedTurns, ev.QueuedTurns)
		if ev.ItemID != "" {
			removeUnacceptedOptimisticAgentItem(sv, ev.ItemID)
		}
		sv.ContentSeq++
		if ev.Error == "" {
			// The message waits in the queue again.
			sv.Status = "idle"
			a.SetAgentSessionStatus(ev.SessionID, "idle", "")
			return true
		}
		sv.SetTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
		sv.Status = "error"
		a.SetAgentSessionStatus(ev.SessionID, "error", ev.Error)
		return true
	case "goal_command_completed":
		a.finishAgentGoalCommand(ev.SessionID, ev.Text, sv)
		return true
	}
	return false
}

func (a *Controller) AgentEnqueueTurn(req AgentTurnEnqueueReq) {
	a.agentEnqueueTurnWithEngine(req)
}

func (a *Controller) agentEnqueueTurnWithEngine(req AgentTurnEnqueueReq) {
	if req.SessionID != "" {
		sel := a.AgentResolveTurnSelection(req.SessionID, req.BlockID, req.Engine, req.Model, req.Effort, req.sandboxMode, req.ServiceTier)
		req.Engine = sel.Engine
		req.Model = sel.Model
		req.Effort = sel.Effort
		req.sandboxMode = sel.SandboxMode
		req.ServiceTier = sel.ServiceTier
	}
	blockID, sessionID, prompt, engine, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, priority :=
		req.BlockID, req.SessionID, req.Prompt, req.Engine, req.Model, req.Effort, req.sandboxMode, req.ServiceTier, req.Attachments, req.Media, req.Skills, req.Mentions, req.priority
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := AgentCombinePromptAndExplicitMedia(prompt, media, attachments)
	cleanSkills := agentchat.CleanSkills(skills)
	cleanMentions := agentchat.PruneMentions(prompt, mentions)
	engine = strings.TrimSpace(engine)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	if strings.TrimSpace(req.clientMessageID) == "" {
		req.clientMessageID = agentproto.NewClientMessageID()
	}
	sv := a.State.EnsureSessionView(sessionID)
	sv.PromptSuggestion = nil
	sv.SendFailure = nil

	a.State.LocalOptimistic++
	optQueueID := fmt.Sprintf("opt-queue-%d", a.State.LocalOptimistic)
	optQT := agentproto.QueuedTurn{
		ID:              optQueueID,
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          a.CanonicalizeSessionReferences(prompt),
		ClientMessageID: req.clientMessageID,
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

	if pv := a.State.Panes[blockID]; pv != nil {
		pv.Draft = ""
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.Attachments = nil
		pv.Media = nil
		pv.SelectedSkills = nil
		pv.Mentions = nil
		pv.ResetComposerTransientState()
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
			a.ClearPersistedComposerDraftForPane(blk, pv)
		} else {
			a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
		}
	} else if blockID != "" {
		a.clearPersistedComposerDraftByKey(agentchat.SessionDraftKey(sessionID))
	}
	a.Host.InvalidateAllWindows()

	opts := agentproto.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          a.CanonicalizeSessionReferences(prompt),
		ClientMessageID: req.clientMessageID,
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
	reconcileAck := func(sessionID string, res agentproto.EnqueueTurnResult, err error) {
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
				a.RestoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
			}
			a.recordSendFailure(sv, sessionID, blockID, prompt, false, err)
			a.Host.InvalidateAllWindows()
			return
		}

		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.Dispatched {
			a.agentInsertDispatchedQueueOptimisticItem(sv, sessionID, res.TurnID, optQT)
			a.Host.InvalidateAllWindows()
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
		a.Host.InvalidateAllWindows()
	}

	a.SyncAgentAttachments()
	a.gwMgr.RunAgentRPC(func() {
		turn, err := a.stageTurn(sessionID, opts.Prompt, atts, cleanMedia)
		var res agentproto.EnqueueTurnResult
		if err == nil {
			wireOpts := opts
			wireOpts.Prompt = turn.Prompt
			wireOpts.Attachments = turn.Attachments
			wireOpts.Media = turn.Media
			var sentGen uint64
			res, sentGen, err = a.chatPort().EnqueueOrSteerTurn(context.Background(), turn.ServerID, wireOpts)
			if turn.ServerID != gateway.LocalServerID {
				turn.Gen = sentGen
			}
		}
		a.AgentRunMain(func() {
			if a.Host.CanApplyAgentRPCResult(turn.ServerID, sessionID, sv, turn.Gen, err) ||
				err != nil && a.State.Sessions[sessionID] == sv {
				reconcileAck(sessionID, res, err)
			}
		})
	})
}

func (a *Controller) agentInsertDispatchedQueueOptimisticItem(sv *SessionView, sessionID, turnID string, qt agentproto.QueuedTurn) {
	if sv == nil {
		return
	}
	a.State.LocalOptimistic++
	optID := fmt.Sprintf("optimistic-user-%d", a.State.LocalOptimistic)
	optText := qt.Prompt
	if strings.TrimSpace(qt.Prompt) == "" {
		if label := AgentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
			optText = label
		}
	}
	sv.ClearTurnError()
	sv.Interrupted = false
	sv.Status = "running"
	if turnID != "" {
		sv.ActiveTurnID = turnID
	}
	a.SetAgentSessionStatus(sessionID, "running", "")
	optItem := &AgentRenderItem{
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
	a.armSessionPinTop(sessionID, optID)
}

func (a *Controller) agentMoveQueuedTurn(sessionID, queueID, targetID string, before bool) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.turn.queue.move", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
			"target_id":  targetID,
			"before":     before,
		}, nil)
		if err != nil {
			a.AgentRunMain(func() {
				if a.gwMgr.ServerGenFor(sid) == gen {
					a.Host.QueueErrorToast(err)
				}
			})
		}
	})
}

func (a *Controller) agentRemoveQueuedTurn(sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if isOptimisticQueueID(queueID) {
		if sv.Sched.OptQueueActions == nil {
			sv.Sched.OptQueueActions = make(map[string]string)
		}
		sv.Sched.OptQueueActions[queueID] = "remove"
		sv.Sched.QueuedTurns, _, _ = removeQueuedTurnByID(sv.Sched.QueuedTurns, queueID)
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
		return
	}
	var removed agentproto.QueuedTurn
	var ok bool
	sv.Sched.QueuedTurns, removed, ok = removeQueuedTurnByID(sv.Sched.QueuedTurns, queueID)
	if !ok {
		return
	}
	sv.ContentSeq++
	a.Host.InvalidateAllWindows()

	queueEventSeq := sv.Sched.QueueEventSeq
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			QueuedTurns []agentproto.QueuedTurn `json:"queued_turns"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.turn.queue.remove", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				sv.Sched.QueuedTurns = append([]agentproto.QueuedTurn{removed}, sv.Sched.QueuedTurns...)
				a.Host.QueueErrorToast(err)
			} else {
				sv.reconcileQueuedTurnSnapshot(queueEventSeq, out.QueuedTurns)
			}
			sv.ContentSeq++
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentEditQueuedTurn(blockID, sessionID, queueID string) {
	if blockID == "" || sessionID == "" || queueID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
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

	pv := a.State.EnsurePaneView(blockID)
	editPrompt := a.Host.Translation().UserOriginalPromptForSent(sessionID, blockID, target.Prompt)
	nextDraft := editPrompt
	if strings.TrimSpace(pv.Draft) != "" && strings.TrimSpace(editPrompt) != "" {
		nextDraft = strings.TrimRight(pv.Draft, "\n") + "\n" + editPrompt
	} else if strings.TrimSpace(pv.Draft) != "" {
		nextDraft = pv.Draft
	}
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: nextDraft}
	restoredMedia, restoredAtts := AgentFilterMediaNotInPrompt(editPrompt, target.Media, target.Attachments)
	for _, att := range restoredAtts {
		if !slices.Contains(pv.Attachments, att) {
			pv.Attachments = append(pv.Attachments, att)
		}
	}
	pv.Media = append(pv.Media, restoredMedia...)
	for _, sk := range target.Skills {
		exists := false
		for _, cur := range pv.SelectedSkills {
			if cur.Path == sk.Path && cur.Name == sk.Name {
				exists = true
				break
			}
		}
		if !exists {
			pv.SelectedSkills = append(pv.SelectedSkills, sk)
		}
	}
	for _, mn := range target.Mentions {
		exists := false
		for _, cur := range pv.Mentions {
			if cur.Path == mn.Path && cur.Name == mn.Name {
				exists = true
				break
			}
		}
		if !exists {
			pv.Mentions = append(pv.Mentions, mn)
		}
	}
	pv.FocusComposer()
	a.Host.InvalidateAllWindows()
}

// agentSteerSystemEvent has a waiting notice from another chat join the running
// turn. It stays in its list until the server takes it out, and shows in the
// chat as what it is, a notice.
func (a *Controller) agentSteerSystemEvent(blockID, sessionID, eventID string) {
	if sessionID == "" || eventID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Sched.QueueOpInFlight[eventID] {
		return
	}
	if sv.Sched.QueueOpInFlight == nil {
		sv.Sched.QueueOpInFlight = make(map[string]bool)
	}
	sv.Sched.QueueOpInFlight[eventID] = true
	sv.ClearTurnError()
	sv.SendFailure = nil
	sv.ContentSeq++
	if pv := a.State.Panes[blockID]; pv != nil {
		pv.showNewest()
	}
	a.Host.InvalidateAllWindows()

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		var res agentproto.SteerQueuedTurnResult
		_, sentGen, err := a.gwMgr.CallAgentRPCWithGeneration(context.Background(), sid, "agent.turn.queue.steer", map[string]any{
			"session_id": sessionID,
			"queue_id":   eventID,
		}, &res)
		if sid != gateway.LocalServerID {
			gen = sentGen
		}
		a.AgentRunMain(func() {
			delete(sv.Sched.QueueOpInFlight, eventID)
			if err != nil && a.Host.CanApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				a.recordSendFailure(sv, sessionID, blockID, "", true, err)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

// agentRemoveSystemEvent deletes a waiting notice from another chat. It stays
// in its list until the server takes it out.
func (a *Controller) agentRemoveSystemEvent(sessionID, eventID string) {
	if sessionID == "" || eventID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Sched.QueueOpInFlight[eventID] {
		return
	}
	if sv.Sched.QueueOpInFlight == nil {
		sv.Sched.QueueOpInFlight = make(map[string]bool)
	}
	sv.Sched.QueueOpInFlight[eventID] = true
	a.Host.InvalidateAllWindows()

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		_, err := a.gwMgr.CallAgentRPC(context.Background(), sid, "agent.turn.queue.remove", map[string]any{
			"session_id": sessionID,
			"queue_id":   eventID,
		}, nil)
		a.AgentRunMain(func() {
			delete(sv.Sched.QueueOpInFlight, eventID)
			if err != nil && a.gwMgr.ServerGenFor(sid) == gen {
				a.Host.QueueErrorToast(err)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) agentSteerQueuedTurn(blockID, sessionID, queueID string) {
	if sessionID == "" || queueID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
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

	sess, hasSess := a.AgentFindSession(sessionID)
	wasRunning := (hasSess && sess.Status == "running") || sv.Status == "running"

	sv.Sched.QueuedTurns = slices.Delete(slices.Clone(sv.Sched.QueuedTurns), origIdx, origIdx+1)
	if len(sv.Sched.QueuedTurns) == 0 {
		sv.Sched.QueuedTurns = nil
	}

	var optID string
	if !wasRunning {
		sv.Status = "running"
		sv.Interrupted = false
		a.SetAgentSessionStatus(sessionID, "running", "")
	}
	sv.ClearTurnError()
	sv.SendFailure = nil
	if !agentproto.IsSystemEventPrompt(qt.Prompt) {
		optText := qt.Prompt
		if strings.TrimSpace(qt.Prompt) == "" {
			if label := AgentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
				optText = label
			}
		}
		a.State.LocalOptimistic++
		optID = fmt.Sprintf("optimistic-steer-%d", a.State.LocalOptimistic)
		isCrossEngine := strings.TrimSpace(qt.Engine) != "" && hasSess &&
			agentproto.NormalizeEngine(qt.Engine) != sess.EffectiveEngine()
		phase := ""
		turnID := ""
		if wasRunning && !isCrossEngine {
			phase = "steer"
			turnID = sv.ActiveTurnID
		}
		optItem := &AgentRenderItem{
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
	}
	sv.ContentSeq++

	if pv := a.State.Panes[blockID]; pv != nil {
		if optID != "" {
			a.armChatPanePinTop(blockID, sessionID, optID)
		} else {
			pv.showNewest()
		}
	}
	a.Host.InvalidateAllWindows()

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
			a.recordSendFailure(sv, sessionID, blockID, qt.Prompt, true, err)
			if !wasRunning {
				sv.Status = "idle"
				a.SetAgentSessionStatus(sessionID, "idle", "")
			}
			a.Host.InvalidateAllWindows()
			return
		}
		sv.reconcileQueuedTurnSnapshot(queueEventSeq, res.QueuedTurns)
		if res.TurnID != "" {
			sv.ActiveTurnID = res.TurnID
		}
		if res.Session.Status != "" {
			sv.Status = res.Session.Status
			a.SetAgentSessionStatus(sessionID, res.Session.Status, res.Session.LastError)
		}
		if it := findAgentItemByOptKey(sv, optID); it != nil {
			if !res.Steered && res.TurnID == "" {
				removeUnacceptedOptimisticAgentItem(sv, optID)
			} else {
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
		}
		a.Host.InvalidateAllWindows()
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	a.SyncAgentAttachments()
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var res agentproto.SteerQueuedTurnResult
		_, sentGen, err := a.gwMgr.CallAgentRPCWithGeneration(ctx, sid, "agent.turn.queue.steer", map[string]any{
			"session_id": sessionID,
			"queue_id":   queueID,
		}, &res)
		if sid != gateway.LocalServerID {
			gen = sentGen
		}
		a.AgentRunMain(func() {
			if !a.Host.CanApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				delete(sv.Sched.QueueOpInFlight, queueID)
				return
			}
			reconcileResult(res, err)
		})
	})
}

// agentQueuedTurnLabel names a waiting message in plain words.
func (a *Controller) agentQueuedTurnLabel(tx locales.Messages, qt agentproto.QueuedTurn) string {
	if refs := CollectAgentPromptReferences(qt.Prompt); len(refs) > 0 {
		// An attached file is short enough to keep the typed request beside it.
		if slices.ContainsFunc(refs, func(ref AgentPromptReference) bool { return ref.Citation.IsFile() }) {
			return cleanAgentLabel(AgentSessionTitleText(qt.Prompt))
		}
		return a.agentPromptReferenceLabel(tx, refs[0])
	}
	trimmed := strings.TrimSpace(qt.Prompt)
	if trimmed != "" {
		collapsed := strings.Join(strings.Fields(trimmed), " ")
		if collapsed != "" {
			return cleanAgentLabel(collapsed)
		}
	}
	if label := AgentOptimisticMediaLabel("", qt.Media, qt.Attachments); label != "" {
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

// agentQueuedTurnPreviewLine keeps the first visual line of a queued prompt as
// Markdown source. Collapsed queue rows render this through the shared
// transcript helper, or through the citation chip renderer when the line
// carries inline references.
func agentQueuedTurnPreviewLine(qt agentproto.QueuedTurn) string {
	text := strings.TrimSpace(qt.Prompt)
	if text == "" {
		return ""
	}
	cut := false
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = strings.TrimSpace(text[:nl])
		cut = true
	}
	// A serialized reference must stay whole. Cutting one apart leaves text that
	// can no longer be parsed back into a chip, so the collapsed queue row would
	// show raw JSON instead of the referenced session.
	if refs := CollectAgentPromptReferences(text); len(refs) > 0 {
		last := refs[len(refs)-1]
		tail := strings.TrimSpace(text[last.End:])
		if tail == "" {
			if cut {
				return text[:last.End] + "…"
			}
			return text[:last.End]
		}
		if runes := []rune(tail); len(runes) > maxQueuedTurnPreviewRunes {
			tail = strings.TrimSpace(string(runes[:maxQueuedTurnPreviewRunes-3])) + "…"
			cut = false
		}
		if cut {
			tail += "…"
		}
		return text[:last.End] + tail
	}
	runes := []rune(text)
	if len(runes) > maxQueuedTurnPreviewRunes {
		return strings.TrimSpace(string(runes[:maxQueuedTurnPreviewRunes-3])) + "…"
	}
	if cut {
		return text + "…"
	}
	return text
}

// AgentTurnEnqueueReq is a message for a turn of a session.
type AgentTurnEnqueueReq struct {
	BlockID         string
	SessionID       string
	Prompt          string
	clientMessageID string
	Engine          string
	Model           string
	Effort          string
	sandboxMode     string
	ServiceTier     string
	Attachments     []string
	Media           []agentproto.MediaInput
	Skills          []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	priority        bool
	skipTranslation bool
	preserveDraft   bool
	silent          bool
	// forceSelectionSwitch marks a switch the user already confirmed, so the
	// active turn may be interrupted even when background work is running.
	forceSelectionSwitch bool
	// forceModel marks Model as authoritative even when empty, selecting the
	// provider default instead of inheriting the current model.
	forceModel bool
	// declineRequestIDs are the approval cards the steering message redirects.
	declineRequestIDs []string
}
