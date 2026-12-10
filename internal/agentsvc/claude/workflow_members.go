//go:build !ios && !android

package claude

import (
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func workflowHandlesFromProtocol(h *protocol.WorkflowRunHandles) *agentproto.SubagentWorkflowRunHandles {
	if h == nil {
		return nil
	}
	return &agentproto.SubagentWorkflowRunHandles{
		RunID:         h.RunID,
		TranscriptDir: h.TranscriptDir,
		ScriptPath:    h.ScriptPath,
	}
}

func workflowHandlesToProtocol(h *agentproto.SubagentWorkflowRunHandles) *protocol.WorkflowRunHandles {
	if h == nil {
		return nil
	}
	return &protocol.WorkflowRunHandles{
		RunID:         h.RunID,
		TranscriptDir: h.TranscriptDir,
		ScriptPath:    h.ScriptPath,
	}
}

func workflowMetaToProtocol(meta *agentproto.SubagentWorkflowMeta) *protocol.WorkflowState {
	if meta == nil {
		return nil
	}
	st := &protocol.WorkflowState{
		Name:        meta.Name,
		RunHandles:  workflowHandlesToProtocol(meta.RunHandles),
		TotalTokens: meta.TotalTokens,
		ToolCalls:   meta.ToolCalls,
		DurationMs:  meta.DurationMs,
	}
	if len(meta.Phases) > 0 {
		st.Phases = make([]protocol.WorkflowPhase, len(meta.Phases))
		for i, p := range meta.Phases {
			st.Phases[i] = protocol.WorkflowPhase{Index: p.Index, Title: p.Title}
		}
	}
	if len(meta.Agents) > 0 {
		st.Agents = make([]protocol.WorkflowAgent, len(meta.Agents))
		for i, a := range meta.Agents {
			var phaseIdx *int
			if a.PhaseIndex != nil {
				v := *a.PhaseIndex
				phaseIdx = &v
			}
			st.Agents[i] = protocol.WorkflowAgent{
				Index:          a.Index,
				Label:          a.Label,
				State:          a.State,
				AgentID:        a.AgentID,
				ChildSessionID: a.ChildSessionID,
				PhaseIndex:     phaseIdx,
				PhaseTitle:     a.PhaseTitle,
				Model:          a.Model,
				Effort:         a.Effort,
				Attempt:        a.Attempt,
				TotalTokens:    a.TotalTokens,
				ToolCalls:      a.ToolCalls,
				DurationMs:     a.DurationMs,
				QueuedAtMs:     a.QueuedAtMs,
				StartedAtMs:    a.StartedAtMs,
				CompletedAtMs:  a.CompletedAtMs,
				Prompt:         a.Prompt,
				Result:         a.Result,
			}
		}
	}
	return st
}

func workflowStateToAgentMeta(st *protocol.WorkflowState) *agentproto.SubagentWorkflowMeta {
	if st == nil {
		return nil
	}
	meta := &agentproto.SubagentWorkflowMeta{
		Name:        st.Name,
		RunHandles:  workflowHandlesFromProtocol(st.RunHandles),
		TotalTokens: st.TotalTokens,
		ToolCalls:   st.ToolCalls,
		DurationMs:  st.DurationMs,
	}
	if len(st.Phases) > 0 {
		meta.Phases = make([]agentproto.SubagentWorkflowPhase, len(st.Phases))
		for i, p := range st.Phases {
			meta.Phases[i] = agentproto.SubagentWorkflowPhase{Index: p.Index, Title: p.Title}
		}
	}
	if len(st.Agents) > 0 {
		meta.Agents = make([]agentproto.SubagentWorkflowAgent, len(st.Agents))
		for i, a := range st.Agents {
			var phaseIdx *int
			if a.PhaseIndex != nil {
				v := *a.PhaseIndex
				phaseIdx = &v
			}
			meta.Agents[i] = agentproto.SubagentWorkflowAgent{
				Index:          a.Index,
				Label:          a.Label,
				State:          a.State,
				AgentID:        a.AgentID,
				ChildSessionID: a.ChildSessionID,
				PhaseIndex:     phaseIdx,
				PhaseTitle:     a.PhaseTitle,
				Model:          a.Model,
				Effort:         a.Effort,
				Attempt:        a.Attempt,
				TotalTokens:    a.TotalTokens,
				ToolCalls:      a.ToolCalls,
				DurationMs:     a.DurationMs,
				QueuedAtMs:     a.QueuedAtMs,
				StartedAtMs:    a.StartedAtMs,
				CompletedAtMs:  a.CompletedAtMs,
				Prompt:         a.Prompt,
				Result:         a.Result,
			}
		}
	}
	return meta
}

func mergeWorkflowProgress(
	prev *agentproto.SubagentWorkflowMeta,
	name string,
	runHandles *agentproto.SubagentWorkflowRunHandles,
	entries []protocol.WorkflowProgressEntry,
	usage *protocol.TaskUsage,
) *agentproto.SubagentWorkflowMeta {
	merged := protocol.MergeWorkflowProgress(
		workflowMetaToProtocol(prev),
		name,
		workflowHandlesToProtocol(runHandles),
		entries,
		usage,
	)
	return workflowStateToAgentMeta(merged)
}

func (s *Session) effectiveConfigDirForSubagent(procEnv []string) string {
	fallbackCfgDir := ""
	if s.driver != nil {
		fallbackCfgDir = s.driver.configDirForInstance(s.providerInstanceID)
	}
	return settings.ResolveConfigDir(fallbackCfgDir, procEnv)
}

type workflowMemberTranscriptDrainOpts struct {
	cfgDir            string
	transcriptDir     string
	agentID           string
	memberState       *claudeWorkflowMemberState
	coordSettled      bool
	memberSettled     bool
	stopRequestedAtMs int64
	completedAtMs     int64
	resultPreview     string
}

func (s *Session) drainWorkflowMemberTranscript(opts workflowMemberTranscriptDrainOpts) ([]agentproto.TurnItem, bool) {
	ms := opts.memberState
	if opts.transcriptDir == "" || opts.agentID == "" || ms == nil {
		return nil, true
	}
	var changed []agentproto.TurnItem
	drained := false
	drainOnce := func() {
		for i := 0; i < workflowMaxDrainReads; i++ {
			lines, nextCursor, truncated, ok := settings.ReadContainedWorkflowTranscript(opts.cfgDir, opts.transcriptDir, opts.agentID, ms.cursor)
			if !ok {
				break
			}
			ms.transcriptRead = true
			advanced := nextCursor.Offset != ms.cursor.Offset
			ms.cursor = nextCursor
			for _, ln := range lines {
				changed = append(changed, ms.projector.applyEntry(ln, opts.stopRequestedAtMs)...)
			}
			if !truncated || !advanced {
				drained = true
				break
			}
		}
	}
	drainOnce()

	if opts.coordSettled && opts.memberSettled && ms.transcriptRead && !ms.projector.turnEnded && !ms.projector.resultShown && strings.TrimSpace(opts.resultPreview) != "" {
		endAt := time.Now()
		if opts.completedAtMs > 0 {
			endAt = time.UnixMilli(opts.completedAtMs)
		}
		waitLeft := workflowMemberFlushWait - time.Since(endAt)
		if waitLeft > workflowMemberFlushWait {
			waitLeft = workflowMemberFlushWait
		}
		if waitLeft > 0 {
			time.Sleep(waitLeft)
			drainOnce()
		}
	}
	return changed, drained
}

func (s *Session) upsertWorkflowMemberChildSession(
	coordSessionID, coordNativeID, coordModel string,
	member agentproto.SubagentWorkflowAgent,
	effStatus string,
	restarted bool,
) string {
	if s.driver == nil || s.driver.svc == nil || coordSessionID == "" {
		return member.ChildSessionID
	}
	subID := fmt.Sprintf("claude-wf-member:%s:%d", coordSessionID, member.Index)
	prompt := agentsvc.FirstNonEmptyString(member.Prompt, member.Label)
	model := agentsvc.FirstNonEmptyString(member.Model, coordModel)
	childSess, _, _, err := s.driver.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: coordSessionID,
		ParentThreadID:  coordNativeID,
		SubagentID:      subID,
		TaskType:        "workflow_member",
		Title:           member.Label,
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          protocol.WorkflowMemberStatusToSubagentStatus(effStatus),
		Model:           model,
		ReasoningEffort: member.Effort,
		Prompt:          prompt,
		Result:          member.Result,
		StartedAtMs:     member.StartedAtMs,
		CompletedAtMs:   member.CompletedAtMs,
		AllowReopen:     restarted,
	})
	if err == nil && childSess.ID != "" {
		return childSess.ID
	}
	return member.ChildSessionID
}

type workflowMemberProjectContext struct {
	tid               string
	coordSessionID    string
	coordNativeID     string
	coordModel        string
	coordStatus       string
	coordSettled      bool
	stopRequestedAtMs int64
	cfgDir            string
	transcriptDir     string
}

func (s *Session) projectOneClaudeWorkflowMember(
	ctx workflowMemberProjectContext,
	member *agentproto.SubagentWorkflowAgent,
	prev *claudeWorkflowMemberState,
) *claudeWorkflowMemberState {
	prevStatus := ""
	prevAttempt := 1
	if prev != nil {
		prevStatus = prev.status
		prevAttempt = max(1, prev.attempt)
	}
	effStatus := protocol.ResolveEffectiveWorkflowMemberStatus(ctx.coordStatus, member.State, ctx.stopRequestedAtMs, prevStatus)
	member.State = effStatus
	memberSettled := agentproto.IsWorkflowMemberSettled(effStatus)
	attempt := max(1, member.Attempt)
	restarted := prev != nil && attempt > prevAttempt
	agentChanged := prev != nil && member.AgentID != "" && prev.agentID != "" && prev.agentID != member.AgentID
	projectorReset := restarted || agentChanged
	if restarted {
		member.CompletedAtMs = 0
	} else if memberSettled && member.CompletedAtMs <= 0 {
		member.CompletedAtMs = time.Now().UnixMilli()
	}

	var ms *claudeWorkflowMemberState
	if prev == nil || projectorReset {
		ms = &claudeWorkflowMemberState{projector: newClaudeTranscriptProjector()}
		if prev != nil {
			ms.childSessionID = prev.childSessionID
		}
	} else {
		ms = prev
		if ms.projector == nil {
			ms.projector = newClaudeTranscriptProjector()
		}
	}

	childID := s.upsertWorkflowMemberChildSession(ctx.coordSessionID, ctx.coordNativeID, ctx.coordModel, *member, effStatus, projectorReset)
	if childID != "" {
		member.ChildSessionID = childID
		ms.childSessionID = childID
	}

	prompt := agentsvc.FirstNonEmptyString(member.Prompt, member.Label)
	var liveItems []agentproto.TurnItem
	if openIt, openChanged := ms.projector.ensureOpeningItem(fmt.Sprintf("wf-member-%d-prompt-%d", member.Index, attempt), prompt, "", member.StartedAtMs); openChanged {
		liveItems = append(liveItems, openIt)
	}

	needTranscript := ctx.transcriptDir != "" && member.AgentID != "" &&
		(!memberSettled ||
			(!ctx.coordSettled && (restarted || ms.transcriptReadAttempts < 3)) ||
			(ctx.coordSettled && (restarted || !ms.finalTranscriptRead)))
	drained := true
	if needTranscript {
		if memberSettled {
			ms.transcriptReadAttempts++
		}
		txChanged, txDrained := s.drainWorkflowMemberTranscript(workflowMemberTranscriptDrainOpts{
			cfgDir:            ctx.cfgDir,
			transcriptDir:     ctx.transcriptDir,
			agentID:           member.AgentID,
			memberState:       ms,
			coordSettled:      ctx.coordSettled,
			memberSettled:     memberSettled,
			stopRequestedAtMs: ctx.stopRequestedAtMs,
			completedAtMs:     member.CompletedAtMs,
			resultPreview:     member.Result,
		})
		liveItems = append(liveItems, txChanged...)
		drained = txDrained
		if ms.projector.effort != "" && member.Effort == "" {
			member.Effort = ms.projector.effort
		}
		if ms.projector.model != "" && member.Model == "" {
			member.Model = ms.projector.model
		}
	}
	if memberSettled {
		toolEndStatus := "interrupted"
		if effStatus == "failed" {
			toolEndStatus = "failed"
		}
		liveItems = append(liveItems, ms.projector.settleOpenTools(member.CompletedAtMs, toolEndStatus)...)
		if trimmedRes := strings.TrimSpace(member.Result); trimmedRes != "" {
			if fbIt, fbAdded := ms.projector.ensureFallbackResult(fmt.Sprintf("wf-member-%d-result-%d", member.Index, attempt), "Partial answer from workflow progress:\n\n"+trimmedRes, member.CompletedAtMs); fbAdded {
				liveItems = append(liveItems, fbIt)
			}
		}
	}

	if ms.childSessionID != "" && s.driver != nil && s.driver.svc != nil {
		turnID := fmt.Sprintf("wf-member-%d", member.Index)
		turnStatus := "inProgress"
		if memberSettled {
			turnStatus = effStatus
		}
		turns := ms.projector.buildHydrateTurns(turnID, turnStatus, member.StartedAtMs, member.CompletedAtMs)
		liveEvents := buildChildTranscriptEvents(turnID, liveItems, memberSettled, effStatus, projectorReset)
		s.driver.svc.SyncSubagentChildTranscript(ms.childSessionID, turns, liveEvents)
	}

	ms.status = effStatus
	ms.attempt = attempt
	ms.agentID = member.AgentID
	ms.label = member.Label
	ms.prompt = prompt
	ms.model = agentsvc.FirstNonEmptyString(member.Model, ctx.coordModel)
	ms.result = member.Result
	if memberSettled && ms.transcriptRead && drained && ms.projector.textShown && ctx.coordSettled {
		ms.finalTranscriptRead = true
	}
	return ms
}

func (s *Session) applyProjectedWorkflowMembersLocked(tid string, wf *agentproto.SubagentWorkflowMeta, updatedStates map[int]*claudeWorkflowMemberState) {
	cur := s.tasks.subagents[tid]
	if cur == nil || cur.workflow == nil {
		return
	}
	for _, ag := range wf.Agents {
		for j := range cur.workflow.Agents {
			if cur.workflow.Agents[j].Index == ag.Index {
				if ag.ChildSessionID != "" {
					cur.workflow.Agents[j].ChildSessionID = ag.ChildSessionID
				}
				if ag.Effort != "" && cur.workflow.Agents[j].Effort == "" {
					cur.workflow.Agents[j].Effort = ag.Effort
				}
				if ag.Model != "" && cur.workflow.Agents[j].Model == "" {
					cur.workflow.Agents[j].Model = ag.Model
				}
				if cur.workflow.Agents[j].State == "queued" || cur.workflow.Agents[j].State == "running" || ag.State == "cancelled" {
					cur.workflow.Agents[j].State = ag.State
				}
				if ag.CompletedAtMs > 0 && cur.workflow.Agents[j].CompletedAtMs <= 0 {
					cur.workflow.Agents[j].CompletedAtMs = ag.CompletedAtMs
				}
				break
			}
		}
	}
	if cur.members == nil {
		cur.members = make(map[int]*claudeWorkflowMemberState, len(updatedStates))
	}
	for idx, ms := range updatedStates {
		cur.members[idx] = ms
	}
}

func (s *Session) projectClaudeWorkflowMembers(taskID string) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return
	}
	s.tasks.wfProjectMu.Lock()
	defer s.tasks.wfProjectMu.Unlock()

	s.mu.Lock()
	sub := s.tasks.subagents[tid]
	if sub == nil || sub.workflow == nil || len(sub.workflow.Agents) == 0 {
		s.mu.Unlock()
		return
	}
	ctx := workflowMemberProjectContext{
		tid:               tid,
		coordSessionID:    sub.childSessionID,
		coordNativeID:     agentsvc.FirstNonEmptyString(sub.nativeSessionID, s.nativeThreadID),
		coordModel:        agentsvc.FirstNonEmptyString(sub.model, s.model),
		coordStatus:       agentsvc.FirstNonEmptyString(sub.status, agentproto.SubagentStatusRunning),
		stopRequestedAtMs: sub.stopRequestedAtMs,
	}
	ctx.coordSettled = agentproto.IsSubagentSettledStatus(ctx.coordStatus)
	wf := sub.workflow.Clone()
	procEnv := s.procState.procEnv
	if sub.members == nil {
		sub.members = make(map[int]*claudeWorkflowMemberState)
	}
	prevStates := make(map[int]*claudeWorkflowMemberState, len(sub.members))
	for idx, ms := range sub.members {
		cp := *ms
		prevStates[idx] = &cp
	}
	s.mu.Unlock()

	ctx.cfgDir = s.effectiveConfigDirForSubagent(procEnv)
	if wf.RunHandles != nil {
		ctx.transcriptDir = strings.TrimSpace(wf.RunHandles.TranscriptDir)
	}

	updatedStates := make(map[int]*claudeWorkflowMemberState, len(wf.Agents))
	for i := range wf.Agents {
		updatedStates[wf.Agents[i].Index] = s.projectOneClaudeWorkflowMember(ctx, &wf.Agents[i], prevStates[wf.Agents[i].Index])
	}

	s.mu.Lock()
	s.applyProjectedWorkflowMembersLocked(tid, wf, updatedStates)
	s.mu.Unlock()
}

func buildChildTranscriptEvents(turnID string, changedItems []agentproto.TurnItem, settled bool, settledStatus string, reset bool) []agentproto.SessionEvent {
	if reset {
		return []agentproto.SessionEvent{{
			Type:   "session_history_refreshed",
			TurnID: turnID,
		}}
	}
	if len(changedItems) == 0 && !settled {
		return nil
	}
	evs := make([]agentproto.SessionEvent, 0, len(changedItems)+1)
	for i := range changedItems {
		it := changedItems[i]
		evType := "item_completed"
		if it.Status == "running" {
			evType = "item_started"
		}
		evs = append(evs, agentproto.SessionEvent{
			Type:       evType,
			TurnID:     turnID,
			ItemID:     it.ID,
			Status:     it.Status,
			Text:       it.Text,
			DurationMs: it.DurationMs,
			Item:       &it,
		})
	}
	if settled {
		turnStatus := "completed"
		switch settledStatus {
		case agentproto.SubagentStatusFailed:
			turnStatus = "failed"
		case agentproto.SubagentStatusInterrupted, "cancelled":
			turnStatus = "interrupted"
		}
		evs = append(evs, agentproto.SessionEvent{
			Type:   "turn_completed",
			TurnID: turnID,
			Status: turnStatus,
		})
	}
	return evs
}
