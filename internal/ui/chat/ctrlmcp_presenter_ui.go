package chat

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/genui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func isKongCtrlMCPServer(server string) bool {
	return server == "kong-ctrlmcp" || server == "kong" || strings.HasPrefix(server, "kong-ctrlmcp_")
}

// kongCtrlMCPDirectServer is the second name Codex gets for the same server,
// carrying the long-blocking tools (agentproto.CtrlMCPDirectToolNames, set up
// in agentsvc buildCodexThreadConfigWithShellEnv).
const kongCtrlMCPDirectServer = "kong-ctrlmcp-direct"

func canonicalControlMCPToolName(name string) (string, bool) {
	switch name {
	case agentproto.CtrlMCPToolTask, agentproto.CtrlMCPToolFlow, "session_list", "session_read", "session_search", "session_targets",
		"session_start", "session_send", "session_handoff", "session_update", "session_delete",
		"schedule_list", "schedule_save", "schedule_run", "schedule_delete",
		"service_list", "service_start", "service_stop", "service_logs",
		"worktree_status", "worktree_handoff",
		"device_list", "device_open", "device_screenshot", "device_close",
		agentproto.CtrlMCPToolRoomOpen, agentproto.CtrlMCPToolRoomInvite, agentproto.CtrlMCPToolRoomSay,
		agentproto.CtrlMCPToolRoomTask, agentproto.CtrlMCPToolRoomRead,
		"render_html", "render_ui", "preview_html", "preview_ui",
		"goal_complete", "bot_offer", "bot_react", "bot_progress", "bot_memory", "bot_life", "bot_photo", "bot_voice", "routine", "kong_api",
		agentproto.CtrlMCPToolBotSay, agentproto.CtrlMCPToolBotWork, agentproto.CtrlMCPToolBotGlance, agentproto.CtrlMCPToolBotRecall, agentproto.CtrlMCPToolBotKeep, agentproto.CtrlMCPToolBotCopy,
		agentproto.CtrlMCPToolBotApps, agentproto.CtrlMCPToolBotAppCall,
		agentproto.CtrlMCPToolSecretRequest, agentproto.CtrlMCPToolSecretRun,
		agentproto.CtrlMCPToolPersonalApps, agentproto.CtrlMCPToolBrowser, agentproto.CtrlMCPToolHandOver,
		agentproto.CtrlMCPToolRemoteControl:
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
	// A tool on the direct entry is the same Kong tool, so its name folds in.
	server = strings.Replace(server, kongCtrlMCPDirectServer, "kong-ctrlmcp", 1)
	name = strings.Replace(name, kongCtrlMCPDirectServer, "kong-ctrlmcp", 1)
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
	if !stripped && server == "" && name == agentproto.CtrlMCPToolTask {
		// An agent's own tool for its subagents is called task as well.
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

// controlMCPResult is a tool step's result: Codex keeps an MCP tool's result
// in Text, other engines in Output.
func controlMCPResult(item *AgentRenderItem) string {
	return kit.FirstNonEmptyString(item.Output, item.Text)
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
	out := parseControlMCPJSONMap(controlMCPResult(item))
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
	if name == "routine" {
		return controlMCPBotRoutineStepLabel(tx, args, out, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if name == agentproto.CtrlMCPToolBotApps || name == agentproto.CtrlMCPToolBotAppCall {
		return controlMCPBotAppStepLabel(tx, name, args, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if name == agentproto.CtrlMCPToolSecretRequest || name == agentproto.CtrlMCPToolSecretRun {
		return controlMCPSecretStepLabel(tx, name, args, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if name == agentproto.CtrlMCPToolPersonalApps {
		return controlMCPPersonalAppStepLabel(tx, args, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if name == agentproto.CtrlMCPToolRemoteControl {
		return controlMCPScreenStepLabel(tx, args, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if label, ok := controlMCPBrowserStepLabel(tx, name, args, running, item.Status == "failed" || item.Status == "declined"); ok {
		return label, true
	}
	if name == agentproto.CtrlMCPToolBotVoice {
		switch {
		case jsonMapString(args, "action") != "say":
			return "", false
		case running:
			return tx.BotsVoiceSaying(), true
		case item.Status == "failed" || item.Status == "declined":
			return tx.BotsVoiceFailed(), true
		}
		return tx.BotsVoiceSaid(), true
	}
	if name == agentproto.CtrlMCPToolBotPhoto {
		switch {
		case jsonMapString(args, "action") != "take":
			return "", false
		case running:
			return tx.BotsPhotoTaking(), true
		case item.Status == "failed" || item.Status == "declined":
			return tx.BotsPhotoFailed(), true
		}
		return tx.BotsPhotoTook(), true
	}
	if name == agentproto.CtrlMCPToolTask {
		return controlMCPTaskStepLabel(tx, args, out, running, item.Status == "failed" || item.Status == "declined"), true
	}
	if name == "kong_api" {
		return controlMCPKongAPIStepLabel(tx, args, running, item.Status == "failed" || item.Status == "declined"), true
	}
	return "", false
}

// controlMCPTaskStepLabel says what an agent did with a task.
func controlMCPTaskStepLabel(tx locales.Messages, args, out map[string]any, running, failed bool) string {
	action := jsonMapString(args, "action")
	reads := action == "read" || action == "find"
	switch {
	case action == "find" && running:
		return tx.CtrlMcpTaskFinding()
	case reads && running:
		return tx.CtrlMcpTaskReading()
	case running:
		return tx.CtrlMcpTaskChanging()
	case failed && reads:
		return tx.CtrlMcpTaskReadFailed()
	case failed:
		return tx.CtrlMcpTaskFailed()
	case action == "find":
		return tx.CtrlMcpTaskFound()
	}
	if linked, ok := out["linked"].(map[string]any); ok {
		out = linked
	}
	task := kit.FirstNonEmptyString(jsonMapString(out, "task"), jsonMapString(args, "task"), tx.CtrlMcpTaskSome())
	has := func(key string) bool { _, ok := args[key]; return ok }
	switch action {
	case "read":
		return tx.CtrlMcpTaskRead(task)
	case "create":
		return tx.CtrlMcpTaskMade(task)
	case "comment":
		if jsonMapBool(args, "decision") {
			return tx.CtrlMcpTaskDecided(task)
		}
		return tx.CtrlMcpTaskCommented(task)
	case "delete":
		return tx.CtrlMcpTaskDeleted(task)
	case "link":
		if relation := jsonMapString(args, "relation"); jsonMapString(args, "resource") == "" && (relation == "" || relation == agentproto.RelationWorksOn) {
			return tx.CtrlMcpTaskWorksOn(task)
		}
		return tx.CtrlMcpTaskLinked(task)
	case "unlink":
		if jsonMapString(args, "resource") == "" {
			return tx.CtrlMcpTaskLeft(task)
		}
		return tx.CtrlMcpTaskUnlinked(task)
	}
	switch state := jsonMapString(args, "state"); {
	case state == agentproto.IssueOpenState:
		return tx.CtrlMcpTaskReopened(task)
	case state != "":
		return tx.CtrlMcpTaskClosed(task)
	case (has("title") || has("description")) && !has("stage") && !has("priority") && !has("labels") && !has("done") && !has("not_done"):
		return tx.CtrlMcpTaskProposed(task)
	}
	return tx.CtrlMcpTaskUpdated(task)
}

// controlMCPKongAPIStepLabel says what the assistant did in Kong: looked up
// what it can do, read something, or changed something. Whether a call
// changed something follows from its method, by the rule kong_api itself
// uses, so a result that was cut short or not loaded cannot mislabel it.
func controlMCPKongAPIStepLabel(tx locales.Messages, args map[string]any, running, failed bool) string {
	method := jsonMapString(args, "method")
	switch {
	case jsonMapString(args, "action") != "call" || method == "":
		if running {
			return tx.CtrlMcpKongApiFindRunning()
		}
		return tx.CtrlMcpKongApiFindDone()
	case running:
		return tx.CtrlMcpKongApiCallRunningFmt(method)
	case failed:
		return tx.CtrlMcpKongApiFailedFmt(method)
	case kongproto.MethodChanges(method):
		return tx.CtrlMcpKongApiChangedFmt(method)
	}
	return tx.CtrlMcpKongApiReadFmt(method)
}

// controlMCPBotAppStepLabel says what a bot did with the user's apps, such as
// "Linear: create issue".
func controlMCPBotAppStepLabel(tx locales.Messages, name string, args map[string]any, running, failed bool) string {
	app := jsonMapString(args, "app")
	if custom, ok := args["custom"].(map[string]any); ok && app == "" {
		app = jsonMapString(custom, "name")
	}
	if name == agentproto.CtrlMCPToolBotAppCall {
		call := app + ": " + strings.Join(strings.FieldsFunc(jsonMapString(args, "tool"), func(r rune) bool { return r == '_' || r == '-' }), " ")
		switch {
		case running:
			return tx.CtrlMcpBotAppRunningFmt(call)
		case failed:
			return tx.CtrlMcpBotAppFailedFmt(call)
		}
		return call
	}
	switch action := jsonMapString(args, "action"); {
	case app == "" || action == "search" || action == "list":
		return tx.CtrlMcpBotAppsLook()
	case action == "add" && !running && !failed:
		return tx.CtrlMcpBotAppAddedFmt(app)
	case action == "add":
		return tx.CtrlMcpBotAppAddFmt(app)
	case action == "connect":
		return tx.CtrlMcpBotAppConnectFmt(app)
	case action == "remove" && !running && !failed:
		return tx.CtrlMcpBotAppRemovedFmt(app)
	case action == "remove":
		return tx.CtrlMcpBotAppRemoveFmt(app)
	}
	return tx.CtrlMcpBotAppToolsFmt(app)
}

// controlMCPSecretStepLabel says which API key a bot asked for or used in
// a command. Values are never part of a call.
func controlMCPSecretStepLabel(tx locales.Messages, name string, args map[string]any, running, failed bool) string {
	if name == agentproto.CtrlMCPToolSecretRequest {
		return tx.CtrlMcpSecretAsk(jsonMapString(args, "name"))
	}
	var names []string
	list, _ := args["secrets"].([]any)
	for _, v := range list {
		if s, ok := v.(string); ok {
			names = append(names, s)
		}
	}
	with := strings.Join(names, ", ")
	switch {
	case running:
		return tx.CtrlMcpSecretRunning(with)
	case failed:
		return tx.CtrlMcpSecretRunFailed(with)
	}
	return tx.CtrlMcpSecretRan(with)
}

// controlMCPPersonalAppStepLabel says which of the user's own apps a bot used.
func controlMCPPersonalAppStepLabel(tx locales.Messages, args map[string]any, running, failed bool) string {
	app := tx.DeviceApp(jsonMapString(args, "app"))
	switch action := jsonMapString(args, "action"); {
	case running:
		return tx.CtrlMcpPersonalRunning(app)
	case failed:
		return tx.CtrlMcpPersonalFailed(app)
	case agentproto.DeviceActionLooks(action):
		return tx.CtrlMcpPersonalRead(app)
	}
	return tx.CtrlMcpPersonalChanged(app)
}

// controlMCPBrowserStepLabel says what a bot did in its browser, or asked the user for there.
func controlMCPBrowserStepLabel(tx locales.Messages, name string, args map[string]any, running, failed bool) (string, bool) {
	action := jsonMapString(args, "action")
	switch name {
	case agentproto.CtrlMCPToolHandOver:
		return tx.CtrlMcpHandOver(), true
	case agentproto.CtrlMCPToolBrowser:
	default:
		return "", false
	}
	site := ""
	if action == "open" {
		site = agentproto.SiteName(jsonMapString(args, "address"))
	}
	switch {
	case failed:
		return tx.CtrlMcpBrowserFailed(), true
	case running && site != "":
		return tx.CtrlMcpBrowserOpening(site), true
	case running:
		return tx.CtrlMcpBrowserRunning(), true
	case site != "":
		return tx.CtrlMcpBrowserOpened(site), true
	}
	switch action {
	case "look":
		return tx.CtrlMcpBrowserLook(), true
	case "read":
		return tx.CtrlMcpBrowserRead(), true
	case "click":
		return tx.CtrlMcpBrowserClick(), true
	case "type", "select":
		return tx.CtrlMcpBrowserType(), true
	case "upload":
		return tx.CtrlMcpBrowserUpload(), true
	}
	return tx.CtrlMcpBrowserUsed(), true
}

// stepIsPicture reports a step that is there for its picture: one an agent
// looked at, or the screen after it used remote control.
func stepIsPicture(item *AgentRenderItem) bool {
	if item.Kind == "image_view" {
		return true
	}
	if item.Kind != "mcp_tool" || len(item.Media) == 0 || item.Media[0].Kind != agentproto.MediaKindLocalImage {
		return false
	}
	name, ok := NormalizeControlMCPToolName(item.ToolServer, item.ToolName)
	return ok && name == agentproto.CtrlMCPToolRemoteControl
}

// controlMCPScreenStepLabel says what an agent did with remote control.
func controlMCPScreenStepLabel(tx locales.Messages, args map[string]any, running, failed bool) string {
	switch {
	case failed:
		return tx.CtrlMcpScreenFailed()
	case running:
		return tx.CtrlMcpScreenRunning()
	}
	switch jsonMapString(args, "action") {
	case agentproto.RemoteControlLook, agentproto.RemoteControlWait:
		return tx.CtrlMcpScreenLook()
	case agentproto.RemoteControlClick:
		return tx.CtrlMcpScreenClick()
	case agentproto.RemoteControlType, agentproto.RemoteControlKey:
		return tx.CtrlMcpScreenType()
	case agentproto.RemoteControlPassword:
		return tx.CtrlMcpScreenPassword()
	}
	return tx.CtrlMcpScreenUsed()
}

// controlMCPBotRoutineStepLabel says what a bot did with its routines, with
// the routine's name when it saved, paused, resumed, or tested one.
func controlMCPBotRoutineStepLabel(tx locales.Messages, args, out map[string]any, running, failed bool) string {
	action := jsonMapString(args, "action")
	switch {
	case action == "list" && running:
		return tx.CtrlMcpBotRoutineListRunning()
	case action == "list":
		return tx.CtrlMcpBotRoutineListDone()
	case running || failed:
		return tx.CtrlMcpBotRoutineRunning()
	case action == "delete":
		return tx.CtrlMcpBotRoutineDeleted()
	}
	id, name := jsonMapString(args, "id"), ""
	if r, ok := args["routine"].(map[string]any); ok {
		name = jsonMapString(r, "name")
	}
	list, _ := out["routines"].([]any)
	for _, v := range list {
		if r, ok := v.(map[string]any); ok && name == "" && id != "" && jsonMapString(r, "id") == id {
			name = jsonMapString(r, "name")
		}
	}
	if name == "" {
		return tx.CtrlMcpBotRoutineDone()
	}
	switch action {
	case "save":
		return tx.CtrlMcpBotRoutineSavedFmt(name)
	case "pause":
		return tx.CtrlMcpBotRoutinePausedFmt(name)
	case "resume":
		return tx.CtrlMcpBotRoutineResumedFmt(name)
	case "test":
		return tx.CtrlMcpBotRoutineTestedFmt(name)
	}
	return tx.CtrlMcpBotRoutineDone()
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
	case agentproto.CtrlMCPToolRoomOpen:
		if running {
			return tx.CtrlMcpRoomOpenRunning(), true
		}
		return tx.CtrlMcpRoomOpenDone(), true
	case agentproto.CtrlMCPToolRoomInvite:
		if running {
			return tx.CtrlMcpRoomInviteRunning(), true
		}
		return tx.CtrlMcpRoomInviteDone(), true
	case agentproto.CtrlMCPToolRoomSay:
		if running {
			return tx.CtrlMcpRoomSayRunning(), true
		}
		return tx.CtrlMcpRoomSayDone(), true
	case agentproto.CtrlMCPToolRoomTask:
		if running {
			return tx.CtrlMcpRoomTaskRunning(), true
		}
		return tx.CtrlMcpRoomTaskDone(), true
	case agentproto.CtrlMCPToolRoomRead:
		if running {
			return tx.CtrlMcpRoomReadRunning(), true
		}
		return tx.CtrlMcpRoomReadDone(), true
	case "goal_complete":
		if running {
			return tx.CtrlMcpGoalCompleteRunning(), true
		}
		return tx.CtrlMcpGoalCompleteDone(), true
	case "preview_html", "preview_ui":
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
	out := parseControlMCPJSONMap(controlMCPResult(item))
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
			if raw := strings.TrimSpace(string(unwrapControlMCPPayload(controlMCPResult(item)))); raw != "" {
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
	// OnCopyTranscript copies the transcript that the step read, of which a
	// closed step holds only the beginning.
	OnCopyTranscript func()
	// OnOpenTask opens the task that the step is about, and OnUndoTask takes
	// back what the agent did with it.
	OnOpenTask, OnUndoTask func()
}

// TaskStep is what the answer of the tool for tasks says of a change.
type TaskStep struct {
	Address string
	Made    bool
	// Link is the ID of a link that was made. Self says that the chat works on the
	// task since then, and Before is the address of the one it had until then.
	Link   string
	Self   bool
	Before string
}

// controlMCPTaskStep reads what an agent did with a task from a completed step.
func controlMCPTaskStep(item *AgentRenderItem) (TaskStep, bool) {
	if item == nil || item.Kind != "mcp_tool" || !item.Completed || item.Status == "failed" || item.Status == "declined" {
		return TaskStep{}, false
	}
	if name, ok := NormalizeControlMCPToolName(item.ToolServer, item.ToolName); !ok || name != agentproto.CtrlMCPToolTask {
		return TaskStep{}, false
	}
	out := parseControlMCPJSONMap(controlMCPResult(item))
	if linked, ok := out["linked"].(map[string]any); ok {
		out = linked
	}
	step := TaskStep{
		Address: jsonMapString(out, "address"), Link: jsonMapString(out, "link"), Self: jsonMapBool(out, "self"), Before: jsonMapString(out, "before"),
		Made: jsonMapString(parseControlMCPJSONMap(item.Query), "action") == "create",
	}
	return step, step.Address != ""
}

// RenderControlMCPStepActions renders inline action pills ("Open session", "Undo")
// alongside a completed built-in MCP timeline step.
func RenderControlMCPStepActions(c *ui.Context, opts ControlMCPStepActionsOpts) {
	p, tones, tx, itemKey := opts.Palette, opts.Tones, opts.Tx, opts.ItemKey
	pill := func(key, label string, back, tone ui.Color, do func()) {
		if do == nil {
			return
		}
		btn := ui.ButtonBase(c.Key(key+itemKey)).Padding(2, 7).Radius(6).Margin(0, 0, 0, 4).Background(back).Label(label).Shrink(0)
		btn.Children(func() {
			ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
		})
		btn.OnClick(func() {
			do()
			c.Services().Invalidate()
		})
	}
	pill("ctrlmcp-task-", tx.IssueOpen(), p.Accent.Alpha(0.12), p.Accent, opts.OnOpenTask)
	pill("ctrlmcp-undo-", tx.IssuesUndo(), p.Hover, tones.Secondary, opts.OnUndoTask)
	openSID, copyText := ControlMCPStepActions(opts.Item)
	if openSID != "" && opts.OnOpenSession != nil {
		pill("ctrlmcp-open-", tx.SysNotifOpenSession(), p.Accent.Alpha(0.12), p.Accent, func() { opts.OnOpenSession(openSID) })
	}
	if copyText != "" {
		pill("ctrlmcp-copy-", tx.CtrlMcpCopyTranscript(), p.Hover, tones.Secondary, opts.OnCopyTranscript)
	}
}

func (a *Controller) renderControlMCPStepActions(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blockID, itemKey string, item *AgentRenderItem,
) {
	sessionID := a.agentBlockSessionID(blockID)
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	services := c.Services()
	var openTask, undoTask func()
	if step, ok := controlMCPTaskStep(item); ok {
		openTask, undoTask = a.Host.TaskStepActs(sessionID, step)
	}
	RenderControlMCPStepActions(c, ControlMCPStepActionsOpts{
		OnOpenTask: openTask, OnUndoTask: undoTask,
		Palette: p,
		Tones:   tones,
		Tx:      tx,
		ItemKey: itemKey,
		Item:    item,
		OnOpenSession: func(targetSessionID string) {
			a.OpenLinkedSession(ownerSID, targetSessionID, blockID)
		},
		OnCopyTranscript: func() {
			a.withWholeStep(sessionID, item, func(step *AgentRenderItem) {
				if _, transcript := ControlMCPStepActions(step); transcript != "" {
					services.WriteClipboard(transcript)
				}
			})
		},
	})
}
