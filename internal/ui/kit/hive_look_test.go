package kit

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
)

func TestHiveMembersLookApartAndKeepTheirLooks(t *testing.T) {
	id := agentproto.NewRoomID(1000, 7)
	names := agentproto.RoomMemberNames(id)[:10]
	looks := HiveLooks(id, names)
	for i, look := range looks {
		if slices.Contains(looks[:i], look) {
			t.Errorf("%s looks like somebody before", names[i])
		}
	}
	// Somebody goes before the hive starts: the others stay who they are.
	left := HiveLooks(id, []string{names[0], names[2]})
	if left[0] != looks[0] || left[1] != looks[2] {
		t.Errorf("without %s, the others look like %v, want %v and %v", names[1], left, looks[0], looks[2])
	}
	// Names of the person's own still get looks of their own.
	if own := HiveLooks(id, []string{names[0], "Reviewer", names[0]}); own[0] == own[1] || own[0] == own[2] || own[1] == own[2] {
		t.Errorf("members with names of their own look alike: %v", own)
	}
}
