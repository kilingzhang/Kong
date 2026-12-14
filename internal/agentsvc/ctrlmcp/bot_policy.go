//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

// bot_report ends an automated bot turn with one report. The service turns it
// into the report card, unread mark, and attention count.
var schemaBotReport = json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["nothing","update","needs_you"],"description":"nothing: nothing changed the user would want to know. update: something worth reading later. needs_you: the user must act or decide."},"headline":{"type":"string","minLength":1,"maxLength":80,"description":"One line the user reads first."},"details":{"type":"string","maxLength":4096,"description":"Optional markdown with what you found and what you did."},"session_ids":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"Sessions the report is about."}},"required":["status","headline"],"additionalProperties":false}`)

// bot_watch keeps the bot's watch list, which its heartbeat goes over.
var schemaBotWatch = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","add","remove"],"description":"list: show the watch list. add: keep an eye on something. remove: drop an item once it is done or the user no longer wants it."},"text":{"type":"string","maxLength":200,"description":"For add: what to watch for, in the user's words, such as \"Tell me when the release session finishes\"."},"every_minutes":{"type":"integer","minimum":0,"description":"For add: how often the item needs a look outside Kong, such as checking a pull request; at least 15. Leave it 0 when the item only concerns the user's sessions: the heartbeat looks whenever they change."},"id":{"type":"string","description":"For remove: the item's ID from the list."}},"required":["action"],"additionalProperties":false}`)

func builtInBotToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolBotReport,
			Domain:        "bot",
			Action:        "report",
			Description:   "End a turn that a routine or Kong started (not the user) with one report of what you found. Call it once, as the last step.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotReport,
			ExposeToModel: exposeBotReport,
			TargetCheck:   TargetCallerSelf,
			// A report only lands in the bot's own chat; a prompt would stall the routine until someone answers.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolBotWatch,
			Domain:        "bot",
			Action:        "watch",
			Description:   "Keep an eye on something for the user. Your heartbeat goes over the watch list on its interval, and also within minutes of a session finishing, failing, or waiting on the user, and wakes you when an item needs a look. Returns the whole list.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotWatch,
			ExposeToModel: exposeBotWatch,
			TargetCheck:   TargetCallerSelf,
			// The list only belongs to the bot; a prompt would stall a heartbeat until someone answers.
			NoEnginePrompt: true,
		},
	}
}

// exposeBotWatch offers bot_watch in a bot's chat only.
func exposeBotWatch(sess *agentproto.Session) bool {
	return sess != nil && sess.IsBotChat()
}

// exposeBotReport offers bot_report in a bot's chat and its decision side chats.
func exposeBotReport(sess *agentproto.Session) bool {
	return sess != nil && (sess.IsBotChat() || sess.IsBotDecisionChat())
}
