//go:build !ios && !android

// Package room keeps rooms: agents doing one job together from a shared task
// list (docs/specs/hive.md). A room is its records, in order. State works a
// room out from them by fixed rules, so the same records always give the same
// room, and it refuses any record the rules do not allow, so a stored room is
// always well formed.
package room

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// Phases a room goes through. Pausing is separate: a room in any phase but
// ended can be paused.
const (
	phaseWorking   = agentproto.RoomStateWorking
	phaseReviewing = agentproto.RoomStateReviewing
	phaseFinished  = agentproto.RoomStateFinished
	phaseEnded     = agentproto.RoomStateEnded
)

// State is one room as its records so far make it.
type State struct {
	id         string
	opened     bool
	open       agentproto.RoomOpen
	openedAtMs int64
	changedMs  int64
	lastSeq    int64
	phase      string
	paused     bool
	pausedBy   string
	pausedWhy  string
	reviewer   string
	conclusion string
	// checks are the checks the final review ran on the whole.
	checks []agentproto.RoomCheck
	said   int
	// lastAuthor wrote the room's last record.
	lastAuthor string
	members    []agentproto.RoomMember
	tasks      []agentproto.RoomTask
	memberIdx  map[string]int
	taskIdx    map[string]int
}

// NewState returns a room with no records yet.
func NewState(id string) *State {
	return &State{id: id, memberIdx: map[string]int{}, taskIdx: map[string]int{}}
}

// ID is the room's id.
func (s *State) ID() string { return s.id }

// LastSeq is the number of the room's last record (0 before the first).
func (s *State) LastSeq() int64 { return s.lastSeq }

// Replay works a room out from its records. It stops at the first record
// the rules refuse.
func Replay(id string, records []agentproto.RoomRecord) (*State, error) {
	s := NewState(id)
	for _, rec := range records {
		if err := s.Apply(rec); err != nil {
			return s, fmt.Errorf("room %s record %d: %w", id, rec.Seq, err)
		}
	}
	return s, nil
}

// Clone returns a copy that shares nothing with s.
func (s *State) Clone() *State {
	c := *s
	c.open = cloneOpen(s.open)
	c.members = slices.Clone(s.members)
	c.tasks = make([]agentproto.RoomTask, len(s.tasks))
	for i, t := range s.tasks {
		c.tasks[i] = cloneTask(t)
	}
	c.memberIdx = make(map[string]int, len(s.memberIdx))
	for k, v := range s.memberIdx {
		c.memberIdx[k] = v
	}
	c.taskIdx = make(map[string]int, len(s.taskIdx))
	for k, v := range s.taskIdx {
		c.taskIdx[k] = v
	}
	if len(c.members) == 0 {
		c.members = nil
	}
	if len(c.tasks) == 0 {
		c.tasks = nil
	}
	return &c
}

// View returns the room as the interface and the tools show it.
func (s *State) View() agentproto.Room {
	open := cloneOpen(s.open)
	r := agentproto.Room{
		ID:         s.id,
		ProjectID:  open.ProjectID,
		Title:      open.Title,
		Goal:       open.Goal,
		Mode:       open.Mode,
		Files:      open.Files,
		BaseBranch: open.BaseBranch,
		Branch:     open.Branch,
		Starters:   open.Starters,
		Bot:        open.Bot,
		Opener:     s.opener(),
		State:      s.roomState(),
		Reviewer:   s.reviewer,
		Conclusion: s.conclusion,
		Checks:     nilIfEmpty(slices.Clone(s.checks)),
		Said:       s.said,
		LastSeq:    s.lastSeq,
		OpenedAtMs: s.openedAtMs,
		ChangedMs:  s.changedMs,
	}
	if s.paused {
		r.PausedBy, r.PausedWhy = s.pausedBy, s.pausedWhy
	}
	if len(s.members) > 0 {
		r.Members = slices.Clone(s.members)
		for i := range r.Members {
			r.Members[i].Done = 0
		}
	}
	for _, t := range s.tasks {
		if t.State == agentproto.RoomTaskDone {
			if i, ok := s.memberIdx[t.Holder]; ok {
				r.Members[i].Done++
			}
		}
		r.Tasks = append(r.Tasks, cloneTask(t))
	}
	return r
}

func (s *State) roomState() string {
	switch {
	case !s.opened:
		return ""
	case s.phase == phaseEnded, s.phase == phaseFinished:
		return s.phase
	case s.paused:
		return agentproto.RoomStatePaused
	default:
		return s.phase
	}
}

// opener is the first member that can work, or else the first that has not left.
func (s *State) opener() string {
	for _, m := range s.members {
		if !m.Left && m.Trouble == "" {
			return m.ID
		}
	}
	for _, m := range s.members {
		if !m.Left {
			return m.ID
		}
	}
	return ""
}

// Apply adds one record to the room. A record the rules refuse leaves the
// room as it was.
func (s *State) Apply(rec agentproto.RoomRecord) error {
	if rec.Seq != s.lastSeq+1 {
		return fmt.Errorf("record %d does not follow %d", rec.Seq, s.lastSeq)
	}
	if strings.TrimSpace(rec.Author) == "" {
		return errors.New("record has no author")
	}
	if err := checkBody(rec); err != nil {
		return err
	}
	if !s.opened && rec.Kind != agentproto.RoomRecordOpen {
		return errors.New("the room is not open yet")
	}
	if s.phase == phaseEnded {
		return errors.New("the room has ended")
	}
	// Every rule checks the whole record before it changes anything.
	if err := s.apply(rec); err != nil {
		return err
	}
	s.lastSeq, s.lastAuthor = rec.Seq, rec.Author
	if rec.AtMs > s.changedMs {
		s.changedMs = rec.AtMs
	}
	return nil
}

func (s *State) apply(rec agentproto.RoomRecord) error {
	switch rec.Kind {
	case agentproto.RoomRecordOpen:
		return s.applyOpen(rec)
	case agentproto.RoomRecordMember:
		return s.applyMember(rec.Author, *rec.Member)
	case agentproto.RoomRecordMemberLeft:
		return s.applyMemberLeft(rec.Author, *rec.MemberLeft)
	case agentproto.RoomRecordSay:
		return s.applySay(rec.Author, *rec.Say)
	case agentproto.RoomRecordTaskAdd:
		return s.applyTaskAdd(rec.Seq, rec.Author, *rec.TaskAdd)
	case agentproto.RoomRecordTask:
		return s.applyTask(rec.Seq, rec.Author, *rec.Task)
	case agentproto.RoomRecordMerged:
		return s.applyMerged(rec.Seq, rec.Author, *rec.Merged)
	case agentproto.RoomRecordConflict:
		return s.applyConflict(rec.Seq, rec.Author, *rec.Conflict)
	case agentproto.RoomRecordCheck:
		return s.applyCheck(rec.Seq, rec.Author, *rec.Check)
	case agentproto.RoomRecordPause:
		return s.applyPause(rec.Author, *rec.Pause)
	case agentproto.RoomRecordTrouble:
		return s.applyTrouble(rec.Author, *rec.Trouble)
	case agentproto.RoomRecordReview:
		return s.applyReview(rec.Author, *rec.Review)
	case agentproto.RoomRecordFinished:
		return s.applyFinished(rec.Author, *rec.Finished)
	}
	return fmt.Errorf("unknown record kind %q", rec.Kind)
}

// checkBody accepts a record whose one body matches its kind.
func checkBody(rec agentproto.RoomRecord) error {
	set := map[string]bool{
		agentproto.RoomRecordOpen:       rec.Open != nil,
		agentproto.RoomRecordMember:     rec.Member != nil,
		agentproto.RoomRecordMemberLeft: rec.MemberLeft != nil,
		agentproto.RoomRecordSay:        rec.Say != nil,
		agentproto.RoomRecordTaskAdd:    rec.TaskAdd != nil,
		agentproto.RoomRecordTask:       rec.Task != nil,
		agentproto.RoomRecordMerged:     rec.Merged != nil,
		agentproto.RoomRecordConflict:   rec.Conflict != nil,
		agentproto.RoomRecordCheck:      rec.Check != nil,
		agentproto.RoomRecordPause:      rec.Pause != nil,
		agentproto.RoomRecordTrouble:    rec.Trouble != nil,
		agentproto.RoomRecordReview:     rec.Review != nil,
		agentproto.RoomRecordFinished:   rec.Finished != nil,
	}
	has, known := set[rec.Kind]
	if !known {
		return fmt.Errorf("unknown record kind %q", rec.Kind)
	}
	if !has {
		return fmt.Errorf("%s record has no %s body", rec.Kind, rec.Kind)
	}
	n := 0
	for _, v := range set {
		if v {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%s record carries %d bodies", rec.Kind, n)
	}
	return nil
}

func (s *State) applyOpen(rec agentproto.RoomRecord) error {
	if s.opened || rec.Seq != 1 {
		return errors.New("a room opens only once, with its first record")
	}
	o := cloneOpen(*rec.Open)
	if strings.TrimSpace(o.ProjectID) == "" || strings.TrimSpace(o.Title) == "" || strings.TrimSpace(o.Goal) == "" {
		return errors.New("a room needs a project, a title, and a goal")
	}
	if o.Mode != agentproto.RoomModeSplit && o.Mode != agentproto.RoomModeEach {
		return fmt.Errorf("unknown mode %q", o.Mode)
	}
	switch o.Files {
	case agentproto.RoomFilesOwn:
		if strings.TrimSpace(o.Branch) == "" {
			return errors.New("own copies need a room branch")
		}
	case agentproto.RoomFilesShared:
		if o.Branch != "" || o.BaseBranch != "" {
			return errors.New("a shared folder has no room branch")
		}
	default:
		return fmt.Errorf("unknown file sharing %q", o.Files)
	}
	s.opened = true
	s.open = o
	s.phase = phaseWorking
	s.openedAtMs = rec.AtMs
	return nil
}

// --- Members ---

// reservedNames cannot be a member's id or name: they are the person, the
// organizer, and everybody.
var reservedNames = []string{agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong, "all", "everybody"}

func (s *State) member(id string) (*agentproto.RoomMember, bool) {
	i, ok := s.memberIdx[id]
	if !ok {
		return nil, false
	}
	return &s.members[i], true
}

// present reports whether id is a member that has not left.
func (s *State) present(id string) bool {
	m, ok := s.member(id)
	return ok && !m.Left
}

// canWork reports whether id is a member that has not left and is not in trouble.
func (s *State) canWork(id string) bool {
	m, ok := s.member(id)
	return ok && !m.Left && m.Trouble == ""
}

// isActor reports whether author may act in the room: the person, Kong, or a
// member that has not left.
func (s *State) isActor(author string) bool {
	return author == agentproto.RoomAuthorPerson || author == agentproto.RoomAuthorKong || s.present(author)
}

func (s *State) holds(member string) []string {
	var out []string
	for _, t := range s.tasks {
		if t.Holder == member && (t.State == agentproto.RoomTaskDoing || t.State == agentproto.RoomTaskAsking) {
			out = append(out, t.ID)
		}
	}
	return out
}

func (s *State) applyMember(author string, m agentproto.RoomMember) error {
	if !s.isActor(author) {
		return fmt.Errorf("%s cannot add members", author)
	}
	if m.Left || m.LeftWhy != "" || m.Trouble != "" || m.Done != 0 {
		return errors.New("a member record carries only who the member is")
	}
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.SessionID) == "" || strings.TrimSpace(m.Agent) == "" {
		return errors.New("a member needs an id, a name, a session, and an agent")
	}
	for _, r := range reservedNames {
		if strings.EqualFold(m.ID, r) || strings.EqualFold(m.Name, r) {
			return fmt.Errorf("%q is reserved", r)
		}
	}
	for _, o := range s.members {
		if o.ID == m.ID || strings.EqualFold(o.Name, m.Name) {
			return fmt.Errorf("%s is already a member", m.Name)
		}
		if o.SessionID == m.SessionID && !o.Left {
			return fmt.Errorf("session %s is already %s", m.SessionID, o.Name)
		}
	}
	s.memberIdx[m.ID] = len(s.members)
	s.members = append(s.members, m)
	return nil
}

func (s *State) applyMemberLeft(author string, l agentproto.RoomMemberLeft) error {
	if author != agentproto.RoomAuthorPerson && author != agentproto.RoomAuthorKong && author != l.Member {
		return fmt.Errorf("%s cannot remove %s", author, l.Member)
	}
	m, ok := s.member(l.Member)
	if !ok || m.Left {
		return fmt.Errorf("%s is not in the room", l.Member)
	}
	if held := s.holds(l.Member); len(held) > 0 {
		return fmt.Errorf("%s still holds %s", l.Member, strings.Join(held, ", "))
	}
	if s.phase == phaseReviewing && s.reviewer == l.Member {
		return fmt.Errorf("%s is reviewing; hand the review on first", l.Member)
	}
	m.Left, m.LeftWhy, m.Trouble = true, l.Why, ""
	return nil
}

func (s *State) applyTrouble(author string, tr agentproto.RoomTrouble) error {
	if author != agentproto.RoomAuthorKong && author != tr.Member {
		return fmt.Errorf("%s cannot report trouble for %s", author, tr.Member)
	}
	m, ok := s.member(tr.Member)
	if !ok || m.Left {
		return fmt.Errorf("%s is not in the room", tr.Member)
	}
	if tr.Clear {
		if m.Trouble == "" {
			return fmt.Errorf("%s is not in trouble", tr.Member)
		}
		m.Trouble = ""
		return nil
	}
	if strings.TrimSpace(tr.Why) == "" {
		return errors.New("trouble needs a reason")
	}
	if m.Trouble != "" {
		return fmt.Errorf("%s is already in trouble", tr.Member)
	}
	if held := s.holds(tr.Member); len(held) > 0 {
		return fmt.Errorf("%s still holds %s", tr.Member, strings.Join(held, ", "))
	}
	if s.phase == phaseReviewing && s.reviewer == tr.Member {
		return fmt.Errorf("%s is reviewing; hand the review on first", tr.Member)
	}
	m.Trouble = tr.Why
	return nil
}

// --- Talk, pause, and the person ---

func (s *State) applySay(author string, say agentproto.RoomSay) error {
	if !s.isActor(author) {
		return fmt.Errorf("%s is not in the room", author)
	}
	if strings.TrimSpace(say.Text) == "" && len(say.Files) == 0 {
		return errors.New("nothing to say")
	}
	if say.To != "" && say.To != agentproto.RoomAuthorPerson && !s.present(say.To) {
		return fmt.Errorf("%s is not in the room", say.To)
	}
	if say.To == author {
		return errors.New("a member does not talk to itself")
	}
	if say.Task != "" {
		if _, ok := s.taskIdx[say.Task]; !ok {
			return fmt.Errorf("no task %s", say.Task)
		}
	}
	if say.Opening && (author != agentproto.RoomAuthorPerson || s.said > 0) {
		return errors.New("only the person's first message opens the room")
	}
	s.said++
	if author == agentproto.RoomAuthorPerson {
		s.personSpoke()
	}
	return nil
}

// personSpoke applies what the person speaking does (docs/specs/hive.md 4.8):
// the room goes on, members that gave up may try again, free tasks are
// offered afresh, and a finished room takes up work again.
func (s *State) personSpoke() {
	s.paused, s.pausedBy, s.pausedWhy = false, "", ""
	for i := range s.members {
		s.members[i].Trouble = ""
	}
	for i := range s.tasks {
		s.tasks[i].Waiting = false
	}
	if s.phase == phaseFinished {
		s.phase = phaseWorking
	}
}

func (s *State) applyPause(author string, p agentproto.RoomPause) error {
	if author != agentproto.RoomAuthorPerson && author != agentproto.RoomAuthorKong {
		return errors.New("only the person or Kong pauses a room")
	}
	if p.On == s.paused {
		if p.On {
			return errors.New("the room is already paused")
		}
		return errors.New("the room is not paused")
	}
	if p.On && strings.TrimSpace(p.By) == "" {
		return errors.New("a pause says who paused")
	}
	if p.On && s.phase == phaseFinished {
		return errors.New("the room has finished")
	}
	s.paused = p.On
	s.pausedBy, s.pausedWhy = "", ""
	if p.On {
		s.pausedBy, s.pausedWhy = p.By, p.Why
	}
	return nil
}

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

func (s *State) applyFinished(author string, f agentproto.RoomFinished) error {
	if f.Ended {
		if author != agentproto.RoomAuthorPerson && author != agentproto.RoomAuthorKong {
			return errors.New("only the person ends a room")
		}
		if f.Conclusion != "" {
			return errors.New("an ended room has no conclusion")
		}
		s.phase, s.paused, s.pausedBy, s.pausedWhy = phaseEnded, false, "", ""
		return nil
	}
	if s.phase != phaseReviewing {
		return errors.New("a room finishes with its review")
	}
	if author != agentproto.RoomAuthorKong && author != s.reviewer {
		return fmt.Errorf("%s is not the reviewer", author)
	}
	if strings.TrimSpace(f.Conclusion) == "" {
		return errors.New("a finished room needs its conclusion")
	}
	s.phase, s.conclusion = phaseFinished, f.Conclusion
	s.paused, s.pausedBy, s.pausedWhy = false, "", ""
	return nil
}

// --- Copies ---

func cloneOpen(o agentproto.RoomOpen) agentproto.RoomOpen {
	o.Starters = nilIfEmpty(slices.Clone(o.Starters))
	return o
}

func cloneTask(t agentproto.RoomTask) agentproto.RoomTask {
	t.Steps = nilIfEmpty(slices.Clone(t.Steps))
	t.Needs = nilIfEmpty(slices.Clone(t.Needs))
	t.Changes = nilIfEmpty(slices.Clone(t.Changes))
	t.Options = nilIfEmpty(slices.Clone(t.Options))
	t.Notes = nilIfEmpty(slices.Clone(t.Notes))
	t.Checks = nilIfEmpty(slices.Clone(t.Checks))
	t.Conflicts = nilIfEmpty(slices.Clone(t.Conflicts))
	t.Changed = nilIfEmpty(slices.Clone(t.Changed))
	return t
}

// mergePaths adds paths to a sorted list of paths, once each.
func mergePaths(have, add []string) []string {
	out := slices.Clone(have)
	for _, p := range add {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return nilIfEmpty(out)
}

// allDone reports whether the room has tasks and every one is done.
func (s *State) allDone() bool {
	if len(s.tasks) == 0 {
		return false
	}
	for _, t := range s.tasks {
		if t.State != agentproto.RoomTaskDone {
			return false
		}
	}
	return true
}

// hidesResult reports whether member may not see the result of task t yet:
// in Each on their own, the answers stay hidden from the other members until
// all are in (docs/specs/hive.md 4.7).
func (s *State) hidesResult(member string, t *agentproto.RoomTask) bool {
	return s.open.Mode == agentproto.RoomModeEach && t.Holder != member && member != agentproto.RoomAuthorPerson && !s.allDone()
}

func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}
