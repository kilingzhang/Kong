package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// A bot's chat runs on its character in place of Codex's instructions. Any
// other session keeps those.
func TestCodexRunsABotOnItsCharacter(t *testing.T) {
	started := make(chan string, 8)
	svc, _, _, _, _ := setupCodexSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		answer := map[string]any{}
		switch req.Method {
		case "thread/start":
			var p struct {
				Base string `json:"baseInstructions"`
			}
			_ = json.Unmarshal(req.Params, &p)
			started <- p.Base
			answer = map[string]any{
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": "/", "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "thread": m2ThreadWire("th-bot", "/", nil),
			}
		case "turn/start":
			answer = map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}}}
		}
		raw, _ := json.Marshal(answer)
		return protocol.Response{ID: req.ID, Result: raw}, nil
	})
	name, engine := "Rex", agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "", "", "")
	bot, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{Name: &name, Profile: &engine})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartTurnWithClientMessageID(context.Background(), bot.ChatSessionID, "hi", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case base := <-started:
			if strings.HasPrefix(base, "You are Rex:") {
				return
			}
			if base != "" {
				t.Fatalf("a thread started on %.80q", base)
			}
		case <-deadline:
			t.Fatal("the bot's thread never started on its character")
		}
	}
}

// A bot's chat is started and loaded without Codex's own tools, at the effort
// the bot talks with, and with the user's own tool servers off. Any other
// session keeps all of them. Codex does not remember this for a thread, so
// every start and every resume goes through the same setup.
func TestCodexGivesABotsChatNoToolsOfItsOwn(t *testing.T) {
	svc, drv, _, plain, _ := setupCodexSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		answer := map[string]any{}
		if req.Method == "config/read" {
			answer = map[string]any{
				"config":  map[string]any{"mcp_servers": map[string]any{"github": map[string]any{"command": "gh-mcp"}}},
				"origins": map[string]any{},
			}
		}
		raw, _ := json.Marshal(answer)
		return protocol.Response{ID: req.ID, Result: raw}, nil
	})
	name, engine := "Rex", agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "", "high", "")
	bot, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{Name: &name, Profile: &engine})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	proc, _, _, err := drv.ensureProcess(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type threadCfg struct {
		Features   map[string]bool           `json:"features"`
		WebSearch  string                    `json:"web_search"`
		Effort     string                    `json:"model_reasoning_effort"`
		CompactAt  int                       `json:"model_auto_compact_token_limit"`
		MCPServers map[string]map[string]any `json:"mcp_servers"`
		Skills     map[string]any            `json:"skills"`
		Agents     map[string]any            `json:"agents"`
	}
	config := func(sessionID string) (cfg threadCfg) {
		t.Helper()
		raw, err := drv.threadConfig(ctx, proc, sessionID, "high", "http://127.0.0.1/mcp", "token", nil)
		if err == nil {
			err = json.Unmarshal(raw, &cfg)
		}
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}

	chat := config(bot.ChatSessionID)
	for _, feature := range []string{"shell_tool", "unified_exec", "apps", "plugins", "multi_agent", "multi_agent_v2", "skills", "memories", "sleep_tool", "view_image", "goals"} {
		if on, set := chat.Features[feature]; on || !set {
			t.Errorf("the bot's chat has Codex's %s", feature)
		}
	}
	if chat.WebSearch != "disabled" || chat.Effort != agentproto.BotTalkEffortDefault || chat.CompactAt != 60_000 {
		t.Fatalf("the bot's chat: web search %q, effort %q, compacts at %d", chat.WebSearch, chat.Effort, chat.CompactAt)
	}
	// Codex writes the list of the user's skills into a thread whatever the
	// feature says. A chat without a shell can open none of them.
	if list, set := chat.Skills["include_instructions"]; !set || list != false {
		t.Fatalf("the bot's chat carries the list of the user's skills: %v", chat.Skills)
	}
	// A model whose list asks for sub-agents is told it heads a team, with
	// the features off as well.
	if team, set := chat.Agents["enabled"]; !set || team != false {
		t.Fatalf("the bot's chat is told it heads a team of Codex's agents: %v", chat.Agents)
	}
	if chat.MCPServers["kong-ctrlmcp"]["url"] != "http://127.0.0.1/mcp" {
		t.Fatalf("the bot's chat lost Kong's tools: %v", chat.MCPServers)
	}
	if chat.MCPServers["github"]["enabled"] != false {
		t.Fatalf("the bot's chat has the user's own tool server: %v", chat.MCPServers["github"])
	}
	// A turn of the chat can change nothing with Codex's own means and asks
	// nobody to be let, whatever the bot's mode is. Any other session keeps
	// its mode.
	policies := func(sessionID string) (readOnly bool, approval string) {
		t.Helper()
		turn := &Session{driver: drv, sessionID: sessionID}
		params, _, _ := turn.buildTurnStartParams(ctx, turnStartParamsInput{
			req: agentsvc.ProviderTurnRequest{Prompt: "hello"}, threadID: "thr-1", effModel: "gpt-5.4", effMode: agentproto.RuntimeModeFullAccess,
		})
		_, readOnly = (*params.SandboxPolicy).(protocol.SandboxPolicyReadOnly)
		raw, _ := json.Marshal(params.ApprovalPolicy)
		return readOnly, string(raw)
	}
	if readOnly, approval := policies(bot.ChatSessionID); !readOnly || !strings.Contains(approval, "never") {
		t.Fatalf("a turn of the bot's chat may write (read only: %v) or asks to be let (approval %s)", readOnly, approval)
	}
	if readOnly, _ := policies(plain.ID); readOnly {
		t.Fatal("a full access session of the user runs read only")
	}
	// The same setup comes again whenever the thread is loaded.
	if again := config(bot.ChatSessionID); again.Features["shell_tool"] || again.Effort != agentproto.BotTalkEffortDefault {
		t.Fatalf("the second setup differs: %+v", again)
	}

	other := config(plain.ID)
	if len(other.Features) != 0 || other.WebSearch != "" || other.Effort != "high" || other.CompactAt != 0 || other.MCPServers["github"] != nil || other.Skills != nil || other.Agents != nil {
		t.Fatalf("an ordinary session was set up as a bot's chat: %+v", other)
	}
}

// When a thread is resumed, Codex sends the usage the thread had before. That
// notice belongs to no running turn, so it sets the totals and is no model
// call: counted as one, the last call before a restart would be added to the
// first turn after it.
func TestCodexResumedUsageIsNoModelCall(t *testing.T) {
	_, drv, _, plain, _ := setupCodexSubagentTestService(t, func(req protocol.Request) (protocol.Response, error) {
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	sess := &Session{driver: drv, sessionID: plain.ID}
	drv.mu.Lock()
	drv.sessionsByThread["th-resumed"] = sess
	drv.mu.Unlock()
	notice := func(turn string) protocol.ThreadTokenUsageUpdatedNotification {
		return protocol.ThreadTokenUsageUpdatedNotification{ThreadID: "th-resumed", TurnID: turn}
	}
	if !drv.replaysTokenUsage(notice("turn-before-the-restart")) || !drv.replaysTokenUsage(notice("")) {
		t.Fatal("usage that came with the resume, before any turn, counts as a model call")
	}
	sess.mu.Lock()
	sess.activeTurnID = "turn-now"
	sess.mu.Unlock()
	if !drv.replaysTokenUsage(notice("turn-before-the-restart")) {
		t.Fatal("usage of an earlier turn counts as a call of the running one")
	}
	if drv.replaysTokenUsage(notice("turn-now")) || drv.replaysTokenUsage(notice("")) {
		t.Fatal("usage of the running turn does not count")
	}
	// A thread Kong has no session for, such as a single question, is counted as before.
	if drv.replaysTokenUsage(protocol.ThreadTokenUsageUpdatedNotification{ThreadID: "th-loose", TurnID: "t"}) {
		t.Fatal("usage of a thread without a session was taken for a replay")
	}
}
