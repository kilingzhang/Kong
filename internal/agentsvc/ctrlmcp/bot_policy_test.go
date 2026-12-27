//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"kong/internal/agentproto"
)

// TestBotToolsOnlyInTheBotChat checks that a bot's own tools reach the model
// only in a bot's chat, run without an engine prompt, stay off the command
// line, and are always loaded rather than found through tool search.
func TestBotToolsOnlyInTheBotChat(t *testing.T) {
	chat := agentproto.Session{ID: "chat", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	work := agentproto.Session{ID: "work", BotID: "b1"}
	plain := agentproto.Session{ID: "plain"}
	for name, action := range map[string]string{ToolBotWork: "work", ToolBotRoutine: "routine", ToolBotOffer: "offer"} {
		decl, ok := builtInDeclByName(name)
		if !ok {
			t.Fatalf("%s is not a built-in tool", name)
		}
		if decl.Domain != "bot" || decl.Action != action || decl.CLIExposed || decl.Risk != agentproto.CapabilityRiskWrite || !decl.NoEnginePrompt || !json.Valid(decl.InputSchema) {
			t.Fatalf("decl = %+v", decl)
		}
		for where, sess := range map[string]*agentproto.Session{"bot work": &work, "an ordinary session": &plain, "no session": nil} {
			if decl.ExposeToModel(sess) {
				t.Errorf("%s is offered in %s", name, where)
			}
		}
		if !decl.ExposeToModel(&chat) {
			t.Errorf("%s is missing in a bot's chat", name)
		}
		if !slices.Contains(DirectToolNames(), name) {
			t.Errorf("%s must be a direct tool so a bot sees it without searching", name)
		}
	}
}

// TestBotSayRunsWithoutAnEnginePrompt checks that a bot chat's tools/list
// marks say so Codex runs it without asking, even below full access: a prompt
// would hold a check-in until someone answers it.
func TestBotSayRunsWithoutAnEnginePrompt(t *testing.T) {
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
		if tool.Name == ToolBotSay {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatalf("%s must advertise readOnlyHint, got %+v", ToolBotSay, tool.Annotations)
			}
			return
		}
	}
	t.Fatalf("tools/list in a bot chat is missing %s: %s", ToolBotSay, body)
}

// TestPersonalAppsRisk counts each change as a write, and each reading of
// where the user is and how they are.
func TestPersonalAppsRisk(t *testing.T) {
	for args, want := range map[string]agentproto.CapabilityRisk{
		`{"app":"calendar","action":"list"}`:     agentproto.CapabilityRiskRead,
		`{"app":"calendar","action":"add"}`:      agentproto.CapabilityRiskWrite,
		`{"app":"location","action":"where"}`:    agentproto.CapabilityRiskWrite,
		`{"app":"health","action":"sleep"}`:      agentproto.CapabilityRiskWrite,
		`{"app":"health","action":"numbers"}`:    agentproto.CapabilityRiskWrite,
		`{"app":"reminders","action":"new one"}`: agentproto.CapabilityRiskWrite,
	} {
		if got := personalAppsRisk(nil, json.RawMessage(args)); got != want {
			t.Errorf("%s = %v, want %v", args, got, want)
		}
	}
}

// TestTalkerHasOnlyItsTools checks the tools of the two roles of a bot
// (docs/specs/bot-runtime.md, section 4): its chat talks and has no tool that
// reads at length or changes things, and its helpers have those and cannot
// start helpers.
func TestTalkerHasOnlyItsTools(t *testing.T) {
	chat := &agentproto.Session{ID: "chat", BotID: "b1", RuntimeMode: agentproto.RuntimeModeFullAccess,
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	work := &agentproto.Session{ID: "work", BotID: "b1", RuntimeMode: agentproto.RuntimeModeFullAccess,
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "chat"}}
	sessions := map[string]*agentproto.Session{chat.ID: chat, work.ID: work}
	gw, err := NewGateway(Options{
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			if sess := sessions[id]; sess != nil {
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
	names := func(sess *agentproto.Session) (out []string, size int) {
		for _, tool := range gw.VisibleTools(sess) {
			out = append(out, tool.Name)
			size += len(tool.Description) + len(tool.InputSchema)
		}
		return out, size
	}

	talker, size := names(chat)
	for _, name := range talker {
		if !IsTalkerTool(name) {
			t.Errorf("a bot's chat is offered %s", name)
		}
	}
	for _, name := range []string{ToolBotWork, ToolBotSay, ToolBotGlance, ToolBotRecall, ToolBotMemory, ToolBotRoutine, ToolBotOffer, ToolBotReact, ToolRoomOpen, ToolRoomSay, ToolRoomRead} {
		if !slices.Contains(talker, name) {
			t.Errorf("a bot's chat lacks %s", name)
		}
		if !slices.Contains(DirectToolNames(), name) {
			t.Errorf("%s must be a direct tool: a talker has no tool search", name)
		}
	}
	// The tools a conversation begins with are a sixth of its budget: 4,000
	// tokens, counted as four characters each. The three tools of a bot with a
	// life are registered by the server and come on top.
	if size > 16000 {
		t.Errorf("the talker's tools take %d characters, over 16,000", size)
	}

	helper, _ := names(work)
	for _, name := range []string{ToolSessionList, ToolSessionRead, ToolSessionStart, ToolBrowser, ToolPersonalApps, ToolBotApps, ToolBotAppCall, ToolBotProgress, ToolBotSay, ToolBotRecall, ToolBotKeep} {
		if !slices.Contains(helper, name) {
			t.Errorf("a helper lacks %s", name)
		}
	}
	for _, name := range []string{ToolBotWork, ToolBotGlance, ToolBotRoutine, ToolBotMemory} {
		if slices.Contains(helper, name) {
			t.Errorf("a helper is offered %s", name)
		}
	}

	// What is not listed does not run either.
	if _, err := gw.CallTool(t.Context(), chat.ID, ToolSessionList, json.RawMessage(`{}`)); err == nil || !IsCapabilityDenied(err) {
		t.Errorf("session_list from a bot's chat: %v, want a refusal", err)
	}
}
