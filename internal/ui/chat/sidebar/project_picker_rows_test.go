package sidebar

import (
	"fmt"
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func pickerTestHost(id string, connected bool, names ...string) agentProjectPickerHost {
	h := agentProjectPickerHost{id: id, label: id, connected: connected}
	for _, name := range names {
		h.projects = append(h.projects, agentproto.Project{ID: id + "/" + name, Name: name, RootPath: "/work/" + name})
	}
	return h
}

func pickerRowIDs(rows []projectPickerRow) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.proj.ID)
	}
	return ids
}

func TestRecentProjectPickerRows(t *testing.T) {
	hosts := []agentProjectPickerHost{
		pickerTestHost("dev", true, "Kong", "keelkit", "07", "unused"),
		pickerTestHost("game", false, "Kong", "dune"),
	}
	used := map[string]int64{"dev/Kong": 10, "dev/07": 30, "game/Kong": 20, "gone/x": 99}

	got := pickerRowIDs(recentProjectPickerRows(hosts, used, nil, "dev/keelkit"))
	if want := []string{"dev/keelkit", "dev/07", "game/Kong", "dev/Kong"}; !slices.Equal(got, want) {
		t.Fatalf("recent rows = %v, want %v", got, want)
	}

	at := int64(1)
	hosts[1].projects[1].PinnedAt = &at
	got = pickerRowIDs(recentProjectPickerRows(hosts, used, nil, "dev/keelkit"))
	if !slices.Contains(got, "game/dune") || slices.Contains(got, "dev/unused") {
		t.Fatalf("a pinned project stays and an unused one does not: %v", got)
	}

	// Nothing used yet: the list is not left empty.
	if got := recentProjectPickerRows(hosts, nil, nil, "dev/Kong"); len(got) != 6 {
		t.Fatalf("rows with no use on record = %v, want all 6", pickerRowIDs(got))
	}
}

func TestRecentProjectPickerRowsLimitKeepsPinned(t *testing.T) {
	names := make([]string, 20)
	used := make(map[string]int64)
	for i := range names {
		names[i] = fmt.Sprintf("p%02d", i)
		used["dev/"+names[i]] = int64(100 - i)
	}
	hosts := []agentProjectPickerHost{pickerTestHost("dev", true, names...)}
	at := int64(1)
	hosts[0].projects[19].PinnedAt = &at
	got := pickerRowIDs(recentProjectPickerRows(hosts, used, nil, "dev/p05"))
	want := []string{"dev/p05", "dev/p00", "dev/p01", "dev/p02", "dev/p03", "dev/p04", "dev/p06", "dev/p19"}
	if !slices.Equal(got, want) {
		t.Fatalf("limited rows = %v, want %v", got, want)
	}
}

func TestRecentProjectPickerRowsKeepUnpinnedUntilClosed(t *testing.T) {
	hosts := []agentProjectPickerHost{pickerTestHost("dev", true, "Kong", "07", "old")}
	used := map[string]int64{"dev/Kong": 10, "dev/07": 30}
	kept := map[string]bool{"dev/old": true}
	if got, want := pickerRowIDs(recentProjectPickerRows(hosts, used, kept, "dev/Kong")), []string{"dev/Kong", "dev/07", "dev/old"}; !slices.Equal(got, want) {
		t.Fatalf("rows after unpinning = %v, want %v", got, want)
	}
	if got := pickerRowIDs(recentProjectPickerRows(hosts, used, nil, "dev/Kong")); slices.Contains(got, "dev/old") {
		t.Fatalf("the unpinned project should leave with the next opening: %v", got)
	}
}

func TestProjectPickerRowsScopeAndSearch(t *testing.T) {
	hosts := []agentProjectPickerHost{
		pickerTestHost("dev", true, "Kong", "keelkit"),
		pickerTestHost("game", true, "Kong", "dune"),
	}
	st := &agentProjectPickerState{used: map[string]int64{"game/Kong": 5}}
	tx := locales.In("en")
	st.scopeServerID = "dev"
	if got := pickerRowIDs(projectPickerRows(tx, hosts, st, true, "game/dune", "")); !slices.Equal(got, []string{"dev/Kong", "dev/keelkit"}) {
		t.Fatalf("device rows = %v", got)
	}
	// A search covers every device, whichever one is picked.
	if got := pickerRowIDs(projectPickerRows(tx, hosts, st, true, "", " kong ")); !slices.Equal(got, []string{"game/Kong", "dev/Kong"}) {
		t.Fatalf("search rows = %v", got)
	}
	// Matches that cannot be opened now come last, however recent.
	hosts[1].connected = false
	if got := pickerRowIDs(projectPickerRows(tx, hosts, st, true, "", "kong")); !slices.Equal(got, []string{"dev/Kong", "game/Kong"}) {
		t.Fatalf("search rows with a device offline = %v", got)
	}
	// One device has no list to pick on the left, so nothing is left out.
	st.scopeServerID = ""
	if got := projectPickerRows(tx, hosts[:1], st, false, "dev/keelkit", ""); len(got) != 2 || got[0].proj.ID != "dev/keelkit" {
		t.Fatalf("single device rows = %v", pickerRowIDs(got))
	}
}

func TestProjectPickerUseIgnoresWorkTheUserDidNotStart(t *testing.T) {
	noted := map[string]int64{"a": 50}
	used := projectPickerUse(noted, []agentproto.Session{
		{ProjectID: "a", CreatedAt: 10, UpdatedAt: 900},
		{ProjectID: "b", CreatedAt: 60, UpdatedAt: 900},
		{ProjectID: "c", CreatedAt: 99, ScheduledTaskID: "task"},
		{ProjectID: "d", CreatedAt: 99, BotID: "bot"},
		{ProjectID: "e", CreatedAt: 99, Lineage: agentproto.SessionLineage{SpawnedBySessionID: "s"}},
	}, []agentproto.Session{{ProjectID: "b", CreatedAt: 40}})
	if len(used) != 2 || used["a"] != 50 || used["b"] != 60 {
		t.Fatalf("used = %v", used)
	}
	if len(noted) != 1 {
		t.Fatalf("the stored record was changed: %v", noted)
	}
}
