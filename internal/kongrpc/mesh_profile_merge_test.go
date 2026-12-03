package kongrpc

import (
	"fmt"
	"maps"
	"testing"

	"kong/internal/kongproto"
)

func TestNormalizeSidebarSessionGroups(t *testing.T) {
	t.Parallel()

	if got := NormalizeSidebarSessionGroups(nil); got != nil {
		t.Fatalf("expected nil for empty map, got %+v", got)
	}
	if got := NormalizeSidebarSessionGroups(map[string]string{
		"":                         "p1",
		"   ":                      "p2",
		"-":                        "p3",
		"s1":                       "",
		"s2":                       "s2",
		"@host:game/s3":            "s3",
		"@host:game/s4":            "@host:local/p1",
		"@host:game/s5":            kongproto.SidebarSessionGroupDetached,
		"@host:remote/dup":         "old-p",
		"dup":                      "new-p",
	}); !maps.Equal(got, map[string]string{
		"s4":  "p1",
		"s5":  kongproto.SidebarSessionGroupDetached,
		"dup": "new-p",
	}) {
		t.Fatalf("unexpected normalized groups: %+v", got)
	}

	large := make(map[string]string, maxSidebarSessionGroups+12)
	for i := 0; i < maxSidebarSessionGroups+12; i++ {
		large[fmt.Sprintf("sess-%04d", i)] = "root-1"
	}
	capped := NormalizeSidebarSessionGroups(large)
	if len(capped) != maxSidebarSessionGroups {
		t.Fatalf("capped len = %d, want %d", len(capped), maxSidebarSessionGroups)
	}
	if _, hasOldest := capped["sess-0000"]; hasOldest {
		t.Fatal("expected deterministic sorted cap to drop earliest keys")
	}
	if _, hasNewest := capped[fmt.Sprintf("sess-%04d", maxSidebarSessionGroups+11)]; !hasNewest {
		t.Fatal("expected deterministic sorted cap to retain latest keys")
	}
}

func TestReconcileClientMeshProfileSetMergesSidebarSessionGroups(t *testing.T) {
	t.Parallel()

	base := kongproto.DefaultMeshProfile()
	base.Revision = 1
	base.Interface.SidebarSessionGroups = map[string]string{
		"s1": "p1",
		"s2": "p1",
	}

	cur := kongproto.DefaultMeshProfile()
	cur.Revision = 2
	cur.Interface.SidebarSessionGroups = map[string]string{
		"s1": "p1",
		"s2": kongproto.SidebarSessionGroupDetached,
		"s3": "p2",
	}

	next := base
	next.Interface.SidebarSessionGroups = map[string]string{
		"s2": "p1",
		"s4": "p3",
	}

	merged := ReconcileClientMeshProfileSet(cur, &base, next)
	want := map[string]string{
		"s2": kongproto.SidebarSessionGroupDetached,
		"s3": "p2",
		"s4": "p3",
	}
	if !maps.Equal(merged.Interface.SidebarSessionGroups, want) {
		t.Fatalf("merged groups = %+v, want %+v", merged.Interface.SidebarSessionGroups, want)
	}

	// Unrelated composer updates must preserve server's SidebarSessionGroups.
	composerOnly := base
	composerOnly.Composer.LastProjectID = "proj-x"
	merged2 := ReconcileClientMeshProfileSet(cur, &base, composerOnly)
	if !maps.Equal(merged2.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroups) {
		t.Fatalf("unrelated composer edit clobbered SidebarSessionGroups: got %+v, want %+v",
			merged2.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroups)
	}
}
