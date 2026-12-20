package room

import (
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

func TestFeedFoldsJoinsAndAddedTasksIntoOneLine(t *testing.T) {
	e := testRoom(
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "Build a ledger"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m1", Name: "Jade"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m2", Name: "Lyra"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m3", Name: "Orin"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Parse rows"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t2", Title: "Sum totals"}},
		agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t3", Title: "Write tests"}},
	)
	got := rowTexts(buildFeed(e, tx))
	want := []string{
		"Build a ledger",
		"Jade, Lyra and Orin joined",
		"Jade added tasks: Parse rows · Sum totals",
		"Lyra added tasks: Write tests",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("feed =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rows := buildFeed(e, tx)
	if rows[0].kind != rowPerson || rows[1].kind != rowSystem {
		t.Fatalf("kinds = %v, %v: the person's goal stands on the right, joins in the middle", rows[0].kind, rows[1].kind)
	}
}

func TestFeedShowsTaskChangesAndLeavesOutWhatCardsCarry(t *testing.T) {
	e := testRoom(
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskStep, Step: "Reading the CSV"}},
		// A step list without a line of its own shows on the Tasks card only.
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskStep, Steps: []agentproto.RoomStep{{Text: "a", State: agentproto.RoomStepDoing}}}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskAsk, Question: "Commas or tabs?"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskAnswer, Answer: "Commas"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "Parsed."}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t1", Commit: "abc"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordCheck, Check: &agentproto.RoomCheck{Task: "t1", Command: "go test", Passed: true}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskGive, Member: "m2"}},
		agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskDrop, Reason: "Needs the parser"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordConflict, Conflict: &agentproto.RoomConflict{Task: "t2", Files: []string{"a.go", "b.go"}}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorPerson}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: false}},
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m3"}},
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: "All good."}},
	)
	rows := buildFeed(e, tx)
	type row struct {
		kind rowKind
		text string
	}
	want := []row{
		{rowSystem, "Jade took Parse rows"},
		{rowStep, "Reading the CSV"},
		{rowQuestion, "Commas or tabs?"},
		{rowPerson, "Commas"},
		{rowTaskDone, "Parsed."},
		{rowSystem, "Sum totals went to Lyra"},
		{rowWarn, "Lyra put Sum totals back: Needs the parser"},
		{rowWarn, "Sum totals conflicts in a.go, b.go"},
		{rowSystem, "You paused the room"},
		{rowSystem, "The room goes on"},
		{rowSystem, "Orin reviews the work"},
		{rowFinished, "All good."},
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

func TestFeedMessagesKeepWhoTheyAreFor(t *testing.T) {
	e := testRoom(
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Lyra, take the totals", To: "m2"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Thanks"}},
		// The opening message repeats the goal already shown.
		agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "goal", Opening: true}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Lyra is back"}},
	)
	rows := buildFeed(e, tx)
	if len(rows) != 3 {
		t.Fatalf("feed = %q", rowTexts(rows))
	}
	if rows[0].kind != rowMember || rows[0].to != "m2" || rows[1].kind != rowPerson || rows[2].kind != rowSystem {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestSameGroupKeepsOneMembersCloseMessagesTogether(t *testing.T) {
	rows := []feedRow{
		{kind: rowMember, author: "m1", atMs: 0},
		{kind: rowStep, author: "m1", atMs: 60_000},
		{kind: rowMember, author: "m1", atMs: 60_000 + int64(groupGap/1e6)},
		{kind: rowMember, author: "m2", atMs: 1},
		{kind: rowSystem, author: "m2", atMs: 2},
		{kind: rowMember, author: "m2", atMs: 3},
	}
	want := []bool{false, true, false, false, false, false}
	for i, w := range want {
		if got := sameGroup(rows, i); got != w {
			t.Errorf("sameGroup(%d) = %v, want %v", i, got, w)
		}
	}
}

func TestMentionReadsALeadingName(t *testing.T) {
	v := &view{e: testRoom()}
	cases := []struct {
		draft, member, rest string
		ok                  bool
	}{
		{"@Jade fix it", "m1", "fix it", true},
		{"@jade, fix it", "m1", "fix it", true},
		{"  @Lyra:\nhello", "m2", "hello", true},
		{"@Jadeite hi", "", "@Jadeite hi", false},
		{"hello @Jade", "", "hello @Jade", false},
		{"@Nobody hi", "", "@Nobody hi", false},
	}
	for _, tc := range cases {
		m, rest, ok := v.mentioned(tc.draft)
		if ok != tc.ok || m.ID != tc.member || rest != tc.rest {
			t.Errorf("mentioned(%q) = %q %q %v, want %q %q %v", tc.draft, m.ID, rest, ok, tc.member, tc.rest, tc.ok)
		}
	}
}

func TestElapsedReadsAsAClock(t *testing.T) {
	for d, want := range map[int]string{0: "0:00", 42: "0:42", 725: "12:05", 3729: "1:02:09"} {
		if got := elapsed(timeSeconds(d)); got != want {
			t.Errorf("elapsed(%ds) = %q, want %q", d, got, want)
		}
	}
}

func timeSeconds(n int) time.Duration { return time.Duration(n) * time.Second }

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
