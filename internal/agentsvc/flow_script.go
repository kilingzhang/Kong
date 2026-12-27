//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// What the script of a Workflow node reaches of Kong outside its run's
// folder (docs/specs/workflows.md 3.6): the user's computers, the task of
// its run, and a message to the user. Each is granted to the node; the
// engine checks the grant before it comes here.

// FlowDevice is one of the user's computers, as a script sees it.
type FlowDevice struct {
	ID, Name string
	Online   bool
	// This marks the computer the run is on.
	This bool
}

// FlowDevices lists the user's computers, this one first.
func (s *Service) FlowDevices() []FlowDevice {
	all := s.allComputers()
	out := make([]FlowDevice, 0, len(all))
	for i, c := range all {
		out = append(out, FlowDevice{ID: c.HostID, Name: c.name(), Online: c.Online, This: i == 0})
	}
	return out
}

// flowAuthor is Kong speaking for a run: what it writes on a task is named
// after the run.
func (s *Service) flowAuthor(f agentproto.Flow) agentproto.IssueAuthor {
	return agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: s.thisComputer(), ID: f.ID, Name: f.Name}
}

// flowTaskOf is the task a run belongs to. A run inside a node of another
// belongs to what that one belongs to.
func (s *Service) flowTaskOf(f agentproto.Flow) (agentproto.IssueRef, bool) {
	o := s.flowOwnerOf(f)
	if o.Kind != agentproto.FlowOwnerTask || o.ID == "" {
		return agentproto.IssueRef{}, false
	}
	return agentproto.IssueRef{Device: o.Device, ID: o.ID, Title: o.Title}, true
}

// flowOwnerOf is what a run belongs to in the end: the owner of the run
// around it, for a run inside a node.
func (s *Service) flowOwnerOf(f agentproto.Flow) agentproto.FlowOwner {
	o := f.Owner
	flows := s.Flows()
	for range 8 {
		if o.Kind != agentproto.FlowOwnerNode || flows == nil {
			break
		}
		outer, err := flows.Flow(o.ID)
		if err != nil {
			break
		}
		o = outer.Owner
	}
	return o
}

// writeOnFlowTask writes a comment of a run on a task, once for a change.
func (s *Service) writeOnFlowTask(ctx context.Context, f agentproto.Flow, ref agentproto.IssueRef, text, change string) error {
	news := agentproto.IssueNews{
		ID: ref.ID, Change: change, By: s.flowAuthor(f),
		Records: []agentproto.IssueRecord{{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}}},
	}
	if ref.Device == "" || ref.Device == s.thisComputer() {
		return s.applyIssueNews(ctx, s.thisComputer(), news)
	}
	// The task lives elsewhere: the comment is kept for its computer and
	// arrives when that one is reached.
	s.noteOwner(ref.Device, agentproto.PeerNoteIssueChange, news)
	return nil
}

// FlowTask reads the task a run belongs to for the run's script. A comment
// that is not empty is written on the task first, as Kong in the name of the
// run, once for a change.
func (s *Service) FlowTask(ctx context.Context, f agentproto.Flow, comment, change string) (map[string]any, error) {
	ref, ok := s.flowTaskOf(f)
	if !ok {
		return nil, errors.New("The run belongs to no task.")
	}
	if comment = strings.TrimSpace(comment); comment != "" {
		if err := s.writeOnFlowTask(ctx, f, ref, comment, change); err != nil {
			return nil, fmt.Errorf("The comment could not be written on the task: %v", err)
		}
	}
	is, err := s.readIssue(ctx, ref, 0)
	if err != nil {
		return nil, fmt.Errorf("The task could not be read: %v", err)
	}
	items := []map[string]any{}
	for _, b := range agentproto.TextBoxes(is.Description) {
		items = append(items, map[string]any{"text": b.Text, "done": b.On})
	}
	ref.Number = is.Number
	return map[string]any{
		"name": s.issueNameOf(ref), "title": is.Title, "description": is.Description, "stage": is.Stage, "state": is.State,
		"labels": is.Labels, "items": items, "comments": is.CommentCount,
	}, nil
}

// FlowTell passes what the script of a node says on to the user, where they
// follow the run: the chat the run was started from, or that of its Bot, is
// woken with it, and a task gets it as a comment. A run that belongs to none
// of them shows it at its node only. The same change is told once while Kong runs.
func (s *Service) FlowTell(ctx context.Context, f agentproto.Flow, node, text, change string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if ref, ok := s.flowTaskOf(f); ok {
		return s.writeOnFlowTask(ctx, f, ref, text, change)
	}
	n := agentproto.FlowStands{Flow: f.FlowSummary, Said: &agentproto.FlowSaid{Node: node, Text: text, Change: change}}
	n.Flow.Owner = s.flowOwnerOf(f)
	if home := s.otherDevice(n.Flow.Owner.Device); home != "" {
		return s.sendPeerNote(home, agentproto.PeerNoteFlowStands, n)
	}
	return s.passFlowSaid(ctx, n)
}

// passFlowSaid wakes the chat here that follows a run, or that of its Bot, with
// what a script of the run has for the user.
func (s *Service) passFlowSaid(ctx context.Context, n agentproto.FlowStands) error {
	f, o, said := n.Flow, n.Flow.Owner, n.Said
	ofBot := o.Kind == agentproto.FlowOwnerBot
	if o.Kind != agentproto.FlowOwnerChat && !ofBot || o.ID == "" {
		return nil
	}
	if _, _, ok := s.store.FindSession(o.ID); !ok && !ofBot {
		return nil
	}
	if _, ok := s.Bot(o.ID); !ok && ofBot {
		return nil
	}
	flows := &s.sched.flows
	flows.mu.Lock()
	told := flows.said[said.Change]
	if flows.said == nil {
		flows.said = map[string]bool{}
	}
	flows.said[said.Change] = true
	flows.mu.Unlock()
	if told {
		return nil
	}
	body := fmt.Sprintf("The Workflow run %q (run %s)%s, started from this chat, has a message for the user from its node %q:\n%s\nPass it on to the user as it stands. The run goes on by itself and waits for no answer.", f.Name, f.ID, s.flowPlace(f), said.Node, said.Text)
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind: agentproto.TurnItemSourceFlowWake, Status: agentproto.SubagentStatusCompleted, Title: f.Name, Detail: said.Node, Ref: f.ID,
		Body: strings.ReplaceAll(body, "</kong_system_event>", ""),
	})
	tell := func() error { return s.wakeFlowChat(ctx, o.ID, prompt) }
	if ofBot {
		tell = func() error { return s.tellBotForFlow(f, said.Node, said.Text) }
	}
	if err := tell(); err != nil {
		flows.mu.Lock()
		delete(flows.said, said.Change)
		flows.mu.Unlock()
		return fmt.Errorf("The chat of the run could not be reached: %v", err)
	}
	return nil
}
