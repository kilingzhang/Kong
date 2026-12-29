//go:build !ios && !android

// Package issues keeps the issues of this device, which the app calls tasks
// (docs/specs/tasks.md): their records, the rules every record keeps to, and
// what is worked out from them.
package issues

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// Why a record is refused, for callers that have to tell these cases apart.
var (
	ErrNoIssue = errors.New("no such task")
	ErrDeleted = errors.New("the task is deleted")
	ErrMoved   = errors.New("the task moved to another device")
	ErrRefused = errors.New("not allowed")
)

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// restoreFor is how long a deleted issue can be restored.
const restoreFor = agentproto.IssueRestoreDays * 24 * time.Hour

// State is one issue, worked out from its records. The same records always
// give the same State. Values it holds by pointer are never changed in place,
// so a Clone shares them.
type State struct {
	id      string
	lastSeq int64
	open    *agentproto.IssueOpen

	number int64
	// earlier are the names it had on the homes before this one.
	earlier     []agentproto.IssueName
	title       string
	description string
	project     *agentproto.IssueProject
	labels      []string
	priority    string

	// stages are the stages it was given, the current one last. An undone
	// session's are taken out, so the stage before them stands again.
	stages []setting
	ticks  []tick
	// titleSeq and descriptionSeq are the records that last changed them, for
	// proposals made before.
	titleSeq, descriptionSeq int64

	closedAs  string
	closedMs  int64
	deletedMs int64
	movedTo   string

	links     []link
	comments  []comment
	proposals []proposal
	checks    []agentproto.IssueCheck
	timeline  []agentproto.IssueEvent
	changes   map[string]bool

	by                  agentproto.IssueAuthor
	createdMs, updateMs int64
}

type setting struct {
	value string
	by    agentproto.IssueAuthor
	seq   int64
}

type tick struct {
	index int
	text  string
	on    bool
	by    agentproto.IssueAuthor
	seq   int64
}

type link struct {
	agentproto.ResourceLink
	seq int64
}

type comment struct {
	agentproto.IssueCommentView
	seq int64
	// last is the record that made it what it is now, by lastBy.
	last   int64
	lastBy agentproto.IssueAuthor
}

type proposal struct {
	agentproto.IssueProposal
	seq int64
}

// NewState is an issue without records.
func NewState(id string) *State {
	return &State{id: id, changes: map[string]bool{}}
}

// Replay works an issue out from all of its records.
func Replay(id string, records []agentproto.IssueRecord) (*State, error) {
	s := NewState(id)
	for _, rec := range records {
		if err := s.Apply(rec); err != nil {
			return nil, fmt.Errorf("issue %s: record %d: %w", id, rec.Seq, err)
		}
	}
	return s, nil
}

// Clone returns a copy that can be changed on its own.
func (s *State) Clone() *State {
	c := *s
	c.labels = slices.Clone(s.labels)
	c.stages = slices.Clone(s.stages)
	c.ticks = slices.Clone(s.ticks)
	c.links = slices.Clone(s.links)
	c.comments = slices.Clone(s.comments)
	c.proposals = slices.Clone(s.proposals)
	c.checks = slices.Clone(s.checks)
	c.timeline = slices.Clone(s.timeline)
	c.changes = maps.Clone(s.changes)
	return &c
}

// ID, LastSeq, Number, and MovedTo are the issue's own.
func (s *State) ID() string      { return s.id }
func (s *State) LastSeq() int64  { return s.lastSeq }
func (s *State) Number() int64   { return s.number }
func (s *State) MovedTo() string { return s.movedTo }

// numberOn is the number the issue has on a device: the one it had there when
// it has moved on.
func (s *State) numberOn(device string) int64 {
	if s.movedTo != "" && s.movedTo != device {
		for _, n := range s.earlier {
			if n.Device == device {
				return n.Number
			}
		}
	}
	return s.number
}

// Has reports whether a sender's change is already part of the issue.
func (s *State) Has(change string) bool { return change != "" && s.changes[change] }

func (s *State) closed() bool { return s.closedAs != "" }

func (s *State) stage() string {
	if len(s.stages) == 0 {
		return ""
	}
	return s.stages[len(s.stages)-1].value
}

// Apply adds a record. A record it refuses may leave the State half changed, so
// Commit works on a Clone.
func (s *State) Apply(rec agentproto.IssueRecord) error {
	if err := checkBody(rec); err != nil {
		return err
	}
	if rec.Seq != s.lastSeq+1 {
		return fmt.Errorf("record %d does not follow %d", rec.Seq, s.lastSeq)
	}
	if err := checkAuthor(rec.By); err != nil {
		return err
	}
	if (rec.Kind == agentproto.IssueRecordOpen) != (s.open == nil) {
		return refuse("a task starts with one opening record")
	}
	if s.deletedMs != 0 && rec.Kind != agentproto.IssueRecordRestore {
		return ErrDeleted
	}
	if err := s.apply(rec); err != nil {
		return err
	}
	s.lastSeq = rec.Seq
	s.updateMs = max(s.updateMs, rec.AtMs)
	if rec.Change != "" {
		s.changes[rec.Change] = true
	}
	return nil
}

func (s *State) apply(rec agentproto.IssueRecord) error {
	switch rec.Kind {
	case agentproto.IssueRecordOpen:
		return s.applyOpen(rec)
	case agentproto.IssueRecordEdit:
		return s.applyEdit(rec)
	case agentproto.IssueRecordComment:
		return s.applyComment(rec)
	case agentproto.IssueRecordBox:
		return s.applyBox(rec)
	case agentproto.IssueRecordLink:
		return s.applyLink(rec)
	case agentproto.IssueRecordUnlink:
		return s.applyUnlink(rec)
	case agentproto.IssueRecordSeen:
		return s.applySeen(rec)
	case agentproto.IssueRecordCheck:
		return s.applyCheck(rec)
	case agentproto.IssueRecordProposal:
		return s.applyProposal(rec)
	case agentproto.IssueRecordClose:
		return s.applyClose(rec)
	case agentproto.IssueRecordReopen:
		return s.applyReopen(rec)
	case agentproto.IssueRecordDelete:
		if err := forUser(rec.By, rec.Delete.Said, "delete a task"); err != nil {
			return err
		}
		s.deletedMs = max(rec.AtMs, 1)
	case agentproto.IssueRecordRestore:
		if s.deletedMs == 0 {
			return refuse("the task is not deleted")
		}
		if rec.By.Kind != agentproto.IssueByPerson {
			return refuse("only the user restores a task")
		}
		if time.Duration(rec.AtMs-s.deletedMs)*time.Millisecond > restoreFor {
			return refuse("the task was deleted more than %d days ago", agentproto.IssueRestoreDays)
		}
		s.deletedMs = 0
	case agentproto.IssueRecordMoved:
		m := rec.Moved
		if m.To == "" || m.From == "" || m.To == m.From || m.Number <= 0 {
			return refuse("a move names both devices and the new number")
		}
		if rec.By.Kind != agentproto.IssueByPerson {
			return refuse("only the user moves a task")
		}
		// Back on a device it was on before, it has its old name there again.
		s.earlier = slices.DeleteFunc(append(slices.Clone(s.earlier), agentproto.IssueName{Device: m.From, Number: s.number}),
			func(n agentproto.IssueName) bool { return n.Device == m.To })
		s.movedTo, s.number = m.To, m.Number
		s.event(rec, agentproto.IssueEvent{Was: m.From, Now: m.To})
	}
	if rec.Kind == agentproto.IssueRecordDelete || rec.Kind == agentproto.IssueRecordRestore {
		s.event(rec, agentproto.IssueEvent{})
	}
	return nil
}

func (s *State) event(rec agentproto.IssueRecord, e agentproto.IssueEvent) {
	e.Seq, e.AtMs, e.By, e.Kind = rec.Seq, rec.AtMs, rec.By, rec.Kind
	s.timeline = append(s.timeline, e)
}

func (s *State) applyOpen(rec agentproto.IssueRecord) error {
	o := rec.Open
	if o.Number <= 0 {
		return refuse("a task has a number")
	}
	title, err := cleanTitle(o.Title)
	if err != nil {
		return err
	}
	if err := checkText(o.Description); err != nil {
		return err
	}
	labels, err := cleanLabels(o.Labels)
	if err != nil {
		return err
	}
	if err := checkPriority(o.Priority); err != nil {
		return err
	}
	stage, err := cleanStage(o.Stage)
	if err != nil {
		return err
	}
	s.open, s.number, s.title, s.description = o, o.Number, title, o.Description
	s.project, s.labels, s.priority = cleanProject(o.Project), labels, o.Priority
	if stage != "" {
		s.stages = []setting{{value: stage, by: rec.By, seq: rec.Seq}}
	}
	s.by, s.createdMs = rec.By, rec.AtMs
	s.event(rec, agentproto.IssueEvent{Now: title})
	return nil
}

func (s *State) applyEdit(rec agentproto.IssueRecord) error {
	e := rec.Edit
	// Kong changes nothing of a task by itself but its stage, and that only
	// for a run of a Workflow that works on the task: the task is at the
	// stage the run is at (docs/specs/workflows.md 7).
	if rec.By.Kind == agentproto.IssueByKong && (e.Stage == nil || e.Title != nil || e.Description != nil || e.Project != nil || e.Labels != nil || e.Priority != nil || !s.runWorksOn(rec.By)) {
		return refuse("Kong does not edit a task by itself")
	}
	if rec.By.IsAgent() && (e.Title != nil || e.Description != nil) && !s.worksOn(rec.By) {
		return refuse("an agent writes the title and the description of a task its chat works on. For another it proposes them, and the user accepts")
	}
	changed := false
	change := func(field, was, now string) {
		changed = true
		s.event(rec, agentproto.IssueEvent{Field: field, Was: was, Now: now})
	}
	if e.Title != nil {
		title, err := cleanTitle(*e.Title)
		if err != nil {
			return err
		}
		if title != s.title {
			change(agentproto.IssueFieldTitle, s.title, title)
			s.title, s.titleSeq = title, rec.Seq
		}
	}
	if e.Description != nil {
		if err := checkText(*e.Description); err != nil {
			return err
		}
		if *e.Description != s.description {
			change(agentproto.IssueFieldDescription, s.description, "")
			s.description, s.descriptionSeq = *e.Description, rec.Seq
		}
	}
	if e.Project != nil {
		p := cleanProject(e.Project)
		if projectKey(p) != projectKey(s.project) {
			change(agentproto.IssueFieldProject, projectName(s.project), projectName(p))
		}
		if !sameProject(p, s.project) {
			changed = true
			s.project = p
		}
	}
	if e.Labels != nil {
		labels, err := cleanLabels(*e.Labels)
		if err != nil {
			return err
		}
		if !slices.Equal(labels, s.labels) {
			change(agentproto.IssueFieldLabels, strings.Join(s.labels, ", "), strings.Join(labels, ", "))
			s.labels = labels
		}
	}
	if e.Priority != nil {
		if err := checkPriority(*e.Priority); err != nil {
			return err
		}
		if *e.Priority != s.priority {
			change(agentproto.IssueFieldPriority, s.priority, *e.Priority)
			s.priority = *e.Priority
		}
	}
	if e.Stage != nil {
		stage, err := cleanStage(*e.Stage)
		if err != nil {
			return err
		}
		if stage != s.stage() {
			change(agentproto.IssueFieldStage, s.stage(), stage)
			s.stages = append(s.stages, setting{value: stage, by: rec.By, seq: rec.Seq})
		}
	}
	if !changed {
		return refuse("nothing would change")
	}
	return nil
}

func (s *State) applyComment(rec agentproto.IssueRecord) error {
	c := rec.Comment
	// A run of a Workflow that works on the task leaves what came of it there.
	if rec.By.Kind == agentproto.IssueByKong && (c.ID != "" || c.Decision != nil || !s.runWorksOn(rec.By)) {
		return refuse("Kong does not comment")
	}
	if c.Decision != nil && *c.Decision {
		if err := forUser(rec.By, c.Said, "record a decision"); err != nil {
			return err
		}
	}
	if c.Text != nil {
		if err := checkText(*c.Text); err != nil {
			return err
		}
	}
	if c.ID == "" {
		if c.Removed {
			return refuse("a new comment cannot be a removed one")
		}
		text := ""
		if c.Text != nil {
			text = *c.Text
		}
		if strings.TrimSpace(text) == "" && len(c.Files) == 0 {
			return refuse("the comment is empty")
		}
		id := fmt.Sprintf("c%d", rec.Seq)
		s.comments = append(s.comments, comment{seq: rec.Seq, last: rec.Seq, lastBy: rec.By, IssueCommentView: agentproto.IssueCommentView{
			ID: id, By: rec.By, AtMs: rec.AtMs, Text: text, Files: c.Files,
			Decision: c.Decision != nil && *c.Decision, Said: c.Said,
		}})
		s.event(rec, agentproto.IssueEvent{Comment: id})
		return nil
	}
	i := slices.IndexFunc(s.comments, func(o comment) bool { return o.ID == c.ID })
	if i < 0 {
		return refuse("no comment %s", c.ID)
	}
	was := s.comments[i]
	if rec.By.Kind != agentproto.IssueByPerson && !was.By.Same(rec.By) {
		return refuse("an agent changes only its own comments")
	}
	if c.Removed {
		s.comments = slices.Delete(s.comments, i, i+1)
		return nil
	}
	if c.Text != nil && *c.Text != was.Text {
		if strings.TrimSpace(*c.Text) == "" && len(was.Files) == 0 {
			return refuse("the comment is empty")
		}
		was.Text, was.EditedMs = *c.Text, rec.AtMs
	}
	if c.Decision != nil {
		was.Decision = *c.Decision
		if c.Said != nil {
			was.Said = c.Said
		}
	}
	was.last, was.lastBy = rec.Seq, rec.By
	s.comments[i] = was
	return nil
}

func (s *State) applyBox(rec agentproto.IssueRecord) error {
	if rec.By.Kind == agentproto.IssueByKong {
		return refuse("Kong ticks no boxes")
	}
	b, ok := agentproto.FindTextBox(agentproto.TextBoxes(s.description), rec.Box.Index, rec.Box.Text)
	if !ok {
		return refuse("the description has no box %q", rec.Box.Text)
	}
	if b.On == rec.Box.On {
		return refuse("nothing would change")
	}
	s.description = agentproto.SetTextBox(s.description, b, rec.Box.On)
	s.ticks = append(s.ticks, tick{index: rec.Box.Index, text: b.Text, on: rec.Box.On, by: rec.By, seq: rec.Seq})
	now := ""
	if rec.Box.On {
		now = "x"
	}
	s.event(rec, agentproto.IssueEvent{Field: b.Text, Now: now})
	return nil
}

func (s *State) applyCheck(rec agentproto.IssueRecord) error {
	if rec.By.Kind != agentproto.IssueByKong {
		return refuse("only Kong records checks")
	}
	c := *rec.Check
	if strings.TrimSpace(c.Command) == "" || c.SessionID == "" {
		return refuse("a check has a command and a session")
	}
	c.AtMs = rec.AtMs
	s.checks = append(s.checks, c)
	s.event(rec, agentproto.IssueEvent{Check: &c})
	return nil
}

func (s *State) applyProposal(rec agentproto.IssueRecord) error {
	p := rec.Proposal
	if p.Action == agentproto.ProposalMake {
		if !rec.By.IsAgent() {
			return refuse("only an agent proposes; the user edits")
		}
		if p.Title == nil && p.Description == nil {
			return refuse("the proposal changes nothing")
		}
		made := *p
		if p.Title != nil {
			title, err := cleanTitle(*p.Title)
			if err != nil {
				return err
			}
			made.Title = &title
		}
		if p.Description != nil {
			if err := checkText(*p.Description); err != nil {
				return err
			}
		}
		made.ID, made.By, made.AtMs, made.Outdated = fmt.Sprintf("p%d", rec.Seq), rec.By, rec.AtMs, false
		// A session's newer proposal takes the place of its older one.
		s.proposals = slices.DeleteFunc(s.proposals, func(o proposal) bool { return o.By.Same(rec.By) })
		s.proposals = append(s.proposals, proposal{IssueProposal: made, seq: rec.Seq})
		return nil
	}
	i := slices.IndexFunc(s.proposals, func(o proposal) bool { return o.ID == p.ID })
	if i < 0 {
		return refuse("no proposal %s", p.ID)
	}
	if rec.By.Kind != agentproto.IssueByPerson {
		return refuse("only the user answers a proposal")
	}
	was := s.proposals[i]
	switch p.Action {
	case agentproto.ProposalReject:
	case agentproto.ProposalAccept:
		title, description := was.Title, was.Description
		// What the user edited before they accepted it stands, and is meant
		// for the text as it is now.
		edited := p.Title != nil || p.Description != nil
		if edited {
			title, description = p.Title, p.Description
		} else if s.outdated(was) {
			return refuse("the task changed after this was proposed")
		}
		if title != nil {
			t, err := cleanTitle(*title)
			if err != nil {
				return err
			}
			if t != s.title {
				s.event(rec, agentproto.IssueEvent{Field: agentproto.IssueFieldTitle, Was: s.title, Now: t})
				s.title, s.titleSeq = t, rec.Seq
			}
		}
		if description != nil {
			if err := checkText(*description); err != nil {
				return err
			}
			if *description != s.description {
				s.event(rec, agentproto.IssueEvent{Field: agentproto.IssueFieldDescription, Was: s.description})
				s.description, s.descriptionSeq = *description, rec.Seq
			}
		}
	default:
		return refuse("unknown answer %q to a proposal", p.Action)
	}
	s.proposals = slices.Delete(s.proposals, i, i+1)
	return nil
}

// outdated reports whether the text a proposal changes was changed after it
// was made.
func (s *State) outdated(p proposal) bool {
	return p.Title != nil && s.titleSeq > p.seq || p.Description != nil && s.descriptionSeq > p.seq
}

func (s *State) applyClose(rec agentproto.IssueRecord) error {
	c := rec.Close
	switch c.As {
	case agentproto.IssueCompleted, agentproto.IssueNotPlanned:
	case agentproto.IssueDuplicate:
		if !slices.ContainsFunc(s.links, func(l link) bool {
			return l.Kind == agentproto.ResourceIssue && l.Relation == agentproto.RelationDuplicateOf
		}) {
			return refuse("a duplicate names the task it repeats")
		}
	default:
		return refuse("unknown way to close: %q", c.As)
	}
	if s.closedAs == c.As {
		return refuse("the task is closed already")
	}
	var merged *agentproto.ResourceLink
	if rec.By.Kind == agentproto.IssueByKong {
		i := s.linkIndex(c.LinkID)
		if i < 0 || !s.links[i].CloseWhenMerged || s.links[i].State != agentproto.SeenMerged {
			return refuse("Kong closes a task only when the user set that on a request, and it was merged")
		}
		now := s.links[i].ResourceLink
		merged = &now
	} else if err := forUser(rec.By, c.Said, "close a task"); err != nil {
		return err
	}
	s.event(rec, agentproto.IssueEvent{Was: s.closedAs, Now: c.As, Link: merged})
	s.closedAs, s.closedMs = c.As, rec.AtMs
	return nil
}

func (s *State) applyReopen(rec agentproto.IssueRecord) error {
	if !s.closed() {
		return refuse("the task is open")
	}
	if rec.By.Kind == agentproto.IssueByKong {
		return refuse("only the user opens a task again")
	}
	if err := forUser(rec.By, rec.Reopen.Said, "open a task again"); err != nil {
		return err
	}
	if s.closedAs == agentproto.IssueDuplicate {
		for i := range s.links {
			if s.links[i].Relation == agentproto.RelationDuplicateOf {
				s.links[i].Relation = agentproto.RelationRelated
			}
		}
	}
	s.event(rec, agentproto.IssueEvent{Was: s.closedAs})
	s.closedAs, s.closedMs = "", 0
	return nil
}
