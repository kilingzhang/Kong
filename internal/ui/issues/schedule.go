package issues

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ScheduleArgs is a schedule being edited, whose runs can work on a task
// (docs/specs/tasks.md 8).
type ScheduleArgs struct {
	Args
	// Place tells the fields of several windows apart.
	Place string
	Now   func() Scheduled
	Set   func(*agentproto.ScheduledIssue)
}

// Scheduled is what a schedule says of its task.
type Scheduled struct {
	// Issue is the task it has now, nil for none.
	Issue    *agentproto.ScheduledIssue
	Project  *agentproto.IssueProject
	Disabled bool
}

// RenderScheduleField draws the field that picks the task of a schedule.
func (ctl *Controller) RenderScheduleField(a ScheduleArgs) {
	d, tx := ctl.pen(a.Args), a.Tx
	label, hint := live.Two(func() (label, hint string) {
		switch i := a.Now().Issue; {
		case i != nil && i.New:
			label, hint = tx.SchedTaskIssueNew(), tx.SchedTaskIssueNewHint()
			if i.Ref != nil {
				label = tx.SchedTaskIssueNewNow(d.refName(ctl.refTask(tx, *i.Ref)))
			}
		case i != nil && i.Ref != nil:
			ct := ctl.refTask(tx, *i.Ref)
			label, hint = d.refName(ct)+"  "+d.refTitle(ct), tx.SchedTaskIssueHint()
		default:
			label = tx.IssueNone()
		}
		return label, hint
	})
	key := "schedule:" + a.Place
	b := ui.ButtonBase().Key("schedule-task").Role(ui.RolePopUpButton).Style(wide).Label(func() string { return tx.SchedTaskFieldIssue() + ": " + label() }).
		Expanded(live.Of(func() bool { return ctl.menuOpen(key) })).Disabled(live.Of(func() bool { return a.Now().Disabled }))
	kit.SettingsSelectLook(b, label)
	d.opener(b, d.schedulePicker(key, a))
	live.From(hint, func(hint string) {
		if hint != "" {
			d.text(hint, kit.FontCaption, kit.WeightRegular, a.Palette.Muted)
		}
	})
}

// refTask is a task as far as the app knows it.
func (ctl *Controller) refTask(tx locales.Messages, ref agentproto.IssueRef) chatTask {
	return chatTask{ref: ref, t: ctl.known(tx, ref.ID)}
}

func (d *pen) schedulePicker(key string, a ScheduleArgs) picker {
	tx := d.tx
	take := func(t *task) {
		ref := t.Ref()
		a.Set(&agentproto.ScheduledIssue{Ref: &ref})
	}
	return picker{
		key: key, title: tx.SchedTaskFieldIssue(), width: 372, field: tx.SchedTaskIssueFind(), lead: 2,
		items: func(find string) []item {
			at := a.Now()
			var now *agentproto.IssueRef
			if at.Issue != nil && !at.Issue.New {
				now = at.Issue.Ref
			}
			is := func(t *task) bool { return now != nil && now.ID == t.ID }
			out := []item{
				{label: tx.IssueNone(), check: at.Issue == nil, do: func() { a.Set(nil) }},
				{label: tx.SchedTaskIssueNew(), check: at.Issue != nil && at.Issue.New, do: func() {
					if at.Issue == nil || !at.Issue.New {
						a.Set(&agentproto.ScheduledIssue{New: true})
					}
				}},
			}
			if find != "" {
				return append(out, d.taskItems(find, 7, nil, take)...)
			}
			if now != nil {
				ct := d.ctl.refTask(tx, *now)
				it := item{label: d.refTitle(ct), hint: d.refName(ct), check: true, do: func() {}}
				if ct.t != nil {
					look := d.ctl.ringOf(ct.t)
					it.mark = func() { d.ring(look, 16) }
				}
				out = append(out, it)
			}
			in := d.ctl.sameProject(tx, at.Project)
			found := d.taskItems("", 7, func(t *task) bool { return is(t) || !in(t) }, take)
			if len(found) > 0 {
				out = append(out, item{head: tx.IssuesOfProject(at.Project.Name)})
			} else if found = d.taskItems("", 7, is, take); len(found) > 0 {
				out = append(out, item{head: tx.IssuesRecent()})
			}
			return append(out, found...)
		},
	}
}

// RenderScheduleTag draws the task of a schedule in a list of schedules.
func (ctl *Controller) RenderScheduleTag(a Args, ref agentproto.IssueRef, open func()) {
	d := ctl.pen(a)
	type words struct{ name, title string }
	live.From(func() words { ct := ctl.refTask(a.Tx, ref); return words{d.refName(ct), d.refTitle(ct)} }, func(w words) {
		kit.LinkTag("schedule-task-tag", d.p, kit.TaskIcon, w.name, w.title).OnClick(open)
	})
}
