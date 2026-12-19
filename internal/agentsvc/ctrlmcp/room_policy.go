//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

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

const roomWithSchemaFragment = `{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","properties":{"agent":{"type":"string","description":"Agent to run, such as codex, claude, or kimi. Leave out to let Kong pick by kind of work."},"model":{"type":"string","description":"Model for that agent."},"work":{"type":"string","enum":["researcher","executor","planner","verifier"],"description":"Kind of work, when Kong picks the agent and model from the user's settings (default executor)."},"name":{"type":"string","description":"Name in the room; Kong gives one from the room's theme when left out."}},"additionalProperties":false}}`

var (
	schemaRoomOpen = json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","description":"What the job is, for the person: at most four words."},"goal":{"type":"string","description":"The whole job, as you would put it to the members."},"with":` + roomWithSchemaFragment + `,"mode":{"type":"string","enum":["split","each"],"description":"split (default): the job is split into tasks members take. each: every member works the same question out alone."},"starters":{"type":"array","items":{"type":"string"},"description":"Names of members woken at the start besides you, the opener."}},"required":["title","goal","with"],"additionalProperties":false}`)

	schemaRoomInvite = json.RawMessage(`{"type":"object","properties":{"with":` + roomWithSchemaFragment + `},"required":["with"],"additionalProperties":false}`)

	schemaRoomSay = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The message, its point on the first line. @name in it wakes that member."},"to":{"type":"string","description":"One member's name, or you for the person. Leave out to say it to the room; that wakes nobody."},"task":{"type":"string","description":"The task it is about."},"files":{"type":"array","items":{"type":"string"},"maxItems":10,"description":"Paths of files on this computer to share with it."}},"required":["text"],"additionalProperties":false}`)

	schemaRoomTask = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["add","take","step","done","drop","ask"],"description":"add tasks; take a free one; report a step; finish it as done with its result; drop it back to the list with a reason; ask the person a question about it."},"tasks":{"type":"array","maxItems":20,"items":{"type":"object","properties":{"title":{"type":"string","description":"At most four words, in the person's language."},"details":{"type":"string","description":"What exactly, which files it may change, and how to tell it is done."},"steps":{"type":"array","items":{"type":"string"}},"needs":{"type":"array","items":{"type":"string"},"description":"Ids of tasks whose result it uses."},"for":{"type":"string","description":"The one member it is for."},"changes":{"type":"array","items":{"type":"string"},"description":"In a shared folder: the files and folders it changes."},"changes_nothing":{"type":"boolean","description":"In a shared folder: it changes no files."}},"required":["title"],"additionalProperties":false},"description":"add: the tasks."},"task":{"type":"string","description":"The task's id. Leave out for the task you hold, or with take for the one offered to you."},"step":{"type":"string","description":"step: what you are on now."},"steps":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"state":{"type":"string","enum":["pending","doing","done"]}},"required":["text","state"],"additionalProperties":false},"description":"step: your plan for the task, replacing its steps."},"result":{"type":"string","description":"done: what came of it, the point on the first line."},"reason":{"type":"string","description":"drop: why you give it back."},"question":{"type":"string","description":"ask: the question for the person."},"options":{"type":"array","items":{"type":"string"},"maxItems":6,"description":"ask: answers the person can pick."}},"required":["action"],"additionalProperties":false}`)

	schemaRoomRead = json.RawMessage(`{"type":"object","properties":{"task":{"type":"string","description":"One task in full."},"seq":{"type":"integer","minimum":1,"description":"One message in full, by its #number."},"before":{"type":"integer","minimum":1,"description":"Older messages, before this #number."}},"additionalProperties":false}`)
)

// exposeRoomOpen offers room_open to sessions that can lead a room: root
// sessions that are not in one already. A bot's chat opens rooms another way.
func exposeRoomOpen(sess *agentproto.Session) bool {
	return exposeRootSessionCapability(sess) && sess.Schedulers.Room == nil && !sess.ActsAsBot() && sess.BotID == ""
}

// exposeRoomMember offers the room's own tools to its members.
func exposeRoomMember(sess *agentproto.Session) bool {
	return sess != nil && sess.Schedulers.Room != nil && sess.Schedulers.Room.RoomID != ""
}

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
			NoReview:      true,
		}
	}
	return []ToolDecl{
		decl(ToolRoomOpen, "open", "Open a room: agents that do one job together from a shared task list, with you as the opener who splits the job. Kong runs the list, wakes members when there is something for them, and starts a session for each member you name.", agentproto.CapabilityRiskWrite, schemaRoomOpen, exposeRoomOpen),
		decl(ToolRoomInvite, "invite", "Add members to your room. Only the opener and the person can.", agentproto.CapabilityRiskWrite, schemaRoomInvite, exposeRoomMember),
		decl(ToolRoomSay, "say", "Say something to your room or to one member.", agentproto.CapabilityRiskWrite, schemaRoomSay, exposeRoomMember),
		decl(ToolRoomTask, "task", "Work with your room's task list: add tasks, take one, report a step, finish it, give it back, or ask the person. Every reply tells you your task, what is free, and what is new.", agentproto.CapabilityRiskWrite, schemaRoomTask, exposeRoomMember),
		decl(ToolRoomRead, "read", "Read your room: one task in full, one message in full, or older messages.", agentproto.CapabilityRiskRead, schemaRoomRead, exposeRoomMember),
	}
}
