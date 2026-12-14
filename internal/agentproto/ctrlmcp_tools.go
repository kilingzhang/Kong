package agentproto

// Canonical control MCP tool names that belong on the direct long-timeout Codex MCP entry (#49422).
const (
	CtrlMCPToolGoalComplete    = "goal_complete"
	CtrlMCPToolBotReport       = "bot_report"
	CtrlMCPToolBotWatch        = "bot_watch"
	CtrlMCPToolKongAPI         = "kong_api"
	CtrlMCPToolPlanEnter       = "plan_enter"
	CtrlMCPToolPlanExit        = "plan_exit"
	CtrlMCPToolSessionHandoff  = "session_handoff"
	CtrlMCPToolSessionStart    = "session_start"
	CtrlMCPToolSwarmWait       = "swarm_wait"
	CtrlMCPToolWorktreeHandoff = "worktree_handoff"
	CtrlMCPToolWorkspaceExec   = "workspace_exec"
	CtrlMCPToolWorkspaceSearch = "workspace_search"
	CtrlMCPToolWorkspaceGit    = "workspace_git"
)

// CtrlMCPDirectToolNames returns the sorted slice of long-blocking / delegation tools
// exposed on the direct MCP entry and excluded from deferred/code-mode buckets (#49422).
func CtrlMCPDirectToolNames() []string {
	return []string{
		CtrlMCPToolBotReport,
		CtrlMCPToolGoalComplete,
		CtrlMCPToolKongAPI,
		CtrlMCPToolPlanEnter,
		CtrlMCPToolPlanExit,
		CtrlMCPToolSessionHandoff,
		CtrlMCPToolSessionStart,
		CtrlMCPToolSwarmWait,
		CtrlMCPToolWorktreeHandoff,
	}
}
