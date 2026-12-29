package workflows

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// What a run found and does not settle itself can become a task of its own
// (docs/specs/workflows.md 7.4): the finding then shows the name of its task.

// filed reports whether a finding is a task of its own now.
func (b *board) filed(f agentproto.FlowFinding) bool {
	_, ok := b.run.FiledAs(f)
	return ok
}

// canFile reports whether findings of the run on b can be made tasks here.
func (d *pen) canFile(b *board) bool {
	return b.run != nil && b.entry != nil && d.ctl.flows().Reachable(b.entry)
}

// file makes tasks of findings.
func (d *pen) file(b *board, all []agentproto.FlowFinding) {
	ctl, run, title := d.ctl, b.key.run, d.tx.FlowFileFailed()
	in := agentproto.FlowFileInput{Flow: run}
	if _, own := b.run.Owner.ForTask(); !own {
		in.Home = ctl.host.TaskHome()
	}
	for _, f := range all {
		if !b.filed(f) {
			in.Findings = append(in.Findings, f.Ref())
		}
	}
	if len(in.Findings) == 0 || ctl.filing[run] != nil {
		return
	}
	if ctl.filing == nil {
		ctl.filing = map[string][]agentproto.FlowFindingRef{}
	}
	ctl.filing[run] = in.Findings
	ctl.flows().MakeTasks(in, func(err error) {
		delete(ctl.filing, run)
		if err != nil {
			ctl.host.QueueToast("error", title, ctl.host.FormatError(err))
		}
	})
}

// fileMark stands at the end of a finding: the name of the task it became, or
// what makes it one.
func (d *pen) fileMark(c *ui.Context, b *board, f agentproto.FlowFinding) {
	if ref, ok := b.run.FiledAs(f); ok {
		task := agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: ref.Device, ID: ref.ID}
		name, title := d.ctl.host.TaskNamed(ref)
		if name == "" {
			name = d.tx.FlowOwnerTask()
		}
		sid := b.entry.ServerID
		kit.LinkTag(c, "task", d.p, kit.TaskIcon, name, d.tx.FlowFiledAs(title)).Disabled(!d.ctl.host.HasOwner(sid, task)).
			OnClick(func() { d.ctl.host.OpenOwner(sid, task) })
		return
	}
	if !d.canFile(b) {
		return
	}
	busy := d.ctl.filing[b.key.run]
	if slices.Contains(busy, f.Ref()) {
		ui.Box(c.Key("filing")).Size(20, 18).Center().Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		})
		return
	}
	d.iconButton(c, "file", fileIcon, 20, 13, d.tx.FlowFile(), d.tones.Tertiary).Disabled(busy != nil).OnClick(func() { d.file(b, []agentproto.FlowFinding{f}) })
}

// fileAll makes tasks of several findings at once. word says which ones.
func (d *pen) fileAll(c *ui.Context, b *board, all []agentproto.FlowFinding, word func(n int) string) {
	all = slices.DeleteFunc(slices.Clone(all), b.filed)
	if len(all) == 0 || !d.canFile(b) {
		return
	}
	label := word(len(all))
	btn := ui.ButtonBase(c.Key("file-all")).Height(kit.TouchReach(c, 26)).Padding(0, 9, 0, 7).Radius(7).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Start).Shrink(0).
		KeepFocus().FocusRing(false).Label(label).Disabled(d.ctl.filing[b.key.run] != nil)
	if btn.Pressed() || kit.TouchHover(c, btn) {
		btn.Background(d.p.Text.Alpha(.05))
	}
	btn.OnClick(func() { d.file(b, all) }).Children(func() {
		fileIcon.DrawView(c, 13, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
	})
}

// remarks are what the judges left for the user: matters of taste, which the
// run does nothing about.
func (d *pen) remarks(c *ui.Context, b *board) {
	d.leftFor(c, "remarks", b, b.run.Remarks, d.tx.FlowRemarks)
}

// leftFor lists what a run found and did nothing about, under its count. Each
// can become a task.
func (d *pen) leftFor(c *ui.Context, key string, b *board, all []agentproto.FlowFinding, count func(n int) string) {
	if len(all) == 0 {
		return
	}
	ui.Column(c.Key(key)).FillWidth().Gap(4).Children(func() {
		d.line(c, count(len(all)), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
		show := all
		if !b.unfold[key] && len(all) > remarksFew {
			show = all[:remarksFew]
		}
		for i, f := range show {
			d.findingRow(c, i, b, f, false, func() {
				ui.Row(c.Key("found")).Grow(1).Basis(0).MinWidth(0).Padding(8, 0, 8, 10).Children(func() { d.findingWords(c, b, f, d.p.Text) })
			})
		}
		ui.Row(c.Key("foot")).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			if len(show) < len(all) {
				word := d.tx.FlowRemarksMore(len(all) - len(show))
				more := ui.ButtonBase(c.Key("more")).Height(kit.TouchReach(c, 26)).Padding(0, 9).Radius(7).Center().Shrink(0).KeepFocus().FocusRing(false).Label(word)
				if more.Pressed() || kit.TouchHover(c, more) {
					more.Background(d.p.Text.Alpha(.05))
				}
				more.OnClick(func() {
					if b.unfold == nil {
						b.unfold = map[string]bool{}
					}
					b.unfold[key] = true
				}).Children(func() { d.line(c, word, kit.FontLabel, kit.WeightMedium, d.tones.Secondary) })
			}
			if len(all) > 1 {
				d.fileAll(c, b, all, d.tx.FlowFileAll)
			}
		})
	})
}

// remarksFew is how many remarks show at first.
const remarksFew = 3

// findingRow is one finding on a ground of its own: found draws it, and what
// makes a task of it stands at its end. The name of the task it became stands
// below: beside it, a narrow panel would have no room for the words. presses
// says that found is pressed as a whole, which the ground answers.
func (d *pen) findingRow(c *ui.Context, key any, b *board, f agentproto.FlowFinding, presses bool, found func()) {
	box := ui.Column(c.Key(key)).FillWidth().Radius(9).Background(d.p.Text.Alpha(.042)).Shrink(0)
	if presses && kit.TouchHover(c, box) {
		box.Background(d.p.Text.Alpha(.07))
	}
	filed := b.filed(f)
	box.Children(func() {
		ui.Row(c.Key("row")).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			found()
			if !filed {
				ui.Box(c.Key("mark")).Padding(7, 8, 7, 0).Shrink(0).Children(func() { d.fileMark(c, b, f) })
			}
		})
		if filed {
			ui.Row(c.Key("filed")).FillWidth().Padding(0, 8, 8, 10).Children(func() { d.fileMark(c, b, f) })
		}
	})
}

// findingWords are what was found and where.
func (d *pen) findingWords(c *ui.Context, b *board, f agentproto.FlowFinding, tone ui.Color) {
	words := agentproto.PlainDigestText(b.finding(d.tx, f, false))
	if f.Unsure {
		words = d.tx.FlowFindingUnsure(words)
	}
	ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
		d.text(c, words, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.45)
		if f.Where != "" {
			d.line(c, f.Where, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
		}
	})
}
