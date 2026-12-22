package sidebar

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A group is the chat it grew out of: that chat's row stands for it, its
// other members show nowhere else, their replies do not ask for the person,
// the group's own question does (docs/specs/hive.md 7.3).
func TestGroupMembersStayInsideTheirChatAndQuiet(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ms := now.Add(-10 * time.Minute).UnixMilli()
	member := func(id, status string, unread bool) agentproto.Session {
		return agentproto.Session{ID: id, Title: id, Status: status, HasUnread: unread, CreatedAt: ms, UpdatedAt: ms,
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember}}
	}
	host := &testHost{
		sessions: []agentproto.Session{
			{ID: "home", Title: "Ledger CLI", Status: "idle", CreatedAt: ms, UpdatedAt: ms},
			member("jade", "idle", true), member("lyra", "running", false), member("orin", "idle", true),
			{ID: "solo", Title: "Solo", Status: "idle", HasUnread: true, CreatedAt: ms, UpdatedAt: ms},
		},
		rooms: []RoomRow{{Key: "room-1", Home: "home", Title: "Ledger CLI", Busy: true, Status: "Lyra working",
			Agents: []string{"codex", "codex", "codex", "codex"}, MemberSessions: []string{"home", "jade", "lyra", "orin"}}},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
	working, pinned, recents, scheduled, _, _, _ := ctrl.FamilyBuckets(now)
	var room SessionFamily
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			if fam.Parent.ID == "home" {
				room = fam
			}
		}
	}
	if len(room.Children) != 3 {
		t.Fatalf("group family = %+v, want its three other members inside it", room)
	}
	for _, child := range room.Children {
		if child.HasUnread {
			t.Errorf("member %s asks to be read; its result is the room's", child.ID)
		}
	}
	if host.sessions[1].HasUnread != true {
		t.Error("quieting a member changed the shared index")
	}
	if !ctrl.showsAlone(room) {
		t.Error("the group draws its members as rows under its chat")
	}
	if _, ok := ctrl.familyAttentionRank(room); ok {
		t.Error("members' unread replies put the room in Attention")
	}
	counts := ctrl.computeDesktopTriageCounts(working, pinned, recents, scheduled)
	if counts.AttentionCount != 1 || counts.RunningCount != 1 {
		t.Errorf("attention %d, running %d; want the solo chat and the busy room once", counts.AttentionCount, counts.RunningCount)
	}
	running := ctrl.desktopRunningFamilies(working, pinned, recents, scheduled)
	if len(running) != 1 || running[0].Parent.ID != "home" || len(running[0].Children) != 3 {
		t.Errorf("running = %+v, want the room as one row with its members", running)
	}
	unread := ctrl.filterFamiliesBySession(func(s agentproto.Session) bool { return s.HasUnread }, working, pinned, recents, scheduled)
	for _, fam := range unread {
		if fam.Parent.ID == "jade" || fam.Parent.ID == "orin" {
			t.Errorf("member %s shows beside its group", fam.Parent.ID)
		}
	}

	// A question waiting on the person brings the room into Attention.
	host.rooms[0].Waiting = 1
	ctrl = New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
	working, pinned, recents, scheduled, _, _, _ = ctrl.FamilyBuckets(now)
	if counts := ctrl.computeDesktopTriageCounts(working, pinned, recents, scheduled); counts.AttentionCount != 2 || !counts.AttentionHasPending {
		t.Errorf("attention %d (pending %v), want the room's question counted", counts.AttentionCount, counts.AttentionHasPending)
	}
}
