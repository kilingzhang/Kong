package agentproto

// Canonical control MCP tool names that belong on the direct long-timeout Codex MCP entry (#49422).
const (
	CtrlMCPToolGoalComplete    = "goal_complete"
	CtrlMCPToolBotSay          = "say"
	CtrlMCPToolBotWork         = "work"
	CtrlMCPToolBotGlance       = "glance"
	CtrlMCPToolBotRecall       = "recall"
	CtrlMCPToolBotKeep         = "keep"
	CtrlMCPToolBotOffer        = "bot_offer"
	CtrlMCPToolBotReact        = "bot_react"
	CtrlMCPToolBotProgress     = "bot_progress"
	CtrlMCPToolBotMemory       = "bot_memory"
	CtrlMCPToolBotLife         = "bot_life"
	CtrlMCPToolBotPhoto        = "bot_photo"
	CtrlMCPToolBotVoice        = "bot_voice"
	CtrlMCPToolBotApps         = "apps"
	CtrlMCPToolBotAppCall      = "app_call"
	CtrlMCPToolSecretRequest   = "secret_request"
	CtrlMCPToolSecretRun       = "secret_run"
	CtrlMCPToolPersonalApps    = "personal_apps"
	CtrlMCPToolBrowser         = "browser"
	CtrlMCPToolHandOver        = "hand_over"
	CtrlMCPToolBotRoutine      = "routine"
	CtrlMCPToolKongAPI         = "kong_api"
	CtrlMCPToolPlanEnter       = "plan_enter"
	CtrlMCPToolPlanExit        = "plan_exit"
	CtrlMCPToolSessionHandoff  = "session_handoff"
	CtrlMCPToolSessionStart    = "session_start"
	CtrlMCPToolSessionSend     = "session_send"
	CtrlMCPToolSessionRead     = "session_read"
	CtrlMCPToolSessionSearch   = "session_search"
	CtrlMCPToolSessionUpdate   = "session_update"
	CtrlMCPToolSessionDelete   = "session_delete"
	CtrlMCPToolScheduleList    = "schedule_list"
	CtrlMCPToolScheduleSave    = "schedule_save"
	CtrlMCPToolScheduleRun     = "schedule_run"
	CtrlMCPToolScheduleDelete  = "schedule_delete"
	CtrlMCPToolWorktreeStatus  = "worktree_status"
	CtrlMCPToolRemoteExec      = "remote_exec"
	CtrlMCPToolServiceStart    = "service_start"
	CtrlMCPToolWorktreeHandoff = "worktree_handoff"
	CtrlMCPToolWorkspaceExec   = "workspace_exec"
	CtrlMCPToolWorkspaceSearch = "workspace_search"
	CtrlMCPToolWorkspaceGit    = "workspace_git"
	CtrlMCPToolRoomOpen        = "room_open"
	CtrlMCPToolRoomInvite      = "room_invite"
	CtrlMCPToolRoomSay         = "room_say"
	CtrlMCPToolRoomTask        = "room_task"
	CtrlMCPToolRoomRead        = "room_read"
	CtrlMCPToolTask            = "task"
	CtrlMCPToolFlow            = "flow"
)

// CtrlMCPDirectToolNames returns the sorted slice of long-blocking / delegation tools,
// and the bot tools a bot uses unprompted every turn, exposed on the direct MCP
// entry and excluded from deferred/code-mode buckets (#49422).
func CtrlMCPDirectToolNames() []string {
	return []string{
		CtrlMCPToolBotAppCall,
		CtrlMCPToolBotApps,
		CtrlMCPToolBotLife,
		CtrlMCPToolBotPhoto,
		CtrlMCPToolBotMemory,
		CtrlMCPToolBotOffer,
		CtrlMCPToolBotProgress,
		CtrlMCPToolBotReact,
		CtrlMCPToolBotSay,
		CtrlMCPToolBotWork,
		CtrlMCPToolBotGlance,
		CtrlMCPToolBotRecall,
		CtrlMCPToolBotKeep,
		CtrlMCPToolBotVoice,
		CtrlMCPToolBrowser,
		CtrlMCPToolGoalComplete,
		CtrlMCPToolHandOver,
		CtrlMCPToolKongAPI,
		CtrlMCPToolPersonalApps,
		CtrlMCPToolPlanEnter,
		CtrlMCPToolPlanExit,
		CtrlMCPToolRoomInvite,
		CtrlMCPToolRoomOpen,
		CtrlMCPToolRoomRead,
		CtrlMCPToolRoomSay,
		CtrlMCPToolRoomTask,
		CtrlMCPToolSecretRequest,
		CtrlMCPToolSecretRun,
		CtrlMCPToolBotRoutine,
		CtrlMCPToolSessionHandoff,
		CtrlMCPToolSessionStart,
		CtrlMCPToolWorktreeHandoff,
	}
}
