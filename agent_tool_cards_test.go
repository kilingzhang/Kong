package main

import (
	chat "kong/internal/ui/chat"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// codexToolStepIcon picks the semantic step icon and calm tone shown beside the
// disclosure chevron in the trace rail.
func agentToolStepIcon(item *chat.AgentRenderItem, p kit.Palette, tones agentTones, active, running, failed, declined bool) (kit.IconRef, ui.Color) {
	var ic kit.IconRef
	switch item.Kind {
	case "command":
		ic = kit.AgentTerminalIcon
		for _, act := range item.Actions {
			switch act.Kind {
			case "read":
				ic = kit.ToolFileIcon(kit.FirstNonEmptyString(act.Path, act.Name))
			case "list_files":
				ic = agentFolderIcon
			case "search":
				ic = agentSearchIcon
			default:
				continue
			}
			break
		}
	case "file_change":
		ic = kit.DiffIcon
	case "mcp_tool":
		ic = kit.AgentMcpIcon
	case "web_search":
		ic = kit.GlobeIcon
	case "image_view":
		ic = agentVisionIcon
	case "plan":
		ic = kit.AgentPlanIcon
	case "collab":
		ic = kit.AgentCollabIcon
	case "compaction":
		ic = kit.AgentCompactIcon
	default:
		if ic2, col2, ok := agentBatch1StepIcon(item, p, tones, active, running, failed, declined); ok {
			return ic2, col2
		}
		ic = kit.FileDocIcon
	}

	col := tones.Tertiary
	switch {
	case running:
		col = p.Accent
	case failed:
		col = p.Danger
	case declined:
		col = p.Warning
	case active:
		col = tones.Secondary
	}
	return ic, col
}
