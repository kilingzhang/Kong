package workflows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// Fitting (docs/specs/workflows.md 4.3, 4.5): the nodes in which a run
// differs from the Workflow it began as, each with who did it and why. A
// press puts one back, and another takes it into the Workflow: from now on.
// What three runs did in the same way is offered to the Workflow (4.4), and
// a no to that is remembered.

// fitList is the list of what a run changed, while it is open.
type fitList struct {
	// busy is the node whose button was pressed and is not answered yet.
	busy string
	// note says what else came of taking a change into the Workflow.
	note string
}

// What a version of a Workflow says it changed when it took a change from a
// run, read back to say it in the reader's language.
func changedFromFit(tx locales.Messages, words string) (string, bool) {
	for wrote, tell := range map[string]func(string) string{
		agentproto.FlowChangedRunAdded: tx.FlowChangedRunAdded, agentproto.FlowChangedRunOut: tx.FlowChangedRunOut, agentproto.FlowChangedRunOn: tx.FlowChangedRunOn,
		agentproto.FlowChangedRunChanged: tx.FlowChangedRunChanged, agentproto.FlowChangedRunWays: tx.FlowChangedRunWays,
	} {
		head, tail, _ := strings.Cut(wrote, "%s")
		if name, ok := strings.CutPrefix(words, head); ok && strings.HasSuffix(name, tail) && len(name) > len(tail) {
			return tell(say(tx, strings.TrimSuffix(name, tail))), true
		}
	}
	return "", false
}

// openFits opens the list of what the run on the canvas changed, and shuts
// it where it is open.
func (ctl *Controller) openFits(b *board) {
	if b == nil || b.run == nil {
		return
	}
	if b.fits != nil && b.fitsShow() {
		b.fits = nil
		return
	}
	b.fits, b.cost, b.sel, b.card = &fitList{}, nil, "", nil
}

// fitsShow reports whether the list has the room of the panel: a picked
// node's panel stands before it, and so does the card that sends a run back.
func (b *board) fitsShow() bool {
	return b.fits != nil && b.run != nil && b.node(b.sel) == nil && b.card == nil
}

// fitHow names a difference in a word.
func (d *pen) fitHow(f agentproto.FlowFit) string {
	switch {
	case f.How == agentproto.FlowFitAdded:
		return d.tx.FlowFitAdded()
	case f.How == agentproto.FlowFitOut && f.Gone:
		return d.tx.FlowFitGone()
	case f.How == agentproto.FlowFitOut:
		return d.tx.FlowFitOff()
	case f.How == agentproto.FlowFitOn:
		return d.tx.FlowFitOn()
	case f.How == agentproto.FlowFitWays:
		return d.tx.FlowFitWays()
	}
	return d.tx.FlowFitChanged()
}

// fitShort says a difference in a few words, with the node's name.
func (d *pen) fitShort(f agentproto.FlowFit) string {
	name := say(d.tx, f.Name)
	switch {
	case f.How == agentproto.FlowFitAdded:
		return d.tx.FlowFitAddedName(name)
	case f.How == agentproto.FlowFitOut && f.Gone:
		return d.tx.FlowFitGoneName(name)
	case f.How == agentproto.FlowFitOut:
		return d.tx.FlowFitOutName(name)
	case f.How == agentproto.FlowFitOn:
		return d.tx.FlowFitOnName(name)
	case f.How == agentproto.FlowFitWays:
		return d.tx.FlowFitWaysName(name)
	}
	return d.tx.FlowFitChangedName(name)
}

// fitsLine says all differences of a run in one line.
func (d *pen) fitsLine(f *agentproto.Flow) string {
	parts := make([]string, 0, len(f.Fits))
	for _, fit := range f.Fits {
		parts = append(parts, d.fitShort(fit))
	}
	return d.tx.FlowFitsLine(strings.Join(parts, d.tx.FlowListSep()))
}

// fitUndo names the press that puts a node back to what the run began with.
func (d *pen) fitUndo(f agentproto.FlowFit) string {
	switch f.How {
	case agentproto.FlowFitAdded:
		return d.tx.FlowFitTakeOut()
	case agentproto.FlowFitOut:
		return d.tx.FlowFitBringBack()
	case agentproto.FlowFitOn:
		return d.tx.FlowFitLeaveOut()
	}
	return d.tx.FlowFitPutBack()
}

// fitBy names who made a difference: the user, or the node whose session
// did it, else the chat by its name.
func (d *pen) fitBy(b *board, f agentproto.FlowFit) string {
	switch f.By.Kind {
	case agentproto.IssueByPerson:
		return d.tx.IssueYou()
	case agentproto.IssueByKong:
		return "Kong"
	}
	for _, v := range b.run.Visits {
		if v.Session != nil && v.Session.SessionID == f.By.ID {
			if n, ok := b.run.Drawing.Node(v.Node); ok {
				return say(d.tx, n.Name)
			}
		}
	}
	if f.By.Name != "" {
		return f.By.Name
	}
	return d.tx.FlowFitAgent()
}

// fitsOffered reports whether Kong offers one of a run's changes to its
// Workflow, where something takes it.
func (d *pen) fitsOffered(b *board) bool {
	if _, _, takes := d.ctl.flows().Goal(b.entry); !takes {
		return false
	}
	return slices.ContainsFunc(b.run.Fits, func(f agentproto.FlowFit) bool { return f.Runs > 0 && !f.Kept })
}

// fitsChip is the count of what the run changed, in its strip. A press opens
// the list. A dot says that one of the changes is offered to the Workflow.
func (d *pen) fitsChip(b *board) {
	words := d.tx.FlowFitsCount(len(b.run.Fits))
	label, offered := words, d.fitsOffered(b)
	if offered {
		label += d.tx.FlowListSep() + d.tx.FlowFitsOffered()
	}
	chip := ui.ButtonBase().Key("fits").Style(s.Height(22), s.Padding(0, 9), s.Radius(11), s.Gap(5), middle, stays, s.Background(d.p.Text.Alpha(.06))).KeepFocus().FocusRing(false).Label(label)

	chip.Style(s.When(live.Of(func() bool { return b.fitsShow() }), s.Background(d.p.Text.Alpha(.12))))
	chip.Style(s.When(live.Of(func() bool { return !b.fitsShow() }), kit.Hovered(s.Background(d.p.Text.Alpha(.10)))))
	chip.OnClick(func() { d.ctl.openFits(b) })
	chip.Children(func() {
		if offered {
			kit.RenderStatusDot(6, d.p.Accent).Key("dot")
		}
		d.line(words, kit.FontCaption, kit.WeightMedium, d.tones.Secondary)
	})
}

// fitsAside is the list of what the run changed beside the canvas.
func (d *pen) fitsAside(b *board) aside {
	return aside{key: "flow-fits", title: d.tx.FlowFitsTitle(), shows: b.fitsShow, shut: func() { b.fits = nil }, panel: 150, sheet: 170, body: func(room func() float32) {
		live.From(func() *fitList { return b.fits }, func(st *fitList) {
			if st != nil {
				d.asideHead(d.tx.FlowFitsTitle(), func() { b.fits = nil })
				d.board(b, func() { d.fitsBody(b, st, room) })
			}
		})
	}}
}

// fitsBody is the list: every node the run changed with who did it and why,
// and under them what can be done about the Workflow.
func (d *pen) fitsBody(b *board, st *fitList, room func() float32) {
	ctl, f, e := d.ctl, b.run, b.entry
	t, _, known := ctl.flows().TemplateOf(e)
	// goal is the Workflow that takes a change from now on; there says it
	// is made already.
	goal, there, takes := ctl.flows().Goal(e)
	can := ctl.flows().Reachable(e)
	hint := d.tx.FlowFitsHint()
	if len(f.Fits) == 0 {
		hint = d.tx.FlowFitsNone()
	}
	d.text(hint, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.Margin(0, 16, 8, 16), s.LineHeight(1.4), stays)
	if len(f.Fits) > 0 {
		d.asideList(room, 10, 6, func() {
			for _, fit := range f.Fits {
				d.fitRow(b, st, fit, takes, can)
			}
		})
	}
	foot := func(words string, button func()) {
		d.rule()
		ui.Column().Style(wide, s.Padding(10, 12, 12, 16), s.Gap(8), stays).Children(func() {
			if words != "" {
				d.text(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.4))
			}
			if button != nil {
				ui.Row().Style(wide, s.Justify(s.End)).Children(button)
			}
		})
	}
	switch {
	case takes && there:
		sid, id := e.ServerID, goal.ID
		words := live.Read(func() string { return st.note })
		if words == "" && goal.ID != f.Template {
			// The run began as one of Kong's: its project's version takes
			// the changes.
			words = d.tx.FlowFitsProjectVersion(d.projectName(sid, e.Project))
		}
		foot(words, func() {
			d.ghostWord("open-workflow", d.tx.FlowFitsOpen(), d.p.Text).OnClick(func() { ctl.ShowWorkflow(sid, id) })
		})
	case takes && len(f.Fits) > 0:
		// What comes with Kong is not changed: the first change taken
		// gives the run's project its own version.
		foot(d.tx.FlowFitsForProject(say(d.tx, t.Name), d.projectName(e.ServerID, e.Project)), nil)
	case takes:
	case len(f.Fits) > 0 && (known && t.BuiltIn || e.TemplateHome != ""):
		// A run without a project has nowhere to put a change, and neither
		// has one whose Workflow another computer keeps: it is kept as a
		// Workflow of the user's own instead.
		words := d.tx.FlowFitsBuiltIn()
		if by := d.keptBy(e); by != "" {
			words = d.tx.FlowFitsElsewhere(by)
		}
		foot(words, func() {
			name := d.templateName(e)
			if name == "" {
				name = d.runName(e)
			}
			d.ghostWord("keep-run", d.tx.FlowKeepRun(), d.p.Text).Disabled(!can).OnClick(func() { ctl.keepRun(d.tx, e, f, name) })
		})
	case f.Template != "" && !known && !ctl.flows().Loading() && can:
		foot(d.tx.FlowFitsDeleted(), nil)
	}
}

// ghostWord is a quiet button with a word, framed.
func (d *pen) ghostWord(key, label string, tone s.Color) ui.Element {
	return kit.PageGhostButton(key, d.p, label, func() {
		d.line(label, kit.FontLabel, kit.WeightMedium, tone)
	}).Style(s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.16)))
}

// fitRow is one node the run changed: how, its name, when, who did it and
// why, and the buttons that put it back and take it into the Workflow. Where
// enough runs did the same it asks whether the Workflow is to have it, and a
// button says no to that for good.
func (d *pen) fitRow(b *board, st *fitList, f agentproto.FlowFit, takes, can bool) {
	name := say(d.tx, f.Name)
	how := d.fitHow(f)
	ui.Column().Key("fit:"+f.Node).Style(wide, s.Padding(8, 10, 9, 10), s.Radius(9), s.Gap(6), s.Background(d.p.Text.Alpha(.042))).Label(how + " " + name).Children(func() {
		// A press on the name brings the node into view, where it is there.
		at := b.node(f.Node)
		hidden := at == nil || live.Read(func() bool { return d.phone && !b.full })
		ui.ButtonBase().Key("head").Style(wide, s.Gap(7), middle, s.Justify(s.Start)).KeepFocus().FocusRing(false).Label(name).Disabled(hidden).OnClick(func() { b.goTo(at) }).Children(func() {
			tone := d.tones.Secondary
			switch f.How {
			case agentproto.FlowFitAdded, agentproto.FlowFitOn:
				tone = d.st.Completed
			case agentproto.FlowFitOut:
				tone = d.st.Pending
			}
			ui.Box().Style(s.Height(17), s.Padding(0, 6), s.Radius(8.5), centre, stays, s.Background(tone.Alpha(.14))).Children(func() {
				d.line(how, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .3))
			})
			d.line(name, kit.FontLabel, kit.WeightStrong, d.p.Text).Style(takesRest)
			d.line(d.age(f.AtMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
		})
		words := d.fitBy(b, f)
		if why := strings.TrimSpace(agentproto.PlainDigestText(f.Why)); why != "" {
			words = d.tx.FlowFitSaid(words, why)
		}
		d.text(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.42), s.MaxLines(6)).Selectable()
		offer := takes && f.Runs > 0 && !f.Kept
		if offer {
			ui.Row().Style(wide, s.Gap(7), s.Align(s.Start)).Children(func() {
				kit.RenderStatusDot(6, d.p.Accent).Key("dot").Style(s.Margin(6, 0, 0, 0))
				d.text(d.tx.FlowFitOften(f.Runs), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.42), takesRest)
			})
		}
		ui.Row().Style(wide, s.Gap(6), middle, s.Wrap(true)).Children(func() {
			node := f.Node
			button := func(key, label string, tone s.Color, run func()) {
				d.ghostWord(key, label, tone).Disabled(live.Of(func() bool { return st.busy != "" || !can })).Style(s.Disabled(s.Opacity(.2))).OnClick(run)
			}
			button("undo", d.fitUndo(f), d.p.Text, func() {
				st.busy = node
				d.actThen(b, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: node}, func(bool) { st.busy = "" })
			})
			switch {
			case f.Kept:
				// The Workflow has it too: nothing is left to take.
				ui.Row().Style(s.Height(kit.TouchReach(26)), s.Padding(0, 4), s.Gap(5), middle, stays).Children(func() {
					doneIcon.DrawView(10, d.st.Completed, sfsymbols.Medium, true).Style(stays)
					d.line(d.tx.FlowFitKept(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
				})
			case takes:
				button("always", d.tx.FlowFitAlways(), d.p.Text, func() { d.ctl.takeFit(d.tx, b, node) })
				if offer {
					button("no", d.tx.FlowFitNo(), d.tones.Secondary, func() { d.ctl.declineFit(d.tx, b, node) })
				}
			}
		})
	})
}

// declineFit says no to what Kong offers the Workflow: it asks no more, in
// this run and in the others that did the same.
func (ctl *Controller) declineFit(tx locales.Messages, b *board, node string) {
	st, e := b.fits, b.entry
	if st == nil || e == nil || st.busy != "" {
		return
	}
	st.busy = node
	ctl.flows().DeclineFit(e.ServerID, e.ID, node, func(_ *agentchat.FlowEntry, err error) {
		if st.busy = ""; err != nil {
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
		}
	})
}

// takeFit puts what the run did to a node into the Workflow it began as.
func (ctl *Controller) takeFit(tx locales.Messages, b *board, node string) {
	st, e := b.fits, b.entry
	if st == nil || e == nil || st.busy != "" {
		return
	}
	st.busy, st.note = node, ""
	ctl.flows().TakeFit(e.ServerID, e.ID, node, func(out agentproto.FlowTemplateOutput, err error) {
		st.busy = ""
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
			return
		}
		if len(out.Marks) > 0 {
			st.note = tx.FlowFitUnfinished()
		}
	})
}

// phoneFits is the line of a phone's run that says how many nodes the run
// changed, and opens the list.
func (d *pen) phoneFits(b *board) {
	if b.run == nil || len(b.run.Fits) == 0 {
		return
	}
	words := d.fitsLine(b.run)
	offered := d.fitsOffered(b)
	d.phoneRow("fits", words, 44, func() {
		if offered {
			kit.RenderStatusDot(6, d.p.Accent).Key("dot")
		}
		d.line(d.tx.FlowFitsCount(len(b.run.Fits)), kit.FontBody, kit.WeightMedium, d.p.Text).Style(stays)
		d.line(strings.TrimPrefix(words, d.tx.FlowFitsLine("")), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(takesRest)
		goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
	}).OnClick(func() { d.ctl.openFits(b) })
}
