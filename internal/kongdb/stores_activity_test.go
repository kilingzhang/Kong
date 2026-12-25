//go:build !ios && !android

package kongdb

import "testing"

func TestBotActivity(t *testing.T) {
	db := openPropDB(t)
	save := func(r BotActivityRow, drop ...string) {
		t.Helper()
		if err := db.SaveBotActivity(r, drop...); err != nil {
			t.Fatal(err)
		}
	}
	save(BotActivityRow{ID: "a", Device: "mac", StartMs: 10, EndMs: 20, Status: "pending", DataJSON: "{}", WordsJSON: "[1]"})
	save(BotActivityRow{ID: "b", Device: "other", StartMs: 30, EndMs: 40, Status: "pending", DataJSON: "{}", WordsJSON: "[2]"})
	save(BotActivityRow{ID: "a", Device: "mac", StartMs: 10, EndMs: 20, Status: "analyzed", DataJSON: `{"x":1}`})
	if r, ok, err := db.GetBotActivity("a"); err != nil || !ok || r.WordsJSON != "[1]" || r.Status != "analyzed" {
		t.Fatalf("a change lost the words: %+v, %v", r, err)
	}
	if list, err := db.ListBotActivity(0, 100, "pending", 9); err != nil || len(list) != 1 || list[0].ID != "b" || list[0].WordsJSON != "" {
		t.Fatalf("pending %+v, %v", list, err)
	}
	if err := db.DropBotActivityWords(25); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := db.GetBotActivity("a"); r.WordsJSON != "" {
		t.Error("old words stayed")
	}
	if r, _, _ := db.GetBotActivity("b"); r.WordsJSON != "[2]" {
		t.Error("newer words went")
	}
	if err := db.SaveBotActivityReport("2026-12-25", "worked", 5); err != nil {
		t.Fatal(err)
	}
	if text, at, err := db.GetBotActivityReport("2026-12-25"); text != "worked" || at != 5 || err != nil {
		t.Fatalf("report %q at %d, %v", text, at, err)
	}
	save(BotActivityRow{ID: "c", Device: "other", StartMs: 28, EndMs: 40, Status: "pending", DataJSON: "{}"}, "b")
	if err := db.DeleteBotActivity("mac"); err != nil {
		t.Fatal(err)
	}
	if list, _ := db.ListBotActivity(0, 100, "", 9); len(list) != 1 || list[0].ID != "c" {
		t.Errorf("left %+v", list)
	}
	if text, _, _ := db.GetBotActivityReport("2026-12-25"); text != "" {
		t.Error("a report tells of what was forgotten")
	}
}
