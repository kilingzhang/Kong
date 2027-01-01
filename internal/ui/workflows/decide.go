package workflows

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The question of a run with all it takes to answer it (docs/specs/workflows.md
// 7.1). It looks the same wherever the run asks: over the message box of a chat,
// on the canvas, in a task, and on a phone.

// PictureRef is a picture at a path on one of the user's computers.
type PictureRef struct {
	ServerID, Path string
}

// askPlace is where a question shows.
type askPlace struct {
	// place names it among the places that show the same question, and w is the
	// room it has.
	place string
	w     float32
	// chat says that the words are written in the message box of a chat. Else
	// the question has a field of its own.
	chat bool
	// foot says that the answers stand under what scrolls (panelAnswers), so
	// that a long plan does not push them out of sight.
	foot bool
}

// narrow reports whether what stands side by side has to go one under the
// other.
func (o askPlace) narrow() bool { return o.w < 420 }

// wholeH is the most room that all of what a node left takes in a question.
const wholeH = float32(260)

// asksWords says in a line what kind of question a run asks.
func (d *pen) asksWords(b *board) string {
	tx, dec := d.tx, b.ask
	switch dec.Kind {
	case agentproto.FlowDecidePlan:
		return tx.FlowAsksPlan()
	case agentproto.FlowDecideResult:
		return tx.FlowAsksResult()
	case agentproto.FlowDecideOpen:
		return tx.FlowAsksOpen(len(dec.Open))
	case agentproto.FlowDecideReach:
		return tx.FlowAsksReach(say(tx, dec.Name))
	case agentproto.FlowDecideRun:
		return tx.FlowAsksRun()
	case agentproto.FlowDecideScript:
		return tx.FlowAsksScript()
	}
	return tx.FlowAsksStuck()
}

// sayHint is what stands in the field for the words while it is empty.
func (d *pen) sayHint(b *board) string {
	switch b.ask.Kind {
	case agentproto.FlowDecidePlan:
		return d.tx.FlowSayPlan()
	case agentproto.FlowDecideOpen:
		return d.tx.FlowSayOpen()
	}
	return d.tx.FlowSayResult()
}

// answerLabel is what the button of an answer says: what a press does.
func (d *pen) answerLabel(b *board, a agentproto.FlowDecideAnswer) string {
	tx, dec := d.tx, b.ask
	names := func(ids []string) string {
		all := b.names(ids)
		for i := range all {
			all[i] = say(tx, all[i])
		}
		return strings.Join(all, tx.FlowListComma())
	}
	switch {
	case dec.Kind == agentproto.FlowDecideScript:
		n := b.node(dec.Node)
		return (&ink{d: d, b: b}).answerWord(n, answer{exit: a.Exit, name: a.Name})
	case a.Name != "":
		return say(tx, a.Name)
	case dec.Kind == agentproto.FlowDecidePlan:
		return tx.FlowYesPlan()
	case dec.Kind == agentproto.FlowDecideReach:
		return tx.FlowYesReach(say(tx, dec.Name))
	case dec.Kind == agentproto.FlowDecideRun:
		return tx.FlowGoAhead()
	case len(a.Covers) > 0:
		return tx.FlowYesAnd(names(a.Covers))
	case len(a.Holds) > 0 && slices.ContainsFunc(dec.Answers, func(o agentproto.FlowDecideAnswer) bool { return len(o.Covers) > 0 }):
		return tx.FlowYesOnly(names(a.Holds))
	}
	n := b.node(dec.Node)
	if n == nil {
		return tx.FlowExitAgree()
	}
	return exitName(tx, n.FlowNode, a.Exit)
}

// answerAct is what a press on an answer asks of the run, with the findings
// that the user left ticked.
func (d *pen) answerAct(b *board, a agentproto.FlowDecideAnswer) agentproto.FlowAct {
	in := agentproto.FlowAct{Do: agentproto.FlowDoAnswer, Node: b.ask.Node, Exit: a.Exit, Covers: a.Covers}
	if off := d.ctl.questionOf(b).off; b.ticks() && len(off) > 0 {
		in.Pick = b.ticked(off)
	}
	return in
}

// ticked are the findings that the user left ticked. One that is a task of its
// own is none of the run's any more.
func (b *board) ticked(off map[string]bool) (keys []string) {
	for _, f := range b.ask.Open {
		if !off[f.Key] && !b.filed(f) {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// ticks reports whether the user picks among the findings: an answer leads to
// somebody who settles them.
func (b *board) ticks() bool {
	if b.ask.Kind != agentproto.FlowDecideOpen {
		return false
	}
	return slices.ContainsFunc(b.ask.Answers, b.takesPicked)
}

// takesPicked reports whether an answer hands the findings to a node that
// works on them.
func (b *board) takesPicked(a agentproto.FlowDecideAnswer) bool {
	return slices.ContainsFunc(b.graph.Out(b.ask.Node, a.Exit), func(w agentproto.FlowWire) bool {
		to := b.node(w.To)
		return to != nil && to.Kind == agentproto.FlowNodeAgent && !b.graph.Back(w.ID)
	})
}

// pickAsked picks the node that asks as soon as it does, so that the canvas has
// its question at once, and lets it go when it is answered. The end of a run
// that made something is picked too: its panel shows what.
func (b *board) pickAsked() {
	visit, node := "", ""
	if b.asks {
		visit, node = b.ask.Visit+":"+b.ask.Node, b.ask.Node
	} else if end := b.madeAt(); end != nil {
		visit, node = end.visit.ID+":"+end.ID, end.ID
	}
	if visit == b.seen {
		return
	}
	if _, was, _ := strings.Cut(b.seen, ":"); was != "" && b.sel == was {
		b.sel = ""
	}
	if b.seen = visit; node != "" && b.sel == "" && b.card == nil && b.fits == nil && b.cost == nil {
		b.sel = node
	}
}

// letAskedGo undoes that where the page became a phone's: a picked node is a
// sheet over the whole page there, which opens with a press.
func (b *board) letAskedGo() {
	if _, asked, _ := strings.Cut(b.seen, ":"); asked != "" && b.sel == asked {
		b.sel = ""
	}
	b.seen = ""
}

// question draws what the run on b asks, and how it is answered.
func (d *pen) question(b *board, o askPlace) {
	q := d.ctl.questionOf(b)
	r := q.reply(o.place)
	dec := b.ask
	ui.Column().Style(wide, s.MinWidth(0), s.Gap(10), stays, d.fades(r)).Children(func() {
		d.questionText(b)
		if dec.Kind == agentproto.FlowDecidePlan {
			d.questionItems(dec.Items, o)
		}
		d.questionOpen(b, q)
		d.pictures(b.picturesOf(d, dec.Pictures), o.w)
		d.questionFacts(b, o)
		if dec.Leaves != "" {
			d.text(agentproto.PlainDigestText(dec.Leaves), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.5)).Selectable()
		}
		if len(dec.Differs) > 0 {
			d.questionDiffers(b)
		}
		live.Show(func() bool { return r.whole }, func() { d.whole(dec.Whole) })
		if !o.foot {
			d.questionAnswers(b, o, q, r)
		}
	})
}

// questionText is the sentence of the question: what is planned, what came of
// it, or what is asked.
func (d *pen) questionText(b *board) {
	dec := b.ask
	line := func(words string, tone s.Color) {
		if words != "" {
			d.text(words, kit.FontBody, kit.WeightRegular, tone).Style(s.LineHeight(1.5)).Selectable()
		}
	}
	asks := kit.FlowWhy(d.tx, say(d.tx, dec.Asks))
	switch dec.Kind {
	case agentproto.FlowDecideRun, agentproto.FlowDecideScript, agentproto.FlowDecideStuck:
		line(asks, d.p.Text)
	case agentproto.FlowDecideOpen:
		line(dec.Short, d.p.Text)
		if len(dec.Answers) > 0 {
			line(asks, d.tones.Secondary)
		}
	default:
		line(cmp.Or(dec.Short, asks), d.p.Text)
	}
}

// questionItems are the pieces of a plan, each with what proves it.
func (d *pen) questionItems(items []agentproto.FlowItem, o askPlace) {
	if len(items) == 0 {
		return
	}
	ui.Column().Style(wide, s.Gap(7)).Children(func() {
		for i, it := range items {
			it.Text, it.Proof = agentproto.PlainDigestText(it.Text), agentproto.PlainDigestText(it.Proof)
			ui.Row().Key(i).Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
				ui.Box().Style(s.MinWidth(18), s.Height(18), s.Radius(9), s.Margin(1, 0, 0, 0), centre, stays, s.Background(d.p.Text.Alpha(.07))).Children(func() {
					d.line(strconv.Itoa(i+1), kit.FontCaption, kit.WeightStrong, d.tones.Secondary).Style(digits)
				})
				proof := ""
				if it.Proof != "" {
					proof = d.tx.FlowItemProof(it.Proof)
				}
				if o.narrow() {
					ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
						d.text(it.Text, kit.FontBody, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.45)).Selectable()
						if proof != "" {
							d.text(proof, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.45)).Selectable()
						}
					})
					return
				}
				d.text(it.Text, kit.FontBody, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.45), takesRest).Selectable()
				if proof != "" {
					d.text(proof, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.55), s.MaxWidth(o.w*.46), stays, s.TextAlign(s.End)).Selectable()
				}
			})
		}
	})
}

// questionOpen are the findings the answer is about. Where it hands them on,
// each has a tick, and the ones without stay behind.
func (d *pen) questionOpen(b *board, q *asking) {
	if len(b.ask.Open) == 0 {
		return
	}
	ticks := b.ticks()
	ui.Column().Style(wide, s.Gap(4)).Children(func() {
		for _, f := range b.ask.Open {
			key := f.Key
			if !ticks {
				d.findingRow("open:"+key, b, f, false, func() {
					ui.Row().Style(takesRest, s.Padding(8, 0, 8, 10), s.Gap(8), s.Align(s.Start)).Children(func() {
						kit.RenderStatusDot(6, d.st.Pending).Key("dot").Style(s.Margin(7, 4, 0, 3))
						d.findingWords(b, f, live.Just(d.p.Text))
					})
				})
				continue
			}
			on := live.Of(func() bool { return !q.off[key] && !b.filed(f) })
			// What makes a task of it stands beside the box to tick, not in it:
			// a button inside another cannot be reached with the keyboard.
			d.findingRow("open:"+key, b, f, !b.filed(f), func() {
				ui.ButtonBase().Key("found").Role(ui.RoleCheckBox).Checked(on).Style(takesRest, s.Padding(8, 0, 8, 10), s.Radius(9), s.Gap(10), s.Align(s.Start), s.Justify(s.Start)).
					KeepFocus().FocusRing(false).Label(b.finding(d.tx, f, false)).Disabled(b.filed(f)).OnClick(func() {
					if on() {
						q.off[key] = true
					} else {
						delete(q.off, key)
					}
				}).Children(func() {
					d.tick(on)
					d.findingWords(b, f, func() s.Color {
						if on() {
							return d.p.Text
						}
						return d.tones.Secondary
					})
				})
			})
		}
		if ticks {
			live.View(func() {
				left := live.Read(func() []agentproto.FlowFinding {
					return slices.DeleteFunc(slices.Clone(b.ask.Open), func(f agentproto.FlowFinding) bool { return !q.off[f.Key] })
				})
				d.fileAll(b, left, d.tx.FlowFileUnticked)
			})
		} else if len(b.ask.Open) > 1 {
			d.fileAll(b, b.ask.Open, d.tx.FlowFileAll)
		}
	})
}

func (d *pen) tick(on func() bool) {
	ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4.5), centre, stays, s.Margin(1, 0, 0, 0), s.BorderWidth(1), s.BorderColor(d.p.Text.Alpha(.28)),
		s.When(on, s.BorderWidth(0), s.Background(d.p.Accent))).Children(func() {
		ui.Show(on, func() { doneIcon.DrawView(9, d.p.AccentOnSolid, sfsymbols.Bold, true) })
	})
}

// picturesOf says on which computer each picture of a run lies: on that of the
// session that took it, else on the one that keeps the run.
func (b *board) picturesOf(d *pen, all []agentproto.FlowPicture) []PictureRef {
	out := make([]PictureRef, 0, len(all))
	for _, p := range all {
		at := b.home()
		if p.Device != "" {
			dev, _ := d.ctl.host.Computer(p.Device)
			if dev.ServerID == "" {
				continue
			}
			at = dev.ServerID
		}
		out = append(out, PictureRef{ServerID: at, Path: p.Path})
	}
	return out
}

// pictures are the pictures of a question or a result in one line. A press
// shows them large.
func (d *pen) pictures(all []PictureRef, room float32) {
	var refs []PictureRef
	var shots []kit.Picture
	for _, ref := range all {
		if p := d.ctl.host.Picture(ref); !p.Gone {
			p.Name = kit.RemotePathBase(ref.Path)
			refs, shots = append(refs, ref), append(shots, p)
		}
	}
	kit.PictureStrip(d.p, shots, room, func(i int) { d.ctl.host.OpenPictures(refs, i) })
}

// facts are what Kong knows of a piece of work for sure, each in a few words.
func (d *pen) facts(checks, settled, items, open int) []string {
	var out []string
	if checks > 0 {
		out = append(out, d.tx.FlowFactsChecks(checks))
	}
	switch {
	case settled > 0 && open > 0:
		out = append(out, d.tx.FlowFactsSettledSome(settled))
	case settled > 0:
		out = append(out, d.tx.FlowFactsSettled(settled))
	}
	if items > 0 {
		out = append(out, d.tx.FlowFactsItems(items))
	}
	return out
}

func (d *pen) factRow(facts []string, narrow bool) {
	if len(facts) == 0 {
		return
	}
	along := s.Of(s.Direction(s.Horizontal), s.Gap(16), middle)
	if narrow {
		along = s.Of(s.Direction(s.Vertical), s.Gap(5))
	}
	ui.Box().Style(wide, along).Children(func() {
		for i, f := range facts {
			ui.Row().Key(i).Style(s.Gap(5), middle, stays).Children(func() {
				ui.Image(doneMark).Style(s.Width(13), s.Height(13), s.TextColor(d.p.Success))
				d.line(f, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			})
		}
	})
}

func (d *pen) questionFacts(b *board, o askPlace) {
	dec := b.ask
	d.factRow(d.facts(dec.Checks, dec.Settled, dec.ItemsDone, len(dec.Open)), o.narrow())
}

// questionDiffers says what the run changed against its Workflow since the
// user said yes last: this yes is for that too. A press shows the list.
func (d *pen) questionDiffers(b *board) {
	parts := make([]string, 0, len(b.ask.Differs))
	for _, fit := range b.ask.Differs {
		parts = append(parts, d.fitShort(fit))
	}
	words, run := d.tx.FlowFitsLine(strings.Join(parts, d.tx.FlowListSep())), b.key.run
	ui.ButtonBase().Key("differs").Group().Style(wide, s.MinHeight(kit.TouchReach(20)), s.Gap(5), middle, s.Justify(s.Start)).KeepFocus().FocusRing(false).Label(words).OnClick(func() {
		if d.ctl.board == b {
			d.ctl.openFits(b)
			return
		}
		d.ctl.showRun(run, "")
		d.ctl.board.fits = &fitList{}
	}).Children(func() {
		line := d.text(words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.5), s.MaxLines(2), gives)
		if !kit.HasTouchPointer() {
			line.Style(s.GroupHover(s.TextColor(d.tones.Secondary)))
		}
		goIcon.DrawView(8, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
	})
}

// whole is all that a node left, in a room of its own.
func (d *pen) whole(text string) {
	ui.ScrollView().Style(wide, s.MaxHeight(wholeH), s.Radius(9), stays, s.Background(d.p.Text.Alpha(.035))).Children(func() {
		ui.Column().Style(wide, s.Padding(10, 12)).Children(func() {
			d.ctl.host.RenderText(text, d.p.Text)
		})
	})
}

// wholeWord is the button that opens all of what the node before left, "" when
// the question says it already or the user can look at it.
func (d *pen) wholeWord(dec agentproto.FlowDecision) string {
	if len([]rune(dec.Whole)) < len([]rune(dec.Short))+40 {
		return ""
	}
	switch dec.Kind {
	case agentproto.FlowDecidePlan:
		return d.tx.FlowWholePlan()
	case agentproto.FlowDecideResult, agentproto.FlowDecideReach:
		if len(dec.Pictures) == 0 {
			return d.tx.FlowWholeText()
		}
	}
	return ""
}

// questionAnswers is the foot of a question: its answers, or while the user
// writes, what sending that does.
func (d *pen) questionAnswers(b *board, o askPlace, q *asking, r *reply) {
	own := b.takesWords() && !o.chat
	if own {
		live.Sync(func() {
			if !b.asks || !b.takesWords() {
				return
			}
			r.write(r.own.text, d.ctl.now())
			all := d.meanings(b, false)
			d.read(b, r, all)
			if _, known := d.means(b, r, all); known && r.sent && !r.busy {
				d.answerIn(b, r, all) // Return came before the words were read
			}
		})
	}
	live.View(func() {
		if live.Read(func() bool { return b.takesWords() && r.text != "" }) {
			d.says(b, o, r)
			return
		}
		d.answerRow(b, o, q, r)
	})
	if own {
		d.sayField(b, r)
	}
}

func (d *pen) answerRow(b *board, o askPlace, q *asking, r *reply) {
	dec := b.ask
	whole, tools := d.wholeWord(dec), d.stuckTools(b)
	hint := ""
	if o.chat && b.takesWords() && !o.narrow() {
		switch dec.Kind {
		case agentproto.FlowDecidePlan:
			hint = d.tx.FlowHintPlan()
		case agentproto.FlowDecideOpen:
			hint = d.tx.FlowHintOpen()
		default:
			hint = d.tx.FlowHintResult()
		}
	}
	if len(dec.Answers) == 0 && whole == "" && len(tools) == 0 && hint == "" {
		return
	}
	h := kit.TouchReach(28)
	faint := s.Disabled(s.Opacity(.225)) // half of what a button that is off shows
	quiet := func(key, word string, off func() bool, run func()) {
		kit.PageGhostButton(key, d.p, word, func() { d.line(word, kit.FontLabel, kit.WeightMedium, d.p.Text) }).
			Style(s.Padding(0, 10), s.Height(h), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16)), faint).Disabled(off).OnClick(run)
	}
	busy := live.Of(func() bool { return r.busy })
	ui.Row().Style(wide, s.Gap(8), s.Wrap(true), middle).Children(func() {
		for i, a := range dec.Answers {
			word := d.answerLabel(b, a)
			off := live.Of(func() bool { return r.busy || b.takesPicked(a) && b.ticks() && len(b.ticked(q.off)) == 0 })
			give := func() { d.give(b, r, d.answerAct(b, a)) }
			if i > 0 {
				quiet(answerKey(a), word, off, give)
				continue
			}
			kit.PageSolidButton(answerKey(a), d.p, word, h, kit.FontLabel, false).Style(faint).Disabled(off).OnClick(give)
		}
		for _, t := range tools {
			quiet("tool:"+t.do, d.toolWord(b.node(dec.Node), t.do), busy, func() { d.doTool(b, b.node(dec.Node), t.do) })
		}
		if whole != "" {
			live.From(func() bool { return r.whole }, func(open bool) {
				word := whole
				if open {
					word = d.tx.FlowWholeLess()
				}
				quiet("whole", word, live.Just(false), func() { r.whole = !r.whole })
			})
		}
		if hint != "" {
			ui.Spacer()
			d.line(hint, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(gives)
		}
	})
}

// stuckTools are what can be done by hand to a node that a run stands still
// at. Sending it back is said in words.
func (d *pen) stuckTools(b *board) []tool {
	n := b.node(b.ask.Node)
	if b.ask.Kind != agentproto.FlowDecideStuck || n == nil {
		return nil
	}
	return slices.DeleteFunc(b.tools(n), func(t tool) bool { return t.do == agentproto.FlowDoBack || t.do == agentproto.FlowDoGive })
}

// saysNow is what sending the words under a question does.
type saysNow struct {
	words string
	icon  kit.IconRef
	tone  s.Color
}

func (d *pen) saysNow(b *board, o askPlace, r *reply) saysNow {
	if !b.takesWords() {
		return saysNow{} // the question was answered meanwhile
	}
	m, known := d.means(b, r, d.meanings(b, o.chat))
	switch {
	case !known && (r.unread == r.text || !d.ctl.flows().CanChoose(d.ctl.models(b.home()))):
		return saysNow{d.tx.FlowSaysPick(), moreIcon, d.p.Text}
	case !known:
		return saysNow{d.tx.FlowSaysReading(), kit.IconRef{}, d.p.Text}
	case m.holds && r.sure == r.text:
		return saysNow{d.tx.FlowSaysAgain(m.pick), m.icon, d.st.Pending}
	case m.chat:
		return saysNow{m.says, m.icon, d.p.Text}
	case m.to == "":
		return saysNow{m.says, m.icon, d.p.Success}
	}
	return saysNow{m.says, m.icon, d.st.Pending}
}

// says is what sending the words does, over where they are written. A press
// opens what else it could do.
func (d *pen) says(b *board, o askPlace, r *reply) {
	live.From(func() saysNow { return d.saysNow(b, o, r) }, func(now saysNow) {
		fill := now.tone.Alpha(.12)
		if now.tone == d.p.Text {
			fill = d.p.Text.Alpha(.06)
		}
		pill := ui.ButtonBase().Key("says").Style(s.MinHeight(kit.TouchReach(30)), s.MaxWidth(o.w), s.Padding(4, 10), s.Gap(7), s.Radius(8), middle, s.AlignSelf(s.Start), stays, s.Background(fill)).KeepFocus().FocusRing(false).Label(now.words)
		d.menu(pill, "flow-says:"+o.place+":"+b.key.run, d.tx.FlowSaysMenu(), func() []menuItem { return d.saysItems(b, o, r) })
		if d.phone || kit.IsPhoneWorkspace() {
			pill.Role(ui.RolePopUpButton)
		}
		pill.Children(func() {
			if now.icon.SVG != nil {
				now.icon.DrawView(11, now.tone, sfsymbols.Medium, true).Style(stays)
			} else {
				kit.RenderPixelOrbitSpinner(11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
			}
			d.text(now.words, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.4), gives)
			downIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		})
	})
}

// saysItems are the things the words could do.
func (d *pen) saysItems(b *board, o askPlace, r *reply) (items []menuItem) {
	all := d.meanings(b, o.chat)
	if len(all) == 0 {
		return nil
	}
	now, known := d.means(b, r, all)
	pick := func(m meaning) menuItem {
		return menuItem{icon: &m.icon, label: m.pick, on: known && m.key == now.key, run: func() { r.picked, r.sure = m.key, "" }}
	}
	for i, m := range all {
		if i > 0 && (m.to == "") != (all[i-1].to == "") {
			items = append(items, menuItem{line: true})
		}
		items = append(items, pick(m))
	}
	for i, m := range all {
		if over, ok := d.startsOver(b, m); ok {
			if i == 0 {
				items = append(items, menuItem{line: true})
			}
			items = append(items, pick(over))
		}
	}
	return items
}

// sayField is the field of a question that shows away from a message box:
// what is written there answers it.
func (d *pen) sayField(b *board, r *reply) {
	in := d.wordsField(wordsField{
		draft: &r.own, hint: d.sayHint(b), off: live.Of(func() bool { return r.busy }),
		send: func() {
			r.write(r.own.text, d.ctl.now())
			d.answerIn(b, r, d.meanings(b, false))
		},
	})
	live.Sync(func() {
		if b.write {
			b.write = false
			in.Focus()
		}
	})
}
