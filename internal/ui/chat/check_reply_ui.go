package chat

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// checkReplyButton places Have another agent check in a reply's footer.
type checkReplyButton struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	tx            locales.Messages
	itemKey       string
	sessionID     string
	w, h          float32
	disableMotion bool
}

// renderCheckReplyButton is Have another agent check on a session's last
// reply (docs/specs/hive.md 5). Its menu offers Kong's pick, the verifier on
// another engine, or any installed agent.
func (a *Controller) renderCheckReplyButton(c *ui.Context, o checkReplyButton) {
	t, p, tones, tx, itemKey, sessionID, btnW, btnH, disableMotion := o.t, o.p, o.tones, o.tx, o.itemKey, o.sessionID, o.w, o.h, o.disableMotion
	opKey := AgentPendingOpKey(AgentPendingCheckReply, sessionID)
	pending := a.AgentPendingOpActive(c, opKey)
	label := tx.AgentCheckReply()
	if pending {
		label = tx.AgentCheckingReply()
	}
	btn := ui.ButtonBase(c.Key("msg-check-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
		Label(label).Tooltip(label).Disabled(pending)
	StyleTurnGhostAction(c, btn, p, false, disableMotion)
	color := tones.Secondary
	if kit.TouchHover(c, btn) || btn.Pressed() {
		color = p.Text
	}
	btn.Children(func() {
		if pending {
			kit.RenderPixelOrbitSpinner(c, 12.5, t.Dark, p, disableMotion)
			return
		}
		kit.AgentCollabIcon.View(c, 14, color)
	})
	if pending {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	items := []kit.ActionSheetItem{{
		Label: tx.AgentCheckReplyKongPicks(), Subtitle: tx.AgentCheckReplyKongPicksDesc(), Icon: &kit.AgentCollabIcon,
		Run: func() { a.CheckReply(sessionID, "") },
	}, {Separator: true}}
	for _, ag := range a.AvailableComposerAgents(tx, sid) {
		engine, icon := ag.ID, ag.Icon
		items = append(items, kit.ActionSheetItem{Label: ag.Label, Icon: &icon, Run: func() { a.CheckReply(sessionID, engine) }})
	}
	a.Host.AttachAdaptiveMenuButton(c, p, btn, "msg-check-menu-"+itemKey, tx.AgentCheckReply(), items)
}

// CheckReply has another agent check a session's last reply. The session
// tells the person what came back, so the pane stays where it is.
func (a *Controller) CheckReply(sessionID, engine string) {
	opKey := AgentPendingOpKey(AgentPendingCheckReply, sessionID)
	if sessionID == "" || !a.BeginAgentPendingOp(opKey, agentCheckReplyOpTimeout, "") {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	tx := a.Host.Msg()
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
