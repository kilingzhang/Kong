//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// secretCall runs a tool the way the gateway does: the check first, then the tool.
func (e *cardEnv) secretCall(tool, args string) (string, error) {
	ctx, raw, sid := context.Background(), json.RawMessage(args), e.bot.ChatSessionID
	if tool == agentproto.CtrlMCPToolSecretRequest { // the card is the question
		out, err := e.svc.HandleSecretRequest(context.Background(), sid, raw)
		return string(out), err
	}
	if err := e.svc.CheckBotTool(ctx, sid, tool, agentproto.CapabilityRiskWrite, raw); err != nil {
		return "", err
	}
	out, err := e.svc.HandleSecretRun(ctx, sid, raw)
	return string(out), err
}

func TestSecretReachesOnlyTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	e := newCardEnv(t)
	end := e.begin(t, "List my issues")
	if _, err := e.secretCall("secret_run", `{"command":"true","secrets":["LINEAR_API_KEY"]}`); err == nil || !strings.Contains(err.Error(), "secret_request") {
		t.Fatalf("without the secret: %v", err)
	}
	ask := `{"name":"linear_api_key","description":"Your Linear key","url":"https://linear.app/settings/api"}`
	out, err := e.secretCall("secret_request", ask)
	if err != nil || !strings.Contains(out, "waiting") {
		t.Fatalf("ask = %s %v", out, err)
	}
	if out, _ = e.secretCall("secret_request", ask); !strings.Contains(out, "already") || len(e.events(agentproto.BotEventSecret)) != 1 {
		t.Fatalf("asked twice = %s", out)
	}
	card := e.events(agentproto.BotEventSecret)[0].Bot.Secret
	if card.Name != "LINEAR_API_KEY" || card.URL != "https://linear.app/settings/api" || card.Saved {
		t.Fatalf("card = %+v", card)
	}
	end()

	// Saving it marks the card and lets the bot go on, as if the user had said so.
	value := "lin_api_0123456789"
	before := len(e.driver.allPrompts())
	if _, err := e.svc.SaveBotSecret(t.Context(), agentproto.BotSecretSaveInput{Name: card.Name, Value: &value, Description: &card.Description}); err != nil {
		t.Fatal(err)
	}
	e.waitPrompts(t, before+1)
	mustContain(t, "the prompt", e.driver.lastPrompt(), "I saved LINEAR_API_KEY")
	if evs := e.events(agentproto.BotEventSecret); len(evs) != 2 || evs[1].Bot.Secret.ID != card.ID || !evs[1].Bot.Secret.Saved {
		t.Fatalf("events = %+v", evs)
	}
	botWait(t, "the turn to end", func() bool { return !e.svc.isTurnActive(e.bot.ChatSessionID) })
	if s := e.svc.ListBots().Secrets; len(s) != 1 || s[0].Description != "Your Linear key" {
		t.Fatalf("what the apps see = %+v", s)
	}
	blk, _ := e.svc.botTurnBlock(e.chat(t))
	mustContain(t, "the bot block", blk, "- LINEAR_API_KEY: Your Linear key")

	end = e.begin(t, "Go")
	defer end()
	run := `{"command":"echo \"key $LINEAR_API_KEY\"; printf %s \"$LINEAR_API_KEY\" | base64; exit 3","secrets":["LINEAR_API_KEY"],"reason":"Lists issues"}`
	out, err = e.secretCall("secret_run", run)
	if err != nil || !strings.Contains(out, `"exit_code":3`) || !strings.Contains(out, `key [LINEAR_API_KEY]\n[LINEAR_API_KEY]`) {
		t.Fatalf("run = %s %v", out, err)
	}
	if out, err = e.secretCall("secret_run", `{"command":"sleep 20","secrets":["LINEAR_API_KEY"],"timeout_seconds":1}`); err != nil || !strings.Contains(out, "stopped after 1s") {
		t.Fatalf("a slow command = %s %v", out, err)
	}
	if out, _ = e.secretCall("secret_request", ask); !strings.Contains(out, "saved") {
		t.Fatalf("asked for a saved one = %s", out)
	}
}
