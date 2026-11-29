//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

type agySubagentArgItem struct {
	Role   string `json:"Role"`
	Prompt string `json:"Prompt"`
	Model  string `json:"Model"`
}

type agySubagentUpdateInput struct {
	prev             agentproto.TurnItem
	u                agyRawToolUpdate
	subagents        []agySubagentArgItem
	inRole           string
	inPrompt         string
	inModel          string
	launchedChildren []agentsvc.AntigravitySubagentLaunch
	mergedOutput     string
	title            string
	isSwarmAdd       bool
}

func applyAntigravitySubagentItemUpdate(out *agentproto.TurnItem, cfg agySubagentUpdateInput) {
	out.Kind = "subagent"
	if cfg.isSwarmAdd {
		out.ToolName = "swarm"
	} else {
		out.ToolName = "invoke_subagent"
	}
	nowMs := time.Now().UnixMilli()
	if out.StartedAtMs <= 0 {
		out.StartedAtMs = nowMs
	}
	isAsyncLaunchReceipt := len(cfg.launchedChildren) > 0 && out.Status == "completed"
	if isAsyncLaunchReceipt {
		// Antigravity 1.5+ returns status="completed" immediately after spawning async children.
		out.Status = "running"
		out.CompletedAtMs = 0
	}
	subStatus := agentproto.SubagentStatusRunning
	switch out.Status {
	case "completed":
		subStatus = agentproto.SubagentStatusCompleted
		if out.CompletedAtMs <= 0 {
			out.CompletedAtMs = nowMs
		}
	case "failed":
		subStatus = agentproto.SubagentStatusFailed
		if out.CompletedAtMs <= 0 {
			out.CompletedAtMs = nowMs
		}
	case "interrupted", "declined":
		subStatus = agentproto.SubagentStatusInterrupted
		if out.CompletedAtMs <= 0 {
			out.CompletedAtMs = nowMs
		}
	}
	if cfg.isSwarmAdd {
		if subs, txt, ok := buildAntigravitySwarmSubagents(cfg.u, cfg.prev.Subagents, subStatus, out.StartedAtMs, out.CompletedAtMs, cfg.mergedOutput, cfg.title); ok {
			out.Subagents = subs
			if txt != "" && out.Text == "" {
				out.Text = txt
			}
		}
	} else if len(cfg.subagents) > 0 {
		subs := make([]agentproto.SubagentStateMeta, 0, len(cfg.subagents))
		roles := make([]string, 0, len(cfg.subagents))
		for idx, sb := range cfg.subagents {
			role := strings.TrimSpace(sb.Role)
			if role != "" {
				roles = append(roles, role)
			}
			subID := fmt.Sprintf("antigravity:%s:%d", cfg.u.ToolCallID, idx)
			if len(cfg.subagents) == 1 {
				subID = "antigravity:" + cfg.u.ToolCallID
			}
			var existing agentproto.SubagentStateMeta
			if idx < len(cfg.prev.Subagents) {
				existing = cfg.prev.Subagents[idx]
			}
			subs = append(subs, agentproto.SubagentStateMeta{
				SubagentID:    agentsvc.FirstNonEmptyString(existing.SubagentID, subID),
				SessionID:     existing.SessionID,
				ThreadID:      existing.ThreadID,
				Role:          agentsvc.FirstNonEmptyString(role, existing.Role),
				Title:         agentsvc.FirstNonEmptyString(role, existing.Title, "Antigravity subagent"),
				Origin:        agentproto.SubagentOriginProviderNative,
				Model:         agentsvc.FirstNonEmptyString(strings.TrimSpace(sb.Model), existing.Model),
				Status:        subStatus,
				Message:       agentsvc.FirstNonEmptyString(strings.TrimSpace(sb.Prompt), existing.Message),
				Result:        existing.Result,
				StartedAtMs:   firstNonZeroInt64(existing.StartedAtMs, out.StartedAtMs),
				CompletedAtMs: out.CompletedAtMs,
			})
		}
		out.Subagents = subs
		if len(roles) > 0 && out.Text == "" {
			out.Text = strings.Join(roles, ", ")
		}
	} else if cfg.inRole != "" || cfg.inPrompt != "" {
		var existing agentproto.SubagentStateMeta
		if len(cfg.prev.Subagents) > 0 {
			existing = cfg.prev.Subagents[0]
		}
		out.Subagents = []agentproto.SubagentStateMeta{{
			SubagentID:    agentsvc.FirstNonEmptyString(existing.SubagentID, "antigravity:"+cfg.u.ToolCallID),
			SessionID:     existing.SessionID,
			ThreadID:      existing.ThreadID,
			Role:          agentsvc.FirstNonEmptyString(cfg.inRole, existing.Role),
			Title:         agentsvc.FirstNonEmptyString(cfg.inRole, existing.Title, "Antigravity subagent"),
			Origin:        agentproto.SubagentOriginProviderNative,
			Model:         agentsvc.FirstNonEmptyString(cfg.inModel, existing.Model),
			Status:        subStatus,
			Message:       agentsvc.FirstNonEmptyString(cfg.inPrompt, existing.Message),
			Result:        existing.Result,
			StartedAtMs:   firstNonZeroInt64(existing.StartedAtMs, out.StartedAtMs),
			CompletedAtMs: out.CompletedAtMs,
		}}
		if cfg.inRole != "" && out.Text == "" {
			out.Text = cfg.inRole
		}
	} else if len(out.Subagents) == 0 {
		defaultMsg := cfg.title
		if !isAsyncLaunchReceipt {
			defaultMsg = agentsvc.FirstNonEmptyString(cfg.mergedOutput, cfg.title)
		}
		out.Subagents = []agentproto.SubagentStateMeta{{
			SubagentID:    "antigravity:" + cfg.u.ToolCallID,
			Title:         "Antigravity subagent",
			Origin:        agentproto.SubagentOriginProviderNative,
			Model:         cfg.inModel,
			Status:        subStatus,
			Message:       defaultMsg,
			StartedAtMs:   out.StartedAtMs,
			CompletedAtMs: out.CompletedAtMs,
		}}
	} else {
		for i := range out.Subagents {
			out.Subagents[i].Status = subStatus
			if isAsyncLaunchReceipt {
				out.Subagents[i].CompletedAtMs = 0
			} else if out.CompletedAtMs > 0 && out.Subagents[i].CompletedAtMs <= 0 {
				out.Subagents[i].CompletedAtMs = out.CompletedAtMs
			}
		}
	}
	if len(cfg.launchedChildren) > 0 {
		for len(out.Subagents) < len(cfg.launchedChildren) {
			out.Subagents = append(out.Subagents, agentproto.SubagentStateMeta{
				Origin:      agentproto.SubagentOriginProviderNative,
				Model:       cfg.inModel,
				Status:      subStatus,
				StartedAtMs: out.StartedAtMs,
			})
		}
		for i, ln := range cfg.launchedChildren {
			out.Subagents[i].ThreadID = ln.ConversationID
			out.Subagents[i].SubagentID = "antigravity:" + ln.ConversationID
			if out.Subagents[i].Origin == "" {
				out.Subagents[i].Origin = agentproto.SubagentOriginProviderNative
			}
			if out.Subagents[i].Role == "" && ln.Role != "" {
				out.Subagents[i].Role = ln.Role
			}
			if out.Subagents[i].Message == "" && ln.Prompt != "" {
				out.Subagents[i].Message = ln.Prompt
			}
			if out.Subagents[i].Title == "" || out.Subagents[i].Title == "Antigravity subagent" || out.Subagents[i].Title == "Antigravity subagent batch" {
				out.Subagents[i].Title = agentproto.FormatSubagentDisplayTitle("", out.Subagents[i].Role, out.Subagents[i].Message, ln.ConversationID)
			}
			out.Subagents[i].Status = subStatus
			if isAsyncLaunchReceipt {
				out.Subagents[i].CompletedAtMs = 0
			}
		}
	}
	if cfg.mergedOutput != "" {
		bounded := agentsvc.TruncateHeadTailUTF8Bytes(cfg.mergedOutput, agentsvc.MaxItemOutputBytes)
		out.Output = bounded
		if subStatus != agentproto.SubagentStatusRunning && !isAsyncLaunchReceipt {
			for i := range out.Subagents {
				if out.Subagents[i].Result == "" {
					out.Subagents[i].Result = bounded
				}
			}
		}
	}
}

func classifyAntigravitySwarmToolCall(
	u agyRawToolUpdate,
	rawTitle string,
	rawInputToolName string,
) (isSwarmAdd bool, swarmDisplayTitle string) {
	trimmedTitle := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawTitle)), "? ")
	lowerTool := strings.ToLower(strings.TrimSpace(rawInputToolName))
	isSwarm := lowerTool == "swarm" ||
		trimmedTitle == "swarm" ||
		trimmedTitle == "run swarm" ||
		trimmedTitle == "running swarm"
	if !isSwarm {
		return false, ""
	}
	var args struct {
		Action string   `json:"action"`
		Name   string   `json:"name"`
		Title  string   `json:"title"`
		Model  string   `json:"model"`
		Brief  string   `json:"brief"`
		Tasks  []string `json:"tasks"`
		N      *float64 `json:"n"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &args)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	target := strings.TrimPrefix(strings.TrimSpace(args.Name), "@")
	switch action {
	case "add":
		return true, ""
	case "status":
		return false, "Swarm status"
	case "models":
		return false, "Swarm models"
	case "title":
		if strings.TrimSpace(args.Title) != "" {
			return false, "Swarm title: " + strings.TrimSpace(args.Title)
		}
		return false, "Swarm title"
	case "kill":
		if target != "" {
			return false, "Kill @" + target
		}
		return false, "Kill swarm worker"
	case "model":
		if target != "" && strings.TrimSpace(args.Model) != "" {
			return false, fmt.Sprintf("Switch @%s to %s", target, strings.TrimSpace(args.Model))
		}
		if target != "" {
			return false, "Switch @" + target + " model"
		}
		return false, "Switch swarm model"
	default:
		if action != "" {
			return false, "Swarm " + action
		}
		return false, "Swarm"
	}
}

func buildAntigravitySwarmSubagents(
	u agyRawToolUpdate,
	prevSubagents []agentproto.SubagentStateMeta,
	subStatus string,
	startedAtMs int64,
	completedAtMs int64,
	mergedOutput string,
	fallbackTitle string,
) (subs []agentproto.SubagentStateMeta, summaryText string, handled bool) {
	specs := agentsvc.AntigravitySwarmLaunchesFromArgs(u.RawInput)
	if len(specs) == 0 {
		return nil, "", false
	}
	subs = make([]agentproto.SubagentStateMeta, 0, len(specs))
	roles := make([]string, 0, len(specs))
	for idx, sp := range specs {
		if sp.Role != "" {
			roles = append(roles, sp.Role)
		}
		subID := fmt.Sprintf("antigravity:%s:%d", u.ToolCallID, idx)
		if len(specs) == 1 {
			subID = "antigravity:" + u.ToolCallID
		}
		var existing agentproto.SubagentStateMeta
		if idx < len(prevSubagents) {
			existing = prevSubagents[idx]
		}
		role := agentsvc.FirstNonEmptyString(sp.Role, existing.Role)
		prompt := agentsvc.FirstNonEmptyString(sp.Prompt, existing.Message, mergedOutput, fallbackTitle)
		title := existing.Title
		if title == "" || isAntigravitySubagentPlaceholderTitle(title) {
			title = agentproto.FormatSubagentDisplayTitle("", role, prompt, existing.ThreadID)
		}
		if title == "" {
			title = agentsvc.FirstNonEmptyString(role, "Swarm worker")
		}
		subs = append(subs, agentproto.SubagentStateMeta{
			SubagentID:    agentsvc.FirstNonEmptyString(existing.SubagentID, subID),
			SessionID:     existing.SessionID,
			ThreadID:      existing.ThreadID,
			Role:          role,
			Title:         title,
			Origin:        agentproto.SubagentOriginProviderNative,
			Model:         existing.Model,
			Status:        subStatus,
			Message:       prompt,
			Result:        existing.Result,
			StartedAtMs:   firstNonZeroInt64(existing.StartedAtMs, startedAtMs),
			CompletedAtMs: completedAtMs,
		})
	}
	return subs, strings.Join(roles, ", "), true
}

func inspectAntigravityAllSubagentLaunches(dbPath string, afterStepIdx int64, toolCallIDs []string) []agentsvc.AntigravitySubagentLaunch {
	var out []agentsvc.AntigravitySubagentLaunch
	seen := make(map[string]bool)
	appendUnique := func(items []agentsvc.AntigravitySubagentLaunch) {
		for _, it := range items {
			if it.ConversationID == "" {
				continue
			}
			key := it.ToolCallID + "\x00" + it.ConversationID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, it)
		}
	}
	if dbPath != "" {
		if launches, err := inspectAntigravitySubagentRecordsFn(dbPath, afterStepIdx); err == nil {
			appendUnique(launches)
		}
		if len(toolCallIDs) > 0 {
			if diskLaunches, err := agentsvc.InspectAntigravityDetachedSwarmLaunches(dbPath, toolCallIDs); err == nil {
				appendUnique(diskLaunches)
			}
		}
	}
	return out
}

func applyAntigravitySwarmMemberSettlement(
	swarmMembers map[string]agentsvc.AntigravitySwarmMember,
	sub *agentproto.SubagentStateMeta,
	nowMs int64,
) (settled bool, status string) {
	if sub == nil || len(swarmMembers) == 0 {
		return false, ""
	}
	m, ok := swarmMembers[strings.TrimSpace(sub.ThreadID)]
	if !ok {
		return false, ""
	}
	if m.Killed {
		sub.Status = agentproto.SubagentStatusInterrupted
		if sub.CompletedAtMs <= 0 {
			sub.CompletedAtMs = nowMs
		}
		return true, agentproto.SubagentStatusInterrupted
	}
	if m.Parked {
		sub.Status = agentproto.SubagentStatusCompleted
		if sub.CompletedAtMs <= 0 {
			sub.CompletedAtMs = nowMs
		}
		return true, agentproto.SubagentStatusCompleted
	}
	_ = time.Now // keep imported cleanly if needed
	return false, ""
}
