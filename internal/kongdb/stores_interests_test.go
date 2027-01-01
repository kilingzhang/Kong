//go:build !ios && !android

package kongdb

import (
	"path/filepath"
	"testing"
)

// What the user wrote is kept once, read on from where one stopped, and
// forgotten by age, by session, or as a whole.
func TestUserWords(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "kong.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	add := func(at int64, session, text string, sameFrom, keepFrom int64) {
		t.Helper()
		if err := db.AddUserWords(UserWordsRow{AtMs: at, SessionID: session, BotID: "b1", Text: text}, sameFrom, keepFrom); err != nil {
			t.Fatal(err)
		}
	}
	texts := func(after int64, limit int) (out string, last int64) {
		t.Helper()
		rows, err := db.ListUserWords(after, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			out, last = out+r.SessionID+":"+r.Text+" ", r.ID
		}
		return out, last
	}
	add(10, "s1", "one", 0, 0)
	add(20, "s1", "two", 0, 0)
	add(21, "s1", "two", 15, 0) // sent again at once
	add(22, "s2", "two", 15, 0) // elsewhere it is another message
	add(50, "s1", "two", 45, 0) // and later as well
	first, last := texts(0, 2)
	rest, _ := texts(last, 10)
	if first != "s1:one s1:two " || rest != "s2:two s1:two " {
		t.Fatalf("read %q and then %q", first, rest)
	}
	add(60, "s3", "three", 0, 22)
	if got, _ := texts(0, 10); got != "s2:two s1:two s3:three " {
		t.Fatalf("after the old ones went: %q", got)
	}
	if err := db.ClearUserWords("s1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := texts(0, 10); got != "s2:two s3:three " {
		t.Fatalf("after s1 was forgotten: %q", got)
	}
	if err := db.ClearUserWords(""); err != nil {
		t.Fatal(err)
	}
	add(70, "s1", "four", 0, 0)
	rows, _ := db.ListUserWords(0, 10)
	if len(rows) != 1 || rows[0].ID <= last || rows[0].BotID != "b1" {
		t.Fatalf("a reader would miss what comes after all was forgotten: %+v", rows)
	}
}

func TestInterestRows(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "kong.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	put := func(drop []string, rows ...InterestRow) {
		t.Helper()
		if err := db.PutInterests(rows, drop); err != nil {
			t.Fatal(err)
		}
	}
	put(nil, InterestRow{ID: "a", ChangedMs: 1, DataJSON: `{}`}, InterestRow{ID: "b", ChangedMs: 2, DataJSON: `{}`})
	put([]string{"b"}, InterestRow{ID: "a", ChangedMs: 3, DataJSON: `{"x":1}`})
	put(nil)
	rows, err := db.ListInterests()
	if err != nil || len(rows) != 1 || rows[0] != (InterestRow{ID: "a", ChangedMs: 3, DataJSON: `{"x":1}`}) {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}
