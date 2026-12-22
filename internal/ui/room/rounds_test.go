package room

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func say(author, text, to string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text, To: to}}
}

func finished(author, conclusion string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: conclusion}}
}

func TestRoundsFoldEarlierConclusionsAndKeepTheLatestOpen(t *testing.T) {
	you := agentproto.RoomAuthorPerson
	e := testRoom(
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "Is the parser safe?"}},
		say("m1", "Rows with quotes break it.", ""),
		say("m2", "Agreed, and blank lines too.", you),
		say("m1", "@Lyra check the quotes case", "m2"),
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m3"}},
		finished("m3", "Not yet: quotes and blank lines break it."),
		say(you, "What should we fix first?", ""),
		say("m1", "Quotes.", ""),
		say("m2", "Quotes, then blank lines.", ""),
		finished("m3", "Fix quotes first.\nThen blank lines."),
		say("m1", "I can start now.", ""),
		say(you, "Go ahead.", ""),
		say("m1", "On it.", ""),
	)
	rows := foldRounds(buildFeed(e, tx))
	var kinds []rowKind
	for _, r := range rows {
		kinds = append(kinds, r.kind)
	}
	want := []rowKind{rowRound, rowPerson, rowFinished, rowMember, rowPerson, rowMember}
	if len(kinds) != len(want) {
		t.Fatalf("rows = %v (%q), want kinds %v", kinds, rowTexts(rows), want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("row %d is %v, want %v; rows %q", i, kinds[i], want[i], rowTexts(rows))
		}
	}

	// The earlier round is one line: the question, the conclusion's start,
	// and everything else inside it.
	round := rows[0]
	if round.text != "Is the parser safe?" || round.summary != "Not yet: quotes and blank lines break it." || len(round.answers) != 2 {
		t.Fatalf("folded round = %q / %q, %d answers", round.text, round.summary, len(round.answers))
	}
	if inner := round.inner; len(inner) != 2 || inner[1].kind != rowFinished || len(inner[1].work) != 1 {
		t.Fatalf("the folded round opens to %q", rowTexts(round.inner))
	}

	// The latest conclusion carries its answers and the room's actions;
	// what came after it stays in sight.
	fin := rows[2]
	if !fin.last || len(fin.answers) != 2 || fin.answers[0].text != "Quotes." || len(fin.work) != 0 {
		t.Fatalf("latest conclusion: last=%v answers=%q work=%q", fin.last, rowTexts(fin.answers), rowTexts(fin.work))
	}
	if rows[3].text != "I can start now." {
		t.Fatalf("what came after the conclusion reads %q", rows[3].text)
	}
	if rows[0].last {
		t.Fatal("an earlier conclusion offers the room's actions")
	}
}

func TestRoundThatWorkedKeepsItsWorkTogether(t *testing.T) {
	you := agentproto.RoomAuthorPerson
	e := testRoom(
		say(you, "Build it", ""),
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Parse rows"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskTake}},
		say("m1", "Parsing done.", ""),
		finished("m2", "Built."),
	)
	rows := foldRounds(buildFeed(e, tx))
	if len(rows) != 2 || rows[1].kind != rowFinished {
		t.Fatalf("rows = %q", rowTexts(rows))
	}
	if fin := rows[1]; len(fin.answers) != 0 || len(fin.work) != 3 || fin.tasks != 1 {
		t.Fatalf("a round that worked: answers=%q work=%q tasks=%d", rowTexts(fin.answers), rowTexts(fin.work), fin.tasks)
	}
}

func TestRoundWithNoConclusionShowsAsItGoes(t *testing.T) {
	e := testRoom(
		say(agentproto.RoomAuthorPerson, "Build it", ""),
		say("m1", "Starting.", ""),
		say("m2", "Me too.", ""),
	)
	rows := foldRounds(buildFeed(e, tx))
	if got := strings.Join(rowTexts(rows), "|"); got != "Build it|Starting.|Me too." {
		t.Fatalf("rows = %q", got)
	}
}

func TestPreviewEndsAtALineOrSentence(t *testing.T) {
	short := "One line."
	if head, hidden := preview(short, 5, 40); head != short || hidden != 0 {
		t.Fatalf("a short text previews as %q, %d hidden", head, hidden)
	}

	long := "The point first.\n\nSecond part.\n\n- one\n- two\n\nThird part.\n\nFourth part."
	head, hidden := preview(long, 3, 40)
	if head != "The point first.\n\nSecond part." || hidden != 3 {
		t.Fatalf("preview = %q, %d hidden", head, hidden)
	}

	// One long paragraph ends at its last sentence that fits.
	para := strings.Repeat("A sentence here. ", 20)
	head, hidden = preview(para, 2, 40)
	if !strings.HasSuffix(head, ".") || textWidth(head) > 80 || hidden != 1 {
		t.Fatalf("paragraph preview = %q (%v wide), %d hidden", head, textWidth(head), hidden)
	}

	// A dot inside a word or number ends no sentence.
	head, _ = preview("Ship plugin 2.0 with main.go today and more words after it to cut", 1, 20)
	if strings.HasSuffix(head, "2.") || strings.HasSuffix(head, "main.") {
		t.Fatalf("cut inside a word: %q", head)
	}

	// With no sentence end, the first line is cut with an ellipsis, and an
	// open code span is closed.
	head, _ = preview("`"+strings.Repeat("x", 400), 1, 20)
	if !strings.HasSuffix(head, "`…") {
		t.Fatalf("hard cut = %q", head)
	}

	// A code block cut short is closed.
	code := "Run this:\n```\n" + strings.Repeat("line\n", 20) + "```\nDone."
	head, _ = preview(code, 4, 40)
	if strings.Count(head, "```") != 2 {
		t.Fatalf("code preview leaves the block open: %q", head)
	}
}

func TestLeadingMentionDropsOnlyTheName(t *testing.T) {
	for _, tc := range []struct{ text, name, want string }{
		{"@Jade the parser is in", "Jade", "the parser is in"},
		{"@Jade, the parser is in", "Jade", "the parser is in"},
		{"@Jadeite the parser is in", "Jade", "@Jadeite the parser is in"},
		{"Hi @Jade", "Jade", "Hi @Jade"},
		{"@Jade", "", "@Jade"},
	} {
		if got := leadingMention(tc.text, tc.name); got != tc.want {
			t.Errorf("leadingMention(%q, %q) = %q, want %q", tc.text, tc.name, got, tc.want)
		}
	}
}

// A word to one member after a conclusion starts a round of its own: the
// next conclusion never folds the earlier one or that word away.
func TestWordAfterAConclusionStartsItsOwnRound(t *testing.T) {
	you := agentproto.RoomAuthorPerson
	e := testRoom(
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Any risks left?", All: true}},
		say("m1", "Ordering.", ""),
		say("m2", "Parsing.", ""),
		finished("m2", "Two risks: ordering and parsing."),
		say(you, "Altair, add a README example.", "m3"),
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t3", Title: "README example"}},
		agentproto.RoomRecord{Author: "m3", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t3", Action: agentproto.RoomTaskTake}},
		finished("m2", "The README example matches."),
	)
	rows := foldRounds(buildFeed(e, tx))
	var kinds []rowKind
	for _, r := range rows {
		kinds = append(kinds, r.kind)
	}
	want := []rowKind{rowRound, rowPerson, rowFinished}
	if len(kinds) != len(want) {
		t.Fatalf("rows = %v (%q), want kinds %v", kinds, rowTexts(rows), want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("row %d is %v, want %v; rows %q", i, kinds[i], want[i], rowTexts(rows))
		}
	}
	if rows[0].summary != "Two risks: ordering and parsing." || len(rows[0].answers) != 2 {
		t.Fatalf("the earlier round reads %q with %d answers", rows[0].summary, len(rows[0].answers))
	}
	if rows[1].text != "Altair, add a README example." || rows[2].text != "The README example matches." {
		t.Fatalf("the latest round reads %q", rowTexts(rows[1:]))
	}
}

func TestCheckChipsShowEachCommandsLatestRun(t *testing.T) {
	got := latestRuns([]agentproto.RoomCheck{
		{Command: "go test ./...", Passed: false},
		{Command: "go vet ./...", Passed: true},
		{Command: "go test ./... ", Passed: true},
	})
	if len(got) != 2 || got[0].Command != "go test ./... " || !got[0].Passed || got[1].Command != "go vet ./..." {
		t.Fatalf("latest runs = %+v", got)
	}
}

// Where each member answers alone, their results are the answers the
// conclusion gathers, not work folded away.
func TestEachAnswersGatherUnderTheConclusion(t *testing.T) {
	you := agentproto.RoomAuthorPerson
	e := testRoom(
		agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Goal: "JSON or SQLite?", Mode: agentproto.RoomModeEach}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m1", Name: "Jade", Agent: "codex"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: "m2", Name: "Lyra", Agent: "codex"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Jade's answer", For: "m1"}},
		agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskGive, Member: "m1"}},
		agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t1", Action: agentproto.RoomTaskFinish, Result: "JSON is fine."}},
		agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskFinish, Result: "Keep JSON."}},
		finished("m1", "Keep JSON."),
	)
	e.Mode = agentproto.RoomModeEach
	rows := foldRounds(buildFeed(e, tx))
	// Who joined stays in sight: a fold with no task and no message in it
	// would only say "0 tasks · 0 messages".
	if len(rows) != 3 || rows[1].kind != rowSystem || rows[2].kind != rowFinished {
		t.Fatalf("rows = %q", rowTexts(rows))
	}
	if fin := rows[2]; len(fin.answers) != 2 || len(fin.work) != 0 {
		t.Fatalf("conclusion gathers %q, folds %q", rowTexts(fin.answers), rowTexts(fin.work))
	}
}
