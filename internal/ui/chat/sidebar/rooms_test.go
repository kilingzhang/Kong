package sidebar

import (
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A hive is the chat it grew out of: that chat's row stands for it, its other
// members show nowhere else, their replies do not ask for the person, the
// hive's own question does (docs/specs/hive.md 7.3).
func TestGroupMembersStayInsideTheirChatAndQuiet(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ms := now.Add(-10 * time.Minute).UnixMilli()
	member := func(id, status string, unread bool) agentproto.Session {
		return agentproto.Session{ID: id, Title: id, Status: status, HasUnread: unread, CreatedAt: ms, UpdatedAt: ms,
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: "home"}}
	}
	host := &testHost{
		sessions: []agentproto.Session{
			{ID: "home", Title: "Ledger CLI", Status: "idle", CreatedAt: ms, UpdatedAt: ms},
			member("jade", "idle", true), member("lyra", "running", false), member("orin", "idle", true),
			{ID: "solo", Title: "Solo", Status: "idle", HasUnread: true, CreatedAt: ms, UpdatedAt: ms},
		},
		rooms: []RoomRow{{Key: "room-1", Home: "home", Title: "Ledger CLI", Busy: true, Status: "Lyra working"}},
	}
	build := func() (*Controller, [4][]SessionFamily) {
		ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
		working, pinned, recents, scheduled, _, _, _ := ctrl.FamilyBuckets(now)
		return ctrl, [4][]SessionFamily{working, pinned, recents, scheduled}
	}
	ctrl, shelves := build()
	var shown []string
	for _, shelf := range shelves {
		for _, fam := range shelf {
			shown = append(shown, fam.Parent.ID)
			if len(fam.Children) > 0 {
				t.Errorf("%s has %d chats under it, want none", fam.Parent.ID, len(fam.Children))
			}
		}
	}
	slices.Sort(shown)
	if !slices.Equal(shown, []string{"home", "solo"}) {
		t.Fatalf("rows = %v, want the hive's chat and the other one", shown)
	}
	counts := ctrl.computeDesktopTriageCounts(shelves[0], shelves[1], shelves[2], shelves[3])
	if counts.AttentionCount != 1 || counts.RunningCount != 1 {
		t.Errorf("attention %d, running %d; want the solo chat and the busy hive once", counts.AttentionCount, counts.RunningCount)
	}
	running := ctrl.desktopRunningFamilies(shelves[0], shelves[1], shelves[2], shelves[3])
	if len(running) != 1 || running[0].Parent.ID != "home" {
		t.Errorf("running = %+v, want the hive as one row", running)
	}

	// A question waiting on the person brings the hive into Attention.
	host.rooms[0].Waiting = 1
	ctrl, shelves = build()
	if counts := ctrl.computeDesktopTriageCounts(shelves[0], shelves[1], shelves[2], shelves[3]); counts.AttentionCount != 2 || !counts.AttentionHasPending {
		t.Errorf("attention %d (pending %v), want the hive's question counted", counts.AttentionCount, counts.AttentionHasPending)
	}
}
