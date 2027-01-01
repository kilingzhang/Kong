package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// userMeta is what stands under a message of the user.
type userMeta struct {
	Sent, SentTip string // when it was sent
	Worked        string // how long the turn took
	Copies        bool
	RollsBack     bool
}

func (cp chatPane) userMetaOf(item *AgentRenderItem) userMeta {
	now, sess, known := ui.Current().Now(), cp.Sess(), cp.sid() != ""
	workMs, running := AgentUserMetaWorkedMsWithSession(cp.Sv, sess, known, item, now)
	sentMs := item.SentAtMs
	if sentMs <= 0 && running && known && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		sentMs = *sess.TurnStartedAt
	}
	m := userMeta{Sent: FormatAgentSentTime(sentMs, now), Copies: strings.TrimSpace(item.Text) != ""}
	if m.Sent != "" {
		m.SentTip = cp.Tx.AgentTurnSentAt(time.UnixMilli(sentMs).Local().Format("2006-01-02 15:04:05"))
	}
	// While the turn runs, the status row under the reply has the only clock.
	if workMs > 0 && !running {
		m.Worked = FormatAgentWorkDuration(workMs)
	}
	// Rolling back goes to before the message that started the turn. What was said
	// in the middle of one, a helper's chat and the one chat with a Bot have none.
	m.RollsBack = known && !sess.IsSubagent() && !sess.IsBotChat() && cp.Sv != nil && cp.Sv.Status != "running" && !sess.HasActiveWork() &&
		strings.TrimSpace(item.TurnID) != "" && !AgentIsMidTurnSteer(cp.Sv, item) && !agentproto.IsFlowMessageSource(item.Source)
	return m
}

// userMeta draws what stands under a message of the user: always under a
// finger, and else while the pointer is over the turn.
func (cp chatPane) userMeta(item *AgentRenderItem, hovered func() bool) {
	live.From(func() userMeta { return cp.userMetaOf(item) }, func(m userMeta) {
		if m == (userMeta{}) {
			return
		}
		copied, say := kit.SaysBriefly(turnCopyShown)
		touch := kit.UsesTouchControls()
		_, high := kit.TurnActionSize()
		gap, actionGap := float32(4), float32(1)
		row := ui.Row().Style(s.NoShrink(true), s.MinWidth(0))
		if touch {
			gap, actionGap = 2, 0
			row.Style(s.MinHeight(high), s.Wrap(true))
		} else {
			row.Style(s.Height(high))
			over := kit.Over(row)
			fadesTo(row, func() float32 { return kit.BoolToFloat(hovered() || copied() || over()) })
		}
		caption := s.Of(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(cp.Tones.Secondary), s.SingleLine(true))
		row.Style(s.Gap(gap)).Children(func() {
			if m.Sent != "" {
				ui.Text(m.Sent).Style(caption).Tooltip(m.SentTip)
			}
			if m.Worked != "" {
				if m.Sent != "" {
					ui.Text("·").Style(caption, s.TextColor(cp.Tones.Tertiary))
				}
				ui.Text(cp.Tx.AgentTurnWorkedFor(m.Worked)).Style(caption)
			}
			if !m.Copies && !m.RollsBack {
				return
			}
			ui.Row().Style(s.Gap(actionGap), s.NoShrink(true), s.MarginX(-turnActionInset())).Children(func() {
				if m.Copies {
					cp.copyAction(cp.Tx.AgentCopyUserMessage(), cp.Tx.AgentCopiedUserMessage(), func() string {
						return cp.Host.Translation().UserBubbleDisplayText(cp.TranslationSnapshotForBlock(cp.Blk.ID, item))
					}, copied, say)
				}
				if m.RollsBack {
					cp.rollbackAction(item)
				}
			})
		})
	})
}

func (cp chatPane) rollbackAction(item *AgentRenderItem) {
	key := AgentPendingOpKey(AgentPendingRewind, cp.sid())
	busy := live.Of(func() bool { return cp.AgentPendingOpActive(key) })
	this := func() bool { return busy() && item.TurnID != "" && cp.AgentPendingOpDetail(key) == item.TurnID }
	cp.turnAction(func() string {
		if this() {
			return cp.Tx.AgentRollingBackAction()
		}
		return cp.Tx.AgentTurnRollbackAction()
	}, this, nil, func(tone func() s.Color) { agentRollbackIcon.StandardView(tone) }).
		Tooltip(cp.Tx.AgentTurnRollbackTooltip()).Disabled(busy).
		OnClick(func() { cp.AgentOpenRollbackConfirm(cp.Blk.ID, cp.Sv, item) })
}
