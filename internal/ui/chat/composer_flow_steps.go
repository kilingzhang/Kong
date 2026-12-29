package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderFlowSteps draws under the message box of a new chat what the message
// starts: the way through the Workflow, and where Auto picked it which one it
// is, and why. In a chat that makes a Workflow it draws how to begin one.
func (a *Controller) renderFlowSteps(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView) {
	var line func()
	if at, ok := a.flowPlace(blk, pv); ok && pv.Flow.On {
		offer, ok := a.Host.FlowStart().FlowOffer(tx, at, pv.Flow.Pick)
		switch {
		case !ok:
		case offer.Auto() && AgentHasSendableComposerContent(pv.Draft, pv):
			line = func() { a.renderFlowFit(c, p, tx, blk, pv, ui.Center) }
		case len(offer.Steps) > 0:
			line = func() {
				flowLine(c, ui.Center).Padding(2, 14).Children(func() { flowSteps(c, p, offer.Steps) })
			}
		}
	}
	if pv.Talk.About == agentproto.FlowTalkNew && blk.SessionID == "" && !AgentHasSendableComposerContent(pv.Draft, pv) {
		line = a.Host.FlowTries(c, p, blk, pv.Talk)
	}
	kit.Reveal(c, "composer-flow-steps-"+blk.ID, a.Host.AgentMotionDisabled(c), line)
}

// renderFlowFit says which Workflow Auto picked for what stands in the message
// box, with the reason and the way through it. Another one is a press away.
func (a *Controller) renderFlowFit(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, at ui.Align) {
	fit := pv.Flow.fit
	if !AgentHasSendableComposerContent(pv.Draft, pv) {
		return
	}
	quiet := p.Text.Alpha(.55)
	line := flowLine(c, at)
	if at == ui.Center {
		line.Padding(2, 14)
	}
	line.Children(func() {
		if fit.ID == "" {
			ui.Text(c.Key("picking"), tx.FlowAutoReading()).FontSize(kit.FontLabel).TextColor(quiet).SingleLine()
			return
		}
		ui.Text(c.Key("name"), fit.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		if fit.Why != "" {
			ui.Text(c.Key("why"), fit.Why).FontSize(kit.FontLabel).TextColor(quiet).MinWidth(0).MaxLines(2).Margin(0, 6, 0, 0)
		}
		flowSteps(c, p, fit.Steps)
		other := ui.ButtonBase(c.Key("other")).Height(kit.TouchReach(c, 20)).Padding(0, 6).Margin(0, 0, 0, 4).Radius(5).Center().Shrink(0).Label(tx.FlowAutoOther()).KeepFocus()
		if other.Pressed() || kit.TouchHover(c, other) {
			other.Background(p.Text.Alpha(.06))
		}
		other.Children(func() {
			ui.Text(c, tx.FlowAutoOther()).FontSize(kit.FontLabel).TextColor(quiet).SingleLine()
		})
		kit.BindTouchClick(c, other, func() {
			if at, ok := a.flowPlace(blk, pv); ok {
				a.openFlowMenu(c, tx, at, pv, fit.FlowPick)
			}
		})
	})
}

func flowLine(c *ui.Context, at ui.Align) ui.Element {
	return ui.Row(c.Key("flow-line")).FillWidth().Wrap().Gap(7).AlignItems(ui.Center).Justify(at)
}

// flowSteps are the names of steps with a line between them. Those in which the
// user decides stand out.
func flowSteps(c *ui.Context, p kit.Palette, steps []agentchat.FlowStep) {
	for i, s := range steps {
		ui.Row(c.Key(i)).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
			if i > 0 {
				ui.Box(c).Size(14, 1).Background(p.Text.Alpha(.18)).Shrink(0)
			}
			tone := p.Text.Alpha(.55)
			if s.Yours {
				tone = p.Accent
			}
			ui.Text(c, s.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
		})
	}
}
