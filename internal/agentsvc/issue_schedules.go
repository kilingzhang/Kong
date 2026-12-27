//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// The runs of a schedule can work on a task (docs/specs/tasks.md 8): on one the
// user names, or on one a run makes. Each run is then a chat that works on it.
// The computer of the schedule keeps which task that is, and links the two.

// maxScheduleDescription is how much of a schedule's prompt describes the task
// a run makes, in characters.
const maxScheduleDescription = 8000

func (s *Service) scheduleResource(id string) agentproto.Resource {
	return agentproto.Resource{Kind: agentproto.ResourceSchedule, Device: s.thisComputer(), ID: id}
}

// scheduleIssueArg is the task that an agent sets for a schedule, by its name,
// "new", or "none".
func (s *Service) scheduleIssueArg(ctx context.Context, caller agentproto.Session, arg *string) (*agentproto.ScheduledIssue, error) {
	if arg == nil {
		return nil, nil
	}
	switch text := strings.TrimSpace(*arg); strings.ToLower(text) {
	case "", "none":
		return &agentproto.ScheduledIssue{}, nil
	case "new":
		return &agentproto.ScheduledIssue{New: true}, nil
	default:
		c := issueCall{Service: s, ctx: ctx}
		if caller.ID != "" {
			holder := s.issueHolder(caller)
			c.caller, c.holder = &caller, &holder
		}
		ref, err := c.called(text)
		return &agentproto.ScheduledIssue{Ref: &ref}, err
	}
}

// scheduleSaver signs what an agent sets for a schedule: caller without an ID
// is the user, on the command line.
func (s *Service) scheduleSaver(ctx context.Context, caller agentproto.Session) agentproto.IssueAuthor {
	if caller.ID == "" {
		return agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	}
	by := s.issueAuthor(caller)
	if from := callFromElsewhere(ctx); from != nil {
		by.Device = from.Device
	}
	return by
}

// pickedScheduleIssue completes the task that a save sets. One that the
// schedule has already is not asked for.
func (s *Service) pickedScheduleIssue(ctx context.Context, want, has *agentproto.ScheduledIssue) (*agentproto.ScheduledIssue, error) {
	if want == nil || want.New || want.Ref == nil || want.Same(has) {
		return want, nil
	}
	ref, err := s.pickedIssue(ctx, *want.Ref)
	return &agentproto.ScheduledIssue{Ref: &ref}, err
}

// nextScheduleIssue is the setting of a schedule after a save: want, unless
// that leaves it as it is.
func nextScheduleIssue(want, has *agentproto.ScheduledIssue) *agentproto.ScheduledIssue {
	switch {
	case want == nil || want.Same(has) || want.New && has != nil && has.New:
		return has.Clone() // the last task a run made stays the current one
	case want.New:
		return &agentproto.ScheduledIssue{New: true}
	case want.Ref == nil:
		return nil
	}
	return &agentproto.ScheduledIssue{Ref: want.Ref}
}

// scheduleSaved links a schedule to the task its runs work on, after a save by
// somebody. was is empty for a new schedule.
func (s *Service) scheduleSaved(was, now agentproto.ScheduledTask, by agentproto.IssueAuthor) {
	before, after := was.Issue, now.Issue
	same := before != nil && after != nil && before.Ref != nil && after.Ref != nil && before.Ref.Is(*after.Ref)
	if !same {
		s.scheduleLeft(was)
	}
	resource := s.scheduleResource(now.ID)
	seen := agentproto.ResourceSeen{Title: now.Title, SeenAtMs: s.nowMs()}
	switch {
	case after == nil || after.Ref == nil:
	case !same:
		s.sendIssueNews(after.Ref.Device, agentproto.IssueNews{ID: after.Ref.ID, Change: newID("change"), By: by, Records: []agentproto.IssueRecord{{
			Kind: agentproto.IssueRecordLink,
			Link: &agentproto.ResourceLink{Resource: resource, Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest, Why: "its runs work on the task", ResourceSeen: seen},
		}}})
	case was.Title != now.Title:
		s.tellIssue(*after.Ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: &resource, ResourceSeen: seen}})
	}
}

// scheduleLeft tells the task of a schedule that its runs do not work on it any
// more. A schedule that never ran for it leaves nothing there.
func (s *Service) scheduleLeft(was agentproto.ScheduledTask) {
	if was.Issue == nil || was.Issue.Ref == nil {
		return
	}
	resource := s.scheduleResource(was.ID)
	rec := agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &resource}}
	if was.Issue.Worked {
		rec = agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
			Resource: resource, Relation: agentproto.RelationRelated, From: agentproto.LinkFromFact, Why: "its runs worked on the task before",
			ResourceSeen: agentproto.ResourceSeen{Title: was.Title, SeenAtMs: s.nowMs()},
		}}
	}
	s.tellIssue(*was.Issue.Ref, rec)
}

// scheduleGone lets the task of a schedule know that the schedule is deleted.
// It does not wait.
func (s *Service) scheduleGone(was agentproto.ScheduledTask) {
	if was.Issue == nil || was.Issue.Ref == nil || s.issues.mod == nil {
		return
	}
	was = was.Clone()
	s.issues.work.run(&s.sched.schedWG, "schedule/"+was.ID, func() {
		if !was.Issue.Worked {
			s.scheduleLeft(was)
			return
		}
		resource := s.scheduleResource(was.ID)
		s.tellIssue(*was.Issue.Ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{
			Resource: &resource, ResourceSeen: agentproto.ResourceSeen{Title: was.Title, State: agentproto.SeenGone, SeenAtMs: s.nowMs()},
		}})
	})
}

// issueForRun readies the task of a run that is about to start: it follows one
// that moved, and makes one where the schedule asks for that. skip says why the
// run must not start, if so.
func (s *Service) issueForRun(ctx context.Context, task agentproto.ScheduledTask) (_ agentproto.ScheduledTask, skip string) {
	has := task.Issue
	if has == nil || s.issues.mod == nil {
		return task, ""
	}
	if has.Ref != nil {
		is, err := s.issueOfSchedule(ctx, task)
		over := ""
		switch {
		case err != nil && !issueAnswered(err):
			return task, "" // the run does not wait for a computer out of reach
		case err != nil || is.DeletedAtMs != 0:
			over = "was deleted"
		case is.State == agentproto.IssueClosedState:
			over = "is closed"
		case !s.scheduleWorksOn(is, task.ID) && s.issueNewsArrived(has.Ref.Device):
			// The user took the schedule off the task there.
			if !has.New {
				return s.setScheduleIssue(task, nil), ""
			}
		default:
			if ref := is.Ref(); ref != *has.Ref {
				next := has.Clone()
				next.Ref = &ref
				task = s.setScheduleIssue(task, next)
			}
			return task, ""
		}
		if over != "" && !has.New {
			return task, fmt.Sprintf("The task %s %s, so this did not run.", s.issueNameOf(*has.Ref), over)
		}
		if over == "is closed" {
			defer s.scheduleLeft(task)
		}
	}
	return s.makeScheduleIssue(ctx, task), ""
}

func (s *Service) scheduleWorksOn(is agentproto.Issue, scheduleID string) bool {
	key := s.scheduleResource(scheduleID).Key()
	return slices.ContainsFunc(is.Links, func(l agentproto.ResourceLink) bool {
		return l.Relation == agentproto.RelationWorksOn && l.Key() == key
	})
}

// makeScheduleIssue makes the task that a schedule's runs work on from now on.
func (s *Service) makeScheduleIssue(ctx context.Context, task agentproto.ScheduledTask) agentproto.ScheduledTask {
	open := agentproto.IssueOpen{Title: agentproto.ShortText(task.Title, agentproto.MaxIssueTitle)}
	if task.Schedule.Type != agentproto.ScheduleTypeWebhook { // its prompt has blanks that each request fills
		open.Description = agentproto.ShortText(task.Prompt, maxScheduleDescription)
	}
	if proj, ok := s.store.FindProject(task.ProjectID); !ok || !proj.IsSystem() {
		open.Project = &agentproto.IssueProject{Device: cmp.Or(task.ProjectHost, s.thisComputer()), ID: task.ProjectID}
	}
	link := agentproto.ResourceLink{
		Resource: s.scheduleResource(task.ID), Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromFact, Why: "a run of it made the task",
		ResourceSeen: agentproto.ResourceSeen{Title: task.Title, SeenAtMs: s.nowMs()},
	}
	is, err := s.CreateIssue(ctx, newID("change"), issueByKong, open, []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &link}})
	if err != nil { // the work matters more than its record
		s.diagEvent("issues", "schedule_made_none", map[string]any{"schedule": task.ID, "error": err.Error()})
		task.Issue = nil
		return task
	}
	ref := is.Ref()
	return s.setScheduleIssue(task, &agentproto.ScheduledIssue{New: true, Ref: &ref})
}

// issueOfSchedule reads the task of a schedule at its home, once that knows
// what this computer told it.
func (s *Service) issueOfSchedule(ctx context.Context, task agentproto.ScheduledTask) (agentproto.Issue, error) {
	if ref := task.Issue.Ref; ref.Device != s.thisComputer() {
		s.notesSent(ctx, ref.Device)
	}
	return s.readIssue(ctx, *task.Issue.Ref, 0)
}

// issueNewsArrived reports whether a computer has every note this one wrote it.
func (s *Service) issueNewsArrived(device string) bool {
	if device == s.thisComputer() || s.db == nil {
		return true
	}
	rows, err := s.db.ListPeerNotes(device, 1)
	return err == nil && len(rows) == 0
}

// setScheduleIssue keeps the task that a schedule's runs work on now, unless
// the user set another one meanwhile.
func (s *Service) setScheduleIssue(task agentproto.ScheduledTask, next *agentproto.ScheduledIssue) agentproto.ScheduledTask {
	m := s.schedTasks
	m.mu.Lock()
	if rec, ok := m.tasks[task.ID]; ok && rec.Task.Issue.Same(task.Issue) {
		rec.Task.Issue = next.Clone()
		_ = s.saveScheduledTasksLocked()
	}
	m.mu.Unlock()
	task.Issue = next
	s.notifyScheduledTasksChanged()
	return task
}

// skipScheduledRunFor notes why a run did not start, and waits for the next.
// The Workflow run that task names stays the last one.
func (s *Service) skipScheduledRunFor(task agentproto.ScheduledTask, at time.Time, why string) agentproto.ScheduledTask {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	if ok {
		rec.Task.UpdatedAt = agentproto.FormatScheduledISO(at)
		rec.Task.LastRunAt = rec.Task.UpdatedAt
		rec.Task.LastRunSessionID, rec.Task.LastRunSessionHost = "", ""
		rec.Task.LastRunFlow, rec.Task.LastRunFlowHost = task.LastRunFlow, task.LastRunFlowHost
		rec.Task.LastRunStatus, rec.Task.LastRunError = agentproto.ScheduledRunStatusSkipped, why
		if rec.Task.NextRunAt == task.NextRunAt {
			rec.Task.NextRunAt = nextRunAfterInterrupted(rec.Task, at)
		}
		_ = s.saveScheduledTasksLocked()
		task = s.decorateTaskLocked(rec)
	}
	m.mu.Unlock()
	s.notifyScheduledTasksChanged()
	return task
}

// issueOfRun is the task that the new chat of a run works on.
func issueOfRun(task agentproto.ScheduledTask) *agentproto.IssueBinding {
	if task.Issue == nil || task.Issue.Ref == nil {
		return nil
	}
	return &agentproto.IssueBinding{IssueRef: *task.Issue.Ref, From: agentproto.LinkFromFact, Why: fmt.Sprintf("a run of the schedule %q", task.Title)}
}

// runWorksOnIssue has the chat that a schedule goes on in work on its task from
// the run on.
func (s *Service) runWorksOnIssue(task agentproto.ScheduledTask) {
	b := issueOfRun(task)
	if b == nil {
		return
	}
	sess, _, ok := s.store.FindSessionAny(task.SessionID)
	if !ok || !sess.MayWorkOnIssue() {
		return
	}
	if _, err := s.WorkOnIssue(sess.ID, b.IssueRef, issueWhy{by: issueByKong, from: b.From, why: b.Why, sinceMs: s.nowMs()}); err != nil && !errors.Is(err, ErrSessionNotFound) {
		s.diagEvent("issues", "not_passed_on", map[string]any{"session_id": sess.ID, "error": err.Error()})
	}
}
