package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// This file has what keys, menus, and the picked tasks do in the list and on
// the board.

// targets are the tasks a key or a menu acts on: the picked ones, or else the
// one the keys are on.
func (ctl *Controller) targets() []string {
	st := &ctl.list
	if len(st.picked) > 0 {
		var out []string
		for _, e := range ctl.issues().All() {
			if st.picked[e.ID] {
				out = append(out, e.ID)
			}
		}
		return out
	}
	if st.at == "" {
		return nil
	}
	return []string{st.at}
}

// moveTo moves what the keys act on down or up the list.
func (d *pen) moveTo(by int) {
	st := &d.ctl.list
	if len(st.ids) == 0 {
		return
	}
	i := slices.Index(st.ids, st.at)
	switch {
	case i < 0 && by > 0:
		i = 0
	case i < 0:
		i = len(st.ids) - 1
	default:
		i = min(len(st.ids)-1, max(0, i+by))
	}
	st.at, st.byKeys = st.ids[i], true
	if line, ok := st.line[st.at]; ok && st.reveal != nil {
		st.reveal(line)
	}
}

// openTask shows a task in place of the list, which stays what the task page
// walks through.
func (ctl *Controller) openTask(id string) {
	if id == "" {
		return
	}
	ctl.walk = slices.Clone(ctl.list.ids)
	ctl.show(id)
}

// listKeys are the keys of the list and the board: all of them while there are
// some tasks. They work while no text field has the focus and nothing lies over
// the page.
func (d *pen) listKeys(some func() bool) {
	ctl, st := d.ctl, &d.ctl.list
	c := ui.Current()
	on := func(mods ui.Modifiers, key ui.Key, fn func()) {
		ui.Shortcut(mods, key, func() {
			if !c.FocusTakesText() {
				fn()
			}
		})
	}
	pick := func(on bool) {
		if st.at != "" {
			ctl.pick(st.at, on)
		}
	}
	run := func(by int) {
		pick(true)
		d.moveTo(by)
		pick(true)
	}
	alone := live.Of(func() bool { return !ctl.anyMenu() && !ctl.asking() })
	ui.Show(alone, func() { on(0, ui.KeyC, func() { ctl.newTask(agentproto.IssueOpen{}) }) })
	ui.Show(func() bool { return some() && alone() }, func() {
		on(0, ui.KeyDown, func() { d.moveTo(1) })
		on(0, ui.KeyJ, func() { d.moveTo(1) })
		on(0, ui.KeyUp, func() { d.moveTo(-1) })
		on(0, ui.KeyK, func() { d.moveTo(-1) })
		on(ui.Shift, ui.KeyDown, func() { run(1) })
		on(ui.Shift, ui.KeyUp, func() { run(-1) })
		on(0, ui.KeyEnter, func() { ctl.openTask(st.at) })
		on(0, ui.KeyX, func() { pick(!st.picked[st.at]) })
		on(0, ui.KeySlash, ctl.StartSearch)
		on(0, ui.KeyF, func() { ctl.openMenu("filter") })
		for key, what := range map[ui.Key]string{ui.KeyS: menuStage, ui.KeyP: menuPriority, ui.KeyL: menuLabels} {
			on(0, key, func() {
				if len(st.picked) > 0 {
					ctl.openMenu("picked:" + what)
				} else if st.at != "" {
					st.byKeys = true
					ctl.openMenu(what + ":" + st.at)
				}
			})
		}
		live.Show(func() bool { return len(st.picked) > 0 || st.searching }, func() {
			on(0, ui.KeyEscape, func() {
				if len(st.picked) > 0 {
					st.picked = nil
				} else {
					ctl.endSearch()
				}
			})
		})
	})
}

// The menus of a task in the list, before a colon and its ID.
const (
	menuStage    = "stage"
	menuPriority = "priority"
	menuLabels   = "labels"
	menuDup      = "dup"
	menuChat     = "chat"
	menuAll      = "all"
)

func (d *pen) rowMenuOpen(id string) bool {
	return slices.ContainsFunc(d.ctl.recentMenus(id), func(what string) bool { return d.ctl.menuOpen(what + ":" + id) })
}

// recentMenus are the menus of a task that opened last: the one that shows, and
// the one before it, which may still be on its way out.
func (ctl *Controller) recentMenus(id string) []string {
	var out []string
	for _, key := range ctl.lastMenus {
		if what, of, _ := strings.Cut(key, ":"); of == id {
			out = append(out, what)
		}
	}
	return out
}

// rowMenus hangs the menus of a task on its row or its card. Those that a key or
// another menu opens are there from then on.
func (d *pen) rowMenus(row ui.Element, id string) {
	ctl := d.ctl
	ids := func() []string {
		if ctl.list.picked[id] {
			return ctl.targets()
		}
		return []string{id}
	}
	menu := func() []item { return d.taskMenu(ctl.known(d.tx, id), ids()) }
	live.Each(func() []string { return ctl.recentMenus(id) }, func(what string) string { return what }, func(what string, _ func() string) {
		key := what + ":" + id
		switch what {
		case menuStage:
			d.picker(row, d.stagePicker(key, ids))
		case menuPriority:
			d.picker(row, d.priorityPicker(key, ids))
		case menuLabels:
			d.picker(row, d.labelPicker(key, ids))
		case menuDup:
			d.picker(row, d.duplicatePicker(key, id))
		case menuChat:
			d.picker(row, d.chatPicker(key, id, false))
		case menuAll:
			if e, ok := ctl.issues().Get(id); ok && d.touch {
				d.picker(row, picker{key: key, title: ctl.name(e), width: 240, items: func(string) []item { return menu() }})
			}
		}
	})
	if d.touch {
		row.OnLongPress(func() { ctl.openMenu(menuAll + ":" + id) })
		return
	}
	d.rightMenu(row, menuAll+":"+id, 224, menu)
}

func (d *pen) stagePicker(key string, ids func() []string) picker {
	return picker{key: key, title: d.tx.IssueStage(), width: 188, items: func(string) []item { return d.stageItemsOf(ids()) }}
}

func (d *pen) priorityPicker(key string, ids func() []string) picker {
	return picker{key: key, title: d.tx.IssuePriority(), width: 188, items: func(string) []item { return d.priorityItemsOf(ids()) }}
}

func (d *pen) labelPicker(key string, ids func() []string) picker {
	return picker{
		key: key, title: d.tx.IssueLabels(), width: 216, field: d.tx.IssueLabelsHint(),
		items: func(find string) []item { return d.labelItemsOf(ids(), find) },
	}
}

// taskMenu is what a right click on a task offers, for it or for all picked ones.
func (d *pen) taskMenu(t *task, ids []string) []item {
	ctl, tx := d.ctl, d.tx
	if t == nil {
		return nil
	}
	if t.act == actGone {
		return []item{{label: tx.IssuesRestore(), do: func() { ctl.restore(tx, ids) }}}
	}
	one := len(ids) == 1
	var out []item
	if one {
		out = append(out, item{label: tx.IssuesOpenOne(), hint: "↵", do: func() { ctl.openTask(t.ID) }})
	}
	end := item{label: tx.IssueCloseIt(), sub: func() []item { return d.closeItems(ids, menuDup+":"+t.ID) }}
	if t.over() {
		end = item{label: tx.IssueReopen(), do: func() { ctl.reopen(tx, ids) }}
	}
	out = append(out,
		item{label: tx.IssueStage(), sub: func() []item { return d.stageItemsOf(ids) }},
		item{label: tx.IssuePriority(), sub: func() []item { return d.priorityItemsOf(ids) }},
		end)
	if one {
		out = append(out, item{line: true},
			item{label: tx.IssueStartChat(), do: func() { ctl.host.StartChat(t.IssueEntry, "") }},
			d.flowItem(t.IssueEntry),
			item{label: tx.IssueLinkChat(), do: func() { ctl.openMenu(menuChat + ":" + t.ID) }})
	}
	out = append(out, item{line: true}, item{label: tx.IssueCopyName(), hint: ctl.host.ShortcutDisplayFor(ShortcutCopyName), do: func() { ctl.copyName(tx, ids) }})
	if one {
		out = append(out, item{label: tx.IssueMoveTo(), do: func() { ctl.askMove(t.ID) }})
	}
	return append(out, item{line: true}, item{
		label: tx.IssueDelete(), danger: true, hint: ctl.host.ShortcutDisplayFor(ShortcutDelete),
		do: func() { ctl.remove(tx, ids) },
	})
}

// The actions of the app's shortcut list that act on tasks.
const (
	ShortcutShow     = "client.tasks.show"
	ShortcutCopyName = "client.tasks.copy_name"
	ShortcutDelete   = "client.tasks.delete"
)

// CopyName and Delete do what those shortcuts say to the task that is open, the
// picked ones, or the one the keys are on. They report whether there is one.
func (ctl *Controller) CopyName(tx locales.Messages) bool {
	ids := ctl.acting()
	ctl.copyName(tx, ids)
	return len(ids) > 0
}

func (ctl *Controller) Delete(tx locales.Messages) bool {
	ids := ctl.acting()
	ctl.remove(tx, ids)
	if len(ids) > 0 {
		ctl.list.picked = nil
	}
	return len(ids) > 0
}

// AtHand reports whether there is a task for them, and nothing lies over the
// page.
func (ctl *Controller) AtHand() bool {
	return len(ctl.acting()) > 0 && !ctl.anyMenu() && !ctl.asking()
}

func (ctl *Controller) acting() []string {
	if ctl.open != "" {
		return []string{ctl.open}
	}
	return ctl.targets()
}

// selectionBar shows at the bottom while tasks are picked.
func (d *pen) selectionBar() {
	ctl, st := d.ctl, &d.ctl.list
	live.Sync(func() {
		for id := range st.picked {
			if e, ok := ctl.issues().Get(id); !ok || e.DeletedAtMs != 0 {
				delete(st.picked, id)
			}
		}
	})
	live.Show(func() bool { return len(st.picked) > 0 }, func() {
		ui.Row().Key("issues-picked").Style(s.Position(s.Absolute), s.Left(12), s.Right(12), s.Bottom(18), s.Justify(s.Center)).PassThrough(true).Children(func() {
			bar := ui.Row().Style(s.Height(kit.TouchReach(28)+16), s.Padding(0, 8, 0, 14), s.Radius(14), s.Gap(6), middle,
				s.Background(d.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(d.surf.PopoverBorder), s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, .24)}))
			bar.Children(d.forPicked)
			d.picker(bar, d.labelPicker("picked:"+menuLabels, ctl.targets))
		})
	})
}

// forPicked is what can be done with the picked tasks.
func (d *pen) forPicked() {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	btn := func(label string, tone s.Color, mark func()) ui.Element {
		return ui.ButtonBase().Key(label).Style(s.Height(kit.TouchReach(28)), s.Padding(0, 9, 0, 7), s.Radius(8), s.Gap(5), middle, stays,
			s.Background(p.Text.Alpha(.06)), lit(s.Background(p.Text.Alpha(.10)))).KeepFocus().FocusRing(false).Label(label).Children(func() {
			ui.Box().Style(square(16)).Children(mark)
			d.line(label, kit.FontLabel, kit.WeightMedium, tone)
		})
	}
	d.line(live.Of(func() string { return d.tx.IssuesPicked(len(ctl.targets())) }), kit.FontBody, kit.WeightStrong, p.Text).Style(digits, s.Margin(0, 8, 0, 0), stays)
	d.opener(btn(d.tx.IssueStage(), p.Text, func() {
		d.stageMark(agentproto.IssueStageBuild, agentproto.DefaultIssueStages, p.Text.Alpha(.55))
	}), d.stagePicker("picked:"+menuStage, ctl.targets))
	d.opener(btn(d.tx.IssuePriority(), p.Text, func() { d.bars(agentproto.IssuePriorityMedium) }), d.priorityPicker("picked:"+menuPriority, ctl.targets))
	d.opener(btn(d.tx.IssueClose(), p.Text, func() { mark{kind: pixelart.RingDone}.draw(markSide, p.Text.Alpha(.6)) }),
		picker{key: "picked:close", title: d.tx.IssueClose(), width: 200, items: func(string) []item { return d.closeItems(ctl.targets(), "") }})
	btn(d.tx.IssueDelete(), p.Danger, func() { trashIcon.DrawView(13, p.Danger, sfsymbols.Medium, true) }).OnClick(func() {
		ctl.remove(d.tx, ctl.targets())
		st.picked = nil
	})
	d.iconButton("drop", crossIcon, 28, 10, d.tx.IssuesUnpick(), d.tones.Secondary).OnClick(func() { st.picked = nil })
}
