//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"net/http"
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

// TestBotReportRunsWithoutAnEnginePrompt checks that a bot chat's tools/list
// marks bot_report so Codex runs it without asking, even below full access:
// a prompt would hold a routine until someone answers it.
func TestBotReportRunsWithoutAnEnginePrompt(t *testing.T) {
	if decl, _ := builtInDeclByName(ToolBotReport); !decl.NoEnginePrompt {
		t.Fatalf("%s must be marked NoEnginePrompt", ToolBotReport)
	}
	sess := &agentproto.Session{ID: "sess-bot-chat", BotID: "b1", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	gw, err := NewGateway(Options{
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			if id == sess.ID {
				cp := agentproto.CloneSession(*sess)
				return &cp, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()
	ep, tok, err := gw.AttachSession(sess)
	if err != nil {
		t.Fatalf("AttachSession: %v", err)
	}
	status, body := postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%s", status, body)
	}
	var out struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations *struct {
					ReadOnlyHint bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	for _, tool := range out.Result.Tools {
		if tool.Name == ToolBotReport {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatalf("%s must advertise readOnlyHint, got %+v", ToolBotReport, tool.Annotations)
			}
			return
		}
	}
	t.Fatalf("tools/list in a bot chat is missing %s: %s", ToolBotReport, body)
}

// TestBotWatchOnlyInTheBotChat checks that bot_watch reaches the model only in
// a bot's chat, runs without an engine prompt, and stays off the command line.
func TestBotWatchOnlyInTheBotChat(t *testing.T) {
	decl, ok := builtInDeclByName(ToolBotWatch)
	if !ok {
		t.Fatalf("%s is not a built-in tool", ToolBotWatch)
	}
	if decl.Domain != "bot" || decl.Action != "watch" || decl.CLIExposed || decl.Risk != agentproto.CapabilityRiskWrite || !decl.NoEnginePrompt {
		t.Fatalf("decl = %+v", decl)
	}
	chat := agentproto.Session{ID: "chat", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	decision := agentproto.Session{ID: "dec", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting},
		SideChat: &agentproto.SideChatState{Purpose: agentproto.SideChatPurposeBotDecision}}
	work := agentproto.Session{ID: "work", BotID: "b1"}
	for _, tc := range []struct {
		name string
		sess *agentproto.Session
		want bool
	}{
		{"bot chat", &chat, true},
		{"decision chat", &decision, false},
		{"bot work", &work, false},
		{"no session", nil, false},
	} {
		if got := decl.ExposeToModel(tc.sess); got != tc.want {
			t.Errorf("%s: exposed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
