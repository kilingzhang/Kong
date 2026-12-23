package main

import (
	"context"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// A phone starts with the saved index of the computer it went through last.
// When it then goes through another one, whose own count of revisions is lower,
// that computer's chats must replace the saved ones.
func TestIndexOfAnotherEntryComputerReplacesTheSavedOne(t *testing.T) {
	a := newApp()
	a.gw.LocalAgentIndex = agentproto.IndexSnapshot{
		Revision: 45349,
		Projects: []agentproto.Project{{ID: "proj-old", Name: "Old"}},
		Sessions: []agentproto.Session{{ID: "sess-old", ProjectID: "proj-old", Title: "On the old computer"}},
	}
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{InstanceID: "inst-old"})

	connect := func(instance string, index agentproto.IndexSnapshot) {
		t.Helper()
		gw := newFakeGateway("hostid:e9e9e9e9fafafafa0b0b0b0b1c1c1c1c")
		gw.bootstrap.AgentIndex = index
		boot, err := gw.Bootstrap(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		boot.ServerStatus.InstanceID = instance
		a.gwMgr().ApplyConnectedGateway(gw, boot, localServerID, "New", "direct", 0)
	}
	shown := func() []string {
		var ids []string
		for _, s := range a.chatCtrl().State.Index.Sessions {
			ids = append(ids, s.ID)
		}
		return ids
	}

	connect("inst-new", agentproto.IndexSnapshot{
		Revision: 9686,
		Projects: []agentproto.Project{{ID: "proj-new", Name: "New"}},
		Sessions: []agentproto.Session{{ID: "sess-new", ProjectID: "proj-new", Title: "On the new computer"}},
	})
	if ids := shown(); len(ids) != 1 || ids[0] != "sess-new" {
		t.Fatalf("the phone must show the chats of the computer it goes through, got %v", ids)
	}

	// The same server's older answer, overtaken by an event, still loses.
	connect("inst-new", agentproto.IndexSnapshot{Revision: 9000, Projects: []agentproto.Project{{ID: "proj-new", Name: "New"}}})
	if ids := shown(); len(ids) != 1 || a.gw.LocalAgentIndex.Revision != 9686 {
		t.Fatalf("an older index of the same server must not replace a newer one: %v rev %d", ids, a.gw.LocalAgentIndex.Revision)
	}
}

func TestSwitchingTheEntryComputerForgetsItsBotsAndTasks(t *testing.T) {
	a := newApp()
	a.bots().ApplyList("host:game-a", agentproto.BotListResult{Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "popo", Name: "PoPo"}}}})
	a.scheduledTasks().ApplyList(localServerID, agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{{ID: "t1"}}})
	if len(a.bots().All()) != 1 {
		t.Fatal("the bot must be listed before the switch")
	}
	(&gatewayHost{a: a}).ResetForGatewaySwitch()
	if n := len(a.bots().All()); n != 0 {
		t.Fatalf("%d bots of the old entry computer are left", n)
	}
	if a.scheduledTasks().StateForServer(localServerID).Loaded {
		t.Fatal("the old entry computer's tasks are left")
	}
}
