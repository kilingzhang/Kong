//go:build !ios && !android

package room

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Task rules: how task, merge, conflict, check and review records change a
// room. State in state.go applies them.

// --- Tasks ---

func (s *State) task(id string) (*agentproto.RoomTask, bool) {
	i, ok := s.taskIdx[id]
	if !ok {
		return nil, false
	}
	return &s.tasks[i], true
}

func (s *State) applyTaskAdd(seq int64, author string, a agentproto.RoomTaskAdd) error {
	if !s.isActor(author) {
		return fmt.Errorf("%s is not in the room", author)
	}
	if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Title) == "" {
		return errors.New("a task needs an id and a title")
	}
	if _, dup := s.taskIdx[a.ID]; dup {
		return fmt.Errorf("task %s already exists", a.ID)
	}
	seen := map[string]bool{}
	for _, n := range a.Needs {
		if _, ok := s.taskIdx[n]; !ok {
			return fmt.Errorf("task %s needs %s, which does not exist", a.ID, n)
		}
		if seen[n] {
			return fmt.Errorf("task %s needs %s twice", a.ID, n)
		}
		seen[n] = true
	}
	if a.For != "" && !s.present(a.For) {
		return fmt.Errorf("%s is not in the room", a.For)
	}
	if a.ChangesNothing && len(a.Changes) > 0 {
		return errors.New("a task changes nothing or lists what it changes, not both")
	}
	changes, err := cleanPaths(a.Changes)
	if err != nil {
		return err
	}
	t := agentproto.RoomTask{
		ID:             a.ID,
		Title:          a.Title,
		Details:        a.Details,
		Needs:          nilIfEmpty(slices.Clone(a.Needs)),
		For:            a.For,
		Changes:        changes,
		ChangesNothing: a.ChangesNothing,
		State:          agentproto.RoomTaskOpen,
		AddedBy:        author,
		AddedSeq:       seq,
		ChangedSeq:     seq,
	}
	for _, st := range a.Steps {
		if strings.TrimSpace(st) == "" {
			return errors.New("a step needs text")
		}
		t.Steps = append(t.Steps, agentproto.RoomStep{Text: st, State: agentproto.RoomStepPending})
	}
	s.taskIdx[t.ID] = len(s.tasks)
	s.tasks = append(s.tasks, t)
	// New work starts the review over and takes a finished room up again.
	if s.phase == phaseReviewing || s.phase == phaseFinished {
		s.phase, s.reviewer, s.checks = phaseWorking, "", nil
	}
	return nil
}

// needsMet reports whether every task t needs is done and, with own copies,
// merged into the room branch, so t starts from their results.
func (s *State) needsMet(t *agentproto.RoomTask) bool {
	for _, n := range t.Needs {
		d, _ := s.task(n)
		if d.State != agentproto.RoomTaskDone {
			return false
		}
		if s.open.Files == agentproto.RoomFilesOwn && !d.Merged {
			return false
		}
	}
	return true
}

// overlapping returns a task in progress whose changes overlap t's, in a
// shared folder.
func (s *State) overlapping(t *agentproto.RoomTask) (string, bool) {
	if s.open.Files != agentproto.RoomFilesShared {
		return "", false
	}
	for _, o := range s.tasks {
		if o.ID == t.ID || (o.State != agentproto.RoomTaskDoing && o.State != agentproto.RoomTaskAsking) {
			continue
		}
		if changesOverlap(t, &o) {
			return o.ID, true
		}
	}
	return "", false
}

func changesOverlap(a, b *agentproto.RoomTask) bool {
	if a.ChangesNothing || b.ChangesNothing {
		return false
	}
	if len(a.Changes) == 0 || len(b.Changes) == 0 {
		return true
	}
	for _, x := range a.Changes {
		for _, y := range b.Changes {
			if x == y || x == "." || y == "." || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

// cleanPaths turns the files and folders a task changes into clean relative
// paths, so two ways of writing one path compare equal.
func cleanPaths(in []string) ([]string, error) {
	var out []string
	for _, p := range in {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		if p == "" {
			return nil, errors.New("an empty path in changes")
		}
		c := path.Clean(p)
		if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") {
			return nil, fmt.Errorf("%s is not inside the project", p)
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out, nil
}

// startable checks that a free task may start now with member.
func (s *State) startable(t *agentproto.RoomTask, member string) error {
	if t.State != agentproto.RoomTaskOpen {
		if t.Holder != "" {
			return fmt.Errorf("%s is not free: %s holds it", t.ID, t.Holder)
		}
		return fmt.Errorf("%s is not free", t.ID)
	}
	if !s.canWork(member) {
		return fmt.Errorf("%s cannot take work now", member)
	}
	if !s.needsMet(t) {
		return fmt.Errorf("%s needs %s first", t.ID, strings.Join(t.Needs, ", "))
	}
	if other, ok := s.overlapping(t); ok {
		return fmt.Errorf("%s changes the same files as %s, which is in progress", t.ID, other)
	}
	return nil
}

func (s *State) applyTask(seq int64, author string, c agentproto.RoomTaskChange) error {
	t, ok := s.task(c.Task)
	if !ok {
		return fmt.Errorf("no task %s", c.Task)
	}
	held := t.State == agentproto.RoomTaskDoing || t.State == agentproto.RoomTaskAsking
	byHolder := held && author == t.Holder
	switch c.Action {
	case agentproto.RoomTaskTake:
		member := c.Member
		if member == "" {
			member = author
		}
		if member != author {
			return errors.New("a member takes a task only for itself")
		}
		if t.For != "" && t.For != member {
			return fmt.Errorf("%s is for %s", t.ID, t.For)
		}
		if err := s.startable(t, member); err != nil {
			return err
		}
		start(t, member)
	case agentproto.RoomTaskGive:
		if author != agentproto.RoomAuthorPerson && author != agentproto.RoomAuthorKong {
			return errors.New("only the person or Kong gives a task to a member")
		}
		if err := s.startable(t, c.Member); err != nil {
			return err
		}
		if t.For != "" && t.For != c.Member {
			t.For = ""
		}
		start(t, c.Member)
	case agentproto.RoomTaskStep:
		if t.State != agentproto.RoomTaskDoing || !byHolder {
			return fmt.Errorf("only %s's holder reports its steps while working on it", t.ID)
		}
		if c.Steps == nil && strings.TrimSpace(c.Step) == "" {
			return errors.New("no step to report")
		}
		if c.Steps != nil {
			for _, st := range c.Steps {
				if strings.TrimSpace(st.Text) == "" {
					return errors.New("a step needs text")
				}
				if st.State != agentproto.RoomStepPending && st.State != agentproto.RoomStepDoing && st.State != agentproto.RoomStepDone {
					return fmt.Errorf("unknown step state %q", st.State)
				}
			}
			t.Steps = nilIfEmpty(slices.Clone(c.Steps))
		}
		if strings.TrimSpace(c.Step) != "" {
			t.Step = c.Step
		}
	case agentproto.RoomTaskFinish:
		if t.State != agentproto.RoomTaskDoing || !byHolder {
			return fmt.Errorf("only %s's holder finishes it", t.ID)
		}
		if strings.TrimSpace(c.Result) == "" {
			return errors.New("a finished task needs a result")
		}
		t.State, t.Result, t.Step = agentproto.RoomTaskDone, c.Result, ""
		t.Conflicts, t.Merged, t.Commit = nil, false, ""
		if s.open.Files == agentproto.RoomFilesOwn {
			t.Changed = nil // the merge says what it changed
		}
	case agentproto.RoomTaskDrop:
		if !held {
			return fmt.Errorf("%s is not held", t.ID)
		}
		if !byHolder && author != agentproto.RoomAuthorPerson && author != agentproto.RoomAuthorKong {
			return fmt.Errorf("%s holds %s", t.Holder, t.ID)
		}
		if strings.TrimSpace(c.Reason) == "" {
			return errors.New("giving a task back needs a reason")
		}
		t.State, t.Holder, t.Step, t.Reason = agentproto.RoomTaskOpen, "", "", c.Reason
		t.Question, t.Options = "", nil
	case agentproto.RoomTaskAsk:
		if t.State != agentproto.RoomTaskDoing || !byHolder {
			return fmt.Errorf("only %s's holder asks about it", t.ID)
		}
		if strings.TrimSpace(c.Question) == "" {
			return errors.New("an ask needs a question")
		}
		t.State, t.Question, t.Options, t.Answer = agentproto.RoomTaskAsking, c.Question, nilIfEmpty(slices.Clone(c.Options)), ""
	case agentproto.RoomTaskAnswer:
		if author != agentproto.RoomAuthorPerson {
			return errors.New("only the person answers")
		}
		if t.State != agentproto.RoomTaskAsking {
			return fmt.Errorf("%s asks nothing", t.ID)
		}
		if strings.TrimSpace(c.Answer) == "" {
			return errors.New("an empty answer")
		}
		t.State, t.Answer, t.Question, t.Options = agentproto.RoomTaskDoing, c.Answer, "", nil
	case agentproto.RoomTaskWait:
		if author != agentproto.RoomAuthorKong {
			return errors.New("only Kong stops at a task")
		}
		if t.State != agentproto.RoomTaskOpen || t.Waiting {
			return fmt.Errorf("%s is not a free task", t.ID)
		}
		t.Waiting, t.Reason = true, c.Reason
	case agentproto.RoomTaskNote:
		if author != agentproto.RoomAuthorKong {
			return errors.New("only Kong adds notes")
		}
		if strings.TrimSpace(c.Note) == "" {
			return errors.New("an empty note")
		}
		t.Notes = append(t.Notes, c.Note)
	case agentproto.RoomTaskChanged:
		if author != agentproto.RoomAuthorKong {
			return errors.New("only Kong records what a task changed")
		}
		if s.open.Files != agentproto.RoomFilesShared {
			return errors.New("with own copies, a task's merge says what it changed")
		}
		files, err := cleanPaths(c.Files)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return errors.New("no files")
		}
		t.Changed = mergePaths(t.Changed, files)
	default:
		return fmt.Errorf("unknown task action %q", c.Action)
	}
	t.ChangedSeq = seq
	return nil
}

func start(t *agentproto.RoomTask, member string) {
	t.State, t.Holder, t.Waiting = agentproto.RoomTaskDoing, member, false
	t.Reason, t.Step, t.Question, t.Options, t.Answer = "", "", "", nil, ""
}

func (s *State) applyMerged(seq int64, author string, m agentproto.RoomMerged) error {
	if author != agentproto.RoomAuthorKong {
		return errors.New("only Kong merges")
	}
	if s.open.Files != agentproto.RoomFilesOwn {
		return errors.New("a shared folder has nothing to merge")
	}
	t, ok := s.task(m.Task)
	if !ok {
		return fmt.Errorf("no task %s", m.Task)
	}
	if t.State != agentproto.RoomTaskDone || t.Merged {
		return fmt.Errorf("%s has no finished work to merge", t.ID)
	}
	files, err := cleanPaths(m.Files)
	if err != nil {
		return err
	}
	t.Merged, t.Commit, t.Changed, t.ChangedSeq = true, m.Commit, files, seq
	return nil
}

// applyConflict gives a task whose work did not merge back to its holder, or
// back to the list when its holder cannot go on.
func (s *State) applyConflict(seq int64, author string, c agentproto.RoomConflict) error {
	if author != agentproto.RoomAuthorKong {
		return errors.New("only Kong merges")
	}
	if s.open.Files != agentproto.RoomFilesOwn {
		return errors.New("a shared folder has nothing to merge")
	}
	t, ok := s.task(c.Task)
	if !ok {
		return fmt.Errorf("no task %s", c.Task)
	}
	if t.State != agentproto.RoomTaskDone || t.Merged {
		return fmt.Errorf("%s has no finished work to merge", t.ID)
	}
	if len(c.Files) == 0 {
		return errors.New("a conflict lists its files")
	}
	files, err := cleanPaths(c.Files)
	if err != nil {
		return err
	}
	t.Conflicts, t.Result = files, ""
	if s.canWork(t.Holder) {
		t.State = agentproto.RoomTaskDoing
	} else {
		t.State, t.Holder, t.Reason = agentproto.RoomTaskOpen, "", "its work did not merge"
	}
	t.ChangedSeq = seq
	// Work that has to be redone takes the room out of its review.
	if s.phase == phaseReviewing || s.phase == phaseFinished {
		s.phase, s.reviewer, s.checks = phaseWorking, "", nil
	}
	return nil
}

func (s *State) applyCheck(seq int64, author string, c agentproto.RoomCheck) error {
	if author != agentproto.RoomAuthorKong {
		return errors.New("only Kong records checks")
	}
	if strings.TrimSpace(c.Command) == "" {
		return errors.New("a check needs its command")
	}
	if c.Task == "" {
		if s.reviewer == "" || s.reviewer != c.Member {
			return fmt.Errorf("%s is not the reviewer", c.Member)
		}
		s.checks = append(s.checks, c)
		return nil
	}
	t, ok := s.task(c.Task)
	if !ok {
		return fmt.Errorf("no task %s", c.Task)
	}
	if _, ok := s.member(c.Member); !ok {
		return fmt.Errorf("%s is not a member", c.Member)
	}
	t.Checks = append(t.Checks, c)
	t.ChangedSeq = seq
	return nil
}

// --- Review and finishing ---

func (s *State) applyReview(author string, r agentproto.RoomReview) error {
	if author != agentproto.RoomAuthorKong {
		return errors.New("only Kong hands out the review")
	}
	if s.phase != phaseWorking && s.phase != phaseReviewing {
		return errors.New("the room is not working")
	}
	if !s.canWork(r.Reviewer) {
		return fmt.Errorf("%s cannot review now", r.Reviewer)
	}
	if s.phase == phaseReviewing && s.reviewer == r.Reviewer {
		return fmt.Errorf("%s reviews already", r.Reviewer)
	}
	var done []string
	for _, t := range s.tasks {
		if t.State != agentproto.RoomTaskDone {
			return fmt.Errorf("%s is not done yet", t.ID)
		}
		if s.open.Files == agentproto.RoomFilesOwn && !t.Merged {
			return fmt.Errorf("%s is not merged yet", t.ID)
		}
		done = append(done, t.ID)
	}
	if !slices.Equal(r.Tasks, done) {
		return errors.New("a review covers every task, in order")
	}
	s.phase, s.reviewer = phaseReviewing, r.Reviewer
	return nil
}
