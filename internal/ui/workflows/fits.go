package workflows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
func (d *pen) fitsChip(c *ui.Context, b *board) {
	words := d.tx.FlowFitsCount(len(b.run.Fits))
	label, offered := words, d.fitsOffered(b)
	if offered {
		label += d.tx.FlowListSep() + d.tx.FlowFitsOffered()
	}
	chip := ui.ButtonBase(c.Key("fits")).Height(22).Padding(0, 9).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).Label(label).
		Background(d.p.Text.Alpha(.06))
	if b.fitsShow() {
		chip.Background(d.p.Text.Alpha(.12))
	} else if kit.TouchHover(c, chip) {
		chip.Background(d.p.Text.Alpha(.10))
	}
	chip.OnClick(func() { d.ctl.openFits(b) })
	chip.Children(func() {
		if offered {
			ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Shrink(0).Background(d.p.Accent)
		}
		d.line(c, words, kit.FontCaption, kit.WeightMedium, d.tones.Secondary)
	})
}

// fitsPanel is the list at the right over the canvas, where the panel of a
// node stands.
func (d *pen) fitsPanel(c *ui.Context, b *board) {
	if !b.fitsShow() || b.rect.W < panelW+120 {
		return
	}
	panel := d.float(ui.Column(c.Key("fits")).Absolute().Right(14).Top(14).Width(panelW).MaxHeight(max(160, b.rect.H-28)).Radius(13).Clip()).Label(d.tx.FlowFitsTitle())
	c.OnWindowShortcut(0, ui.KeyEscape, func() { b.fits = nil })
	panel.Children(func() { d.fitsBody(c, b, max(120, b.rect.H-28-150)) })
}

// fitsSheet is the same list as a sheet, where the canvas has no room for a
// panel: on a phone, and in a window too narrow for one.
func (d *pen) fitsSheet(c *ui.Context, b *board) {
	narrow := d.phone || b.rect.W < panelW+120
	open := b.fitsShow() && narrow
	shut := func() { b.fits = nil }
	d.dialog(c, "flow-fits", &open, 440, shut, func(maxH float32) {
		if b.fits == nil || b.run == nil {
			return
		}
		d.fitsBody(c, b, max(160, maxH-170))
	})
	if !open && b.fitsShow() && narrow {
		shut()
	}
}

// fitsBody is the list: every node the run changed with who did it and why,
// and under them what can be done about the Workflow.
func (d *pen) fitsBody(c *ui.Context, b *board, room float32) {
	ctl, f, e, st := d.ctl, b.run, b.entry, b.fits
	t, _, known := ctl.flows().TemplateOf(e)
	// goal is the Workflow that takes a change from now on; there says it
	// is made already.
	goal, there, takes := ctl.flows().Goal(e)
	can := ctl.flows().Reachable(e)
	ui.Row(c.Key("head")).FillWidth().Padding(14, 10, 6, 16).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		d.line(c, d.tx.FlowFitsTitle(), kit.FontHeading, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
		d.iconButton(c, "close", crossIcon, 24, 10, d.tx.FlowPanelClose(), d.tones.Secondary).AutoFocus().OnClick(func() { b.fits = nil })
	})
	hint := d.tx.FlowFitsHint()
	if len(f.Fits) == 0 {
		hint = d.tx.FlowFitsNone()
	}
	d.text(c, hint, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Margin(0, 16, 8, 16).LineHeight(1.4).Shrink(0)
	if len(f.Fits) > 0 {
		ui.Scroll(c.Key("list")).FillWidth().MaxHeight(room).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(0, 10, 10, 10).Gap(6).Children(func() {
				for _, fit := range f.Fits {
					d.fitRow(c, b, fit, takes, can)
				}
			})
		})
	}
	foot := func(words string, button func()) {
		d.rule(c, "fits-line")
		ui.Column(c.Key("foot")).FillWidth().Padding(10, 12, 12, 16).Gap(8).Shrink(0).Children(func() {
			if words != "" {
				d.text(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.4)
			}
			if button != nil {
				ui.Row(c.Key("acts")).FillWidth().Justify(ui.End).Children(button)
			}
		})
	}
	switch {
	case takes && there:
		sid, id := e.ServerID, goal.ID
		words := st.note
		if words == "" && goal.ID != f.Template {
			// The run began as one of Kong's: its project's version takes
			// the changes.
			words = d.tx.FlowFitsProjectVersion(d.projectName(sid, e.Project))
		}
		foot(words, func() {
			d.ghostWord(c, "open-workflow", d.tx.FlowFitsOpen(), d.p.Text).OnClick(func() { ctl.ShowWorkflow(sid, id) })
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
			d.ghostWord(c, "keep-run", d.tx.FlowKeepRun(), d.p.Text).Disabled(!can).OnClick(func() { ctl.keepRun(d.tx, e, f, name) })
		})
	case f.Template != "" && !known && !ctl.flows().Loading() && can:
		foot(d.tx.FlowFitsDeleted(), nil)
	}
}

// ghostWord is a quiet button with a word, framed.
func (d *pen) ghostWord(c *ui.Context, key, label string, tone ui.Color) ui.Element {
	return kit.PageGhostButton(c, key, d.p, label, func() {
		d.line(c, label, kit.FontLabel, kit.WeightMedium, tone)
	}).Border(.5, d.p.Text.Alpha(.16))
}

// fitRow is one node the run changed: how, its name, when, who did it and
// why, and the buttons that put it back and take it into the Workflow. Where
// enough runs did the same it asks whether the Workflow is to have it, and a
// button says no to that for good.
func (d *pen) fitRow(c *ui.Context, b *board, f agentproto.FlowFit, takes, can bool) {
	st, name := b.fits, say(d.tx, f.Name)
	how := d.fitHow(f)
	ui.Column(c.Key("fit:"+f.Node)).FillWidth().Padding(8, 10, 9, 10).Radius(9).Gap(6).Background(d.p.Text.Alpha(.042)).Label(how + " " + name).Children(func() {
		// A press on the name brings the node into view, where it is there.
		at := b.node(f.Node)
		head := ui.ButtonBase(c.Key("head")).FillWidth().Gap(7).AlignItems(ui.Center).Justify(ui.Start).KeepFocus().FocusRing(false).Label(name)
		if head.Disabled(at == nil || d.phone && !b.full); at != nil && !(d.phone && !b.full) {
			head.OnClick(func() { b.goTo(at) })
		}
		head.Children(func() {
			tone := d.tones.Secondary
			switch f.How {
			case agentproto.FlowFitAdded, agentproto.FlowFitOn:
				tone = d.st.Completed
			case agentproto.FlowFitOut:
				tone = d.st.Pending
			}
			ui.Box(c.Key("how")).Height(17).Padding(0, 6).Radius(8.5).Center().Shrink(0).Background(tone.Alpha(.14)).Children(func() {
				d.line(c, how, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .3))
			})
			d.line(c, name, kit.FontLabel, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.line(c, d.ago(f.AtMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
		})
		words := d.fitBy(b, f)
		if why := strings.TrimSpace(f.Why); why != "" {
			words = d.tx.FlowFitSaid(words, why)
		}
		d.text(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.42).MaxLines(6).Selectable()
		offer := takes && f.Runs > 0 && !f.Kept
		if offer {
			ui.Row(c.Key("often")).FillWidth().Gap(7).AlignItems(ui.Start).Children(func() {
				ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Margin(6, 0, 0, 0).Shrink(0).Background(d.p.Accent)
				d.text(c, d.tx.FlowFitOften(f.Runs), kit.FontLabel, kit.WeightMedium, d.p.Text).LineHeight(1.42).Grow(1).Basis(0).MinWidth(0)
			})
		}
		ui.Row(c.Key("acts")).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			busy := st.busy != ""
			node := f.Node
			undo := d.ghostWord(c, "undo", d.fitUndo(f), d.p.Text).Disabled(busy || !can)
			if busy || !can {
				undo.Opacity(.4)
			}
			undo.OnClick(func() {
				st.busy = node
				d.actThen(b, agentproto.FlowAct{Do: agentproto.FlowDoRestore, Node: node}, func(bool) { st.busy = "" })
			})
			switch {
			case f.Kept:
				// The Workflow has it too: nothing is left to take.
				ui.Row(c.Key("kept")).Height(kit.TouchReach(c, 26)).Padding(0, 4).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
					doneIcon.DrawView(c, 10, d.st.Completed, sfsymbols.Medium, true).Shrink(0)
					d.line(c, d.tx.FlowFitKept(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
				})
			case takes:
				always := d.ghostWord(c, "always", d.tx.FlowFitAlways(), d.p.Text).Disabled(busy || !can)
				if busy || !can {
					always.Opacity(.4)
				}
				always.OnClick(func() { d.ctl.takeFit(d.tx, b, node) })
				if !offer {
					break
				}
				no := d.ghostWord(c, "no", d.tx.FlowFitNo(), d.tones.Secondary).Disabled(busy || !can)
				if busy || !can {
					no.Opacity(.4)
				}
				no.OnClick(func() { d.ctl.declineFit(d.tx, b, node) })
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

// panelFits tells a node that asks the user what the run changed: their yes
// is a yes to that too.
func (d *pen) panelFits(c *ui.Context, b *board, n *node) {
	if b.run == nil || len(b.run.Fits) == 0 || len(b.answers(n)) == 0 {
		return
	}
	d.part(c, "fits", d.tx.FlowFitsTitle(), func() {
		open := ui.ButtonBase(c.Key("open")).FillWidth().Column().Padding(8, 10).Radius(9).Gap(4).AlignItems(ui.Stretch).KeepFocus().FocusRing(false).
			Label(d.tx.FlowFitsTitle()).Background(d.p.Text.Alpha(.042))
		if kit.TouchHover(c, open) {
			open.Background(d.p.Text.Alpha(.07))
		}
		open.OnClick(func() { d.ctl.openFits(b) })
		open.Children(func() {
			for i, f := range b.run.Fits {
				if i == 4 && len(b.run.Fits) > 5 {
					d.line(c, d.tx.FlowFitsCount(len(b.run.Fits)), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
					break
				}
				ui.Row(c.Key(f.Node)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					d.line(c, d.fitHow(f), kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(0)
					d.line(c, say(d.tx, f.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).Shrink(1).MinWidth(0)
					d.line(c, d.fitBy(b, f), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0).TextAlign(ui.End)
				})
			}
		})
	})
}

// phoneFits is the line of a phone's run that says how many nodes the run
// changed, and opens the list.
func (d *pen) phoneFits(c *ui.Context, b *board) {
	if b.run == nil || len(b.run.Fits) == 0 {
		return
	}
	words := d.fitsLine(b.run)
	offered := d.fitsOffered(b)
	d.phoneRow(c, "fits", words, 44, func() {
		if offered {
			ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Shrink(0).Background(d.p.Accent)
		}
		d.line(c, d.tx.FlowFitsCount(len(b.run.Fits)), kit.FontBody, kit.WeightMedium, d.p.Text).Shrink(0)
		d.line(c, strings.TrimPrefix(words, d.tx.FlowFitsLine("")), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
		goIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	}).OnClick(func() { d.ctl.openFits(b) })
}

// ownerFits is the line that tells a node which asks, in the part its owner
// shows, what the run changed. A press opens the run with the list.
func (d *pen) ownerFits(c *ui.Context, b *board) {
	if b.run == nil || len(b.run.Fits) == 0 {
		return
	}
	run, words := b.key.run, d.fitsLine(b.run)
	line := ui.ButtonBase(c.Key("fits")).FillWidth().Height(kit.TouchReach(c, 24)).Gap(5).AlignItems(ui.Center).Justify(ui.Start).KeepFocus().FocusRing(false).Label(words)
	line.OnClick(func() {
		d.ctl.showRun(run, "")
		d.ctl.board.fits = &fitList{}
	})
	line.Children(func() {
		tone := d.tones.Secondary
		if kit.TouchHover(c, line) {
			tone = d.p.Text
		}
		d.line(c, words, kit.FontLabel, kit.WeightRegular, tone).Shrink(1).MinWidth(0)
		goIcon.DrawView(c, 8, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
}
