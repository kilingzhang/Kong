package issues

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ScheduleArgs is a schedule being edited, whose runs can work on a task
// (docs/specs/tasks.md 8).
type ScheduleArgs struct {
	Args
	// Place tells the fields of several windows apart.
	Place string
	// Issue is the task it has now, nil for none.
	Issue    *agentproto.ScheduledIssue
	Project  *agentproto.IssueProject
	Disabled bool
	Set      func(*agentproto.ScheduledIssue)
}

// RenderScheduleField draws the field that picks the task of a schedule.
func (ctl *Controller) RenderScheduleField(c *ui.Context, a ScheduleArgs) {
	d, tx := ctl.pen(c, a.Theme, a.Palette, a.Tx), a.Tx
	label, hint := tx.IssueNone(), ""
	switch i := a.Issue; {
	case i == nil:
	case i.New:
		label, hint = tx.SchedTaskIssueNew(), tx.SchedTaskIssueNewHint()
		if i.Ref != nil {
			label = tx.SchedTaskIssueNewNow(d.refName(ctl.refTask(tx, *i.Ref)))
		}
	case i.Ref != nil:
		ct := ctl.refTask(tx, *i.Ref)
		label, hint = d.refName(ct)+"  "+d.refTitle(ct), tx.SchedTaskIssueHint()
	}
	key := "schedule:" + a.Place
	b := ui.ButtonBase(c.Key("schedule-task")).Role(ui.RolePopUpButton).Label(tx.SchedTaskFieldIssue() + ": " + label).
		FillWidth().Expanded(ctl.menu(key).open).Disabled(a.Disabled)
	kit.SettingsSelectLook(c, b, label)
	b.OnClick(func() { ctl.openMenu(key) })
	d.picker(c, b, d.schedulePicker(c, key, a))
	if hint != "" {
		d.text(c, hint, kit.FontCaption, kit.WeightRegular, a.Palette.Muted)
	}
}

// refTask is a task as far as the app knows it.
func (ctl *Controller) refTask(tx locales.Messages, ref agentproto.IssueRef) chatTask {
	ctl.tasks(tx)
	return chatTask{ref: ref, t: ctl.look.byID[ref.ID]}
}

func (d *pen) schedulePicker(c *ui.Context, key string, a ScheduleArgs) picker {
	tx := d.tx
	var now *agentproto.IssueRef
	if a.Issue != nil && !a.Issue.New {
		now = a.Issue.Ref
	}
	is := func(t *task) bool { return now != nil && now.ID == t.ID }
	take := func(t *task) {
		ref := t.Ref()
		a.Set(&agentproto.ScheduledIssue{Ref: &ref})
	}
	return picker{
		key: key, title: tx.SchedTaskFieldIssue(), width: 372, field: tx.SchedTaskIssueFind(), lead: 2,
		items: func(find string) []item {
			out := []item{
				{label: tx.IssueNone(), check: a.Issue == nil, do: func() { a.Set(nil) }},
				{label: tx.SchedTaskIssueNew(), check: a.Issue != nil && a.Issue.New, do: func() {
					if a.Issue == nil || !a.Issue.New {
						a.Set(&agentproto.ScheduledIssue{New: true})
					}
				}},
			}
			if find != "" {
				return append(out, d.taskItems(c, find, 7, nil, take)...)
			}
			if now != nil {
				ct := d.ctl.refTask(tx, *now)
				it := item{label: d.refTitle(ct), hint: d.refName(ct), check: true, do: func() {}}
				if ct.t != nil {
					it.mark = func() { d.ring(c, "ring", ct.t, 16) }
				}
				out = append(out, it)
			}
			in := d.ctl.sameProject(tx, a.Project)
			found := d.taskItems(c, "", 7, func(t *task) bool { return is(t) || !in(t) }, take)
			if len(found) > 0 {
				out = append(out, item{head: tx.IssuesOfProject(a.Project.Name)})
			} else if found = d.taskItems(c, "", 7, is, take); len(found) > 0 {
				out = append(out, item{head: tx.IssuesRecent()})
			}
			return append(out, found...)
		},
	}
}

// RenderScheduleTag draws the task of a schedule in a list of schedules.
func (ctl *Controller) RenderScheduleTag(c *ui.Context, a Args, ref agentproto.IssueRef, open func()) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	ct := ctl.refTask(a.Tx, ref)
	name := d.refName(ct)
	b := ui.ButtonBase(c.Key("schedule-task-tag")).Padding(1, 6).Radius(5).Gap(4).AlignItems(ui.Center).Shrink(0).
		Label(name).Tooltip(d.refTitle(ct)).Background(d.p.Text.Alpha(.06))
	if kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.10))
	}
	b.Children(func() {
		kit.TaskIcon.DrawView(c, 11, d.p.Muted, sfsymbols.Medium, true).Shrink(0)
		d.line(c, name, kit.FontCaption, kit.WeightRegular, d.p.Muted).FontFeatures("tnum")
	})
	b.OnClick(open)
}
