package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func (d *pen) madeBox() ui.Element {
	tone := d.p.Success
	return ui.Column().Style(wide, s.Padding(10, 12, 12, 12), s.Radius(11), s.Gap(8), s.Background(tone.Alpha(.06)), s.BorderWidth(.5), s.BorderColor(tone.Alpha(.22)))
}

// madeTop says that the run on b is over, and how long it took.
func (d *pen) madeTop(b *board) {
	ui.Row().Style(wide, s.Gap(6), middle).Children(func() {
		words, _ := d.runWords(b.entry)
		if b.run.EndName != "" {
			words = say(d.tx, b.run.EndName)
		}
		d.line(words, kit.FontCaption, kit.WeightMedium, d.p.Success.Mix(d.p.Text, .35)).Style(takesRest)
		if b.run.EndedAtMs > b.run.StartedAtMs && b.run.StartedAtMs > 0 {
			d.line(d.took(b.run.EndedAtMs-b.run.StartedAtMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
		}
	})
}

// made draws what came of the run on b.
func (d *pen) made(b *board, room float32) {
	tx, out := d.tx, b.made
	if out.Short != "" {
		d.text(out.Short, kit.FontBody, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.5)).Selectable()
	}
	d.pictures(b.picturesOf(d, out.Pictures), room)
	d.leftFor("left", b, out.Left, tx.FlowLeftOpen)
	d.factRow(d.facts(out.Checks, out.Settled, out.ItemsDone, len(out.Left)), askPlace{w: room}.narrow())
	where := func(key string, mark func(), name, text string) {
		ui.Row().Key(key).Style(wide, s.Gap(5), s.Align(s.Start)).Children(func() {
			ui.Box().Style(square(13, 18)).Children(mark)
			d.line(name, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Style(stays, s.Margin(1, 0, 0, 0))
			d.text(text, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.45), takesRest, s.MaxLines(3)).Selectable()
		})
	}
	for _, a := range out.After {
		where("after:"+a.Node, func() { ui.Image(doneMark).Style(s.Width(13), s.Height(13), s.TextColor(d.p.Success)) }, say(tx, a.Name), a.Text)
	}
	if len(out.After) == 0 && b.run.Worktree && b.run.Branch != "" {
		where("branch", func() { kit.AgentBranchIcon.DrawView(11, d.tones.Tertiary, sfsymbols.Medium, true) }, tx.FlowMadeBranch(), b.run.Branch)
	}
	d.remarks(b)
	live.Show(func() bool { return b.reads }, func() { d.whole(out.Whole) })
	d.madeFoot(b)
}

// madeFoot opens the rest: all of what was left, and the session that made it.
func (d *pen) madeFoot(b *board) {
	out := b.made
	long := len([]rune(out.Whole)) >= len([]rune(out.Short))+40
	if !long && out.Session == nil {
		return
	}
	button := func(key, word string, run func()) {
		kit.PageGhostButton(key, d.p, word, func() { d.line(word, kit.FontLabel, kit.WeightMedium, d.p.Text) }).
			Style(s.Padding(0, 10), s.Height(kit.TouchReach(28)), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16))).OnClick(run)
	}
	ui.Row().Style(wide, s.Gap(8), s.Wrap(true), middle).Children(func() {
		if long {
			live.From(func() bool { return b.reads }, func(open bool) {
				word := d.tx.FlowWholeText()
				if open {
					word = d.tx.FlowWholeLess()
				}
				button("whole", word, func() { b.reads = !b.reads })
			})
		}
		if ref := out.Session; ref != nil {
			button("session", d.openWord(nil), func() { d.ctl.host.OpenChat(b.entry.ServerID, *ref) })
		}
	})
}

// ownerMade is what the last run of an owner made.
func (d *pen) ownerMade(a OwnerArgs, id string) {
	d.partOf(id, func(b *board) {
		if b != nil && b.made != nil && b.run.EndedHow != agentproto.FlowStopped {
			d.madeBox().Style(s.Margin(4, 0, 8, 0)).Children(func() { d.made(b, live.Read(a.W)-24) })
		}
	})
}
