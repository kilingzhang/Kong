//go:build !ios && !android

package codex

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) handleParentSubagentWireItem(sess agentproto.Session, threadID, turnID string, raw protocol.ThreadItem) bool {
	if raw == nil || d.svc == nil {
		return false
	}
	sessTID := sess.ActiveNativeThreadID()
	switch it := raw.(type) {
	case *protocol.SubAgentActivityThreadItem:
		if it == nil {
			return true
		}
		agentPath := strings.TrimSpace(it.AgentPath)
		childTID := strings.TrimSpace(it.AgentThreadID)
		if it.Kind == protocol.SubAgentActivityKindInteracted || isRootAgentPath(agentPath) || childTID == "" || childTID == threadID || childTID == sessTID {
			return true
		}
		var subStatus string
		createMissing := false
		switch it.Kind {
		case protocol.SubAgentActivityKindStarted:
			subStatus = agentproto.SubagentStatusRunning
			createMissing = true
		case protocol.SubAgentActivityKindCompleted:
			subStatus = agentproto.SubagentStatusCompleted
		case protocol.SubAgentActivityKindInterrupted:
			subStatus = agentproto.SubagentStatusInterrupted
		}
		model := strings.TrimSpace(derefStr(it.Model))
		effort := ""
		if it.ReasoningEffort != nil {
			effort = string(*it.ReasoningEffort)
		}
		d.registerChildThread(threadID, childTID)
		d.svc.SyncSubagentAndEmit(agentsvc.SubagentSyncInput{
			ParentSess:     sess,
			ParentThreadID: threadID,
			ParentTurnID:   turnID,
			ChildThreadID:  childTID,
			AgentPath:      agentPath,
			Status:         subStatus,
			Model:          model,
			ModelExplicit:  model != "",
			Effort:         effort,
			StartedAtMs:    derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:  derefInt64Ptr(it.CompletedAtMs),
			CreateMissing:  createMissing,
		})
		return true

	case *protocol.CollabAgentToolCallThreadItem:
		if it == nil {
			return true
		}
		senderTID := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(it.SenderThreadId), threadID)
		childIDs := collectCollabChildIDs(it, senderTID, sessTID)
		if len(childIDs) == 0 {
			return true
		}
		isSpawn := it.Tool == protocol.CollabAgentToolSpawnAgent
		prompt := strings.TrimSpace(derefStr(it.Prompt))
		model := strings.TrimSpace(derefStr(it.Model))
		effort := ""
		if it.ReasoningEffort != nil {
			effort = string(*it.ReasoningEffort)
		}
		for _, childTID := range childIDs {
			existing, _, _ := d.svc.FindSessionByThreadIDAny(childTID)
			existingStatus := ""
			if existing.ProviderSubagent != nil {
				existingStatus = existing.ProviderSubagent.Status
			}
			state, hasState := it.AgentsStates[childTID]
			var subStatus string
			if hasState {
				subStatus = mapCollabAgentStatusToSubagent(state.Status, existingStatus)
			} else if isSpawn {
				switch it.Status {
				case protocol.CollabAgentToolCallStatusFailed:
					subStatus = agentproto.SubagentStatusFailed
				case protocol.CollabAgentToolCallStatusInterrupted:
					subStatus = agentproto.SubagentStatusInterrupted
				default:
					subStatus = agentproto.SubagentStatusSpawning
				}
			} else {
				switch it.Tool {
				case protocol.CollabAgentToolCloseAgent:
					if it.Status == protocol.CollabAgentToolCallStatusCompleted && existingStatus != "" && !agentproto.IsSubagentSettledStatus(existingStatus) {
						subStatus = agentproto.SubagentStatusInterrupted
					}
				case protocol.CollabAgentToolInterruptAgent:
					if it.Status == protocol.CollabAgentToolCallStatusCompleted {
						subStatus = agentproto.SubagentStatusInterrupted
					}
				}
			}
			var resultMsg string
			if hasState && state.Message != nil {
				resultMsg = strings.TrimSpace(*state.Message)
			}
			completedMs := derefInt64Ptr(it.CompletedAtMs)
			if !agentproto.IsSubagentSettledStatus(subStatus) {
				completedMs = 0
			}
			d.registerChildThread(senderTID, childTID)
			d.svc.SyncSubagentAndEmit(agentsvc.SubagentSyncInput{
				ParentSess:     sess,
				ParentThreadID: senderTID,
				ParentTurnID:   turnID,
				ChildThreadID:  childTID,
				Status:         subStatus,
				Model:          model,
				ModelExplicit:  model != "",
				Effort:         effort,
				Prompt:         prompt,
				Result:         resultMsg,
				StartedAtMs:    derefInt64Ptr(it.StartedAtMs),
				CompletedAtMs:  completedMs,
				CreateMissing:  isSpawn,
			})
		}
		return true

	default:
		return false
	}
}

func subagentStatusFromThreadStatus(ts protocol.ThreadStatus) string {
	switch ts.(type) {
	case *protocol.ThreadStatusActive, protocol.ThreadStatusActive:
		return agentproto.SubagentStatusRunning
	case *protocol.ThreadStatusSystemError, protocol.ThreadStatusSystemError:
		return agentproto.SubagentStatusFailed
	default:
		return agentproto.SubagentStatusCompleted
	}
}

// InterruptChildThreadTurn interrupts an active turn on a subagent child thread.
func (d *Driver) InterruptChildThreadTurn(ctx context.Context, threadID, turnID string) error {
	tid := strings.TrimSpace(threadID)
	tID := strings.TrimSpace(turnID)
	if tid == "" || tID == "" {
		return nil
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return nil
	}
	_, err := proc.Client.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
		ThreadID: tid,
		TurnID:   tID,
	})
	return err
}

// ReadSubagentThreadHeader inspects upstream metadata for childThreadID.
func (d *Driver) ReadSubagentThreadHeader(ctx context.Context, childThreadID string) (agentsvc.SubagentThreadHeader, bool) {
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return agentsvc.SubagentThreadHeader{}, false
	}
	var (
		th             protocol.Thread
		explicitModel  string
		explicitEffort string
	)
	readResp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
		ThreadID:     childThreadID,
		IncludeTurns: protocol.Ptr(false),
	})
	if err == nil {
		th = readResp.Thread
		explicitModel = strings.TrimSpace(derefStr(th.Model))
		if th.ReasoningEffort != nil {
			explicitEffort = string(*th.ReasoningEffort)
		}
	} else {
		params := protocol.ThreadResumeParams{
			ThreadID:     childThreadID,
			ExcludeTurns: protocol.Ptr(true),
		}
		if d.svc != nil {
			if sess, proj, _, found := d.svc.ResolveApprovalOwnerByThreadID(childThreadID); found {
				if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
					return agentsvc.SubagentThreadHeader{}, false
				}
				if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection); instr != "" {
					params.DeveloperInstructions = &instr
				}
			}
		}
		resumeResp, rErr := proc.Client.Thread.Resume(ctx, params)
		if rErr != nil {
			return agentsvc.SubagentThreadHeader{}, false
		}
		th = resumeResp.Thread
		explicitModel = agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(resumeResp.Model), strings.TrimSpace(derefStr(th.Model)))
		if resumeResp.ReasoningEffort != nil {
			explicitEffort = string(*resumeResp.ReasoningEffort)
		} else if th.ReasoningEffort != nil {
			explicitEffort = string(*th.ReasoningEffort)
		}
	}
	agentPath, role, nickname := extractSubagentMetaFromThread(th)
	return agentsvc.SubagentThreadHeader{
		ThreadID:       th.ID,
		ParentThreadID: extractParentThreadFromThread(th),
		Name:           strings.TrimSpace(derefStr(th.Name)),
		Path:           strings.TrimSpace(derefStr(th.Path)),
		AgentPath:      agentPath,
		Role:           role,
		Nickname:       nickname,
		Model:          explicitModel,
		Effort:         explicitEffort,
		Status:         threadStatusToSessionStatus(th.Status.Value),
		ModelProvider:  strings.TrimSpace(th.ModelProvider),
	}, true
}

// ResolveThreadRolloutPath returns the JSONL rollout file path for threadID if loaded or readable.
func (d *Driver) ResolveThreadRolloutPath(ctx context.Context, threadID string) (string, bool) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return "", false
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return "", false
	}
	resp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{ThreadID: tid})
	if err != nil || resp.Thread.Path == nil {
		return "", false
	}
	p := strings.TrimSpace(*resp.Thread.Path)
	if p == "" {
		return "", false
	}
	agentsvc.RecordCodexRolloutPath(tid, p)
	return filepath.Clean(p), true
}

func isSubagentThreadSource(th protocol.Thread) bool {
	if th.ParentThreadID != nil && strings.TrimSpace(*th.ParentThreadID) != "" {
		return true
	}
	switch th.Source.Value.(type) {
	case *protocol.SessionSourceSubAgent, protocol.SessionSourceSubAgent:
		return true
	default:
		return false
	}
}

func extractParentThreadFromThread(th protocol.Thread) string {
	if th.ParentThreadID != nil && strings.TrimSpace(*th.ParentThreadID) != "" {
		return strings.TrimSpace(*th.ParentThreadID)
	}
	extractFromSub := func(sub protocol.SubAgentSource) string {
		switch sp := sub.(type) {
		case *protocol.SubAgentSourceThreadSpawn:
			if sp != nil {
				return strings.TrimSpace(sp.ThreadSpawn.ParentThreadID)
			}
		case protocol.SubAgentSourceThreadSpawn:
			return strings.TrimSpace(sp.ThreadSpawn.ParentThreadID)
		}
		return ""
	}
	switch src := th.Source.Value.(type) {
	case *protocol.SessionSourceSubAgent:
		if src != nil {
			return extractFromSub(src.SubAgent)
		}
	case protocol.SessionSourceSubAgent:
		return extractFromSub(src.SubAgent)
	}
	return ""
}

func extractSubagentMetaFromThread(th protocol.Thread) (agentPath, role, nickname string) {
	role = strings.TrimSpace(derefStr(th.AgentRole))
	nickname = strings.TrimSpace(derefStr(th.AgentNickname))
	extractSpawn := func(sub protocol.SubAgentSource) {
		switch sp := sub.(type) {
		case *protocol.SubAgentSourceThreadSpawn:
			if sp != nil {
				agentPath = agentsvc.FirstNonEmptyTrimmed(agentPath, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentPath)))
				role = agentsvc.FirstNonEmptyTrimmed(role, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentRole)))
				nickname = agentsvc.FirstNonEmptyTrimmed(nickname, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentNickname)))
			}
		case protocol.SubAgentSourceThreadSpawn:
			agentPath = agentsvc.FirstNonEmptyTrimmed(agentPath, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentPath)))
			role = agentsvc.FirstNonEmptyTrimmed(role, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentRole)))
			nickname = agentsvc.FirstNonEmptyTrimmed(nickname, strings.TrimSpace(derefStr(sp.ThreadSpawn.AgentNickname)))
		}
	}
	switch src := th.Source.Value.(type) {
	case *protocol.SessionSourceSubAgent:
		if src != nil {
			extractSpawn(src.SubAgent)
		}
	case protocol.SessionSourceSubAgent:
		extractSpawn(src.SubAgent)
	}
	return agentPath, role, nickname
}

func collectCollabChildIDs(it *protocol.CollabAgentToolCallThreadItem, parentThreadID, sessionThreadID string) []string {
	if it == nil {
		return nil
	}
	seen := make(map[string]bool, len(it.ReceiverThreadIds)+len(it.AgentsStates))
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || id == parentThreadID || id == sessionThreadID || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range it.ReceiverThreadIds {
		add(id)
	}
	if len(it.AgentsStates) > 0 {
		keys := make([]string, 0, len(it.AgentsStates))
		for id := range it.AgentsStates {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		for _, id := range keys {
			add(id)
		}
	}
	return out
}

func mapCollabAgentStatusToSubagent(st protocol.CollabAgentStatus, currentStatus string) string {
	switch st {
	case protocol.CollabAgentStatusPendingInit:
		return agentproto.SubagentStatusSpawning
	case protocol.CollabAgentStatusRunning:
		return agentproto.SubagentStatusRunning
	case protocol.CollabAgentStatusCompleted:
		return agentproto.SubagentStatusCompleted
	case protocol.CollabAgentStatusInterrupted:
		return agentproto.SubagentStatusInterrupted
	case protocol.CollabAgentStatusErrored, protocol.CollabAgentStatusNotFound:
		return agentproto.SubagentStatusFailed
	case protocol.CollabAgentStatusShutdown:
		if currentStatus == agentproto.SubagentStatusCompleted || currentStatus == agentproto.SubagentStatusFailed {
			return currentStatus
		}
		return agentproto.SubagentStatusInterrupted
	default:
		return ""
	}
}

func isRootAgentPath(agentPath string) bool {
	trimmed := strings.TrimSpace(agentPath)
	return strings.EqualFold(trimmed, "/root") || strings.EqualFold(trimmed, "root")
}

func threadStatusToSessionStatus(status protocol.ThreadStatus) string {
	switch status.(type) {
	case protocol.ThreadStatusActive, *protocol.ThreadStatusActive:
		return "running"
	case protocol.ThreadStatusSystemError, *protocol.ThreadStatusSystemError:
		return "error"
	default:
		return "idle"
	}
}
