//go:build !ios && !android

package kongdb

import (
	"reflect"
	"slices"
	"testing"

	"pgregory.net/rapid"
)

func genIssueRecordRow(seq int64) *rapid.Generator[IssueRecordRow] {
	return rapid.Custom(func(t *rapid.T) IssueRecordRow {
		return IssueRecordRow{
			Seq:      seq,
			AtMs:     genStampMs().Draw(t, "at"),
			Author:   `{"kind":"you"}`,
			ChangeID: rapid.SampledFrom([]string{"", "a", "b"}).Draw(t, "change"),
			Kind:     rapid.SampledFrom([]string{"open", "edit", "link"}).Draw(t, "kind"),
			BodyJSON: `{}`,
		}
	})
}

// TestProp_IssueBatchesAreAllOrNothing: a batch of issue records lands whole,
// with its summary row and its links, or not at all, also when it breaks
// partway through the transaction. Stored records run from 1 without gaps, and
// a number once given out is never the next one again, whatever is removed.
func TestProp_IssueBatchesAreAllOrNothing(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		type stored struct {
			row     IssueRow
			records []IssueRecordRow
			links   []IssueLinkRow
		}
		want := map[string]*stored{}
		highest := int64(0)
		for range rapid.IntRange(1, 12).Draw(rt, "batches") {
			id := rapid.SampledFrom([]string{"i1", "i2", "i3"}).Draw(rt, "issue")
			if rapid.IntRange(0, 6).Draw(rt, "remove") == 0 {
				expectOK(rt, db.RemoveIssue(id), "RemoveIssue")
				delete(want, id)
			} else {
				old := want[id]
				if old == nil {
					next, err := db.NextIssueNumber()
					expectOK(rt, err, "NextIssueNumber")
					old = &stored{row: IssueRow{Number: next}}
				}
				from := int64(len(old.records)) + 1
				n := rapid.IntRange(1, 4).Draw(rt, "size")
				var batch []IssueRecordRow
				for i := range n {
					batch = append(batch, genIssueRecordRow(from+int64(i)).Draw(rt, "record"))
				}
				row := IssueRow{
					ID: id, Number: old.row.Number, ProjectID: "p", Title: genEdgeText().Draw(rt, "title"), State: "open",
					SummaryJSON: genEdgeText().Draw(rt, "summary"), LastSeq: from + int64(n) - 1,
					CreatedAtMs: 1, UpdatedAtMs: genStampMs().Draw(rt, "updated"),
				}
				var links []IssueLinkRow
				for i := range rapid.IntRange(0, 3).Draw(rt, "links") {
					links = append(links, IssueLinkRow{
						IssueID: id, LinkID: string(rune('a' + i)), Kind: "session", Device: "d",
						Resource: rapid.SampledFrom([]string{"s1", "s2"}).Draw(rt, "resource"), Relation: "works_on",
					})
				}
				failure := rapid.SampledFrom([]string{"none", "none", "gap", "summary", "link", "write"}).Draw(rt, "failure")
				tried := slices.Clone(links)
				switch failure {
				case "gap":
					for i := rapid.IntRange(0, n-1).Draw(rt, "at"); i < n; i++ {
						batch[i].Seq++
					}
					row.LastSeq = batch[n-1].Seq
				case "summary":
					row.LastSeq++
				case "link":
					tried = append(tried, IssueLinkRow{LinkID: "z"}, IssueLinkRow{LinkID: "z"})
				case "write":
					db.SetFailWritesForTest(true)
				}
				err := db.AppendIssueRecords(row, batch, tried)
				db.SetFailWritesForTest(false)
				if failure != "none" {
					expectError(rt, err, "batch with a "+failure+" failure")
				} else {
					expectOK(rt, err, "AppendIssueRecords")
					highest = max(highest, row.Number)
					want[id] = &stored{row: row, records: append(old.records, batch...), links: links}
				}
			}

			next, err := db.NextIssueNumber()
			expectOK(rt, err, "NextIssueNumber")
			if next != highest+1 {
				rt.Fatalf("next number = %d, want %d", next, highest+1)
			}
			list, err := db.ListIssues()
			expectOK(rt, err, "ListIssues")
			if len(list) != len(want) {
				rt.Fatalf("%d issues listed, want %d", len(list), len(want))
			}
			byResource := map[string]int{}
			for _, row := range list {
				w := want[row.ID]
				if w == nil || row != w.row {
					rt.Fatalf("issue row %+v, want %+v", row, w)
				}
				got, err := db.LoadIssueRecords(row.ID, 0)
				expectOK(rt, err, "LoadIssueRecords")
				if !reflect.DeepEqual(got, w.records) {
					rt.Fatalf("issue %s holds %+v, want %+v", row.ID, got, w.records)
				}
				for _, l := range w.links {
					byResource[l.Resource]++
				}
			}
			for _, resource := range []string{"s1", "s2"} {
				got, err := db.IssueLinksTo("session", resource)
				expectOK(rt, err, "IssueLinksTo")
				if len(got) != byResource[resource] {
					rt.Fatalf("%d links to %s, want %d", len(got), resource, byResource[resource])
				}
			}
			for _, change := range []string{"a", "b"} {
				id, found, err := db.IssueOfChange(change)
				expectOK(rt, err, "IssueOfChange")
				has := func(w *stored) bool {
					return w != nil && slices.ContainsFunc(w.records, func(r IssueRecordRow) bool { return r.ChangeID == change })
				}
				if found && !has(want[id]) {
					rt.Fatalf("change %s found in %s, which does not have it", change, id)
				}
				for _, w := range want {
					if !found && has(w) {
						rt.Fatalf("change %s not found", change)
					}
				}
			}
		}
	})
}

// TestIssuesWithText: a search finds text whatever its case, and takes the
// signs of a pattern for what they are.
func TestIssuesWithText(t *testing.T) {
	db := openPropDB(t)
	put := func(id string, number int64, kind, body string) {
		t.Helper()
		err := db.AppendIssueRecords(IssueRow{ID: id, Number: number, State: "open", SummaryJSON: "{}", LastSeq: 1},
			[]IssueRecordRow{{Seq: 1, Author: "{}", Kind: kind, BodyJSON: body}}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	put("title", 1, "open", `{"title":"Fix the Sign-in crash"}`)
	put("comment", 2, "comment", `{"text":"登录之后闪退 100%"}`)
	put("other", 3, "link", `{"title":"sign-in"}`)
	for text, want := range map[string][]string{
		"sign-in": {"title"}, "闪退": {"comment"}, "0%": {"comment"}, "s%n": nil, "_": nil,
	} {
		got, err := db.IssuesWithText(text)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q finds %v, want %v", text, got, want)
		}
	}
}

// TestProp_IssueChanges: the ledger answers as a plain list would, whatever was
// added, claimed, released, committed, or forgotten.
func TestProp_IssueChanges(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		one := func(name string, of ...string) string { return rapid.SampledFrom(of).Draw(rt, name) }
		var want []IssueChangeRow
		for range rapid.IntRange(1, 25).Draw(rt, "steps") {
			device, session := one("device", "mac", "pc"), one("session", "s1", "s2")
			issue := one("issue", "i1", "i2")
			at := rapid.Int64Range(1, 20).Draw(rt, "at")
			switch rapid.IntRange(0, 7).Draw(rt, "do") {
			case 0:
				to := rapid.SampledFrom([]int64{0, at + 5}).Draw(rt, "to")
				except := rapid.SampledFrom([][]string{nil, {"c1"}}).Draw(rt, "except")
				expectOK(rt, db.ClaimIssueChanges(device, session, at, to, "home", issue, except), "ClaimIssueChanges")
				for i := range want {
					if r := &want[i]; r.SessionDevice == device && r.SessionID == session && r.AtMs >= at && (to == 0 || r.AtMs < to) {
						r.IssueDevice, r.IssueID = "home", issue
						if slices.Contains(except, r.CommitID) {
							r.IssueDevice, r.IssueID = "", ""
						}
					}
				}
			case 1:
				expectOK(rt, db.ReleaseIssueChanges(device, session, issue), "ReleaseIssueChanges")
				for i := range want {
					if r := &want[i]; r.SessionDevice == device && r.SessionID == session && r.IssueID == issue {
						r.IssueDevice, r.IssueID = "", ""
					}
				}
			case 2:
				if len(want) > 0 {
					i := rapid.IntRange(0, len(want)-1).Draw(rt, "row")
					expectOK(rt, db.SetIssueChangesCommit([]int64{want[i].ID}, "c1"), "SetIssueChangesCommit")
					want[i].CommitID = "c1"
				}
			case 3:
				expectOK(rt, db.ForgetIssueChanges(at/2), "ForgetIssueChanges")
				want = slices.DeleteFunc(want, func(r IssueChangeRow) bool { return r.AtMs < at/2 })
			default:
				row := IssueChangeRow{
					Repo: one("repo", "r1", "r2"), Folder: "/f", Path: one("path", "a", "b"), Blob: one("blob", "1", "2"),
					SessionDevice: device, SessionID: session, TurnID: one("turn", "t1", "t2"), AtMs: at,
				}
				same := func(r IssueChangeRow) bool {
					return r.Repo == row.Repo && r.Path == row.Path && r.Blob == row.Blob && r.SessionDevice == device && r.SessionID == session && r.TurnID == row.TurnID
				}
				expectOK(rt, db.AddIssueChanges([]IssueChangeRow{row, row}), "AddIssueChanges")
				if !slices.ContainsFunc(want, same) {
					got, err := db.IssueChanges(IssueChangeQuery{})
					expectOK(rt, err, "IssueChanges")
					row.ID = got[len(got)-1].ID
					want = append(want, row)
				}
			}
		}
		for _, q := range []IssueChangeQuery{
			{}, {Open: true}, {Repo: "r1", Path: "a"}, {SessionDevice: "mac", SessionID: "s1"}, {IssueID: "i1"}, {CommitID: "c1", Folder: "/f"},
		} {
			got, err := db.IssueChanges(q)
			expectOK(rt, err, "IssueChanges")
			fits := func(value, asked string) bool { return asked == "" || value == asked }
			var expect []IssueChangeRow
			for _, r := range want {
				if fits(r.Repo, q.Repo) && fits(r.Folder, q.Folder) && fits(r.Path, q.Path) && fits(r.SessionDevice, q.SessionDevice) && fits(r.SessionID, q.SessionID) &&
					fits(r.IssueID, q.IssueID) && fits(r.CommitID, q.CommitID) && (!q.Open || r.CommitID == "") {
					expect = append(expect, r)
				}
			}
			if !reflect.DeepEqual(got, expect) {
				rt.Fatalf("%+v answers\n%+v\nwant\n%+v", q, got, expect)
			}
		}
		repos, err := db.IssueChangeRepos()
		expectOK(rt, err, "IssueChangeRepos")
		var expect []string
		for _, r := range want {
			expect = append(expect, r.Repo)
		}
		slices.Sort(expect)
		if expect = slices.Compact(expect); !slices.Equal(repos, expect) {
			rt.Fatalf("the repositories are %v, want %v", repos, expect)
		}
	})
}
