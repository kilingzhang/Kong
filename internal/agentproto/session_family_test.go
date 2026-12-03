package agentproto

import (
	"slices"
	"testing"

	"kong/internal/kongproto"
)

func TestResolveSessionFamilySettleIDs(t *testing.T) {
	pinnedAt := int64(1000)
	settledAt := int64(2000)
	archivedAt := int64(3000)

	sessions := []Session{
		{ID: "parent", Status: "idle"},
		{ID: "ch-spawn", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "parent"}},
		{ID: "ch-fork", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "parent"}},
		{ID: "ch-wake", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, WakeParentSessionID: "parent"}},
		{ID: "grandchild", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "ch-spawn"}},
		{ID: "sidechat", Status: "idle", Lineage: SessionLineage{Kind: LineageKindSideChatFleeting, ParentSessionID: "parent"}},
		{ID: "promoted-via-side", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "sidechat"}},
		{ID: "@host:game/remote-manual", Status: "idle"},
		{ID: "ch-detached", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "parent"}},
		{ID: "ch-reparented", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "parent"}},
		{ID: "ch-pinned", Status: "idle", PinnedAt: &pinnedAt, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "parent"}},
		{ID: "ch-pinned-grand", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "ch-pinned"}},
		{ID: "ch-settled", Status: "idle", SettledAt: &settledAt, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "parent"}},
		{ID: "ch-archived", Status: "archived", ArchivedAt: &archivedAt, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "parent"}},
		{ID: "other-parent", Status: "idle"},
		{ID: "pinned-parent", Status: "idle", PinnedAt: &pinnedAt},
		{ID: "pinned-parent-running-child", Status: "running", Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "pinned-parent"}},
		{ID: "@host:remote/r-parent", Status: "idle"},
		{ID: "local-under-remote", Status: "idle"},
		{ID: "cyc-1", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "cyc-2"}},
		{ID: "cyc-2", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "cyc-1"}},
	}

	overrides := map[string]string{
		"remote-manual":      "parent",
		"ch-detached":        kongproto.SidebarSessionGroupDetached,
		"ch-reparented":      "other-parent",
		"local-under-remote": "r-parent",
	}

	gotParent := ResolveSessionFamilySettleIDs(sessions, overrides, "parent")
	wantParent := []string{
		"parent",
		"ch-spawn",
		"ch-fork",
		"ch-wake",
		"grandchild",
		"promoted-via-side",
		"@host:game/remote-manual",
	}
	if !slices.Equal(gotParent, wantParent) {
		t.Fatalf("parent settle IDs = %v, want %v", gotParent, wantParent)
	}

	// Settling a pinned child settles its unpinned grandchild, while settling the unpinned parent excluded both.
	gotPinnedChild := ResolveSessionFamilySettleIDs(sessions, overrides, "ch-pinned")
	if !slices.Equal(gotPinnedChild, []string{"ch-pinned", "ch-pinned-grand"}) {
		t.Fatalf("pinned child settle IDs = %v, want [ch-pinned ch-pinned-grand]", gotPinnedChild)
	}

	// Settling a pinned parent includes its grouped running child.
	gotPinnedParent := ResolveSessionFamilySettleIDs(sessions, overrides, "pinned-parent")
	if !slices.Equal(gotPinnedParent, []string{"pinned-parent", "pinned-parent-running-child"}) {
		t.Fatalf("pinned parent settle IDs = %v, want [pinned-parent pinned-parent-running-child]", gotPinnedParent)
	}

	// Settling a remote parent includes a locally grouped child.
	gotRemoteParent := ResolveSessionFamilySettleIDs(sessions, overrides, "@host:remote/r-parent")
	if !slices.Equal(gotRemoteParent, []string{"@host:remote/r-parent", "local-under-remote"}) {
		t.Fatalf("remote parent settle IDs = %v, want [@host:remote/r-parent local-under-remote]", gotRemoteParent)
	}

	// Settling an individual child inside an active parent folder settles only that child.
	gotChildOnly := ResolveSessionFamilySettleIDs(sessions, overrides, "ch-spawn")
	if !slices.Equal(gotChildOnly, []string{"ch-spawn"}) {
		t.Fatalf("child-only settle IDs = %v, want [ch-spawn]", gotChildOnly)
	}

	// Reparented child settles under its new parent.
	gotOtherParent := ResolveSessionFamilySettleIDs(sessions, overrides, "other-parent")
	if !slices.Equal(gotOtherParent, []string{"other-parent", "ch-reparented"}) {
		t.Fatalf("other-parent settle IDs = %v, want [other-parent ch-reparented]", gotOtherParent)
	}

	// Already-settled or unknown sessions settle only themselves.
	if got := ResolveSessionFamilySettleIDs(sessions, overrides, "ch-settled"); !slices.Equal(got, []string{"ch-settled"}) {
		t.Fatalf("already-settled IDs = %v, want [ch-settled]", got)
	}
	if got := ResolveSessionFamilySettleIDs(sessions, overrides, "unknown"); !slices.Equal(got, []string{"unknown"}) {
		t.Fatalf("unknown IDs = %v, want [unknown]", got)
	}
	if got := ResolveSessionFamilySettleIDs(sessions, overrides, ""); got != nil {
		t.Fatalf("empty IDs = %v, want nil", got)
	}

	// Cycle safety: must terminate cleanly without hanging or duplicating IDs.
	gotCyc := ResolveSessionFamilySettleIDs(sessions, overrides, "cyc-1")
	if len(gotCyc) == 0 || !slices.Contains(gotCyc, "cyc-1") {
		t.Fatalf("unexpected cycle result: %v", gotCyc)
	}
}

func TestResolveSessionFamilyArchiveUnreadUnarchiveAndActiveChildren(t *testing.T) {
	pinnedAt := int64(1000)
	settledAt := int64(2000)
	archivedAt := int64(3000)

	sessions := []Session{
		// Active family
		{ID: "act-parent", Status: "idle", HasUnread: false},
		{ID: "act-ch1", Status: "idle", HasUnread: true, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "act-parent"}},
		{ID: "act-ch2", Status: "running", HasUnread: false, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "act-parent"}},
		{ID: "act-grand", Status: "idle", HasUnread: true, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "act-ch1"}},
		{ID: "act-manual", Status: "idle", HasUnread: true},
		{ID: "act-detached", Status: "running", HasUnread: true, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "act-parent"}},
		{ID: "act-pinned-child", Status: "idle", PinnedAt: &pinnedAt, HasUnread: true, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "act-parent"}},

		// Settled family
		{ID: "set-parent", Status: "idle", SettledAt: &settledAt, HasUnread: true},
		{ID: "set-ch1", Status: "running", SettledAt: &settledAt, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "set-parent"}},
		{ID: "set-ch2-reopened", Status: "running", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "set-parent"}},
		{ID: "set-ch1-grand", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "set-ch1"}},
		{ID: "set-detached", Status: "running", SettledAt: &settledAt, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "set-parent"}},
		{ID: "set-pinned-child", Status: "running", PinnedAt: &pinnedAt, Lineage: SessionLineage{Kind: LineageKindRoot, SpawnedBySessionID: "set-parent"}},

		// Cycle
		{ID: "c1", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "c2"}},
		{ID: "c2", Status: "idle", Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "c1"}},
	}
	overrides := map[string]string{
		"act-manual":   "act-parent",
		"act-detached": kongproto.SidebarSessionGroupDetached,
		"set-detached": kongproto.SidebarSessionGroupDetached,
	}

	// Archive IDs on active parent include active grouped children (not settled/detached/pinned-detached).
	if got := ResolveSessionFamilyArchiveIDs(sessions, overrides, "act-parent"); !slices.Equal(got, []string{"act-parent", "act-ch1", "act-ch2", "act-grand", "act-manual"}) {
		t.Fatalf("active archive IDs = %v", got)
	}
	// Archive IDs on settled parent include settled grouped children only.
	if got := ResolveSessionFamilyArchiveIDs(sessions, overrides, "set-parent"); !slices.Equal(got, []string{"set-parent", "set-ch1"}) {
		t.Fatalf("settled archive IDs = %v", got)
	}
	// Archive IDs on child stay single-session.
	if got := ResolveSessionFamilyArchiveIDs(sessions, overrides, "act-ch1"); !slices.Equal(got, []string{"act-ch1"}) {
		t.Fatalf("child archive IDs = %v", got)
	}

	// Unread IDs filter to unread members of the same shelf family.
	if got := ResolveSessionFamilyUnreadIDs(sessions, overrides, "act-parent"); !slices.Equal(got, []string{"act-ch1", "act-grand", "act-manual"}) {
		t.Fatalf("active unread IDs = %v", got)
	}
	if got := ResolveSessionFamilyUnreadIDs(sessions, overrides, "set-parent"); !slices.Equal(got, []string{"set-parent"}) {
		t.Fatalf("settled unread IDs = %v", got)
	}
	if got := ResolveSessionFamilyUnreadIDs(sessions, overrides, "act-ch1"); !slices.Equal(got, []string{"act-ch1"}) {
		t.Fatalf("child unread IDs = %v", got)
	}

	// Active visible child IDs for auto-archive span settled/unsettled boundary, exclude detached & pinned-child subtree.
	if got := ResolveSessionFamilyActiveChildIDs(sessions, overrides, "set-parent"); !slices.Equal(got, []string{"set-ch1", "set-ch2-reopened", "set-ch1-grand"}) {
		t.Fatalf("set-parent active child IDs = %v", got)
	}
	if got := ResolveSessionFamilyActiveChildIDs(sessions, overrides, "c1"); !slices.Equal(got, []string{"c2"}) {
		t.Fatalf("cycle active child IDs = %v, want [c2]", got)
	}

	// Archived family unarchive resolution (including transitive chain through archived hidden sidechat).
	archived := []Session{
		{ID: "arch-parent", Status: "archived", ArchivedAt: &archivedAt},
		{ID: "arch-side", Status: "archived", ArchivedAt: &archivedAt, Lineage: SessionLineage{Kind: LineageKindSideChatFleeting, ParentSessionID: "arch-parent"}},
		{ID: "arch-from-side", Status: "archived", ArchivedAt: &archivedAt, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "arch-side"}},
		{ID: "arch-manual", Status: "archived", ArchivedAt: &archivedAt},
		{ID: "arch-detached", Status: "archived", ArchivedAt: &archivedAt, Lineage: SessionLineage{Kind: LineageKindRoot, ForkedFromID: "arch-parent"}},
	}
	archOverrides := map[string]string{
		"arch-manual":   "arch-parent",
		"arch-detached": kongproto.SidebarSessionGroupDetached,
	}
	if got := ResolveArchivedSessionFamilyUnarchiveIDs(archived, sessions, archOverrides, "arch-parent"); !slices.Equal(got, []string{"arch-parent", "arch-from-side", "arch-manual"}) {
		t.Fatalf("archived unarchive IDs = %v", got)
	}
	if got := ResolveArchivedSessionFamilyUnarchiveIDs(archived, sessions, archOverrides, "arch-from-side"); !slices.Equal(got, []string{"arch-from-side"}) {
		t.Fatalf("archived child unarchive IDs = %v", got)
	}
}
