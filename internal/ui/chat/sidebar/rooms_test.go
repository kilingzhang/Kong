package sidebar

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A room speaks for its members: their replies and finished turns do not ask
// for the person, the room's own question does, and the filtered lists keep
// the members folded under the room (docs/specs/hive.md 7.3).
func TestRoomMembersStayUnderTheRoomAndQuiet(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ms := now.Add(-10 * time.Minute).UnixMilli()
	member := func(id, status string, unread bool) agentproto.Session {
		return agentproto.Session{ID: id, Title: id, Status: status, HasUnread: unread, CreatedAt: ms, UpdatedAt: ms,
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember}}
	}
	host := &testHost{
		sessions: []agentproto.Session{
			member("jade", "idle", true), member("lyra", "running", false), member("orin", "idle", true),
			{ID: "solo", Title: "Solo", Status: "idle", HasUnread: true, CreatedAt: ms, UpdatedAt: ms},
		},
		rooms: []RoomRow{{Key: "room-1", Title: "Ledger CLI", Busy: true, OpenedAtMs: ms, ChangedMs: ms,
			Agents: []string{"codex", "codex", "codex"}, MemberSessions: []string{"jade", "lyra", "orin"}}},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
	working, pinned, recents, scheduled, _, _, _ := ctrl.FamilyBuckets(now)
	var room SessionFamily
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			if fam.Parent.ID == "room-1" {
				room = fam
			}
		}
	}
	if len(room.Children) != 3 {
		t.Fatalf("room family = %+v, want its three members under it", room)
	}
	for _, child := range room.Children {
		if child.HasUnread {
			t.Errorf("member %s asks to be read; its result is the room's", child.ID)
		}
	}
	if host.sessions[0].HasUnread != true {
		t.Error("quieting a member changed the shared index")
	}
	if ctrl.isFamilyExpanded(room, "") {
		t.Error("a room's member chats open by themselves")
	}
	if ctrl.isFamilyExpanded(room, "lyra") != true {
		t.Error("the room does not open to show the member chat on screen")
	}
	if _, ok := ctrl.familyAttentionRank(room); ok {
		t.Error("members' unread replies put the room in Attention")
	}
	counts := ctrl.computeDesktopTriageCounts(working, pinned, recents, scheduled)
	if counts.AttentionCount != 1 || counts.RunningCount != 1 {
		t.Errorf("attention %d, running %d; want the solo chat and the busy room once", counts.AttentionCount, counts.RunningCount)
	}
	running := ctrl.desktopRunningFamilies(working, pinned, recents, scheduled)
	if len(running) != 1 || running[0].Parent.ID != "room-1" || len(running[0].Children) != 3 {
		t.Errorf("running = %+v, want the room as one row with its members", running)
	}
	unread := ctrl.filterFamiliesBySession(func(s agentproto.Session) bool { return s.HasUnread }, working, pinned, recents, scheduled)
	for _, fam := range unread {
		if fam.Parent.ID == "jade" || fam.Parent.ID == "orin" {
			t.Errorf("member %s shows beside its room", fam.Parent.ID)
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
