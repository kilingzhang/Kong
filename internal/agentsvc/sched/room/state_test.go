//go:build !ios && !android

package room

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// roomScript applies records one by one and fails on the first surprise.
type roomScript struct {
	t *testing.T
	s *State
}

func newRoom(t *testing.T, files string) *roomScript {
	t.Helper()
	open := &agentproto.RoomOpen{ProjectID: "p", Title: "Fix uploads", Goal: "Uploads stop timing out", Mode: agentproto.RoomModeSplit, Files: files}
	if files == agentproto.RoomFilesOwn {
		open.BaseBranch, open.Branch = "main", "kong/room/r1"
	}
	r := &roomScript{t: t, s: NewState("r1")}
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordOpen, Open: open})
	for i, name := range []string{"Jade", "Opal"} {
		id := []string{"m1", "m2"}[i]
		r.ok(agentproto.RoomAuthorKong, agentproto.RoomRecord{Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{ID: id, Name: name, SessionID: "s" + id, Agent: "codex"}})
	}
	return r
}

func (r *roomScript) apply(author string, rec agentproto.RoomRecord) error {
	rec.Seq, rec.Author, rec.AtMs = r.s.LastSeq()+1, author, 1000+r.s.LastSeq()
	return r.s.Apply(rec)
}

func (r *roomScript) ok(author string, rec agentproto.RoomRecord) {
	r.t.Helper()
	if err := r.apply(author, rec); err != nil {
		r.t.Fatalf("%s %s: %v", author, rec.Kind, err)
	}
}

func (r *roomScript) refused(author string, rec agentproto.RoomRecord, want string) {
	r.t.Helper()
	err := r.apply(author, rec)
	if err == nil || !strings.Contains(err.Error(), want) {
		r.t.Fatalf("%s %s: got %v, want refusal containing %q", author, rec.Kind, err, want)
	}
}

func (r *roomScript) task(id string) agentproto.RoomTask {
	for _, t := range r.s.View().Tasks {
		if t.ID == id {
			return t
		}
	}
	r.t.Fatalf("no task %s", id)
	return agentproto.RoomTask{}
}

func add(id string, needs []string, changes ...string) agentproto.RoomRecord {
	return agentproto.RoomRecord{Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: id, Title: "Part " + id, Needs: needs, Changes: changes}}
}

func change(task, action string, set func(*agentproto.RoomTaskChange)) agentproto.RoomRecord {
	c := &agentproto.RoomTaskChange{Task: task, Action: action}
	if set != nil {
		set(c)
	}
	return agentproto.RoomRecord{Kind: agentproto.RoomRecordTask, Task: c}
}

func take(task string) agentproto.RoomRecord { return change(task, agentproto.RoomTaskTake, nil) }

func finish(task string) agentproto.RoomRecord {
	return change(task, agentproto.RoomTaskFinish, func(c *agentproto.RoomTaskChange) { c.Result = "Done: " + task })
}

func TestSharedFolderNeverRunsOverlappingTasks(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesShared)
	r.ok("m1", add("t1", nil, "src/upload"))
	r.ok("m1", add("t2", nil, "./src/upload/retry.go"))
	r.ok("m1", add("t3", nil, "docs"))
	r.ok("m1", add("t4", nil)) // names nothing: may change anything
	r.ok("m1", take("t1"))
	r.refused("m2", take("t2"), "changes the same files as t1")
	r.refused("m2", take("t4"), "changes the same files as t1")
	r.ok("m2", take("t3"))
	r.ok("m1", finish("t1"))
	r.ok("m1", take("t2"))
}

func TestOwnCopiesStartFromMergedWork(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesOwn)
	r.ok("m1", add("t1", nil))
	r.ok("m1", add("t2", []string{"t1"}))
	r.ok("m1", take("t1"))
	r.refused("m2", take("t2"), "needs t1 first")
	r.ok("m1", finish("t1"))
	r.refused("m2", take("t2"), "needs t1 first") // done but not merged yet
	r.ok(agentproto.RoomAuthorKong, agentproto.RoomRecord{Kind: agentproto.RoomRecordConflict, Conflict: &agentproto.RoomConflict{Task: "t1", Files: []string{"a.go"}}})
	if got := r.task("t1"); got.State != agentproto.RoomTaskDoing || got.Holder != "m1" || got.Conflicts[0] != "a.go" {
		t.Fatalf("a conflict goes back to its holder: %+v", got)
	}
	r.ok("m1", finish("t1"))
	r.ok(agentproto.RoomAuthorKong, agentproto.RoomRecord{Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t1", Commit: "abc"}})
	r.ok("m2", take("t2"))
}

func TestMembersKeepNoTasksWhenTheyStop(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesShared)
	r.ok("m1", add("t1", nil))
	r.ok("m1", take("t1"))
	left := agentproto.RoomRecord{Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: "m1", Why: "removed"}}
	r.refused(agentproto.RoomAuthorPerson, left, "still holds t1")
	trouble := agentproto.RoomRecord{Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m1", Why: "out of reach"}}
	r.refused(agentproto.RoomAuthorKong, trouble, "still holds t1")
	r.ok(agentproto.RoomAuthorKong, change("t1", agentproto.RoomTaskDrop, func(c *agentproto.RoomTaskChange) { c.Reason = "Jade is out of reach" }))
	r.ok(agentproto.RoomAuthorKong, trouble)
	r.refused("m1", take("t1"), "cannot take work now")
	r.ok("m2", take("t1"))
}

func TestThePersonSpeakingSetsTheRoomGoing(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesShared)
	r.ok("m1", add("t1", nil))
	r.ok(agentproto.RoomAuthorKong, change("t1", agentproto.RoomTaskWait, func(c *agentproto.RoomTaskChange) { c.Reason = "nobody could take it" }))
	r.ok(agentproto.RoomAuthorKong, agentproto.RoomRecord{Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m2", Why: "gave up"}})
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: "you", Why: "stopped Jade"}})
	if got := r.s.View().State; got != agentproto.RoomStatePaused {
		t.Fatalf("state %s, want paused", got)
	}
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Try the new endpoint"}})
	v := r.s.View()
	if v.State != agentproto.RoomStateWorking || v.Members[1].Trouble != "" || v.Tasks[0].Waiting {
		t.Fatalf("after the person spoke: state %s, Opal trouble %q, t1 waiting %v", v.State, v.Members[1].Trouble, v.Tasks[0].Waiting)
	}
}

func TestReviewAndFinish(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesShared)
	r.ok("m1", add("t1", nil))
	review := agentproto.RoomRecord{Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m2", Tasks: []string{"t1"}}}
	r.refused(agentproto.RoomAuthorKong, review, "t1 is not done")
	r.ok("m1", take("t1"))
	r.ok("m1", finish("t1"))
	r.ok(agentproto.RoomAuthorKong, review)
	// New work starts the review over.
	r.ok(agentproto.RoomAuthorPerson, add("t2", nil))
	if v := r.s.View(); v.State != agentproto.RoomStateWorking || v.Reviewer != "" {
		t.Fatalf("a task added during the review: state %s, reviewer %q", v.State, v.Reviewer)
	}
	r.ok("m2", take("t2"))
	r.ok("m2", finish("t2"))
	review.Review.Tasks = []string{"t1", "t2"}
	review.Review.Reviewer = "m1" // the organizer picks the reviewer; the rules take any member that can work
	r.ok(agentproto.RoomAuthorKong, review)
	r.refused("m2", agentproto.RoomRecord{Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: "ok"}}, "not the reviewer")
	r.ok("m1", agentproto.RoomRecord{Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: "Uploads no longer time out."}})
	v := r.s.View()
	if v.State != agentproto.RoomStateFinished || v.Members[0].Done != 1 || v.Members[1].Done != 1 {
		t.Fatalf("finished room: state %s, done %d/%d", v.State, v.Members[0].Done, v.Members[1].Done)
	}
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Ended: true}})
	r.refused(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "hi"}}, "ended")
}

// TestAWordToThePersonLeavesTheRoomWaiting checks AskedBy: a member's word
// to the person is the room's last record, and anything after it, the
// person's answer too, ends the wait.
func TestAWordToThePersonLeavesTheRoomWaiting(t *testing.T) {
	r := newRoom(t, agentproto.RoomFilesShared)
	say := func(to, text string) agentproto.RoomRecord {
		return agentproto.RoomRecord{Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: text, To: to}}
	}
	r.ok("m1", say(agentproto.RoomAuthorPerson, "Which letters mark the priorities?"))
	if got := r.s.View().AskedBy; got != "m1" {
		t.Fatalf("AskedBy = %q after a word to the person, want m1", got)
	}
	// Pausing and going on answer nothing: the question stands.
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorPerson}})
	r.ok(agentproto.RoomAuthorPerson, agentproto.RoomRecord{Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{By: agentproto.RoomAuthorPerson}})
	if got := r.s.View().AskedBy; got != "m1" {
		t.Fatalf("AskedBy = %q after a pause and going on, want m1", got)
	}
	r.ok(agentproto.RoomAuthorPerson, say("m1", "H, N and L."))
	if got := r.s.View().AskedBy; got != "" {
		t.Fatalf("AskedBy = %q after the answer", got)
	}
	r.ok("m2", say("m1", "I'll take the list output."))
	if got := r.s.View().AskedBy; got != "" {
		t.Fatalf("AskedBy = %q after a word between members", got)
	}
	r.ok("m2", say("", "Should the list count from 0 or from 1?"))
	if got := r.s.View().AskedBy; got != "m2" {
		t.Fatalf("AskedBy = %q after a word to everybody, want m2", got)
	}
}
