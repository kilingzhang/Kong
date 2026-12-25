package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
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
