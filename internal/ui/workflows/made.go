package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// What came of a run that is over (docs/specs/workflows.md 7.3): one sentence
// on what was made, its pictures, what Kong knows of it for a fact, and where
// it went. The end of the run shows it on the canvas, and so does the task it
// was for.

// madeAt is the end that a run came to with something to show.
func (b *board) madeAt() *node {
	if b.made == nil {
		return nil
	}
	for i := len(b.run.Visits) - 1; i >= 0; i-- {
		if n := b.node(b.run.Visits[i].Node); n != nil && n.Kind == agentproto.FlowNodeEnd && n.visit != nil {
			return n
		}
	}
	return nil
}

func (d *pen) madeBox(c *ui.Context) ui.Element {
	tone := d.p.Success
	return ui.Column(c.Key("made")).FillWidth().Padding(10, 12, 12, 12).Radius(11).Gap(8).Background(tone.Alpha(.06)).Border(.5, tone.Alpha(.22))
}

// madeTop says that the run on b is over, and how long it took.
func (d *pen) madeTop(c *ui.Context, b *board) {
	ui.Row(c.Key("top")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		words, _ := d.runWords(b.entry)
		if b.run.EndName != "" {
			words = say(d.tx, b.run.EndName)
		}
		d.line(c, words, kit.FontCaption, kit.WeightMedium, d.p.Success.Mix(d.p.Text, .35)).Grow(1).Basis(0).MinWidth(0)
		if b.run.EndedAtMs > b.run.StartedAtMs && b.run.StartedAtMs > 0 {
			d.line(c, d.took(b.run.EndedAtMs-b.run.StartedAtMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
		}
	})
}

// made draws what came of the run on b.
func (d *pen) made(c *ui.Context, b *board, room float32) {
	tx, out := d.tx, b.made
	if out.Short != "" {
		d.text(c.Key("short"), out.Short, kit.FontBody, kit.WeightRegular, d.p.Text).LineHeight(1.5).Selectable()
	}
	d.pictures(c, b.picturesOf(d, out.Pictures), room)
	d.leftFor(c, "left", b, out.Left, tx.FlowLeftOpen)
	d.factRow(c, d.facts(out.Checks, out.Settled, out.ItemsDone, len(out.Left)), askPlace{w: room}.narrow())
	where := func(key string, mark func(), name, text string) {
		ui.Row(c.Key(key)).FillWidth().Gap(5).AlignItems(ui.Start).Children(func() {
			ui.Box(c.Key("mark")).Size(13, 18).Center().Shrink(0).Children(mark)
			d.line(c, name, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Shrink(0).Margin(1, 0, 0, 0)
			d.text(c.Key("text"), text, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0).MaxLines(3).Selectable()
		})
	}
	for _, a := range out.After {
		where("after:"+a.Node, func() { ui.Image(c, doneMark).Size(13, 13).TextColor(d.p.Success) }, say(tx, a.Name), a.Text)
	}
	if len(out.After) == 0 && b.run.Worktree && b.run.Branch != "" {
		where("branch", func() { kit.AgentBranchIcon.DrawView(c, 11, d.tones.Tertiary, sfsymbols.Medium, true) }, tx.FlowMadeBranch(), b.run.Branch)
	}
	d.remarks(c, b)
	if b.reads {
		d.whole(c, out.Whole)
	}
	d.madeFoot(c, b)
}

// madeFoot opens the rest: all of what was left, and the session that made it.
func (d *pen) madeFoot(c *ui.Context, b *board) {
	out := b.made
	long := len([]rune(out.Whole)) >= len([]rune(out.Short))+40
	if !long && out.Session == nil {
		return
	}
	button := func(key, word string, run func()) {
		kit.PageGhostButton(c, key, d.p, word, func() { d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text) }).
			Padding(0, 10).Height(kit.TouchReach(c, 28)).Border(.5, d.p.Text.Alpha(.16)).OnClick(run)
	}
	ui.Row(c.Key("foot")).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if long {
			word := d.tx.FlowWholeText()
			if b.reads {
				word = d.tx.FlowWholeLess()
			}
			button("whole", word, func() { b.reads = !b.reads })
		}
		if ref := out.Session; ref != nil {
			button("session", d.openWord(nil), func() {
				if !d.ctl.host.OpenChat(b.entry.ServerID, *ref) {
					d.ctl.host.QueueToast("info", d.tx.FlowSessionGone(), "")
				}
			})
		}
	})
}

// ownerMade is what the last run of an owner made.
func (d *pen) ownerMade(c *ui.Context, a OwnerArgs, e *agentchat.FlowEntry) {
	if e.EndedHow == agentproto.FlowStopped {
		return
	}
	b := d.ctl.part(d.tx, e)
	if b == nil || b.made == nil {
		return
	}
	d.madeBox(c).Margin(4, 0, 8, 0).Children(func() { d.made(c, b, a.W-24) })
}
