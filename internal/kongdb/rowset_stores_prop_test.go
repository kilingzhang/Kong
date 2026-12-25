//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"reflect"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// genExactID draws ids for stores that do not trim: padded and case variants
// are distinct keys there, and the small pool makes replace inputs repeat ids.
func genExactID() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{"", "a", "b", "c", " a", "a ", "A", "é", "a\x00b", "\xff"})
}

// sameRows compares a listing with the expected rows, treating nil and empty alike.
func sameRows[R any](got, want []R) bool {
	return len(got) == len(want) && (len(want) == 0 || reflect.DeepEqual(got, want))
}

// hasRepeat reports whether two rows share a primary key.
func hasRepeat[R any](rows []R, key func(R) string) bool {
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[key(r)] {
			return true
		}
		seen[key(r)] = true
	}
	return false
}

func genDraft() *rapid.Generator[DraftRow] {
	return rapid.Custom(func(t *rapid.T) DraftRow {
		return DraftRow{
			Key:         genExactID().Draw(t, "key"),
			SessionID:   genEdgeText().Draw(t, "session"),
			ProjectID:   genEdgeText().Draw(t, "project"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 4).Draw(t, "updated"),
		}
	})
}

// TestProp_DraftStoreMatchesModel: drafts is a map from the exact key to the
// last draft put; ListDrafts returns it newest first with ties broken by key in
// byte order; deleting a missing key is a no-op; and a ReplaceDrafts call that
// names one key twice is rejected as a whole, leaving every earlier draft in
// place (no half-applied replace can lose a user's composer text).
func TestProp_DraftStoreMatchesModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := map[string]DraftRow{}
		rt.Repeat(map[string]func(*rapid.T){
			"put": func(rt *rapid.T) {
				row := genDraft().Draw(rt, "draft")
				expectOK(rt, db.PutDraft(row), "PutDraft")
				model[row.Key] = row
			},
			"delete": func(rt *rapid.T) {
				key := genExactID().Draw(rt, "key")
				expectOK(rt, db.DeleteDraft(key), "DeleteDraft")
				delete(model, key)
			},
			"replace": func(rt *rapid.T) {
				rows := rapid.SliceOfN(genDraft(), 0, 5).Draw(rt, "drafts")
				err := db.ReplaceDrafts(rows)
				if hasRepeat(rows, func(r DraftRow) string { return r.Key }) {
					expectError(rt, err, "ReplaceDrafts with a repeated key")
					return
				}
				expectOK(rt, err, "ReplaceDrafts")
				model = map[string]DraftRow{}
				for _, r := range rows {
					model[r.Key] = r
				}
			},
			"": func(rt *rapid.T) {
				want := make([]DraftRow, 0, len(model))
				for _, key := range sortedKeys(model) {
					want = append(want, model[key])
				}
				sort.SliceStable(want, func(i, j int) bool { return want[i].UpdatedAtMs > want[j].UpdatedAtMs })
				got, err := db.ListDrafts()
				expectOK(rt, err, "ListDrafts")
				if !sameRows(got, want) {
					rt.Fatalf("ListDrafts = %+v\nwant %+v", got, want)
				}
			},
		})
	})
}

// TestProp_ScheduledTasksSaveLoadRoundTrip: SaveScheduledTasksState replaces the
// whole task set and its metadata atomically. A save with unique ids loads back
// ordered newest first (ties by id in byte order) with the metadata verbatim
// (blank metadata loads as ""); a save that repeats an id is rejected and both
// the earlier tasks and the earlier metadata survive untouched.
func TestProp_ScheduledTasksSaveLoadRoundTrip(t *testing.T) {
	db := openPropDB(t)
	genTask := rapid.Custom(func(t *rapid.T) ScheduledTaskRow {
		return ScheduledTaskRow{
			ID:          genExactID().Draw(t, "id"),
			ProjectID:   genEdgeText().Draw(t, "project"),
			Enabled:     rapid.Bool().Draw(t, "enabled"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 4).Draw(t, "updated"),
		}
	})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		var wantRows []ScheduledTaskRow
		wantMeta := ""
		rt.Repeat(map[string]func(*rapid.T){
			"save": func(rt *rapid.T) {
				rows := rapid.SliceOfN(genTask, 0, 5).Draw(rt, "tasks")
				meta := rapid.OneOf(rapid.SampledFrom([]string{"", " \n", `{"v":1}`, " {} "}), genEdgeText()).Draw(rt, "meta")
				err := db.SaveScheduledTasksState(rows, meta, genStampMs().Draw(rt, "now"))
				if hasRepeat(rows, func(r ScheduledTaskRow) string { return r.ID }) {
					expectError(rt, err, "SaveScheduledTasksState with a repeated id")
					return
				}
				expectOK(rt, err, "SaveScheduledTasksState")
				wantRows = append([]ScheduledTaskRow(nil), rows...)
				sort.Slice(wantRows, func(i, j int) bool {
					if wantRows[i].UpdatedAtMs != wantRows[j].UpdatedAtMs {
						return wantRows[i].UpdatedAtMs > wantRows[j].UpdatedAtMs
					}
					return wantRows[i].ID < wantRows[j].ID
				})
				wantMeta = meta
				if strings.TrimSpace(meta) == "" {
					wantMeta = ""
				}
			},
			"": func(rt *rapid.T) {
				got, meta, err := db.LoadScheduledTasksState()
				expectOK(rt, err, "LoadScheduledTasksState")
				if !sameRows(got, wantRows) || meta != wantMeta {
					rt.Fatalf("LoadScheduledTasksState = (%+v, %q)\nwant (%+v, %q)", got, meta, wantRows, wantMeta)
				}
			},
		})
	})
}

// TestProp_BotsSaveLoadRoundTrip: SaveBotsState replaces every bot and the bot
// metadata atomically. Unique ids and names load back newest first (ties by id
// in byte order) with the metadata verbatim; a save that repeats an id or a name
// is rejected and leaves the earlier bots and metadata untouched, so a bad write
// never loses a bot's chat link or memory meta.
func TestProp_BotsSaveLoadRoundTrip(t *testing.T) {
	db := openPropDB(t)
	genBot := rapid.Custom(func(t *rapid.T) BotRow {
		return BotRow{
			ID:            genExactID().Draw(t, "id"),
			Name:          genExactID().Draw(t, "name"),
			Enabled:       rapid.Bool().Draw(t, "enabled"),
			ChatSessionID: genEdgeText().Draw(t, "chat"),
			ProjectID:     genEdgeText().Draw(t, "project"),
			DataJSON:      genEdgeText().Draw(t, "data"),
			UpdatedAtMs:   rapid.Int64Range(-2, 4).Draw(t, "updated"),
		}
	})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		var wantRows []BotRow
		wantMeta := ""
		rt.Repeat(map[string]func(*rapid.T){
			"save": func(rt *rapid.T) {
				rows := rapid.SliceOfN(genBot, 0, 5).Draw(rt, "bots")
				meta := rapid.OneOf(rapid.SampledFrom([]string{"", " \n", `{"usage":{}}`, " {} "}), genEdgeText()).Draw(rt, "meta")
				err := db.SaveBotsState(rows, meta, genStampMs().Draw(rt, "now"))
				if hasRepeat(rows, func(r BotRow) string { return r.ID }) || hasRepeat(rows, func(r BotRow) string { return r.Name }) {
					expectError(rt, err, "SaveBotsState with a repeated id or name")
					return
				}
				expectOK(rt, err, "SaveBotsState")
				wantRows = append([]BotRow(nil), rows...)
				sort.Slice(wantRows, func(i, j int) bool {
					if wantRows[i].UpdatedAtMs != wantRows[j].UpdatedAtMs {
						return wantRows[i].UpdatedAtMs > wantRows[j].UpdatedAtMs
					}
					return wantRows[i].ID < wantRows[j].ID
				})
				wantMeta = meta
				if strings.TrimSpace(meta) == "" {
					wantMeta = ""
				}
			},
			"": func(rt *rapid.T) {
				got, meta, err := db.LoadBotsState()
				expectOK(rt, err, "LoadBotsState")
				if !sameRows(got, wantRows) || meta != wantMeta {
					rt.Fatalf("LoadBotsState = (%+v, %q)\nwant (%+v, %q)", got, meta, wantRows, wantMeta)
				}
			},
		})
	})
}

// TestOldBotMemoryIsReadOnceAndDropped: a database that still has the old
// memory table gives its rows oldest first, and after the drop has none. A new
// database never has the table.
func TestOldBotMemoryIsReadOnceAndDropped(t *testing.T) {
	db := openPropDB(t)
	if got, err := db.OldBotMemory(); err != nil || got != nil {
		t.Fatalf("a new database has old memory: %+v, %v", got, err)
	}
	err := db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE bot_memory (id TEXT PRIMARY KEY, bot_id TEXT NOT NULL, saved_by TEXT NOT NULL,
			kind TEXT NOT NULL, text TEXT NOT NULL, created_ms INTEGER NOT NULL, updated_ms INTEGER NOT NULL)`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO bot_memory VALUES ('m2', '', 'bot_a', 'about_you', 'Lives in Denver', 11, 11),
			('m1', 'bot_a', 'bot_a', 'rule', 'Ask before email', 10, 10)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.OldBotMemory()
	if err != nil || len(got) != 2 || got[0].ID != "m1" || got[1].Text != "Lives in Denver" {
		t.Fatalf("OldBotMemory = %+v, %v", got, err)
	}
	for range 2 { // dropping what is gone is fine
		if err := db.DropOldBotMemory(); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.OldBotMemory(); err != nil || got != nil {
		t.Fatalf("after the drop: %+v, %v", got, err)
	}
}

// TestProp_WorktreeLeasesReplaceListRoundTrip: ReplaceWorktreeLeases is an
// atomic whole-set replace. Unique ids list back oldest first (ties by id in
// byte order); a repeated id rejects the call and keeps the earlier leases, so
// a bad write can never orphan a checked-out worktree by dropping its lease.
func TestProp_WorktreeLeasesReplaceListRoundTrip(t *testing.T) {
	db := openPropDB(t)
	genLease := rapid.Custom(func(t *rapid.T) WorktreeLeaseRow {
		return WorktreeLeaseRow{
			ID:          genExactID().Draw(t, "id"),
			ProjectID:   genEdgeText().Draw(t, "project"),
			SessionID:   genEdgeText().Draw(t, "session"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 4).Draw(t, "updated"),
		}
	})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		var want []WorktreeLeaseRow
		rt.Repeat(map[string]func(*rapid.T){
			"replace": func(rt *rapid.T) {
				rows := rapid.SliceOfN(genLease, 0, 5).Draw(rt, "leases")
				err := db.ReplaceWorktreeLeases(rows)
				if hasRepeat(rows, func(r WorktreeLeaseRow) string { return r.ID }) {
					expectError(rt, err, "ReplaceWorktreeLeases with a repeated id")
					return
				}
				expectOK(rt, err, "ReplaceWorktreeLeases")
				want = append([]WorktreeLeaseRow(nil), rows...)
				sort.Slice(want, func(i, j int) bool {
					if want[i].UpdatedAtMs != want[j].UpdatedAtMs {
						return want[i].UpdatedAtMs < want[j].UpdatedAtMs
					}
					return want[i].ID < want[j].ID
				})
			},
			"": func(rt *rapid.T) {
				got, err := db.ListWorktreeLeases()
				expectOK(rt, err, "ListWorktreeLeases")
				if !sameRows(got, want) {
					rt.Fatalf("ListWorktreeLeases = %+v\nwant %+v", got, want)
				}
			},
		})
	})
}

// TestProp_LiveActivityDevicesReplaceListRoundTrip: ReplaceLiveActivityDevices
// is an atomic whole-set replace listed back in device id byte order; a
// repeated device id rejects the call and keeps the earlier registrations.
func TestProp_LiveActivityDevicesReplaceListRoundTrip(t *testing.T) {
	db := openPropDB(t)
	genDevice := rapid.Custom(func(t *rapid.T) LiveActivityDeviceRow {
		return LiveActivityDeviceRow{
			DeviceID:    genExactID().Draw(t, "device"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 4).Draw(t, "updated"),
		}
	})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		var want []LiveActivityDeviceRow
		rt.Repeat(map[string]func(*rapid.T){
			"replace": func(rt *rapid.T) {
				rows := rapid.SliceOfN(genDevice, 0, 5).Draw(rt, "devices")
				err := db.ReplaceLiveActivityDevices(rows)
				if hasRepeat(rows, func(r LiveActivityDeviceRow) string { return r.DeviceID }) {
					expectError(rt, err, "ReplaceLiveActivityDevices with a repeated device id")
					return
				}
				expectOK(rt, err, "ReplaceLiveActivityDevices")
				want = append([]LiveActivityDeviceRow(nil), rows...)
				sort.Slice(want, func(i, j int) bool { return want[i].DeviceID < want[j].DeviceID })
			},
			"": func(rt *rapid.T) {
				got, err := db.ListLiveActivityDevices()
				expectOK(rt, err, "ListLiveActivityDevices")
				if !sameRows(got, want) {
					rt.Fatalf("ListLiveActivityDevices = %+v\nwant %+v", got, want)
				}
			},
		})
	})
}

// TestBotRoutineAndMarkStores covers the routines bots run and what they last
// saw of each session.
func TestBotRoutineAndMarkStores(t *testing.T) {
	db := openPropDB(t)
	resetPropDB(t, db)
	for _, r := range []BotRoutineRow{
		{ID: "rt_b", BotID: "bot_a", DataJSON: `{"v":1}`, UpdatedMs: 1},
		{ID: "rt_a", BotID: "bot_b", DataJSON: `{"v":1}`, UpdatedMs: 1},
		{ID: "rt_b", BotID: "bot_a", DataJSON: `{"v":2}`, UpdatedMs: 2},
	} {
		if err := db.PutBotRoutine(r); err != nil {
			t.Fatalf("PutBotRoutine: %v", err)
		}
	}
	got, err := db.ListBotRoutines()
	if err != nil || len(got) != 2 || got[0].ID != "rt_a" || got[1] != (BotRoutineRow{ID: "rt_b", BotID: "bot_a", DataJSON: `{"v":2}`, UpdatedMs: 2}) {
		t.Fatalf("ListBotRoutines = %+v, %v", got, err)
	}
	if err := db.DeleteBotRoutine("rt_a"); err != nil {
		t.Fatalf("DeleteBotRoutine: %v", err)
	}
	if got, _ := db.ListBotRoutines(); len(got) != 1 || got[0].ID != "rt_b" {
		t.Fatalf("after delete = %+v", got)
	}

	if err := db.SaveBotSessionMarks([]BotSessionMarkRow{{SessionID: "s1", DataJSON: "{}", UpdatedMs: 1}, {SessionID: "s2", DataJSON: "{}", UpdatedMs: 1}}, nil); err != nil {
		t.Fatalf("SaveBotSessionMarks: %v", err)
	}
	if err := db.SaveBotSessionMarks([]BotSessionMarkRow{{SessionID: "s2", DataJSON: `{"t":"x"}`, UpdatedMs: 5}}, []string{"s1", "s9"}); err != nil {
		t.Fatalf("SaveBotSessionMarks: %v", err)
	}
	marks, err := db.ListBotSessionMarks()
	if err != nil || len(marks) != 1 || marks[0] != (BotSessionMarkRow{SessionID: "s2", DataJSON: `{"t":"x"}`, UpdatedMs: 5}) {
		t.Fatalf("ListBotSessionMarks = %+v, %v", marks, err)
	}
}

func TestBotLogKeepsTheLastDays(t *testing.T) {
	db := openPropDB(t)
	for _, r := range []BotLogRow{
		{BotID: "a", AtMs: 10, Kind: "check_in", Status: "quiet"},
		{BotID: "b", AtMs: 30, Kind: "routine", Status: "message", RoutineID: "r1"},
		{BotID: "a", AtMs: 50, Kind: "news", Status: "needs_you", Title: "T", Text: "Hi", TurnID: "t1"},
	} {
		if err := db.AddBotLog(r, 20); err != nil {
			t.Fatalf("AddBotLog: %v", err)
		}
	}
	rows, err := db.ListBotLog("a", 0, 100)
	if err != nil || len(rows) != 1 || rows[0].Text != "Hi" || rows[0].TurnID != "t1" {
		t.Fatalf("ListBotLog(a) = %+v, %v", rows, err)
	}
	if rows, _ := db.ListBotLog("a", 0, 50); len(rows) != 0 {
		t.Fatalf("the end of the window is not in it: %+v", rows)
	}
	if err := db.DeleteBotLog("a"); err != nil {
		t.Fatalf("DeleteBotLog: %v", err)
	}
	if rows, _ := db.ListBotLog("a", 0, 100); len(rows) != 0 {
		t.Fatalf("rows left: %+v", rows)
	}
	if rows, _ := db.ListBotLog("b", 0, 100); len(rows) != 1 {
		t.Fatalf("another bot's rows = %+v", rows)
	}
}

func TestBotMemories(t *testing.T) {
	db := openPropDB(t)
	add := []BotMemoryEntry{{ID: "1", Content: "tea", SavedAtMs: 1}, {ID: "2", Content: "coffee", SavedAtMs: 2, Temporary: true}, {ID: "3", Content: "both", SavedAtMs: 3}}
	if err := db.ChangeBotMemories("a", add, nil, 5); err != nil {
		t.Fatal(err)
	}
	// A failure in the middle changes nothing.
	if err := db.ChangeBotMemories("a", []BotMemoryEntry{{ID: "4", Content: "x"}, {ID: "1", Content: "again"}}, []BotMemoryArchive{{ID: "2"}}, 6); err == nil {
		t.Fatal("the same ID twice")
	}
	if err := db.ChangeBotMemories("b", nil, []BotMemoryArchive{{ID: "1"}}, 6); err != nil {
		t.Fatal(err)
	}
	if err := db.ChangeBotMemories("a", nil, []BotMemoryArchive{{ID: "2", Reason: "merged", Into: "3"}}, 6); err != nil {
		t.Fatal(err)
	}
	if err := db.CountBotMemoryUses("a", []string{"3", "3"}); err != nil {
		t.Fatal(err)
	}
	ids := func() (out string) {
		rows, err := db.ListBotMemories("a")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			out += r.ID
			if r.ID == "3" && r.Uses != 2 {
				t.Errorf("uses = %d", r.Uses)
			}
		}
		return out
	}
	if got := ids(); got != "31" {
		t.Fatalf("remembers %s", got)
	}
	if found, err := db.ForgetBotMemory("b", "3"); err != nil || found {
		t.Fatalf("another bot's: %v, %v", found, err)
	}
	if found, err := db.ForgetBotMemory("a", "3"); err != nil || !found {
		t.Fatalf("forget: %v, %v", found, err)
	}
	var left int
	if err := db.core.sqlDB.QueryRow(`SELECT COUNT(*) FROM bot_memories`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d rows left, %v", left, err) // with what had become part of it
	}
	if err := db.DropOldBotMemory(); err != nil { // the table of 2026-11 is another one
		t.Fatal(err)
	}
	if got := ids(); got != "1" {
		t.Fatalf("remembers %s", got)
	}
}
