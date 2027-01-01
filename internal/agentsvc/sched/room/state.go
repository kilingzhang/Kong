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
	// lastAuthor wrote the room's last record, and askedBy is the member
	// whose word to the person it was, if it was one.
	lastAuthor, askedBy string
	brought             broughtIn
	members             []agentproto.RoomMember
	tasks               []agentproto.RoomTask
	memberIdx           map[string]int
	taskIdx             map[string]int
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
	c.brought.files = slices.Clone(s.brought.files)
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
		BotHost:    open.BotHost,
		NamesFrom:  open.NamesFrom,
		Opener:     s.opener(),
		Lead:       s.lead(),
		StandIn:    s.standIn(),
		Home:       s.home(),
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
	if s.phase == phaseWorking || s.phase == phaseReviewing {
		r.AskedBy = s.askedBy
	}
	if b := s.brought; b.seq != 0 {
		r.Brought = &agentproto.RoomBrought{Commit: b.commit, Files: slices.Clone(b.files), First: b.first}
		r.BroughtSeq = b.seq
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

// lead is the member the person's plain messages go to: the first member
// still in the room. Unlike the opener it does not move while that member
// is in trouble, since the person speaking clears trouble.
func (s *State) lead() string {
	for _, m := range s.members {
		if !m.Left {
			return m.ID
		}
	}
	return ""
}

// standIn is the member that hears the person's plain messages while the lead
// is stuck: the next one that is not. It is "" while the lead hears them, and
// when everybody is stuck, so the lead is tried again.
func (s *State) standIn() string {
	if lead, ok := s.member(s.lead()); !ok || lead.Stuck == "" {
		return ""
	}
	for _, m := range s.members {
		if !m.Left && m.Stuck == "" {
			return m.ID
		}
	}
	return ""
}

// home is the session of the chat the room lives in: its first member's. A
// Bot's room has none.
func (s *State) home() string {
	if s.open.Bot != "" || len(s.members) == 0 {
		return ""
	}
	return s.members[0].SessionID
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
	if s.phase == phaseEnded && rec.Kind != agentproto.RoomRecordBrought {
		// Work can still be brought in from a room that ended.
		return errors.New("the room has ended")
	}
	// Every rule checks the whole record before it changes anything.
	if err := s.apply(rec); err != nil {
		return err
	}
	s.lastSeq, s.lastAuthor = rec.Seq, rec.Author
	author, byMember := s.member(rec.Author)
	if byMember && rec.Kind != agentproto.RoomRecordTrouble {
		author.Stuck = "" // it works again
	}
	switch rec.Kind {
	case agentproto.RoomRecordSay:
		s.askedBy = ""
		// A member's word to the person, or to everybody, is for the
		// person to take up: a word to a member wakes that member instead.
		if byMember && (rec.Say.To == agentproto.RoomAuthorPerson || rec.Say.To == "") {
			s.askedBy = rec.Author
		}
	case agentproto.RoomRecordPause, agentproto.RoomRecordTrouble, agentproto.RoomRecordBrought:
		// They say nothing to anybody: a question to the person stands.
	default:
		s.askedBy = ""
	}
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
	case agentproto.RoomRecordBrought:
		return s.applyBrought(rec.Seq, rec.Author, *rec.Brought)
	}
	return fmt.Errorf("unknown record kind %q", rec.Kind)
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

// staying counts the members that have not left.
func (s *State) staying() int {
	n := 0
	for _, m := range s.members {
		if !m.Left {
			n++
		}
	}
	return n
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
	if m.Left || m.LeftWhy != "" || m.Trouble != "" || m.Stuck != "" || m.Done != 0 {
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
	m.Left, m.LeftWhy, m.Trouble, m.Stuck = true, l.Why, "", ""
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
		if m.Trouble == "" && m.Stuck == "" {
			return fmt.Errorf("%s is not in trouble", tr.Member)
		}
		m.Trouble, m.Stuck = "", ""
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
	m.Trouble, m.Stuck = tr.Why, tr.Why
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
	if say.All && (author != agentproto.RoomAuthorPerson || say.To != "") {
		return errors.New("only the person speaks to every member, and then to nobody in particular")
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
		s.turnTo(say)
		// A word to every member is work for the whole room again; a word
		// to the lead or to one member is a conversation with it.
		if say.All && s.phase == phaseFinished {
			s.phase = phaseWorking
		}
	}
	return nil
}

// personSpoke applies what the person speaking does (docs/specs/hive.md 4.8):
// the room goes on, members that gave up may try again, and free tasks are
// offered afresh. A finished room stays finished: the person goes on talking
// to its members, and only new work, or a word to every member, takes it up
// again.
func (s *State) personSpoke() {
	s.paused, s.pausedBy, s.pausedWhy = false, "", ""
	for i := range s.members {
		s.members[i].Trouble = ""
	}
	for i := range s.tasks {
		s.tasks[i].Waiting = false
	}
}

// turnTo has the members the person's words go to tried again: whether they
// are still stuck shows in the turn that answers.
func (s *State) turnTo(say agentproto.RoomSay) {
	named := agentproto.MentionedMembers(say.Text, s.members)
	lead := s.lead()
	for i := range s.members {
		m := &s.members[i]
		if say.All || m.ID == say.To || say.To == "" && m.ID == lead || slices.Contains(named, m.ID) {
			m.Stuck = ""
		}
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
