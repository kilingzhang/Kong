package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// flowSteps draws under the message box of a new chat what the message starts:
// the way through the Workflow, and where Auto picked it which one it is, and
// why. In a chat that makes a Workflow it draws how to begin one.
func (cp chatPane) flowSteps() {
	pv := cp.Pv
	writes := func() bool { return AgentHasSendableComposerContent(pv.Draft, pv) }
	offer, on := live.Two(func() (agentchat.FlowOffer, bool) {
		at, ok := cp.flowPlace(cp.Blk, pv)
		if !ok || !pv.Flow.On {
			return agentchat.FlowOffer{}, false
		}
		return cp.Host.FlowStart().FlowOffer(cp.Tx, at, pv.Flow.Pick)
	})
	const (
		nothing = iota
		picked
		steps
		tries
	)
	shown := live.Of(func() int {
		switch {
		case pv.Talk.About == agentproto.FlowTalkNew && cp.sid() == "" && !writes():
			if cp.Host.FlowCanvasBeside(cp.Blk) {
				return nothing // it says them
			}
			return tries
		case !on():
			return nothing
		case offer().Auto() && writes():
			return picked
		case len(offer().Steps) > 0:
			return steps
		}
		return nothing
	})
	kit.Reveal("composer-flow-steps-"+cp.Blk.ID, kit.MotionContextDisabled(), func() bool { return shown() != nothing }, func() {
		live.From(shown, func(what int) {
			switch what {
			case picked:
				cp.flowFit(s.Center)
			case steps:
				flowLine(s.Center).Style(s.Padding(2, 14)).Children(func() { live.From(func() []agentchat.FlowStep { return offer().Steps }, cp.flowWay) })
			case tries:
				live.From(func() agentproto.FlowTalk { return pv.Talk }, func(talk agentproto.FlowTalk) { cp.Host.RenderFlowTries(cp.P, cp.Blk, talk) })
			}
		})
	})
}

// flowFit says which Workflow Auto picked for what stands in the message box,
// with the reason and the way through it. Another one is a press away.
func (cp chatPane) flowFit(at s.Alignment) {
	p, tx, pv := cp.P, cp.Tx, cp.Pv
	quiet := p.Text.Alpha(.55)
	live.Show(func() bool { return AgentHasSendableComposerContent(pv.Draft, pv) }, func() {
		line := flowLine(at)
		if at == s.Center {
			line.Style(s.Padding(2, 14))
		}
		line.Children(func() {
			live.From(func() agentchat.FlowFit { return pv.Flow.fit }, func(fit agentchat.FlowFit) {
				if fit.ID == "" {
					ui.Text(tx.FlowAutoReading()).Style(s.FontSize(kit.FontLabel), s.TextColor(quiet), s.SingleLine(true))
					return
				}
				ui.Text(fit.Name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
				if fit.Why != "" {
					ui.Text(fit.Why).Style(s.FontSize(kit.FontLabel), s.TextColor(quiet), s.MinWidth(0), s.MaxLines(2), s.MarginRight(6))
				}
				cp.flowWay(fit.Steps)
				other := ui.ButtonBase().Key("other").Label(tx.FlowAutoOther()).KeepFocus().Style(s.Height(kit.TouchReach(20)), s.PaddingX(6), s.MarginLeft(4), s.Radius(5), s.NoShrink(true),
					kit.Hovered(s.Background(p.Text.Alpha(.06))), s.Pressed(s.Background(p.Text.Alpha(.06))))
				other.Children(func() {
					ui.Text(tx.FlowAutoOther()).Style(s.FontSize(kit.FontLabel), s.TextColor(quiet), s.SingleLine(true))
				})
				kit.BindTouchClick(other, func() {
					if at, ok := cp.flowPlace(cp.Blk, pv); ok {
						cp.openFlowMenu(tx, at, pv, fit.FlowPick)
					}
				})
			})
		})
	})
}

func flowLine(at s.Alignment) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(7), s.Justify(at))
}

// flowWay are the names of steps with a line between them. Those in which the
// user decides stand out.
func (cp chatPane) flowWay(steps []agentchat.FlowStep) {
	p := cp.P
	for i, step := range steps {
		ui.Row().Style(s.Gap(7), s.NoShrink(true)).Children(func() {
			if i > 0 {
				ui.Box().Style(s.Width(14), s.Height(1), s.Background(p.Text.Alpha(.18)), s.NoShrink(true))
			}
			tone := p.Text.Alpha(.55)
			if step.Yours {
				tone = p.Accent
			}
			ui.Text(step.Name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		})
	}
}
