package issues

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	for i, stage := range stages {
		st.add(i, stageLabel(tx, stage), stage)
	}
}

// editStagesItem is the entry under the stages of a project that changes the
// list, none while its computer is away.
func (d *pen) editStagesItem(p *agentproto.IssueProject) []item {
	if p == nil {
		return nil
	}
	if dev, ok := d.ctl.device(p.Device); !ok || !dev.Online {
		return nil
	}
	return []item{{line: true}, {
		mark: func() { editIcon.StandardView(d.tones.Secondary) }, label: d.tx.IssueStagesEdit(), do: func() { d.ctl.askStages(d.tx, *p) },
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
func (d *pen) stagesDialog() {
	tx, st := d.tx, &d.ctl.stages
	d.dialog("issues-stages", 440, &st.open, func(o opened) {
		o.panel.OverlayShortcut(ui.Cmd, ui.KeyEnter, d.keepStages)
		ui.Column().Style(wide, s.Padding(18, 18, 14, 18), s.Gap(6), s.Shrink(1), s.MinHeight(0)).Children(func() {
			d.asks(o, tx.IssueStagesTitle(st.project.Name), tx.IssueStagesText())
			ui.ScrollView().Style(wide, s.MaxHeight(func() float32 { return max(120, o.room()-180) }), s.MarginTop(8)).Children(func() {
				ui.Column().Style(wide, s.Gap(6)).Children(func() {
					live.Each(func() []*stageRow { return st.rows }, func(r *stageRow) int { return r.id }, func(_ int, now func() *stageRow) { d.stageField(ui.Untrack(now)) })
					live.Show(func() bool { return len(st.rows) < agentproto.MaxIssueStages }, d.addStage)
				})
			})
			d.fault(func() string { return st.err }, s.MarginTop(6))
		})
		d.foot(o, 8, func() {
			live.Show(func() bool { return !slices.Equal(st.stages(), agentproto.DefaultIssueStages) }, func() {
				d.word("usual", tx.IssueStagesUsual()).OnClick(func() { st.fill(tx, agentproto.DefaultIssueStages) })
			})
			ui.Spacer()
			d.quiet("cancel", tx.IssueCancel()).OnClick(func() { st.open = false })
			d.accent("keep", tx.IssueSave(), "", func() bool { return st.busy }, func() bool { return len(st.stages()) > 0 }).OnClick(d.keepStages)
		})
	})
}

// stageField is one stage: its ring, its name in a field, and the buttons that
// move it or take it away.
func (d *pen) stageField(r *stageRow) {
	p, tx, st := d.p, d.tx, &d.ctl.stages
	at := func() int { return slices.Index(st.rows, r) }
	ui.Row().Style(wide, s.Height(kit.TouchReach(36)), s.Padding(0, 4, 0, 10), s.Radius(9), s.Gap(9), middle, stays, s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.12))).Children(func() {
		live.From(func() mark { return mark{kind: pixelart.RingPart, step: at() + 1, of: len(st.rows)} }, func(m mark) { m.draw(16, p.Text.Alpha(.55)) })
		name := tx.IssueStagesName()
		in := ui.TextInputBase(live.Field(func() *string { return &r.text })).Placeholder(name).MaxLength(agentproto.MaxIssueStage).OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEnter || k.Mods != 0 || strings.TrimSpace(r.text) == "" || len(st.rows) >= agentproto.MaxIssueStages {
				return false
			}
			st.add(at()+1, "", "")
			st.typing = st.made
			return true
		})
		in.Key("name").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(d.tones.Tertiary)).Label(name)
		if st.typing == r.id {
			in.AutoFocus()
		}
		d.iconButton("up", upIcon, 26, 11, tx.IssueStagesUp(), d.tones.Tertiary).Disabled(live.Of(func() bool { return at() <= 0 })).OnClick(func() { st.swap(at(), at()-1) })
		d.iconButton("down", downIcon, 26, 11, tx.IssueStagesDown(), d.tones.Tertiary).Disabled(live.Of(func() bool { return at() == len(st.rows)-1 })).OnClick(func() { st.swap(at(), at()+1) })
		d.iconButton("remove", crossIcon, 26, 11, tx.IssueStagesRemove(), d.tones.Tertiary).OnClick(func() {
			st.rows = slices.DeleteFunc(slices.Clone(st.rows), func(o *stageRow) bool { return o == r })
		})
	})
}

func (st *stagesState) swap(i, j int) {
	if i >= 0 && j >= 0 && j < len(st.rows) {
		st.rows = slices.Clone(st.rows)
		st.rows[i], st.rows[j] = st.rows[j], st.rows[i]
	}
}

func (d *pen) addStage() {
	st, label := &d.ctl.stages, d.tx.IssueStagesAdd()
	ui.ButtonBase().Key("add").Style(wide, s.Height(kit.TouchReach(32)), s.Padding(0, 10), s.Radius(9), s.Gap(9), middle, s.Justify(s.Start), stays, lit(s.Background(d.p.Text.Alpha(.05)))).KeepFocus().Label(label).Children(func() {
		ui.Box().Style(square(16)).Children(func() { kit.NewTabIcon.StandardView(d.tones.Secondary) })
		d.line(label, kit.FontBody, kit.WeightRegular, d.tones.Secondary)
	}).OnClick(func() {
		st.add(len(st.rows), "", "")
		st.typing = st.made
	})
}
