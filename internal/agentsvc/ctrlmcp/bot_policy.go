//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

// bot_report ends an automated bot turn with one report. The service turns it
// into the report card, unread mark, and attention count.
var schemaBotReport = json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["nothing","update","needs_you"],"description":"nothing: nothing changed the user would want to know. update: something worth reading later. needs_you: the user must act or decide."},"headline":{"type":"string","minLength":1,"maxLength":80,"description":"One line the user reads first."},"details":{"type":"string","maxLength":4096,"description":"Optional markdown with what you found and what you did."},"session_ids":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"Sessions the report is about."}},"required":["status","headline"],"additionalProperties":false}`)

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
		},
	}
}

// exposeBotReport offers bot_report in a bot's chat and its decision side chats.
func exposeBotReport(sess *agentproto.Session) bool {
	return sess != nil && (sess.IsBotChat() || sess.IsBotDecisionChat())
}
