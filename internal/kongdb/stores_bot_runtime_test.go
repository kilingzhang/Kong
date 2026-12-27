//go:build !ios && !android

package kongdb

import (
	"testing"
)

func TestBotRuntimeStores(t *testing.T) {
	db, err := OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// Usage adds up for an owner and a day, and old days go.
	must(db.AddBotUsage(BotUsageRow{Day: "2026-12-01", BotID: "b1", Kind: "talk", Calls: 1, Tokens: 10}, ""))
	must(db.AddBotUsage(BotUsageRow{Day: "2026-12-14", BotID: "b1", Kind: "routine", Owner: "r1", Calls: 2, Tokens: 100, Input: 90, Cached: 50, Output: 10}, "2026-12-10"))
	must(db.AddBotUsage(BotUsageRow{Day: "2026-12-14", BotID: "b1", Kind: "routine", Owner: "r1", Calls: 1, Tokens: 20, Input: 15, Output: 5}, "2026-12-10"))
	usage, err := db.ListBotUsage("2026-12-01")
	must(err)
	if len(usage) != 1 || usage[0] != (BotUsageRow{Day: "2026-12-14", BotID: "b1", Kind: "routine", Owner: "r1", Calls: 3, Tokens: 120, Input: 105, Cached: 50, Output: 15}) {
		t.Fatalf("usage = %+v", usage)
	}

	// A conversation is added, changed, and listed newest first.
	id, err := db.PutBotConv(BotConvRow{BotID: "b1", StartMs: 100})
	must(err)
	_, err = db.PutBotConv(BotConvRow{ID: id, BotID: "b1", Thread: "t1", StartMs: 100, EndMs: 200, Tokens: 4000, Summary: "talked", ToldJSON: `{"a":1}`})
	must(err)
	second, err := db.PutBotConv(BotConvRow{BotID: "b1", StartMs: 300})
	must(err)
	convs, err := db.ListBotConvs("b1", 10)
	must(err)
	if len(convs) != 2 || convs[0].ID != second || convs[1].Summary != "talked" || convs[1].Thread != "t1" || convs[1].EndMs != 200 {
		t.Fatalf("convs = %+v", convs)
	}

	// A place moves, and is forgotten alone or with its reader.
	must(db.PutBotPlaces([]BotPlaceRow{{Reader: "bot:b1", Source: "session:s1", Mark: "12", AtMs: 1}, {Reader: "bot:b1", Source: "session:s2", Mark: "3", AtMs: 1}}))
	must(db.PutBotPlaces([]BotPlaceRow{{Reader: "bot:b1", Source: "session:s1", Mark: "40", AtMs: 2}}))
	places, err := db.ListBotPlaces("bot:b1")
	must(err)
	if len(places) != 2 || places[0].Mark != "40" || places[0].AtMs != 2 {
		t.Fatalf("places = %+v", places)
	}
	must(db.DeleteBotPlaces("bot:b1", "session:s2"))
	if places, _ = db.ListBotPlaces("bot:b1"); len(places) != 1 {
		t.Fatalf("places after forgetting one = %+v", places)
	}

	// A digest that goes further replaces one, an older one does not.
	stored, err := db.PutSessionDigest(SessionDigestRow{SessionID: "s1", Text: "first", Position: 10, AtMs: 1})
	must(err)
	older, err := db.PutSessionDigest(SessionDigestRow{SessionID: "s1", Text: "stale", Position: 5, AtMs: 2})
	must(err)
	newer, err := db.PutSessionDigest(SessionDigestRow{SessionID: "s1", Text: "second", Position: 20, AtMs: 3})
	must(err)
	d, ok, err := db.GetSessionDigest("s1")
	must(err)
	if !stored || older || !newer || !ok || d.Text != "second" || d.Position != 20 {
		t.Fatalf("digest = %+v stored=%v older=%v newer=%v", d, stored, older, newer)
	}
	if _, ok, _ := db.GetSessionDigest("none"); ok {
		t.Fatal("a digest nobody wrote")
	}

	// Traces are found by subject, oldest first, and old ones go.
	must(db.AddUserTraces([]UserTraceRow{
		{AtMs: 10, Device: "mac", Kind: "opened", Subject: "session:s1"},
		{AtMs: 20, Device: "phone", Kind: "read", Subject: "session:s1", Detail: "to the end"},
		{AtMs: 30, Device: "mac", Kind: "wrote", Subject: "session:s2"},
	}, 0))
	traces, err := db.ListUserTraces([]string{"session:s1", "task:t9"}, 0, 10)
	must(err)
	if len(traces) != 2 || traces[0].Kind != "opened" || traces[1].Detail != "to the end" {
		t.Fatalf("traces = %+v", traces)
	}
	must(db.AddUserTraces([]UserTraceRow{{AtMs: 40, Kind: "wrote", Subject: "session:s3"}}, 25))
	if traces, _ = db.ListUserTraces(nil, 0, 10); len(traces) != 2 || traces[0].AtMs != 30 {
		t.Fatalf("traces after dropping old ones = %+v", traces)
	}
	if traces, _ = db.ListUserTraces(nil, 0, 1); len(traces) != 1 || traces[0].AtMs != 40 {
		t.Fatalf("the newest trace = %+v", traces)
	}

	// A saying changes its state in place.
	must(db.PutBotSaying(BotSayingRow{ID: "say1", BotID: "b1", AtMs: 50, State: "held", Subject: "session:s1", DataJSON: `{}`}, 0))
	must(db.PutBotSaying(BotSayingRow{ID: "say2", BotID: "b2", AtMs: 60, State: "sent", DataJSON: `{}`}, 0))
	must(db.PutBotSaying(BotSayingRow{ID: "say1", BotID: "b1", AtMs: 50, State: "sent", Subject: "session:s1", DataJSON: `{"x":1}`}, 0))
	held, _ := db.ListBotSayings("", "held", 0, 10)
	mine, _ := db.ListBotSayings("b1", "", 0, 10)
	all, _ := db.ListBotSayings("", "", 0, 10)
	if len(held) != 0 || len(mine) != 1 || mine[0].DataJSON != `{"x":1}` || len(all) != 2 || all[0].ID != "say2" {
		t.Fatalf("sayings: held=%+v mine=%+v all=%+v", held, mine, all)
	}

	// Deleting a bot takes what the runtime kept of it.
	must(db.PutBotPlaces([]BotPlaceRow{{Reader: "bot:b1/routine:r1", Source: "url:x", Mark: "1", AtMs: 1}}))
	must(db.DeleteBotRuntime("b1"))
	usage, _ = db.ListBotUsage("")
	convs, _ = db.ListBotConvs("b1", 10)
	places, _ = db.ListBotPlaces("bot:b1")
	more, _ := db.ListBotPlaces("bot:b1/routine:r1")
	mine, _ = db.ListBotSayings("b1", "", 0, 10)
	if len(usage)+len(convs)+len(places)+len(more)+len(mine) != 0 {
		t.Fatalf("left after delete: %v %v %v %v %v", usage, convs, places, more, mine)
	}
}
