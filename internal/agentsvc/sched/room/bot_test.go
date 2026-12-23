//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

type botTold struct {
	bot, room, text string
	end             bool
}

// botRoom opens a room from a bot's chat, with two members Kong starts.
func botRoom(t *testing.T) (*Module, *fakeHost, string, *[]botTold) {
	t.Helper()
	h := newFakeHost(t, "chat", "work")
	h.sessions["chat"].BotID = "bot-1"
	h.sessions["chat"].Lineage.Kind = agentproto.LineageKindBot
	h.sessions["work"].BotID = "bot-1"
	m, st := withStarter(t, h)
	var told []botTold
	m.tellBot = func(_ string, n agentproto.RoomBotNews) {
		told = append(told, botTold{n.BotID, n.RoomID, n.Text, n.End})
	}

	if _, err := m.HandleTool(context.Background(), "chat", ToolOpen, json.RawMessage(`{"title":"Fix uploads","goal":"Stop the upload timeouts","with":[{}]}`)); err == nil || !strings.Contains(err.Error(), "project_id") {
		t.Fatalf("a bot opened a room without naming the project: %v", err)
	}
	out := call(t, m, "chat", ToolOpen, `{"title":"Fix uploads","goal":"Stop the upload timeouts","project_id":"p9","with":[{"name":"Ada"},{"agent":"claude","name":"Bo"}]}`)
	roomID := fmt.Sprint(out["room_id"])
	if roomID == "" || !strings.Contains(fmt.Sprint(out["result"]), "card in your chat") {
		t.Fatalf("room_open told the bot %v", out)
	}
	if len(st.calls) != 2 {
		t.Fatalf("started %+v", st.calls)
	}
	return m, h, roomID, &told
}

func TestBotOpensARoomAsItsWork(t *testing.T) {
	m, h, roomID, _ := botRoom(t)
	room, ok := m.Room(roomID)
	if !ok || room.Bot != "bot-1" || room.ProjectID != "p9" || room.Opener != "m1" || len(room.Members) != 2 {
		t.Fatalf("room %+v", room)
	}
	if _, _, inRoom := m.RoomOf("chat"); inRoom {
		t.Fatal("the bot's chat became a member; it must stay free for the user")
	}
	for _, mem := range room.Members {
		if s := h.session(mem.SessionID); s.BotID != "bot-1" || s.ProjectID != "p9" {
			t.Fatalf("member %s is not the bot's work in p9: %+v", mem.Name, s)
		}
	}
	// The bot's work is no bot itself: it opens no room of its own.
	if _, err := m.HandleTool(context.Background(), "work", ToolOpen, json.RawMessage(`{"title":"x","goal":"y","project_id":"p9","with":[{}]}`)); err == nil {
		t.Fatal("a bot's work session opened a room")
	}
	if lines := m.BotRoomLines("bot-1"); len(lines) != 1 || !strings.Contains(lines[0], "Fix uploads") || !strings.Contains(lines[0], "0 of 0 tasks") {
		t.Fatalf("the bot block lists %q", lines)
	}
	if lines := m.BotRoomLines("bot-2"); len(lines) != 0 {
		t.Fatalf("another bot sees %q", lines)
	}
}

func TestBotSpeaksForThePersonAndHearsWhatIsForThem(t *testing.T) {
	m, _, roomID, told := botRoom(t)
	ctx := context.Background()
	if len(*told) != 0 {
		t.Fatalf("the bot heard of the opening: %+v", *told)
	}
	ids, err := m.AddTasks(ctx, roomID, "m1", []agentproto.RoomTaskAdd{{Title: "Find the cause", Changes: []string{"upload"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ChangeTask(ctx, roomID, "m1", agentproto.RoomTaskChange{Task: ids[0], Action: agentproto.RoomTaskTake}); err != nil {
		t.Fatal(err)
	}
	if err := m.ChangeTask(ctx, roomID, "m1", agentproto.RoomTaskChange{Task: ids[0], Action: agentproto.RoomTaskAsk, Question: "Which server?", Options: []string{"staging", "live"}}); err != nil {
		t.Fatal(err)
	}
	if len(*told) != 1 || (*told)[0].bot != "bot-1" || (*told)[0].end || !strings.Contains((*told)[0].text, "Ada asks the person about "+ids[0]) || !strings.Contains((*told)[0].text, "staging / live") {
		t.Fatalf("the bot heard %+v", *told)
	}

	// Where the room stands, for the bot that names it.
	read := call(t, m, "chat", ToolRead, fmt.Sprintf(`{"room":%q}`, roomID))
	if s := fmt.Sprint(read["room"]); !strings.Contains(s, "Ada asks the person: Which server?") || !strings.Contains(s, "Members: Ada (codex), Bo (claude)") {
		t.Fatalf("room_read showed the bot %s", s)
	}
	// Its word about the question answers it for the person.
	call(t, m, "chat", ToolSay, fmt.Sprintf(`{"room":%q,"task":%q,"text":"staging"}`, roomID, ids[0]))
	room, _ := m.Room(roomID)
	if tk, _ := room.Tasks[0], 0; tk.State != agentproto.RoomTaskDoing || tk.Answer != "staging" {
		t.Fatalf("after the bot's answer the task is %+v", tk)
	}
	// A plain word goes to the room as the person's, and a member's reply to
	// the person reaches the bot.
	call(t, m, "chat", ToolSay, `{"text":"Bo, check the proxy too","to":"Bo"}`)
	if err := m.Say(ctx, roomID, "m2", agentproto.RoomSay{Text: "The proxy is fine.", To: agentproto.RoomAuthorPerson}); err != nil {
		t.Fatal(err)
	}
	if last := (*told)[len(*told)-1]; !strings.Contains(last.text, "Bo to the person: The proxy is fine.") {
		t.Fatalf("the bot heard %+v", last)
	}
	before := len(*told)
	if err := m.Say(ctx, roomID, "m2", agentproto.RoomSay{Text: "@Ada over to you"}); err != nil {
		t.Fatal(err)
	}
	if len(*told) != before {
		t.Fatalf("talk between members reached the bot: %+v", (*told)[before:])
	}
	if err := m.End(ctx, roomID); err != nil {
		t.Fatal(err)
	}
	if last := (*told)[len(*told)-1]; !last.end || !strings.Contains(last.text, "The person ended the room.") {
		t.Fatalf("the end reached the bot as %+v", last)
	}
	if lines := m.BotRoomLines("bot-1"); len(lines) != 0 {
		t.Fatalf("an ended room still shows in the bot block: %q", lines)
	}
}

func TestBotReachesOnlyItsOwnRooms(t *testing.T) {
	m, h, roomID, _ := botRoom(t)
	h.sessions["other"] = &agentproto.Session{ID: "other", Status: "idle", BotID: "bot-2", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	for _, c := range []struct{ who, tool, args string }{
		{"other", ToolSay, fmt.Sprintf(`{"room":%q,"text":"hi"}`, roomID)},
		{"other", ToolRead, fmt.Sprintf(`{"room":%q}`, roomID)},
		{"other", ToolSay, `{"text":"hi"}`},
		{"chat", ToolTask, `{"action":"take"}`},
		{"chat", ToolInvite, `{"with":[{}]}`},
	} {
		if _, err := m.HandleTool(context.Background(), c.who, c.tool, json.RawMessage(c.args)); err == nil {
			t.Errorf("%s may %s %s", c.who, c.tool, c.args)
		}
	}
	// A member names no room: it speaks in its own.
	room, _ := m.Room(roomID)
	if _, err := m.HandleTool(context.Background(), room.Members[0].SessionID, ToolSay, json.RawMessage(fmt.Sprintf(`{"room":%q,"text":"hi"}`, roomID))); err == nil {
		t.Error("a member named a room")
	}
	// With one room at work, the bot need not name it.
	call(t, m, "chat", ToolRead, `{}`)
}
