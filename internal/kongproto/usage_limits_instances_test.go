package kongproto

import (
	"maps"
	"slices"
	"testing"
	"time"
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

// An agent names one window at a time while it works. Only that window is new:
// the rest of its reading may be a day old, and must not hide newer numbers.
func TestOneWindowReadLater(t *testing.T) {
	const yesterday, noon, later = "2026-12-29T10:00:00Z", "2026-12-30T12:00:00Z", "2026-12-30T12:05:00Z"
	agent := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:a@example.com", Email: "a@example.com", InstanceIDs: []string{"default"}, CheckedAt: yesterday, Windows: []LimitWindow{
		{ID: "five_hour", UsedPercent: 40, CheckedAt: later},
		{ID: "seven_day", UsedPercent: 15},
		{ID: "monthly_spend", UsedPercent: 3},
	}}
	own := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "a@example.com", Email: "a@example.com", CheckedAt: noon, Windows: []LimitWindow{
		{ID: "five_hour", UsedPercent: 20},
		{ID: "seven_day", UsedPercent: 60},
	}}
	numbers := func(a ProviderAccountLimits) map[string]float64 {
		out := map[string]float64{}
		for _, w := range a.Windows {
			out[w.ID] = w.UsedPercent
		}
		return out
	}
	want := map[string]float64{"five_hour": 40, "seven_day": 60}
	check := func(name string, got ProviderAccountLimits) {
		t.Helper()
		if !maps.Equal(numbers(got), want) {
			t.Errorf("%s: %v, want %v", name, numbers(got), want)
		}
	}
	check("joined", JoinAccountReadings([]ProviderAccountLimits{agent, own})[0])
	check("joined the other way", JoinAccountReadings([]ProviderAccountLimits{own, agent})[0])

	list, updated := UpsertProviderAccountLimit([]ProviderAccountLimits{own}, agent)
	if !updated {
		t.Error("the newer window did not count as news")
	}
	check("a live update", list[0])
	check("what a screen is told", AccountReading(list, agent))
	if _, again := UpsertProviderAccountLimit(list, agent); again {
		t.Error("the same window counted as news twice")
	}
	list, _ = UpsertProviderAccountLimit([]ProviderAccountLimits{agent}, own)
	check("a full reading after it", list[0])

	pools := CollectLimitPools([]HostLimitAccount{{ServerID: "one", ServerLabel: "One", Account: agent}, {ServerID: "two", ServerLabel: "Two", Account: own}}, time.Date(2026, 12, 30, 12, 6, 0, 0, time.UTC))
	got := map[string]float64{}
	for _, w := range pools[0].Windows {
		got[w.ID] = w.Segments[0].UsedPercent
	}
	if len(pools) != 1 || !maps.Equal(got, want) {
		t.Errorf("two computers: %v, want %v", got, want)
	}

	own.CheckedAt = "2026-12-30T13:00:00Z"
	want["five_hour"] = 20
	check("a full reading made later", JoinAccountReadings([]ProviderAccountLimits{agent, own})[0])
	if agent.Windows[0].UsedPercent != 40 || own.Windows[0].UsedPercent != 20 {
		t.Fatalf("the readings changed: %+v %+v", agent, own)
	}
}

// The other way round: a limit that a reading carries over from before does not
// hide a newer one of another computer.
func TestOneWindowKeptFromBefore(t *testing.T) {
	acct := func(at string, monthly LimitWindow, session float64) ProviderAccountLimits {
		return ProviderAccountLimits{Driver: ProviderCodex, AccountKey: "a@example.com", Email: "a@example.com", CheckedAt: at,
			Windows: []LimitWindow{{ID: "primary", UsedPercent: session}, monthly}}
	}
	working := acct("2026-12-31T10:30:00Z", LimitWindow{ID: "individual", UsedPercent: 40, CheckedAt: "2026-12-31T10:00:00Z"}, 70)
	idle := acct("2026-12-31T10:20:00Z", LimitWindow{ID: "individual", UsedPercent: 60}, 50)
	for _, list := range [][]ProviderAccountLimits{{working, idle}, {idle, working}} {
		got := JoinAccountReadings(list)[0].Windows
		if len(got) != 2 || got[0].UsedPercent != 70 || got[1].UsedPercent != 60 {
			t.Errorf("windows = %+v", got)
		}
	}
}

func TestAccountsOfLogin(t *testing.T) {
	home := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:home@example.com", InstanceIDs: []string{"default"}}
	work := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:work@example.com", InstanceIDs: []string{"work"}}
	noEmail := ProviderAccountLimits{Driver: ProviderClaude, AccountKey: "claude:lab"}
	codex := ProviderAccountLimits{Driver: ProviderCodex, AccountKey: "codex-default", InstanceIDs: []string{"work"}}
	list := []ProviderAccountLimits{home, work, noEmail, codex}
	for login, want := range map[string]string{"claude:work": work.AccountKey, "Work": work.AccountKey, "default": home.AccountKey, "lab": noEmail.AccountKey, "other": "", "": ""} {
		got := ""
		for _, a := range AccountsOfLogin(list, ProviderClaude, login) {
			got += a.AccountKey
		}
		if got != want {
			t.Errorf("%q: %q, want %q", login, got, want)
		}
	}
}
