package main

import (
	"github.com/egoist/mygo/ui"
)

// codexToolStepIcon picks the semantic step icon and calm tone shown beside the
// disclosure chevron in the trace rail.
func agentToolStepIcon(item *agentRenderItem, p uiPalette, tones agentTones, active, running, failed, declined bool) (iconRef, ui.Color) {
	var ic iconRef
	switch item.Kind {
	case "command":
		ic = agentTerminalIcon
		for _, act := range item.Actions {
			switch act.Kind {
			case "read":
				ic = agentToolFileIcon(firstNonEmpty(act.Path, act.Name))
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
		ic = agentDiffIcon
	case "mcp_tool":
		ic = agentMcpIcon
	case "web_search":
		ic = globeIcon
	case "image_view":
		ic = agentVisionIcon
	case "plan":
		ic = agentPlanIcon
	case "collab":
		ic = agentCollabIcon
	case "compaction":
		ic = agentCompactIcon
	default:
		if ic2, col2, ok := agentBatch1StepIcon(item, p, tones, active, running, failed, declined); ok {
			return ic2, col2
		}
		ic = fileDocIcon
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
