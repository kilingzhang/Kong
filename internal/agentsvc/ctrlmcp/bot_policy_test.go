//go:build !ios && !android

package ctrlmcp

import (
	"testing"

	"kong/internal/agentproto"
)

// TestBotReportOnlyInBotChats checks that bot_report reaches the model only
// in a bot chat and a bot's decision side chat, never in bot work or other
// sessions, and never on the command line.
func TestBotReportOnlyInBotChats(t *testing.T) {
	decl, ok := builtInDeclByName(ToolBotReport)
	if !ok {
		t.Fatalf("%s is not a built-in tool", ToolBotReport)
	}
	if decl.Domain != "bot" || decl.Action != "report" || decl.CLIExposed || decl.Risk != agentproto.CapabilityRiskWrite {
		t.Fatalf("decl = %+v", decl)
	}
	chat := agentproto.Session{ID: "chat", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	decision := agentproto.Session{ID: "dec", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting},
		SideChat: &agentproto.SideChatState{Purpose: agentproto.SideChatPurposeBotDecision}}
	work := agentproto.Session{ID: "work", BotID: "b1"}
	plain := agentproto.Session{ID: "plain"}
	for _, tc := range []struct {
		name string
		sess *agentproto.Session
		want bool
	}{
		{"bot chat", &chat, true},
		{"decision chat", &decision, true},
		{"bot work", &work, false},
		{"ordinary session", &plain, false},
		{"no session", nil, false},
	} {
		if got := decl.ExposeToModel(tc.sess); got != tc.want {
			t.Errorf("%s: exposed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
