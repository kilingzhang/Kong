//go:build !ios && !android

package kongdb

import (
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

func genRoomRecordRow(seq int64) *rapid.Generator[RoomRecordRow] {
	return rapid.Custom(func(t *rapid.T) RoomRecordRow {
		return RoomRecordRow{
			Seq:      seq,
			AtMs:     genStampMs().Draw(t, "at"),
			Author:   rapid.SampledFrom([]string{"you", "kong", "m1"}).Draw(t, "author"),
			Kind:     rapid.SampledFrom([]string{"say", "task", "member"}).Draw(t, "kind"),
			BodyJSON: genEdgeText().Draw(t, "body"),
		}
	})
}

// TestProp_RoomBatchesAreAllOrNothing: a batch of room records lands whole,
// with its summary row, or not at all, also when it breaks partway through
// the transaction (a gap or a repeated number in the middle of the batch, a
// summary that does not match it, or a failing write). Stored records always
// run from 1 without gaps, and paging through them gives the same records.
func TestProp_RoomBatchesAreAllOrNothing(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		rooms := []string{"r1", "r2"}
		stored := map[string][]RoomRecordRow{}
		summary := map[string]RoomRow{}
		for range rapid.IntRange(1, 12).Draw(rt, "batches") {
			id := rapid.SampledFrom(rooms).Draw(rt, "room")
			next := int64(len(stored[id])) + 1
			n := rapid.IntRange(1, 5).Draw(rt, "size")
			var batch []RoomRecordRow
			for i := range n {
				batch = append(batch, genRoomRecordRow(next+int64(i)).Draw(rt, "record"))
			}
			row := RoomRow{
				ID: id, ProjectID: "p", Title: genEdgeText().Draw(rt, "title"), State: "working",
				LastSeq: next + int64(n) - 1, CreatedAtMs: 1, UpdatedAtMs: genStampMs().Draw(rt, "updated"),
			}
			failure := rapid.SampledFrom([]string{"none", "none", "gap", "repeat", "summary", "write"}).Draw(rt, "failure")
			at := rapid.IntRange(0, n-1).Draw(rt, "at")
			switch failure {
			case "gap":
				for i := at; i < n; i++ {
					batch[i].Seq++
				}
				row.LastSeq = batch[n-1].Seq
			case "repeat":
				if at == 0 {
					batch[0].Seq = next - 1
				} else {
					batch[at].Seq = batch[at-1].Seq
				}
				row.LastSeq = batch[n-1].Seq
			case "summary":
				row.LastSeq++
			case "write":
				db.SetFailWritesForTest(true)
			}
			err := db.AppendRoomRecords(row, batch)
			db.SetFailWritesForTest(false)
			if failure == "none" {
				expectOK(rt, err, "AppendRoomRecords")
				stored[id] = append(stored[id], batch...)
				if prev, ok := summary[id]; ok {
					row.CreatedAtMs = prev.CreatedAtMs
				}
				summary[id] = row
			} else {
				expectError(rt, err, "batch with a "+failure+" failure")
			}

			for _, room := range rooms {
				got, err := db.LoadRoomRecords(room, 0, 0)
				expectOK(rt, err, "LoadRoomRecords")
				if !reflect.DeepEqual(got, stored[room]) {
					rt.Fatalf("room %s holds %+v, want %+v", room, got, stored[room])
				}
				if len(stored[room]) > 0 {
					after := rapid.Int64Range(0, int64(len(stored[room]))).Draw(rt, "after")
					limit := rapid.IntRange(1, 3).Draw(rt, "limit")
					page, err := db.LoadRoomRecords(room, after, limit)
					expectOK(rt, err, "LoadRoomRecords page")
					want := stored[room][after:min(int(after)+limit, len(stored[room]))]
					if len(want) == 0 {
						want = nil
					}
					if !reflect.DeepEqual(page, want) {
						rt.Fatalf("page after %d limit %d = %+v, want %+v", after, limit, page, want)
					}
				}
			}
			list, err := db.ListRooms()
			expectOK(rt, err, "ListRooms")
			if len(list) != len(summary) {
				rt.Fatalf("%d rooms listed, want %d", len(list), len(summary))
			}
			for _, r := range list {
				if r != summary[r.ID] {
					rt.Fatalf("room row %+v, want %+v", r, summary[r.ID])
				}
			}
		}
	})
}

// TestProp_RoomReadsOnlyMoveForward: a member's read position is the highest
// one ever saved for it, whatever order the saves come in.
func TestProp_RoomReadsOnlyMoveForward(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		expectOK(rt, db.AppendRoomRecords(RoomRow{ID: "r1", LastSeq: 1, CreatedAtMs: 1, UpdatedAtMs: 1}, []RoomRecordRow{{Seq: 1, AtMs: 1, Author: "you", Kind: "open", BodyJSON: "{}"}}), "open room")
		want := map[string]int64{}
		for range rapid.IntRange(0, 8).Draw(rt, "saves") {
			reads := rapid.MapOfN(rapid.SampledFrom([]string{"m1", "m2", "m3"}), rapid.Int64Range(0, 50), 0, 3).Draw(rt, "reads")
			expectOK(rt, db.SaveRoomReads("r1", reads), "SaveRoomReads")
			for m, seq := range reads {
				if cur, ok := want[m]; !ok || seq > cur {
					want[m] = seq
				}
			}
		}
		got, err := db.LoadRoomReads("r1")
		expectOK(rt, err, "LoadRoomReads")
		if !reflect.DeepEqual(got, want) {
			rt.Fatalf("reads %v, want %v", got, want)
		}
	})
}
