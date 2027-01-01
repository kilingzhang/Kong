package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// A message under the question of a run answers the run
// (docs/specs/workflows.md 7.2). The lines over the message box say what
// sending it does.

// syncAnswer says which run asks the user something that the next message
// answers. What starts a run or a hive, and a command, are no answers.
func (b composer) syncAnswer() {
	pv, start := b.Pv, b.Host.FlowStart()
	pv.flowAsked = ""
	if start == nil || b.takesOver() || b.now.Asked || b.sid() == "" || b.Bot || !b.isRootChatPane(b.Blk) || strings.HasPrefix(strings.TrimSpace(pv.Draft), "/") {
		return
	}
	_, raw := kit.SplitServerEntityID(b.sid())
	ask, ok := start.FlowAsk(b.Tx, b.Blk.ID, raw, pv.Draft)
	if !ok {
		return
	}
	b.now.Flow.ask, pv.flowAsked = ask, ask.Run
	if ask.Go {
		b.sendWhenKnown(func() bool { return pv.flowAsked == ask.Run })
	}
}

// submitAnswer takes a message that answers the run whose question is over the
// message box, and reports whether prompt is one.
func (a *Controller) submitAnswer(blk *kit.UIBlock, prompt string) bool {
	pv := a.State.EnsurePaneView(blk.ID)
	run := pv.flowAsked
	if run == "" || blk.SessionID == "" || strings.HasPrefix(strings.TrimSpace(prompt), "/") {
		return false
	}
	start := a.Host.FlowStart()
	reply := start.FlowReply(a.Host.Tx(), blk.ID, run, prompt)
	switch {
	case reply.ToChat:
		return false
	case reply.Act == nil:
		// The words are still being read, or the user is asked once more.
		a.Host.InvalidateAllWindows()
		return true
	}
	proj, _ := a.AgentPaneProject(blk)
	req := a.flowRequest(blk, pv, proj, prompt, agentproto.NewClientMessageID())
	pv.Attachments, pv.Media, pv.flowAsked = nil, nil, ""
	a.clearSentDraft(blk, pv)
	a.sendToFlow(flowPost{
		req: req, source: agentproto.TurnItemSourceFlowAnswer, method: "agent.flow.answer_in_chat",
		with: func(chatServer string) (string, any) {
			in := agentproto.FlowAnswerInChat{Act: *reply.Act}
			if reply.ServerID != chatServer {
				in.Home = a.gwMgr.DeviceForServer(reply.ServerID)
			}
			return "answer", in
		},
		back: func() {},
		done: func(now agentproto.Flow, err error) { start.FlowReplied(run, now, err) },
	})
	return true
}
