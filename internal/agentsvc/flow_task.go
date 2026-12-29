//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
)

// Which task a run counts for as its chat and the user go on, and what the task
// keeps of a run that reached its end (docs/specs/workflows.md 7,
// docs/specs/tasks.md 8).

// issueFileWait bounds how long one part of a file may be on its way to the
// computer of a task.
const issueFileWait = time.Minute

// countRunFor has a run, here or on another computer, count for another task.
func (s *Service) countRunFor(home string, in agentproto.FlowForTask) {
	if at := s.otherDevice(home); at != "" {
		s.noteOwner(at, agentproto.PeerNoteFlowTask, in)
		return
	}
	if err := s.applyFlowForTask(s.serviceRunCtx(), "", in); err != nil {
		s.diagEvent("agent", "flow.task_failed", map[string]any{"flow": in.Flow, "error": err.Error()})
	}
}

func (s *Service) applyFlowForTask(_ context.Context, _ string, in agentproto.FlowForTask) error {
	mod := s.Flows()
	if mod == nil {
		return nil
	}
	if _, err := mod.State(in.Flow); err != nil {
		return nil // it was removed
	}
	_, _, err := mod.CountFor(in)
	return err
}

// runsOfChat are the runs under way that belong to a chat here.
func (s *Service) runsOfChat(sessionID string) []agentproto.FlowSummary {
	return slices.DeleteFunc(s.flowsOf(agentproto.FlowOwnerChat, sessionID), func(sum agentproto.FlowSummary) bool { return sum.State == agentproto.FlowOver })
}

// runsFollow has the runs of a chat go along when it takes up a task. A run
// that counts for none yet does so whenever that happens. One that counts for
// another goes along only when the user gave the chat the other task by hand: a
// message that names a task begins new work, and the run goes on with the old.
func (s *Service) runsFollow(sess agentproto.Session, how issueWhy) {
	if sess.Issue == nil {
		return
	}
	in := agentproto.FlowForTask{Issue: sess.Issue.IssueRef, From: &agentproto.IssueRef{}}
	if how.from == agentproto.LinkFromRequest {
		in.From = nil
	}
	for _, sum := range s.runsOfChat(sess.ID) {
		in.Flow = sum.ID
		s.countRunFor(sum.Home, in)
	}
}

// runsLeave has the runs of a chat go along when it stops working on a task.
// With undo they were never for it.
func (s *Service) runsLeave(sess agentproto.Session, was *agentproto.IssueBinding, undo bool) {
	if was == nil {
		return
	}
	in := agentproto.FlowForTask{From: &was.IssueRef}
	if undo {
		in.Left = agentproto.FlowLeftNever
	}
	for _, sum := range s.runsOfChat(sess.ID) {
		in.Flow = sum.ID
		s.countRunFor(sum.Home, in)
	}
}

// runsInStretches has each run of a chat count for the task whose stretch of
// the chat it began in, when that is another one now.
func (s *Service) runsInStretches(sess agentproto.Session, from, to []issues.Owned) {
	at := func(owned []issues.Owned, ms int64) agentproto.IssueRef {
		for _, o := range owned {
			if o.Span.FromMs <= ms && (o.Span.ToMs == 0 || ms < o.Span.ToMs) {
				return o.Issue
			}
		}
		return agentproto.IssueRef{}
	}
	for _, sum := range s.runsOfChat(sess.ID) {
		was, now := at(from, sum.StartedAtMs), at(to, sum.StartedAtMs)
		if was.ID != now.ID {
			s.countRunFor(sum.Home, agentproto.FlowForTask{Flow: sum.ID, Issue: now, From: &was, Left: agentproto.FlowLeftNever})
		}
	}
}

// ChangeIssue changes a task here. What it says of the runs of Workflows that
// work on the task counts for those runs as well.
func (s *Service) ChangeIssue(id, change string, by agentproto.IssueAuthor, records []agentproto.IssueRecord) (agentproto.Issue, error) {
	mod := s.issues.mod
	if mod == nil {
		return agentproto.Issue{}, ErrPeerOffline
	}
	links := slices.ContainsFunc(records, func(r agentproto.IssueRecord) bool { return r.Link != nil || r.Unlink != nil })
	var before []agentproto.ResourceLink
	if links {
		if is, err := mod.Issue(id); err == nil {
			before = is.Links
		}
	}
	is, err := mod.Change(id, change, by, records...)
	if err == nil && links {
		s.runsLinked(is, before)
	}
	return is, err
}

// runsLinked has the runs of Workflows that somebody took off a task here, or
// tied to it, count for the task as it says now.
func (s *Service) runsLinked(is agentproto.Issue, before []agentproto.ResourceLink) {
	works := func(links []agentproto.ResourceLink) map[string]agentproto.ResourceLink {
		out := map[string]agentproto.ResourceLink{}
		for _, l := range links {
			if l.Kind == agentproto.ResourceFlow && l.Relation == agentproto.RelationWorksOn {
				out[l.Key()] = l
			}
		}
		return out
	}
	ref, was, now := is.Ref(), works(before), works(is.Links)
	for key, l := range was {
		if _, still := now[key]; !still {
			s.countRunFor(l.Device, agentproto.FlowForTask{Flow: l.ID, From: &ref, Left: agentproto.FlowLeftKnown})
		}
	}
	for key, l := range now {
		if _, had := was[key]; !had {
			s.countRunFor(l.Device, agentproto.FlowForTask{Flow: l.ID, Issue: ref, From: &agentproto.IssueRef{}})
		}
	}
}

// leftByFlow tells the tasks that a run counted for before what they keep of
// it.
func (s *Service) leftByFlow(sum agentproto.FlowSummary, left []agentproto.FlowTask) {
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: s.thisComputer(), ID: sum.ID}
	for _, t := range left {
		switch {
		case t.Was.ID == "" || t.Left == agentproto.FlowLeftKnown:
		case t.Left == agentproto.FlowLeftNever:
			s.tellIssue(t.Was, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &run}})
		default:
			s.tellIssue(t.Was, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
				Resource: run, Relation: agentproto.RelationRelated, From: agentproto.LinkFromFact, Why: "it worked on the task before",
				ResourceSeen: agentproto.FlowSeen(sum, s.nowMs()),
			}})
		}
	}
}

// resultOfFlow leaves on the task what came of a run that reached its end: the
// sentence its session wrote for the user, what was done with it, and its
// pictures, copied to the task, so they stay when the folder of the run goes.
// The change is named after the end, so it is written once.
func (s *Service) resultOfFlow(ref agentproto.IssueRef, run agentproto.Resource, sum agentproto.FlowSummary) {
	f, err := s.Flows().Flow(sum.ID)
	if err != nil {
		return
	}
	came, ok := f.Outcome()
	if !ok {
		return
	}
	lines := []string{strings.TrimSpace(came.Short)}
	for _, a := range came.After {
		lines = append(lines, strings.TrimSpace(a.Text))
	}
	text := strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n\n")
	change := fmt.Sprintf("flow-%s-made-%d", sum.ID, sum.EndedAtMs)
	files := s.picturesForIssue(ref, change, came.Pictures)
	if text == "" && len(files) == 0 {
		return
	}
	s.sendIssueNews(ref.Device, agentproto.IssueNews{
		ID: ref.ID, Change: change, By: agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: run.Device, ID: run.ID, Name: sum.Name},
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text, Files: files}}},
	})
}

// picturesForIssue copies pictures of a run here to a task, under names that
// begin with key. An agent elsewhere keeps its pictures on its own computer.
// One that is out of reach, or whose task is, is left out: the run still has it.
func (s *Service) picturesForIssue(ref agentproto.IssueRef, key string, pictures []agentproto.FlowPicture) []agentproto.IssueFile {
	if len(pictures) == 0 {
		return nil
	}
	ctx := s.serviceRunCtx()
	is, err := s.readIssue(ctx, ref, 0)
	if err != nil {
		return nil
	}
	var out []agentproto.IssueFile
	for i, p := range pictures {
		at := p.Path
		if from := s.otherDevice(p.Device); from != "" {
			at, err = s.fetchFile(ctx, from, p.Path)
		}
		var file *agentproto.IssueFile
		if err == nil {
			file, err = s.addIssueFile(ctx, is.Home, agentproto.IssueFileAddInput{ID: is.ID, Key: fmt.Sprintf("%s-%d", key, i+1), Name: filepath.Base(at)}, at)
		}
		if err != nil {
			s.diagEvent("issues", "picture_not_copied", map[string]any{"issue": is.ID, "error": err.Error()})
			continue
		}
		out = append(out, *file)
	}
	return out
}

// addIssueFile copies a file of this computer to a task on home, part by part.
func (s *Service) addIssueFile(ctx context.Context, home string, in agentproto.IssueFileAddInput, path string) (*agentproto.IssueFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > issues.MaxFile {
		return nil, fmt.Errorf("%s is no file a task can keep", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	at, part := s.otherDevice(home), make([]byte, issueFilePart)
	for {
		n := int(min(info.Size()-in.Offset, issueFilePart))
		if _, err := io.ReadFull(io.NewSectionReader(f, in.Offset, int64(n)), part[:n]); err != nil {
			return nil, err
		}
		in.Data, in.Last = part[:n], in.Offset+int64(n) == info.Size()
		var out agentproto.IssueFileAddOutput
		if at == "" {
			out.File, err = s.issues.mod.AddFile(in)
		} else {
			wait, cancel := context.WithTimeout(ctx, issueFileWait)
			err = s.callAgentAPI(wait, at, "agent.issue.file.add", in, &out)
			cancel()
		}
		if err != nil {
			return nil, err
		}
		if in.Last {
			if out.File == nil {
				return nil, fmt.Errorf("the task did not take %s", filepath.Base(path))
			}
			return out.File, nil
		}
		in.Offset += int64(n)
	}
}
