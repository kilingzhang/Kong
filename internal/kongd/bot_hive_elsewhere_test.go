//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// A Bot opens a hive for the person in a project of another computer, speaks in
// it and hears of it as of one on its own (docs/specs/chat-home.md 8).
func TestABotsHiveOnAnotherComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	hands := newHiveHands()
	hands.stopAt = "one"
	p := newChatHomePair(t, ctx, hands.on)
	name, engine, mode := "Scout", agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""), agentproto.RuntimeModeWorkspaceWrite
	bot, err := p.chat.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Profile: &engine, RuntimeMode: &mode})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to be ready", func() bool { return p.chat.idle(bot.ChatSessionID) })
	use := func(tool string, args map[string]any) (map[string]any, error) {
		t.Helper()
		return p.chat.call(t, ctx, bot.ChatSessionID, tool, args)
	}
	open := func() (map[string]any, error) {
		t.Helper()
		return use(ctrlmcp.ToolRoomOpen, map[string]any{"title": "Build it", "goal": "Build it", "project_id": p.projectID, "with": []any{
			map[string]any{"agent": "codex", "name": "Ada"},
			map[string]any{"agent": "codex", "name": "Bo", "computer": p.chat.hostID},
		}})
	}

	// Being linked is not enough: the list of projects comes a moment later.
	eventually(t, "the project in the lists of the bot's computer", func() bool {
		return slices.ContainsFunc(p.chat.transports.peerHub.sessionComputers(), func(c agentsvc.SessionComputer) bool {
			return slices.ContainsFunc(c.Projects, func(proj agentproto.Project) bool { return proj.ID == p.projectID })
		})
	})
	// The computer of the project has a say in it.
	if _, err := p.project.agent.SetBotComputerAccess(agentproto.BotsNever); err != nil {
		t.Fatal(err)
	}
	if out, err := open(); err == nil || !strings.Contains(err.Error(), "does not let Bots use") {
		t.Fatalf("a closed computer: %v, %v", out, err)
	}
	if _, err := p.project.agent.SetBotComputerAccess(agentproto.BotsAsk); err != nil {
		t.Fatal(err)
	}
	if out, err := open(); err == nil {
		t.Fatalf("nobody was asked: %v", out)
	}
	card := p.chat.openCard(t, bot.ChatSessionID)
	if card.Card == nil || card.Card.Computer == nil || !strings.HasSuffix(card.Card.Computer.ID, p.project.hostID) {
		t.Fatalf("card %+v %+v, want %s", card.Card, card.Card.Computer, p.project.hostID)
	}
	if hives, _ := p.project.sched.Room.Rooms(p.projectID); len(hives) != 0 {
		t.Fatalf("hives opened without a yes: %+v", hives)
	}
	// The yes starts a turn, which does it.
	p.chat.engine.setHold(true)
	if err := p.chat.agent.RespondRequest(ctx, bot.ChatSessionID, card.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to go on", func() bool { return p.chat.agent.HasActiveTurn(bot.ChatSessionID) })
	out, err := open()
	if err != nil {
		t.Fatal(err)
	}
	p.chat.engine.setHold(false)
	p.chat.engine.endHeldTurn("completed")
	id, _ := out["room_id"].(string)
	if out["room_host"] != p.project.hostID {
		t.Fatalf("opened %v", out)
	}

	// The hive is with its project, and every member is the Bot's work.
	hive := p.project.hive(t, p.projectID)
	if hive.ID != id || hive.Bot != bot.ID || hive.BotHost != p.chat.hostID || len(hive.Members) != 2 {
		t.Fatalf("hive %+v", hive)
	}
	ada, bo := hive.Members[0], hive.Members[1]
	t.Cleanup(func() {
		if t.Failed() {
			d, _ := p.project.sched.Room.Delta(id, 0, 0)
			for _, rec := range d.Records {
				raw, _ := json.Marshal(rec)
				t.Logf("record %s", raw)
			}
			t.Logf("Ada was given:\n%s\nBo was given:\n%s\nthe bot was given:\n%s", hands.told(ada.SessionID), hands.told(bo.SessionID), p.chat.said())
		}
	})
	if got, _, ok := p.project.agent.FindSession(ada.SessionID); !ok || got.BotID != bot.ID || got.BotHost != p.chat.hostID || got.ProjectHost != "" {
		t.Fatalf("Ada's chat: %v %+v", ok, got)
	}
	if got := p.session(t, bo.SessionID); got.BotID != bot.ID || got.BotHost != "" || got.ProjectHost != p.project.hostID {
		t.Fatalf("Bo's chat: %+v", got)
	}
	if hives, _ := p.chat.sched.Room.Rooms(""); len(hives) != 0 {
		t.Fatalf("the Bot's computer keeps %+v", hives)
	}

	// The Bot knows how it goes without looking.
	select {
	case <-hands.stopped:
	case <-ctx.Done():
		t.Fatal("nobody took the first task")
	}
	talk := func(prompt string) string {
		t.Helper()
		eventually(t, "the bot to be free", func() bool { return p.chat.idle(bot.ChatSessionID) })
		callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": bot.ChatSessionID, "prompt": prompt, "skip_translation": true}, nil)
		eventually(t, "the bot to answer", func() bool { return p.chat.idle(bot.ChatSessionID) })
		return p.chat.said()
	}
	line := `- room "Build it" (` + id + `): at work, `
	if said := talk("how is it going?"); !strings.Contains(said, line) {
		t.Fatalf("the bot was not told of its hive:\n%s", said)
	}

	// Its computer may restart meanwhile.
	p.restart(t, ctx, &p.chat)
	eventually(t, "the bot to be back", func() bool { return p.chat.idle(bot.ChatSessionID) })
	close(hands.goOn)
	heard := func(what string) {
		t.Helper()
		waitForCondition(t, 60*time.Second, "the bot to hear "+what, func() bool { return p.chat.wasTold(what) })
	}
	heard("The room finished. Conclusion: It is all there.")
	eventually(t, "the bot to be free", func() bool { return p.chat.idle(bot.ChatSessionID) })
	if said := talk("and now?"); strings.Contains(said, line) {
		t.Fatalf("a finished hive is still at work:\n%s", said)
	}

	// It speaks in the hive for the person, and hears the answer.
	if out, err := use(ctrlmcp.ToolRoomSay, map[string]any{"room": id, "to": "Bo", "text": "answer forty-two"}); err != nil {
		t.Fatalf("room_say = %v, %v", out, err)
	}
	heard("Bo to the person: forty-two")

	// Files go both ways.
	dir := t.TempDir()
	notes, drawing := filepath.Join(dir, "notes.md"), filepath.Join(dir, "drawing.svg")
	for file, text := range map[string]string{notes: "buy milk", drawing: "<svg/>"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// holds reports a copy on hs of the file that text names.
	holds := func(hs *homeServer, text, file string) bool {
		m := regexp.MustCompile(`\[file ` + regexp.QuoteMeta(filepath.Base(file)) + `: ([^\]]+)\]`).FindStringSubmatch(text)
		if m == nil {
			return false
		}
		want, _ := os.ReadFile(file)
		got, err := os.ReadFile(m[1])
		return err == nil && string(got) == string(want) && strings.HasPrefix(m[1], hs.dir)
	}
	if _, err := use(ctrlmcp.ToolRoomSay, map[string]any{"room": id, "to": "Ada", "text": "answer seen", "files": []string{notes}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ada to have the notes", func() bool { return holds(p.project, hands.told(ada.SessionID), notes) })
	if _, err := use(ctrlmcp.ToolRoomSay, map[string]any{"room": id, "to": "Ada", "text": "share " + drawing}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to see the drawing", func() bool {
		out, err := use(ctrlmcp.ToolRoomRead, map[string]any{"room": id})
		if err != nil {
			t.Fatal(err)
		}
		text, _ := out["room"].(string)
		return out["files"] == nil && holds(p.chat, text, drawing)
	})

	// The person ends it.
	callInto(t, ctx, p.project.rpc, "agent.room.end", map[string]any{"room_id": id}, nil)
	heard("The person ended the room.")
	hands.mu.Lock()
	defer hands.mu.Unlock()
	if len(hands.failed) > 0 {
		t.Fatalf("the agents ran into:\n%s", strings.Join(hands.failed, "\n"))
	}
}
