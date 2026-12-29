package kongproto

import (
	"slices"
	"testing"
)

// A login that signs in to another account leaves the one it used before, also
// when the reading that says so is older than the one at hand.
func TestUpsertProviderAccountLimitMovesLogins(t *testing.T) {
	acct := func(email, at string, ids ...string) ProviderAccountLimits {
		return ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:" + email, Email: email, CheckedAt: at, InstanceIDs: ids, Windows: []LimitWindow{{ID: "five_hour"}}}
	}
	const early, late = "2026-12-29T10:00:00Z", "2026-12-29T11:00:00Z"
	list, _ := UpsertProviderAccountLimit(nil, acct("a@example.com", early, "default", "work"))
	list, _ = UpsertProviderAccountLimit(list, acct("b@example.com", late))
	before := list
	list, updated := UpsertProviderAccountLimit(list, acct("b@example.com", early, "work"))
	if !updated || len(list) != 2 || !slices.Equal(list[0].InstanceIDs, []string{"default"}) || !slices.Equal(list[1].InstanceIDs, []string{"work"}) {
		t.Fatalf("updated=%v accounts=%+v", updated, list)
	}
	if list[1].CheckedAt != late {
		t.Fatalf("the older reading replaced the newer one: %+v", list[1])
	}
	if len(before[0].InstanceIDs) != 2 {
		t.Fatalf("the earlier list changed: %+v", before)
	}
}
