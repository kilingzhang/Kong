package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

// stagesState is a project's list of stages being changed.
type stagesState struct {
	open    bool
	project agentproto.IssueProject
	rows    []*stageRow
	// made counts the rows, which names each one.
	made int
	// typing is the row whose field gets the focus.
	typing int
	busy   bool
	err    string
}

// stageRow is one stage in the dialog: what its field says, and the stage it was
// with the name that had, so that one left alone stays the same stage.
type stageRow struct {
	id              int
	text, was, name string
}

func (st *stagesState) add(at int, text, was string) {
	st.made++
	st.rows = slices.Insert(st.rows, at, &stageRow{id: st.made, text: text, was: was, name: text})
}

// stages are the stages the dialog has now.
func (st *stagesState) stages() (out []string) {
	for _, r := range st.rows {
		switch text := strings.TrimSpace(r.text); {
		case text == "":
		case r.was != "" && text == r.name:
			out = append(out, r.was)
		default:
			out = append(out, text)
		}
	}
	return out
}

// askStages opens the dialog that changes the stages of a project.
func (ctl *Controller) askStages(tx locales.Messages, p agentproto.IssueProject) {
	if ctl.stages.busy {
		return
	}
	ctl.stages = stagesState{open: true, project: p}
	ctl.stages.fill(tx, ctl.stagesOf(&p))
}

func (st *stagesState) fill(tx locales.Messages, stages []string) {
	st.rows, st.err = nil, ""
	for i, s := range stages {
		st.add(i, stageLabel(tx, s), s)
	}
}

// editStagesItem is the entry under the stages of a project that changes the
// list, none while its computer is away.
func (d *pen) editStagesItem(c *ui.Context, p *agentproto.IssueProject) []item {
	if p == nil {
		return nil
	}
	if dev, ok := d.ctl.device(p.Device); !ok || !dev.Online {
		return nil
	}
	return []item{{line: true}, {
		mark: func() { editIcon.StandardView(c, d.tones.Secondary) }, label: d.tx.IssueStagesEdit(), do: func() { d.ctl.askStages(d.tx, *p) },
	}}
}

func (d *pen) keepStages() {
	ctl, st := d.ctl, &d.ctl.stages
	if st.busy {
		return
	}
	st.busy, st.err = true, ""
	ctl.host.SetStages(st.project, st.stages(), func(err error) {
		if st.busy = false; err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		st.open = false
	})
}

// stagesDialog is where the stages of a project are named and put in order.
func (d *pen) stagesDialog(c *ui.Context) {
	p, tx, st := d.p, d.tx, &d.ctl.stages
	shut := func() { st.open = false }
	d.dialog(c, "issues-stages", &st.open, 440, shut, func(sheet bool, maxH float32) {
		c.OnShortcut(ui.Cmd, ui.KeyEnter, d.keepStages)
		ui.Column(c.Key("body")).FillWidth().Padding(18, 18, 14, 18).Gap(6).Shrink(1).MinHeight(0).Children(func() {
			d.text(c, tx.IssueStagesTitle(st.project.Name), kit.FontHeading, kit.WeightStrong, p.Text)
			d.text(c, tx.IssueStagesText(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.55)
			ui.Scroll(c.Key("list")).FillWidth().MaxHeight(max(120, maxH-180)).Margin(8, 0, 0, 0).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Gap(6).Children(func() {
					for i, r := range slices.Clone(st.rows) {
						d.stageField(c, i, r)
					}
					if len(st.rows) < agentproto.MaxIssueStages {
						d.addStage(c)
					}
				})
			})
			if st.err != "" {
				d.text(c, st.err, kit.FontLabel, kit.WeightRegular, p.Danger).LineHeight(1.5).Margin(6, 0, 0, 0).Selectable()
			}
		})
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(p.Text.Alpha(.10)).Shrink(0)
		foot := ui.Row(c.Key("foot")).FillWidth().Padding(10, 12, 10, 8).Gap(8).AlignItems(ui.Center).Shrink(0)
		if sheet {
			foot.Padding(12, 14, 20, 8)
		}
		foot.Children(func() {
			if !slices.Equal(st.stages(), agentproto.DefaultIssueStages) {
				d.word(c, "usual", tx.IssueStagesUsual()).OnClick(func() { st.fill(tx, agentproto.DefaultIssueStages) })
			}
			ui.Spacer(c)
			d.quiet(c, "cancel", tx.IssueCancel()).OnClick(shut)
			d.accent(c, "keep", tx.IssueSave(), "", st.busy, len(st.stages()) > 0).OnClick(d.keepStages)
		})
	})
}

// stageField is one stage: its ring, its name in a field, and the buttons that
// move it or take it away.
func (d *pen) stageField(c *ui.Context, i int, r *stageRow) {
	p, tx, st := d.p, d.tx, &d.ctl.stages
	row := ui.Row(c.Key(r.id)).FillWidth().Height(d.reach(36)).Padding(0, 4, 0, 10).Radius(9).Gap(9).AlignItems(ui.Center).Shrink(0).Border(1, p.Text.Alpha(.12))
	row.Children(func() {
		mark{kind: pixelart.RingPart, step: i + 1, of: len(st.rows)}.draw(c, 16, p.Text.Alpha(.55))
		name := tx.IssueStagesName()
		in := ui.TextInputBase(c.Key("name"), &r.text).Grow(1).MinWidth(0).FillHeight().FontSize(kit.FontBody).TextColor(p.Text).
			Placeholder(name).PlaceholderColor(d.tones.Tertiary).Label(name).MaxLength(agentproto.MaxIssueStage).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter || k.Mods != 0 || strings.TrimSpace(r.text) == "" || len(st.rows) >= agentproto.MaxIssueStages {
					return false
				}
				st.add(i+1, "", "")
				st.typing = st.made
				return true
			})
		if st.typing == r.id {
			in.AutoFocus()
		}
		d.iconButton(c, "up", upIcon, 26, 11, tx.IssueStagesUp(), d.tones.Tertiary).Disabled(i == 0).OnClick(func() { st.swap(i, i-1) })
		d.iconButton(c, "down", downIcon, 26, 11, tx.IssueStagesDown(), d.tones.Tertiary).Disabled(i == len(st.rows)-1).OnClick(func() { st.swap(i, i+1) })
		d.iconButton(c, "remove", crossIcon, 26, 11, tx.IssueStagesRemove(), d.tones.Tertiary).OnClick(func() { st.rows = slices.DeleteFunc(st.rows, func(o *stageRow) bool { return o == r }) })
	})
}

func (st *stagesState) swap(i, j int) {
	if j >= 0 && j < len(st.rows) {
		st.rows[i], st.rows[j] = st.rows[j], st.rows[i]
	}
}

func (d *pen) addStage(c *ui.Context) {
	st := &d.ctl.stages
	b := ui.ButtonBase(c.Key("add")).FillWidth().Height(d.reach(32)).Padding(0, 10).Radius(9).Gap(9).AlignItems(ui.Center).Justify(ui.Start).Shrink(0).
		KeepFocus().Label(d.tx.IssueStagesAdd())
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.05))
	}
	b.Children(func() {
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { kit.NewTabIcon.StandardView(c, d.tones.Secondary) })
		d.line(c, d.tx.IssueStagesAdd(), kit.FontBody, kit.WeightRegular, d.tones.Secondary)
	})
	b.OnClick(func() {
		st.add(len(st.rows), "", "")
		st.typing = st.made
	})
}
