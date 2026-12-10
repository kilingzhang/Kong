//go:build !ios && !android

package codex

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) recordChildThreadsFromItem(threadID string, raw protocol.ThreadItem) {
	if raw == nil {
		return
	}
	registerLink := func(parent, child string) {
		d.registerChildThread(parent, child)
		if d.svc != nil {
			d.svc.RegisterChildThread(parent, child)
		}
	}
	switch it := raw.(type) {
	case *protocol.CollabAgentToolCallThreadItem:
		if it == nil {
			return
		}
		parent := strings.TrimSpace(it.SenderThreadId)
		if parent == "" {
			parent = strings.TrimSpace(threadID)
		}
		for _, rcv := range it.ReceiverThreadIds {
			registerLink(parent, rcv)
		}
		for agentID := range it.AgentsStates {
			registerLink(parent, agentID)
		}
	case *protocol.SubAgentActivityThreadItem:
		if it != nil {
			registerLink(threadID, it.AgentThreadID)
		}
	}
}

func (d *Driver) enrichSessionThreadItem(sessionID, threadID string, raw protocol.ThreadItem, ti *agentproto.TurnItem) {
	if ti == nil {
		return
	}
	d.recordChildThreadsFromItem(threadID, raw)
	if ti.Kind == "command" && ti.Status == "declined" && strings.TrimSpace(ti.Output) == "" {
		if rationale := d.turnTrack.deniedRationaleFor(threadID, ti.ID); rationale != "" {
			ti.Output = "Auto-review denied this command: " + rationale
			ti.HasDetail = true
		}
	}
	img, ok := raw.(*protocol.ImageGenerationThreadItem)
	if !ok || img == nil || d.svc == nil {
		return
	}
	if len(ti.Media) == 0 && img.Result != nil && *img.Result != "" {
		if saved, ok := d.svc.MaterializeInlineImage(sessionID, "generated", img.ID, *img.Result); ok {
			ti.Media = []agentproto.MediaInput{{
				Kind: agentproto.MediaKindLocalImage,
				Path: saved,
				Name: filepath.Base(saved),
			}}
			if ti.Query == "" {
				ti.Query = saved
			}
			if ti.Status != "failed" {
				ti.Output = ""
			}
		}
	}
}

func (d *Driver) enrichHydratedTurns(sessionID, threadID string, rawTurns []protocol.Turn, turns []agentproto.HydrateTurn) {
	if len(rawTurns) == 0 || len(turns) == 0 {
		return
	}
	rawByTurnAndID := make(map[string]protocol.ThreadItem)
	for _, rt := range rawTurns {
		for _, wrapped := range rt.Items {
			if wrapped.Value == nil {
				continue
			}
			if id := threadItemID(wrapped.Value); id != "" {
				rawByTurnAndID[turnItemMapKey(rt.ID, id)] = wrapped.Value
			}
		}
	}
	for i := range turns {
		tid := turns[i].TurnID
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			if raw, ok := rawByTurnAndID[turnItemMapKey(tid, it.ID)]; ok {
				d.enrichSessionThreadItem(sessionID, threadID, raw, it)
			}
		}
	}
}

func clientIDMapFromTurns(rawTurns []protocol.Turn) map[string]string {
	if len(rawTurns) == 0 {
		return nil
	}
	out := make(map[string]string)
	for _, rt := range rawTurns {
		for _, w := range rt.Items {
			if cid := userMessageClientID(w.Value); cid != "" {
				if id := threadItemID(w.Value); id != "" {
					out[id] = cid
				}
			}
		}
	}
	return out
}

func extractFoldedSubagentTurns(parentTID string, rawTurns []protocol.Turn, turns []agentproto.HydrateTurn) []agentsvc.FoldedSubagentTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]agentsvc.FoldedSubagentTurn, 0, len(turns))
	for tIdx := range turns {
		turn := &turns[tIdx]
		rawByID := make(map[string]protocol.ThreadItem)
		if tIdx < len(rawTurns) {
			for _, rw := range rawTurns[tIdx].Items {
				if rw.Value == nil {
					continue
				}
				if id := threadItemID(rw.Value); id != "" {
					rawByID[id] = rw.Value
				}
			}
		}
		var (
			dropIdx []int
			records []agentsvc.FoldedSubagentRecord
		)
		for idx, it := range turn.Items {
			raw := rawByID[it.ID]
			switch r := raw.(type) {
			case *protocol.SubAgentActivityThreadItem:
				dropIdx = append(dropIdx, idx)
				if r == nil || r.Kind == protocol.SubAgentActivityKindInteracted || isRootAgentPath(r.AgentPath) {
					continue
				}
				childTID := strings.TrimSpace(r.AgentThreadID)
				if childTID == "" || childTID == parentTID {
					continue
				}
				effort := ""
				if r.ReasoningEffort != nil {
					effort = string(*r.ReasoningEffort)
				}
				var status string
				switch r.Kind {
				case protocol.SubAgentActivityKindStarted:
					status = agentproto.SubagentStatusRunning
				case protocol.SubAgentActivityKindCompleted:
					status = agentproto.SubagentStatusCompleted
				case protocol.SubAgentActivityKindInterrupted:
					status = agentproto.SubagentStatusInterrupted
				}
				endMs := derefInt64Ptr(r.CompletedAtMs)
				if r.Kind == protocol.SubAgentActivityKindStarted {
					endMs = 0
				}
				records = append(records, agentsvc.FoldedSubagentRecord{
					ItemIndex:     idx,
					CallID:        strings.TrimSpace(r.ID),
					ChildThreadID: childTID,
					AgentPath:     strings.TrimSpace(r.AgentPath),
					Status:        status,
					IsSpawn:       r.Kind == protocol.SubAgentActivityKindStarted,
					LoadPrompts:   true,
					Model:         strings.TrimSpace(derefStr(r.Model)),
					Effort:        effort,
					StartedAtMs:   derefInt64Ptr(r.StartedAtMs),
					CompletedAtMs: endMs,
				})
			case *protocol.CollabAgentToolCallThreadItem:
				dropIdx = append(dropIdx, idx)
				if r == nil {
					continue
				}
				senderTID := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(r.SenderThreadId), parentTID)
				childIDs := collectCollabChildIDs(r, senderTID, parentTID)
				if len(childIDs) == 0 {
					continue
				}
				isSpawn := r.Tool == protocol.CollabAgentToolSpawnAgent
				model := strings.TrimSpace(derefStr(r.Model))
				effort := ""
				if r.ReasoningEffort != nil {
					effort = string(*r.ReasoningEffort)
				}
				prompt := strings.TrimSpace(derefStr(r.Prompt))
				for _, childTID := range childIDs {
					state, hasState := r.AgentsStates[childTID]
					var (
						status          string
						result          string
						preserveSettled bool
					)
					if hasState {
						status = mapCollabAgentStatusToSubagent(state.Status, "")
						preserveSettled = state.Status == protocol.CollabAgentStatusShutdown
						if state.Message != nil && strings.TrimSpace(*state.Message) != "" {
							result = strings.TrimSpace(*state.Message)
						}
					} else if isSpawn {
						switch r.Status {
						case protocol.CollabAgentToolCallStatusFailed:
							status = agentproto.SubagentStatusFailed
						case protocol.CollabAgentToolCallStatusInterrupted:
							status = agentproto.SubagentStatusInterrupted
						default:
							status = agentproto.SubagentStatusSpawning
						}
					}
					records = append(records, agentsvc.FoldedSubagentRecord{
						ItemIndex:             idx,
						ChildThreadID:         childTID,
						Status:                status,
						HasState:              hasState,
						PreserveSettledStatus: preserveSettled,
						IsSpawn:               isSpawn,
						Model:                 model,
						Effort:                effort,
						Prompt:                prompt,
						Result:                result,
						StartedAtMs:           derefInt64Ptr(r.StartedAtMs),
						CompletedAtMs:         derefInt64Ptr(r.CompletedAtMs),
					})
				}
			}
		}
		if len(dropIdx) > 0 || len(records) > 0 {
			out = append(out, agentsvc.FoldedSubagentTurn{
				TurnIndex:   tIdx,
				DropIndices: dropIdx,
				Records:     records,
			})
		}
	}
	return out
}

func turnItemMapKey(turnID, itemID string) string {
	return turnID + "\x00" + itemID
}
