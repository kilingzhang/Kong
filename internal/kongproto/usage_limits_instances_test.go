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

// Kong reads one login through its agent and by itself. Both are one account,
// in whichever order they come, and the newest numbers count.
func TestJoinAccountReadings(t *testing.T) {
	const early, late = "2026-12-29T10:00:00Z", "2026-12-30T10:00:00Z"
	week := func(pct float64) []LimitWindow { return []LimitWindow{{ID: "seven_day", UsedPercent: pct}} }
	agent := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:a@example.com", Email: "a@example.com", WorkspaceID: "org", PlanType: "Claude Max", InstanceIDs: []string{"default"}, CheckedAt: early, Windows: week(15)}
	own := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "a@example.com", Email: "a@example.com", WorkspaceID: "org", CheckedAt: late, Windows: week(16)}
	failed := own
	failed.Windows, failed.UnavailableReason = nil, UnavailableReasonProbeFailed
	otherOrg := own
	otherOrg.WorkspaceID = "org-2"
	magpie := own
	magpie.SourceID = SourceMagpie
	noName := ProviderAccountLimits{Driver: ProviderClaude, CheckedAt: early, Windows: week(1)}

	for _, tc := range []struct {
		name string
		list []ProviderAccountLimits
		want []float64
	}{
		{"the newest last", []ProviderAccountLimits{agent, own}, []float64{16}},
		{"the newest first", []ProviderAccountLimits{own, agent}, []float64{16}},
		{"a failed check does not hide the numbers", []ProviderAccountLimits{agent, failed}, []float64{15}},
		{"another workspace", []ProviderAccountLimits{agent, otherOrg}, []float64{15, 16}},
		{"held by a Magpie", []ProviderAccountLimits{agent, magpie}, []float64{15, 16}},
		{"accounts without a name", []ProviderAccountLimits{noName, noName}, []float64{1, 1}},
	} {
		var pct []float64
		for _, a := range JoinAccountReadings(tc.list) {
			pct = append(pct, a.Windows[0].UsedPercent)
		}
		if !slices.Equal(pct, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, pct, tc.want)
		}
	}
	for _, list := range [][]ProviderAccountLimits{{agent, own}, {own, agent}} {
		if got := JoinAccountReadings(list)[0]; !slices.Equal(got.InstanceIDs, agent.InstanceIDs) || got.PlanType != agent.PlanType {
			t.Errorf("the login or the plan is lost: %+v", got)
		}
	}
	if len(agent.InstanceIDs) != 1 || agent.Windows[0].UsedPercent != 15 {
		t.Fatalf("the readings changed: %+v", agent)
	}
}
