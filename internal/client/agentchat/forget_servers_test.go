package agentchat

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
)

// A phone reaches the computer "game" as "game-a" through one computer and as
// "game-b" through another one.
func TestBotsAreNotListedTwiceThroughAnotherEntryComputer(t *testing.T) {
	list := agentproto.BotListResult{Bots: []agentproto.BotView{testBot("popo", 1, nil)}}
	h := &botsTestHost{t: t, hosts: []string{"game-a"}, lists: map[string]agentproto.BotListResult{"game-a": list, "game-b": list}}
	c := NewBotsController(h)
	if all := c.All(); len(all) != 1 || all[0].Offline {
		t.Fatalf("want the bot once and online, got %+v", all)
	}
	h.hosts = nil
	if all := c.All(); len(all) != 1 || !all[0].Offline {
		t.Fatalf("a computer that is only away keeps its bots, got %+v", all)
	}
	c.ForgetServers()
	h.hosts = []string{"game-b"}
	if all := c.All(); len(all) != 1 || all[0].ServerID != "game-b" || all[0].Offline {
		t.Fatalf("want the bot once, under its new name, got %+v", all)
	}
}

func TestRoomsAreNotListedTwiceThroughAnotherEntryComputer(t *testing.T) {
	list := []agentproto.Room{{ID: "r1"}}
	h := &roomsTestHost{hosts: []string{"game-a"}, rooms: map[string][]agentproto.Room{"game-a": list, "game-b": list}}
	c := NewRoomsController(h)
	c.Rev()
	c.ForgetServers()
	h.hosts = []string{"game-b"}
	c.Rev()
	if rooms := c.Rooms(); len(rooms) != 1 || rooms[0].ServerID != "game-b" {
		t.Fatalf("want the room once, under its new name, got %d", len(rooms))
	}
}

func TestTasksOfTheOldEntryComputerAreForgotten(t *testing.T) {
	c := NewScheduledTasksController(nil)
	c.ApplyList(localServerID, agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{{ID: "t1"}}})
	c.ForgetServers()
	if st := c.StateForServer(localServerID); st.Loaded || slices.ContainsFunc(st.Tasks, func(agentproto.ScheduledTask) bool { return true }) {
		t.Fatalf("the next entry computer's tasks must load, got %+v", st)
	}
}
