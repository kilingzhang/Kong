//go:build !ios && !android

package kongdb

import (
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
