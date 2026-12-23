//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
)

// Room tools (docs/specs/hive.md 6). The CLI exposes the same set as `kong room <action>`.
const (
	ToolRoomOpen   = agentproto.CtrlMCPToolRoomOpen
	ToolRoomInvite = agentproto.CtrlMCPToolRoomInvite
	ToolRoomSay    = agentproto.CtrlMCPToolRoomSay
	ToolRoomTask   = agentproto.CtrlMCPToolRoomTask
	ToolRoomRead   = agentproto.CtrlMCPToolRoomRead
)

const roomWithSchemaFragment = `{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","properties":{"agent":{"type":"string","description":"Agent to run, such as codex, claude, or kimi, that session_targets lists for the member's computer. Leave out for your own."},"model":{"type":"string","description":"Model of that agent, as session_targets lists it for that computer. Leave out for the agent's default there."},"reasoning_effort":{"type":"string","description":"Reasoning effort for that model. Leave out for its default."},"service_tier":{"type":"string","enum":["standard","fast"],"description":"Speed for that model. Leave out for standard."},"name":{"type":"string","description":"Name in the room; Kong gives one from the room's theme when left out."},"computer":{"type":"string","description":"One of the user's computers, by name or id, to run this member on, with an agent and model that computer has; it works on the project's files over Kong's network, so it must be able to open them. Leave out for your own computer, or, as a bot, for the project's."}},"additionalProperties":false}}`

var (
	schemaRoomOpen = json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","description":"What the job is, for the person: at most four words."},"goal":{"type":"string","description":"The whole job, as you would put it to the members."},"with":` + roomWithSchemaFragment + `,"mode":{"type":"string","enum":["split","each"],"description":"split (default): the job is split into tasks members take. each: every member works the same question out alone, and you write one conclusion from all the answers."},"files":{"type":"string","enum":["own","shared"],"description":"Usually leave out: Kong gives every member its own copy of a room branch when the project is a Git repository, and merges each finished task into it. shared: everybody works in the one project folder, and tasks that change the same files wait for each other; choose it only when the person asked for it."},"starters":{"type":"array","items":{"type":"string"},"description":"Names of members woken at the start besides you, the opener."},"project_id":{"type":"string","description":"Bots only, and then required: the person's project the job is in, from session_list. Kong starts every member there, and the first one opens the room. Others open rooms in their own project."}},"required":["title","goal","with"],"additionalProperties":false}`)

	schemaRoomInvite = json.RawMessage(`{"type":"object","properties":{"with":` + roomWithSchemaFragment + `},"required":["with"],"additionalProperties":false}`)

	schemaRoomSay = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The message, its point on the first line. @name in it wakes that member."},"to":{"type":"string","description":"One member's name, or you for the person. Leave out to say it to the room; that wakes nobody."},"task":{"type":"string","description":"The task it is about."},"files":{"type":"array","items":{"type":"string"},"maxItems":10,"description":"Paths of files on this computer to share with it."},"room":{"type":"string","description":"Bots only: the room's id from room_open. A bot speaks for the person: its word goes to the lead, to one member with to, or to every member with to everyone; with task on a question the person was asked, it answers it."}},"required":["text"],"additionalProperties":false}`)

	schemaRoomTask = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["add","take","step","done","drop","ask"],"description":"add tasks; take a free one; report a step; finish it as done with its result; drop it back to the list with a reason; ask the person a question about it."},"tasks":{"type":"array","maxItems":20,"items":{"type":"object","properties":{"title":{"type":"string","description":"At most four words, in the person's language."},"details":{"type":"string","description":"What exactly, which files it may change, and how to tell it is done."},"steps":{"type":"array","items":{"type":"string"}},"needs":{"type":"array","items":{"type":"string"},"description":"Ids of tasks whose result it uses."},"for":{"type":"string","description":"The one member it is for."},"changes":{"type":"array","items":{"type":"string"},"description":"In a shared folder, required unless changes_nothing: the files and folders it changes. Tasks that change the same files wait for each other."},"changes_nothing":{"type":"boolean","description":"In a shared folder: it changes no files."}},"required":["title"],"additionalProperties":false},"description":"add: the tasks."},"task":{"type":"string","description":"The task's id. Leave out for the task you hold, or with take for the one offered to you."},"step":{"type":"string","description":"step: what you are on now."},"steps":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"state":{"type":"string","enum":["pending","doing","done"]}},"required":["text","state"],"additionalProperties":false},"description":"step: your plan for the task, replacing its steps."},"result":{"type":"string","description":"done: what came of it, as a chat message the person reads: the point on the first line, one to three short sentences. When you review the whole, done without a task finishes the room with this as its conclusion."},"reason":{"type":"string","description":"drop: why you give it back."},"question":{"type":"string","description":"ask: the question for the person."},"options":{"type":"array","items":{"type":"string"},"maxItems":6,"description":"ask: answers the person can pick."}},"required":["action"],"additionalProperties":false}`)

	schemaRoomRead = json.RawMessage(`{"type":"object","properties":{"task":{"type":"string","description":"One task in full."},"seq":{"type":"integer","minimum":1,"description":"One message in full, by its #number."},"before":{"type":"integer","minimum":1,"description":"Older messages, before this #number."},"room":{"type":"string","description":"Bots only: the room's id from room_open. Without task, seq, or before, a bot sees where the room stands."}},"additionalProperties":false}`)
)

// exposeRoomOpen offers room_open to sessions that can lead a room: root
// sessions that are not in one already, and a bot's chat, which opens rooms
// for the person in their projects (docs/specs/hive.md 7.6).
func exposeRoomOpen(sess *agentproto.Session) bool {
	return exposeInBotChat(sess) || exposeRootSessionCapability(sess) && roomOf(sess) == "" && sess.BotID == ""
}

// exposeRoomMember offers the room's own tools to its members.
func exposeRoomMember(sess *agentproto.Session) bool {
	return roomOf(sess) != ""
}

// exposeRoomOrBot offers room_say and room_read to members and to a bot's
// chat, for the rooms it opened.
func exposeRoomOrBot(sess *agentproto.Session) bool {
	return roomOf(sess) != "" || exposeInBotChat(sess)
}

// roomOf returns the room a session is a member of.
func roomOf(sess *agentproto.Session) string {
	if sess == nil || sess.Schedulers.Room == nil {
		return ""
	}
	return sess.Schedulers.Room.RoomID
}

// IsRoomTool reports whether a tool works on a room.
func IsRoomTool(name string) bool { return strings.HasPrefix(name, "room_") }

func roomToolDecls() []ToolDecl {
	decl := func(name, action, description string, risk agentproto.CapabilityRisk, schema json.RawMessage, expose func(*agentproto.Session) bool) ToolDecl {
		return ToolDecl{
			Name:          name,
			Domain:        "room",
			Action:        action,
			Description:   description,
			Risk:          risk,
			CLIExposed:    true,
			InputSchema:   schema,
			ExposeToModel: expose,
			TargetCheck:   TargetCallerSelf,
			NoBotCheck:    true,
		}
	}
	open := decl(ToolRoomOpen, "open", "Open a room (the person calls it a hive): agents that do one job together from a shared task list, with you as the opener who splits the job. Kong runs the list, wakes members when there is something for them, and starts a session for each member you name. A bot opens one for the person in one of their projects; the first member opens it, and Kong tells the bot when it needs the person or ends. Open one instead of using your own subagents when the person asks for several agents to work together, or when the job needs different agents or another computer; for quick lookups inside your own work, keep using your own subagents.", agentproto.CapabilityRiskWrite, schemaRoomOpen, exposeRoomOpen)
	invite := decl(ToolRoomInvite, "invite", "Add members to your room. Only the opener and the person can.", agentproto.CapabilityRiskWrite, schemaRoomInvite, exposeRoomMember)
	// These start sessions, so in a bot's work the computer setting for Bots
	// applies to them as to session_start (docs/specs/bots.md 10.3).
	open.NoBotCheck, invite.NoBotCheck = false, false
	return []ToolDecl{
		open,
		invite,
		decl(ToolRoomSay, "say", "Say something to your room or to one member.", agentproto.CapabilityRiskWrite, schemaRoomSay, exposeRoomOrBot),
		decl(ToolRoomTask, "task", "Work with your room's task list: add tasks, take one, report a step, finish it, give it back, or ask the person. Every reply tells you your task, what is free, and what is new.", agentproto.CapabilityRiskWrite, schemaRoomTask, exposeRoomMember),
		decl(ToolRoomRead, "read", "Read your room: one task in full, one message in full, or older messages.", agentproto.CapabilityRiskRead, schemaRoomRead, exposeRoomOrBot),
	}
}
