package room

import (
	"kong/internal/ui/live"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
)

var tx = locales.In("en")

func testRoom(records ...agentproto.RoomRecord) *agentchat.RoomEntry {
	e := &agentchat.RoomEntry{Room: agentproto.Room{
		ID: "room-1", Title: "Ledger", Mode: agentproto.RoomModeSplit,
		Members: []agentproto.RoomMember{{ID: "m1", Name: "Jade", Agent: "codex"}, {ID: "m2", Name: "Lyra", Agent: "codex"}, {ID: "m3", Name: "Orin", Agent: "claude"}},
		Tasks:   []agentproto.RoomTask{{ID: "t1", Title: "Parse rows"}, {ID: "t2", Title: "Sum totals"}},
	}}
	for i := range records {
		records[i].Seq = int64(i + 1)
		records[i].AtMs = int64(i+1) * 1000
	}
	e.Records = records
	return e
}

func rowTexts(rows []feedRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.text
	}
	return out
}

func say(author, text, to string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text, To: to}}
}

func finished(author, conclusion string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: conclusion}}
}

func joined(id, name string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: id, Name: name}}
}

func addTask(author, id, title string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: id, Title: title}}
}

func task(author, id, action string, ch agentproto.RoomTaskChange) agentproto.RoomRecord {
	ch.Task, ch.Action = id, action
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTask, Task: &ch}
}

func sameTexts(t *testing.T, rows []feedRow, want ...string) {
	t.Helper()
	if got := rowTexts(rows); !slices.Equal(got, want) {
		t.Fatalf("feed =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFeedFoldsJoinsAndNewsAboutTasksIntoOneLine(t *testing.T) {
	take, step, give := agentproto.RoomTaskTake, agentproto.RoomTaskStep, agentproto.RoomTaskGive
	e := testRoom(
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "Build a ledger"}},
		joined("m1", "Jade"), joined("m2", "Lyra"), joined("m3", "Orin"),
		addTask("m1", "t1", "Parse rows"),
		addTask("m1", "t2", "Sum totals"),
		addTask("m1", "t3", "Write tests"),
		say("m1", "That is the plan.", ""),
		// Whoever starts a task has it: that it was added or given goes
		// without saying, and a step breaks no line.
		addTask("m2", "t4", "Print the report"),
		task("m2", "t4", take, agentproto.RoomTaskChange{}),
		task("m2", "t4", step, agentproto.RoomTaskChange{Step: "Looking at the columns"}),
		task(agentproto.RoomAuthorKong, "t1", give, agentproto.RoomTaskChange{Member: "m1"}),
		task("m1", "t1", take, agentproto.RoomTaskChange{}),
		task(agentproto.RoomAuthorPerson, "t2", give, agentproto.RoomTaskChange{Member: "m3"}),
	)
	e.Tasks = append(e.Tasks, agentproto.RoomTask{ID: "t3", Title: "Write tests"}, agentproto.RoomTask{ID: "t4", Title: "Print the report"})
	rows := buildFeed(e, tx)
	sameTexts(t, rows,
		"Build a ledger",
		"Jade, Lyra and Orin joined",
		"Jade added 3 tasks",
		"That is the plan.",
		"Lyra started “Print the report” · Jade started “Parse rows” · “Sum totals” went to Orin",
	)
	if rows[0].kind != rowPerson || rows[1].kind != rowSystem {
		t.Fatalf("kinds = %v, %v: the person's goal stands on the right, joins in the middle", rows[0].kind, rows[1].kind)
	}
}

func TestFeedShowsTaskChangesAndLeavesOutWhatTheListCarries(t *testing.T) {
	kong, you := agentproto.RoomAuthorKong, agentproto.RoomAuthorPerson
	e := testRoom(
		task("m1", "t1", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		task("m1", "t1", agentproto.RoomTaskStep, agentproto.RoomTaskChange{Step: "Reading the CSV"}),
		task("m1", "t1", agentproto.RoomTaskAsk, agentproto.RoomTaskChange{Question: "Commas or tabs?"}),
		task(you, "t1", agentproto.RoomTaskAnswer, agentproto.RoomTaskChange{Answer: "Commas"}),
		task("m1", "t1", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Parsed."}),
		agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t1", Commit: "abc"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordCheck, Check: &agentproto.RoomCheck{Task: "t1", Command: "go test", Passed: true}},
		task(you, "t2", agentproto.RoomTaskGive, agentproto.RoomTaskChange{Member: "m2"}),
		task("m2", "t2", agentproto.RoomTaskDrop, agentproto.RoomTaskChange{Reason: "Needs the parser"}),
		agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordConflict, Conflict: &agentproto.RoomConflict{Task: "t2", Files: []string{"a.go", "b.go"}}},
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: you}},
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: false}},
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m3"}},
		finished("m3", "All good."),
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordBrought, Brought: &agentproto.RoomBrought{Commit: "abc", Files: []string{"a.go", "b.go"}}},
	)
	e.BaseBranch = "main"
	rows := buildFeed(e, tx)
	type row struct {
		kind rowKind
		text string
	}
	want := []row{
		{rowSystem, "Jade started “Parse rows”"},
		{rowQuestion, "Commas or tabs?"},
		{rowPerson, "Commas"},
		{rowTaskDone, "Parsed."},
		{rowSystem, "“Sum totals” went to Lyra"},
		{rowWarn, "Lyra put “Sum totals” back: Needs the parser"},
		{rowWarn, "“Sum totals” conflicts in a.go, b.go"},
		{rowSystem, "You paused the hive"},
		{rowSystem, "The hive goes on"},
		{rowSystem, "Orin reviews the work"},
		{rowFinished, "All good."},
		{rowSystem, "Merged into main · 2 files"},
	}
	if len(rows) != len(want) {
		t.Fatalf("feed = %q, want %d rows", rowTexts(rows), len(want))
	}
	for i, w := range want {
		if rows[i].kind != w.kind || rows[i].text != w.text {
			t.Errorf("row %d = %v %q, want %v %q", i, rows[i].kind, rows[i].text, w.kind, w.text)
		}
	}
}

// Everything anybody said stays where it was said, however many jobs came
// after it; only the latest conclusion carries the checks and changes.
func TestFeedKeepsEveryMessageInItsPlace(t *testing.T) {
	you := agentproto.RoomAuthorPerson
	rows := buildFeed(testRoom(
		say(you, "Is the parser safe?", ""),
		say("m1", "Quotes break it.", ""),
		finished("m3", "Not yet."),
		say(you, "Fix it", ""),
		say("m2", "On it.", ""),
		finished("m3", "Fixed."),
		say("m2", "I can go on.", ""),
	), tx)
	sameTexts(t, rows, "Is the parser safe?", "Quotes break it.", "Not yet.", "Fix it", "On it.", "Fixed.", "I can go on.")
	if rows[2].last || !rows[5].last {
		t.Fatalf("the checks and changes stand on the wrong conclusion: %v, %v", rows[2].last, rows[5].last)
	}
}

// Where each member answers alone, a result reads as that member's message,
// and who was handed what is left out.
func TestEachAnswersReadAsMessages(t *testing.T) {
	kong := agentproto.RoomAuthorKong
	e := testRoom(
		say(agentproto.RoomAuthorPerson, "JSON or SQLite?", ""),
		addTask(kong, "t1", "Jade's answer"),
		task(kong, "t1", agentproto.RoomTaskGive, agentproto.RoomTaskChange{Member: "m1"}),
		task("m1", "t1", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "JSON is fine."}),
		finished("m1", "Keep JSON."),
	)
	e.Mode = agentproto.RoomModeEach
	rows := buildFeed(e, tx)
	sameTexts(t, rows, "JSON or SQLite?", "JSON is fine.", "Keep JSON.")
	if rows[1].kind != rowMember || rows[1].author != "m1" {
		t.Fatalf("the answer is %+v, want Jade's message", rows[1])
	}
}

func TestMessagesSayWhoTheyAreFor(t *testing.T) {
	you, ask := agentproto.RoomAuthorPerson, agentproto.RoomTaskAsk
	e := testRoom(
		say("m1", "Take the totals", "m2"),
		say("m1", "请 @Lyra 看看 `@Lyra`", "m2"),
		say(you, "- one\n- two", "m3"),
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Anything else?", All: true}},
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "@everyone thanks", All: true}},
		say("m2", "Done.", you),
		// The opening message repeats the goal already shown.
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "goal", Opening: true}},
		task("m1", "t1", ask, agentproto.RoomTaskChange{Question: "Tabs?"}),
		task(you, "t1", agentproto.RoomTaskAnswer, agentproto.RoomTaskChange{Answer: "Yes"}),
		task("m1", "t1", ask, agentproto.RoomTaskChange{Question: "Quotes?"}),
		say("m2", "Still here.", ""),
		task(you, "t1", agentproto.RoomTaskAnswer, agentproto.RoomTaskChange{Answer: "No"}),
	)
	e.Tasks[0].Holder = "m1"
	var got []string
	for _, r := range buildFeed(e, tx) {
		got = append(got, r.show)
	}
	want := []string{
		"**@Lyra** Take the totals", "请 **@Lyra** 看看 `@Lyra`", "**@Orin**\n\n- one\n- two",
		"**@Everyone** Anything else?", "**@everyone** thanks", "Done.",
		"Tabs?", "Yes", "Quotes?", "Still here.", "**@Jade** No",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("shown =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOneMembersCloseMessagesStandTogether(t *testing.T) {
	rows := []feedRow{
		{kind: rowMember, author: "m1", atMs: 1},
		{kind: rowTaskDone, author: "m1", atMs: 60_000},
		{kind: rowMember, author: "m1", atMs: 60_000 + groupGap.Milliseconds()},
		{kind: rowMember, author: "m2", atMs: 61_000 + groupGap.Milliseconds()},
		{kind: rowSystem, author: "m2", atMs: 62_000 + groupGap.Milliseconds()},
		{kind: rowMember, author: "m2", atMs: 63_000 + groupGap.Milliseconds()},
	}
	want := []bool{true, false, false, false, false}
	for i, w := range want {
		if got := follows(rows[i], rows[i+1]); got != w {
			t.Errorf("row %d follows the one before: %v, want %v", i+1, got, w)
		}
	}
}

// What still goes on shows at the end of the chat, not in its history too.
func TestTheEndTellsWhatStillGoesOn(t *testing.T) {
	kong := agentproto.RoomAuthorKong
	trouble := func(clear bool) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m1", Why: "no quota", Clear: clear}}
	}
	e := testRoom(
		trouble(false), trouble(true), trouble(false),
		task(kong, "t2", agentproto.RoomTaskWait, agentproto.RoomTaskChange{}),
		agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: kong}},
	)
	v := &view{e: live.Just(e), tx: tx}
	all := rowTexts(buildFeed(e, tx))
	if got := rowTexts(v.shown(buildFeed(e, tx))); !slices.Equal(got, all) {
		t.Fatalf("with nothing going on, the history reads %q, want %q", got, all)
	}
	e.State, e.Members[0].Trouble, e.Tasks[1].State, e.Tasks[1].Waiting = agentproto.RoomStatePaused, "no quota", agentproto.RoomTaskOpen, true
	sameTexts(t, v.shown(buildFeed(e, tx)), all[0], all[1])
	e.State = agentproto.RoomStateEnded
	if got := v.shown(buildFeed(e, tx)); len(got) != len(all) {
		t.Fatalf("an ended hive leaves out %q", rowTexts(got))
	}
}

func TestWorkedForReadsInMinutes(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Minute: "1 min", 21*time.Minute + 50*time.Second: "21 min", 62 * time.Minute: "1 h 2 min"} {
		if got := workedFor(tx, d); got != want {
			t.Errorf("workedFor(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestFirstLineIsPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"Parsed rows into `Txn{Date, Amount}`.\n\nMore": "Parsed rows into Txn{Date, Amount}.",
		"## **Done**":        "Done",
		"- fixed the parser": "fixed the parser",
		"2. wrote the tests": "wrote the tests",
		"3 bugs fixed":       "3 bugs fixed",
		"2.5 seconds faster": "2.5 seconds faster",
	} {
		if got := firstLine(in); got != want {
			t.Errorf("firstLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestBotCardPreviewIsPlainWords checks the Bot card's conclusion preview:
// headings, marks, and link targets go; a conclusion that is only a heading
// still shows its words.
func TestBotCardPreviewIsPlainWords(t *testing.T) {
	cases := map[string]string{
		"Done. See [the PR](https://x/1).\n\n## Next\n\n- **Ship** `v2`": "Done. See the PR. Ship v2",
		"## All good": "All good",
		"one\ntwo":    "one two",
	}
	for in, want := range cases {
		if got := plainPreview(in); got != want {
			t.Errorf("plainPreview(%q) = %q, want %q", in, got, want)
		}
	}
}

// The chat's own agent was there before the room: only the others join.
func TestAMemberThePersonTookOutReadsPlainly(t *testing.T) {
	left := func(why string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: "m2", Why: why}}
	}
	e := testRoom(left(agentproto.RoomWhyRemoved.Text()), left(""), left("no quota"))
	sameTexts(t, buildFeed(e, tx), "You removed Lyra", "Lyra left", "Lyra left: no quota")
}

// TestAStuckMemberSaysSoOnce: it is tried again whenever the person speaks,
// which is no news until something about it changes.
func TestAStuckMemberSaysSoOnce(t *testing.T) {
	trouble := func(why string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m2", Why: why, Clear: why == ""}}
	}
	say := func(author, text string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text}}
	}
	until := func(at string) string {
		return agentproto.RoomWhyNoQuota.Text("usage limit reached, try again at " + at)
	}
	e := testRoom(
		trouble(until("18:00")), say(agentproto.RoomAuthorPerson, "And now?"), trouble(until("18:05")),
		trouble("the network is down"), trouble(""), trouble("the network is down"),
		say("m2", "Back."), trouble("the network is down"),
	)
	sameTexts(t, buildFeed(e, tx), "Lyra stopped: out of quota", "And now?", "Lyra stopped: the network is down", "Lyra is back at work",
		"Lyra stopped: the network is down", "Back.", "Lyra stopped: the network is down")
}

func TestChatsOwnAgentDoesNotJoin(t *testing.T) {
	e := testRoom(
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "Build a ledger"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m1", Name: "Jade", SessionID: "s-home"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m2", Name: "Lyra"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m3", Name: "Orin"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Hello all", All: true}},
	)
	e.Home = "s-home"
	rows := buildFeed(e, tx)
	if got := rowTexts(rows); len(got) != 3 || got[1] != "Lyra and Orin joined" {
		t.Fatalf("feed = %q", got)
	}
}

// buildFeed builds the feed of a room that grew out of a chat when it has a
// home, as the tests' rooms do.
func buildFeed(e *agentchat.RoomEntry, tx locales.Messages) []feedRow {
	return buildChatFeed(e, tx, e.Home != "")
}
