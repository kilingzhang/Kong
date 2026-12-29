package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// A message under the question of a run answers the run
// (docs/specs/workflows.md 7.2). The lines over the message box say what
// sending it does.

// answers reports whether the next message answers a run.
func (fc *composerRenderCtx) answers() bool { return fc.flow.ask.Run != "" }

// syncAnswer says which run asks the user something that the next message
// answers. What starts a run or a hive, and a command, are no answers.
func (a *Controller) syncAnswer(c *ui.Context, fc *composerRenderCtx) {
	blk, pv := fc.Blk, fc.Pv
	pv.flowAsked = ""
	start := a.Host.FlowStart()
	if start == nil || fc.takesOver() || fc.hasPendingReq || blk == nil || blk.SessionID == "" || !a.isRootChatPane(blk) || a.isBotChatBlock(blk) || strings.HasPrefix(strings.TrimSpace(pv.Draft), "/") {
		return
	}
	_, raw := kit.SplitServerEntityID(blk.SessionID)
	ask, ok := start.FlowAsk(c, fc.Tx, blk.ID, raw, pv.Draft)
	if !ok {
		return
	}
	fc.flow.ask, pv.flowAsked = ask, ask.Run
	if ask.Go {
		a.sendWhenKnown(fc, func() bool { return pv.flowAsked == ask.Run })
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
	reply := start.FlowReply(a.Host.Msg(), blk.ID, run, prompt)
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
