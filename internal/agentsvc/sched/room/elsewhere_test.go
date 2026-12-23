//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// Tests for a room whose members' chats are on other computers. What the two
// computers do together is tested in internal/kongd (hive_elsewhere_test.go).

// fakeLink stands for the other computers. The chats there are the test's.
type fakeLink struct {
	news []agentproto.RoomNews
	bots map[string][]agentproto.RoomOfBot
}

func (l *fakeLink) Self() string { return "here" }
func (l *fakeLink) Chat(id string) (agentproto.Session, string, bool) {
	return agentproto.Session{ID: id, ProjectID: "p", ProjectHost: "here"}, "win", id == "s2"
}
func (l *fakeLink) Folder(string) string { return "" }
func (l *fakeLink) ProjectHost(id string) string {
	if id == "p-win" {
		return "win"
	}
	return ""
}
func (l *fakeLink) BotRooms(bot string) []agentproto.RoomOfBot { return l.bots[bot] }
func (l *fakeLink) KeepBotRoom(string, agentproto.RoomOfBot)   {}
func (l *fakeLink) Name(string) string                         { return "Magic" }
func (l *fakeLink) News(_ string, n agentproto.RoomNews)       { l.news = append(l.news, n) }
func (l *fakeLink) Report(string, agentproto.RoomReport)       {}
func (l *fakeLink) Turn(context.Context, string, agentproto.Session) (*agentproto.RoomTurn, error) {
	return nil, nil
}
func (l *fakeLink) State(context.Context, string, agentproto.Session) (agentproto.RoomChatState, error) {
	return agentproto.RoomChatState{}, nil
}
func (l *fakeLink) Tool(context.Context, string, agentproto.Session, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

// A member whose turn is lost goes on with its task once. When that is lost
// too, somebody else can have the task.
func TestAMemberCutOffTwiceGivesItsTaskBack(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost(t, "s1")
	link := &fakeLink{}
	m := moduleWith(t, h, Options{Link: link, Computers: &fakeComputers{reach: map[string]bool{"win": true}}})
	room, err := m.Open(ctx, OpenOptions{ProjectID: "p", Title: "Fix uploads", Goal: "Stop timeouts", Members: []MemberSpec{
		{SessionID: "s1", Agent: "codex"}, {SessionID: "s2", Agent: "codex", Computer: "win", ComputerName: "Magic"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustNext(t, h, "s1")
	turn(t, h, m, "s1", func(string) {
		if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Windows side", Changes: []string{"win"}}}); err != nil {
			t.Fatal(err)
		}
	}, "completed", "")
	// starts begins the turn that the last news to s2 woke it for.
	starts := func() string {
		t.Helper()
		if len(link.news) == 0 || link.news[len(link.news)-1].Wake == "" {
			t.Fatalf("it was not woken: %+v", link.news)
		}
		wake := link.news[len(link.news)-1].Wake
		link.news = nil
		if turn, err := m.MemberTurn("win", "s2"); err != nil || turn == nil {
			t.Fatalf("turn %+v, %v", turn, err)
		}
		return wake
	}
	starts()
	mustChange(t, m, room.ID, "m2", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})

	lost := agentproto.RoomReport{SessionID: "s2", RoomID: room.ID, Lost: true}
	if err := m.TakeReport(ctx, "mac", lost); err != nil || len(link.news) != 0 {
		t.Fatalf("another computer speaks for it: %+v, %v", link.news, err)
	}
	if err := m.TakeReport(ctx, "win", lost); err != nil {
		t.Fatal(err)
	}
	if wake := starts(); !strings.Contains(wake, "Go on from where you were") {
		t.Fatalf("it is not told that it was cut off:\n%s", wake)
	}
	if t1 := taskNow(t, m, room.ID, "t1"); t1.Holder != "m2" {
		t.Fatalf("cut off once, it has lost its task: %+v", t1)
	}
	if err := m.TakeReport(ctx, "win", lost); err != nil {
		t.Fatal(err)
	}
	if t1 := taskNow(t, m, room.ID, "t1"); t1.State != agentproto.RoomTaskOpen || t1.Holder != "" {
		t.Fatalf("cut off again, it still holds its task: %+v", t1)
	}
}

// Without a name a bot means its one room at work, wherever it is.
func TestABotsRoomIsFoundWhereItIs(t *testing.T) {
	link := &fakeLink{bots: map[string][]agentproto.RoomOfBot{
		"one":  {{ID: "r1", Computer: "win", AtWork: true}, {ID: "r2", Computer: "mac"}},
		"two":  {{ID: "r1", Computer: "win", AtWork: true}, {ID: "r2", Computer: "mac", AtWork: true}},
		"none": nil,
	}}
	m := moduleWith(t, newFakeHost(t, "s1"), Options{Link: link})
	for _, c := range []struct{ bot, tool, args, want string }{
		{"one", ToolSay, `{"text":"hi"}`, "win"},
		{"one", ToolSay, `{"text":"hi","room":"r2"}`, "mac"},
		{"one", ToolRead, `{"room":"r9"}`, ""},
		{"two", ToolSay, `{"text":"hi"}`, ""},
		{"none", ToolSay, `{"text":"hi"}`, ""},
		{"none", ToolOpen, `{"project_id":"p-win"}`, "win"},
		{"one", ToolOpen, `{"project_id":"p"}`, ""},
	} {
		if got := m.botToolElsewhere(c.bot, c.tool, json.RawMessage(c.args)); got != c.want {
			t.Errorf("%s of %s with %s runs on %q, want %q", c.tool, c.bot, c.args, got, c.want)
		}
	}
	if _, err := m.botRoom(aBot{id: "two"}, ""); err == nil {
		t.Error("a bot with two rooms did not have to name one")
	}
}

// cutCopies loses the caller of a merge while it goes on.
type cutCopies struct {
	*gitCopies
	cut func()
}

func (c cutCopies) Finish(ctx context.Context, sessionID, roomBranch, message string) (Merge, error) {
	c.cut()
	if err := ctx.Err(); err != nil {
		return Merge{}, err
	}
	return c.gitCopies.Finish(ctx, sessionID, roomBranch, message)
}

// A finished task merges though its member, or the member's computer, went away
// as it said so.
func TestFinishedWorkMergesWithoutItsMember(t *testing.T) {
	h := newFakeHost(t, "s1", "s2")
	ctx, cut := context.WithCancel(context.Background())
	m := moduleWith(t, h, Options{Copies: cutCopies{newGitCopies(t, h), cut}})
	room := openTestRoom(t, h, m, "s1", "s2")
	if _, err := m.AddTasks(ctx, room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Top", Changes: []string{"a.txt"}}, {Title: "Bottom", Changes: []string{"b.txt"}, Needs: []string{"t1"}}}); err != nil {
		t.Fatal(err)
	}
	mustChange(t, m, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake})
	writeT(t, h.session("s1").WorktreePath, "a.txt", "from Jade\n")
	drain(h)
	if _, _, err := m.changeTask(ctx, room.ID, "m1", agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Top is in"}); err != nil {
		t.Fatal(err)
	}
	if t1 := taskNow(t, m, room.ID, "t1"); !t1.Merged {
		t.Fatalf("t1 = %+v", t1)
	}
	if r := roomNow(t, m, room.ID); r.State != agentproto.RoomStateWorking {
		t.Fatalf("the room is %s: %s", r.State, r.PausedWhy)
	}
}
