package workflows

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
func (d *pen) question(c *ui.Context, b *board, o askPlace) {
	q := d.ctl.questionOf(b)
	r := q.reply(o.place)
	dec := b.ask
	box := ui.Column(c.Key("question")).FillWidth().MinWidth(0).Gap(10).Shrink(0).Children(func() {
		d.questionText(c, b)
		if dec.Kind == agentproto.FlowDecidePlan {
			d.questionItems(c, dec.Items, o)
		}
		d.questionOpen(c, b, q)
		d.pictures(c, b.picturesOf(d, dec.Pictures), o.w)
		d.questionFacts(c, b, o)
		if dec.Leaves != "" {
			d.text(c.Key("leaves"), agentproto.PlainDigestText(dec.Leaves), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.5).Selectable()
		}
		if len(dec.Differs) > 0 {
			d.questionDiffers(c, b)
		}
		if r.whole {
			d.whole(c, dec.Whole)
		}
		if !o.foot {
			d.questionAnswers(c, b, o, q, r)
		}
	})
	if r.busy {
		box.Opacity(.6)
	}
}

// questionText is the sentence of the question: what is planned, what came of
// it, or what is asked.
func (d *pen) questionText(c *ui.Context, b *board) {
	dec := b.ask
	line := func(key, words string, tone ui.Color) {
		if words != "" {
			d.text(c.Key(key), words, kit.FontBody, kit.WeightRegular, tone).LineHeight(1.5).Selectable()
		}
	}
	asks := kit.FlowWhy(d.tx, say(d.tx, dec.Asks))
	switch dec.Kind {
	case agentproto.FlowDecideRun, agentproto.FlowDecideScript, agentproto.FlowDecideStuck:
		line("asks", asks, d.p.Text)
		return
	case agentproto.FlowDecideOpen:
		line("short", dec.Short, d.p.Text)
		if len(dec.Answers) > 0 {
			line("asks", asks, d.tones.Secondary)
		}
		return
	}
	if dec.Short == "" {
		line("asks", asks, d.p.Text)
		return
	}
	line("short", dec.Short, d.p.Text)
}

// questionItems are the pieces of a plan, each with what proves it.
func (d *pen) questionItems(c *ui.Context, items []agentproto.FlowItem, o askPlace) {
	if len(items) == 0 {
		return
	}
	ui.Column(c.Key("items")).FillWidth().Gap(7).Children(func() {
		for i, it := range items {
			it.Text, it.Proof = agentproto.PlainDigestText(it.Text), agentproto.PlainDigestText(it.Proof)
			ui.Row(c.Key(i)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Box(c.Key("n")).MinWidth(18).Height(18).Radius(9).Margin(1, 0, 0, 0).Center().Shrink(0).Background(d.p.Text.Alpha(.07)).Children(func() {
					d.line(c, strconv.Itoa(i+1), kit.FontCaption, kit.WeightStrong, d.tones.Secondary).FontFeatures("tnum")
				})
				proof := ""
				if it.Proof != "" {
					proof = d.tx.FlowItemProof(it.Proof)
				}
				if o.narrow() {
					ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
						d.text(c, it.Text, kit.FontBody, kit.WeightMedium, d.p.Text).LineHeight(1.45).Selectable()
						if proof != "" {
							d.text(c, proof, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45).Selectable()
						}
					})
					return
				}
				d.text(c, it.Text, kit.FontBody, kit.WeightMedium, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0).Selectable()
				if proof != "" {
					d.text(c, proof, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.55).MaxWidth(o.w * .46).Shrink(0).TextAlign(ui.End).Selectable()
				}
			})
		}
	})
}

// questionOpen are the findings the answer is about. Where it hands them on,
// each has a tick, and the ones without stay behind.
func (d *pen) questionOpen(c *ui.Context, b *board, q *asking) {
	if len(b.ask.Open) == 0 {
		return
	}
	ticks := b.ticks()
	ui.Column(c.Key("open")).FillWidth().Gap(4).Children(func() {
		for _, f := range b.ask.Open {
			key := f.Key
			on := !q.off[key] && !b.filed(f)
			if !ticks {
				d.findingRow(c, "open:"+key, b, f, false, func() {
					ui.Row(c.Key("found")).Grow(1).Basis(0).MinWidth(0).Padding(8, 0, 8, 10).Gap(8).AlignItems(ui.Start).Children(func() {
						ui.Box(c.Key("dot")).Size(5, 5).Radius(2.5).Margin(7, 4, 0, 3).Background(d.st.Pending).Shrink(0)
						d.findingWords(c, b, f, d.p.Text)
					})
				})
				continue
			}
			// What makes a task of it stands beside the box to tick, not in it:
			// a button inside another cannot be reached with the keyboard.
			d.findingRow(c, "open:"+key, b, f, !b.filed(f), func() {
				box := ui.ButtonBase(c.Key("found")).Role(ui.RoleCheckBox).Checked(on).Grow(1).Basis(0).MinWidth(0).Padding(8, 0, 8, 10).Radius(9).Gap(10).AlignItems(ui.Start).Justify(ui.Start).
					KeepFocus().FocusRing(false).Label(b.finding(d.tx, f, false)).Disabled(b.filed(f))
				box.OnClick(func() {
					if on {
						q.off[key] = true
					} else {
						delete(q.off, key)
					}
				})
				box.Children(func() {
					d.tick(c, on)
					tone := d.p.Text
					if !on {
						tone = d.tones.Secondary
					}
					d.findingWords(c, b, f, tone)
				})
			})
		}
		if ticks {
			d.fileAll(c, b, slices.DeleteFunc(slices.Clone(b.ask.Open), func(f agentproto.FlowFinding) bool { return !q.off[f.Key] }), d.tx.FlowFileUnticked)
		} else if len(b.ask.Open) > 1 {
			d.fileAll(c, b, b.ask.Open, d.tx.FlowFileAll)
		}
	})
}

func (d *pen) tick(c *ui.Context, on bool) {
	box := ui.Box(c.Key("tick")).Size(16, 16).Radius(4.5).Center().Shrink(0).Margin(1, 0, 0, 0)
	if !on {
		box.Border(1, d.p.Text.Alpha(.28))
		return
	}
	box.Background(d.p.Accent).Children(func() { doneIcon.DrawView(c, 9, d.p.AccentOnSolid, sfsymbols.Bold, true) })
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
func (d *pen) pictures(c *ui.Context, all []PictureRef, room float32) {
	var refs []PictureRef
	var shots []kit.Picture
	for _, ref := range all {
		if p := d.ctl.host.Picture(ref); !p.Gone {
			p.Name = kit.RemotePathBase(ref.Path)
			refs, shots = append(refs, ref), append(shots, p)
		}
	}
	kit.PictureStrip(c, d.p, shots, room, func(i int) { d.ctl.host.OpenPictures(refs, i) })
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

func (d *pen) factRow(c *ui.Context, facts []string, narrow bool) {
	if len(facts) == 0 {
		return
	}
	box := ui.Box(c.Key("facts")).FillWidth()
	if narrow {
		box.Column().Gap(5)
	} else {
		box.Row().Gap(16).AlignItems(ui.Center)
	}
	box.Children(func() {
		for i, f := range facts {
			ui.Row(c.Key(i)).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Image(c, doneMark).Size(13, 13).TextColor(d.p.Success)
				d.line(c, f, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			})
		}
	})
}

func (d *pen) questionFacts(c *ui.Context, b *board, o askPlace) {
	dec := b.ask
	d.factRow(c, d.facts(dec.Checks, dec.Settled, dec.ItemsDone, len(dec.Open)), o.narrow())
}

// questionDiffers says what the run changed against its Workflow since the
// user said yes last: this yes is for that too. A press shows the list.
func (d *pen) questionDiffers(c *ui.Context, b *board) {
	parts := make([]string, 0, len(b.ask.Differs))
	for _, fit := range b.ask.Differs {
		parts = append(parts, d.fitShort(fit))
	}
	words, run := d.tx.FlowFitsLine(strings.Join(parts, d.tx.FlowListSep())), b.key.run
	line := ui.ButtonBase(c.Key("differs")).FillWidth().MinHeight(kit.TouchReach(c, 20)).Gap(5).AlignItems(ui.Center).Justify(ui.Start).KeepFocus().FocusRing(false).Label(words)
	line.OnClick(func() {
		if d.ctl.board == b {
			d.ctl.openFits(b)
			return
		}
		d.ctl.showRun(run, "")
		d.ctl.board.fits = &fitList{}
	})
	line.Children(func() {
		tone := d.tones.Tertiary
		if kit.TouchHover(c, line) {
			tone = d.tones.Secondary
		}
		d.text(c, words, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.5).MaxLines(2).Shrink(1).MinWidth(0)
		goIcon.DrawView(c, 8, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
}

// whole is all that a node left, in a room of its own.
func (d *pen) whole(c *ui.Context, text string) {
	ui.Scroll(c.Key("whole")).FillWidth().MaxHeight(wholeH).Radius(9).Shrink(0).Background(d.p.Text.Alpha(.035)).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Padding(10, 12).Children(func() {
			d.ctl.host.RenderText(c, text, d.p.Text)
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
func (d *pen) questionAnswers(c *ui.Context, b *board, o askPlace, q *asking, r *reply) {
	words := b.takesWords()
	if words && !o.chat {
		r.write(r.own.text, d.now)
		all := d.meanings(b, false)
		d.read(c, b, r, all)
		if _, known := d.means(b, r, all); known && r.sent && !r.busy {
			d.answerIn(b, r, all) // Return came before the words were read
		}
	}
	switch {
	case words && r.text != "":
		d.says(c, b, o, r)
	default:
		d.answerRow(c, b, o, q, r)
	}
	if words && !o.chat {
		d.sayField(c, b, r)
	}
}

func (d *pen) answerRow(c *ui.Context, b *board, o askPlace, q *asking, r *reply) {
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
	h := kit.TouchReach(c, 28)
	quiet := func(key, word string, off bool, run func()) {
		btn := kit.PageGhostButton(c, key, d.p, word, func() { d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text) }).
			Padding(0, 10).Height(h).Border(.5, d.p.Text.Alpha(.16)).Disabled(off).OnClick(run)
		if off {
			btn.Opacity(.45)
		}
	}
	none := b.ticks() && len(b.ticked(q.off)) == 0
	ui.Row(c.Key("answers")).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		for i, a := range dec.Answers {
			word, off := d.answerLabel(b, a), r.busy || none && b.takesPicked(a)
			give := func() { d.give(b, r, d.answerAct(b, a)) }
			if i > 0 {
				quiet(answerKey(a), word, off, give)
				continue
			}
			btn := kit.PageSolidButton(c, answerKey(a), d.p, word, h, kit.FontLabel, false).Disabled(off).OnClick(give)
			if off {
				btn.Opacity(.45)
			}
		}
		for _, t := range tools {
			quiet("tool:"+t.do, d.toolWord(b.node(dec.Node), t.do), r.busy, func() { d.doTool(b, b.node(dec.Node), t.do) })
		}
		if whole != "" {
			if r.whole {
				whole = d.tx.FlowWholeLess()
			}
			quiet("whole", whole, false, func() { r.whole = !r.whole })
		}
		if hint != "" {
			ui.Spacer(c)
			d.line(c, hint, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0)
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

// says is what sending the words does, over where they are written. A press
// opens what else it could do.
func (d *pen) says(c *ui.Context, b *board, o askPlace, r *reply) {
	all := d.meanings(b, o.chat)
	m, known := d.means(b, r, all)
	words, ic, tone := m.says, m.icon, d.st.Pending
	switch {
	case !known && (r.unread == r.text || !d.ctl.flows().CanChoose(d.ctl.models(b.home()))):
		words, ic, tone = d.tx.FlowSaysPick(), moreIcon, d.p.Text
	case !known:
		words, ic, tone = d.tx.FlowSaysReading(), kit.IconRef{}, d.p.Text
	case m.holds && r.sure == r.text:
		words = d.tx.FlowSaysAgain(m.pick)
	case m.chat:
		tone = d.p.Text
	case m.to == "":
		tone = d.p.Success
	}
	if d.ctl.board == b && known && !r.busy {
		b.aim = m.to
	}
	fill := tone.Alpha(.12)
	if tone == d.p.Text {
		fill = d.p.Text.Alpha(.06)
	}
	pill := ui.ButtonBase(c.Key("says")).MinHeight(kit.TouchReach(c, 30)).MaxWidth(o.w).Padding(4, 10).Gap(7).Radius(8).AlignItems(ui.Center).AlignSelf(ui.Start).Shrink(0).
		KeepFocus().FocusRing(false).Label(words).Background(fill)
	d.menu(c, pill, "flow-says:"+o.place+":"+b.key.run, d.tx.FlowSaysMenu(), func() []menuItem {
		var items []menuItem
		pick := func(m meaning) menuItem {
			return menuItem{icon: &m.icon, label: m.pick, on: known && m.key == d.keyOf(b, r, all), run: func() { r.picked, r.sure = m.key, "" }}
		}
		for i, o := range all {
			if i > 0 && (o.to == "") != (all[i-1].to == "") {
				items = append(items, menuItem{line: true})
			}
			items = append(items, pick(o))
		}
		for i, o := range all {
			if over, ok := d.startsOver(b, o); ok {
				if i == 0 {
					items = append(items, menuItem{line: true})
				}
				items = append(items, pick(over))
			}
		}
		return items
	})
	if d.phone || kit.IsPhoneWorkspace(c) {
		pill.Role(ui.RolePopUpButton)
	}
	pill.Children(func() {
		if ic.SVG != nil {
			ic.DrawView(c, 11, tone, sfsymbols.Medium, true).Shrink(0)
		} else {
			kit.RenderPixelOrbitSpinner(c, 11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		}
		d.text(c, words, kit.FontLabel, kit.WeightMedium, d.p.Text).LineHeight(1.4).Shrink(1).MinWidth(0)
		downIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
}

func (d *pen) keyOf(b *board, r *reply, all []meaning) string {
	m, _ := d.means(b, r, all)
	return m.key
}

// sayField is the field of a question that shows away from a message box:
// what is written there answers it.
func (d *pen) sayField(c *ui.Context, b *board, r *reply) {
	focus := b.write
	b.write = false
	d.wordsField(c, wordsField{
		draft: &r.own, hint: d.sayHint(b), off: r.busy, focus: focus,
		wrote: func(text string) { r.write(text, d.now) },
		send:  func() { d.answerIn(b, r, d.meanings(b, false)) },
	})
}
