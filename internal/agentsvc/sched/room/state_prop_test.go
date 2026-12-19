//go:build !ios && !android

package room

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

var (
	genNames  = []string{"Jade", "Opal", "Amber", "Onyx", "Pearl"}
	genAgents = []string{"codex", "kimi", "gemini"}
	genPaths  = []string{"a", "a/b.go", "c", "./c/d", "e/../a", "f/", "."}
)

func pick(t *rapid.T, label string, options ...string) string {
	return rapid.SampledFrom(options).Draw(t, label)
}

func ids[T any](items []T, id func(T) string) []string {
	out := []string{"ghost"}
	for _, it := range items {
		out = append(out, id(it))
	}
	return out
}

// drawOpen draws a room's first record.
func drawOpen(t *rapid.T) agentproto.RoomRecord {
	o := &agentproto.RoomOpen{
		ProjectID: "proj",
		Title:     "Fix the timeout",
		Goal:      "Make the upload stop timing out",
		Mode:      pick(t, "mode", agentproto.RoomModeSplit, agentproto.RoomModeEach),
		Files:     pick(t, "files", agentproto.RoomFilesOwn, agentproto.RoomFilesShared),
	}
	if o.Files == agentproto.RoomFilesOwn {
		o.BaseBranch, o.Branch = "main", "kong/room/r1"
	}
	if rapid.Bool().Draw(t, "starters") {
		o.Starters = []string{"m1", "m2"}
	}
	return agentproto.RoomRecord{AtMs: 1000, Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: o}
}

// drawRecord draws a record for the room as it is now. Most are records the
// rules allow; the rest exercise the refusals.
func drawRecord(t *rapid.T, s *State, step int) agentproto.RoomRecord {
	v := s.View()
	members := ids(v.Members, func(m agentproto.RoomMember) string { return m.ID })
	tasks := ids(v.Tasks, func(t agentproto.RoomTask) string { return t.ID })
	authors := append([]string{agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong}, members...)
	var done []string
	for _, tk := range v.Tasks {
		if tk.State == agentproto.RoomTaskDone {
			done = append(done, tk.ID)
		}
	}
	rec := agentproto.RoomRecord{AtMs: 1000 + int64(step)*rapid.Int64Range(0, 3).Draw(t, "dt")}
	switch roll := rapid.IntRange(0, 99).Draw(t, "kind"); {
	case roll < 8:
		n := rapid.IntRange(0, len(genNames)-1).Draw(t, "member")
		rec.Kind = agentproto.RoomRecordMember
		rec.Author = pick(t, "author", authors...)
		rec.Member = &agentproto.RoomMember{
			ID:        "m" + strconv.Itoa(n+1),
			Name:      genNames[n],
			SessionID: "s" + strconv.Itoa(rapid.IntRange(1, len(genNames)).Draw(t, "session")),
			Agent:     pick(t, "agent", genAgents...),
			Model:     pick(t, "model", "", "gpt-5.5"),
		}
	case roll < 11:
		m := pick(t, "member", members...)
		rec.Kind = agentproto.RoomRecordMemberLeft
		rec.Author = pick(t, "author", agentproto.RoomAuthorKong, agentproto.RoomAuthorPerson, m)
		rec.MemberLeft = &agentproto.RoomMemberLeft{Member: m, Why: "removed"}
	case roll < 16:
		m := pick(t, "member", members...)
		rec.Kind = agentproto.RoomRecordTrouble
		rec.Author = pick(t, "author", agentproto.RoomAuthorKong, m)
		rec.Trouble = &agentproto.RoomTrouble{Member: m, Why: pick(t, "why", "", "out of reach"), Clear: rapid.Bool().Draw(t, "clear")}
	case roll < 28:
		rec.Kind = agentproto.RoomRecordSay
		rec.Author = pick(t, "author", authors...)
		rec.Say = &agentproto.RoomSay{
			Text:    pick(t, "text", "", "on it", "@Jade look at this"),
			To:      pick(t, "to", append([]string{""}, members...)...),
			Task:    pick(t, "task", append([]string{""}, tasks...)...),
			Opening: rapid.IntRange(0, 9).Draw(t, "opening") == 0,
		}
		if rapid.IntRange(0, 4).Draw(t, "file") == 0 {
			rec.Say.Files = []agentproto.RoomFile{{Name: "shot.png", Path: "files/shot.png", Kind: "image", Size: 42}}
		}
	case roll < 40:
		add := &agentproto.RoomTaskAdd{
			ID:      "t" + strconv.Itoa(rapid.IntRange(1, 8).Draw(t, "task")),
			Title:   pick(t, "title", "", "Fix timeout", "Add tests"),
			Details: "change the client",
			For:     pick(t, "for", append([]string{"", ""}, members...)...),
		}
		for _, n := range rapid.SliceOfN(rapid.SampledFrom(tasks), 0, 2).Draw(t, "needs") {
			add.Needs = append(add.Needs, n)
		}
		switch rapid.IntRange(0, 3).Draw(t, "changes") {
		case 0:
			add.ChangesNothing = true
		case 1:
			add.Changes = rapid.SliceOfN(rapid.SampledFrom(genPaths), 1, 3).Draw(t, "paths")
		}
		if rapid.Bool().Draw(t, "steps") {
			add.Steps = []string{"read", "change", "test"}
		}
		rec.Kind, rec.Author, rec.TaskAdd = agentproto.RoomRecordTaskAdd, pick(t, "author", authors...), add
	case roll < 75:
		task := pick(t, "task", tasks...)
		c := &agentproto.RoomTaskChange{Task: task, Action: pick(t, "action",
			agentproto.RoomTaskTake, agentproto.RoomTaskGive, agentproto.RoomTaskStep, agentproto.RoomTaskFinish,
			agentproto.RoomTaskDrop, agentproto.RoomTaskAsk, agentproto.RoomTaskAnswer, agentproto.RoomTaskWait,
			agentproto.RoomTaskNote, "bogus")}
		author := pick(t, "author", authors...)
		for _, tk := range v.Tasks {
			if tk.ID == task && tk.Holder != "" && rapid.IntRange(0, 3).Draw(t, "by_holder") > 0 {
				author = tk.Holder
			}
		}
		switch c.Action {
		case agentproto.RoomTaskTake:
			c.Member = pick(t, "member", "", author)
		case agentproto.RoomTaskGive:
			c.Member = pick(t, "member", members...)
		case agentproto.RoomTaskStep:
			c.Step = pick(t, "step", "", "running tests")
			if rapid.Bool().Draw(t, "plan") {
				c.Steps = []agentproto.RoomStep{{Text: "read", State: agentproto.RoomStepDone}, {Text: "change", State: pick(t, "state", agentproto.RoomStepDoing, "bogus")}}
			}
		case agentproto.RoomTaskFinish:
			c.Result = pick(t, "result", "", "Fixed: retries now back off\nDetails follow")
		case agentproto.RoomTaskDrop:
			c.Reason = pick(t, "reason", "", "stuck on a missing key")
		case agentproto.RoomTaskAsk:
			c.Question = pick(t, "question", "", "Which endpoint?")
			if rapid.Bool().Draw(t, "options") {
				c.Options = []string{"old", "new"}
			}
		case agentproto.RoomTaskAnswer:
			c.Answer = pick(t, "answer", "", "new")
		case agentproto.RoomTaskWait:
			c.Reason = "nobody could take it"
		case agentproto.RoomTaskNote:
			c.Note = pick(t, "note", "", "late result from Opal")
		}
		rec.Kind, rec.Author, rec.Task = agentproto.RoomRecordTask, author, c
	case roll < 83:
		task := pick(t, "task", append(done, tasks...)...)
		rec.Author = pick(t, "author", agentproto.RoomAuthorKong, agentproto.RoomAuthorKong, agentproto.RoomAuthorPerson)
		if rapid.IntRange(0, 2).Draw(t, "merge") > 0 {
			rec.Kind, rec.Merged = agentproto.RoomRecordMerged, &agentproto.RoomMerged{Task: task, Commit: pick(t, "commit", "", "abc123")}
		} else {
			rec.Kind, rec.Conflict = agentproto.RoomRecordConflict, &agentproto.RoomConflict{Task: task, Files: rapid.SliceOfN(rapid.SampledFrom(genPaths), 0, 2).Draw(t, "files")}
		}
	case roll < 88:
		rec.Kind, rec.Author = agentproto.RoomRecordCheck, pick(t, "author", agentproto.RoomAuthorKong, agentproto.RoomAuthorKong, "m1")
		rec.Check = &agentproto.RoomCheck{Task: pick(t, "task", tasks...), Member: pick(t, "member", members...), Command: pick(t, "command", "", "go test ./..."), Passed: rapid.Bool().Draw(t, "passed")}
	case roll < 92:
		rec.Kind, rec.Author = agentproto.RoomRecordPause, pick(t, "author", agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong, "m1")
		rec.Pause = &agentproto.RoomPause{On: rapid.Bool().Draw(t, "on"), By: pick(t, "by", "", "you", "kong"), Why: "stopped Jade"}
	case roll < 97:
		list := done
		if rapid.IntRange(0, 4).Draw(t, "wrong_list") == 0 {
			list = tasks[1:]
		}
		rec.Kind, rec.Author = agentproto.RoomRecordReview, pick(t, "author", agentproto.RoomAuthorKong, agentproto.RoomAuthorKong, "m1")
		rec.Review = &agentproto.RoomReview{Reviewer: pick(t, "reviewer", members...), Tasks: slices.Clone(list)}
	default:
		ended := rapid.IntRange(0, 9).Draw(t, "ended") == 0
		rec.Kind, rec.Author = agentproto.RoomRecordFinished, pick(t, "author", append([]string{agentproto.RoomAuthorKong, agentproto.RoomAuthorPerson, v.Reviewer}, members...)...)
		rec.Finished = &agentproto.RoomFinished{Ended: ended}
		if !ended {
			rec.Finished.Conclusion = pick(t, "conclusion", "", "The upload no longer times out.")
		}
	}
	if rapid.IntRange(0, 49).Draw(t, "malformed") == 0 {
		rec.Kind = pick(t, "wrong_kind", agentproto.RoomRecordSay, agentproto.RoomRecordPause, "bogus")
	}
	return rec
}

// drawRoom grows a room record by record. Every record the rules refuse must
// leave the room exactly as it was; the accepted ones form the room's log.
func drawRoom(t *rapid.T) (*State, []agentproto.RoomRecord) {
	s := NewState("r1")
	var log []agentproto.RoomRecord
	try := func(rec agentproto.RoomRecord) {
		rec.Seq = s.LastSeq() + 1
		before := s.View()
		if err := s.Apply(rec); err != nil {
			if after := s.View(); !reflect.DeepEqual(after, before) {
				t.Fatalf("refused %s record changed the room (%v):\n%+v\nwas\n%+v", rec.Kind, err, after, before)
			}
			return
		}
		log = append(log, rec)
		checkInvariants(t, s.View())
	}
	if rapid.IntRange(0, 9).Draw(t, "early") == 0 {
		try(drawRecord(t, s, 0))
	}
	try(drawOpen(t))
	for i := range rapid.IntRange(0, 150).Draw(t, "steps") {
		if rec, ok := drawLikely(t, s, i+1); ok && rapid.IntRange(0, 3).Draw(t, "likely") > 0 {
			try(rec)
		} else {
			try(drawRecord(t, s, i+1))
		}
	}
	return s, log
}

// drawLikely draws what a working room would do next: members join, tasks
// are added, taken, worked on, asked about, answered, finished, merged, and
// reviewed. It reports false when the room offers nothing to draw from.
func drawLikely(t *rapid.T, s *State, step int) (agentproto.RoomRecord, bool) {
	v := s.View()
	rec := agentproto.RoomRecord{AtMs: 1000 + int64(step)}
	var working []string
	for _, m := range v.Members {
		if !m.Left && m.Trouble == "" {
			working = append(working, m.ID)
		}
	}
	if len(working) < 2 || rapid.IntRange(0, 19).Draw(t, "join") == 0 {
		n := rapid.IntRange(0, len(genNames)-1).Draw(t, "member")
		rec.Kind, rec.Author = agentproto.RoomRecordMember, agentproto.RoomAuthorKong
		rec.Member = &agentproto.RoomMember{ID: "m" + strconv.Itoa(n+1), Name: genNames[n], SessionID: "s" + strconv.Itoa(n+1), Agent: pick(t, "agent", genAgents...)}
		return rec, true
	}
	open, allDone := 0, true
	for _, tk := range v.Tasks {
		if tk.State == agentproto.RoomTaskOpen {
			open++
		}
		if tk.State != agentproto.RoomTaskDone || (v.Files == agentproto.RoomFilesOwn && !tk.Merged) {
			allDone = false
		}
	}
	if open < 2 && len(v.Tasks) < 8 && rapid.IntRange(0, 2).Draw(t, "add") == 0 {
		add := &agentproto.RoomTaskAdd{ID: "t" + strconv.Itoa(len(v.Tasks)+1), Title: "Fix part " + strconv.Itoa(len(v.Tasks)+1)}
		if len(v.Tasks) > 0 && rapid.Bool().Draw(t, "needs") {
			add.Needs = []string{v.Tasks[rapid.IntRange(0, len(v.Tasks)-1).Draw(t, "need")].ID}
		}
		if rapid.Bool().Draw(t, "changes") {
			add.Changes = []string{pick(t, "path", genPaths[:5]...)}
		}
		rec.Kind, rec.Author, rec.TaskAdd = agentproto.RoomRecordTaskAdd, pick(t, "author", append([]string{agentproto.RoomAuthorPerson}, working...)...), add
		return rec, true
	}
	if allDone && len(v.Tasks) > 0 {
		switch v.State {
		case agentproto.RoomStateWorking:
			var list []string
			for _, tk := range v.Tasks {
				list = append(list, tk.ID)
			}
			rec.Kind, rec.Author = agentproto.RoomRecordReview, agentproto.RoomAuthorKong
			rec.Review = &agentproto.RoomReview{Reviewer: pick(t, "reviewer", working...), Tasks: list}
			return rec, true
		case agentproto.RoomStateReviewing:
			rec.Kind, rec.Author = agentproto.RoomRecordFinished, v.Reviewer
			rec.Finished = &agentproto.RoomFinished{Conclusion: "It holds together."}
			return rec, true
		case agentproto.RoomStateFinished, agentproto.RoomStatePaused:
			rec.Kind, rec.Author, rec.Say = agentproto.RoomRecordSay, agentproto.RoomAuthorPerson, &agentproto.RoomSay{Text: "One more thing"}
			return rec, true
		}
	}
	if len(v.Tasks) == 0 {
		return rec, false
	}
	tk := v.Tasks[rapid.IntRange(0, len(v.Tasks)-1).Draw(t, "task")]
	c := &agentproto.RoomTaskChange{Task: tk.ID}
	rec.Kind, rec.Task = agentproto.RoomRecordTask, c
	switch tk.State {
	case agentproto.RoomTaskOpen:
		member := pick(t, "member", working...)
		if tk.For != "" {
			member = tk.For
		}
		if rapid.IntRange(0, 4).Draw(t, "give") == 0 {
			rec.Author, c.Action, c.Member = agentproto.RoomAuthorPerson, agentproto.RoomTaskGive, member
		} else {
			rec.Author, c.Action = member, agentproto.RoomTaskTake
		}
	case agentproto.RoomTaskDoing:
		rec.Author = tk.Holder
		switch rapid.IntRange(0, 9).Draw(t, "work") {
		case 0:
			c.Action, c.Question, c.Options = agentproto.RoomTaskAsk, "Which endpoint?", []string{"old", "new"}
		case 1:
			c.Action, c.Reason = agentproto.RoomTaskDrop, "stuck"
		case 2, 3:
			c.Action, c.Step = agentproto.RoomTaskStep, "running tests"
			c.Steps = []agentproto.RoomStep{{Text: "change", State: agentproto.RoomStepDone}, {Text: "test", State: agentproto.RoomStepDoing}}
		case 4:
			rec.Kind, rec.Author, rec.Task = agentproto.RoomRecordCheck, agentproto.RoomAuthorKong, nil
			rec.Check = &agentproto.RoomCheck{Task: tk.ID, Member: tk.Holder, Command: "go test ./...", Passed: rapid.Bool().Draw(t, "passed"), Output: "FAIL"}
		case 5:
			rec.Kind, rec.Author, rec.Task = agentproto.RoomRecordTrouble, agentproto.RoomAuthorKong, nil
			rec.Trouble = &agentproto.RoomTrouble{Member: tk.Holder, Why: "out of reach"}
		default:
			c.Action, c.Result = agentproto.RoomTaskFinish, "Fixed part "+tk.ID
		}
	case agentproto.RoomTaskAsking:
		rec.Author, c.Action, c.Answer = agentproto.RoomAuthorPerson, agentproto.RoomTaskAnswer, "new"
	case agentproto.RoomTaskDone:
		if v.Files != agentproto.RoomFilesOwn || tk.Merged {
			return rec, false
		}
		rec.Author, rec.Task = agentproto.RoomAuthorKong, nil
		if rapid.IntRange(0, 4).Draw(t, "conflict") == 0 {
			rec.Kind, rec.Conflict = agentproto.RoomRecordConflict, &agentproto.RoomConflict{Task: tk.ID, Files: []string{"a/b.go"}}
		} else {
			rec.Kind, rec.Merged = agentproto.RoomRecordMerged, &agentproto.RoomMerged{Task: tk.ID, Commit: "c" + tk.ID}
		}
	}
	return rec, true
}

// checkInvariants holds after every record (docs/specs/hive.md 12).
func checkInvariants(t *rapid.T, r agentproto.Room) {
	members := map[string]agentproto.RoomMember{}
	names := map[string]bool{}
	for _, m := range r.Members {
		if _, dup := members[m.ID]; dup || names[m.Name] {
			t.Fatalf("member %s twice", m.ID)
		}
		members[m.ID], names[m.Name] = m, true
	}
	tasks := map[string]agentproto.RoomTask{}
	for _, tk := range r.Tasks {
		tasks[tk.ID] = tk
	}
	for _, tk := range r.Tasks {
		switch tk.State {
		case agentproto.RoomTaskOpen:
			if tk.Holder != "" {
				t.Fatalf("free task %s has holder %s", tk.ID, tk.Holder)
			}
		case agentproto.RoomTaskDoing, agentproto.RoomTaskAsking:
			m, ok := members[tk.Holder]
			if !ok || m.Left || m.Trouble != "" {
				t.Fatalf("task %s held by %q, who cannot work", tk.ID, tk.Holder)
			}
			if tk.State == agentproto.RoomTaskAsking && tk.Question == "" {
				t.Fatalf("task %s asks nothing", tk.ID)
			}
			for _, n := range tk.Needs {
				if d := tasks[n]; d.State != agentproto.RoomTaskDone || (r.Files == agentproto.RoomFilesOwn && !d.Merged) {
					t.Fatalf("task %s in progress before %s is in", tk.ID, n)
				}
			}
			if r.Files == agentproto.RoomFilesShared {
				for _, o := range r.Tasks {
					if o.ID != tk.ID && (o.State == agentproto.RoomTaskDoing || o.State == agentproto.RoomTaskAsking) && changesOverlap(&tk, &o) {
						t.Fatalf("tasks %s and %s change the same files at once", tk.ID, o.ID)
					}
				}
			}
		case agentproto.RoomTaskDone:
			if tk.Result == "" {
				t.Fatalf("done task %s has no result", tk.ID)
			}
			if _, ok := members[tk.Holder]; !ok {
				t.Fatalf("done task %s by unknown %q", tk.ID, tk.Holder)
			}
		default:
			t.Fatalf("task %s in state %q", tk.ID, tk.State)
		}
		if tk.Waiting && tk.State != agentproto.RoomTaskOpen {
			t.Fatalf("task %s waits while %s", tk.ID, tk.State)
		}
	}
	if r.State == agentproto.RoomStateReviewing {
		if m, ok := members[r.Reviewer]; !ok || m.Left || m.Trouble != "" {
			t.Fatalf("reviewer %q cannot review", r.Reviewer)
		}
		for _, tk := range r.Tasks {
			if tk.State != agentproto.RoomTaskDone {
				t.Fatalf("reviewing while %s is %s", tk.ID, tk.State)
			}
		}
	}
}

// TestProp_SameRecordsGiveTheSameRoom is Group 1's first check
// (docs/specs/hive.md 10): the same records always give the same room,
// whether applied one by one, replayed at once, read back from their stored
// rows, or carried over the wire.
func TestProp_SameRecordsGiveTheSameRoom(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		live, log := drawRoom(t)
		want := live.View()
		if again := live.View(); !reflect.DeepEqual(again, want) {
			t.Fatalf("two views of one room differ")
		}
		if live.LastSeq() != int64(len(log)) {
			t.Fatalf("last record %d, %d records", live.LastSeq(), len(log))
		}

		replayed, err := Replay("r1", log)
		if err != nil {
			t.Fatalf("replay: %v", err)
		}
		if got := replayed.View(); !reflect.DeepEqual(got, want) {
			t.Fatalf("replay differs:\n%+v\nlive\n%+v", got, want)
		}

		var stored, wire []agentproto.RoomRecord
		for _, rec := range log {
			row, err := EncodeRecord(rec)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			back, err := DecodeRecord(row)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			stored = append(stored, back)
			b, err := json.Marshal(rec)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var w agentproto.RoomRecord
			if err := json.Unmarshal(b, &w); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			wire = append(wire, w)
		}
		for name, recs := range map[string][]agentproto.RoomRecord{"stored rows": stored, "wire": wire} {
			got, err := Replay("r1", recs)
			if err != nil {
				t.Fatalf("replay from %s: %v", name, err)
			}
			if !reflect.DeepEqual(got.View(), want) {
				t.Fatalf("replay from %s differs:\n%+v\nlive\n%+v", name, got.View(), want)
			}
		}

		// A copy works on alone: what happens to it never reaches the original.
		if len(log) > 0 {
			c := live.Clone()
			_ = c.Apply(agentproto.RoomRecord{Seq: c.LastSeq() + 1, AtMs: 1 << 40, Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "copy"}})
			if !reflect.DeepEqual(live.View(), want) {
				t.Fatalf("a change to a copy reached the original")
			}
		}
	})
}

// TestProp_FailedBatchLeavesNoRecords is Group 1's second check
// (docs/specs/hive.md 10): a batch either lands whole, or leaves neither its
// records nor any change to the room behind, in memory or in kong.db.
func TestProp_FailedBatchLeavesNoRecords(t *testing.T) {
	db, err := kongdb.OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	run := 0
	rapid.Check(t, func(t *rapid.T) {
		run++
		id := fmt.Sprintf("room-%d", run)
		_, log := drawRoom(t)
		db.SetFailWritesForTest(false)

		s := NewState(id)
		for len(log) > 0 {
			n := rapid.IntRange(1, min(len(log), 6)).Draw(t, "batch")
			batch := slices.Clone(log[:n])
			before := s.View()
			failure := pick(t, "failure", "none", "none", "write", "refused")
			switch failure {
			case "write":
				db.SetFailWritesForTest(true)
			case "refused":
				at := rapid.IntRange(0, n).Draw(t, "at")
				bad := agentproto.RoomRecord{AtMs: 1, Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: "nope", Action: agentproto.RoomTaskNote, Note: "x"}}
				batch = slices.Insert(batch, at, bad)
			}
			next, numbered, err := Commit(db, s, batch)
			db.SetFailWritesForTest(false)
			if failure == "none" {
				if err != nil {
					t.Fatalf("commit: %v", err)
				}
				if len(numbered) != n || numbered[n-1].Seq != next.LastSeq() {
					t.Fatalf("numbered %d records ending at %d, room at %d", len(numbered), numbered[n-1].Seq, next.LastSeq())
				}
				s, log = next, log[n:]
			} else {
				if err == nil {
					t.Fatalf("a batch with a %s failure was stored", failure)
				}
				if next != s || numbered != nil || !reflect.DeepEqual(s.View(), before) {
					t.Fatalf("a failed batch changed the room")
				}
			}
			rows, err := db.LoadRoomRecords(id, 0, 0)
			if err != nil {
				t.Fatalf("load rows: %v", err)
			}
			if int64(len(rows)) != s.LastSeq() {
				t.Fatalf("%d records stored, room at %d", len(rows), s.LastSeq())
			}
			if s.LastSeq() > 0 {
				loaded, err := Load(db, id)
				if err != nil {
					t.Fatalf("load: %v", err)
				}
				if !reflect.DeepEqual(loaded.View(), s.View()) {
					t.Fatalf("stored room differs:\n%+v\nin memory\n%+v", loaded.View(), s.View())
				}
				rooms, err := db.ListRooms()
				if err != nil {
					t.Fatalf("list rooms: %v", err)
				}
				i := slices.IndexFunc(rooms, func(r kongdb.RoomRow) bool { return r.ID == id })
				if i < 0 {
					t.Fatalf("room %s has records but no summary", id)
				}
				if rooms[i] != s.summary() {
					t.Fatalf("stored summary %+v, want %+v", rooms[i], s.summary())
				}
			}
		}
	})
}
