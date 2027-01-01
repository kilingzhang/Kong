//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// What the chat of a Workflow run hears of the run (docs/specs/workflows.md
// 7). The chat a run was started from, or that of the Bot it belongs to, is
// where the user follows it. Kong wakes that chat when the run asks the user,
// when it was paused and somebody has to look, and when it is over. What the
// user, the chat, or the Bot itself did to the run wakes nobody: they know of
// it. The user hears of a run without such a chat from Kong (flow_notice.go).

// flowNews is what a run has to tell its chat as it stands, "" for nothing.
// The same news is told once.
func flowNews(sum agentproto.FlowSummary) string {
	switch sum.State {
	case agentproto.FlowWaiting:
		return "asks\n" + sum.Asks
	case agentproto.FlowPaused:
		return "paused\n" + sum.Why
	case agentproto.FlowOver:
		return "over\n" + sum.EndedHow + "\n" + sum.EndName
	}
	return ""
}

// flowHasNews hears that a run here changed, with the records that changed it,
// and wakes the chat that follows the run when it has news for it. It does not
// wait.
func (s *Service) flowHasNews(sum agentproto.FlowSummary, records []agentproto.FlowRecord) {
	o := sum.Owner
	news := flowNews(sum)
	if sum.EndedAtMs < 0 {
		// A removed run has nothing to say.
		news = ""
	}
	// explained says that this change brought the news about, and own that
	// the user, the chat, or the Bot itself made it.
	explained, own := false, false
	for _, r := range records {
		switch r.Kind {
		case agentproto.FlowRecordStart, agentproto.FlowRecordWait:
			explained = true
		case agentproto.FlowRecordPause, agentproto.FlowRecordEnd:
			explained = true
			own = own || r.By.Kind == agentproto.IssueByPerson || s.isFlowOwner(o, r.By)
		}
	}
	flows := &s.sched.flows
	flows.mu.Lock()
	last, known := flows.told[sum.ID]
	was, is := flows.listed[sum.ID], flowListed(sum)
	if is != "" {
		if flows.listed == nil {
			flows.listed = map[string]string{}
		}
		flows.listed[sum.ID] = is
	} else {
		delete(flows.listed, sum.ID)
	}
	if news == "" {
		delete(flows.told, sum.ID)
	} else {
		if flows.told == nil {
			flows.told = map[string]string{}
		}
		flows.told[sum.ID] = news
	}
	flows.mu.Unlock()
	// A run that stood like this before Kong started said so then: only a
	// change that brings the news about tells it again.
	tell := news != "" && news != last && !own && (known || explained)
	if s.otherDevice(o.Device) == "" || !o.HasChat() {
		s.flowListedChanged(was, is)
	}
	if !o.HasChat() {
		s.issues.work.run(&s.sched.schedWG, "flow-notice/"+sum.ID, func() { s.noticeFlow(sum, tell) })
		return
	}
	if home := s.otherDevice(o.Device); home != "" {
		s.tellFollower(home, sum, tell)
		return
	}
	if tell {
		s.issues.work.run(&s.sched.schedWG, "flow-chat/"+sum.ID, func() { s.hearOfFlow(s.flowStands(sum, true)) })
	}
}

// hearOfFlow wakes the chat here that follows a run, or that of its Bot, with
// what the run has for it.
func (s *Service) hearOfFlow(n agentproto.FlowStands) {
	o := n.Flow.Owner
	if o.Kind == agentproto.FlowOwnerBot {
		s.tellBotOfFlow(n)
		return
	}
	if _, _, ok := s.store.FindSession(o.ID); ok {
		_ = s.wakeFlowChat(s.serviceRunCtx(), o.ID, s.chatFlowPrompt(n))
		return
	}
	s.noticeFlow(n.Flow, true)
}

// wakeFlowChat starts a turn of the chat that follows a run.
func (s *Service) wakeFlowChat(ctx context.Context, sessionID, prompt string) error {
	s.sched.flows.mu.Lock()
	wake := s.sched.flows.wakeChat
	s.sched.flows.mu.Unlock()
	if wake != nil {
		return wake(ctx, sessionID, prompt)
	}
	return s.WakeSession(ctx, sessionID, prompt)
}

// isFlowOwner reports whether who changed a run is what the run belongs to:
// its chat, or its Bot, in its own chat or through one of its helpers.
func (s *Service) isFlowOwner(o agentproto.FlowOwner, by agentproto.IssueAuthor) bool {
	switch {
	case by.Kind == agentproto.IssueByBot:
		return o.Kind == agentproto.FlowOwnerBot && by.ID == o.ID
	case by.Kind != agentproto.IssueBySession:
		return false
	case o.Kind == agentproto.FlowOwnerBot:
		sess, _, ok := s.store.FindSessionAny(by.ID)
		if !ok {
			_, sess, ok = s.chatElsewhere(context.Background(), by.ID)
		}
		return ok && sess.BotID == o.ID && sess.Lineage.Kind != agentproto.LineageKindFlowNode
	}
	return by.ID == o.ID
}

// flowAnswerWords are the answers a question names, as an agent reads them:
// the word to answer with, and what the user sees on its button.
func flowAnswerWords(answers []agentproto.FlowExit) []string {
	var out []string
	for _, a := range answers {
		word := a.ID
		if a.Name != "" && a.Name != a.ID {
			word += " (" + a.Name + ")"
		}
		out = append(out, word)
	}
	return out
}

// chatFlowPrompt is what the chat of a run is woken with: how the run stands
// and what the chat is to do about it.
func (s *Service) chatFlowPrompt(n agentproto.FlowStands) string {
	sum := n.Flow
	env := agentproto.SystemEventEnvelope{
		Kind: agentproto.TurnItemSourceFlowWake, Status: agentproto.SubagentStatusWaiting, Title: sum.Name, Ref: sum.ID,
	}
	at := strings.Join(sum.At, ", ")
	var b strings.Builder
	fmt.Fprintf(&b, "The Workflow run %q (run %s)%s, started from this chat, ", sum.Name, sum.ID, s.flowPlace(sum))
	switch sum.State {
	case agentproto.FlowWaiting:
		env.Detail = at
		b.WriteString("waits for the user")
		if at != "" {
			fmt.Fprintf(&b, " at %q", at)
		}
		b.WriteString(".\n")
		if n.InWords != "" {
			fmt.Fprintf(&b, "%s\n", n.InWords)
		} else {
			if asks := strings.TrimSpace(sum.Asks); asks != "" {
				fmt.Fprintf(&b, "It asks:\n%s\n", asks)
			}
			if words := flowAnswerWords(sum.Answers); len(words) > 0 {
				fmt.Fprintf(&b, "The answers it takes, as the exit of action answer: %s.\n", strings.Join(words, ", "))
			}
		}
		b.WriteString("The user sees this on a card above the message box and answers there with a press or in their own words. " +
			"Do not repeat the card. Say in a sentence or two what it does not say and what would matter for their decision, or that it is ready when there is nothing to add; action read of the flow tool shows what the nodes found. " +
			"When they answer to you instead, pass their words on with action answer. Do not answer for them.")
	case agentproto.FlowPaused:
		env.Detail = at
		b.WriteString("was paused")
		if why := strings.TrimSpace(sum.Why); why != "" {
			fmt.Fprintf(&b, ": %s", why)
		}
		b.WriteString(".\nTell the user briefly why it stands still. It goes on with action resume, when the user says so.")
	case agentproto.FlowOver:
		env.Status = agentproto.SubagentStatusCompleted
		env.Detail = strings.TrimSpace(sum.EndName)
		b.WriteString("is over")
		switch end := strings.TrimSpace(sum.EndName); {
		case end != "":
			fmt.Fprintf(&b, ": it reached the end %q", end)
		case sum.EndedHow != "" && sum.EndedHow != agentproto.FlowEnded:
			fmt.Fprintf(&b, ": %s", sum.EndedHow)
		}
		b.WriteString(".\n")
		if n.InWords != "" {
			fmt.Fprintf(&b, "%s\n", n.InWords)
		}
		if n.Branch != "" {
			fmt.Fprintf(&b, "Its branch: %s\n", n.Branch)
		}
		b.WriteString("Tell the user in a few sentences what came of it and where the work is. Action read of the flow tool shows what its nodes found.")
	}
	if _, ok := sum.Owner.ForTask(); ok {
		b.WriteString(" The run keeps the stage of its task and writes down there what came of it: do neither, and add no comment about the run to the task.")
	}
	env.Body = strings.ReplaceAll(b.String(), "</kong_system_event>", "")
	return agentproto.FormatSystemEventPrompt(env)
}
