package chat

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/locales"
)

func isKongCtrlMCPServer(server string) bool {
	return server == "kong-ctrlmcp" || server == "kong" || strings.HasPrefix(server, "kong-ctrlmcp_")
}

func canonicalControlMCPToolName(name string) (string, bool) {
	switch name {
	case "session_list", "session_read", "session_search", "session_targets",
		"session_start", "session_send", "session_handoff", "session_update", "session_delete",
		"schedule_list", "schedule_save", "schedule_run", "schedule_delete",
		"service_list", "service_start", "service_stop", "service_logs",
		"worktree_status", "worktree_handoff",
		"device_list", "device_open", "device_screenshot", "device_close",
		"swarm_manage", "swarm_post", "swarm_board", "swarm_wait",
		"render_html", "render_ui", "preview_html",
		"plan_exit", "plan_enter", "goal_complete", "bot_report":
		return name, true
	default:
		return "", false
	}
}

// NormalizeControlMCPToolName strips MCP server prefixes and returns the canonical
// built-in <domain>_<action> tool name when the step targets kong-ctrlmcp.
func NormalizeControlMCPToolName(rawServer, rawToolName string) (string, bool) {
	server := strings.ToLower(strings.TrimSpace(rawServer))
	name := strings.ToLower(strings.TrimSpace(rawToolName))
	if name == "" {
		return "", false
	}
	stripped := false
	for _, pfx := range []string{"mcp__kong__", "mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			stripped = true
			break
		}
	}
	if !stripped && strings.HasPrefix(name, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(name, "mcp_kong-ctrlmcp_")
		if canon, ok := canonicalControlMCPToolName(rest); ok {
			name = canon
			stripped = true
		} else if idx := strings.IndexByte(rest, '_'); idx > 0 && idx+1 < len(rest) {
			if canon, ok := canonicalControlMCPToolName(rest[idx+1:]); ok {
				name = canon
				stripped = true
			}
		}
		if !stripped {
			return "", false
		}
	}
	if !stripped && server != "" && !isKongCtrlMCPServer(server) {
		return "", false
	}
	return canonicalControlMCPToolName(name)
}

func unwrapControlMCPPayload(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var env struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal([]byte(trimmed), &env) == nil && len(env.Content) > 0 {
		inner := strings.TrimSpace(env.Content[0].Text)
		if inner != "" && inner[0] == '{' {
			return []byte(inner)
		}
	}
	return []byte(trimmed)
}

func parseControlMCPJSONMap(raw string) map[string]any {
	b := unwrapControlMCPPayload(raw)
	if len(b) == 0 {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

func jsonMapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func jsonMapBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func jsonMapInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	if f, ok := m[key].(float64); ok {
		return int(f), true
	}
	return 0, false
}

// ControlMCPToolStepLabel formats any built-in kong-ctrlmcp tool step into a crisp localized summary.
func ControlMCPToolStepLabel(tx locales.Messages, item *AgentRenderItem, running bool) (string, bool) {
	if item == nil {
		return "", false
	}
	name, ok := NormalizeControlMCPToolName(item.ToolServer, item.ToolName)
	if !ok {
		return "", false
	}
	args := parseControlMCPJSONMap(item.Query)
	out := parseControlMCPJSONMap(item.Output)
	if label, ok := controlMCPSessionStepLabel(tx, name, args, out, running); ok {
		return label, true
	}
	if label, ok := controlMCPScheduleStepLabel(tx, name, running); ok {
		return label, true
	}
	if label, ok := controlMCPWorktreeServiceStepLabel(tx, name, args, running); ok {
		return label, true
	}
	if label, ok := controlMCPDeviceStepLabel(tx, name, running); ok {
		return label, true
	}
	if label, ok := controlMCPAgentStepLabel(tx, name, running); ok {
		return label, true
	}
	return "", false
}

func controlMCPSessionStepLabel(tx locales.Messages, name string, args, out map[string]any, running bool) (string, bool) {
	switch name {
	case "session_list":
		if running {
			return tx.CtrlMcpSessionListRunning(), true
		}
		if n, has := jsonMapInt(out, "total"); has {
			return tx.CtrlMcpSessionListCountFmt(n), true
		}
		return tx.CtrlMcpSessionListDone(), true
	case "session_read":
		if running {
			return tx.CtrlMcpSessionReadRunning(), true
		}
		if strings.EqualFold(jsonMapString(args, "view"), "export") || jsonMapString(out, "transcript") != "" {
			return tx.CtrlMcpSessionExportDone(), true
		}
		return tx.CtrlMcpSessionReadDone(), true
	case "session_search":
		if running {
			return tx.CtrlMcpSessionSearchRunning(), true
		}
		if hits, ok := out["hits"].([]any); ok {
			return tx.CtrlMcpSessionSearchHitsFmt(len(hits)), true
		}
		return tx.CtrlMcpSessionSearchDone(), true
	case "session_targets":
		if running {
			return tx.CtrlMcpSessionTargetsRunning(), true
		}
		if tgts, ok := out["targets"].([]any); ok {
			return tx.CtrlMcpSessionTargetsCountFmt(len(tgts)), true
		}
		return tx.CtrlMcpSessionTargetsDone(), true
	case "session_start":
		if running {
			return tx.CtrlMcpSessionStartRunning(), true
		}
		if jsonMapBool(args, "dismiss") || jsonMapString(out, "status") == agentproto.SessionProposalDismissed {
			return tx.CtrlMcpSessionDismissDone(), true
		}
		if jsonMapBool(args, "proposal") || jsonMapBool(args, "offer") || jsonMapString(out, "status") == agentproto.SessionProposalPending {
			return tx.CtrlMcpSessionProposeDone(), true
		}
		if title := kit.FirstNonEmptyString(jsonMapString(out, "title"), jsonMapString(args, "title")); title != "" {
			return tx.CtrlMcpSessionStartNamedFmt(title), true
		}
		return tx.CtrlMcpSessionStartDone(), true
	case "session_send":
		if running {
			return tx.CtrlMcpSessionSendRunning(), true
		}
		if strings.EqualFold(jsonMapString(args, "action"), "stop") || strings.EqualFold(jsonMapString(out, "action"), "stop") {
			return tx.CtrlMcpSessionStopDone(), true
		}
		return tx.CtrlMcpSessionSendDone(), true
	case "session_handoff":
		if running {
			return tx.CtrlMcpSessionHandoffRunning(), true
		}
		if title := kit.FirstNonEmptyString(jsonMapString(out, "title"), jsonMapString(args, "title")); title != "" {
			return tx.CtrlMcpSessionHandoffNamedFmt(title), true
		}
		return tx.CtrlMcpSessionHandoffDone(), true
	case "session_update":
		if running {
			return tx.CtrlMcpSessionUpdateRunning(), true
		}
		if jsonMapBool(args, "clear_context") || jsonMapBool(out, "context_cleared") {
			return tx.CtrlMcpSessionClearDone(), true
		}
		return tx.CtrlMcpSessionUpdateDone(), true
	case "session_delete":
		if running {
			return tx.CtrlMcpSessionDeleteRunning(), true
		}
		if n, has := jsonMapInt(out, "count"); has {
			return tx.CtrlMcpSessionDeleteCountFmt(n), true
		}
		return tx.CtrlMcpSessionDeleteDone(), true
	}
	return "", false
}

func controlMCPScheduleStepLabel(tx locales.Messages, name string, running bool) (string, bool) {
	switch name {
	case "schedule_save":
		if running {
			return tx.SchedTaskMcpScheduleRunning(), true
		}
		return tx.SchedTaskMcpScheduleDone(), true
	case "schedule_list":
		if running {
			return tx.SchedTaskMcpListRunning(), true
		}
		return tx.SchedTaskMcpListDone(), true
	case "schedule_delete":
		if running {
			return tx.SchedTaskMcpDeleteRunning(), true
		}
		return tx.SchedTaskMcpDeleteDone(), true
	case "schedule_run":
		if running {
			return tx.SchedTaskMcpRunRunning(), true
		}
		return tx.SchedTaskMcpRunDone(), true
	}
	return "", false
}

func controlMCPWorktreeServiceStepLabel(tx locales.Messages, name string, args map[string]any, running bool) (string, bool) {
	switch name {
	case "worktree_status":
		if running {
			return tx.CtrlMcpWorktreeStatusRunning(), true
		}
		return tx.CtrlMcpWorktreeStatusDone(), true
	case "worktree_handoff":
		if running {
			return tx.CtrlMcpWorktreeHandoffRunning(), true
		}
		return tx.CtrlMcpWorktreeHandoffDone(), true
	case "service_start":
		if running {
			return tx.CtrlMcpServiceStartRunning(), true
		}
		if name := jsonMapString(args, "name"); name != "" {
			return tx.CtrlMcpServiceStartNamedFmt(name), true
		}
		return tx.CtrlMcpServiceStartDone(), true
	case "service_stop":
		if running {
			return tx.CtrlMcpServiceStopRunning(), true
		}
		if name := jsonMapString(args, "service"); name != "" {
			return tx.CtrlMcpServiceStopNamedFmt(name), true
		}
		return tx.CtrlMcpServiceStopDone(), true
	case "service_list":
		if running {
			return tx.CtrlMcpServiceListRunning(), true
		}
		return tx.CtrlMcpServiceListDone(), true
	case "service_logs":
		if running {
			return tx.CtrlMcpServiceLogsRunning(), true
		}
		return tx.CtrlMcpServiceLogsDone(), true
	}
	return "", false
}

func controlMCPDeviceStepLabel(tx locales.Messages, name string, running bool) (string, bool) {
	switch name {
	case "device_list":
		if running {
			return tx.CtrlMcpDeviceListRunning(), true
		}
		return tx.CtrlMcpDeviceListDone(), true
	case "device_open":
		if running {
			return tx.CtrlMcpDeviceOpenRunning(), true
		}
		return tx.CtrlMcpDeviceOpenDone(), true
	case "device_screenshot":
		if running {
			return tx.CtrlMcpDeviceShotRunning(), true
		}
		return tx.CtrlMcpDeviceShotDone(), true
	case "device_close":
		if running {
			return tx.CtrlMcpDeviceCloseRunning(), true
		}
		return tx.CtrlMcpDeviceCloseDone(), true
	}
	return "", false
}

func controlMCPAgentStepLabel(tx locales.Messages, name string, running bool) (string, bool) {
	switch name {
	case "swarm_manage":
		if running {
			return tx.CtrlMcpSwarmManageRunning(), true
		}
		return tx.CtrlMcpSwarmManageDone(), true
	case "swarm_post":
		if running {
			return tx.CtrlMcpSwarmPostRunning(), true
		}
		return tx.CtrlMcpSwarmPostDone(), true
	case "swarm_board":
		if running {
			return tx.CtrlMcpSwarmBoardRunning(), true
		}
		return tx.CtrlMcpSwarmBoardDone(), true
	case "swarm_wait":
		if running {
			return tx.CtrlMcpSwarmWaitRunning(), true
		}
		return tx.CtrlMcpSwarmWaitDone(), true
	case "plan_exit":
		if running {
			return tx.CtrlMcpPlanExitRunning(), true
		}
		return tx.CtrlMcpPlanExitDone(), true
	case "plan_enter":
		if running {
			return tx.CtrlMcpPlanEnterRunning(), true
		}
		return tx.CtrlMcpPlanEnterDone(), true
	case "goal_complete":
		if running {
			return tx.CtrlMcpGoalCompleteRunning(), true
		}
		return tx.CtrlMcpGoalCompleteDone(), true
	case "preview_html":
		if running {
			return tx.AgentVisualizeLoading(), true
		}
		return genui.DefaultTitle(genui.Ref{Title: tx.AgentVisualizeTitle()}), true
	}
	return "", false
}

// ControlMCPStepActions extracts actionable buttons (linked session ID and/or exported transcript text)
// from a completed built-in kong-ctrlmcp step.
func ControlMCPStepActions(item *AgentRenderItem) (openSessionID, copyTranscript string) {
	if item == nil || item.Kind != "mcp_tool" || !item.Completed || item.Status == "failed" || item.Status == "declined" {
		return "", ""
	}
	name, ok := NormalizeControlMCPToolName(item.ToolServer, item.ToolName)
	if !ok {
		return "", ""
	}
	args := parseControlMCPJSONMap(item.Query)
	out := parseControlMCPJSONMap(item.Output)
	switch name {
	case "session_start", "session_handoff", "session_send", "schedule_run":
		if sid := jsonMapString(out, "session_id"); sid != "" {
			if srv := jsonMapString(out, "server_id"); srv != "" && !strings.HasPrefix(sid, "@") {
				sid = kit.QualifyServerEntityID(srv, sid)
			}
			return sid, ""
		}
	case "session_read":
		if strings.EqualFold(jsonMapString(args, "view"), "export") {
			if tr := jsonMapString(out, "transcript"); tr != "" {
				return "", tr
			}
			if raw := strings.TrimSpace(string(unwrapControlMCPPayload(item.Output))); raw != "" {
				return "", raw
			}
		}
	}
	return "", ""
}

// ControlMCPStepActionsOpts configures inline action pills alongside a completed kong-ctrlmcp step.
type ControlMCPStepActionsOpts struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	ItemKey       string
	Item          *AgentRenderItem
	OnOpenSession func(sessionID string)
	OnCopyText    func(text string)
}

// RenderControlMCPStepActions renders inline action pills ("Open session" / "Copy transcript")
// alongside a completed built-in MCP timeline step.
func RenderControlMCPStepActions(c *ui.Context, opts ControlMCPStepActionsOpts) {
	openSID, copyText := ControlMCPStepActions(opts.Item)
	if openSID == "" && copyText == "" {
		return
	}
	p, tones, tx, itemKey := opts.Palette, opts.Tones, opts.Tx, opts.ItemKey
	if openSID != "" && opts.OnOpenSession != nil {
		btn := ui.ButtonBase(c.Key("ctrlmcp-open-"+itemKey)).Padding(2, 7).Radius(6).
			Margin(0, 0, 0, 4).Background(p.Accent.Alpha(0.12)).Label(tx.SysNotifOpenSession()).Shrink(0)
		btn.Children(func() {
			ui.Text(c, tx.SysNotifOpenSession()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
		})
		sid := openSID
		onOpen := opts.OnOpenSession
		btn.OnClick(func() {
			onOpen(sid)
			c.Services().Invalidate()
		})
	}
	if copyText != "" && opts.OnCopyText != nil {
		btn := ui.ButtonBase(c.Key("ctrlmcp-copy-"+itemKey)).Padding(2, 7).Radius(6).
			Margin(0, 0, 0, 4).Background(p.Hover).Label(tx.CtrlMcpCopyTranscript()).Shrink(0)
		btn.Children(func() {
			ui.Text(c, tx.CtrlMcpCopyTranscript()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		txt := copyText
		onCopy := opts.OnCopyText
		btn.OnClick(func() {
			onCopy(txt)
			c.Services().Invalidate()
		})
	}
}

func (a *Controller) renderControlMCPStepActions(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID, itemKey string, item *AgentRenderItem,
) {
	ownerSID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		ownerSID, _ = kit.SplitServerEntityID(blk.SessionID)
	}
	RenderControlMCPStepActions(c, ControlMCPStepActionsOpts{
		Palette: p,
		Tones:   tones,
		Tx:      tx,
		ItemKey: itemKey,
		Item:    item,
		OnOpenSession: func(targetSessionID string) {
			if strings.HasPrefix(strings.TrimSpace(targetSessionID), "@") {
				a.BindWorkspaceSession(targetSessionID, blockID)
				return
			}
			a.BindWorkspaceSession(kit.QualifyServerEntityID(ownerSID, targetSessionID), blockID)
		},
		OnCopyText: func(text string) {
			c.Services().WriteClipboard(text)
		},
	})
}
