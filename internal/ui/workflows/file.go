package workflows

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (d *pen) fileMark(b *board, f agentproto.FlowFinding) {
	if ref, ok := b.run.FiledAs(f); ok {
		task := agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: ref.Device, ID: ref.ID}
		name, title := d.ctl.host.TaskNamed(ref)
		if name == "" {
			name = d.tx.FlowOwnerTask()
		}
		sid := b.entry.ServerID
		kit.LinkTag("task", d.p, kit.TaskIcon, name, d.tx.FlowFiledAs(title)).Disabled(!d.ctl.host.HasOwner(sid, task)).
			OnClick(func() { d.ctl.host.OpenOwner(sid, task) })
		return
	}
	if !d.canFile(b) {
		return
	}
	filing := func() []agentproto.FlowFindingRef { return d.ctl.filing[b.key.run] }
	live.Show(func() bool { return slices.Contains(filing(), f.Ref()) }, func() {
		ui.Box().Style(square(20, 18)).Children(func() {
			kit.RenderPixelOrbitSpinner(11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		})
	}, func() {
		d.iconButton("file", fileIcon, 20, 13, d.tx.FlowFile(), d.tones.Tertiary).Disabled(live.Of(func() bool { return filing() != nil })).OnClick(func() { d.file(b, []agentproto.FlowFinding{f}) })
	})
}

// fileAll makes tasks of several findings at once. word says which ones.
func (d *pen) fileAll(b *board, all []agentproto.FlowFinding, word func(n int) string) {
	all = slices.DeleteFunc(slices.Clone(all), b.filed)
	if len(all) == 0 || !d.canFile(b) {
		return
	}
	label := word(len(all))
	ui.ButtonBase().Key("file-all").Style(s.Height(kit.TouchReach(26)), s.Padding(0, 9, 0, 7), s.Radius(7), s.Gap(6), middle, s.AlignSelf(s.Start), stays, lit(s.Background(d.p.Text.Alpha(.05)))).
		KeepFocus().FocusRing(false).Label(label).Disabled(live.Of(func() bool { return d.ctl.filing[b.key.run] != nil })).
		OnClick(func() { d.file(b, all) }).Children(func() {
		fileIcon.DrawView(13, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		d.line(label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
	})
}

// remarks are what the judges left for the user: matters of taste, which the
// run does nothing about.
func (d *pen) remarks(b *board) {
	d.leftFor("remarks", b, b.run.Remarks, d.tx.FlowRemarks)
}

// leftFor lists what a run found and did nothing about, under its count. Each
// can become a task.
func (d *pen) leftFor(key string, b *board, all []agentproto.FlowFinding, count func(n int) string) {
	if len(all) == 0 {
		return
	}
	ui.Column().Key(key).Style(wide, s.Gap(4)).Children(func() {
		d.line(count(len(all)), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
		live.View(func() {
			show := all
			if len(all) > remarksFew && !live.Read(func() bool { return b.unfold[key] }) {
				show = all[:remarksFew]
			}
			for i, f := range show {
				d.findingRow(i, b, f, false, func() {
					ui.Row().Style(takesRest, s.Padding(8, 0, 8, 10)).Children(func() { d.findingWords(b, f, live.Just(d.p.Text)) })
				})
			}
			ui.Row().Style(wide, s.Gap(4), middle).Children(func() {
				if len(show) < len(all) {
					word := d.tx.FlowRemarksMore(len(all) - len(show))
					ui.ButtonBase().Key("more").Style(s.Height(kit.TouchReach(26)), s.Padding(0, 9), s.Radius(7), centre, stays, lit(s.Background(d.p.Text.Alpha(.05)))).KeepFocus().FocusRing(false).Label(word).OnClick(func() {
						if b.unfold == nil {
							b.unfold = map[string]bool{}
						}
						b.unfold[key] = true
					}).Children(func() { d.line(word, kit.FontLabel, kit.WeightMedium, d.tones.Secondary) })
				}
				if len(all) > 1 {
					d.fileAll(b, all, d.tx.FlowFileAll)
				}
			})
		})
	})
}

// remarksFew is how many remarks show at first.
const remarksFew = 3

// findingRow is one finding on a ground of its own: found draws it, and what
// makes a task of it stands at its end. The name of the task it became stands
// below: beside it, a narrow panel would have no room for the words. presses
// says that found is pressed as a whole, which the ground answers.
func (d *pen) findingRow(key any, b *board, f agentproto.FlowFinding, presses bool, found func()) {
	box := ui.Column().Key(key).Style(wide, s.Radius(9), s.Background(d.p.Text.Alpha(.042)), stays)
	if presses {
		box.Style(kit.Hovered(s.Background(d.p.Text.Alpha(.07))))
	}
	filed := b.filed(f)
	box.Children(func() {
		ui.Row().Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
			found()
			if !filed {
				ui.Box().Style(s.Padding(7, 8, 7, 0), stays).Children(func() { d.fileMark(b, f) })
			}
		})
		if filed {
			ui.Row().Style(wide, s.Padding(0, 8, 8, 10)).Children(func() { d.fileMark(b, f) })
		}
	})
}

// findingWords are what was found and where.
func (d *pen) findingWords(b *board, f agentproto.FlowFinding, tone func() s.Color) {
	words := agentproto.PlainDigestText(b.finding(d.tx, f, false))
	if f.Unsure {
		words = d.tx.FlowFindingUnsure(words)
	}
	ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
		d.text(words, kit.FontLabel, kit.WeightRegular, tone).Style(s.LineHeight(1.45))
		if f.Where != "" {
			d.line(f.Where, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
		}
	})
}
