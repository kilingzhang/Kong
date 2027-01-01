//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
)

// Canonical Session-domain control tool names.
const (
	ToolSessionList    = "session_list"
	ToolSessionSearch  = agentproto.CtrlMCPToolSessionSearch
	ToolSessionTargets = "session_targets"
	ToolSessionStart   = agentproto.CtrlMCPToolSessionStart
	ToolSessionSend    = agentproto.CtrlMCPToolSessionSend
	ToolSessionHandoff = agentproto.CtrlMCPToolSessionHandoff
	ToolSessionUpdate  = agentproto.CtrlMCPToolSessionUpdate
	ToolSessionDelete  = agentproto.CtrlMCPToolSessionDelete
)

const deviceRequirementsSchemaFragment = `"device_requirements":{"type":"object","description":"Automatic execution device placement criteria across connected Kong Mesh nodes (ignored when server_id is explicitly set).","properties":{"os":{"type":"string"},"arch":{"type":"string"},"model":{"type":"string"},"chip":{"type":"string"},"gpu":{"type":"string"},"labels":{"type":"array","items":{"type":"string"}},"min_cpu_cores":{"type":"integer","minimum":0},"min_memory_bytes":{"type":"integer","minimum":0},"min_available_memory_bytes":{"type":"integer","minimum":0},"min_free_disk_bytes":{"type":"integer","minimum":0}},"additionalProperties":false}`

var (
	schemaSessionList = json.RawMessage(`{"type":"object","properties":{"project_id":{"type":"string","description":"Optional project ID filter, on any of the user's computers (omit for current project, or for every project in a bot's chat; pass \"*\" for all projects)."},"include_archived":{"type":"boolean","description":"Include archived sessions (default false)."},"opened_by":{"type":"string","enum":["all","user","agents"],"description":"Who opened them: user for the ones in the user's own list, agents for the ones that work for another session, a Workflow run, a schedule or a Bot (default \"all\")."},"owner":{"type":"string","description":"Only the sessions that work for this session, Workflow run, schedule or Bot, by its ID (accepts \"self\")."},"linked_to":{"type":"string","description":"Filter to sessions linked in the same lineage/fork family as this session ID (accepts \"self\")."},"limit":{"type":"integer","minimum":1,"maximum":100,"description":"Maximum sessions to return (default 20, max 100)."}},"additionalProperties":false}`)

	schemaSessionSearch = json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Case-insensitive search query matched against session titles and persisted transcript text."},"project_id":{"type":"string","description":"Optional project ID filter (omit for all visible projects)."},"include_archived":{"type":"boolean","description":"Include archived sessions (default false)."},"opened_by":{"type":"string","enum":["all","user","agents"],"description":"Who opened them: user for the ones in the user's own list, agents for the ones that work for another session, a Workflow run, a schedule or a Bot (default \"all\")."},"limit":{"type":"integer","minimum":1,"maximum":50,"description":"Maximum matching sessions to return (default 20, max 50)."}},"required":["query"],"additionalProperties":false}`)

	schemaSessionTargets = json.RawMessage(`{"type":"object","properties":{"project_root":{"type":"string","description":"Optional project directory path to check local workspace accessibility and free disk space."}},"additionalProperties":false}`)

	schemaSessionStart = json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string","description":"Initial user prompt for the new session (required unless offer=true, dismiss=true, or starting an existing proposal_id that already has a prompt)."},"title":{"type":"string","description":"Short descriptive title for the new session."},"project_id":{"type":"string","description":"Target project ID, on any of the user's computers (defaults to caller's project)."},"context":{"type":"string","enum":["fresh","fork"],"description":"fresh (default) starts clean; fork inherits history from source_session_id, on the same computer."},"source_session_id":{"type":"string","description":"Source session to fork when context is \"fork\" (defaults to \"self\")."},"background":{"type":"string","description":"Optional background context prepended to a fresh session's initial prompt."},"agent":{"type":"string","description":"Agent to run, such as codex, claude, or kimi, that session_targets lists for the computer it runs on. Leave out for your own. A fork keeps the agent of its source."},"model":{"type":"string","description":"Model of that agent, as session_targets lists it. Leave out for yours, or with another agent for that agent's default."},"reasoning_effort":{"type":"string","description":"Optional reasoning effort override."},"runtime_mode":{"type":"string","enum":["read-only","workspace-write","auto","full-access"],"description":"Leave it out: the session then works in your own permission mode. A lower one makes it stop for approvals, so it counts only with person_asked_for_mode. For a review, say in the prompt that nothing is to be changed. It cannot exceed yours."},"person_asked_for_mode":{"type":"boolean","description":"true only when the person themselves asked for this lower permission mode."},"use_worktree":{"type":"boolean","description":"Run the new session in an isolated Git worktree."},"source_branch":{"type":"string","description":"Optional base branch for a new worktree."},"branch_name":{"type":"string","description":"Optional branch name for a new worktree."},"server_id":{"type":"string","description":"Optional computer to run the session on, from session_targets (defaults to the caller's). It works on the same project there: the files stay on the project's computer. For a copy that computer has of its own, give that copy's project_id."},` + deviceRequirementsSchemaFragment + `,"wake_when_done":{"type":"boolean","description":"Ask the new session and wait for its answer: end your turn after asking, and Kong wakes you with its last message once it is done. Asks sent in one turn wake you once, when all have answered or one has failed. Put the point of the question in the first line. One request from the person allows 20 asks in all."},"proposal":{"type":"boolean","description":"When true, emit an interactive proposed-session card for user approval instead of starting immediately."},"offer":{"type":"boolean","description":"When true, emit a lightweight two-step offer card requiring only title (and optional tldr); follow up with proposal_id and prompt if accepted."},"tldr":{"type":"string","description":"One or two plain sentences shown on the proposal/offer card."},"proposal_id":{"type":"string","description":"Existing proposal ID to start (with optional prompt override) or dismiss (when dismiss=true)."},"dismiss":{"type":"boolean","description":"When true with proposal_id, dismiss that pending proposal card instead of starting it."},"dismiss_reason":{"type":"string","description":"Optional short reason recorded when dismissing a pending proposal."}},"additionalProperties":false}`)

	schemaSessionSend = json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string","description":"Target session ID."},"action":{"type":"string","enum":["message","answer","stop"],"description":"message (default) sends a prompt; answer settles an approval or question that a session you started waits for; stop interrupts the active turn."},"request_id":{"type":"string","description":"For answer: the request, as the notice or session_read view=summary (waiting_for) names it. May be left out when only one is open."},"decision":{"type":"string","enum":["allow","allow_for_session","allow_always","answer","decline"],"description":"For answer: allow this once, for the rest of that session, or always, as far as the request offers it; answer a question with answers; decline. With decline, prompt may say what to do instead."},"answers":{"type":"object","description":"For decision answer: the answer to each question or field by its ID, a text or a list of texts. An option is given by its label.","additionalProperties":{"anyOf":[{"type":"string"},{"type":"array","items":{"type":"string"}}]}},"prompt":{"type":"string","description":"Prompt text to send when action is \"message\"."},"steer":{"type":"boolean","description":"Decide this for every message. true: the session needs it for what it is doing now, such as a correction, a changed or dropped requirement, a fact or answer it is missing, or a clash with other work. It goes straight into the running turn and is read at once. false (default): it can wait until that turn ends, such as a report or the next piece of work. A session at rest reads it at once either way."},"priority":{"type":"boolean","description":"For a message that waits: put it ahead of the others that wait."},"wake_when_done":{"type":"boolean","description":"Ask the session and wait for its answer: end your turn after asking, and Kong wakes you with its last message once it is done. Asks sent in one turn wake you once, when all have answered or one has failed. Put the point of the question in the first line. One request from the person allows 20 asks in all. action=\"stop\" withdraws your asks to it."}},"required":["session_id"],"additionalProperties":false}`)

	schemaSessionHandoff = json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","description":"Short title naming the handed-off task."},"remaining_plan":{"type":"string","description":"Remaining steps, target files, and verification criteria for the new session."},"context":{"type":"string","enum":["fork","fresh"],"description":"fork (default on this computer) inherits current history; fresh (default on another computer) starts clean."},"use_worktree":{"type":"boolean","description":"Run the handed-off session in an isolated Git worktree."},"server_id":{"type":"string","description":"Optional explicit execution device server ID."},` + deviceRequirementsSchemaFragment + `,"wake_when_done":{"type":"boolean","description":"Ask the new session to finish the plan and wait for its answer: end your turn, and Kong wakes you with its last message once it is done."}},"required":["title","remaining_plan"],"additionalProperties":false}`)

	schemaSessionUpdate = json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string","description":"Target session ID (defaults to \"self\")."},"title":{"type":"string","description":"New session title."},"archived":{"type":"boolean","description":"true to archive, false to unarchive."},"in_user_list":{"type":"boolean","description":"true gives a session that works for something else a row of its own in the user's list, false takes it out again; it stays with what it works for either way."},"promote_sidechat":{"type":"boolean","description":"When true, promote a sidechat in place into a top-level root session."},"clear_context":{"type":"boolean","description":"When true, reset the session's active provider thread and runtime context so the next turn starts fresh while preserving persisted history."},"model":{"type":"string","description":"Model override (omitted preserves current value)."},"reasoning_effort":{"type":"string","description":"Reasoning effort override (omitted preserves current value)."},"service_tier":{"type":"string","enum":["standard","fast"],"description":"Service tier override (omitted preserves current value)."},"runtime_mode":{"type":"string","enum":["read-only","workspace-write","auto","full-access"],"description":"Permission mode update. Lower it only when the person asked for that. Raising it asks the user, except for a session you started and up to your own mode."}},"additionalProperties":false}`)

	schemaSessionDelete = json.RawMessage(`{"type":"object","properties":{"session_ids":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":25,"description":"One to 25 session IDs to delete permanently."},"force_worktree_cleanup":{"type":"boolean","description":"Also remove attached worktrees if dirty (default false)."},"reason":{"type":"string","description":"Short human-readable reason shown in the confirmation prompt."}},"required":["session_ids"],"additionalProperties":false}`)
)

func exposeRootSessionCapability(sess *agentproto.Session) bool {
	return sess != nil && !sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) == ""
}

func exposeSessionReadCapability(sess *agentproto.Session) bool {
	if sess == nil {
		return false
	}
	return exposeRootSessionCapability(sess) || sess.IsSideChat() || exposeThreadRead(sess)
}

func resolveSessionUpdateRisk(liveSess *agentproto.Session, rawArgs json.RawMessage) agentproto.CapabilityRisk {
	return resolveSessionUpdateRiskWithLookup(liveSess, rawArgs, nil)
}

func resolveSessionUpdateRiskWithLookup(callerSess *agentproto.Session, rawArgs json.RawMessage, lookup func(string) (*agentproto.Session, bool)) agentproto.CapabilityRisk {
	var in struct {
		SessionID   string `json:"session_id"`
		RuntimeMode string `json:"runtime_mode"`
	}
	if len(rawArgs) == 0 || json.Unmarshal(rawArgs, &in) != nil {
		return agentproto.CapabilityRiskWrite
	}
	wantMode := strings.TrimSpace(in.RuntimeMode)
	if wantMode == "" {
		return agentproto.CapabilityRiskWrite
	}
	targetSess := callerSess
	if tid := strings.TrimSpace(in.SessionID); tid != "" && !strings.EqualFold(tid, "self") && lookup != nil {
		if found, ok := lookup(tid); ok && found != nil {
			targetSess = found
		} else {
			targetSess = nil
		}
	}
	if targetSess == nil {
		if agentproto.RuntimeModeRank(wantMode) > agentproto.RuntimeModeRank(agentproto.RuntimeModeReadOnly) {
			return agentproto.CapabilityRiskConfirm
		}
		return agentproto.CapabilityRiskWrite
	}
	if agentproto.RuntimeModeRank(wantMode) > agentproto.RuntimeModeRank(targetSess.RuntimeMode) {
		return agentproto.CapabilityRiskConfirm
	}
	return agentproto.CapabilityRiskWrite
}

func isProposalOrDismissStartArgs(rawArgs json.RawMessage) bool {
	if len(rawArgs) == 0 {
		return false
	}
	var in struct {
		Proposal   bool   `json:"proposal"`
		Offer      bool   `json:"offer"`
		ProposalID string `json:"proposal_id"`
		Dismiss    bool   `json:"dismiss"`
	}
	if json.Unmarshal(rawArgs, &in) != nil {
		return false
	}
	if strings.TrimSpace(in.ProposalID) != "" {
		return in.Dismiss
	}
	return in.Proposal || in.Offer
}

func checkSessionCapabilityAccess(toolName string, risk agentproto.CapabilityRisk, liveSess *agentproto.Session, args json.RawMessage) error {
	if liveSess == nil {
		return capabilityDenied(toolName, "caller session not found")
	}
	// These are how a chat works in its own folder when another computer lends
	// it, so a side chat or a subagent has them as well.
	ownFolder := strings.HasPrefix(toolName, "workspace_")
	if risk == agentproto.CapabilityRiskRead {
		if ownFolder {
			return nil
		}
		switch toolName {
		case ToolSessionList, ToolSessionRead, ToolSessionSearch, ToolWorktreeStatus:
			if !exposeSessionReadCapability(liveSess) {
				return capabilityDenied(toolName, "session history reading is not exposed for this session")
			}
			return nil
		}
		if !exposeRootSessionCapability(liveSess) {
			return capabilityDenied(toolName, "session capability is restricted to root sessions")
		}
		return nil
	}
	if isNonRootChild(liveSess) && !ownFolder {
		return capabilityDenied(toolName, "cross-session write capabilities are restricted to root sessions")
	}
	if agentproto.NormalizeRuntimeMode(liveSess.RuntimeMode) == agentproto.RuntimeModeReadOnly {
		if toolName == ToolSessionUpdate && risk == agentproto.CapabilityRiskConfirm {
			return nil
		}
		if toolName == ToolSessionStart && isProposalOrDismissStartArgs(args) {
			return nil
		}
		return capabilityDenied(toolName, "write capability is not permitted in read-only runtime mode")
	}
	return nil
}

func builtInSessionToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolSessionList,
			Domain:        "session",
			Action:        "list",
			Description:   "List sessions on all of the user's computers, in the current project or across all projects (optionally filtered by lineage or linked_to family), returning ID, title, status, model, computer, and timestamps. Sessions of offline_computers are as last seen.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaSessionList,
			ExposeToModel: exposeSessionReadCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionRead,
			Domain:        "session",
			Action:        "read",
			Description:   "Read a session on any of the user's computers: its summary/token usage, history, or complete transcript export by session_id (defaults to \"self\"). View 'summary', 'messages' (default), 'activity', or 'export'. Recover omitted handoff items with item_id and page long text with text_offset=nextTextOffset until null.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaSessionRead,
			ExposeToModel: exposeSessionReadCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionSearch,
			Domain:        "session",
			Action:        "search",
			Description:   "Search across sessions by title and persisted transcript text, returning matching sessions and snippets. It searches all of the user's computers at once: hits from another computer name it, and computers it could not search are listed.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaSessionSearch,
			ExposeToModel: exposeSessionReadCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionTargets,
			Domain:        "session",
			Action:        "targets",
			Description:   "List available execution devices with the agents installed on each and their models, whether each can open this computer's project files (attached_workspace_status), hardware attributes, labels, memory/disk resources, active turn counts, and local project path accessibility. Pick room members from it.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    true,
			InputSchema:   schemaSessionTargets,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionStart,
			Domain:        "session",
			Action:        "start",
			Description:   "Start a fresh/forked session (with optional worktree, device_requirements, and wake_when_done to ask it and be woken with its answer), emit a proposal/offer card (proposal=true or offer=true), start a pending proposal (proposal_id), or dismiss a pending proposal (proposal_id + dismiss=true). You lead what you start: when it waits for an approval or an answer, Kong tells you, and you settle it with session_send action=\"answer\".",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaSessionStart,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionSend,
			Domain:        "session",
			Action:        "send",
			Description:   "Send a message to a target session on any of the user's computers (action=\"message\"), settle an approval or question that one of your sub-sessions waits for (action=\"answer\"), or stop its active turn (action=\"stop\"). You decide whether the session needs the message for the work it is doing now: with steer=true it goes straight into its running turn, otherwise it is read once that turn ends. With wake_when_done it is an ask, and you are woken with the answer.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaSessionSend,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionHandoff,
			Domain:        "session",
			Action:        "handoff",
			Description:   "Hand off a remaining plan into a newly started forked or fresh session (with optional worktree, server_id/device_requirements, and wake_when_done).",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaSessionHandoff,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolSessionUpdate,
			Domain:        "session",
			Action:        "update",
			Description:   "Patch metadata or settings of a session on any of the user's computers (title, archived, promote_sidechat, clear_context, model, reasoning_effort, service_tier, runtime_mode). Omitted fields stay unchanged; raising runtime_mode asks the user, except for a session you started and up to your own mode.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    true,
			InputSchema:   schemaSessionUpdate,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
			ResolveRisk:   resolveSessionUpdateRisk,
		},
		{
			Name:          ToolSessionDelete,
			Domain:        "session",
			Action:        "delete",
			Description:   "Permanently delete 1 to 25 sessions on any of the user's computers. Always requires explicit user confirmation.",
			Risk:          agentproto.CapabilityRiskConfirm,
			CLIExposed:    true,
			InputSchema:   schemaSessionDelete,
			ExposeToModel: exposeRootSessionCapability,
			TargetCheck:   TargetSessionCapability,
		},
	}
}
