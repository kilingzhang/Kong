package issues

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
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
func (d *pen) moveTo(c *ui.Context, by int) {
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
	if line, ok := st.line[st.at]; ok {
		st.rows.ScrollIntoView(line)
	}
	c.Invalidate()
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

// listKeys are the keys of the list and the board. They work while no text
// field has the focus and nothing lies over the page.
func (d *pen) listKeys(c *ui.Context, s *shown) {
	ctl, st := d.ctl, &d.ctl.list
	if c.FocusTakesText() || ctl.anyMenu() || ctl.asking() {
		return
	}
	on := func(mods ui.Modifiers, key ui.Key, fn func()) { c.OnWindowShortcut(mods, key, fn) }
	on(0, ui.KeyC, func() { ctl.newTask(agentproto.IssueOpen{}) })
	if s == nil {
		return
	}
	for _, k := range []struct {
		key ui.Key
		by  int
	}{{ui.KeyDown, 1}, {ui.KeyJ, 1}, {ui.KeyUp, -1}, {ui.KeyK, -1}} {
		on(0, k.key, func() { d.moveTo(c, k.by) })
	}
	run := func(by int) {
		if st.at != "" {
			ctl.pick(st.at, true)
		}
		if d.moveTo(c, by); st.at != "" {
			ctl.pick(st.at, true)
		}
	}
	on(ui.Shift, ui.KeyDown, func() { run(1) })
	on(ui.Shift, ui.KeyUp, func() { run(-1) })
	on(0, ui.KeyEnter, func() { ctl.openTask(st.at) })
	on(0, ui.KeyX, func() {
		if st.at != "" {
			ctl.pick(st.at, !st.picked[st.at])
		}
	})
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
	if len(st.picked) > 0 || st.searching {
		on(0, ui.KeyEscape, func() {
			if len(st.picked) > 0 {
				st.picked = nil
			} else {
				ctl.endSearch()
			}
		})
	}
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
	for _, what := range []string{menuStage, menuPriority, menuLabels, menuDup, menuChat, menuAll} {
		if st := d.ctl.menus[what+":"+id]; st != nil && st.open {
			return true
		}
	}
	return false
}

// rowMenus hangs the menus of a task on its row or its card.
func (d *pen) rowMenus(c *ui.Context, row ui.Element, t *task) {
	ctl, id := d.ctl, t.ID
	ids := []string{id}
	if ctl.list.picked[id] {
		ids = ctl.targets()
	}
	d.picker(c, row, d.stagePicker(c, menuStage+":"+id, ids))
	d.picker(c, row, d.priorityPicker(c, menuPriority+":"+id, ids))
	d.picker(c, row, d.labelPicker(c, menuLabels+":"+id, ids))
	d.picker(c, row, d.duplicatePicker(c, menuDup+":"+id, id))
	d.picker(c, row, d.chatPicker(c, menuChat+":"+id, id, false))
	if d.touch {
		if row.LongPressed() {
			ctl.openMenu(menuAll + ":" + id)
		}
		d.picker(c, row, picker{key: menuAll + ":" + id, title: ctl.name(t.IssueEntry), width: 240, items: func(string) []item { return d.taskMenu(c, t, ids) }})
		return
	}
	m := ui.ContextMenuBase(c, row, &ctl.menu(menuAll+":"+id).open)
	m.Popup(func(panel ui.Element) {
		d.menuPanel(panel, 224)
		d.menuItems(c, m, d.taskMenu(c, t, ids))
	})
}

func (d *pen) stagePicker(c *ui.Context, key string, ids []string) picker {
	return picker{key: key, title: d.tx.IssueStage(), width: 188, items: func(string) []item { return d.stageItemsOf(c, ids) }}
}

func (d *pen) priorityPicker(c *ui.Context, key string, ids []string) picker {
	return picker{key: key, title: d.tx.IssuePriority(), width: 188, items: func(string) []item { return d.priorityItemsOf(c, ids) }}
}

func (d *pen) labelPicker(c *ui.Context, key string, ids []string) picker {
	return picker{
		key: key, title: d.tx.IssueLabels(), width: 216, field: d.tx.IssueLabelsHint(),
		items: func(find string) []item { return d.labelItemsOf(c, ids, find) },
	}
}

// taskMenu is what a right click on a task offers, for it or for all picked ones.
func (d *pen) taskMenu(c *ui.Context, t *task, ids []string) []item {
	ctl, tx := d.ctl, d.tx
	if t.act == actGone {
		return []item{{label: tx.IssuesRestore(), do: func() { ctl.restore(tx, ids) }}}
	}
	one := len(ids) == 1
	var out []item
	if one {
		out = append(out, item{label: tx.IssuesOpenOne(), hint: "↵", do: func() { ctl.openTask(t.ID) }})
	}
	end := item{label: tx.IssueCloseIt(), sub: func() []item { return d.closeItems(c, ids, menuDup+":"+t.ID) }}
	if t.over() {
		end = item{label: tx.IssueReopen(), do: func() { ctl.reopen(tx, ids) }}
	}
	out = append(out,
		item{label: tx.IssueStage(), sub: func() []item { return d.stageItemsOf(c, ids) }},
		item{label: tx.IssuePriority(), sub: func() []item { return d.priorityItemsOf(c, ids) }},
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
func (d *pen) selectionBar(c *ui.Context) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	for id := range st.picked {
		if e, ok := ctl.issues().Get(id); !ok || e.DeletedAtMs != 0 {
			delete(st.picked, id)
		}
	}
	if len(st.picked) == 0 {
		return
	}
	ids := ctl.targets()
	btn := func(key, label string, danger bool, mark func()) ui.Element {
		b := ui.ButtonBase(c.Key(key)).Height(d.reach(28)).Padding(0, 9, 0, 7).Radius(8).Gap(5).AlignItems(ui.Center).Shrink(0).
			KeepFocus().FocusRing(false).Label(label).Background(p.Text.Alpha(.06))
		if b.Pressed() || kit.TouchHover(c, b) {
			b.Background(p.Text.Alpha(.10))
		}
		return b.Children(func() {
			ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(mark)
			col := p.Text
			if danger {
				col = p.Danger
			}
			d.line(c, label, kit.FontLabel, kit.WeightMedium, col)
		})
	}
	ui.Row(c.Key("issues-picked")).Absolute().Left(12).Right(12).Bottom(18).Justify(ui.Center).PassThrough().Children(func() {
		bar := ui.Row(c.Key("bar")).Height(d.reach(28)+16).Padding(0, 8, 0, 14).Radius(14).Gap(6).AlignItems(ui.Center).
			Background(d.surf.PopoverBg).Border(1, d.surf.PopoverBorder).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, .24))
		bar.Children(func() {
			d.line(c, d.tx.IssuesPicked(len(ids)), kit.FontBody, kit.WeightStrong, p.Text).FontFeatures("tnum").Margin(0, 8, 0, 0).Shrink(0)
			stage := btn("stage", d.tx.IssueStage(), false, func() {
				d.stageMark(c, agentproto.IssueStageBuild, agentproto.DefaultIssueStages, p.Text.Alpha(.55))
			})
			stage.OnClick(func() { ctl.openMenu("picked:" + menuStage) })
			d.picker(c, stage, d.stagePicker(c, "picked:"+menuStage, ids))
			prio := btn("priority", d.tx.IssuePriority(), false, func() { d.bars(c, "bars", agentproto.IssuePriorityMedium) })
			prio.OnClick(func() { ctl.openMenu("picked:" + menuPriority) })
			d.picker(c, prio, d.priorityPicker(c, "picked:"+menuPriority, ids))
			end := btn("close", d.tx.IssueClose(), false, func() { mark{kind: pixelart.RingDone}.draw(c, markSide, p.Text.Alpha(.6)) })
			end.OnClick(func() { ctl.openMenu("picked:close") })
			d.picker(c, end, picker{key: "picked:close", title: d.tx.IssueClose(), width: 200, items: func(string) []item { return d.closeItems(c, ids, "") }})
			btn("delete", d.tx.IssueDelete(), true, func() { trashIcon.DrawView(c, 13, p.Danger, sfsymbols.Medium, true) }).
				OnClick(func() { ctl.remove(d.tx, ids); st.picked = nil })
			d.iconButton(c, "drop", crossIcon, 28, 10, d.tx.IssuesUnpick(), d.tones.Secondary).OnClick(func() { st.picked = nil })
		})
		d.picker(c, bar, d.labelPicker(c, "picked:"+menuLabels, ids))
	})
}
