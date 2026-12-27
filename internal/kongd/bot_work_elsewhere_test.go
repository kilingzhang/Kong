package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// said is all that the last turn of an agent on hs was given.
func (hs *homeServer) said() string {
	hs.engine.mu.Lock()
	defer hs.engine.mu.Unlock()
	if len(hs.engine.turns) == 0 {
		return ""
	}
	turn := hs.engine.turns[len(hs.engine.turns)-1]
	return strings.Join(append(append([]string{turn.Prompt, turn.DeveloperInstr}, turn.AppendContext...), turn.UserTurnContext...), "\n")
}

// wasTold reports whether an agent on hs was given a turn that says what.
func (hs *homeServer) wasTold(what string) bool { return hs.timesTold(what) > 0 }

// timesTold is how many turns that say what the agents on hs were given.
func (hs *homeServer) timesTold(what string) int {
	hs.engine.mu.Lock()
	defer hs.engine.mu.Unlock()
	n := 0
	for _, turn := range hs.engine.turns {
		if strings.Contains(turn.Prompt, what) {
			n++
		}
	}
	return n
}

// turnCount is how many turns the agents on hs were given.
func (hs *homeServer) turnCount() int {
	hs.engine.mu.Lock()
	defer hs.engine.mu.Unlock()
	return len(hs.engine.turns)
}

// ask sends a request as an engine on hs does, and returns the answer.
func (hs *homeServer) ask(ctx context.Context, req agentproto.PendingRequest) agentproto.RequestDecision {
	resp, _ := hs.agent.WaitPendingRequest(ctx, req, agentproto.RequestDecision{Action: "stopped"}, func(d agentproto.RequestDecision) (any, string, error) {
		return d, d.Action, nil
	})
	d, _ := resp.(agentproto.RequestDecision)
	return d
}

// openCard waits for the one open card of a chat on hs.
func (hs *homeServer) openCard(t *testing.T, sessionID string) agentproto.PendingRequest {
	t.Helper()
	var open []agentproto.PendingRequest
	eventually(t, "a card", func() bool {
		open = hs.agent.PendingRequests(sessionID)
		return len(open) == 1
	})
	return open[0]
}

// A Bot follows work it has on another computer as it does work on its own
// (docs/specs/chat-home.md 8).
func TestBotWorkOnAnotherComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	name, engine, mode := "Scout", agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""), agentproto.RuntimeModeWorkspaceWrite
	bot, err := p.project.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Profile: &engine, RuntimeMode: &mode})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to be ready", func() bool { return p.project.idle(bot.ChatSessionID) })
	rules, err := filepath.Glob(filepath.Join(p.project.dir, "*", bot.ID, agentproto.BotFileAgents))
	if err != nil || len(rules) != 1 {
		t.Fatalf("AGENTS.md of the bot: %v, %v", rules, err)
	}
	if err := os.WriteFile(rules[0], []byte("Never push on a Friday."), 0o600); err != nil {
		t.Fatal(err)
	}

	p.chat.engine.setHold(true)
	// The bot gives the work to a helper on the other computer.
	out, err := p.project.call(t, ctx, bot.ChatSessionID, ctrlmcp.ToolBotWork, map[string]any{
		"action": "start", "about": "Build the app", "task": "build it", "computer": p.chat.hostID, "project": p.projectID,
	})
	if err != nil {
		t.Fatal(err)
	}
	work, _ := out["id"].(string)
	eventually(t, "the work to start", func() bool { return strings.Contains(p.chat.said(), "build it") })
	if got := p.session(t, work); got.BotID != bot.ID || got.BotHost != p.project.hostID || got.ProjectHost != p.project.hostID {
		t.Fatalf("the work is of bot %q on %q, project on %q", got.BotID, got.BotHost, got.ProjectHost)
	}
	if said := p.chat.said(); !strings.Contains(said, "Never push on a Friday.") {
		t.Fatalf("the work was not told the bot's rules:\n%s", said)
	}

	// The bot knows how it goes.
	p.project.holds(t, work)
	talk := func(prompt string) {
		t.Helper()
		callInto(t, ctx, p.project.rpc, "agent.turn.start", map[string]any{"session_id": bot.ChatSessionID, "prompt": prompt, "skip_translation": true}, nil)
		eventually(t, "the bot to answer", func() bool { return p.project.idle(bot.ChatSessionID) })
	}
	eventually(t, "the bot to know that it works", func() bool {
		talk("how is it going?")
		return strings.Contains(p.project.said(), `- session "Build the app" (`+work+`) on `) && strings.Contains(p.project.said(), "working for")
	})

	// What it needs the user for shows in the bot's chat, and the answer there
	// lets it go on.
	command := func(cmd string) agentproto.PendingRequest {
		return agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, SessionID: work, TurnID: heldTurnID, ItemID: "item", Command: cmd}
	}
	if d := p.chat.ask(ctx, command("rm -rf build")); d.Action == "accept" {
		t.Fatalf("the work went on without the user: %+v", d)
	}
	card := p.project.openCard(t, bot.ChatSessionID)
	if card.Command != "rm -rf build" {
		t.Fatalf("card = %+v", card)
	}
	if twin := p.chat.openCard(t, work); twin.ID != card.ID {
		t.Fatalf("the work shows card %s, the bot's chat %s", twin.ID, card.ID)
	}
	if err := p.project.agent.RespondRequest(ctx, bot.ChatSessionID, card.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card to go on both computers", func() bool {
		return len(p.project.agent.PendingRequests(bot.ChatSessionID))+len(p.chat.agent.PendingRequests(work)) == 0
	})
	if d := p.chat.ask(ctx, command("rm -rf build")); d.Action != "accept" {
		t.Fatalf("what the user allowed was not let through: %+v", d)
	}

	// Answering on the work's own computer counts too.
	_ = p.chat.ask(ctx, command("rm -rf dist"))
	card = p.project.openCard(t, bot.ChatSessionID)
	if err := p.chat.agent.RespondRequest(ctx, work, card.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card to go", func() bool { return len(p.project.agent.PendingRequests(bot.ChatSessionID)) == 0 })

	// The bot's tools run on its own computer.
	if _, err := p.chat.call(t, ctx, work, ctrlmcp.ToolSecretRequest, map[string]any{"name": "LINEAR_API_KEY", "description": "Your Linear key"}); err != nil {
		t.Fatal(err)
	}
	key := "lin_api_0123456789"
	if _, err := p.project.agent.SaveBotSecret(ctx, agentproto.BotSecretSaveInput{Name: "LINEAR_API_KEY", Value: &key}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to hear of the key", func() bool { return strings.Contains(p.project.said(), "I saved LINEAR_API_KEY") })

	// They get the files the work names there, larger than one message.
	video := filepath.Join(t.TempDir(), "demo.mp4")
	content := bytes.Repeat([]byte{0, 1, 2, 0xff}, 400<<10)
	if err := os.WriteFile(video, content, 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"files": []string{video}})
	sent, err := p.project.agent.FetchToolFiles(ctx, agentproto.SessionToolInput{Tool: ctrlmcp.ToolBrowser, Args: args, Files: []string{video}, Caller: agentproto.SessionCaller{Device: p.chat.hostID}})
	if err != nil {
		t.Fatal(err)
	}
	var copied struct{ Files []string }
	if err := json.Unmarshal(sent, &copied); err != nil || len(copied.Files) != 1 || !strings.HasPrefix(copied.Files[0], p.project.dir) {
		t.Fatalf("sent %s, %v", sent, err)
	}
	if got, err := os.ReadFile(copied.Files[0]); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("the copy has %d bytes, %v", len(got), err)
	}

	// The bot's mode is its work's.
	readOnly := agentproto.RuntimeModeReadOnly
	if _, err := p.project.agent.UpsertBot(ctx, agentproto.BotUpsertInput{ID: bot.ID, RuntimeMode: &readOnly}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the work to follow the bot's mode", func() bool { return p.session(t, work).RuntimeMode == readOnly })

	// An answer to its question reaches it as a message.
	_ = p.chat.ask(ctx, agentproto.PendingRequest{Kind: agentproto.PendingRequestUserInput, SessionID: work, TurnID: heldTurnID, ItemID: "question",
		Questions: []agentproto.PendingQuestion{{ID: "q", Question: "Which branch?"}}})
	card = p.project.openCard(t, bot.ChatSessionID)
	if err := p.project.agent.RespondRequest(ctx, bot.ChatSessionID, card.ID, agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"q": {"release-7"}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card to go on both computers", func() bool {
		return len(p.project.agent.PendingRequests(bot.ChatSessionID))+len(p.chat.agent.PendingRequests(work)) == 0
	})

	// It texts the user a milestone, and the bot reads about it.
	eventually(t, "the bot to be idle", func() bool { return p.project.idle(bot.ChatSessionID) })
	if out, err := p.chat.agent.HandleBotProgress(work, json.RawMessage(`{"text":"Half of it builds"}`)); err != nil || string(out) != `{"sent":true}` {
		t.Fatalf("the milestone: %s, %v", out, err)
	}
	eventually(t, "the bot to know of the milestone", func() bool {
		talk("anything new?")
		return strings.Contains(p.project.said(), "Half of it builds")
	})

	// Its end reaches the bot's chat without a turn of the bot.
	before := p.project.turnCount()
	p.chat.engine.setHold(false)
	p.chat.engine.endHeldTurn("completed")
	eventually(t, "the work to go on with the answer", func() bool { return strings.Contains(p.chat.said(), "release-7") })
	eventually(t, "the chat to have what came of it", func() bool {
		day, err := p.project.agent.BotToday(agentproto.BotTodayInput{ID: bot.ID})
		return err == nil && slices.ContainsFunc(append(day.Done, day.Quiet...), func(r agentproto.BotTodayRow) bool {
			return r.Kind == agentproto.BotTodayWork && r.Title == "Build the app"
		})
	})
	if n := p.project.turnCount(); n != before {
		t.Fatalf("its end started %d turns of the bot", n-before)
	}

	// Without the bot, its work is the user's.
	if err := p.project.agent.DeleteBot(ctx, bot.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the work to be the user's", func() bool {
		got := p.session(t, work)
		return got.BotID == "" && got.BotHost == ""
	})
}
