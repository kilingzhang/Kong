//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

// ToolTask works with the user's tasks (docs/specs/tasks.md 5). It is one tool
// with an action, so that a chat which never touches a task carries little for
// it. `kong task <action>` is the same.
const ToolTask = agentproto.CtrlMCPToolTask

var schemaTask = json.RawMessage(`{"type":"object","properties":{` +
	`"action":{"type":"string","enum":["find","read","create","update","comment","link","unlink","delete"],"description":"find: tasks by query, the open ones without it.\nread: one task with its comments, links, and history.\ncreate: make one, when the person asked for it.\nupdate: change title, description, project, stage, priority, labels, or boxes; of a task this chat does not work on, title and description are a proposal; close or open it again when the person said so.\ncomment: write to it, or record what the person decided.\nlink: say that this chat works on it, or link any other resource.\nunlink: take a link away, or end this chat's work on it.\ndelete: put it away; Kong asks the person first."},` +
	`"task":{"type":"string","description":"Which task: its name such as T-128 dev-remote, its address, or the address of a pull request or issue it links. Leave out for the one this chat works on."},` +
	`"query":{"type":"string","description":"find: words, or a name."},` +
	`"closed":{"type":"boolean","description":"find: closed ones too."},` +
	`"limit":{"type":"integer","minimum":1,"maximum":50,"description":"find: how many, 20 by default."},` +
	`"before":{"type":"integer","description":"read: older history, before the earlier of the last answer."},` +
	`"title":{"type":"string"},"description":{"type":"string","description":"Markdown. Lines such as - [ ] text are boxes."},` +
	`"stage":{"type":"string","description":"How far it has come: plan, build, test, deploy, or a stage of its project; empty for none."},` +
	`"priority":{"type":"string","enum":["none","low","medium","high","urgent"]},` +
	`"labels":{"type":"array","items":{"type":"string"}},` +
	`"project_id":{"type":"string","description":"create: its project, this chat's by default, or none. update: another project, or none. find: only tasks of this project. this means the chat's."},` +
	`"computer":{"type":"string","description":"create: the computer that keeps it, by name; this one by default."},` +
	`"done":{"type":"array","items":{"type":"string"},"description":"update: texts of boxes to tick."},` +
	`"not_done":{"type":"array","items":{"type":"string"},"description":"update: texts of boxes to clear."},` +
	`"state":{"type":"string","enum":["open","completed","not_planned","duplicate"],"description":"update, with said."},` +
	`"duplicate_of":{"type":"string","description":"With state duplicate: the task it repeats."},` +
	`"text":{"type":"string","description":"comment: Markdown, the point first."},` +
	`"comment":{"type":"string","description":"comment: the id of one of your own to change, or to remove without text."},` +
	`"decision":{"type":"boolean","description":"comment, with said: the person decided this."},` +
	`"said":{"type":"string","description":"The person's own words that ask for this, exactly as they wrote them in this chat."},` +
	`"resource":{"type":"string","description":"link, unlink: a web address, a session id, a commit, a branch, a path, path:line, #12, or another task; for unlink also a link's id. Leave out for this chat."},` +
	`"kind":{"type":"string","enum":["session","hive","bot","schedule","project","worktree","branch","commit","request","code","file","web","host_issue","issue","flow"],"description":"What resource is, when Kong does not recognize it. request is a pull or merge request, issue another task, flow a run of a Workflow."},` +
	`"relation":{"type":"string","enum":["works_on","produced","mentions","blocks","blocked_by","split_from","related"],"description":"How it relates to the task: related by default, works_on for this chat. create: works_on has this chat work on the new task."},` +
	`"on_merge":{"type":"string","enum":["close","ask"],"description":"link of a request, with said: whether its merge closes the task."},` +
	`"undo":{"type":"boolean","description":"unlink of a chat: also take back what it wrote to the task."},` +
	`"why":{"type":"string","description":"link, or a proposed text: the reason in one line."}` +
	`},"required":["action"],"additionalProperties":false}`)

func issueToolDecls() []ToolDecl {
	return []ToolDecl{{
		Name:          ToolTask,
		Domain:        "task",
		Description:   "The person's tasks, on all of their computers: things to get done, with discussion and links to chats, commits, pull requests, and files. Use it when the person speaks of a task, or when this chat works on one. Name a task to the person by its name, written as a Markdown link to its address. Do not start one, link one, or move this chat to one on your own.",
		Risk:          agentproto.CapabilityRiskWrite,
		CLIExposed:    true,
		InputSchema:   schemaTask,
		ExposeToModel: exposeTask,
		TargetCheck:   TargetCallerSelf,
		// Kong keeps to who may write what in the task's own rules, and asks the
		// user itself before it deletes one.
		NoEnginePrompt: true,
		NoBotCheck:     true,
		ResolveRisk:    taskRisk,
	}}
}

// exposeTask offers tasks to every chat a person reads: root sessions, Bots,
// side chats, and the members of a hive. The last two can only read.
func exposeTask(sess *agentproto.Session) bool {
	return exposeRootSessionCapability(sess) || exposeInBotChat(sess) || sess != nil && (sess.IsSideChat() || roomOf(sess) != "")
}

func taskRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &in)
	switch in.Action {
	case "find", "read":
		return agentproto.CapabilityRiskRead
	case "delete":
		return agentproto.CapabilityRiskConfirm
	}
	return agentproto.CapabilityRiskWrite
}
