//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A Workflow that the user starts from a message box (docs/specs/workflows.md
// 4.7). What they write stays in the chat as their message, the run belongs to
// the chat, and Kong does the work: the agent of the chat gets no turn for it,
// and learns of the message with its next one.

// FlowMessageInput is a message that starts a run in a chat here.
type FlowMessageInput struct {
	SessionID string
	Prompt    string
	// ClientMessageID, Attachments, Media, Skills, and Mentions of the options
	// are kept.
	Opts  agentproto.TurnOptions
	Begin agentproto.FlowBegin
	// Fresh says that the chat was made for this message. It works in the
	// folder the run gets.
	Fresh bool
}

// BeginFlowWithMessage starts a run for a chat here with what the user wrote
// in it, on the computer of the chat's project.
func (s *Service) BeginFlowWithMessage(ctx context.Context, in FlowMessageInput) (out agentproto.FlowChatOutput, err error) {
	engine := s.FlowEngine()
	if engine == nil {
		return out, errNoFlowEngine
	}
	sess, _, ok := s.store.FindSession(in.SessionID)
	if !ok {
		return out, ErrSessionNotFound
	}
	owner, ok := sess.FlowOwner()
	if !ok || owner.Kind != agentproto.FlowOwnerChat {
		return out, errors.New("a Workflow is not started from a message in this chat")
	}
	item, ok := buildTrackedProviderUserItem(providerUserItemInput{
		itemID: newID("flow"), sess: sess, prompt: in.Prompt, attachments: in.Opts.Attachments, media: in.Opts.Media, skills: in.Opts.Skills,
		mentions: normalizeMentionInputs(in.Opts.Mentions), startedAtMs: s.currentTime().UnixMilli(),
	})
	if !ok {
		return out, errors.New("write what the Workflow is to reach")
	}
	item.Source, item.ClientMessageID, item.CompletedAtMs = agentproto.TurnItemSourceFlowStart, in.Opts.ClientMessageID, item.StartedAtMs

	if id := strings.TrimSpace(in.Opts.ClientMessageID); id != "" {
		// The answer to the first time may have been lost on its way.
		if msg, flowID, ok := s.flowMessageWithID(sess.ID, id); ok {
			out.Session, out.Message = sess, msg
			out.Flow.ID = flowID
			return out, nil
		}
	}

	begin := in.Begin
	begin.Owner, begin.From = owner, sess.ID
	begin.ProjectID = sess.ProjectID
	begin.Change = cmp.Or(strings.TrimSpace(begin.Change), newID("flowstart"))
	begin.Wanted = strings.TrimSpace(wordsWithQuotes(sess, in.Prompt))
	begin.Files = slices.Clone(in.Opts.Attachments)
	for _, m := range in.Opts.Media {
		if m.Path != "" {
			begin.Files = append(begin.Files, m.Path)
		}
	}
	if !in.Fresh && begin.Who.Agent == "" && in.Opts.Engine != "" {
		// The message box of a chat may be set to another agent than the chat
		// had so far.
		begin.Who = agentproto.FlowAgent{Agent: in.Opts.Engine, Model: in.Opts.Model, Effort: in.Opts.ReasoningEffort, ServiceTier: in.Opts.ServiceTier}
		begin.Mode = cmp.Or(begin.Mode, in.Opts.RuntimeMode)
	}
	at := s.otherDevice(sess.ProjectHost)
	flowCall{Service: s, ctx: ctx, caller: &sess}.takeAlong(at, sess, &begin)
	var began agentproto.FlowOutput
	if at == "" {
		began.Flow, err = engine.Begin(ctx, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, nil, begin)
	} else {
		err = s.callAgentAPI(ctx, at, "agent.flow.begin", begin, &began)
		if errors.Is(err, ErrPeerOffline) {
			err = fmt.Errorf("%w: a run lives with its project, on %s", err, s.computerName(at))
		}
		began.Flow.Home = at
	}
	if err != nil {
		return out, err
	}
	out.Flow = began.Flow
	if in.Fresh && out.Flow.Folder != "" && out.Flow.Worktree {
		s.workInFlowFolder(sess, out.Flow)
	}
	out.Message = s.keepFlowMessage(sess.ID, out.Flow.ID, item)
	out.Session, _, _ = s.store.FindSession(sess.ID)
	return out, nil
}

// workInFlowFolder has a chat work in the folder of the run that was started
// with it: they are one piece of work.
func (s *Service) workInFlowFolder(sess agentproto.Session, f agentproto.Flow) {
	patch := agentproto.SessionWorkspacePatch{WorktreePath: &f.Folder, Branch: &f.Branch}
	if mgr := s.Worktrees(); mgr != nil && f.Home == "" {
		for _, lease := range mgr.ListByProject(sess.ProjectID) {
			if lease.Path == f.Folder {
				id := lease.ID
				patch.WorktreeLeaseID = &id
			}
		}
	}
	if _, _, err := s.UpdateSessionWorkspace(sess.ID, patch); err != nil {
		s.diagEvent("agent", "flow.chat_folder_failed", map[string]any{"session_id": sess.ID, "error": err.Error()})
	}
}

// keepFlowMessage keeps the message that started a run in the chat, and shows
// it: in the turn that runs, or on its own when none does.
func (s *Service) keepFlowMessage(sessionID, flowID string, item agentproto.TurnItem) agentproto.FlowMessage {
	turnID := s.activeTurn(sessionID)
	if turnID != "" {
		item.Phase = "steer"
	} else {
		turnID = item.ID
	}
	s.recordPersistedSchedulerEvent(sessionID, persistedSchedulerEvent{
		ID: item.ID, TurnID: turnID, Item: &item,
		Meta: agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleFlow, EventKind: agentproto.FlowEventMessage, Title: flowID, TargetTurnID: turnID, CreatedAtMs: item.StartedAtMs,
		},
	})
	shown := cloneTurnItem(item)
	s.emitEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sessionID, TurnID: turnID, ItemID: item.ID, Phase: item.Phase, Text: item.Text, Status: "user", Item: &shown,
	})
	return agentproto.FlowMessage{TurnID: turnID, Item: item}
}

// flowMessageWithID finds the message that an app sent under an ID of its own,
// and the run it started.
func (s *Service) flowMessageWithID(sessionID, clientID string) (msg agentproto.FlowMessage, flowID string, ok bool) {
	for _, rec := range s.loadPersistedSchedulerEvents(sessionID) {
		if isFlowMessage(rec) && rec.Item.ClientMessageID == clientID {
			return agentproto.FlowMessage{TurnID: rec.TurnID, Item: cloneTurnItem(*rec.Item)}, rec.Meta.Title, true
		}
	}
	return msg, "", false
}

// isFlowMessage reports a message of the user that started a run.
func isFlowMessage(rec persistedSchedulerEvent) bool {
	return rec.Meta.EventKind == agentproto.FlowEventMessage && rec.Item != nil
}

// standsAlone reports a message that started a run while no turn did.
func standsAlone(rec persistedSchedulerEvent) bool {
	return isFlowMessage(rec) && rec.TurnID == rec.ID
}

// flowMessageTurns are the messages that started runs, for a chat whose agent
// has had no turn yet.
func (s *Service) flowMessageTurns(sessionID string) []agentproto.HydrateTurn {
	records := slices.DeleteFunc(s.loadPersistedSchedulerEvents(sessionID), func(rec persistedSchedulerEvent) bool { return !isFlowMessage(rec) })
	return overlaySchedulerEventRecords(records, nil)
}

// flowNotes tells the agent of a chat, with its next turn, what the user wrote
// to start Workflows since the last one: it never saw those messages.
func (s *Service) flowNotes(sessionID string) []string {
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	records := s.loadPersistedSchedulerEventsLocked(sessionID)
	var said []string
	for _, rec := range records {
		if isFlowMessage(rec) && !rec.Told {
			said = append(said, fmt.Sprintf("Run %s:\n%s", rec.Meta.Title, agentproto.TruncateRunes(messageWithFiles(*rec.Item), flowNoteRunes)))
		}
	}
	if len(said) == 0 {
		return nil
	}
	records = slices.Clone(records)
	for i := range records {
		records[i].Told = records[i].Told || isFlowMessage(records[i])
	}
	_ = s.savePersistedSchedulerEventsLocked(sessionID, records)
	text := "The user started a Workflow run from this chat with a message that you were not given. Kong does that work, node by node, in chats of their own: do not do it here. " +
		"Action read of the flow tool shows how the run stands.\n" + strings.Join(said, "\n\n")
	return []string{"<kong_workflow>\n" + strings.ReplaceAll(text, "</kong_workflow>", "") + "\n</kong_workflow>"}
}

// flowNoteRunes is how much of a message that started a run the chat's agent is
// told.
const flowNoteRunes = 2000

// messageWithFiles is a message of the user with the files it came with.
func messageWithFiles(item agentproto.TurnItem) string {
	files := slices.Clone(item.Attachments)
	for _, m := range item.Media {
		if m.Path != "" {
			files = append(files, m.Path)
		}
	}
	if len(files) == 0 {
		return item.Text
	}
	return strings.TrimSpace(item.Text + "\n\nAttached: " + strings.Join(files, ", "))
}
