package chat

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// checkReplyAction is Have another agent check on a session's last reply
// (docs/specs/hive.md 5). Its menu offers Kong's pick, the verifier on another
// engine, or any installed agent.
func (l look) checkReplyAction(sessionID string) {
	checking := func() bool { return l.AgentPendingOpActive(AgentPendingOpKey(AgentPendingCheckReply, sessionID)) }
	btn := l.turnAction(func() string {
		if checking() {
			return l.Tx.AgentCheckingReply()
		}
		return l.Tx.AgentCheckReply()
	}, checking, nil, func(tone func() s.Color) { kit.AgentCollabIcon.View(14, tone) })
	l.Host.AttachAdaptiveMenuButtonLazy(l.P, btn, "msg-check-"+sessionID, l.Tx.AgentCheckReply(), func() []kit.ActionSheetItem {
		sid, _ := kit.SplitServerEntityID(sessionID)
		items := []kit.ActionSheetItem{{
			Label: l.Tx.AgentCheckReplyKongPicks(), Subtitle: l.Tx.AgentCheckReplyKongPicksDesc(), Icon: &kit.AgentCollabIcon,
			Run: func() { l.CheckReply(sessionID, "") },
		}, {Separator: true}}
		for _, agent := range l.AvailableComposerAgents(l.Tx, sid) {
			items = append(items, kit.ActionSheetItem{Label: agent.Label, Icon: &agent.Icon, Run: func() { l.CheckReply(sessionID, agent.ID) }})
		}
		return items
	})
}

// CheckReply has another agent check a session's last reply. The session
// tells the person what came back, so the pane stays where it is.
func (a *Controller) CheckReply(sessionID, engine string) {
	opKey := AgentPendingOpKey(AgentPendingCheckReply, sessionID)
	if sessionID == "" || !a.BeginAgentPendingOp(opKey, agentStartOpTimeout, "") {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	tx := a.Host.Tx()
	a.gwMgr.EnsureServerReadyForAction(sid)
	a.gwMgr.RunAgentRPC(func() {
		var out struct {
			Session agentproto.Session `json:"session"`
		}
		_, err := a.gwMgr.CallAgentRPC(context.Background(), sid, "agent.session.check", map[string]string{
			"session_id": sessionID, "agent": strings.TrimSpace(engine),
		}, &out)
		a.AgentRunMain(func() {
			a.FinishAgentPendingOp(opKey)
			if err != nil {
				a.ShowAgentActionFailure(sessionID, err.Error())
				a.Host.QueueErrorToast(err)
			} else {
				a.Host.QueueToast("info", tx.AgentCheckReplySent(), "")
			}
			a.Host.InvalidateAllWindows()
		})
	})
}
